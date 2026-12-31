package config

import (
	"context"

	"github.com/mudler/LocalAI/core/config/harnessctx"
	"github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/grpc"
	pb "github.com/mudler/LocalAI/pkg/grpc/proto"
	"github.com/mudler/LocalAI/pkg/reasoning"
	"github.com/mudler/LocalAI/pkg/xsysinfo"
	"github.com/mudler/xlog"

	gguf "github.com/gpustack/gguf-parser-go"
	"github.com/gpustack/gguf-parser-go/util/ptr"
)

// reservedNonChatModel reports whether the operator reserved this model for an
// internal primitive — the router score classifier or the PII NER
// token_classify tier, or a decision head. Such a model has no chat template and must not be
// given the generative-chat defaults the GGUF importer otherwise applies
// (FLAG_CHAT, jinja templating): surfacing it in chat pickers defeats the
// reservation. Operators who do want a combined model declare both usecases
// explicitly — the combination is valid.
func reservedNonChatModel(cfg *ModelConfig) bool {
	return cfg.KnownUsecases != nil &&
		(*cfg.KnownUsecases&(FLAG_SCORE|FLAG_TOKEN_CLASSIFY|FLAG_DECISIONS)) != 0
}

// genAudioEncoderKey is the mmproj metadata flag llama.cpp's mtmd writes for a
// projector carrying the speech-synthesis pipeline (ggml-org/llama.cpp#26254).
const genAudioEncoderKey = "clip.has_gen_audio_encoder"

// audioEncoderKey is the mmproj metadata flag for the audio input side of a
// projector (a speech encoder).
const audioEncoderKey = "clip.has_audio_encoder"

// audioProjectorTypeKey names the audio input encoder's family.
const audioProjectorTypeKey = "clip.audio.projector_type"

// lfm3AudioProjectorType is the audio encoder family llama.cpp writes for
// LFM3-Audio. Qwen3-TTS sets both encoder flags as well, with its own speaker
// encoder (qwen3tts_spkenc), so the flags cannot tell the two families apart.
const lfm3AudioProjectorType = "lfm3a"

// HasGenAudioProjector reports whether a parsed mmproj GGUF holds a gen-audio
// pipeline (Qwen3-TTS) rather than a vision tower. This is the same flag
// mtmd_helper_gen_audio itself checks before building the pipeline, so it is
// the engine's own answer rather than a filename heuristic: an mmproj is
// otherwise indistinguishable from a vision projector by name alone, and every
// TTS repo names it mmproj-*.gguf exactly like a vision one.
func HasGenAudioProjector(f *gguf.GGUFFile) bool {
	return ggufBoolFlag(f, genAudioEncoderKey)
}

// HasAudioEncoderProjector reports whether a parsed mmproj GGUF carries a
// speech encoder on its input side. Speaker-only encoders (Qwen3-TTS reference
// audio) set it too, so it is only meaningful together with
// HasGenAudioProjector, which identifies a speech-to-speech projector.
func HasAudioEncoderProjector(f *gguf.GGUFFile) bool {
	return ggufBoolFlag(f, audioEncoderKey)
}

// HasSpeechToSpeechProjector reports whether a parsed mmproj GGUF is the
// projector of an any-to-any speech model (LFM3-Audio): an LFM3 audio encoder
// together with the gen-audio decoder. The decoder alone is TTS, and the
// encoder alone is reference-audio input, so neither flag decides on its own.
func HasSpeechToSpeechProjector(f *gguf.GGUFFile) bool {
	if !HasGenAudioProjector(f) || !HasAudioEncoderProjector(f) {
		return false
	}
	kv, ok := f.Header.MetadataKV.Get(audioProjectorTypeKey)
	return ok && kv.ValueType == gguf.GGUFMetadataValueTypeString && kv.ValueString() == lfm3AudioProjectorType
}

// ggufBoolFlag reads a boolean metadata key. A missing key, a value of another
// type or a nil file all read as false: ValueBool panics on a type mismatch,
// and these files come from arbitrary user repos.
func ggufBoolFlag(f *gguf.GGUFFile, key string) bool {
	if f == nil {
		return false
	}
	kv, ok := f.Header.MetadataKV.Get(key)
	if !ok || kv.ValueType != gguf.GGUFMetadataValueTypeBool {
		return false
	}
	return kv.ValueBool()
}

