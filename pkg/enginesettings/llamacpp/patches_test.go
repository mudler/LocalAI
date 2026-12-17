package llamacpp_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	es "github.com/mudler/LocalAI/pkg/enginesettings"
	lc "github.com/mudler/LocalAI/pkg/enginesettings/llamacpp"
)

const llamaBackendDir = "../../../backend/cpp/llama-cpp"

func readBackendFile(name string) string {
	b, err := os.ReadFile(filepath.Join(llamaBackendDir, name))
	Expect(err).ToNot(HaveOccurred())
	return string(b)
}

// A later patch can include an earlier switch in unchanged context.
func addedEnvReads(patch string) []string {
	// getenv, or a helper that takes the name and calls getenv
	re := regexp.MustCompile(`\w+\("(LLAMA_LOCALAI_[A-Z0-9_]+)"\)`)
	var names []string
	for line := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++ ") {
			for _, m := range re.FindAllStringSubmatch(line, -1) {
				names = append(names, m[1])
			}
		}
	}
	return names
}

// notSwitches are LLAMA_LOCALAI variables that have no model option or
// editor control. Each entry explains why the variable is omitted.
var notSwitches = map[string]string{
	"LLAMA_LOCALAI_GLUE_TRACE":               "prints a count of the glue fusions that ran, for debugging and tests",
	"LLAMA_LOCALAI_CKPT_FORK":                "backend-only A/B switch for checkpoint forks in the RAM prompt cache (0101 has no model option)",
	"LLAMA_LOCALAI_FIT_STREAM":               "the instance default of the disk streaming mode; the model option fit_stream sets the field, which wins",
	"LLAMA_LOCALAI_DFLASH_TAP":               "keeps the layer input for a Qwen4 DFlash2 drafter that has no target_feature_tap key (0136), for A/B tests and to go back",
	"LLAMA_LOCALAI_MIXED_CPU_PIN":            "restores the upstream pin of the mixed-batch embedding path to the CPU (0137), for A/B tests and to go back",
	"LLAMA_LOCALAI_RAM_MIB":                  "overrides the RAM budget of disk streaming, to test a model that does not fit",
	"LLAMA_LOCALAI_STREAM_MADV":              "turns off the mapping advice of disk streaming, for A/B tests",
	"LLAMA_LOCALAI_EXPERT_READAHEAD":         "turns off the expert read-ahead of disk streaming, for A/B tests",
	"LLAMA_LOCALAI_MOE_STREAM_DIRECT":        "chooses direct I/O or the page cache for the expert reads of MoE streaming (auto, on, off); auto uses the page cache when the free memory holds the model file",
	"LLAMA_LOCALAI_MOE_STREAM_IO_THREADS":    "the number of reader threads of MoE streaming, for tuning",
	"LLAMA_LOCALAI_MOE_STREAM_STAGING_MIB":   "the size of the pinned staging buffers of MoE streaming, for tuning",
	"LLAMA_LOCALAI_MOE_STREAM_PIECE_KIB":     "the largest single read of MoE streaming, for tuning",
	"LLAMA_LOCALAI_MOE_STREAM_LOG":           "logs one line per expert upload of MoE streaming, for debugging",
	"LLAMA_LOCALAI_MOE_STREAM_UBATCH":        "the prompt ubatch fit_stream sets for MoE streaming (0 keeps the configured one), for A/B tests",
	"LLAMA_LOCALAI_MOE_STREAM_UBATCH_FIRST":  "whether fit_stream lets the prompt ubatch take up to 1 GiB of the device tier before it lowers the ubatch (auto: on Apple silicon), for A/B tests",
	"LLAMA_LOCALAI_MOE_PREFETCH_MIB":         "the memory of the read-ahead slots of MoE streaming, which fit_stream takes from the device tier, for tuning",
	"LLAMA_LOCALAI_MOE_PREFETCH_THREADS":     "the number of read-ahead threads of MoE streaming, for tuning",
	"LLAMA_LOCALAI_DISK_ASYNC_READ":          "backend-only switch of 0100 (0 reads the disk prompt cache on the server loop again); there is no model option",
	"LLAMA_LOCALAI_HC_POST":                  "backend-only A/B switch of 0116 (the gated residual update with the norm of the next mix); unset follows localai_hc_norm (0097)",
	"LLAMA_LOCALAI_HC_GATE":                  "backend-only A/B switch of 0117 (the gate of a mix computed inside the DSV4_HC_PRE); unset follows localai_hc_norm (0097)",
	"LLAMA_LOCALAI_SKIP_PREFETCH":            "backend-only A/B switch of 0118 (the read-ahead hints of a per-layer embedding table that is in memory); 0 always issues the hints",
	"LLAMA_LOCALAI_INT8_DENSE_FIRST":         "the first block of the int8 dense projections of 0122 (default 8), for tests and tuning",
	"LLAMA_LOCALAI_MOE_CACHE_PRELOAD_TOKENS": "the size of the batch that fills the MoE cache at load (512), for tuning",
}

