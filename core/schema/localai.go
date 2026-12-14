package schema

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/mudler/LocalAI/core/services/hosttelemetry"
	gopsutil "github.com/shirou/gopsutil/v3/process"
)

type BackendMonitorRequest struct {
	BasicModelRequest
}

// ModelLoadRequest asks LocalAI to pre-load a model into memory by name, so the
// first request that uses it pays no cold-start load cost. For a realtime
// pipeline model, every configured sub-model (VAD, transcription, LLM, TTS,
// sound_detection, voice_recognition) is loaded instead of the pipeline stub.
// It is the inverse of the /backend/shutdown request.
type ModelLoadRequest struct {
	BasicModelRequest
	Lease bool `json:"lease,omitempty"`
}

// ModelLoadResponse reports the outcome of a /backend/load call.
type ModelLoadResponse struct {
	LeaseID      string     `json:"lease_id,omitempty"`
	LeaseExpires *time.Time `json:"lease_expires,omitempty"`
	// Loaded lists the model names actually resident in memory after the call.
	// For a pipeline model these are its sub-models, not the pipeline name.
	Loaded []string `json:"loaded"`
	// Message is a short human-readable status ("model loaded", or an error).
	Message string `json:"message"`
}

type TokenMetricsRequest struct {
	BasicModelRequest
}

type BackendMonitorResponse struct {
	MemoryInfo    *gopsutil.MemoryInfoStat
	MemoryPercent float32
	CPUPercent    float64
}

type GalleryResponse struct {
	ID        string `json:"uuid"`
	StatusURL string `json:"status"`

	EstimatedVRAMBytes   uint64 `json:"estimated_vram_bytes,omitempty"`
	EstimatedVRAMDisplay string `json:"estimated_vram_display,omitempty"`
	EstimatedSizeBytes   uint64 `json:"estimated_size_bytes,omitempty"`
	EstimatedSizeDisplay string `json:"estimated_size_display,omitempty"`
}

// VideoReference is one reference video, given as an ordered list of frames.
type VideoReference struct {
	Frames []string `json:"frames" yaml:"frames"`                   // ordered frame images: URL, base64 or data URI
	FPS    int32    `json:"fps,omitempty" yaml:"fps,omitempty"`     // frame rate of the source frames; 0 means the backend default
	Audio  string   `json:"audio,omitempty" yaml:"audio,omitempty"` // optional audio paired with this video
}

type VideoRequest struct {
	BasicModelRequest
	Prompt         string            `json:"prompt" yaml:"prompt"`                                       // text description of the video to generate
	NegativePrompt string            `json:"negative_prompt" yaml:"negative_prompt"`                     // things to avoid in the output
	StartImage     string            `json:"start_image" yaml:"start_image"`                             // URL or base64 of the first frame
	EndImage       string            `json:"end_image" yaml:"end_image"`                                 // URL or base64 of the last frame
	Audio          string            `json:"audio,omitempty" yaml:"audio,omitempty"`                     // URL or base64 audio for audio-conditioned generation
	RefImages      []string          `json:"ref_images,omitempty" yaml:"ref_images,omitempty"`           // reference images (URL, base64 or data URI); exclusive with start_image/end_image
	RefVideos      []VideoReference  `json:"ref_videos,omitempty" yaml:"ref_videos,omitempty"`           // reference videos as frame lists; exclusive with start_image/end_image
	RefAudios      []string          `json:"ref_audios,omitempty" yaml:"ref_audios,omitempty"`           // reference audio clips (WAV); exclusive with start_image/end_image
	Width          int32             `json:"width" yaml:"width"`                                         // output width in pixels
	Height         int32             `json:"height" yaml:"height"`                                       // output height in pixels
	NumFrames      int32             `json:"num_frames" yaml:"num_frames"`                               // total number of frames to generate
	FPS            int32             `json:"fps" yaml:"fps"`                                             // frames per second
	Seconds        string            `json:"seconds,omitempty" yaml:"seconds,omitempty"`                 // duration in seconds (alternative to num_frames)
	Size           string            `json:"size,omitempty" yaml:"size,omitempty"`                       // WxH shorthand (e.g. "512x512")
	InputReference string            `json:"input_reference,omitempty" yaml:"input_reference,omitempty"` // reference image or video URL
	Seed           int32             `json:"seed" yaml:"seed"`                                           // random seed for reproducibility
	CFGScale       float32           `json:"cfg_scale" yaml:"cfg_scale"`                                 // classifier-free guidance scale
	Step           int32             `json:"step" yaml:"step"`                                           // number of diffusion steps
	ResponseFormat string            `json:"response_format" yaml:"response_format"`                     // output format (url or b64_json)
	Params         map[string]string `json:"params,omitempty" yaml:"params,omitempty"`                   // backend-specific generation parameters
}

// @Description 3D asset generation request body. Generation is image-conditioned
// (TRELLIS.2 has no text-prompt path); the response is a binary glTF (.glb).
type Model3DRequest struct {
	BasicModelRequest
	Image          string            `json:"image" yaml:"image"`                                         // conditioning image: URL, base64, or data URI (required)
	Seed           int32             `json:"seed,omitempty" yaml:"seed,omitempty"`                       // random seed; <=0 picks a random seed
	Step           int32             `json:"step,omitempty" yaml:"step,omitempty"`                       // flow sampling steps (backend default 12)
	CFGScale       float32           `json:"cfg_scale,omitempty" yaml:"cfg_scale,omitempty"`             // classifier-free guidance scale (backend default 7.5)
	TextureSteps   int32             `json:"texture_steps,omitempty" yaml:"texture_steps,omitempty"`     // texture flow sampling steps (backend default 12)
	Quality        string            `json:"quality,omitempty" yaml:"quality,omitempty"`                 // mesh pipeline: auto|coarse|512|1024
	Background     string            `json:"background,omitempty" yaml:"background,omitempty"`           // background handling: auto|keep|black|white
	ResponseFormat string            `json:"response_format,omitempty" yaml:"response_format,omitempty"` // output format (url or b64_json)
	Params         map[string]string `json:"params,omitempty" yaml:"params,omitempty"`                   // backend-specific generation parameters
}