func guessGGUFFromFile(cfg *ModelConfig, f ggufHeader, defaultCtx int) {
	// Explicit opt-in: a negative context_size (canonically -1) means "use the
	// model's full trained context (n_ctx_train) from GGUF metadata". Unlike the
	// silent unset path below, this overrides an already-present value and warns
	// when the resolved window will not fit detected VRAM.
	if cfg.ContextSize != nil && *cfg.ContextSize < 0 {
		if maxCtx := f.MaxContextLength; maxCtx > 0 {
			cfg.ContextSize = &maxCtx
			warnIfContextExceedsVRAM(f.maxCtxFootprint, maxCtx, f.Name)
		} else {
			// No usable trained max in metadata: degrade to the safe default
			// rather than leak a negative n_ctx downstream.
			d := DefaultContextSize
			cfg.ContextSize = &d
			xlog.Warn("[gguf] context_size=-1 requested but GGUF exposes no trained max; using default",
				"default", d, "model", f.Name)
		}
	}

	if defaultCtx == 0 && cfg.ContextSize == nil {
		// trainedMax is the model's full trained context window (n_ctx_train).
		// Defaulting a model to it unbounded is what OOMs long-context models at
		// load: a 128k / 256k / 1M KV cache cannot fit a consumer GPU and the
		// backend aborts (exitCode=-1). autoContextSize instead caps to a modest
		// default and only steps below it when detected per-device VRAM demands.
		if f.trainedPanic != nil {
			// Replay the estimator panic where the defaults path used to hit it.
			panic(f.trainedPanic)
		}
		trainedMax := f.TrainedContext
		if trainedMax > 0 {
			target := cfg.AutoContextTarget(f.Architecture)
			cSize := autoContextSize(f.footprintAt, f.ramFootprintAt, trainedMax, target)
			cfg.ContextSize = &cSize
			cfg.ContextAutoSized = true
			cfg.autoContextTarget = target
			if cfg.ServesChat(f.Architecture) && cSize < harnessctx.MinContext {
				xlog.Warn("[gguf] auto context is below what the chat agent needs; set context_size or use a smaller model",
					"model", f.Name, "context", cSize, "minimum", harnessctx.MinContext)
			}
		} else {
			defaultCtx = DefaultContextSize
			cfg.ContextSize = &defaultCtx
		}
	}

	// GPU options
	if cfg.Options == nil {
		if xsysinfo.HasGPU("nvidia") || xsysinfo.HasGPU("amd") {
			cfg.Options = []string{"gpu"}
		}
	}

	// gpu_layers stays unset when the user did not set it: the backend options
	// send the "unset" marker (DefaultNGPULayers), and the llama.cpp backend
	// lets llama.cpp's memory fit place the layers. Writing the marker into the
	// config would make it look like a value the user chose.

	// identify from well known templates first, otherwise use the raw jinja template
	if f.HasChatTemplate {
		// fill jinja template
		cfg.modelTemplate = f.ChatTemplate
	}

	cfg.recurrentState = f.RecurrentStateBytes
	// Auto-enable Multi-Token Prediction (ggml-org/llama.cpp#22673) when the
	// GGUF carries an embedded MTP head. Skipped silently for non-MTP models
	// and when the user already configured a spec_type.
	if f.HasMTP {
		ApplyMTPDefaults(cfg, f.MTPLayers)
	}

	// Thinking support detection is done after model load via DetectThinkingSupportFromBackend

	// template estimations
	if cfg.HasTemplate() {
		// nothing to guess here
		xlog.Debug("[gguf] guessDefaultsFromFile: template already set", "name", cfg.Name, "modelName", f.Name)
		return
	}

	xlog.Debug("[gguf] Model file loaded", "file", cfg.ModelFileName(), "eosTokenID", f.EOSTokenID, "bosTokenID", f.BOSTokenID, "modelName", f.Name, "architecture", f.Architecture)

	// guess the name
	if cfg.Name == "" {
		cfg.Name = f.Name
	}

	// A model the operator reserved for an internal primitive (the router
	// score classifier, or the PII NER token_classify tier) is not a chat
	// model: it carries no chat template and must not be painted with the
	// generative-chat defaults — appending FLAG_CHAT here would fold chat
	// into KnownUsecases on the next sync and surface the model in every
	// chat picker. Respect the declaration.
	if !reservedNonChatModel(cfg) {
		// Instruct to use template from llama.cpp
		cfg.TemplateConfig.UseTokenizerTemplate = true
		cfg.FunctionsConfig.GrammarConfig.NoGrammar = true
		cfg.Options = append(cfg.Options, "use_jinja:true")
		cfg.KnownUsecaseStrings = append(cfg.KnownUsecaseStrings, "FLAG_CHAT")
	}

	// Apply per-model-family inference parameter defaults (temperature, top_p, etc.)
	ApplyInferenceDefaults(cfg, f.Name)
}

