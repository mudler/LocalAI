package backend

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/mudler/xlog"

	"github.com/mudler/LocalAI/core/config"
	"github.com/mudler/LocalAI/core/schema"
	"github.com/mudler/LocalAI/core/services/galleryop"
	"github.com/mudler/LocalAI/core/telemetry"
	"github.com/mudler/LocalAI/core/templates"
	"github.com/mudler/LocalAI/core/trace"

	"github.com/mudler/LocalAI/core/gallery"
	"github.com/mudler/LocalAI/pkg/distributedhdr"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
	model "github.com/mudler/LocalAI/pkg/model"
	"github.com/mudler/LocalAI/pkg/utils"
)

type LLMResponse struct {
	Response    string // should this be []byte?
	Usage       TokenUsage
	AudioOutput string
	// Audio is the PCM the backend returned next to the text (raw signed
	// 16-bit little-endian mono, see Reply.audio_sample_rate), concatenated
	// over all replies of the prediction.
	Audio           []byte
	AudioSampleRate int
	Logprobs        *schema.Logprobs   // Logprobs from the backend response
	ChatDeltas      []*proto.ChatDelta // Pre-parsed tool calls/content from C++ autoparser
}

type TokenUsage struct {
	Prompt                 int
	Completion             int
	CachedTokens           int // prompt tokens served from the backend KV/prompt cache
	TimingPromptProcessing float64
	TimingTokenGeneration  float64
	ChatDeltas             []*proto.ChatDelta // per-chunk deltas from C++ autoparser (only set during streaming)

	// Audio and AudioSampleRate carry the PCM of the current reply while
	// streaming (raw signed 16-bit little-endian mono). Like ChatDeltas they
	// describe one chunk and are empty on the next.
	Audio           []byte
	AudioSampleRate int
}

// ApplyReply copies token counts, timings and cached prompt tokens from a
// backend Reply. Streaming always overwrites prompt/completion; callers that
// already counted tokens (the non-streaming Predict path) pass
// overwriteCounts=false so a prior tokenize result is kept.
func (u *TokenUsage) ApplyReply(reply *proto.Reply, overwriteCounts bool) {
	if reply == nil {
		return
	}
	if overwriteCounts || u.Prompt == 0 {
		u.Prompt = int(reply.GetPromptTokens())
	}
	if overwriteCounts || u.Completion == 0 {
		u.Completion = int(reply.GetTokens())
	}
	u.TimingTokenGeneration = reply.GetTimingTokenGeneration()
	u.TimingPromptProcessing = reply.GetTimingPromptProcessing()
	u.CachedTokens = int(reply.GetCachedTokens())
}

func needsThinkingProbe(c *config.ModelConfig) bool {
	return c.TemplateConfig.UseTokenizerTemplate &&
		(c.ReasoningConfig.DisableReasoning == nil ||
			c.ReasoningConfig.DisableReasoningTagPrefill == nil)
}

// needsMediaMarkerProbe reports whether ModelInference should ask the backend
// for its multimodal media marker after Load. MediaMarker is process-scoped:
// llama.cpp may pick a new random marker on each server launch (#12246 /
// ggml-org/llama.cpp#21962). A non-empty value cached on the model config from
// a previous process is therefore not trustworthy after a cold Load — re-probe
// whenever the slot is empty or the model was not already resident.
func needsMediaMarkerProbe(mediaMarker string, modelAlreadyLoaded bool) bool {
	return mediaMarker == "" || !modelAlreadyLoaded
}

// metadataProbeDue reports whether ModelInference reads the model metadata
// from the backend after Load.
//
// Only llama.cpp backends answer the probe; for the others it reads nothing
// and writes back what the config already holds, so it is skipped. A
// reasoning slot that is still empty is probed until the probe fills it, as
// before. The media marker is probed after a cold Load and while it is empty,
// except on a running instance that answered the probe already: it answers
// the same way for the rest of its life, so a text model, whose marker stays
// empty, no longer pays a ModelMetadata round trip on every request.
func metadataProbeDue(c *config.ModelConfig, loaded *model.Model) bool {
	if !config.IsLlamaCppBackend(c.Backend) {
		return false
	}
	if needsThinkingProbe(c) {
		return true
	}
	if loaded != nil && loaded.MetadataProbed() {
		return false
	}
	return needsMediaMarkerProbe(c.MediaMarker, loaded != nil)
}