// @Description Print-remesh an existing trellis2.cpp GLB. The multipart mesh
// is wrapped into a watertight manifold; detail is a percentage of the source
// bounding-box diagonal and the enclosing offset is derived automatically.
type Model3DRemeshRequest struct {
	BasicModelRequest
	Detail float32 `json:"detail,omitempty" yaml:"detail,omitempty" form:"detail"` // detail size in percent (0.35–2.5; default 0.5)
}

// @Description TTS request body
type TTSRequest struct {
	BasicModelRequest
	Input      string `json:"input" yaml:"input"`                                         // text input
	Voice      string `json:"voice" yaml:"voice"`                                         // voice audio file or speaker id
	Backend    string `json:"backend" yaml:"backend"`                                     // backend engine override
	Language   string `json:"language,omitempty" yaml:"language,omitempty"`               // (optional) language to use with TTS model
	Format     string `json:"response_format,omitempty" yaml:"response_format,omitempty"` // (optional) output format
	Stream     bool   `json:"stream,omitempty" yaml:"stream,omitempty"`                   // (optional) enable streaming TTS
	SampleRate int    `json:"sample_rate,omitempty" yaml:"sample_rate,omitempty"`         // (optional) desired output sample rate
	// Speed is the OpenAI `speed` field (0.25-4.0). It is a pointer so an
	// explicit `"speed": 0` (invalid, rejected with 400) is distinguishable
	// from an omitted field (left at the backend default). It is normalised
	// into Params["speed"] so it reaches the backend over the same channel as
	// the other per-request generation parameters.
	Speed *float32 `json:"speed,omitempty" yaml:"speed,omitempty"`
	// Instructions is a free-form, per-request style/voice description. It maps to
	// the OpenAI `instructions` field and is forwarded to the backend so expressive
	// TTS models (e.g. Qwen3-TTS CustomVoice/VoiceDesign) can vary tone or designed
	// voice per request instead of only via the static YAML option.
	Instructions string `json:"instructions,omitempty" yaml:"instructions,omitempty"`
	// Params carries optional, backend-specific per-request generation parameters
	// (LocalAI extension, e.g. Chatterbox exaggeration/cfg_weight/temperature).
	Params map[string]string `json:"params,omitempty" yaml:"params,omitempty"`
}

// @Description VAD request body
type VADRequest struct {
	BasicModelRequest
	Audio []float32 `json:"audio" yaml:"audio"` // raw audio samples as float32 PCM
	// Dst is the temp file of a multipart upload. The handler sets it.
	// JSON and form binding skip it, so a caller cannot name a server path.
	Dst string `json:"-" yaml:"-" form:"-"`
}

type VADSegment struct {
	Start float32 `json:"start" yaml:"start"`
	End   float32 `json:"end" yaml:"end"`
}

type VADResponse struct {
	Segments []VADSegment `json:"segments" yaml:"segments"`
}

type StoreCommon struct {
	Backend string `json:"backend,omitempty" yaml:"backend,omitempty"`
}
type StoresSet struct {
	Store string `json:"store,omitempty" yaml:"store,omitempty"`

	Keys   [][]float32 `json:"keys" yaml:"keys"`
	Values []string    `json:"values" yaml:"values"`
	StoreCommon
}

type StoresDelete struct {
	Store string `json:"store,omitempty" yaml:"store,omitempty"`

	Keys [][]float32 `json:"keys"`
	StoreCommon
}

type StoresGet struct {
	Store string `json:"store,omitempty" yaml:"store,omitempty"`

	Keys [][]float32 `json:"keys" yaml:"keys"`
	StoreCommon
}

type StoresGetResponse struct {
	Keys   [][]float32 `json:"keys" yaml:"keys"`
	Values []string    `json:"values" yaml:"values"`
}

type StoresFind struct {
	Store string `json:"store,omitempty" yaml:"store,omitempty"`

	Key  []float32 `json:"key" yaml:"key"`
	Topk int       `json:"topk" yaml:"topk"`
	StoreCommon
}

type StoresFindResponse struct {
	Keys         [][]float32 `json:"keys" yaml:"keys"`
	Values       []string    `json:"values" yaml:"values"`
	Similarities []float32   `json:"similarities" yaml:"similarities"`
}

type SysInfoModel struct {
	ID string `json:"id"`
	// Backend is the engine serving this model. The loader knows only the ID,
	// so it is resolved from the model's config; empty when the model was
	// loaded without one (a loose file, or a config since removed).
	Backend string `json:"backend,omitempty"`
	// Process is the backend process serving the model on this host. Absent
	// when the model has no local process (a distributed worker holds it) or
	// the process could not be read.
	Process *SysInfoProcess `json:"process,omitempty"`
	// SizeVRAM is DRM-accounted resident device memory in bytes. Nil means
	// the backend process tree has no complete supported reading.
	SizeVRAM *uint64 `json:"size_vram,omitempty"`
	// MemoryFit is what the backend's memory fit decided when it loaded the
	// model (llama.cpp only). Absent when the backend sent none.
	MemoryFit *MemoryFit `json:"memory_fit,omitempty"`
	// EngineDefaults says which devices the backend loaded the model on and
	// what each switch of LocalAI's llama.cpp patches does there (llama.cpp
	// only). Absent when the backend sent none.
	EngineDefaults *EngineDefaults          `json:"engine_defaults,omitempty"`
	Live           *hosttelemetry.LivePoint `json:"live,omitempty"`
	// TokensPerSecond is the generation rate of the model on this machine
	// over the last 10 s. Absent when the model did not generate.
	TokensPerSecond *float64 `json:"tokens_per_second,omitempty"`
	// TTFTP50Ms is the median time to first token of the model on this
	// machine over the last 5 min. Absent when no request gave one.
	TTFTP50Ms *float64 `json:"ttft_p50_ms,omitempty"`
}

