package openai

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mudler/LocalAI/core/application"
	"github.com/mudler/LocalAI/core/backend"
	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/http/endpoints/openai/types"
	"github.com/mudler/LocalAI/core/http/middleware"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/failover"
	"github.com/mudler/LocalAI/core/services/routing/router"
	"github.com/mudler/LocalAI/core/services/voiceprofile"
	"github.com/mudler/LocalAI/core/services/voicerecognition"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	model "github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/xlog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	_ Model     = new(wrappedModel)
	_ Model     = new(transcriptOnlyModel)
	_ Model     = new(anyToAnyModel)
	_ s2sOpener = new(anyToAnyModel)
)

// wrappedModel represent a model which does not support Any-to-Any operations
// This means that we will fake an Any-to-Any model by overriding some of the gRPC client methods
// which are for Any-To-Any models, but instead we will call a pipeline (for e.g STT->LLM->TTS)
type wrappedModel struct {
	TTSConfig            *config.ModelConfig
	ttsParams            map[string]string
	TranscriptionConfig  *config.ModelConfig
	LLMConfig            *config.ModelConfig
	VADConfig            *config.ModelConfig
	SoundDetectionConfig *config.ModelConfig
	// ScoreConfig is the classifier-mode scoring model
	// (pipeline.classifier.model). nil falls back to LLMConfig — with
	// slot-based Score the same process serves scoring and generation
	// and shares its prompt cache between them.
	ScoreConfig *config.ModelConfig

	appConfig   *config.ApplicationConfig
	modelLoader *model.ModelLoader
	confLoader  *config.ModelConfigLoader
	evaluator   *templates.Evaluator

	// Classifier-mode memo: constructing a ScoreClassifier parses the
	// scoring model's chat template, so reuse it while the option set is
	// unchanged. Guarded by a mutex only because session.update can swap
	// options while a response is in flight.
	classifierMu   sync.Mutex
	classifier     *router.ScoreClassifier
	classifierKey  string
	classifierWarn sync.Once
	// Prewarm FIFO: a single worker drains warms in registration order —
	// a plain mutex proved unfair under a burst of registrations (Go
	// mutexes barge), running the most recently registered list last,
	// long after the user's first command for it arrived. Pending
	// duplicates coalesce (a connect-time barrage registers the same
	// list several times), but completed warms are deliberately NOT
	// memoized: a rewarm on a still-resident list costs one probe-sized
	// decode, and on an evicted list it is exactly the re-prefill the
	// next turn would otherwise pay in the foreground.
	prewarmMu      sync.Mutex
	prewarmQueue   []prewarmJob
	prewarmPending map[string]bool
	prewarmActive  bool

	// Routing — populated by newModel when the application wires routing
	// deps in. nil-safe: with classifierRegistry == nil the per-turn
	// routing block in Predict is skipped, preserving today's "one LLM
	// for the whole session" behaviour.
	routerDeps      *middleware.ClassifierDeps
	routerStore     router.DecisionStore
	routerSessionID string
	routerUserID    string

	// voiceRegistry names live speakers from registered voices; nil disables it.
	voiceRegistry voicerecognition.Registry

	stageRouter
	// tuneLLM applies the pipeline's LLM overrides (reasoning effort,
	// disable_thinking) to a chain target loaded per call.
	tuneLLM func(cfg *config.ModelConfig)
}

// anyToAnyModel is a realtime model that serves the whole speech loop itself
// through the backend's AudioToAudioStream RPC (pipeline.any_to_any). Audio in,
// audio, transcripts and tool calls out, on one duplex stream the session opens
// once (see realtime_s2s.go).
//
// The chained-pipeline operations (Predict, TTS, classifier mode) do not exist
// here and return errS2SOnly. VAD and Transcribe delegate to the optional
// pipeline.vad model and to pipeline.transcription (the S2S model itself by
// default): the model's own stream returns the output transcript, but the
// transcript of the user's speech is a separate ASR call on a second slot.
type anyToAnyModel struct {
	// LLMConfig is the speech-to-speech model.
	LLMConfig *config.ModelConfig
	// VADConfig is nil when no pipeline.vad is configured: the session then
	// has no server VAD and the client commits turns itself.
	VADConfig           *config.ModelConfig
	TranscriptionConfig *config.ModelConfig

	appConfig   *config.ApplicationConfig
	modelLoader *model.ModelLoader
	confLoader  *config.ModelConfigLoader

	stageRouter
}

// errS2SOnly marks an operation that a speech-to-speech model does not have.
var errS2SOnly = errors.New("not available for speech-to-speech models")

type transcriptOnlyModel struct {
	TranscriptionConfig  *config.ModelConfig
	VADConfig            *config.ModelConfig
	SoundDetectionConfig *config.ModelConfig

	appConfig   *config.ApplicationConfig
	modelLoader *model.ModelLoader
	confLoader  *config.ModelConfigLoader

	// voiceRegistry names live speakers from registered voices; nil disables it.
	voiceRegistry voicerecognition.Registry

	stageRouter
}

func (m *transcriptOnlyModel) VAD(ctx context.Context, request *schema.VADRequest) (*schema.VADResponse, error) {
	var res *schema.VADResponse
	err := m.stageCall(ctx, config.PipelineStageVAD, m.VADConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = backend.VAD(request, ctx, m.modelLoader, m.appConfig, *cfg)
		return err
	})
	return res, err
}

func (m *transcriptOnlyModel) Transcribe(ctx context.Context, audio, language string, translate bool, diarize bool, prompt string) (*schema.TranscriptionResult, error) {
	var res *schema.TranscriptionResult
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = backend.ModelTranscription(ctx, audio, language, translate, diarize, prompt, m.modelLoader, *cfg, m.appConfig)
		return err
	})
	return res, err
}

func (m *transcriptOnlyModel) SoundDetection(ctx context.Context, audio string, topK int, threshold float32) (*schema.SoundClassificationResult, error) {
	var res *schema.SoundClassificationResult
	err := m.stageCall(ctx, config.PipelineStageSoundDetection, m.SoundDetectionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = modelSoundDetection(ctx, m.modelLoader, m.appConfig, cfg, audio, topK, threshold)
		return err
	})
	return res, err
}

func (m *transcriptOnlyModel) Predict(ctx context.Context, messages schema.Messages, images, videos, audios []string, tokenCallback func(string, backend.TokenUsage) bool, tools []types.ToolUnion, toolChoice *types.ToolChoiceUnion, logprobs *int, topLogprobs *int, logitBias map[string]float64) (func() (backend.LLMResponse, error), error) {
	return nil, fmt.Errorf("predict operation not supported in transcript-only mode")
}

func (m *transcriptOnlyModel) ClassifyTurn(ctx context.Context, messages schema.Messages, options []types.ClassifierOption, normalization string) ([]router.LabelScore, error) {
	return nil, fmt.Errorf("classifier mode not supported in transcript-only mode")
}

func (m *transcriptOnlyModel) FillToolArguments(ctx context.Context, messages schema.Messages, options []types.ClassifierOption, normalization string, chosen *types.ClassifierOption) (string, map[string]string, error) {
	return "", nil, fmt.Errorf("classifier mode not supported in transcript-only mode")
}

func (m *transcriptOnlyModel) PrewarmClassifier(ctx context.Context, options []types.ClassifierOption, normalization string) {
}

func (m *transcriptOnlyModel) TTS(ctx context.Context, text, voice, language string) (string, *proto.Result, error) {
	return "", nil, fmt.Errorf("TTS not supported in transcript-only mode")
}

func (m *transcriptOnlyModel) TTSStream(ctx context.Context, text, voice, language string, onAudio func(pcm []byte, sampleRate int) error) error {
	return fmt.Errorf("TTS not supported in transcript-only mode")
}

