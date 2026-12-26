// Package llamacpp is the llama.cpp engine of enginesettings: the
// llama-server flags LocalAI maps to model config keys, the --model and
// --load-mode flags, the presets, and the "-ot" tensor placement helper.
package llamacpp

import (
	"path"
	"strings"

	es "github.com/mudler/LocalAI/pkg/enginesettings"
)

// ID is the id of the llama.cpp engine.
const ID = "llama-cpp"

// Binary is the program a built command starts with.
const Binary = "llama-server"

// loadModes lists the values accepted by --load-mode.
var loadModes = []string{"none", "mmap", "mlock", "mmap_mlock", "direct_io", "auto"}

func ignored(reason string, noValue bool, cli ...string) es.IgnoredFlag {
	return es.IgnoredFlag{CLI: cli, Reason: reason, NoValue: noValue}
}

// ignoredFlags are flags LocalAI sets itself or that would stop the server.
var ignoredFlags = []es.IgnoredFlag{
	ignored("LocalAI starts and addresses the backend process itself", false, "--host", "--port"),
	ignored("LocalAI handles API keys itself", false, "--api-key", "--api-key-file"),
	ignored("the model name is the name of the LocalAI model config", false, "-a", "--alias"),
	ignored("download the model with the gallery or the model import instead", false, "-hf", "--hf-repo", "-hfr", "-mu", "--model-url"),
	ignored("prints help and exits", true, "-h", "--help", "--usage"),
	ignored("prints the version and exits", true, "--version"),
	ignored("prints the license and exits", true, "--license"),
	ignored("prints the devices and exits", true, "--list-devices"),
	ignored("prints the cache and exits", true, "-cl", "--cache-list"),
}