// DetectThinkingSupportFromBackend calls the ModelMetadata gRPC method to detect
// if the model supports thinking mode and if the template ends with a thinking start token.
// This should be called after the model is loaded.
// The results are stored in cfg.SupportsThinking and cfg.ThinkingForcedOpen.
// The backend-reported multimodal marker is also captured into cfg.MediaMarker.
//
// It reports whether the backend answered: true when it returned the metadata,
// and when it is not a llama.cpp backend, which has none to read. A running
// backend answers the same way every time.
func DetectThinkingSupportFromBackend(ctx context.Context, cfg *ModelConfig, backendClient grpc.Backend, modelOptions *pb.ModelOptions) bool {
	if backendClient == nil {
		xlog.Debug("[gguf] DetectThinkingSupportFromBackend: backend client is nil, skipping detection")
		return false
	}

	if modelOptions == nil {
		xlog.Debug("[gguf] DetectThinkingSupportFromBackend: model options is nil, skipping detection")
		return false
	}

	// Only llama-cpp exposes ModelMetadata today. Other backends will either error
	// or return an empty response — both are fine, we just bail before calling.
	// The check must cover every llama.cpp build, not just the "llama-cpp" meta
	// name: a config pinning a concrete variant ("vulkan-llama-cpp", ...) runs the
	// same server and needs the same probe (#10945).
	if !IsLlamaCppBackend(cfg.Backend) {
		xlog.Debug("[gguf] DetectThinkingSupportFromBackend: skipping detection", "backend", cfg.Backend)
		return true
	}

	metadata, err := backendClient.ModelMetadata(ctx, modelOptions)
	if err != nil {
		xlog.Warn("[gguf] DetectThinkingSupportFromBackend: failed to get model metadata", "error", err)
		return false
	}

	if metadata != nil {
		// The multimodal media marker is backend-controlled (llama.cpp may pick a
		// random per-server string). Empty means "no mtmd context" — Go falls back
		// to templates.DefaultMultiMediaMarker at render time.
		if metadata.MediaMarker != "" {
			cfg.MediaMarker = metadata.MediaMarker
			xlog.Debug("[gguf] DetectThinkingSupportFromBackend: media marker captured", "marker", metadata.MediaMarker)
		}

		// Thinking / tool-format detection only applies when we rely on the
		// backend-side tokenizer template — otherwise the rendered-template based
		// heuristics below aren't meaningful.
		// A backend that names the tagged-xml tool format means it whatever the
		// template mode: the name describes what the model writes.
		if tf := metadata.GetToolFormat(); tf != nil && tf.FormatType == functions.TaggedXMLFormat {
			cfg.FunctionsConfig.ToolFormatMarkers = &functions.ToolFormatMarkers{FormatType: tf.FormatType}
		}
		if !cfg.TemplateConfig.UseTokenizerTemplate {
			return true
		}

		applyDetectedThinkingConfig(cfg, metadata)

		// Extract tool format markers from autoparser analysis
		if tf := metadata.GetToolFormat(); tf != nil && tf.FormatType != "" {
			cfg.FunctionsConfig.ToolFormatMarkers = &functions.ToolFormatMarkers{
				FormatType:        tf.FormatType,
				SectionStart:      tf.SectionStart,
				SectionEnd:        tf.SectionEnd,
				PerCallStart:      tf.PerCallStart,
				PerCallEnd:        tf.PerCallEnd,
				FuncNamePrefix:    tf.FuncNamePrefix,
				FuncNameSuffix:    tf.FuncNameSuffix,
				FuncClose:         tf.FuncClose,
				ArgNamePrefix:     tf.ArgNamePrefix,
				ArgNameSuffix:     tf.ArgNameSuffix,
				ArgValuePrefix:    tf.ArgValuePrefix,
				ArgValueSuffix:    tf.ArgValueSuffix,
				ArgSeparator:      tf.ArgSeparator,
				ArgsStart:         tf.ArgsStart,
				ArgsEnd:           tf.ArgsEnd,
				NameField:         tf.NameField,
				ArgsField:         tf.ArgsField,
				IDField:           tf.IdField,
				FunNameIsKey:      tf.FunNameIsKey,
				ToolsArrayWrapped: tf.ToolsArrayWrapped,
				FunctionField:     tf.FunctionField,
				ParameterOrder:    tf.ParameterOrder,
				GenIDField:        tf.GenIdField,
				CallIDPosition:    tf.CallIdPosition,
				CallIDPrefix:      tf.CallIdPrefix,
				CallIDSuffix:      tf.CallIdSuffix,
				ReasoningStart:    tf.ReasoningStart,
				ReasoningEnd:      tf.ReasoningEnd,
				ContentStart:      tf.ContentStart,
				ContentEnd:        tf.ContentEnd,
			}
			xlog.Debug("[gguf] DetectThinkingSupportFromBackend: tool format markers detected",
				"format_type", tf.FormatType,
				"section_start", tf.SectionStart,
				"func_name_prefix", tf.FuncNamePrefix)
		}
	}
	return true
}