func (m *transcriptOnlyModel) TranscribeStream(ctx context.Context, audio, language string, translate, diarize bool, prompt string, onDelta func(text string)) (*schema.TranscriptionResult, error) {
	var res *schema.TranscriptionResult
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, commit func()) error {
		var err error
		res, err = transcribeStream(ctx, m.modelLoader, *cfg, m.appConfig, audio, language, translate, diarize, prompt, func(s string) {
			commit()
			onDelta(s)
		})
		return err
	})
	return res, err
}

func (m *transcriptOnlyModel) TranscribeLive(ctx context.Context, language string, onEvent func(backend.LiveTranscriptionEvent)) (backend.LiveTranscriptionSession, error) {
	var live backend.LiveTranscriptionSession
	// Only opening the live session can move to the next target.
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		live, err = backend.ModelTranscriptionLive(ctx, language, m.modelLoader, *cfg, m.appConfig, onEvent, liveVoiceOptions(ctx, m.voiceRegistry, cfg)...)
		return err
	})
	return live, err
}

func (m *transcriptOnlyModel) PredictConfig() *config.ModelConfig {
	return nil
}

func (m *transcriptOnlyModel) Warmup(ctx context.Context) error {
	return m.warmStages(ctx, m.modelLoader, m.appConfig, []backend.PreloadStage{
		{Role: config.PipelineStageVAD, Cfg: m.VADConfig},
		{Role: config.PipelineStageTranscription, Cfg: m.TranscriptionConfig},
		{Role: config.PipelineStageSoundDetection, Cfg: m.SoundDetectionConfig},
	})
}

func (m *anyToAnyModel) VAD(ctx context.Context, request *schema.VADRequest) (*schema.VADResponse, error) {
	if m.VADConfig == nil {
		return nil, status.Error(codes.Unimplemented, "no VAD model is configured (pipeline.vad)")
	}
	var res *schema.VADResponse
	err := m.stageCall(ctx, config.PipelineStageVAD, m.VADConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = backend.VAD(request, ctx, m.modelLoader, m.appConfig, *cfg)
		return err
	})
	return res, err
}

func (m *anyToAnyModel) Transcribe(ctx context.Context, audio, language string, translate bool, diarize bool, prompt string) (*schema.TranscriptionResult, error) {
	var res *schema.TranscriptionResult
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = backend.ModelTranscription(ctx, audio, language, translate, diarize, prompt, m.modelLoader, *cfg, m.appConfig)
		return err
	})
	return res, err
}

func (m *anyToAnyModel) TranscribeStream(ctx context.Context, audio, language string, translate, diarize bool, prompt string, onDelta func(text string)) (*schema.TranscriptionResult, error) {
	var res *schema.TranscriptionResult
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, commit func()) error {
		var err error
		res, err = transcribeStream(ctx, m.modelLoader, *cfg, m.appConfig, audio, language, translate, diarize, prompt, func(s string) {
			commit()
			onDelta(s)
		})
		return err
	})
	return res, err
}

// TranscribeLive is what semantic_vad needs; a speech-to-speech session does
// not offer that turn-detection mode.
func (m *anyToAnyModel) TranscribeLive(context.Context, string, func(backend.LiveTranscriptionEvent)) (backend.LiveTranscriptionSession, error) {
	return nil, fmt.Errorf("live transcription: %w", errS2SOnly)
}

func (m *anyToAnyModel) SoundDetection(context.Context, string, int, float32) (*schema.SoundClassificationResult, error) {
	return nil, fmt.Errorf("sound detection: %w", errS2SOnly)
}

func (m *anyToAnyModel) Predict(context.Context, schema.Messages, []string, []string, []string, func(string, backend.TokenUsage) bool, []types.ToolUnion, *types.ToolChoiceUnion, *int, *int, map[string]float64) (func() (backend.LLMResponse, error), error) {
	return nil, fmt.Errorf("predict: %w", errS2SOnly)
}

func (m *anyToAnyModel) TTS(context.Context, string, string, string) (string, *proto.Result, error) {
	return "", nil, fmt.Errorf("tts: %w", errS2SOnly)
}

func (m *anyToAnyModel) TTSStream(context.Context, string, string, string, func(pcm []byte, sampleRate int) error) error {
	return fmt.Errorf("tts: %w", errS2SOnly)
}

func (m *anyToAnyModel) ClassifyTurn(context.Context, schema.Messages, []types.ClassifierOption, string) ([]router.LabelScore, error) {
	return nil, fmt.Errorf("classifier mode: %w", errS2SOnly)
}

func (m *anyToAnyModel) FillToolArguments(context.Context, schema.Messages, []types.ClassifierOption, string, *types.ClassifierOption) (string, map[string]string, error) {
	return "", nil, fmt.Errorf("classifier mode: %w", errS2SOnly)
}

func (m *anyToAnyModel) PrewarmClassifier(context.Context, []types.ClassifierOption, string) {}

func (m *anyToAnyModel) PredictConfig() *config.ModelConfig { return m.LLMConfig }

// Warmup loads the S2S model and, when they are other models, the VAD and
// transcription models. The transcription stage defaults to the S2S model
// itself, so it is skipped then to avoid loading one model twice at once.
func (m *anyToAnyModel) Warmup(ctx context.Context) error {
	stages := []backend.PreloadStage{
		{Role: config.PipelineStageLLM, Cfg: m.LLMConfig},
		{Role: config.PipelineStageVAD, Cfg: m.VADConfig},
	}
	if m.TranscriptionConfig != nil && m.TranscriptionConfig.Name != m.LLMConfig.Name {
		stages = append(stages, backend.PreloadStage{Role: config.PipelineStageTranscription, Cfg: m.TranscriptionConfig})
	}
	return m.warmStages(ctx, m.modelLoader, m.appConfig, stages)
}

// OpenS2S opens the duplex stream to the backend. ctx bounds the stream's
// lifetime: cancelling it ends the stream.
func (m *anyToAnyModel) OpenS2S(ctx context.Context) (S2SStream, error) {
	stream, err := backend.ModelAudioToAudioStream(ctx, m.modelLoader, m.appConfig, *m.LLMConfig)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (m *wrappedModel) VAD(ctx context.Context, request *schema.VADRequest) (*schema.VADResponse, error) {
	if m.VADConfig == nil {
		return nil, status.Error(codes.Unimplemented, "no VAD model is configured (pipeline.vad)")
	}
	var res *schema.VADResponse
	err := m.stageCall(ctx, config.PipelineStageVAD, m.VADConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = backend.VAD(request, ctx, m.modelLoader, m.appConfig, *cfg)
		return err
	})
	return res, err
}

func (m *wrappedModel) Transcribe(ctx context.Context, audio, language string, translate bool, diarize bool, prompt string) (*schema.TranscriptionResult, error) {
	var res *schema.TranscriptionResult
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = backend.ModelTranscription(ctx, audio, language, translate, diarize, prompt, m.modelLoader, *cfg, m.appConfig)
		return err
	})
	return res, err
}

func (m *wrappedModel) SoundDetection(ctx context.Context, audio string, topK int, threshold float32) (*schema.SoundClassificationResult, error) {
	var res *schema.SoundClassificationResult
	err := m.stageCall(ctx, config.PipelineStageSoundDetection, m.SoundDetectionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		res, err = modelSoundDetection(ctx, m.modelLoader, m.appConfig, cfg, audio, topK, threshold)
		return err
	})
	return res, err
}