// modelFlag sets parameters.model, the model file.
var modelFlag = es.SpecialFlag{
	CLI:   []string{"-m", "--model"},
	Paths: map[string]es.ValueType{"parameters.model": es.TypeString},
	Parse: func(p *es.ParseState, flag, v string, ok bool) {
		if !ok || v == "" {
			p.Unmap(flag, "", "missing value")
			return
		}
		p.Set("parameters.model", v)
		if strings.ContainsAny(v, `/\`) {
			p.Warn("the model %q is a path; LocalAI expects a file name inside the models directory", v)
		}
	},
	Build: func(b *es.BuildState) []string {
		if m := b.String("parameters.model"); m != "" {
			return []string{"-m", m}
		}
		return nil
	},
}

// loadModeFlag maps --load-mode onto mmap, mlock and direct_io. It sets all
// three, so the last of several flags wins.
var loadModeFlag = es.SpecialFlag{
	CLI:    []string{"--load-mode"},
	Covers: []string{"mmap", "mmlock", "direct_io"},
	Parse: func(p *es.ParseState, flag, v string, ok bool) {
		if !ok {
			p.Unmap(flag, "", "missing value")
			return
		}
		mode := strings.ToLower(v)
		mm, ml := new(bool), new(bool)
		dio := false
		switch strings.ReplaceAll(mode, "-", "_") {
		case "none":
		case "mmap":
			*mm = true
		case "mlock":
			*ml = true
		case "mmap_mlock", "mmap+mlock":
			*mm, *ml = true, true
		case "direct_io":
			dio = true
			mm, ml = nil, nil
		case "auto":
			p.Warn("--load-mode auto is not a LocalAI setting; mmap and mlock stay unset so the LocalAI default applies")
			mm, ml = nil, nil
		default:
			p.Unmap(flag, mode, "unknown load mode; expected one of "+strings.Join(loadModes, ", "))
			return
		}
		if mm != nil {
			p.Set("mmap", *mm)
		} else {
			p.Unset("mmap")
		}
		if ml != nil && *ml {
			p.Set("mmlock", true)
		} else {
			p.Unset("mmlock")
		}
		if dio {
			p.SetOption("direct_io", "direct_io:true")
		} else {
			p.UnsetOption("direct_io")
		}
	},
	Build: func(b *es.BuildState) []string {
		mmap, mlock := b.Bool("mmap"), b.Bool("mmlock")
		d, _ := b.Option("direct_io")
		dio := d == "true"
		if mmap == nil && mlock == nil && !dio {
			return nil
		}
		mm := mmap != nil && *mmap
		ml := mlock != nil && *mlock
		mode := "none"
		switch {
		case dio:
			mode = "direct_io"
		case mm && ml:
			mode = "mmap_mlock"
		case ml:
			mode = "mlock"
		case mm:
			mode = "mmap"
		}
		return []string{"--load-mode", mode}
	},
}

// loadMode is the combined control of the editor that matches --load-mode.
var loadMode = es.Combined{
	ID: "load_mode", Flag: "--load-mode", Group: GroupMemory,
	Doc:   "How the model file is read. Writes mmap, mmlock and the direct_io option.",
	Keys:  []string{"mmap", "mmlock", "direct_io"},
	Unset: map[string]any{"mmap": true, "mmlock": false, "direct_io": false},
	Choices: []es.Choice{
		// With mmap unset, the backend lets llama.cpp pick (--load-mode auto):
		// memory-mapped, except on CUDA, ROCm and Vulkan integrated GPUs.
		{Value: "default", Label: "Default (auto)", Set: map[string]any{"mmap": nil, "mmlock": nil, "direct_io": nil},
			Doc: "llama.cpp picks: memory-mapped, except on integrated GPUs that would hold the model twice."},
		{Value: "none", Label: "None (read into memory)", Set: map[string]any{"mmap": false, "mmlock": nil, "direct_io": nil}},
		{Value: "mmap", Label: "mmap", Set: map[string]any{"mmap": true, "mmlock": nil, "direct_io": nil}},
		{Value: "mlock", Label: "mlock", Set: map[string]any{"mmap": false, "mmlock": true, "direct_io": nil}},
		{Value: "mmap_mlock", Label: "mmap + mlock", Set: map[string]any{"mmap": true, "mmlock": true, "direct_io": nil}},
		{Value: "direct_io", Label: "Direct I/O", Set: map[string]any{"mmap": nil, "mmlock": nil, "direct_io": true}},
	},
}

// backendSampling is the GPU sampling choice of the editor. Default writes no
// entry, so the backend picks: on a unified-memory GPU a greedy request that runs
// with few others is sampled on the GPU. Off writes the entry that keeps every request on the CPU.
var backendSampling = es.Combined{
	ID: "backend_sampling", Group: GroupSpeed,
	Doc:   "Where the next token is picked: on the CPU or on the GPU.",
	Keys:  []string{"backend_sampling"},
	Unset: map[string]any{"backend_sampling": "default"},
	Choices: []es.Choice{
		{Value: "default", Label: "Default", Set: map[string]any{"backend_sampling": nil},
			Doc: "Sample tokens on the GPU for a greedy request that runs alone, on the CPU otherwise. Nothing is written to the file."},
		{Value: "off", Label: "Off", Set: map[string]any{"backend_sampling": "off"},
			Doc: "Always sample tokens on the CPU."},
		{Value: "auto", Label: "Auto", Set: map[string]any{"backend_sampling": "auto"},
			Doc: "Use GPU sampling when the model runs on a GPU with several parallel requests and the request does not need grammar or logprobs."},
		{Value: "on", Label: "On", Set: map[string]any{"backend_sampling": "on"},
			Doc: "Sample tokens on the GPU. Faster with many parallel requests. Turned off automatically for requests that use a grammar, a reasoning budget or logprobs."},
	},
}

// drafting is the Drafting section of the editor: one choice of how tokens
// are drafted, with the few fields each choice needs. The other flags of the
// speculative group stay under it as more options.
var drafting = &es.Drafting{
	Group:    GroupSpeculative,
	TypeKey:  "spec_type",
	ModelKey: "draft_model",
	// With no kind in the file LocalAI turns MTP on for a model with an MTP
	// head (core/config ApplyMTPDefaults), and the backend drafts from the
	// text for other models (patches/0093), so Off must say none.
	OffType: "none",
	// spec_max_streams is read by builds with paged serving and ignored by
	// the others, so it is a plain option here.
	Streams: &es.DraftStreams{
		Option: "spec_max_streams",
		// Automatic (spec_mode auto, the default) picks it per drafter; the
		// editor shows what the loaded model reported (engine_defaults).
		Default:      "on Automatic 0, else 4",
		FixedDefault: "4",
		Doc:          "Pause drafting while more than this many requests generate, and resume when the load drops. 0 never pauses. Set a higher number to let more requests draft, or set spec_mode to off to stop drafting.",
	},
	// Drawn under every mode, not among the rarely used flags: it changes
	// the speed of drafting more than any other flag.
	Length: &es.DraftLength{
		Key: "spec_mode", Auto: "auto", Off: "off",
		Aliases:   map[string]string{"automatic": "auto", "none": "off"},
		LegacyKey: "spec_adaptive", LegacyTrue: "adaptive", LegacyFalse: "fixed",
		MaxKey: "spec_n_max",
	},
	Modes: []es.DraftMode{
		{
			ID: "off", Label: "Off",
			Doc: "No drafting at all: no draft model, no MTP and no drafting from the text. Writes spec_type: none.",
		},
		{
			ID: "auto", Label: "Automatic", Unset: true,
			Doc: "Nothing is set. LocalAI can draft from the text of the request and the answer, and stops where that does not pay.",
		},
		{
			ID: "ngram", Label: "N-gram",
			Doc:    "Propose the tokens that followed the same words earlier in the context. No extra model and no extra memory.",
			Note:   "Best for output that repeats its input, such as code edits or long quotes. On normal chat it gains little and can cost a few percent.",
			Types:  []string{"ngram-mod", "ngram-simple", "ngram-map-k", "ngram-map-k4v", "ngram-cache"},
			Fields: []string{"spec_ngram_mod_n_min", "spec_ngram_mod_n_max", "spec_ngram_mod_n_match"},
		},
		{
			ID: "model", Label: "Draft model",
			Doc:    "A small model with the same vocabulary proposes tokens, and the model checks them in one step.",
			Note:   "The draft model is loaded beside the model and uses its own memory.",
			Model:  true,
			Fields: []string{"spec_n_min", "spec_n_max", "spec_p_min"},
		},
		{
			ID: "mtp", Label: "MTP",
			Doc:   "The model's own multi-token prediction head proposes the next tokens. No second model to load.",
			Types: []string{"draft-mtp"},
			Needs: es.NeedsMTPHead, Auto: true,
			// LocalAI applies only spec_type to a model with an MTP head
			// (core/config mtpSpecOptions), so the mode writes no values
			// and the backend's automatic mode picks the limit; a test
			// keeps them equal.
			Fields: []string{"spec_n_max", "spec_p_min", "spec_vocab_trim"},
		},
	},
}

// placementProfiles hold the one placement setup of the quick setup, Auto:
// nothing about placement is written, so llama.cpp's fitting (-fit, on by
// default) decides how many layers go to the GPU and which MoE experts stay in
// system memory, from the free memory of the device when the model loads. The
// fields, the tensor placement block, the MoE entries of the placement section
// and the manual presets are the ways to override it; any of them reads back
// as Custom.
var placementProfiles = []es.Preset{
	{
		ID: "placementAuto", Name: "Auto (recommended)", Profile: true, Set: es.ProfileSetPlacement,
		Description: "llama.cpp fits the model to the free memory when it loads: how many layers go to the GPU, and which MoE experts stay in system memory.",
		BestFor:     "Most models. Override it only to place the model by hand.",
		Settings: map[string]any{
			"gpu_layers": nil, "override_tensor": nil, "n_cpu_ffn": nil, "moe_cache_cpu_share": nil, "moe_cache_host_mib": nil, "fit": nil,
		},
		Clears: []string{"cpu_moe", "n_cpu_moe", "moe_cache_mib"},
	},
}

// draftProfiles are the drafting setups of the quick setup. Chat leaves the
// draft mode on automatic, which measures while serving. Code editing keeps a
// fixed length: on NVIDIA Thor the adaptive length was 12% and 8% slower than
// a fixed one with n-gram drafting on code edits at 4 and 8 streams.
var draftProfiles = []es.Preset{
	{
		ID: "draftOff", Name: "Off", Profile: true, Set: es.ProfileSetDrafting, DraftMode: "off",
		Description: "No drafting at all: no draft model, no MTP and no drafting from the text. Writes spec_type: none.",
		BestFor:     "Many parallel requests, and speed comparisons.",
	},
	{
		ID: "draftAuto", Name: "Automatic", Profile: true, Set: es.ProfileSetDrafting, DraftMode: "auto",
		Description: "Nothing is set. LocalAI can draft from the text of the request and the answer, and stops where that does not pay.",
		BestFor:     "Normal chat.",
		Settings:    map[string]any{"spec_mode": nil, "spec_adaptive": nil},
	},
	{
		ID: "draftChat", Name: "Chat: draft model", Profile: true, Set: es.ProfileSetDrafting, DraftMode: "model",
		Description: "A small draft model proposes tokens. The draft length is automatic: it is measured while serving.",
		BestFor:     "Chat and prose.",
		Settings:    map[string]any{"spec_mode": nil, "spec_adaptive": nil},
	},
	{
		ID: "draftCode", Name: "Code editing: n-gram", Profile: true, Set: es.ProfileSetDrafting, DraftMode: "ngram",
		Description: "N-gram drafting proposes text that is already in the context. No extra model. The draft length stays fixed.",
		BestFor:     "Code edits and other output that repeats its input.",
		Settings:    map[string]any{"spec_type": "ngram-mod", "spec_mode": "fixed", "spec_adaptive": nil},
	},
	{
		ID: "draftMtp", Name: "MTP", Profile: true, Set: es.ProfileSetDrafting, DraftMode: "mtp",
		Description: "The model's multi-token prediction head drafts, with the values LocalAI uses for MTP. Only for a model with an MTP head.",
		BestFor:     "Models with an MTP head: no second model to load.",
	},
}

// allLayers is a short value that means every layer: llama.cpp clamps -ngl
// to the model's layer count, and no shipped model has 999 layers.
const allLayers = 999

var presets = []es.Preset{
	{
		ID: "bigMoe", Name: "Big MoE on a small GPU",
		Description: "All layers on the GPU, experts on the CPU, 8-bit KV cache.",
		Settings: map[string]any{
			"gpu_layers": allLayers, "flash_attention": "on", "cache_type_k": "q8_0", "cache_type_v": "q8_0",
			"parallel": 1, "no_op_offload": true,
		},
		Placement: &es.Placement{Mode: es.ExpertsCPUAll},
	},
	{
		ID: "maxContext", Name: "Max context",
		Description: "128K context, flash attention and an 8-bit KV cache.",
		Settings: map[string]any{
			"context_size": 131072, "flash_attention": "on", "cache_type_k": "q8_0", "cache_type_v": "q8_0", "parallel": 1,
		},
	},
	{
		ID: "lowVram", Name: "Low VRAM",
		Description: "4K context, a 4-bit KV cache and a small micro-batch.",
		Settings: map[string]any{
			"context_size": 4096, "flash_attention": "on", "cache_type_k": "q4_0", "cache_type_v": "q4_0",
			"ubatch": 128, "parallel": 1,
		},
	},
}

// allPresets lists the profiles, then the one-shot presets.
func allPresets() []es.Preset {
	out := append(append(append([]es.Preset{}, placementProfiles...), profiles...), draftProfiles...)
	return append(out, presets...)
}

// Engine returns the llama.cpp engine.
func Engine() *es.Engine {
	return &es.Engine{
		ID:   ID,
		Name: "llama.cpp",
		// Every hardware build of the llama.cpp gRPC server ("cuda12-llama-cpp",
		// "metal-llama-cpp", ...) runs the same server; the empty backend is the
		// GGUF auto-detect path, which resolves to llama.cpp. ik-llama.cpp is a
		// separate engine that only shares the suffix.
		Backends: es.BackendMatch{
			Names:    []string{"llama", "go-llama"},
			Families: []string{"llama-cpp"},
			Excluded: []string{"ik-llama-cpp"},
			Empty:    true,
		},
		Groups: []es.Group{GroupMemory, GroupSpeed, GroupPatches, GroupServing, GroupPlacement, GroupSampling, GroupTemplate, GroupSpeculative, GroupAdvanced},
		// Drawn closed: rarely used, and some of them turn other features off.
		// The speculative group is the Drafting section, drawn open with its
		// rarely used flags folded inside it.
		Collapsed: []es.Group{GroupAdvanced},
		Flags:     append(append(append([]es.Flag{}, flags...), patchFlags()...), maximumFlags()...),
		Combined:  []es.Combined{loadMode, backendSampling},
		Presets:   allPresets(),
		// The MoE placement section of the editor writes these.
		ReservedOptions: []string{"cpu_moe", "n_cpu_moe", "moe_cache_mib"},
		Estimate: map[string]string{
			"context_size": "context_size", "gpu_layers": "gpu_layers",
			"cache_type_k": "cache_type_k", "cache_type_v": "cache_type_v",
			"batch": "batch", "ubatch": "ubatch",
		},
		Command: &es.CommandLine{
			Binary:  Binary,
			Example: "llama-server -m model.gguf --ctx-size 8192 -ngl 99 -fa on",
			IsBinary: func(word string) bool {
				base := path.Base(strings.ReplaceAll(word, `\`, "/"))
				return strings.Contains(base, "llama") || strings.Contains(base, "server")
			},
			Ignored: ignoredFlags,
			Special: []es.SpecialFlag{modelFlag, loadModeFlag},
		},
		Placement: &es.TensorPlacement{
			Option:    "-ot",
			Group:     GroupPlacement,
			Modes:     []es.PlacementMode{es.ExpertsCPUAll, es.ExpertsCPULayers, es.FirstLayersGPU},
			Build:     Option,
			Recognise: ParseOption,
		},
		Drafting: drafting,
		Memory:   memory,
		// Faster prompts and replies, by what a person feels.
		SpeedRows: speedRows(),
		// Bundles of the choices above, by intent.
		Behaviors: behaviors,
	}
}