// EngineDefaults is what the llama.cpp backend detected for a load and what
// each runtime switch of LocalAI's llama.cpp patches resolved to on that
// hardware. The patches answer for themselves (the CUDA and HIP ones through
// patches/0090); LocalAI keeps no hardware table and passes it through. Built
// by backend/cpp/llama-cpp/patch_report.h.
type EngineDefaults struct {
	// Devices are the GPUs the model is on, in order. Empty on CPU only.
	Devices []EngineDevice `json:"devices"`
	// Switches lists the patch switches the backend could answer for. A
	// switch that is missing is unknown (an older backend, or a llama.cpp
	// tree without the patch report).
	Switches []EngineSwitch `json:"switches"`
	// Drafting is the speculative decoding decision of this load. Absent
	// when the model has no drafter, or the backend does not report it.
	Drafting *EngineDrafting `json:"drafting,omitempty"`
	// PromptCache is the RAM prompt cache of this load. Absent when the
	// cache is off, or the backend does not report it.
	PromptCache *EnginePromptCache `json:"prompt_cache,omitempty"`
}

// EnginePromptCache is the size of the RAM prompt cache of a load.
type EnginePromptCache struct {
	// RAMMiB is the size limit of the RAM prompt cache, in MiB.
	RAMMiB int64 `json:"ram_mib"`
	// QueueMiB is the size limit of the states waiting for the disk tier,
	// in MiB. 0 without the disk tier.
	QueueMiB int64 `json:"queue_mib"`
	// SetBy is "auto" (the model file sets no cache_ram: the backend sized
	// it from the free memory after the load) or "model" (cache_ram or
	// --cache-ram).
	SetBy string `json:"set_by"`
}

// EngineDrafting is the draft mode a load resolved to (model option
// spec_mode). It is the decision at load time: in automatic mode the choice
// between drafting and plain decoding follows the load, and only the backend
// log shows it.
type EngineDrafting struct {
	// Mode is "auto" (the backend measures drafting against plain decoding
	// while it serves and keeps the faster), "adaptive" (always draft, with
	// an adaptive length), "fixed" (always draft NMax tokens) or "off".
	Mode string `json:"mode"`
	// SetBy is "default" (nothing set), "model" (spec_mode or the older
	// spec_adaptive option) or "flag" (a flag passed through to llama.cpp).
	SetBy string `json:"set_by"`
	// Types are the drafting kinds of the load, for example "draft-mtp".
	Types []string `json:"types"`
	// NMax is the longest draft, in tokens.
	NMax int `json:"n_max"`
	// NMaxSetBy is "auto" (automatic mode chose NMax), "model" (spec_n_max)
	// or "default" (llama.cpp's value).
	NMaxSetBy string `json:"n_max_set_by"`
	// PMin is the acceptance threshold: the drafter stops a draft when it is
	// less sure than this. Absent from older backends.
	PMin *float64 `json:"p_min,omitempty"`
	// PMinSetBy is "auto" (automatic mode chose PMin for the drafter),
	// "model" (spec_p_min) or "default" (llama.cpp's value).
	PMinSetBy string `json:"p_min_set_by,omitempty"`
	// MaxStreams is the number of generating requests above which drafting
	// pauses; 0 never pauses. Absent in builds without paged serving.
	MaxStreams *int `json:"max_streams,omitempty"`
	// MaxStreamsSetBy is "model" (spec_max_streams), "auto" (automatic mode
	// chose it for the drafter: 0 for every drafter) or "default".
	MaxStreamsSetBy string `json:"max_streams_set_by,omitempty"`
}

// EngineDevice is one device of an EngineDefaults report.
type EngineDevice struct {
	// Name is the device's own name, for example "NVIDIA GB10".
	Name string `json:"name"`
	// Backend is ggml's backend of the device: CUDA, ROCm, Metal, Vulkan...
	Backend string `json:"backend"`
	// Memory is "shared" (the GPU uses the system memory: GB10, Thor, Apple,
	// integrated GPUs) or "separate" (its own memory).
	Memory string `json:"memory"`
	// Generation is the GPU architecture when the backend knows it, for
	// example "sm_121" (NVIDIA) or "gfx1151" (AMD).
	Generation string `json:"generation,omitempty"`
}

// EngineSwitch is what one patch switch does on the devices of a load.
type EngineSwitch struct {
	// Option is the model option of the switch, for example
	// "localai_pdl_stage".
	Option string `json:"option"`
	// State is "on" (the patch runs on this hardware), "off" (it runs the
	// upstream code: switched off, or its automatic choice is off for this
	// GPU) or "not_used" (the hardware has nothing the patch changes).
	State string `json:"state"`
	// SetBy is "default" (nothing set), "model" (the model option),
	// "maximum" (the Maximum level of its speed row turned it on for this
	// device) or "environment" (the variable was set when the backend
	// started).
	SetBy string `json:"set_by"`
	// Detail lists the weight types the patch is limited to on this GPU,
	// comma separated, when it is (localai_moe_group_small on Automatic).
	Detail string `json:"detail,omitempty"`
}