func applyDetectedThinkingConfig(cfg *ModelConfig, metadata *pb.ModelMetadataResponse) {
	if cfg == nil || metadata == nil {
		return
	}

	// Respect explicit YAML/user config. Backend probing should only fill defaults
	// when the reasoning mode has not already been set.
	if cfg.ReasoningConfig.DisableReasoning == nil {
		cfg.ReasoningConfig.DisableReasoning = ptr.To(!metadata.SupportsThinking)
	}

	// Respect explicit prefill config for the same reason. Only infer the
	// default prefill behavior when the user did not set it.
	if cfg.ReasoningConfig.DisableReasoningTagPrefill == nil {
		// Use the rendered template to detect if thinking token is at the end.
		// This reuses the existing DetectThinkingStartToken function.
		if metadata.RenderedTemplate != "" {
			thinkingStartToken := reasoning.DetectThinkingStartToken(metadata.RenderedTemplate, &cfg.ReasoningConfig)
			thinkingForcedOpen := thinkingStartToken != ""
			cfg.ReasoningConfig.DisableReasoningTagPrefill = ptr.To(!thinkingForcedOpen)
			xlog.Debug("[gguf] DetectThinkingSupportFromBackend: thinking support detected", "supports_thinking", metadata.SupportsThinking, "thinking_forced_open", thinkingForcedOpen, "thinking_start_token", thinkingStartToken)
		} else {
			cfg.ReasoningConfig.DisableReasoningTagPrefill = ptr.To(true)
			xlog.Debug("[gguf] DetectThinkingSupportFromBackend: thinking support detected", "supports_thinking", metadata.SupportsThinking, "thinking_forced_open", false)
		}
		return
	}

	xlog.Debug("[gguf] DetectThinkingSupportFromBackend: preserving explicit reasoning config", "supports_thinking", metadata.SupportsThinking, "disable_reasoning", *cfg.ReasoningConfig.DisableReasoning, "disable_reasoning_tag_prefill", *cfg.ReasoningConfig.DisableReasoningTagPrefill)
}

// warnIfContextExceedsVRAM logs a best-effort warning when running the model at
// the given context would not fit detected VRAM. It never blocks load: any
// detection or estimation gap (no GPU, unknown VRAM, estimate failure) silently
// skips the warning. Used by the context_size=-1 auto-max path, where the raw
// trained max can be far larger than a consumer card holds.
func warnIfContextExceedsVRAM(used uint64, ctx int, name string) {
	defer func() { _ = recover() }()

	if !xsysinfo.HasGPU("nvidia") && !xsysinfo.HasGPU("amd") {
		return // no VRAM to compare against
	}
	vram, err := xsysinfo.TotalAvailableVRAM()
	if err != nil || vram == 0 {
		return
	}

	if used == 0 || used <= vram {
		return
	}
	xlog.Warn("[gguf] context_size=-1 resolved to the model's trained max; estimated VRAM may exceed available - expect OOM, or set an explicit context_size",
		"model", name, "context", ctx,
		"estimated_vram_gib", used>>30, "available_vram_gib", vram>>30)
}