func (m *wrappedModel) Predict(ctx context.Context, messages schema.Messages, images, videos, audios []string, tokenCallback func(string, backend.TokenUsage) bool, tools []types.ToolUnion, toolChoice *types.ToolChoiceUnion, logprobs *int, topLogprobs *int, logitBias map[string]float64) (func() (backend.LLMResponse, error), error) {
	input := schema.OpenAIRequest{
		Messages: messages,
	}

	toolsJSON, toolChoiceJSON := realtimeToolsJSON(tools, toolChoice)

	// infer renders the prompt for cfg and starts inference on it. Everything
	// that reads the LLM config lives here, so a chain stage can run it again
	// against the next target.
	infer := func(cfg *config.ModelConfig, cb func(string, backend.TokenUsage) bool) (func() (backend.LLMResponse, error), error) {
		predInput := m.renderPredictPrompt(input, cfg, tools, toolChoice)
		return backend.ModelInference(ctx, predInput, messages, images, videos, audios, m.modelLoader, cfg, m.confLoader, m.appConfig, cb, toolsJSON, toolChoiceJSON, logprobs, topLogprobs, logitBias, nil)
	}

	// Per-turn routing: when the session's LLMConfig is a router, swap
	// to the candidate the classifier picks for this turn's prompt.
	// LLMConfig itself is held by value (we never mutate it) — turnCfg
	// is the config we dispatch against.
	turnCfg := m.LLMConfig
	routed := false
	if m.LLMConfig.HasRouter() && m.routerDeps != nil {
		chosen, err := m.routeTurn(ctx, &input)
		if err != nil {
			xlog.Warn("realtime routing failed; using session default LLM",
				"router_model", m.LLMConfig.Name, "error", err)
		} else if chosen != nil {
			turnCfg = chosen
			routed = true
		}
	}

	// A routed turn dispatches to the router's pick, which can be a chain of
	// its own; else the LLM stage can be one.
	chained := !routed && m.isChainStage(config.PipelineStageLLM) || routed && turnCfg.IsFailover()
	if !chained {
		return infer(turnCfg, tokenCallback)
	}

	return func() (backend.LLMResponse, error) {
		var resp backend.LLMResponse
		call := func(fn func(*config.ModelConfig, func()) error) error {
			if !routed {
				return m.stageCall(ctx, config.PipelineStageLLM, turnCfg, fn)
			}
			return failover.Run(ctx, m.failover, m.confLoader, m.appConfig, turnCfg,
				func(_ context.Context, cfg *config.ModelConfig, commit func()) error { return fn(cfg, commit) })
		}
		err := call(func(cfg *config.ModelConfig, commit func()) error {
			if m.tuneLLM != nil {
				m.tuneLLM(cfg)
			}
			// Without a callback nothing reaches the client before the
			// reply is complete, so every failure can still be retried.
			var cb func(string, backend.TokenUsage) bool
			if tokenCallback != nil {
				cb = func(s string, u backend.TokenUsage) bool {
					commit()
					return tokenCallback(s, u)
				}
			}
			predict, err := infer(cfg, cb)
			if err != nil {
				return err
			}
			resp, err = predict()
			return err
		})
		return resp, err
	}, nil
}

// renderPredictPrompt templates the turn's prompt for cfg. It also applies
// the turn's tool choice and function-calling grammar to cfg, which the
// backend reads when inference starts. The prompt is empty for models that
// use the tokenizer's template.
func (m *wrappedModel) renderPredictPrompt(input schema.OpenAIRequest, turnCfg *config.ModelConfig, tools []types.ToolUnion, toolChoice *types.ToolChoiceUnion) string {
	// Surface the resolved reasoning effort to the Go-side template path too
	// (jinja models get it via backend metadata in gRPCPredictOpts; Go-templated
	// models like gpt-oss read it from the template's .ReasoningEffort).
	input.ReasoningEffort = turnCfg.ReasoningEffort

	var predInput string
	var funcs []functions.Function
	if !turnCfg.TemplateConfig.UseTokenizerTemplate {
		if len(tools) > 0 {
			for _, t := range tools {
				if t.Function != nil {
					var params map[string]any
					order := t.Function.ParameterOrder

					switch p := t.Function.Parameters.(type) {
					case map[string]any:
						params = p
					case string:
						order = json.RawMessage(p)
						if err := json.Unmarshal([]byte(p), &params); err != nil {
							xlog.Warn("Failed to parse parameters JSON string", "error", err, "function", t.Function.Name)
						}
					}

					funcs = append(funcs, functions.Function{
						Name:           t.Function.Name,
						Description:    t.Function.Description,
						Parameters:     params,
						ParameterOrder: order,
					})
				}
			}

			// Add noAction function before templating so it's included in the prompt
			// Allow the user to set custom actions via config file
			noActionName := "answer"
			noActionDescription := "use this action to answer without performing any action"

			if turnCfg.FunctionsConfig.NoActionFunctionName != "" {
				noActionName = turnCfg.FunctionsConfig.NoActionFunctionName
			}
			if turnCfg.FunctionsConfig.NoActionDescriptionName != "" {
				noActionDescription = turnCfg.FunctionsConfig.NoActionDescriptionName
			}

			noActionGrammar := functions.Function{
				Name:        noActionName,
				Description: noActionDescription,
				Parameters: map[string]any{
					"properties": map[string]any{
						"message": map[string]any{
							"type":        "string",
							"description": "The message to reply the user with",
						},
					},
				},
			}

			// tool_choice "required" names no tool: leave out the no-action
			// function so the model has to call one of the tools.
			toolRequired := toolChoice != nil && toolChoice.Function == nil && toolChoice.Mode == types.ToolChoiceModeRequired
			if !turnCfg.FunctionsConfig.DisableNoAction && !toolRequired {
				funcs = append(funcs, noActionGrammar)
			}
		}

		predInput = m.evaluator.TemplateMessages(input, input.Messages, turnCfg, funcs, len(funcs) > 0)

		xlog.Debug("Prompt (after templating)", "prompt", predInput)
		if turnCfg.Grammar != "" {
			xlog.Debug("Grammar", "grammar", turnCfg.Grammar)
		}
	}

	// Handle tool_choice parameter similar to the chat endpoint
	if toolChoice != nil {
		if toolChoice.Mode != "" {
			// String values: "auto", "required", "none"
			switch toolChoice.Mode {
			case types.ToolChoiceModeRequired:
				turnCfg.SetFunctionCallString("required")
			case types.ToolChoiceModeNone:
				// Don't use tools
				turnCfg.SetFunctionCallString("none")
			case types.ToolChoiceModeAuto:
				// Default behavior - let model decide
			}
		} else if toolChoice.Function != nil {
			// Specific function specified
			turnCfg.SetFunctionCallNameString(toolChoice.Function.Name)
		}
	}

	// Generate grammar for function calling if tools are provided and grammar generation is enabled
	shouldUseFn := len(tools) > 0 && turnCfg.ShouldUseFunctions()

	if !turnCfg.FunctionsConfig.GrammarConfig.NoGrammar && shouldUseFn {
		// Force picking one of the functions by the request
		if turnCfg.ShouldCallSpecificFunction() {
			funcs = functions.Functions(funcs).Select(turnCfg.FunctionToCall())
		}

		// Generate grammar from function definitions
		jsStruct := turnCfg.FunctionsConfig.ToJSONStructure(functions.Functions(funcs))
		g, err := turnCfg.SchemaGrammar(jsStruct)
		if err == nil {
			turnCfg.Grammar = g
			xlog.Debug("Generated grammar for function calling", "grammar", g)
		} else {
			xlog.Error("Failed generating grammar", "error", err)
		}
	}

	return predInput
}