// MemoryFit is what llama.cpp's memory fit (--fit) decided for a load: how
// many layers went to the GPUs, how many of those keep their MoE expert
// weights in host memory, and the context. The backend builds it
// (backend/cpp/llama-cpp/fit_report.h); LocalAI passes it through.
type MemoryFit struct {
	// Status is "off" (the fit is disabled), "unchanged" (everything fits
	// as requested), "adjusted" (the fit moved layers or experts to host
	// memory, or reduced the context), "failed" (the fit gave up and the
	// load used the given values; Reason says why) or "error".
	Status string `json:"status"`
	// Reason is llama.cpp's message when the fit gave up, for example
	// "n_gpu_layers already set by user to 999, abort".
	Reason string `json:"reason,omitempty"`
	// AutoLayers is true when gpu_layers was left unset, so the fit chose
	// the layer placement.
	AutoLayers bool `json:"auto_layers"`
	// GPULayers of TotalLayers layers are on the GPUs. As in llama.cpp's
	// log, the output layer counts as one layer.
	GPULayers   int `json:"gpu_layers"`
	TotalLayers int `json:"total_layers"`
	// ExpertHostLayers is the number of GPU layers whose FFN or MoE expert
	// weights stay in host memory.
	ExpertHostLayers int `json:"expert_host_layers"`
	// ContextSize is the context of the loaded model, ContextRequested the
	// one LocalAI asked for (0: the model's own).
	ContextSize      int `json:"context_size"`
	ContextRequested int `json:"context_requested"`
	// Devices lists the GPUs in order.
	Devices []MemoryFitDevice `json:"devices,omitempty"`

	// The fields below come from fit_stream, the host-memory part of the
	// fit (llama.cpp option fit_stream). They are absent when the backend
	// has no fit_stream.

	// FitStream is "off", "auto" or "on".
	FitStream string `json:"fit_stream,omitempty"`
	// MoECacheMiB is the GPU cache for MoE experts in host memory, in MiB;
	// MoECacheAuto is true when fit_stream sized it.
	MoECacheMiB  int64 `json:"moe_cache_mib,omitempty"`
	MoECacheAuto bool  `json:"moe_cache_auto,omitempty"`
	// LoadMode, Repack and NoHost say how the weights were loaded.
	LoadMode string `json:"load_mode,omitempty"`
	Repack   *bool  `json:"repack,omitempty"`
	NoHost   *bool  `json:"no_host,omitempty"`
	// HostWeightsMiB is what the load needs in host memory (weights,
	// context and compute buffers); RAMAvailMiB is the RAM available to the
	// backend (the smaller of MemAvailable and its cgroup's headroom). -1 or
	// absent: not measured or unknown.
	HostWeightsMiB *int64 `json:"host_weights_mib,omitempty"`
	RAMAvailMiB    *int64 `json:"ram_avail_mib,omitempty"`
	// Streaming is true when the host weights do not fit in RAM and are
	// read on demand from the mapped model file.
	Streaming bool `json:"streaming,omitempty"`
	// StreamReasons says why fit_stream changed what it changed.
	StreamReasons []string `json:"stream_reasons,omitempty"`
	// MoECacheHostMiB is the host tier of the MoE cache, in MiB: the routed
	// experts stay in the model file and are read into this much pinned RAM
	// as needed. Absent when off. NUbatch is the prompt ubatch fit_stream set
	// for it; absent when unchanged.
	MoECacheHostMiB int64 `json:"moe_cache_host_mib,omitempty"`
	NUbatch         int   `json:"n_ubatch,omitempty"`
}

// MemoryFitDevice is one GPU of a memory fit report. Layers and
// ExpertHostLayers are absent when the split across GPUs is not known.
type MemoryFitDevice struct {
	Name             string `json:"name"`
	Layers           *int   `json:"layers,omitempty"`
	ExpertHostLayers *int   `json:"expert_host_layers,omitempty"`
}

// SysInfoProcess is a point-in-time reading of one backend process.
type SysInfoProcess struct {
	PID int32 `json:"pid"`
	// RSSBytes is resident host memory. Weights offloaded to a GPU are not
	// in it.
	RSSBytes      uint64  `json:"rss_bytes"`
	MemoryPercent float32 `json:"memory_percent"`
	// CPUPercent is the share of the whole host's CPU used since the previous
	// reading, 0-100. Absent on the first reading of a process.
	CPUPercent *float64  `json:"cpu_percent,omitempty"`
	StartedAt  time.Time `json:"started_at,omitzero"`
}

type SystemInformationResponse struct {
	Backends []string       `json:"backends"`      // available backend engines
	Models   []SysInfoModel `json:"loaded_models"` // currently loaded models
}

type DetectionRequest struct {
	BasicModelRequest
	Image     string    `json:"image"`               // URL or base64-encoded image to analyze
	Prompt    string    `json:"prompt,omitempty"`    // Text prompt (for SAM 3 PCS mode)
	Points    []float32 `json:"points,omitempty"`    // Point coordinates as [x,y,label,...] triples (label: 1=pos, 0=neg)
	Boxes     []float32 `json:"boxes,omitempty"`     // Box coordinates as [x1,y1,x2,y2,...] quads
	Threshold float32   `json:"threshold,omitempty"` // Detection confidence threshold
}

type DetectionResponse struct {
	Detections []Detection `json:"detections"`
}

type Detection struct {
	X          float32 `json:"x"`
	Y          float32 `json:"y"`
	Width      float32 `json:"width"`
	Height     float32 `json:"height"`
	ClassName  string  `json:"class_name"`
	Confidence float32 `json:"confidence,omitempty"`
	Mask       string  `json:"mask,omitempty"` // base64-encoded PNG segmentation mask
}

