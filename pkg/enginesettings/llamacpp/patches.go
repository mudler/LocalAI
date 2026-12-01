package llamacpp

import es "github.com/mudler/LocalAI/pkg/enginesettings"

// PatchSwitch is a runtime switch of one of LocalAI's llama.cpp patches. The
// patched llama.cpp reads the environment variable once per process; the
// backend (grpc-server.cpp, patch_switches.h) sets it from the model option
// before it loads the model, unless the variable is already set. So a model
// can turn a patch off to compare it with upstream llama.cpp.
//
// Adding a switch: one entry here, one in patch_switches.h and one row in the
// switches table of docs/content/models/engine-settings.md.
type PatchSwitch struct {
	// Option is the model option, for example "localai_metal_moe_fewrow".
	Option string
	// Env is the variable the patch reads.
	Env string
	// Patch is the file name in backend/cpp/llama-cpp/patches.
	Patch string
	// On is the patch default when the variable is unset.
	On bool
	// Hardware is the hardware the patch changes. Elsewhere the switch does
	// nothing.
	Hardware string
	// Doc says in one line what the patch does and what it measured.
	Doc string
}

// PatchSwitches lists the runtime switches of LocalAI's llama.cpp patches.
var PatchSwitches = []PatchSwitch{
	{
		Option: "localai_metal_moe_fewrow", Env: "LLAMA_LOCALAI_METAL_MOE_FEWROW",
		Patch: "0070-metal-moe-fewrow.patch", On: true, Hardware: "Apple Metal",
		Doc: "MoE models with Q8_0 experts: 8 to 31 tokens routed to the same expert share one read of its weights. " +
			"OLMoE decoded 1.5 to 1.7x faster at 8 to 16 sequences.",
	},
	{
		Option: "localai_metal_fa_gqa", Env: "LLAMA_LOCALAI_METAL_FA_GQA",
		Patch: "0071-metal-fa-gqa-rows.patch", On: true, Hardware: "Apple Metal",
		Doc: "Decode attention reads each K/V element once for all query heads of a GQA group, from a KV of 4096 tokens. " +
			"Up to 1.10x faster at a 32K context.",
	},
}

// GroupPatches is the editor section of the patch switches.
const GroupPatches es.Group = "localai_patches"

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// patchFlags are the table entries of the patch switches: plain options
// LocalAI's backend reads, with no llama-server flag.
func patchFlags() []es.Flag {
	out := make([]es.Flag, 0, len(PatchSwitches))
	for _, s := range PatchSwitches {
		out = append(out, es.Flag{
			Key: s.Option, Target: es.TargetOption, Path: "options", Option: s.Option,
			Type: es.TypeBool, Default: onOff(s.On), Group: GroupPatches, LocalAIOnly: true,
			Env: s.Env, Hardware: s.Hardware, Doc: s.Doc,
		})
	}
	return out
}

// upstreamPreset turns every patch switch off, to compare with or debug
// against upstream llama.cpp.
func upstreamPreset() es.Preset {
	settings := map[string]any{}
	for _, s := range PatchSwitches {
		settings[s.Option] = false
	}
	return es.Preset{
		ID: "upstream", Name: "Upstream llama.cpp",
		Description: "Every LocalAI speed patch off, to compare with or debug against upstream llama.cpp.",
		Settings:    settings,
	}
}