// realtimeToolsJSON serializes the turn's tools and tool choice the way the
// backends expect them. Neither depends on the LLM config.
func realtimeToolsJSON(tools []types.ToolUnion, toolChoice *types.ToolChoiceUnion) (string, string) {
	var toolsJSON string
	if len(tools) > 0 {
		// Convert tools to OpenAI Chat Completions format (nested)
		// as expected by most backends (including llama.cpp)
		var chatTools []functions.Tool
		for _, t := range tools {
			if t.Function != nil {
				var params map[string]any
				order := t.Function.ParameterOrder
				switch p := t.Function.Parameters.(type) {
				case map[string]any:
					params = p
				case string:
					order = json.RawMessage(p)
					if err := json.Unmarshal([]byte(p), &params); err != nil {
						xlog.Warn("Failed to parse parameters JSON string", "error", err, "function", t.Function.Name)
					}
				case nil:
					params = map[string]any{}
				default:
					// Try to marshal/unmarshal to get map
					b, err := json.Marshal(p)
					if err == nil {
						_ = json.Unmarshal(b, &params)
					}
				}

				chatTools = append(chatTools, functions.Tool{
					Type: "function",
					Function: functions.Function{
						Name:           t.Function.Name,
						Description:    t.Function.Description,
						Parameters:     params,
						ParameterOrder: order,
					},
				})
			}
		}
		b, _ := json.Marshal(chatTools)
		toolsJSON = string(b)
	}

	var toolChoiceJSON string
	if toolChoice != nil {
		b, _ := json.Marshal(toolChoice)
		toolChoiceJSON = string(b)
	}

	return toolsJSON, toolChoiceJSON
}

// routeTurn classifies this turn's prompt against the session's router
// LLM config and returns the candidate ModelConfig to dispatch against.
// Returns nil with no error when routing was attempted but the resolver
// signalled "no decision" — the caller falls back to the session
// default. Records the decision in the store using the realtime session
// id as the correlation id so the admin UI can group turn-by-turn
// decisions under one session row.
func (m *wrappedModel) routeTurn(ctx context.Context, req *schema.OpenAIRequest) (*config.ModelConfig, error) {
	if m.routerDeps == nil {
		return nil, nil
	}
	registry := m.routerDeps.Registry
	if registry == nil {
		registry = router.NewRegistry()
	}
	classifier, classifierErr := middleware.GetOrBuildClassifier(registry, m.LLMConfig, *m.routerDeps)
	if classifierErr != nil {
		xlog.Warn("realtime router: classifier unavailable — using fallback",
			"router_model", m.LLMConfig.Name, "error", classifierErr)
		classifier = nil
	}
	loader := func(name string) (*config.ModelConfig, error) {
		cfg, err := m.confLoader.LoadModelConfigFileByNameDefaultOptions(name, m.appConfig)
		if err != nil {
			return nil, err
		}
		resolved, _, err := m.confLoader.ResolveAlias(cfg)
		return resolved, err
	}
	probe := middleware.OpenAIProbeFromRequest(req)

	result, err := router.Resolve(ctx, m.LLMConfig, classifier, loader, probe)
	if err != nil {
		return nil, err
	}

	if m.routerStore != nil {
		_ = m.routerStore.Record(context.Background(), result.ToDecisionRecord(newRealtimeDecisionID(), m.routerSessionID, m.routerUserID, router.SourceRealtime))
	}
	return result.ChosenConfig, nil
}

func newRealtimeDecisionID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "rd_" + hex.EncodeToString(b[:])
}

func (m *wrappedModel) TTS(ctx context.Context, text, voice, language string) (string, *proto.Result, error) {
	var (
		out string
		res *proto.Result
	)
	err := m.stageCall(ctx, config.PipelineStageTTS, m.TTSConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		out, res, err = backend.ModelTTS(ctx, text, voice, language, "", maps.Clone(m.ttsParams), m.modelLoader, m.appConfig, *cfg)
		return err
	})
	return out, res, err
}

func (m *wrappedModel) setTTSParams(params map[string]string) {
	m.ttsParams = maps.Clone(params)
}

func (m *wrappedModel) TTSStream(ctx context.Context, text, voice, language string, onAudio func(pcm []byte, sampleRate int) error) error {
	return m.stageCall(ctx, config.PipelineStageTTS, m.TTSConfig, func(cfg *config.ModelConfig, commit func()) error {
		if !ttsBackendSupportsStreaming(cfg.Backend) {
			return status.Error(codes.Unimplemented, "TTS backend does not support streaming audio")
		}
		// Audio that reached the client cannot be taken back, so the first
		// chunk ends the retries.
		return ttsStream(ctx, m.modelLoader, m.appConfig, *cfg, text, voice, language, maps.Clone(m.ttsParams), func(pcm []byte, sr int) error {
			commit()
			return onAudio(pcm, sr)
		})
	})
}

// resolveClientRealtimeVoice resolves a voice that a client chose in
// session.update. The TTS backends that clone from a reference clip take a
// voice value as a file name, so a user who is not an administrator may not
// pass a path. A voice of the model configuration is the operator's choice and
// goes through resolveRealtimeVoice directly. Administrators and servers
// without accounts are unchanged.
func resolveClientRealtimeVoice(ctx context.Context, voice string, ttsConfig *config.ModelConfig, profiles *voiceprofile.Store, viewer voiceprofile.Viewer) (string, map[string]string, func(), error) {
	if !voiceprofile.IsReference(voice) && !viewer.Admin && voiceprofile.UnsafeVoice(voice) {
		return "", nil, nil, fmt.Errorf("voice must be a voice profile or a voice of the model, not a path")
	}
	return resolveRealtimeVoice(ctx, voice, ttsConfig, profiles, viewer)
}

func resolveRealtimeVoice(ctx context.Context, configuredVoice string, ttsConfig *config.ModelConfig, profiles *voiceprofile.Store, viewer voiceprofile.Viewer) (string, map[string]string, func(), error) {
	if !voiceprofile.IsReference(configuredVoice) {
		return configuredVoice, nil, func() {}, nil
	}
	profileID, valid := voiceprofile.ParseReference(configuredVoice)
	if !valid {
		return "", nil, nil, fmt.Errorf("invalid voice profile reference %q", configuredVoice)
	}
	if config.VoiceCloningForModel(ttsConfig) == nil {
		return "", nil, nil, fmt.Errorf("selected TTS model does not support reference-audio voice cloning")
	}
	if profiles == nil {
		return "", nil, nil, fmt.Errorf("voice profile store is unavailable")
	}
	profile, referencePath, release, err := profiles.LeaseAudioFor(ctx, viewer, profileID)
	if err != nil {
		if errors.Is(err, voiceprofile.ErrNotFound) {
			return "", nil, nil, fmt.Errorf("voice profile not found: %w", err)
		}
		return "", nil, nil, fmt.Errorf("resolve voice profile: %w", err)
	}
	return referencePath, map[string]string{"ref_text": profile.Transcript}, release, nil
}

func (m *wrappedModel) TranscribeStream(ctx context.Context, audio, language string, translate, diarize bool, prompt string, onDelta func(text string)) (*schema.TranscriptionResult, error) {
	var res *schema.TranscriptionResult
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, commit func()) error {
		var err error
		res, err = transcribeStream(ctx, m.modelLoader, *cfg, m.appConfig, audio, language, translate, diarize, prompt, func(s string) {
			commit()
			onDelta(s)
		})
		return err
	})
	return res, err
}

func (m *wrappedModel) TranscribeLive(ctx context.Context, language string, onEvent func(backend.LiveTranscriptionEvent)) (backend.LiveTranscriptionSession, error) {
	var live backend.LiveTranscriptionSession
	// Only opening the live session can move to the next target: once it is
	// open, events flow to the client for the rest of the utterance.
	err := m.stageCall(ctx, config.PipelineStageTranscription, m.TranscriptionConfig, func(cfg *config.ModelConfig, _ func()) error {
		var err error
		live, err = backend.ModelTranscriptionLive(ctx, language, m.modelLoader, *cfg, m.appConfig, onEvent, liveVoiceOptions(ctx, m.voiceRegistry, cfg)...)
		return err
	})
	return live, err
}