// DepthRequest is the request body for the /v1/depth endpoint. It exposes the
// full Depth Anything 3 output surface; the include_* flags and exports let a
// caller ask for less work (e.g. depth only, or depth+pose without the point
// cloud).
type DepthRequest struct {
	BasicModelRequest
	Image             string   `json:"image"`                        // URL or base64-encoded image to analyze
	IncludeDepth      bool     `json:"include_depth,omitempty"`      // return the per-pixel depth map
	IncludeConfidence bool     `json:"include_confidence,omitempty"` // return the per-pixel confidence map (DualDPT)
	IncludePose       bool     `json:"include_pose,omitempty"`       // return camera extrinsics/intrinsics (DualDPT)
	IncludeSky        bool     `json:"include_sky,omitempty"`        // return the per-pixel sky map (mono models)
	IncludePoints     bool     `json:"include_points,omitempty"`     // back-project to a 3D point cloud (DualDPT)
	PointsConfThresh  float32  `json:"points_conf_thresh,omitempty"` // keep points with confidence >= this threshold
	Exports           []string `json:"exports,omitempty"`            // requested exports: "glb", "colmap"
}

// ForecastRows is a list of equally long numeric rows (variates or
// covariates), oldest step first. A JSON null is a missing value and is held
// as a nil pointer.
type ForecastRows [][]*float64

// ForecastTarget is ForecastRows that also accepts a flat array as shorthand
// for a single variate: [1, 2, 3] reads as [[1, 2, 3]].
type ForecastTarget ForecastRows

// UnmarshalJSON accepts both the nested form and the flat shorthand.
func (t *ForecastTarget) UnmarshalJSON(data []byte) error {
	var rows [][]*float64
	if err := json.Unmarshal(data, &rows); err == nil {
		*t = rows
		return nil
	}
	var flat []*float64
	if err := json.Unmarshal(data, &flat); err != nil {
		return fmt.Errorf("target must be an array of numbers or an array of arrays of numbers")
	}
	*t = ForecastTarget{flat}
	return nil
}

// ForecastSeries is one time series of a /v1/forecast request.
type ForecastSeries struct {
	ID     string         `json:"id,omitempty"` // echoed back in the matching result
	Target ForecastTarget `json:"target"`       // [V][T] or [T], null = missing
	// PastCovariates is [C][T]: numeric covariates known only for the past.
	PastCovariates ForecastRows `json:"past_covariates,omitempty"`
	// KnownCovariates is [C][T+H]: numeric covariates known for the future too.
	KnownCovariates ForecastRows `json:"known_covariates,omitempty"`
	// PastCategorical is [C][T]: integer category codes for the past.
	PastCategorical ForecastRows `json:"past_categorical,omitempty"`
	// KnownCategorical is [C][T+H]: integer category codes for the future too.
	KnownCategorical ForecastRows `json:"known_categorical,omitempty"`
}

// ForecastRequest is the request body for the /v1/forecast endpoint.
type ForecastRequest struct {
	BasicModelRequest
	PredictionLength   int              `json:"prediction_length"`             // steps to forecast
	Quantiles          []float64        `json:"quantiles,omitempty"`           // levels to return; default 0.1, 0.5, 0.9
	MaxContext         int              `json:"max_context,omitempty"`         // cap on history used; 0 = model default
	SymmetricAveraging *bool            `json:"symmetric_averaging,omitempty"` // null = model default
	ClipNonnegative    *bool            `json:"clip_nonnegative,omitempty"`    // null = model default
	Series             []ForecastSeries `json:"series"`
}

// ForecastVariate holds the forecast of one variate.
type ForecastVariate struct {
	Index int `json:"index"`
	// Values is [Q][H]: Values[q][h] is quantile_levels[q] at step h.
	Values [][]float32 `json:"values"`
}

// ForecastSeriesResult is the forecast of one input series.
type ForecastSeriesResult struct {
	Index    int               `json:"index"` // position of the series in the request
	ID       string            `json:"id,omitempty"`
	Variates []ForecastVariate `json:"variates"`
}

// ForecastResponse is the JSON response for the /v1/forecast endpoint.
type ForecastResponse struct {
	Object           string                 `json:"object"`
	Model            string                 `json:"model"`
	PredictionLength int                    `json:"prediction_length"`
	QuantileLevels   []float64              `json:"quantile_levels"`
	Data             []ForecastSeriesResult `json:"data"`
}

// DepthResponse is the JSON response for the /v1/depth endpoint, mirroring the
// DepthResponse proto.
type DepthResponse struct {
	Width       int32     `json:"width"`
	Height      int32     `json:"height"`
	Depth       []float32 `json:"depth,omitempty"`        // width*height row-major metric depth
	Confidence  []float32 `json:"confidence,omitempty"`   // width*height row-major confidence (DualDPT)
	Sky         []float32 `json:"sky,omitempty"`          // width*height row-major sky map (mono)
	Extrinsics  []float32 `json:"extrinsics,omitempty"`   // 12 floats, 3x4 row-major (world-to-camera)
	Intrinsics  []float32 `json:"intrinsics,omitempty"`   // 9 floats, 3x3 row-major
	NumPoints   int32     `json:"num_points,omitempty"`   // number of 3D points
	Points      []float32 `json:"points,omitempty"`       // num_points*3 xyz, world space
	PointColors string    `json:"point_colors,omitempty"` // base64-encoded num_points*3 uint8 rgb
	ExportURLs  []string  `json:"export_urls,omitempty"`  // one URL per requested export; a data URI when content may not be stored
	IsMetric    bool      `json:"is_metric"`              // depth is in metric units
}

// ─── Face recognition ──────────────────────────────────────────────
//
// FacialArea describes a bounding box for a detected face.
type FacialArea struct {
	X float32 `json:"x"`
	Y float32 `json:"y"`
	W float32 `json:"w"`
	H float32 `json:"h"`
}

