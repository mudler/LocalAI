package schema

import (
	"context"
	"encoding/json"

	functions "github.com/mudler/LocalAI/pkg/functions"
	"github.com/mudler/LocalAI/pkg/grpc/proto"
)

// APIError provides error information returned by the OpenAI API.
type APIError struct {
	Code    any     `json:"code,omitempty"`
	Message string  `json:"message"`
	Param   *string `json:"param,omitempty"`
	Type    string  `json:"type"`
}

type ErrorResponse struct {
	Error *APIError `json:"error,omitempty"`
}

type InputTokensDetails struct {
	TextTokens  int `json:"text_tokens"`
	ImageTokens int `json:"image_tokens"`
}

// PromptTokensDetails is the OpenAI chat/completions usage breakdown for
// prompt tokens. cached_tokens is the number of prompt tokens served from
// the backend KV/prompt cache (llama.cpp timings.cache_n).
type PromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

type OpenAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// PromptTokensDetails is omitted when the backend reports no cache hit
	// so uncached responses keep the historical usage shape.
	PromptTokensDetails *PromptTokensDetails `json:"prompt_tokens_details,omitempty"`
	// Fields for image generation API compatibility
	InputTokens        int                 `json:"input_tokens,omitempty"`
	OutputTokens       int                 `json:"output_tokens,omitempty"`
	InputTokensDetails *InputTokensDetails `json:"input_tokens_details,omitempty"`
	// Extra timing data, disabled by default as is't not a part of OpenAI specification
	TimingPromptProcessing float64              `json:"timing_prompt_processing,omitempty"`
	TimingTokenGeneration  float64              `json:"timing_token_generation,omitempty"`
	CompressionMeta        *CompressionMetadata `json:"compression_meta,omitempty"`
}

type CompressionMetadata struct {
	OriginalTokens     int    `json:"original_tokens"`
	CompressedTokens   int    `json:"compressed_tokens"`
	DroppedTurns       int    `json:"dropped_turns"`
	Compressor         string `json:"compressor"`
	SummaryTokens      int    `json:"summary_tokens"`
	OverflowRecoveries int    `json:"overflow_recoveries"`
}

type Item struct {
	Embedding       []float32 `json:"-"`
	EmbeddingBase64 string    `json:"-"`
	Index           int       `json:"index"`
	Object          string    `json:"object,omitempty"`

	// Images
	URL     string `json:"url,omitempty"`
	B64JSON string `json:"b64_json,omitempty"`
}

// MarshalJSON serialises Item so that the "embedding" field is either a float array
// or a base64 string depending on which field is populated.  This satisfies the
// OpenAI API encoding_format contract: the Node.js SDK (v4+) sends
// encoding_format=base64 by default and expects a base64 string back.
func (item Item) MarshalJSON() ([]byte, error) {
	type itemFields struct {
		Embedding any    `json:"embedding,omitempty"`
		Index     int    `json:"index"`
		Object    string `json:"object,omitempty"`
		URL       string `json:"url,omitempty"`
		B64JSON   string `json:"b64_json,omitempty"`
	}
	f := itemFields{
		Index:   item.Index,
		Object:  item.Object,
		URL:     item.URL,
		B64JSON: item.B64JSON,
	}
	if item.EmbeddingBase64 != "" {
		f.Embedding = item.EmbeddingBase64
	} else {
		f.Embedding = item.Embedding
	}
	return json.Marshal(f)
}

type OpenAIResponse struct {
	Created int      `json:"created,omitempty"`
	Object  string   `json:"object,omitempty"`
	ID      string   `json:"id,omitempty"`
	Model   string   `json:"model,omitempty"`
	Choices []Choice `json:"choices,omitempty"`
	Data    []Item   `json:"data,omitempty"`

	// Usage is intentionally a pointer with omitempty: per the OpenAI
	// chat-completion streaming spec, intermediate chunks must not carry
	// a `usage` field. Marshalling a value-typed usage would emit
	// `"usage":{"prompt_tokens":0,...}` on every chunk and break
	// OpenAI-SDK consumers that filter on a truthy `result.usage`
	// (continuedev/continue, Kilo Code, Roo Code, etc.).
	Usage    *OpenAIUsage    `json:"usage,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty" swaggertype:"object"`

	// ServiceTier is the service tier the request was served with, set on
	// the chat and text completion responses.
	ServiceTier string `json:"service_tier,omitempty"`
}