// persistProbedReasoning writes the post-probe reasoning slots (and media
// marker) from probed back into the loader's persisted config for modelName,
// skipping any reasoning slot the probe was not actually allowed to fill.
// persistDisableReasoning/persistDisableTagPrefill must be snapshotted from
// probed's reasoning slots *before* the probe ran: a slot that already
// carried a value at that point was populated by request-time
// ApplyReasoningEffort, not by backend detection, and persisting it would
// masquerade as an operator's explicit reasoning.disable (see #10622).
func persistProbedReasoning(cl *config.ModelConfigLoader, modelName string, probed *config.ModelConfig, persistDisableReasoning, persistDisableTagPrefill bool) {
	cl.UpdateModelConfig(modelName, func(cfg *config.ModelConfig) {
		if persistDisableReasoning {
			cfg.ReasoningConfig.DisableReasoning = probed.ReasoningConfig.DisableReasoning
		}
		if persistDisableTagPrefill {
			cfg.ReasoningConfig.DisableReasoningTagPrefill = probed.ReasoningConfig.DisableReasoningTagPrefill
		}
		if probed.MediaMarker != "" {
			cfg.MediaMarker = probed.MediaMarker
		}
	})
}

// HasChatDeltaContent returns true if any chat delta carries content or reasoning text.
// Used to decide whether to prefer C++ autoparser deltas over Go-side tag extraction.
func (t TokenUsage) HasChatDeltaContent() bool {
	for _, d := range t.ChatDeltas {
		if d.Content != "" || d.ReasoningContent != "" {
			return true
		}
	}
	return false
}

// ChatDeltaReasoningAndContent extracts accumulated reasoning and content from chat deltas.
func (t TokenUsage) ChatDeltaReasoningAndContent() (reasoning, content string) {
	for _, d := range t.ChatDeltas {
		content += d.Content
		reasoning += d.ReasoningContent
	}
	return reasoning, content
}

// modelListed reports whether galleryop.ListModels with SKIP_ALWAYS lists
// modelName. That list holds the name of every loaded config, so a config of
// that name answers it without building the list, which copies every config
// for every request.
func modelListed(cl *config.ModelConfigLoader, loader *model.ModelLoader, modelName string) (bool, error) {
	if cl.HasModelConfig(modelName) {
		return true, nil
	}
	modelNames, err := galleryop.ListModels(cl, loader, nil, galleryop.SKIP_ALWAYS)
	if err != nil {
		return false, err
	}
	return slices.Contains(modelNames, modelName), nil
}

// mergeLogitBias combines the logit_bias of the model config with the one of the
// request. The request wins for a token id that both name. It returns a new map,
// because the config map is shared between requests.
func mergeLogitBias(model, request map[string]float64) map[string]float64 {
	merged := make(map[string]float64, len(model)+len(request))
	maps.Copy(merged, model)
	maps.Copy(merged, request)
	return merged
}

// ModelInferenceFunc is a test-friendly indirection to call model inference logic.
// Tests can override this variable to provide a stub implementation.
var ModelInferenceFunc = ModelInference