// FaceVerifyRequest compares two images to decide whether they depict
// the same person. Img1 and Img2 accept URL, base64, or data-URI.
type FaceVerifyRequest struct {
	BasicModelRequest
	Img1         string  `json:"img1"`
	Img2         string  `json:"img2"`
	Threshold    float32 `json:"threshold,omitempty"`
	AntiSpoofing bool    `json:"anti_spoofing,omitempty"`
}

type FaceVerifyResponse struct {
	Verified         bool       `json:"verified"`
	Distance         float32    `json:"distance"`
	Threshold        float32    `json:"threshold"`
	Confidence       float32    `json:"confidence"`
	Model            string     `json:"model"`
	Img1Area         FacialArea `json:"img1_area"`
	Img2Area         FacialArea `json:"img2_area"`
	ProcessingTimeMs float32    `json:"processing_time_ms,omitempty"`
	// Liveness fields are only populated when the request set
	// anti_spoofing=true. Pointers keep them fully absent from the
	// JSON response otherwise, so callers can tell "not checked"
	// apart from "checked and fake" (which would collapse to zero
	// values with plain bool+omitempty).
	Img1IsReal         *bool    `json:"img1_is_real,omitempty"`
	Img1AntispoofScore *float32 `json:"img1_antispoof_score,omitempty"`
	Img2IsReal         *bool    `json:"img2_is_real,omitempty"`
	Img2AntispoofScore *float32 `json:"img2_antispoof_score,omitempty"`
}

// FaceAnalyzeRequest asks the backend for demographic attributes on
// every face detected in Img.
type FaceAnalyzeRequest struct {
	BasicModelRequest
	Img          string   `json:"img"`
	Actions      []string `json:"actions,omitempty"` // subset of {"age","gender","emotion","race"}
	AntiSpoofing bool     `json:"anti_spoofing,omitempty"`
}

type FaceAnalyzeResponse struct {
	Faces []FaceAnalysis `json:"faces"`
}

type FaceAnalysis struct {
	Region          FacialArea         `json:"region"`
	FaceConfidence  float32            `json:"face_confidence"`
	Age             float32            `json:"age,omitempty"`
	DominantGender  string             `json:"dominant_gender,omitempty"`
	Gender          map[string]float32 `json:"gender,omitempty"`
	DominantEmotion string             `json:"dominant_emotion,omitempty"`
	Emotion         map[string]float32 `json:"emotion,omitempty"`
	DominantRace    string             `json:"dominant_race,omitempty"`
	Race            map[string]float32 `json:"race,omitempty"`
	// Liveness fields — see FaceVerifyResponse for why these are pointers.
	IsReal         *bool    `json:"is_real,omitempty"`
	AntispoofScore *float32 `json:"antispoof_score,omitempty"`
}

// FaceEmbedRequest extracts a face embedding from an image. Distinct
// from /v1/embeddings (which is OpenAI-compatible and text-only); this
// endpoint accepts URL / base64 / data-URI image inputs.
type FaceEmbedRequest struct {
	BasicModelRequest
	Img string `json:"img"`
}

type FaceEmbedResponse struct {
	Embedding []float32 `json:"embedding"`
	Dim       int       `json:"dim"`
	Model     string    `json:"model,omitempty"`
}

// FaceRegisterRequest enrolls a face into the 1:N recognition store.
type FaceRegisterRequest struct {
	BasicModelRequest
	RegisteredAt time.Time         `json:"registered_at,omitempty"` // original enrollment time when replaying a saved embedding
	Embedding    []float32         `json:"embedding,omitempty"`
	Img          string            `json:"img"`
	Name         string            `json:"name"`
	Labels       map[string]string `json:"labels,omitempty"`
	Store        string            `json:"store,omitempty"` // vector store model; empty = local-store default
}

type FaceRegisterResponse struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RegisteredAt time.Time `json:"registered_at"`
}

// FaceIdentifyRequest runs 1:N recognition: embed the probe and
// return the top-K nearest registered faces.
type FaceIdentifyRequest struct {
	BasicModelRequest
	Img       string  `json:"img"`
	TopK      int     `json:"top_k,omitempty"`
	Threshold float32 `json:"threshold,omitempty"` // optional cutoff on distance
	Store     string  `json:"store,omitempty"`
}

type FaceIdentifyResponse struct {
	Matches []FaceIdentifyMatch `json:"matches"`
}

type FaceIdentifyMatch struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Labels     map[string]string `json:"labels,omitempty"`
	Distance   float32           `json:"distance"`
	Confidence float32           `json:"confidence"`
	Match      bool              `json:"match"` // true when distance <= threshold
}

// FaceForgetRequest removes a previously-registered face by ID.
type FaceForgetRequest struct {
	BasicModelRequest
	ID    string `json:"id"`
	Store string `json:"store,omitempty"`
}

// ─── Voice (speaker) recognition ───────────────────────────────────
//
// VoiceVerifyRequest compares two audio clips and reports whether they
// were spoken by the same speaker. Audio1/Audio2 accept URL, base64,
// or data-URI (the HTTP layer materialises the bytes to a temp file
// before calling the gRPC backend).
type VoiceVerifyRequest struct {
	BasicModelRequest
	Audio1       string  `json:"audio1"`
	Audio2       string  `json:"audio2"`
	Threshold    float32 `json:"threshold,omitempty"`
	AntiSpoofing bool    `json:"anti_spoofing,omitempty"`
}

type VoiceVerifyResponse struct {
	Verified         bool    `json:"verified"`
	Distance         float32 `json:"distance"`
	Threshold        float32 `json:"threshold"`
	Confidence       float32 `json:"confidence"`
	Model            string  `json:"model"`
	ProcessingTimeMs float32 `json:"processing_time_ms,omitempty"`
}