// StreamOptions mirrors OpenAI's `stream_options` request field. The only
// member currently honored is IncludeUsage; when true, the streaming
// chat-completion response emits a trailing chunk with `choices:[]` and a
// populated `usage` object.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty" yaml:"include_usage,omitempty"`
}

type Choice struct {
	Index        int       `json:"index"`
	FinishReason *string   `json:"finish_reason"`
	Message      *Message  `json:"message,omitempty"`
	Delta        *Message  `json:"delta,omitempty"`
	Text         string    `json:"text,omitempty"`
	Logprobs     *Logprobs `json:"logprobs,omitempty"`

	// ChatDeltas holds what the C++ autoparser delivered for the completion
	// this choice came from. With n > 1 every completion has its own, and the
	// non-streaming chat endpoint needs them per choice. Never serialized.
	ChatDeltas []*proto.ChatDelta `json:"-"`
}

// MarshalJSON always writes "text" on completion and edit choices, which
// carry neither a message nor a delta. OpenAI clients treat text as a
// required string there, and the last chunk of a streamed completion has
// no text, so omitempty would drop it and the official SDK reads None.
func (c Choice) MarshalJSON() ([]byte, error) {
	type plain Choice
	if c.Message != nil || c.Delta != nil {
		return json.Marshal(plain(c))
	}
	return json.Marshal(struct {
		plain
		Text string `json:"text"`
	}{plain(c), c.Text})
}

type Logprobs struct {
	Content []LogprobContent `json:"content,omitempty"`
}

type LogprobContent struct {
	ID          int32            `json:"id"`
	Token       string           `json:"token"`
	Bytes       []int            `json:"bytes,omitempty"`
	Logprob     float64          `json:"logprob"`
	TopLogprobs []LogprobContent `json:"top_logprobs,omitempty"`
}

type Content struct {
	Type       string     `json:"type" yaml:"type"`
	Text       string     `json:"text" yaml:"text"`
	ImageURL   ContentURL `json:"image_url" yaml:"image_url"`
	AudioURL   ContentURL `json:"audio_url" yaml:"audio_url"`
	VideoURL   ContentURL `json:"video_url" yaml:"video_url"`
	InputAudio InputAudio `json:"input_audio" yaml:"input_audio"`
}

type ContentURL struct {
	URL string `json:"url" yaml:"url"`
}

type InputAudio struct {
	// Format identifies the audio format, e.g. 'wav'.
	Format string `json:"format" yaml:"format"`
	// Data holds the base64-encoded audio data.
	Data string `json:"data" yaml:"data"`
}

type OpenAIModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type ImageGenerationResponseFormat string

type ChatCompletionResponseFormatType string

type TranscriptionResponseFormatType string

const (
	TranscriptionResponseFormatText        = TranscriptionResponseFormatType("txt")
	TranscriptionResponseFormatSrt         = TranscriptionResponseFormatType("srt")
	TranscriptionResponseFormatVtt         = TranscriptionResponseFormatType("vtt")
	TranscriptionResponseFormatLrc         = TranscriptionResponseFormatType("lrc")
	TranscriptionResponseFormatJson        = TranscriptionResponseFormatType("json")
	TranscriptionResponseFormatJsonVerbose = TranscriptionResponseFormatType("verbose_json")
)

type ChatCompletionResponseFormat struct {
	Type ChatCompletionResponseFormatType `json:"type,omitempty"`
}

type JsonSchemaRequest struct {
	Type       string     `json:"type"`
	JsonSchema JsonSchema `json:"json_schema"`
}

type JsonSchema struct {
	Name   string         `json:"name"`
	Strict bool           `json:"strict"`
	Schema functions.Item `json:"schema"`
}