var _ = Describe("the switches of the LocalAI llama.cpp patches", func() {
	It("lists the switch of each patch that reads a LLAMA_LOCALAI variable", func() {
		got := map[string]string{}
		for _, s := range lc.PatchSwitches {
			got[s.Option] = s.Env
		}
		Expect(got).To(Equal(map[string]string{
			"localai_mmq_stream_k_order":   "LLAMA_LOCALAI_MMQ_STREAM_K_ORDER",
			"localai_fa_ncols2":            "LLAMA_LOCALAI_FA_NCOLS2",
			"localai_pdl_stage":            "LLAMA_LOCALAI_PDL_STAGE",
			"localai_mmq_few_start":        "LLAMA_LOCALAI_MMQ_FEW_START",
			"localai_moe_group_small":      "LLAMA_LOCALAI_MOE_GROUP_SMALL",
			"localai_drop_page_cache":      "LLAMA_LOCALAI_DROP_PAGE_CACHE",
			"localai_fast_sample":          "LLAMA_LOCALAI_FAST_SAMPLE",
			"localai_graph_arenas":         "LLAMA_LOCALAI_GRAPH_ARENAS",
			"localai_split_gate":           "LLAMA_LOCALAI_SPLIT_GATE",
			"localai_small_k_inclusive":    "LLAMA_LOCALAI_SMALL_K_INCLUSIVE",
			"localai_mmvq_geom":            "LLAMA_LOCALAI_MMVQ_GEOM",
			"localai_li_small_tile":        "LLAMA_LOCALAI_LI_SMALL_TILE",
			"localai_hc_norm":              "LLAMA_LOCALAI_HC_NORM",
			"localai_rdna35_q6k_mmq":       "LLAMA_LOCALAI_RDNA35_Q6K_MMQ",
			"localai_rdna35_fa_wmma_nogqa": "LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA",
			"localai_metal_moe_fewrow":     "LLAMA_LOCALAI_METAL_MOE_FEWROW",
			"localai_metal_fa_gqa":         "LLAMA_LOCALAI_METAL_FA_GQA",
			"localai_moe_stream":           "LLAMA_LOCALAI_MOE_STREAM",
			"localai_moe_prefetch":         "LLAMA_LOCALAI_MOE_PREFETCH",
			"localai_moe_cache_preload":    "LLAMA_LOCALAI_MOE_CACHE_PRELOAD",
			"localai_mmq_fused_iq":         "LLAMA_LOCALAI_MMQ_FUSED_IQ",
			"localai_fa_q4_0_rows":         "LLAMA_LOCALAI_FA_Q4_0_ROWS",
			"localai_ngram_auto":           "LLAMA_LOCALAI_NGRAM_AUTO",
			"localai_mtp_lookup":           "LLAMA_LOCALAI_MTP_LOOKUP",
			"localai_mmq_group":            "LLAMA_LOCALAI_MMQ_GROUP",
			"localai_gdn_mma":              "LLAMA_LOCALAI_GDN_MMA",
			"localai_ssm_conv_prefill":     "LLAMA_LOCALAI_SSM_CONV_PREFILL",
			"localai_direct_pack":          "LLAMA_LOCALAI_DIRECT_PACK",
			"localai_expert_pf":            "LLAMA_LOCALAI_EXPERT_PF",
			"localai_moe_groups":           "LLAMA_LOCALAI_MOE_GROUPS",
			"localai_int8_dense":           "LLAMA_LOCALAI_INT8_DENSE",
			"localai_glue":                 "LLAMA_LOCALAI_GLUE",
			"localai_gdn_ninfer":           "LLAMA_LOCALAI_GDN_NINFER",
		}))
	})

	It("assigns environment reads to the patch that adds them", func() {
		patch := `@@ -1,2 +1,2 @@
 getenv("LLAMA_LOCALAI_EARLIER");
-getenv("LLAMA_LOCALAI_REMOVED");
+std::getenv("LLAMA_LOCALAI_FIRST") || getenv("LLAMA_LOCALAI_SECOND");
`
		Expect(addedEnvReads(patch)).To(Equal([]string{"LLAMA_LOCALAI_FIRST", "LLAMA_LOCALAI_SECOND"}))
	})

	It("lists every LLAMA_LOCALAI variable that a patch reads, in the patch the table names", func() {
		files, err := filepath.Glob(filepath.Join(llamaBackendDir, "patches", "*.patch"))
		Expect(err).ToNot(HaveOccurred())
		Expect(files).ToNot(BeEmpty())
		read := map[string]string{}
		for _, f := range files {
			b, err := os.ReadFile(f)
			Expect(err).ToNot(HaveOccurred())
			for _, env := range addedEnvReads(string(b)) {
				read[env] = filepath.Base(f)
			}
		}
		listed := map[string]string{}
		for _, s := range lc.PatchSwitches {
			listed[s.Env] = s.Patch
		}
		for env, why := range notSwitches {
			Expect(read).To(HaveKey(env), "notSwitches lists %s, which no patch reads any more", env)
			Expect(listed).ToNot(HaveKey(env), "%s is in the switch table, so it is not one of notSwitches (%s)", env, why)
			listed[env] = read[env]
		}
		Expect(listed).To(Equal(read), "a patch reads a variable the table lacks, or the table names the wrong patch file; a variable that is no switch goes in notSwitches with a reason")
	})

	It("has one LocalAI-only bool setting per switch, in the patches group, with its variable and hardware", func() {
		byKey := map[string]es.Flag{}
		for _, f := range engine.Schema().Flags {
			byKey[f.Key] = f
		}
		for _, s := range lc.PatchSwitches {
			f, ok := byKey[s.Option]
			Expect(ok).To(BeTrue(), s.Option)
			Expect(f.Option).To(Equal(s.Option))
			Expect(f.Type).To(Equal(es.TypeBool))
			Expect(f.Group).To(Equal(lc.GroupPatches))
			Expect(f.LocalAIOnly).To(BeTrue())
			Expect(f.Env).To(Equal(s.Env))
			Expect(f.Hardware).To(Equal(s.Hardware), s.Option)
			Expect(f.Doc).To(Equal(s.Doc), s.Option)
			Expect(f.Hardware).ToNot(BeEmpty())
			Expect(f.Doc).ToNot(BeEmpty())
			Expect([]lc.PatchDefault{lc.PatchOn, lc.PatchOff, lc.PatchAuto}).To(ContainElement(s.Default), s.Option)
			Expect(f.Default).To(Equal(string(s.Default)), s.Option)
		}
		Expect(engine.Schema().Groups).To(ContainElement(lc.GroupPatches))
	})

	It("has an Auto default only on the patches that pick by hardware or model", func() {
		auto := []string{}
		for _, s := range lc.PatchSwitches {
			if s.Default == lc.PatchAuto {
				auto = append(auto, s.Option)
			}
		}
		Expect(auto).To(Equal([]string{"localai_mmq_stream_k_order", "localai_fa_ncols2", "localai_moe_group_small", "localai_split_gate", "localai_small_k_inclusive", "localai_mmvq_geom", "localai_li_small_tile", "localai_hc_norm", "localai_moe_prefetch", "localai_mmq_group", "localai_gdn_mma", "localai_expert_pf", "localai_moe_groups", "localai_int8_dense", "localai_glue", "localai_gdn_ninfer"}))
		// The editor shows a default that is on or off, or Auto.
		for _, f := range engine.Schema().Flags {
			if f.Group == lc.GroupPatches {
				Expect([]string{"on", "off", "auto"}).To(ContainElement(f.Default), f.Key)
			}
		}
	})

	It("names variables the patches read, with the options and defaults the row of the patch in PATCHES.md states", func() {
		doc := readBackendFile("PATCHES.md")
		rows := map[string]string{}
		for _, line := range strings.Split(doc, "\n") {
			if strings.HasPrefix(line, "| `0") {
				rows[strings.SplitN(line, "`", 3)[1]] = line
			}
		}
		for _, s := range lc.PatchSwitches {
			src := readBackendFile(filepath.Join("patches", s.Patch))
			// The patch reads the variable with getenv, or hands its name to a small helper that does.
			Expect(src).To(MatchRegexp(fmt.Sprintf(`\w+\("%s"\)`, s.Env)), s.Patch)
			row, ok := rows[s.Patch]
			Expect(ok).To(BeTrue(), "PATCHES.md has no row for %s", s.Patch)
			// A patch that is on by default runs unless the variable is "0";
			// the row says how to turn it off (or on). An auto patch has both.
			var want []string
			off := []string{fmt.Sprintf("`%s=0`", s.Env), fmt.Sprintf("`%s:false`", s.Option)}
			on := []string{fmt.Sprintf("`%s=1`", s.Env), fmt.Sprintf("`%s:true`", s.Option)}
			switch s.Default {
			case lc.PatchOn:
				want = off
			case lc.PatchOff:
				want = on
			case lc.PatchAuto:
				want = append(off, on...)
			}
			for _, w := range want {
				Expect(row).To(ContainSubstring(w), "the row of %s in PATCHES.md", s.Patch)
			}
		}
	})

	It("matches the table of the backend that sets the variables", func() {
		src := readBackendFile("patch_switches.h")
		re := regexp.MustCompile(`\{\s*"([a-z0-9_]+)",\s*"([A-Z0-9_]+)"\s*\}`)
		cpp := map[string]string{}
		for _, m := range re.FindAllStringSubmatch(src, -1) {
			cpp[m[1]] = m[2]
		}
		goTable := map[string]string{}
		for _, s := range lc.PatchSwitches {
			goTable[s.Option] = s.Env
		}
		Expect(cpp).To(Equal(goTable))
	})

	Describe("the patches profile", func() {
		var byID map[string]es.Preset
		BeforeEach(func() {
			byID = map[string]es.Preset{}
			for _, p := range engine.Schema().Presets {
				if p.Set == es.ProfileSetPatches {
					byID[p.ID] = p
				}
			}
		})

		It("is one choice of two exclusive profiles, Recommended and Upstream llama.cpp", func() {
			Expect(byID).To(HaveLen(2))
			for id, name := range map[string]string{"patchesRecommended": "Recommended (default)", "patchesUpstream": "Upstream llama.cpp"} {
				p, ok := byID[id]
				Expect(ok).To(BeTrue(), id)
				Expect(p.Name).To(Equal(name))
				Expect(p.Profile).To(BeTrue(), id)
				Expect(p.Description).ToNot(BeEmpty(), id)
				Expect(p.Placement).To(BeNil(), id)
			}
		})

		It("has a Recommended profile that leaves every switch unset", func() {
			rec := byID["patchesRecommended"]
			Expect(rec.Settings).To(HaveLen(len(lc.PatchSwitches)))
			for _, s := range lc.PatchSwitches {
				Expect(rec.Settings).To(HaveKeyWithValue(s.Option, BeNil()), s.Option)
			}
		})

		It("has an Upstream profile that turns every switch off, the four CUDA and ROCm ones included", func() {
			up := byID["patchesUpstream"]
			Expect(up.Settings).To(HaveLen(len(lc.PatchSwitches)))
			for _, s := range lc.PatchSwitches {
				Expect(up.Settings).To(HaveKeyWithValue(s.Option, false), s.Option)
			}
			for _, option := range []string{"localai_pdl_stage", "localai_moe_group_small", "localai_rdna35_q6k_mmq", "localai_rdna35_fa_wmma_nogqa"} {
				Expect(up.Settings).To(HaveKeyWithValue(option, false))
			}
		})

		It("is no one-shot preset any more: nothing of the patches is left in the start-from-a-setup list", func() {
			for _, p := range engine.Schema().Presets {
				if !p.Profile {
					Expect(p.Settings).ToNot(HaveKey("localai_metal_fa_gqa"), p.ID)
				}
			}
		})

		It("serializes the unset switches as null, which a client reads as unset", func() {
			b, err := json.Marshal(byID["patchesRecommended"])
			Expect(err).ToNot(HaveOccurred())
			var back map[string]any
			Expect(json.Unmarshal(b, &back)).To(Succeed())
			settings := back["settings"].(map[string]any)
			Expect(settings).To(HaveKeyWithValue("localai_pdl_stage", BeNil()))
			Expect(back).To(HaveKeyWithValue("set", "patches"))
			Expect(back).To(HaveKeyWithValue("profile", true))
		})
	})

	It("keeps the switches out of a built llama-server command", func() {
		res, err := engine.BuildCommand(es.Config{"options": []any{"localai_metal_fa_gqa:false"}})
		Expect(err).ToNot(HaveOccurred())
		Expect(res.Command).To(Equal("llama-server"))
	})

	It("refuses a variable on a setting llama-server also has", func() {
		e := lc.Engine()
		for i := range e.Flags {
			if e.Flags[i].Key == "ubatch" {
				e.Flags[i].Env = "LLAMA_LOCALAI_X"
			}
		}
		Expect(e.Validate()).To(MatchError(ContainSubstring("must be LocalAI only")))
	})
})