// VoiceAnalyzeRequest asks the backend for demographic attributes
// (age, gender, emotion) inferred from the audio clip.
type VoiceAnalyzeRequest struct {
	BasicModelRequest
	Audio   string   `json:"audio"`
	Actions []string `json:"actions,omitempty"` // subset of {"age","gender","emotion"}
}

type VoiceAnalyzeResponse struct {
	Segments []VoiceAnalysis `json:"segments"`
}

type VoiceAnalysis struct {
	Start           float32            `json:"start"`
	End             float32            `json:"end"`
	Age             float32            `json:"age,omitempty"`
	DominantGender  string             `json:"dominant_gender,omitempty"`
	Gender          map[string]float32 `json:"gender,omitempty"`
	DominantEmotion string             `json:"dominant_emotion,omitempty"`
	Emotion         map[string]float32 `json:"emotion,omitempty"`
}

// VoiceEmbedRequest extracts a speaker embedding from an audio clip.
// Distinct from /v1/embeddings (OpenAI-compatible, text-only) — this
// endpoint accepts URL / base64 / data-URI audio inputs.
type VoiceEmbedRequest struct {
	BasicModelRequest
	Audio string `json:"audio"`
}

type VoiceEmbedResponse struct {
	Embedding []float32 `json:"embedding"`
	Dim       int       `json:"dim"`
	Model     string    `json:"model,omitempty"`
}

// VoiceRegisterRequest enrolls a speaker into the 1:N identification store.
type VoiceRegisterRequest struct {
	SpeakerProfiles *SpeakerProfiles `json:"speaker_profiles,omitempty"`
	SpeakerSlot     *int             `json:"speaker_slot,omitempty"`
	BasicModelRequest
	Audio  string            `json:"audio"`
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
	Store  string            `json:"store,omitempty"`
}

type VoiceRegisterResponse struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RegisteredAt time.Time `json:"registered_at"`
}

// VoiceIdentifyRequest runs 1:N recognition: embed the probe and
// return the top-K nearest registered speakers.
type VoiceIdentifyRequest struct {
	BasicModelRequest
	Audio     string  `json:"audio"`
	TopK      int     `json:"top_k,omitempty"`
	Threshold float32 `json:"threshold,omitempty"`
	Store     string  `json:"store,omitempty"`
}

type VoiceIdentifyResponse struct {
	Matches []VoiceIdentifyMatch `json:"matches"`
}

type VoiceIdentifyMatch struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Labels     map[string]string `json:"labels,omitempty"`
	Distance   float32           `json:"distance"`
	Confidence float32           `json:"confidence"`
	Match      bool              `json:"match"`
}

// VoiceForgetRequest removes a previously-registered speaker by ID.
type VoiceForgetRequest struct {
	BasicModelRequest
	ID    string `json:"id"`
	Store string `json:"store,omitempty"`
}

type ImportModelRequest struct {
	URI         string          `json:"uri"`
	Preferences json.RawMessage `json:"preferences,omitempty"`
}

// KnownBackend describes a backend that the importer knows about.
// Used by GET /backends/known to populate the import form dropdown.
type KnownBackend struct {
	Name        string `json:"name"`
	Modality    string `json:"modality"`
	AutoDetect  bool   `json:"auto_detect"`
	Description string `json:"description,omitempty"`
	// Installed is true when the backend is currently present on disk — i.e. it
	// appears in gallery.ListSystemBackends(systemState) — or, in distributed
	// mode, on any worker node. Importer-registered or curated pref-only
	// backends default to false unless they are installed somewhere. The import
	// form uses this to warn users that submitting an import may trigger an
	// automatic backend download.
	Installed bool `json:"installed"`
}

// SettingsResponse is the response type for settings API operations
type SettingsResponse struct {
	Success         bool   `json:"success"`
	Error           string `json:"error,omitempty"`
	Message         string `json:"message,omitempty"`
	RestartRequired bool   `json:"restart_required"`
	// MemoryRevision is the revision of the cluster memory settings after a
	// save (distributed mode), or the current one on a 409.
	MemoryRevision int64 `json:"memory_revision,omitempty"`
	// SettingsRevision is the revision of the cluster-wide runtime settings
	// after a save (distributed mode), or the current one on a 409.
	SettingsRevision int64 `json:"settings_revision,omitempty"`
}

// RouterDecideRequest is the input for POST /api/router/decide — the
// programmatic decision-oracle endpoint. Given the name of a router
// model (a ModelConfig that carries a `router:` block) and a prompt,
// the endpoint returns the classifier's label set plus the candidate
// model the in-band RouteModel middleware would have chosen. The
// endpoint does NOT rewrite any request, forward to a backend, or
// record a row in the decision store — it is a pure decision oracle
// for external routers that want LocalAI's classifier opinion without
// committing LocalAI to handle the request.
type RouterDecideRequest struct {
	// Router is the name of the router model (a ModelConfig with a
	// `router:` block). Required.
	Router string `json:"router"`
	// Input is the user-visible prompt text to classify. Required.
	// Schema-shape extraction (chat-message concatenation, etc.) is
	// the caller's responsibility — matches the Probe contract used
	// by the in-band middleware.
	Input string `json:"input"`
}