func (m *wrappedModel) PredictConfig() *config.ModelConfig {
	return m.LLMConfig
}

// scoreConfig resolves the classifier-mode scoring model: the explicit
// pipeline.classifier.model when set, else the pipeline LLM.
func (m *wrappedModel) scoreConfig() *config.ModelConfig {
	if m.ScoreConfig != nil {
		return m.ScoreConfig
	}
	return m.LLMConfig
}

// scoreStage is the pipeline stage that holds the scoring model.
func (m *wrappedModel) scoreStage() string {
	if m.ScoreConfig != nil {
		return stageClassifier
	}
	return config.PipelineStageLLM
}

// stageScorer scores through the failover plan of its stage, when it has one.
type stageScorer struct {
	model *wrappedModel
	stage string
	cfg   *config.ModelConfig
}

func (s *stageScorer) Score(ctx context.Context, prompt string, stablePrefixLen int, candidates []string) ([]backend.CandidateScore, error) {
	var out []backend.CandidateScore
	err := s.model.stageCall(ctx, s.stage, s.cfg, func(cfg *config.ModelConfig, _ func()) (err error) {
		out, err = backend.NewScorer(s.model.modelLoader, *cfg, s.model.appConfig).Score(ctx, prompt, stablePrefixLen, candidates)
		return err
	})
	return out, err
}

// classifierFor returns a ScoreClassifier for the given option set,
// reusing the previous one while options and normalization are unchanged
// (construction parses the scoring model's chat template).
func (m *wrappedModel) classifierFor(options []types.ClassifierOption, normalization string) (*router.ScoreClassifier, error) {
	scoreCfg := m.scoreConfig()
	if scoreCfg == nil || !scoreCfg.HasUsecases(config.FLAG_SCORE) {
		return nil, fmt.Errorf("classifier: scoring model must include score in known_usecases")
	}
	switch normalization {
	case "", router.ScoreNormalizationRaw, router.ScoreNormalizationMean:
	default:
		// NewScoreClassifier panics on unknown modes; session.update
		// validation should have rejected this — fail soft anyway.
		return nil, fmt.Errorf("classifier: unknown normalization %q", normalization)
	}
	if len(options) == 0 {
		return nil, fmt.Errorf("classifier: no options to score")
	}

	// A chain stage renders with the template of the target that serves now,
	// and builds the classifier again when that changes.
	stage := m.scoreStage()
	cfg := m.activeConfig(stage, scoreCfg)

	var key strings.Builder
	key.WriteString(normalization)
	key.WriteString("\x1f")
	key.WriteString(cfg.Name)
	for _, o := range options {
		key.WriteString("\x1f")
		key.WriteString(o.ID)
		key.WriteString("\x1e")
		// The policy description includes slot declarations, so keying on
		// it also invalidates the classifier when slots change.
		key.WriteString(classifierPolicyDescription(&o))
	}

	m.classifierMu.Lock()
	defer m.classifierMu.Unlock()
	if m.classifier != nil && m.classifierKey == key.String() {
		return m.classifier, nil
	}

	policies := make([]router.ScorePolicy, 0, len(options))
	for _, o := range options {
		if o.ID == "" || o.Description == "" {
			// NewScoreClassifier panics on these; validation upstream
			// should have caught them.
			return nil, fmt.Errorf("classifier: option with empty id or description")
		}
		policies = append(policies, router.ScorePolicy{Label: o.ID, Description: classifierPolicyDescription(&o)})
	}

	opts := router.ScoreClassifierOptions{
		// The memo cache stores only label sets — a hit would return an
		// empty distribution and blind the localai.classifier.result
		// event, so keep it off.
		CacheCap:      0,
		Normalization: normalization,
	}
	counter, window := cfg.Name, 0
	if cfg.ContextSize != nil {
		window = *cfg.ContextSize
	}
	if chain := m.chainConfig(m.confLoader, stage); chain != nil {
		// Any target can score: count through the chain, against the
		// smallest window.
		counter, window = chain.Name, chain.ChainContextSize()
	}
	if m.routerDeps != nil && m.routerDeps.TokenCounter != nil && window > 0 {
		opts.TokenCounter = m.routerDeps.TokenCounter(counter)
		opts.MaxContextTokens = window
	}
	for i := range options {
		if options[i].Tool != nil && len(options[i].Tool.Slots) > 0 {
			reserve := slotFillContextReserve(&options[i])
			if reserve > opts.CompletionReserveTokens {
				opts.CompletionReserveTokens = reserve
			}
		}
	}
	if m.evaluator != nil {
		if renderer := middleware.NewTemplateRenderer(m.evaluator, cfg); renderer != nil {
			opts.PromptRenderer = renderer
		} else {
			m.classifierWarn.Do(func() {
				xlog.Warn("realtime classifier: scoring model has no Go chat template; falling back to a generic ChatML envelope, which may be off-distribution",
					"model", cfg.Name)
			})
		}
	}
	if st := middleware.PickAssistantTurnEnd(cfg.StopWords, cfg.TemplateConfig.ChatMessage); st != "" {
		opts.StopToken = st
	}

	scorer := &stageScorer{model: m, stage: stage, cfg: cfg}
	m.classifier = router.NewScoreClassifier(policies, scorer, opts)
	m.classifierKey = key.String()
	return m.classifier, nil
}

// PrewarmClassifier primes the scoring backend's prompt cache for a newly
// registered option list so the first real turns don't pay the prefill.
// One throwaway score prefills the new option-list prompt and declares the
// per-turn probe boundary, leaving the backend a rewind point (a KV
// checkpoint on hybrid/recurrent models, which cannot rewind arbitrarily)
// at the stable prefix every subsequent turn reuses.
// Best-effort: errors are logged, never surfaced.
func (m *wrappedModel) PrewarmClassifier(ctx context.Context, options []types.ClassifierOption, normalization string) {
	classifier, err := m.classifierFor(options, normalization)
	if err != nil {
		xlog.Debug("realtime classifier: prewarm skipped", "error", err)
		return
	}
	m.classifierMu.Lock()
	key := m.classifierKey
	m.classifierMu.Unlock()

	m.prewarmMu.Lock()
	defer m.prewarmMu.Unlock()
	if m.prewarmPending == nil {
		m.prewarmPending = make(map[string]bool)
	}
	if m.prewarmPending[key] {
		return
	}
	m.prewarmPending[key] = true
	m.prewarmQueue = append(m.prewarmQueue, prewarmJob{classifier: classifier, key: key, options: len(options)})
	if !m.prewarmActive {
		m.prewarmActive = true
		go m.prewarmWorker()
	}
}

type prewarmJob struct {
	classifier *router.ScoreClassifier
	key        string
	options    int
}

// prewarmWorker drains queued warms one at a time, in order. One
// throwaway score per list is enough: the scoring call itself plants the
// backend's reuse point at the stable-prefix boundary it declares, so
// the real turns that follow restore from it no matter how their probe
// differs. The worker exits when the queue drains and restarts on the
// next registration.
func (m *wrappedModel) prewarmWorker() {
	for {
		m.prewarmMu.Lock()
		if len(m.prewarmQueue) == 0 {
			m.prewarmActive = false
			m.prewarmMu.Unlock()
			return
		}
		job := m.prewarmQueue[0]
		m.prewarmQueue = m.prewarmQueue[1:]
		m.prewarmMu.Unlock()

		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		const probe = "warmup"
		_, err := job.classifier.Classify(ctx, router.Probe{Prompt: probe, Messages: []string{probe}})
		cancel()
		if err != nil {
			xlog.Warn("realtime classifier: prewarm scoring failed", "error", err)
		} else {
			xlog.Debug("realtime classifier: prewarmed scoring prompt cache",
				"options", job.options, "latency_ms", time.Since(start).Milliseconds())
		}
		m.prewarmMu.Lock()
		delete(m.prewarmPending, job.key)
		m.prewarmMu.Unlock()
	}
}