type OpenAIRequest struct {
	IncludeSpeakerProfiles bool `json:"include_speaker_profiles,omitempty"`
	IncludeText            bool `json:"include_text,omitempty"`
	IncludeSounds          bool `json:"include_sounds,omitempty"`
	PredictionOptions

	Context context.Context    `json:"-"`
	Cancel  context.CancelFunc `json:"-"`

	// OpenAIRequest is a union over chat / completion / embedding /
	// edit / image / whisper endpoints. Most fields apply to only one
	// endpoint family — they MUST be omitempty so the re-marshal path
	// in cloud-proxy passthrough doesn't ship whisper's `file:""` or
	// embedding's `input:null` to an upstream chat endpoint, which
	// strict providers (OpenAI) reject as unknown parameters.

	// whisper
	File string `json:"file,omitempty" validate:"required"`
	// Multiple input images for img2img or inpainting
	Files []string `json:"files,omitempty"`
	// Reference images for models that support them (e.g., Flux Kontext)
	RefImages []string `json:"ref_images,omitempty"`
	//whisper/image
	ResponseFormat any `json:"response_format,omitempty"`
	// image
	Size string `json:"size,omitempty"`
	// Prompt is read only by completion/image API calls
	Prompt any `json:"prompt,omitempty" yaml:"prompt"`
	// NegativePrompt for image generation (matches Stable Diffusion WebUI /
	// vLLM-Omni conventions). Combined, comma-separated, with any "|"-suffixed
	// negative tags in Prompt.
	NegativePrompt string `json:"negative_prompt,omitempty" yaml:"negative_prompt"`

	// Edit endpoint
	Instruction string `json:"instruction,omitempty" yaml:"instruction"`
	Input       any    `json:"input,omitempty" yaml:"input"`

	Stop any `json:"stop,omitempty" yaml:"stop"`

	// Messages is read only by chat/completion API calls
	Messages []Message `json:"messages,omitempty" yaml:"messages"`

	// A list of available functions to call
	Functions    functions.Functions `json:"functions,omitempty" yaml:"functions"`
	FunctionCall any                 `json:"function_call,omitempty" yaml:"function_call"` // might be a string or an object

	Tools       []functions.Tool `json:"tools,omitempty" yaml:"tools"`
	ToolsChoice any              `json:"tool_choice,omitempty" yaml:"tool_choice"`

	Stream bool `json:"stream,omitempty"`

	// Modalities lists the output types the caller wants from a chat
	// completion: "text", "audio" or both. Missing means text only.
	Modalities []string `json:"modalities,omitempty"`

	// Audio holds the options of the spoken answer; the chat endpoint reads
	// it when Modalities contains "audio".
	Audio *AudioOutputOptions `json:"audio,omitempty"`

	// AudioOutput is set by the chat endpoint once the request asked for
	// audio and the model may produce it. It collects the audio of each
	// completion for the response. Never serialized.
	AudioOutput *AudioOutputState `json:"-"`

	// StreamOptions opts into OpenAI streaming extensions, e.g. include_usage.
	StreamOptions *StreamOptions `json:"stream_options,omitempty" yaml:"stream_options,omitempty"`

	// ServiceTier is the OpenAI service tier of the request: auto, default,
	// flex or priority. It sets the priority class the backend serves the
	// request with (core/priority); a caller who is not an administrator
	// cannot raise it above default. After the request is read it holds the
	// tier that applied.
	ServiceTier string `json:"service_tier,omitempty"`

	// Image (not supported by OpenAI)
	Quality string `json:"quality,omitempty"`
	Step    int    `json:"step,omitempty"`

	// LocalAI-specific request fields below. They carry server-side
	// routing/templating hints and are NOT part of the OpenAI surface
	// — leaking them upstream as zero values trips strict providers
	// (e.g. OpenAI 400s with "Unknown parameter: 'backend'."), so
	// they must use omitempty to disappear from re-marshaled bodies
	// in the cloud-proxy passthrough path.

	// A grammar to constrain the LLM output
	Grammar string `json:"grammar,omitempty" yaml:"grammar"`

	JSONFunctionGrammarObject *functions.JSONFunctionStructure `json:"grammar_json_functions,omitempty" yaml:"grammar_json_functions"`

	Backend string `json:"backend,omitempty" yaml:"backend"`

	ModelBaseName string `json:"model_base_name,omitempty" yaml:"model_base_name"`

	ReasoningEffort string `json:"reasoning_effort,omitempty" yaml:"reasoning_effort"`

	Metadata map[string]string `json:"metadata,omitempty" yaml:"metadata"`

	// ChatTemplateKwargs is the per-request chat_template_kwargs field that
	// llama.cpp's llama-server, vLLM and SGLang accept (e.g.
	// {"enable_thinking": false}). Scalar values are folded into Metadata, so
	// they take the same path to the backend; an explicit Metadata key wins.
	ChatTemplateKwargs map[string]any `json:"chat_template_kwargs,omitempty" yaml:"chat_template_kwargs"`
}