func ModelInference(ctx context.Context, s string, messages schema.Messages, images, videos, audios []string, loader *model.ModelLoader, c *config.ModelConfig, cl *config.ModelConfigLoader, o *config.ApplicationConfig, tokenCallback func(string, TokenUsage) bool, tools string, toolChoice string, logprobs *int, topLogprobs *int, logitBias map[string]float64, metadata map[string]string) (func() (LLMResponse, error), error) {
	modelFile := c.Model

	// Timestamp the first streamed token so the trace can report time to
	// first token. Only worth doing when spans are actually exported; the
	// callback runs per token, and a no-op wrapper there would be pure
	// overhead on every streaming request.
	var firstTokenAt atomic.Int64
	if tokenCallback != nil && telemetry.Enabled() {
		userTokenCallback := tokenCallback
		tokenCallback = func(token string, usage TokenUsage) bool {
			if firstTokenAt.Load() == 0 {
				firstTokenAt.Store(time.Now().UnixNano())
			}
			return userTokenCallback(token, usage)
		}
	}

	// Check if the modelFile exists, if it doesn't try to load it from the gallery
	if o.AutoloadGalleries { // experimental
		modelName := c.Name
		if modelName == "" {
			modelName = c.Model
		}
		listed, err := modelListed(cl, loader, modelName)
		if err != nil {
			return nil, err
		}
		if !listed {
			utils.ResetDownloadTimers()
			// if we failed to load the model, we try to download it
			err := gallery.InstallModelFromGallery(ctx, o.Galleries, o.BackendGalleries, o.SystemState, loader, modelName, gallery.GalleryModel{}, utils.DisplayDownloadFunction, o.EnforcePredownloadScans, o.AutoloadBackendGalleries, o.RequireBackendIntegrity, gallery.WithArtifactMaterializer(o.ModelArtifactMaterializer))
			if err != nil {
				xlog.Error("failed to install model from gallery", "error", err, "model", modelFile)
				//return nil, err
			}
		}
	}

	// Make the rendered prompt's prefix chain available to the distributed router
	// for prefix-cache-aware node selection. No-op in single-process mode. The
	// model id MUST match the id ModelOptions feeds to model.WithModelID, so both
	// use the shared config.ModelConfig.ModelID() helper (Name with a fallback to
	// Model) or the chain salt and the tracking key would diverge.
	//
	// s is empty for UseTokenizerTemplate models (the backend tokenizes the
	// structured messages itself), so fall back to a prefix-stable serialization
	// of the messages - otherwise prefix routing would silently degrade to
	// round-robin for the bulk of modern chat models.
	chainSource := s
	if chainSource == "" {
		chainSource = messagesPrefixSource(messages)
	}
	ctx = distributedhdr.MaybeWithPrefixChain(ctx, c.ModelID(), chainSource)
	ctx = withPromptCacheHint(ctx, *c, o, chainSource)

	opts := ModelOptions(*c, o, model.WithContext(ctx))
	// Snapshot residency before Load so a cold start (eviction + re-spawn) still
	// re-probes MediaMarker even when a previous process's marker is cached on
	// the config (#12246). Load itself may cache-hit; the flag must reflect the
	// pre-Load state.
	loaded := loader.CheckIsLoaded(c.ModelID())
	inferenceModel, err := loader.Load(opts...)
	if err != nil {
		recordModelLoadFailure(o, c.Name, c.Backend, err, map[string]any{"model_file": modelFile})
		return nil, err
	}

	// Probe the backend for model-scoped metadata after LoadModel succeeds.
	// Two signals are captured: thinking-mode detection (only meaningful when the
	// tokenizer template path is active) and the multimodal media marker (needed
	// by custom chat templates so markers line up with what mtmd expects).
	// Thinking slots are probed only while empty; the media marker is also
	// re-probed after a cold Load because llama.cpp randomizes it per process.
	if metadataProbeDue(c, loaded) {
		modelOpts := grpcModelOpts(*c, o.SystemState.Model.ModelsPath)
		// DetectThinkingSupportFromBackend only fills reasoning slots that are
		// still nil, so a slot that already carries a value here was populated by
		// request-time ApplyReasoningEffort (e.g. a `reasoning_effort: none`
		// default), not by backend detection. Persisting such a request-scoped
		// value would masquerade as an operator's explicit reasoning.disable and
		// permanently defeat future per-request reasoning_effort overrides
		// (see #10622). Only persist the slots the probe is actually allowed to
		// fill.
		persistDisableReasoning := c.ReasoningConfig.DisableReasoning == nil
		persistDisableTagPrefill := c.ReasoningConfig.DisableReasoningTagPrefill == nil
		if config.DetectThinkingSupportFromBackend(ctx, c, inferenceModel, modelOpts) && loaded != nil {
			loaded.MarkMetadataProbed()
		}
		// Update the config in the loader so it persists for future requests
		persistProbedReasoning(cl, c.Name, c, persistDisableReasoning, persistDisableTagPrefill)
	}

	var protoMessages []*proto.Message
	// if we are using the tokenizer template, we need to convert the messages to proto messages
	// unless the prompt has already been tokenized (non-chat endpoints + functions)
	if c.TemplateConfig.UseTokenizerTemplate && len(messages) > 0 {
		protoMessages = tokenizerMessages(messages, c)
	}

	// in GRPC, the backend is supposed to answer to 1 single token if stream is not supported
	var capturedPredictOpts *proto.PredictOptions
	fn := func() (LLMResponse, error) {
		opts := gRPCPredictOpts(*c, loader.ModelPath)
		withRequestPrivacy(ctx, opts)
		withRequestPriority(ctx, opts)
		withPromptCacheSalt(ctx, opts, *c, o)
		mergeRequestMetadata(opts, metadata)
		// The prompt was rendered with the sentinel "<__media__>" marker because
		// middleware templating runs before the backend is loaded and probed.
		// Once we know the backend's actual media marker, substitute so marker
		// count matches the bitmap count passed through opts.Images/Videos/Audios.
		// No-op when MediaMarker is unset, matches the sentinel, or the prompt has
		// no media placeholders.
		prompt := s
		if c.MediaMarker != "" && c.MediaMarker != templates.DefaultMultiMediaMarker {
			prompt = strings.ReplaceAll(prompt, templates.DefaultMultiMediaMarker, c.MediaMarker)
		}
		opts.Prompt = prompt
		opts.Messages = protoMessages
		opts.UseTokenizerTemplate = c.TemplateConfig.UseTokenizerTemplate
		opts.Images = images
		opts.Videos = videos
		opts.Audios = audios
		opts.Tools = tools
		opts.ToolChoice = toolChoice
		if logprobs != nil {
			opts.Logprobs = int32(*logprobs)
		}
		if topLogprobs != nil {
			opts.TopLogprobs = int32(*topLogprobs)
		}
		if bias := mergeLogitBias(c.LogitBias, logitBias); len(bias) > 0 {
			// Serialize logit_bias map to JSON string for proto
			logitBiasJSON, err := json.Marshal(bias)
			if err == nil {
				opts.LogitBias = string(logitBiasJSON)
			}
		}
		capturedPredictOpts = opts

		tokenUsage := TokenUsage{}

		// check the per-model feature flag for usage, since tokenCallback may have a cost.
		// Defaults to off as for now it is still experimental
		if c.FeatureFlag.Enabled("usage") {
			userTokenCallback := tokenCallback
			if userTokenCallback == nil {
				userTokenCallback = func(token string, usage TokenUsage) bool {
					return true
				}
			}

			promptInfo, pErr := inferenceModel.TokenizeString(ctx, opts)
			if pErr == nil && promptInfo.Length > 0 {
				tokenUsage.Prompt = int(promptInfo.Length)
			}

			tokenCallback = func(token string, usage TokenUsage) bool {
				tokenUsage.Completion++
				return userTokenCallback(token, tokenUsage)
			}
		}

		if tokenCallback != nil {

			if c.TemplateConfig.ReplyPrefix != "" {
				tokenCallback(c.TemplateConfig.ReplyPrefix, tokenUsage)
			}

			var ss strings.Builder
			var logprobs *schema.Logprobs
			var allChatDeltas []*proto.ChatDelta

			var runes runeAssembler
			var audio []byte
			audioRate := 0
			measure := startLocalMeasure(inferenceModel, c.ModelID(), true)
			defer measure.abandon()
			opts.ReportTokenProgress = true
			err := inferenceModel.PredictStream(ctx, opts, func(reply *proto.Reply) {
				if !measure.reply(reply, true) {
					return
				}
				msg := reply.Message
				tokenUsage.ApplyReply(reply, true)

				// Collect chat deltas from C++ autoparser
				if len(reply.ChatDeltas) > 0 {
					allChatDeltas = append(allChatDeltas, reply.ChatDeltas...)
				}

				// Attach per-chunk chat deltas to tokenUsage so the callback can use them
				tokenUsage.ChatDeltas = reply.ChatDeltas
				if len(reply.Audio) > 0 {
					tokenUsage.Audio = reply.Audio
					tokenUsage.AudioSampleRate = int(reply.GetAudioSampleRate())
					audio = append(audio, reply.Audio...)
					audioRate = tokenUsage.AudioSampleRate
				}

				// Parse logprobs from reply if present (collect from last chunk that has them)
				if len(reply.Logprobs) > 0 {
					var parsedLogprobs schema.Logprobs
					if err := json.Unmarshal(reply.Logprobs, &parsedLogprobs); err == nil {
						logprobs = &parsedLogprobs
					}
				}

				// Send the complete runes as a single token
				if token := runes.write(msg); token != "" {
					tokenCallback(token, tokenUsage)
					ss.WriteString(token)
				}

				if len(msg) == 0 {
					tokenCallback("", tokenUsage)
				}

				// Clear per-chunk deltas so they don't leak to the next chunk
				tokenUsage.ChatDeltas = nil
				tokenUsage.Audio = nil
				tokenUsage.AudioSampleRate = 0
			})
			if err == nil {
				measure.done()
			}
			if len(allChatDeltas) > 0 {
				xlog.Debug("[ChatDeltas] streaming completed, accumulated deltas from C++ autoparser", "total_deltas", len(allChatDeltas))
			}
			return LLMResponse{
				Response:        ss.String(),
				Usage:           tokenUsage,
				Logprobs:        logprobs,
				ChatDeltas:      allChatDeltas,
				Audio:           audio,
				AudioSampleRate: audioRate,
			}, err
		} else {
			// TODO: Is the chicken bit the only way to get here? is that acceptable?
			measure := startLocalMeasure(inferenceModel, c.ModelID(), false)
			defer measure.abandon()
			reply, err := inferenceModel.Predict(ctx, opts)
			if err != nil {
				return LLMResponse{}, err
			}
			tokenUsage.ApplyReply(reply, false)
			measure.reply(reply, false)
			measure.done()

			response := string(reply.Message)
			if c.TemplateConfig.ReplyPrefix != "" {
				response = c.TemplateConfig.ReplyPrefix + response
			}

			// Parse logprobs from reply if present
			var logprobs *schema.Logprobs
			if len(reply.Logprobs) > 0 {
				var parsedLogprobs schema.Logprobs
				if err := json.Unmarshal(reply.Logprobs, &parsedLogprobs); err == nil {
					logprobs = &parsedLogprobs
				}
			}

			if len(reply.ChatDeltas) > 0 {
				xlog.Debug("[ChatDeltas] non-streaming Predict received deltas from C++ autoparser", "total_deltas", len(reply.ChatDeltas))
			}
			return LLMResponse{
				Response:        response,
				Usage:           tokenUsage,
				Logprobs:        logprobs,
				ChatDeltas:      reply.ChatDeltas,
				Audio:           reply.Audio,
				AudioSampleRate: int(reply.GetAudioSampleRate()),
			}, err
		}
	}

	if o.EnableTracing {
		trace.InitBackendTracingIfEnabled(o.TracingMaxItems, o.TracingMaxBodyBytes)

		traceData := map[string]any{
			"chat_template":     c.TemplateConfig.Chat,
			"function_template": c.TemplateConfig.Functions,
			"streaming":         tokenCallback != nil,
			"images_count":      len(images),
			"videos_count":      len(videos),
			"audios_count":      len(audios),
		}

		// Cap the captured fields up front: agent-pool LLM calls embed the
		// full augmented chat history in messages and the full reply in
		// response, so without a per-field cap a single trace can dwarf the
		// rest of the buffer. The cap matches the API-trace body cap.
		if len(messages) > 0 {
			if msgJSON, err := json.Marshal(messages); err == nil {
				traceData["messages"] = trace.TruncateToBytes(string(msgJSON), o.TracingMaxBodyBytes)
			}
		}
		if reasoningJSON, err := json.Marshal(c.ReasoningConfig); err == nil {
			traceData["reasoning_config"] = string(reasoningJSON)
		}
		traceData["functions_config"] = map[string]any{
			"grammar_disabled":  c.FunctionsConfig.GrammarConfig.NoGrammar,
			"parallel_calls":    c.FunctionsConfig.GrammarConfig.ParallelCalls,
			"mixed_mode":        c.FunctionsConfig.GrammarConfig.MixedMode,
			"xml_format_preset": c.FunctionsConfig.XMLFormatPreset,
		}

		originalFn := fn
		fn = func() (LLMResponse, error) {
			startTime := time.Now()
			traceID := trace.BeginBackendTraceFor(ctx, trace.BackendTrace{
				Timestamp: startTime,
				Type:      trace.BackendTraceLLM,
				ModelName: c.Name,
				Backend:   c.Backend,
				Summary:   trace.GenerateLLMSummary(messages, s),
			})
			defer trace.CancelBackendTrace(traceID)
			resp, err := originalFn()
			duration := time.Since(startTime)

			traceData["response"] = trace.TruncateToBytes(resp.Response, o.TracingMaxBodyBytes)
			traceData["token_usage"] = map[string]any{
				"prompt":     resp.Usage.Prompt,
				"completion": resp.Usage.Completion,
			}

			if len(resp.ChatDeltas) > 0 {
				chatDeltasInfo := map[string]any{
					"total_deltas": len(resp.ChatDeltas),
				}
				var contentParts, reasoningParts []string
				toolCallCount := 0
				for _, d := range resp.ChatDeltas {
					if d.Content != "" {
						contentParts = append(contentParts, d.Content)
					}
					if d.ReasoningContent != "" {
						reasoningParts = append(reasoningParts, d.ReasoningContent)
					}
					toolCallCount += len(d.ToolCalls)
				}
				if len(contentParts) > 0 {
					chatDeltasInfo["content"] = trace.TruncateToBytes(strings.Join(contentParts, ""), o.TracingMaxBodyBytes)
				}
				if len(reasoningParts) > 0 {
					chatDeltasInfo["reasoning_content"] = trace.TruncateToBytes(strings.Join(reasoningParts, ""), o.TracingMaxBodyBytes)
				}
				if toolCallCount > 0 {
					chatDeltasInfo["tool_call_count"] = toolCallCount
				}
				traceData["chat_deltas"] = chatDeltasInfo
			}

			if capturedPredictOpts != nil {
				if optsJSON, err := json.Marshal(capturedPredictOpts); err == nil {
					var optsMap map[string]any
					if err := json.Unmarshal(optsJSON, &optsMap); err == nil {
						traceData["predict_options"] = optsMap
					}
				}
			}

			errStr := ""
			if err != nil {
				errStr = err.Error()
			}

			trace.RecordBackendTraceFor(ctx, trace.BackendTrace{
				ID:        traceID,
				Timestamp: startTime,
				Duration:  duration,
				Type:      trace.BackendTraceLLM,
				ModelName: c.Name,
				Backend:   c.Backend,
				Summary:   trace.GenerateLLMSummary(messages, s),
				Error:     errStr,
				Data:      traceData,
			})

			return resp, err
		}
	}
	// Instrument the backend call before the queueing wrapper is applied, so
	// the span measures the model call itself and not the wait for a global
	// backend slot.
	if telemetry.Enabled() {
		// One span per call of the returned function: retries and n>1 sample
		// the backend more than once, and each attempt is its own model call.
		// A call with no messages is a prompt-only utility call (moderation,
		// compression, title generation), not a chat turn.
		operation := "chat"
		if len(messages) == 0 {
			operation = "text_completion"
		}
		fn = instrumentInferenceAttempts(ctx, c, tokenCallback != nil, operation, &firstTokenAt, fn)
	}

	originalFn := fn
	fn = func() (LLMResponse, error) {
		release, err := AcquireGlobalBackendSlot()
		if err != nil {
			return LLMResponse{}, err
		}
		defer release()
		return originalFn()
	}

	return fn, nil
}