func (m *wrappedModel) ClassifyTurn(ctx context.Context, messages schema.Messages, options []types.ClassifierOption, normalization string) ([]router.LabelScore, error) {
	classifier, err := m.classifierFor(options, normalization)
	if err != nil {
		return nil, err
	}
	decision, err := classifier.Classify(ctx, classifierProbe(messages))
	if err != nil {
		return nil, err
	}
	// LabelScores is in policy-declaration order, which mirrors option
	// order by construction.
	if len(decision.LabelScores) != len(options) {
		return nil, fmt.Errorf("classifier: got %d scores for %d options", len(decision.LabelScores), len(options))
	}
	return decision.LabelScores, nil
}

// FillToolArguments runs the hybrid slot-fill completion: the exact prompt
// the classifier scored (rendered by the same, cached ScoreClassifier — so
// the backend's prompt cache is warm) continued by the chosen route JSON
// re-opened at its first slot, with a grammar pinning everything but the
// slot values. Deterministic (temperature 0), a couple dozen tokens at
// most.
func (m *wrappedModel) FillToolArguments(ctx context.Context, messages schema.Messages, options []types.ClassifierOption, normalization string, chosen *types.ClassifierOption) (string, map[string]string, error) {
	if chosen == nil || chosen.Tool == nil || len(chosen.Tool.Slots) == 0 {
		return "", nil, fmt.Errorf("classifier: option has no slots to fill")
	}
	slots := chosen.Tool.Slots
	classifier, err := m.classifierFor(options, normalization)
	if err != nil {
		return "", nil, err
	}
	prompt, err := classifier.SlotFillPrompt(ctx, classifierProbe(messages), chosen.ID, slots[0].Name)
	if err != nil {
		return "", nil, err
	}

	// The scoring config, narrowed to a deterministic constrained
	// completion. The completion usecase must be declared alongside score
	// — bootstrap-style configs use known_usecases: [chat, completion,
	// score].
	if !m.scoreConfig().HasUsecases(config.FLAG_COMPLETION) {
		return "", nil, fmt.Errorf("classifier: slot filling requires completion in the scoring model's known_usecases")
	}
	grammar := slotFillGrammar(slots)
	maxTokens := slotFillMaxTokens(slots)
	temperature := 0.0
	var resp backend.LLMResponse
	err = m.stageCall(ctx, m.scoreStage(), m.scoreConfig(), func(served *config.ModelConfig, _ func()) error {
		cfg := *served
		cfg.Grammar = grammar
		cfg.Maxtokens = &maxTokens
		cfg.Temperature = &temperature
		fn, err := backend.ModelInference(ctx, prompt, nil, nil, nil, nil, m.modelLoader, &cfg, m.confLoader, m.appConfig, nil, "", "", nil, nil, nil, nil)
		if err != nil {
			return err
		}
		resp, err = fn()
		return err
	})
	if err != nil {
		return "", nil, fmt.Errorf("classifier: slot fill inference: %w", err)
	}
	values, err := parseSlotValues(chosen.ID, slots[0].Name, resp.Response, slots)
	if err != nil {
		return "", nil, err
	}
	args, err := chosen.Tool.SpliceArguments(values)
	if err != nil {
		return "", nil, err
	}
	return args, values, nil
}

func (m *wrappedModel) Warmup(ctx context.Context) error {
	stages := []backend.PreloadStage{
		{Role: config.PipelineStageVAD, Cfg: m.VADConfig},
		{Role: config.PipelineStageTranscription, Cfg: m.TranscriptionConfig},
		{Role: config.PipelineStageLLM, Cfg: m.LLMConfig},
		{Role: config.PipelineStageTTS, Cfg: m.TTSConfig},
		{Role: config.PipelineStageSoundDetection, Cfg: m.SoundDetectionConfig},
	}
	// The scoring model is a separate stage only when it isn't the LLM.
	if m.ScoreConfig != nil && m.ScoreConfig != m.LLMConfig {
		stages = append(stages, backend.PreloadStage{Role: stageClassifier, Cfg: m.ScoreConfig})
	}
	return m.warmStages(ctx, m.modelLoader, m.appConfig, stages)
}

// wavStreamHeaderBytes is the size of the WAV header that backend.ModelTTSStream
// emits as its first audio callback; the sample rate lives at byte offset 24.
const wavStreamHeaderBytes = 44

// ttsStream adapts backend.ModelTTSStream (which emits a WAV stream: a 44-byte
// header carrying the sample rate, then raw PCM) to the realtime onAudio
// callback, which wants raw PCM plus the sample rate. The header is buffered
// until complete, the sample rate is read from it, and subsequent bytes are
// forwarded as PCM.
func ttsStream(ctx context.Context, ml *model.ModelLoader, appConfig *config.ApplicationConfig, ttsConfig config.ModelConfig, text, voice, language string, params map[string]string, onAudio func(pcm []byte, sampleRate int) error) error {
	var header []byte
	headerDone := false
	sampleRate := 0
	return backend.ModelTTSStream(ctx, text, voice, language, "", params, ml, appConfig, ttsConfig, func(b []byte) error {
		if headerDone {
			if len(b) == 0 {
				return nil
			}
			return onAudio(b, sampleRate)
		}
		header = append(header, b...)
		if len(header) < wavStreamHeaderBytes {
			return nil
		}
		sampleRate = int(binary.LittleEndian.Uint32(header[24:28]))
		headerDone = true
		if len(header) > wavStreamHeaderBytes {
			return onAudio(header[wavStreamHeaderBytes:], sampleRate)
		}
		return nil
	})
}

// transcribeStream adapts backend.ModelTranscriptionStream to the realtime
// onDelta callback, returning the final aggregated transcription result.
func transcribeStream(ctx context.Context, ml *model.ModelLoader, transcriptionConfig config.ModelConfig, appConfig *config.ApplicationConfig, audio, language string, translate, diarize bool, prompt string, onDelta func(text string)) (*schema.TranscriptionResult, error) {
	var final *schema.TranscriptionResult
	err := backend.ModelTranscriptionStream(ctx, backend.TranscriptionRequest{
		Audio:     audio,
		Language:  language,
		Translate: translate,
		Diarize:   diarize,
		Prompt:    prompt,
	}, ml, transcriptionConfig, appConfig, func(chunk backend.TranscriptionStreamChunk) {
		if chunk.Delta != "" {
			onDelta(chunk.Delta)
		}
		if chunk.Final != nil {
			final = chunk.Final
		}
	})
	if err != nil {
		return nil, err
	}
	return final, nil
}

// modelSoundDetection runs sound-event classification against the session's
// sound-classification model config, mirroring how Transcribe dispatches to
// the transcription backend. Returns an error when no sound-detection model is
// configured for the session.
func modelSoundDetection(ctx context.Context, ml *model.ModelLoader, appConfig *config.ApplicationConfig, soundConfig *config.ModelConfig, audio string, topK int, threshold float32) (*schema.SoundClassificationResult, error) {
	if soundConfig == nil {
		return nil, fmt.Errorf("sound detection is not configured for this session")
	}
	return backend.ModelSoundDetection(ctx, backend.SoundDetectionRequest{
		Audio:     audio,
		TopK:      int32(topK),
		Threshold: threshold,
	}, ml, *soundConfig, appConfig)
}