type ModelsDataResponse struct {
	Object string        `json:"object"`
	Data   []OpenAIModel `json:"data"`
}

// ModelCapabilities is a strict superset of OpenAIModel that additionally
// describes what a model can do and which modalities it accepts/produces. It is
// served by the LocalAI-specific /v1/models/capabilities endpoint so clients can
// route attachments (image/audio/video) to a model only when it can handle them.
type ModelCapabilities struct {
	UpscaleScale     int               `json:"upscale_scale,omitempty"`
	ThreeDOperations []ThreeDOperation `json:"three_d_operations,omitempty"`
	ID               string            `json:"id"`
	Object           string            `json:"object"`
	// Capabilities are canonical usecase strings (e.g. chat, vision, transcript,
	// tts, embeddings, image, video) plus the modifiers "tools" and "thinking".
	Capabilities []string `json:"capabilities"`
	// Description is the short text the model's configuration carries, when it
	// has one. It never includes paths or settings.
	Description string `json:"description,omitempty"`
	// InputModalities is the subset of {text,image,audio,video} the model accepts.
	InputModalities []string `json:"input_modalities"`
	// OutputModalities is the subset of {text,image,audio,video} the model produces.
	OutputModalities []string `json:"output_modalities"`
	// ContextSize is the effective context window in tokens the backend will
	// run with: the configured context_size, or the default when unset. For a
	// remote proxy model it is the configured or advertised size, and 0 means
	// the value is unknown. Clients can use this to size their context budget
	// for auto-compaction and pruning.
	ContextSize int `json:"context_size,omitempty"`
	// Loaded is true when the model is resident now: a request for it does not
	// wait for a load. In distributed mode it means loaded on a healthy node.
	Loaded bool `json:"loaded,omitempty"`
}

// ModelCapabilitiesResponse is the envelope returned by /v1/models/capabilities.
// It mirrors ModelsDataResponse so a client can treat it as an enriched
// drop-in for /v1/models.
type ModelCapabilitiesResponse struct {
	Object string              `json:"object"`
	Data   []ModelCapabilities `json:"data"`
}

// AudioOutputOptions is the "audio" request object of a chat completion.
type AudioOutputOptions struct {
	// Voice is passed to the backend as a hint. Its meaning is the backend's.
	Voice string `json:"voice,omitempty"`
	// Format is "wav" (default) or "pcm16".
	Format string `json:"format,omitempty"`
}

// AudioOutputState holds the resolved audio output of one chat request and
// the audio the backend returned for each completion. A retry of a completion
// overwrites the clip of its earlier attempt.
type AudioOutputState struct {
	Voice  string
	Format string

	completions []AudioClip
}

// AudioClip is raw signed 16-bit little-endian mono PCM and its sample rate.
type AudioClip struct {
	PCM        []byte
	SampleRate int
}

// Set stores the audio of completion i, replacing an earlier attempt.
func (a *AudioOutputState) Set(i int, pcm []byte, sampleRate int) {
	for len(a.completions) <= i {
		a.completions = append(a.completions, AudioClip{})
	}
	a.completions[i] = AudioClip{PCM: pcm, SampleRate: sampleRate}
}

// Clip returns the audio of completion i, if the backend returned any.
func (a *AudioOutputState) Clip(i int) (AudioClip, bool) {
	if i < 0 || i >= len(a.completions) || len(a.completions[i].PCM) == 0 {
		return AudioClip{}, false
	}
	return a.completions[i], true
}