// runeAssembler holds the bytes of a rune that a reply split, so that each
// token passed on holds only complete runes.
type runeAssembler struct {
	pending []byte
}

// write adds msg and returns the complete runes at the start of what is
// pending, up to the first byte that does not decode (an incomplete rune
// waits for more bytes).
func (a *runeAssembler) write(msg []byte) string {
	a.pending = append(a.pending, msg...)
	n := 0
	for n < len(a.pending) {
		r, size := utf8.DecodeRune(a.pending[n:])
		if r == utf8.RuneError {
			break
		}
		n += size
	}
	if n == 0 {
		return ""
	}
	token := string(a.pending[:n])
	a.pending = append(a.pending[:0], a.pending[n:]...)
	return token
}

var cutstrings map[string]*regexp.Regexp = make(map[string]*regexp.Regexp)
var mu sync.Mutex = sync.Mutex{}

func Finetune(config config.ModelConfig, input, prediction string) string {
	if config.Echo {
		prediction = input + prediction
	}

	for _, c := range config.Cutstrings {
		mu.Lock()
		reg, ok := cutstrings[c]
		if !ok {
			r, err := regexp.Compile(c)
			if err != nil {
				mu.Unlock()
				xlog.Error("failed to compile cutstrings regex, skipping", "error", err, "regex", c)
				continue
			}
			cutstrings[c] = r
			reg = cutstrings[c]
		}
		mu.Unlock()
		prediction = reg.ReplaceAllString(prediction, "")
	}

	// extract results from the response which can be for instance inside XML tags
	var predResult string
	for _, r := range config.ExtractRegex {
		mu.Lock()
		reg, ok := cutstrings[r]
		if !ok {
			regex, err := regexp.Compile(r)
			if err != nil {
				mu.Unlock()
				xlog.Error("failed to compile extract_regex regex, skipping", "error", err, "regex", r)
				continue
			}
			cutstrings[r] = regex
			reg = regex
		}
		mu.Unlock()
		predResult += reg.FindString(prediction)
	}
	if predResult != "" {
		prediction = predResult
	}

	for _, c := range config.TrimSpace {
		prediction = strings.TrimSpace(strings.TrimPrefix(prediction, c))
	}

	for _, c := range config.TrimSuffix {
		prediction = strings.TrimSpace(strings.TrimSuffix(prediction, c))
	}
	return prediction
}