// loadSoundDetectionConfig resolves the optional sound-classification model
// config named by pipeline.sound_detection. Returns (nil, nil) when no model
// is configured so sound detection stays additive and never blocks session
// setup.
func loadSoundDetectionConfig(pipeline *config.Pipeline, cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig) (*config.ModelConfig, error) {
	if pipeline.SoundDetection == "" {
		return nil, nil
	}
	cfg, err := cl.LoadResolvedModelConfig(pipeline.SoundDetection, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
	if err != nil {
		return nil, fmt.Errorf("failed to load sound detection config: %w", err)
	}
	if valid, _ := cfg.Validate(); !valid {
		return nil, fmt.Errorf("failed to validate sound detection config %q", pipeline.SoundDetection)
	}
	return cfg, nil
}

func newTranscriptionOnlyModel(pipeline *config.Pipeline, cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, fm *failover.Manager) (Model, *config.ModelConfig, error) {
	sr := newStageRouter(fm, cl, ml, appConfig)
	cfgVAD, err := cl.LoadResolvedModelConfig(pipeline.VAD, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
	if err == nil {
		cfgVAD, err = sr.resolveStage(config.PipelineStageVAD, cfgVAD)
	}
	if err != nil {

		return nil, nil, fmt.Errorf("failed to load backend config: %w", err)
	}

	if valid, _ := cfgVAD.Validate(); !valid {
		return nil, nil, fmt.Errorf("failed to validate config: %w", err)
	}

	cfgSST, err := cl.LoadResolvedModelConfig(pipeline.Transcription, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
	if err == nil {
		cfgSST, err = sr.resolveStage(config.PipelineStageTranscription, cfgSST)
	}
	if err != nil {

		return nil, nil, fmt.Errorf("failed to load backend config: %w", err)
	}

	if valid, _ := cfgSST.Validate(); !valid {
		return nil, nil, fmt.Errorf("failed to validate config: %w", err)
	}

	cfgSound, err := loadSoundDetectionConfig(pipeline, cl, ml, appConfig)
	if err == nil {
		cfgSound, err = sr.resolveStage(config.PipelineStageSoundDetection, cfgSound)
	}
	if err != nil {
		return nil, nil, err
	}

	return &transcriptOnlyModel{
		TranscriptionConfig:  cfgSST,
		VADConfig:            cfgVAD,
		SoundDetectionConfig: cfgSound,

		confLoader:  cl,
		modelLoader: ml,
		appConfig:   appConfig,
		stageRouter: sr,
	}, cfgSST, nil
}

// newSoundDetectionOnlyModel builds a realtime model that only does sound-event
// classification: no VAD, transcription, LLM or TTS stages are loaded. Used for
// a sound-detection-only realtime session, which activates on sounds (not
// speech) and is driven by client-side windowing (turn_detection none +
// input_audio_buffer.commit) rather than the voice VAD loop.
func newSoundDetectionOnlyModel(pipeline *config.Pipeline, cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, fm *failover.Manager) (Model, error) {
	sr := newStageRouter(fm, cl, ml, appConfig)
	cfgSound, err := loadSoundDetectionConfig(pipeline, cl, ml, appConfig)
	if err == nil {
		cfgSound, err = sr.resolveStage(config.PipelineStageSoundDetection, cfgSound)
	}
	if err != nil {
		return nil, err
	}
	if cfgSound == nil {
		return nil, fmt.Errorf("a sound-only realtime session requires pipeline.sound_detection")
	}
	return &transcriptOnlyModel{
		SoundDetectionConfig: cfgSound,
		confLoader:           cl,
		modelLoader:          ml,
		appConfig:            appConfig,
		stageRouter:          sr,
	}, nil
}

// RealtimeRoutingContext is the bundle of routing dependencies the
// realtime pipeline needs to consult router.Resolve per turn. nil-safe:
// passing nil skips routing entirely and preserves the historical "one
// LLM for the whole session" behaviour.
type RealtimeRoutingContext struct {
	Deps      *middleware.ClassifierDeps
	Store     router.DecisionStore
	SessionID string
	UserID    string
	// Failover resolves pipeline stages that name a failover chain.
	Failover *failover.Manager
	// VoiceRegistry holds the voices registered through /v1/voice/register.
	VoiceRegistry voicerecognition.Registry
}

// buildRealtimeRoutingContext assembles the routing dependencies the
// realtime pipeline needs from the application container. Returns nil
// when no Application is wired (tests, stripped builds) — that path
// leaves wrappedModel.Predict on the historical "no routing" path
// instead of failing at session start.
func buildRealtimeRoutingContext(a *application.Application, sessionID string) *RealtimeRoutingContext {
	if a == nil {
		return nil
	}
	deps := middleware.NewClassifierDeps(a)
	userID := ""
	if u := a.FallbackUser(); u != nil {
		userID = u.ID
	}
	return &RealtimeRoutingContext{
		Deps:      &deps,
		Store:     a.RouterDecisions(),
		SessionID: sessionID,
		UserID:    userID,
		Failover:  a.FailoverManager(),

		VoiceRegistry: a.VoiceRegistry(),
	}
}

// returns and loads either a wrapped model or a model that support audio-to-audio
func newModel(pipeline *config.Pipeline, cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, evaluator *templates.Evaluator, routing *RealtimeRoutingContext) (Model, error) {
	xlog.Debug("Creating new model pipeline model", "pipeline", pipeline)

	// A stage that names a failover chain is resolved on every call. Here it
	// takes the chain's active target, so everything that inspects stage
	// configs at session start (voice, reasoning, templates) sees a real model.
	var fm *failover.Manager
	if routing != nil {
		fm = routing.Failover
	}
	sr := newStageRouter(fm, cl, ml, appConfig)
	resolveStage := sr.resolveStage

	if pipeline.IsAnyToAny() {
		return newAnyToAnyModel(pipeline, cl, ml, appConfig, sr)
	}

	// The VAD slot is optional: without it the client commits each turn.
	var cfgVAD *config.ModelConfig
	var err error
	if pipeline.VAD != "" {
		cfgVAD, err = cl.LoadResolvedModelConfig(pipeline.VAD, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
		if err == nil {
			cfgVAD, err = resolveStage(config.PipelineStageVAD, cfgVAD)
		}
		if err != nil {

			return nil, fmt.Errorf("failed to load backend config: %w", err)
		}

		if valid, _ := cfgVAD.Validate(); !valid {
			return nil, fmt.Errorf("failed to validate config: %w", err)
		}
	}

	// TODO: Do we always need a transcription model? It can be disabled. Note that any-to-any instruction following models don't transcribe as such, so if transcription is required it is a separate process
	cfgSST, err := cl.LoadResolvedModelConfig(pipeline.Transcription, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
	if err == nil {
		cfgSST, err = resolveStage(config.PipelineStageTranscription, cfgSST)
	}
	if err != nil {

		return nil, fmt.Errorf("failed to load backend config: %w", err)
	}

	if valid, _ := cfgSST.Validate(); !valid {
		return nil, fmt.Errorf("failed to validate config: %w", err)
	}

	xlog.Debug("Loading a wrapped model")

	// Otherwise we want to return a wrapped model, which is a "virtual" model that re-uses other models to perform operations
	cfgLLM, err := cl.LoadResolvedModelConfig(pipeline.LLM, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
	if err == nil {
		cfgLLM, err = resolveStage(config.PipelineStageLLM, cfgLLM)
	}
	if err != nil {

		return nil, fmt.Errorf("failed to load backend config: %w", err)
	}

	if valid, _ := cfgLLM.Validate(); !valid {
		return nil, fmt.Errorf("failed to validate config: %w", err)
	}

	// Let the pipeline set the LLM's reasoning effort and force thinking off
	// (cfgLLM is a per-session copy). disable_thinking applies after the effort.
	pipelineCopy := *pipeline
	tuneLLM := func(cfg *config.ModelConfig) {
		applyPipelineReasoning(cfg, pipelineCopy)
		applyPipelineThinking(cfg, pipelineCopy)
	}
	tuneLLM(cfgLLM)

	cfgTTS, err := cl.LoadResolvedModelConfig(pipeline.TTS, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
	if err == nil {
		cfgTTS, err = resolveStage(config.PipelineStageTTS, cfgTTS)
	}
	if err != nil {

		return nil, fmt.Errorf("failed to load backend config: %w", err)
	}

	if valid, _ := cfgTTS.Validate(); !valid {
		return nil, fmt.Errorf("failed to validate config: %w", err)
	}

	cfgSound, err := loadSoundDetectionConfig(pipeline, cl, ml, appConfig)
	if err == nil {
		cfgSound, err = resolveStage(config.PipelineStageSoundDetection, cfgSound)
	}
	if err != nil {
		return nil, err
	}

	// Classifier mode scores on its own model config when one is named;
	// otherwise ClassifyTurn falls back to the LLM config at call time
	// (so a client can enable classification via session.update even
	// when the pipeline block is absent).
	var cfgScore *config.ModelConfig
	if pipeline.Classifier != nil && pipeline.Classifier.Model != "" {
		cfgScore, err = cl.LoadResolvedModelConfig(pipeline.Classifier.Model, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
		if err != nil {
			return nil, fmt.Errorf("failed to load classifier scoring config: %w", err)
		}
		if cfgScore, err = sr.resolveStage(stageClassifier, cfgScore); err != nil {
			return nil, fmt.Errorf("failed to load classifier scoring config: %w", err)
		}
		if valid, err := cfgScore.Validate(); !valid {
			return nil, fmt.Errorf("failed to validate classifier scoring config: %w", err)
		}
		if !cfgScore.HasUsecases(config.FLAG_SCORE) {
			return nil, fmt.Errorf("pipeline classifier: scoring model %q must declare known_usecases: [score]", cfgScore.Name)
		}
	}
	if pipeline.Classifier != nil && pipeline.Classifier.Enabled {
		effectiveScore := cfgScore
		if effectiveScore == nil {
			effectiveScore = cfgLLM
		}
		if effectiveScore.HasRouter() {
			// A router model has no concrete backend to score on — the
			// per-turn routing decision happens at Predict time, after
			// classification would already have run.
			return nil, fmt.Errorf("pipeline classifier: llm %q is a router model; set pipeline.classifier.model to a concrete scoring model", cfgLLM.Name)
		}
		if !effectiveScore.HasUsecases(config.FLAG_SCORE) {
			return nil, fmt.Errorf("pipeline classifier: scoring model %q must declare known_usecases: [score]", effectiveScore.Name)
		}
	}

	wm := &wrappedModel{
		TTSConfig:            cfgTTS,
		TranscriptionConfig:  cfgSST,
		LLMConfig:            cfgLLM,
		VADConfig:            cfgVAD,
		SoundDetectionConfig: cfgSound,
		ScoreConfig:          cfgScore,

		confLoader:  cl,
		modelLoader: ml,
		appConfig:   appConfig,
		evaluator:   evaluator,

		stageRouter: sr,
		tuneLLM:     tuneLLM,
	}
	if routing != nil {
		wm.routerDeps = routing.Deps
		wm.routerStore = routing.Store
		wm.routerSessionID = routing.SessionID
		wm.routerUserID = routing.UserID
		wm.voiceRegistry = routing.VoiceRegistry
	}
	return wm, nil
}

// newAnyToAnyModel resolves the configs of a speech-to-speech session. The
// model itself is pipeline.llm; transcription defaults to it as well, and the
// VAD stays optional.
func newAnyToAnyModel(pipeline *config.Pipeline, cl *config.ModelConfigLoader, ml *model.ModelLoader, appConfig *config.ApplicationConfig, sr stageRouter) (Model, error) {
	load := func(stage, name string) (*config.ModelConfig, error) {
		cfg, err := cl.LoadResolvedModelConfig(name, ml.ModelPath, appConfig.ToConfigLoaderOptions()...)
		if err == nil {
			cfg, err = sr.resolveStage(stage, cfg)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to load %s config %q: %w", stage, name, err)
		}
		if valid, verr := cfg.Validate(); !valid {
			return nil, fmt.Errorf("failed to validate %s config %q: %w", stage, name, verr)
		}
		return cfg, nil
	}

	cfgLLM, err := load(config.PipelineStageLLM, pipeline.LLM)
	if err != nil {
		return nil, err
	}
	var cfgVAD *config.ModelConfig
	if pipeline.VAD != "" {
		if cfgVAD, err = load(config.PipelineStageVAD, pipeline.VAD); err != nil {
			return nil, err
		}
	}
	cfgSST := cfgLLM
	if pipeline.Transcription != "" && pipeline.Transcription != pipeline.LLM {
		if cfgSST, err = load(config.PipelineStageTranscription, pipeline.Transcription); err != nil {
			return nil, err
		}
	}
	return &anyToAnyModel{
		LLMConfig:           cfgLLM,
		VADConfig:           cfgVAD,
		TranscriptionConfig: cfgSST,
		confLoader:          cl,
		modelLoader:         ml,
		appConfig:           appConfig,
		stageRouter:         sr,
	}, nil
}

// liveVoiceOptions selects the registered voices a live session may name speakers
// with. It stays empty without a speaker_model or speaker_component, or a voice registry.
func liveVoiceOptions(ctx context.Context, registry voicerecognition.Registry, cfg *config.ModelConfig) []backend.LiveOption {
	voices := selectKnownVoices(ctx, "live transcription", cfg.Options, registry)
	if len(voices) == 0 {
		return nil
	}
	return []backend.LiveOption{backend.WithKnownVoices(voices)}
}

// SupportsTTSLive selects the native persistent-input path explicitly. Other
// engines retain their existing whole-text or clause synthesis behaviour.
func (m *wrappedModel) SupportsTTSLive() bool {
	return m.TTSConfig != nil && m.TTSConfig.Backend == "qwen3-tts-cpp"
}
func (m *wrappedModel) TTSLive(ctx context.Context, text <-chan string, voice, language string, onAudio func([]byte, int) error) error {
	return m.stageCall(ctx, config.PipelineStageTTS, m.TTSConfig, func(cfg *config.ModelConfig, commit func()) error {
		// Text is consumed once. Retrying a session would omit consumed input or
		// duplicate speech already heard, so fallback ends before consuming it.
		commit()
		var header []byte
		rate := 0
		return backend.ModelTTSLive(ctx, text, voice, language, maps.Clone(m.ttsParams), m.modelLoader, m.appConfig, *cfg, func(b []byte) error {
			if rate != 0 {
				return onAudio(b, rate)
			}
			header = append(header, b...)
			if len(header) < wavStreamHeaderBytes {
				return nil
			}
			if string(header[:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
				return fmt.Errorf("invalid live TTS WAV header")
			}
			rate = int(binary.LittleEndian.Uint32(header[24:28]))
			if rate == 0 {
				return fmt.Errorf("invalid live TTS sample rate")
			}
			if len(header) > wavStreamHeaderBytes {
				return onAudio(header[wavStreamHeaderBytes:], rate)
			}
			header = nil
			return nil
		})
	})
}

// SupportsTTSStream avoids probing unary-only engines through the legacy
// streaming RPC. Unknown backends retain their existing streaming probe.
func (m *wrappedModel) SupportsTTSStream() bool {
	if m.isChainStage(config.PipelineStageTTS) || m.TTSConfig == nil {
		return true
	}
	return ttsBackendSupportsStreaming(m.TTSConfig.Backend)
}

func ttsBackendSupportsStreaming(backend string) bool {
	capability := config.GetBackendCapability(backend)
	return capability == nil || slices.Contains(capability.GRPCMethods, config.MethodTTSStream)
}