// RouterDecideResponse carries the classifier's decision plus the
// resolved candidate. Mirrors router.Decision with the addition of
// Candidate/Fallback so the caller learns which downstream model
// would have served the request without re-implementing the
// label-set → candidate match locally.
type RouterDecideResponse struct {
	// Router echoes the requested router model.
	Router string `json:"router"`
	// Classifier is the classifier name that produced the decision
	// (e.g. "score").
	Classifier string `json:"classifier"`
	// Labels is the set of active policy labels.
	Labels []string `json:"labels"`
	// Candidate is the model that would be routed to. Empty when no
	// candidate covers Labels AND no fallback is configured.
	Candidate string `json:"candidate,omitempty"`
	// Fallback is true when Candidate is the router's configured
	// fallback because no candidate covered Labels. Lets callers
	// distinguish "matched" from "fell back" without comparing names.
	Fallback bool `json:"fallback,omitempty"`
	// Score is the top label's softmax probability (the
	// classifier-side confidence signal).
	Score float64 `json:"score"`
	// LatencyMs is the classifier's wall-clock cost.
	LatencyMs int64 `json:"latency_ms"`
	// Cached is true when the decision came from the L2 embedding
	// cache rather than a fresh classifier run.
	Cached bool `json:"cached,omitempty"`
	// CacheSimilarity carries the cosine similarity of the cache hit
	// (0 when not cached).
	CacheSimilarity float64 `json:"cache_similarity,omitempty"`
	// NearestSimilarity is the cosine similarity of the closest KNN
	// corpus entry — populated by the knn classifier even when the
	// decision fell back because the probe was out of corpus range.
	// 0 for other classifiers.
	NearestSimilarity float64 `json:"nearest_similarity,omitempty"`
	// Neighbors lists the corpus entries the knn classifier retrieved,
	// by descending similarity, including ones below the similarity
	// gate. Empty for other classifiers.
	Neighbors []RouterDecideNeighbor `json:"neighbors,omitempty"`
}

// RouterDecideNeighbor is one KNN corpus neighbour in a decide
// response (mirrors router.NeighborRef; schema stays import-free of
// the routing packages). ID is the corpus entry's content hash — the
// first 8 bytes of the SHA-256 of its text, hex-encoded — so callers
// that seeded the corpus can recompute text→ID locally and bucket
// decisions by corpus region; the text itself never leaves the server.
type RouterDecideNeighbor struct {
	ID         string   `json:"id,omitempty"`
	Similarity float64  `json:"similarity"`
	Labels     []string `json:"labels,omitempty"`
}

// RouterCorpusEntry is one labelled exemplar submitted to
// POST /api/router/{name}/corpus. The text is embedded server-side
// with the router's knn.embedding_model; labels must be declared in
// the router's policies.
type RouterCorpusEntry struct {
	Text   string   `json:"text"`
	Labels []string `json:"labels"`
}

// RouterCorpusAddRequest is the input for POST /api/router/{name}/corpus —
// bulk-seeds the KNN routing corpus. Corpus input is API-only by
// design: entries may contain example user content, so they are never
// entered through (or displayed in) the UI.
type RouterCorpusAddRequest struct {
	Entries []RouterCorpusEntry `json:"entries"`
}

// RouterCorpusAddResponse reports the outcome of a corpus seed call.
type RouterCorpusAddResponse struct {
	Router string `json:"router"`
	// Added is how many entries were embedded, persisted, and indexed.
	Added int `json:"added"`
	// Skipped counts entries whose text was already in the corpus —
	// duplicates are rejected rather than double-weighted.
	Skipped int `json:"skipped"`
	// Total is the corpus size after the call.
	Total int `json:"total"`
	// LabelCounts is the per-label exemplar count after the call.
	LabelCounts map[string]int `json:"label_counts"`
}

// RouterCorpusStatsResponse is the inspection surface for a router's
// KNN corpus: counts and configuration only — entry texts are never
// returned by any endpoint.
type RouterCorpusStatsResponse struct {
	Router         string         `json:"router"`
	StoreName      string         `json:"store_name"`
	EmbeddingModel string         `json:"embedding_model"`
	Total          int            `json:"total"`
	LabelCounts    map[string]int `json:"label_counts"`
	// EmbeddingModels lists the embedder fingerprints present in the
	// persisted corpus; more than one means part of the corpus is
	// pending re-embedding on the next load.
	EmbeddingModels []string `json:"embedding_models,omitempty"`
}

// RouterCorpusClearResponse reports how many entries a
// DELETE /api/router/{name}/corpus removed.
type RouterCorpusClearResponse struct {
	Router  string `json:"router"`
	Cleared int    `json:"cleared"`
}

// PIIDecideRequest is the input for POST /api/pii/decide — the
// programmatic PII-decision oracle. External routers call it before
// dispatching a request to learn whether the content carries PII and
// what action the configured pattern set would take. The endpoint
// inspects the text and returns findings + a suggested action; it
// does NOT mutate the input, record an audit event, or rewrite any
// downstream request. The caller composes the decision with its own
// policy (mask, block, or allow).
type PIIDecideRequest struct {
	// Text is the user-visible content to inspect. Required.
	Text string `json:"text"`
}

// PIIDecideResponse carries the redactor's findings.
// SuggestedAction is derived from the action ordering used by the
// internal redactor (block > mask > allow) so callers don't need to
// replicate that logic.
type PIIDecideResponse struct {
	// Findings is one entry per matched span — pattern id, byte
	// range, and audit-safe hash prefix (never the matched value).
	Findings []PIIFinding `json:"findings"`
	// SuggestedAction is the strongest action across all findings:
	// "block", "mask", or "allow" (no findings, or all findings
	// resolved to the allow action).
	SuggestedAction string `json:"suggested_action"`
	// RedactedPreview is the input with mask-action spans replaced
	// by their placeholders. Identical to Text when no findings or
	// when the strongest action is block/allow (which don't rewrite
	// content).
	RedactedPreview string `json:"redacted_preview"`
}

// PIIFinding mirrors pii.Span on the wire. Pattern is the pattern id
// that matched (e.g. "email"). HashPrefix is the first 8 chars of
// sha256(matched value) — lets admins correlate recurring leaks
// without recovering the value itself.
type PIIFinding struct {
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Pattern    string `json:"pattern"`
	HashPrefix string `json:"hash_prefix"`
}
