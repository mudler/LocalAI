package llamacpp_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// envReads lists the variables a plain source file reads, every line counting.
func envReads(src string) []string {
	return addedEnvReads("+" + strings.ReplaceAll(src, "\n", "\n+"))
}

// notSwitches are LLAMA_LOCALAI variables that have no model option or
// editor control. Each entry explains why the variable is omitted.
var notSwitches = map[string]string{
	"LLAMA_LOCALAI_EXT_GDP_FORM":             "development selector of localai_ext_gdp: 2 starts the node after the convolution of the model graph, 1 also reads the padded value rows (unset: the full chain); every form gives the same bits, for A/B tests of each step",
	"LLAMA_LOCALAI_EXT_HEAD_SCREEN_BITS":     "development selector of localai_ext_head_screen: 6 takes the 6-bit planes (413 MB in place of 350 MB, fewer rows left by the screen) for A/B tests; the picked token is the same with both",
	"LLAMA_LOCALAI_EXT_HEAD_SCREEN_STATS":    "prints the number of rows the screen of localai_ext_head_screen leaves per step at exit, for tests",
	"LLAMA_LOCALAI_EXT_HEAD_SCREEN_CHECK":    "test mode of localai_ext_head_screen: every step also runs the full head and counts the values that differ; slower, for tests only",
	"LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS_MAX": "development selector of localai_ext_head_screen_rows: the widest step, in rows, that the screen takes (8 by default), for measurements",
	"LLAMA_LOCALAI_EXT_HEAD_SCREEN_KERNEL":   "development selector of localai_ext_head_screen: 1 takes the screen with a warp per row for every width, 2 the tensor-core screen for every width (unset: the measured choice), for measurements",
	"LLAMA_LOCALAI_VERIFY_IDS_CHECK":         "test mode of localai_verify_ids: the logits of a verify step are read as well, and every row whose device token differs from the host argmax is logged; slower, for tests only",
	"LLAMA_LOCALAI_EXT_HC_LINK_INJECT":       "backend-only numerics test of localai_ext_hc_link: the linked step also computes the inject rows in F32 before the 8-bit rounding, so the output changes; off unless 1; its KLD against the exact build (0.013 at 4K, 0.015 at 16K) is too high for a gain under 1%, so it has no model option",
	"LLAMA_LOCALAI_MTP_PROMPT_LITE_PARTS":    "development selector of 0350 (graph, wait): turns on one part of localai_mtp_prompt_lite for A/B tests; the switch turns both on or off",
	"LLAMA_LOCALAI_GLUE_TRACE":               "prints a count of the glue fusions that ran, for debugging and tests",
	"LLAMA_LOCALAI_GREEDY_ROWS_MIN":          "raises the lowest row count of the greedy token IDs on the device (0220, 1 to 8; 9 turns them off), for A/B tests; the switch of 0021 and 0108 turns the path off",
	"LLAMA_LOCALAI_SYNC_ONCE":                "backend-only A/B switch of 0231 (0 waits on the device in every getter of the outputs, as upstream, not once per decode); there is no model option",
	"LLAMA_LOCALAI_CKPT_FORK":                "backend-only A/B switch for checkpoint forks in the RAM prompt cache (0101 has no model option)",
	"LLAMA_LOCALAI_FIT_STREAM":               "the instance default of the disk streaming mode; the model option fit_stream sets the field, which wins",
	"LLAMA_LOCALAI_TERNARY_TYPE":             "picks the type that ternary weights are kept in (0331: auto, ptq1_0, pq2_0, q2_0 or file); it has more than two values and changes no weight, so it is for A/B tests only",
	"LLAMA_LOCALAI_PTQ1_J128":                "0336: which of two kernels with the same output runs, for comparisons",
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
	"LLAMA_LOCALAI_MOE_PREFETCH_RECENT":      "picks the experts to read ahead as 0084 did (0345: 0), for A/B tests; the switch of 0084 turns the read-ahead off",
	"LLAMA_LOCALAI_DISK_ASYNC_READ":          "backend-only switch of 0100 (0 reads the disk prompt cache on the server loop again); there is no model option",
	"LLAMA_LOCALAI_HC_POST":                  "backend-only A/B switch of 0116 (the gated residual update with the norm of the next mix); unset follows localai_hc_norm (0097)",
	"LLAMA_LOCALAI_HC_GATE":                  "backend-only A/B switch of 0117 (the gate of a mix computed inside the DSV4_HC_PRE); unset follows localai_hc_norm (0097)",
	"LLAMA_LOCALAI_SKIP_PREFETCH":            "backend-only A/B switch of 0118 (the read-ahead hints of a per-layer embedding table that is in memory); 0 always issues the hints",
	"LLAMA_LOCALAI_INT8_DENSE_FIRST":         "the first block of the int8 dense projections of 0122 (default 8), for tests and tuning",
	"LLAMA_LOCALAI_INT8_DENSE_SHARE":         "backend-only A/B switch of 0147 (0 quantises the input of every int8 dense matmul again instead of keeping the image), for tests",
	"LLAMA_LOCALAI_INT8_DENSE_FREE":          "backend-only switch of 0352 (driver counts only the free memory of the driver, as before, when the int8 rows of a dense weight are built on a GPU that shares the memory of the CPU), for tests",
	"LLAMA_LOCALAI_INT8_DENSE_BAND_KB":       "the image size of one token band of 0342 in KiB instead of a third of L2, for tests",
	"LLAMA_LOCALAI_INT8_DENSE_BN":            "the token tile of the int8 dense projections of 0147 (64, or 128 from 1024 tokens up), for tests",
	"LLAMA_LOCALAI_INT8_DENSE_QUANT":         "backend-only A/B switch of 0147 (0 runs the block quantiser of 0122 for every K instead of the warp quantiser), for tests",
	"LLAMA_LOCALAI_IDLE_SAVE":                "backend-only A/B switch of the idle prompt save (0 saves a finished prompt to the RAM prompt cache when the next task takes the slot, as upstream); there is no model option",
	"LLAMA_LOCALAI_SSM_CONV_HIST":            "backend-only A/B switch of 0140 (the prefill convolution of the rollback history layout that speculative decoding uses; 0 takes the unfused path); the switch of 0109 covers it too",
	"LLAMA_LOCALAI_PDL_STAGE_MAX_COLS":       "the most columns of a MUL_MAT_ID or matmul step that still stage their weights before the PDL wait of 0014 (0153; 4 by default, 0 = no limit), for A/B tests; there is no model option",
	"LLAMA_LOCALAI_CKPT_HUGEPAGES":           "backend-only A/B switch of 0145 (huge pages on the host buffer of a batched state copy from the device, the checkpoint and prompt-cache saves; 0 leaves the pages alone, as upstream, 1 gives the hint also when no huge page is free); there is no model option",
	"LLAMA_LOCALAI_PF_TRACE":                 "logs each fire and image read of the prefill framework (0134), for debugging",
	"LLAMA_LOCALAI_EXT_TRACE":                "prints one line per run of an extension op (localai.hc.pre) and the reason a model graph did not take it, for debugging and tests",
	"LLAMA_LOCALAI_SOFTCAP_RELU_SQR_TRACE":   "prints one line per fused clamped squared ReLU node (0154), for debugging and tests",
	"LLAMA_LOCALAI_EXT_MOE_FP4_MIN_T":        "the smallest prompt batch that takes the node localai.moe.fp4 (256 tokens), for tuning",
	"LLAMA_LOCALAI_EXT_MOE_MXFP4_DOWN":       "development selector of the down tile of localai_ext_moe_mxfp4 (0 to 4, unset 2): the tiles give the same sums, only the time changes, for A/B tests",
	"LLAMA_LOCALAI_EXT_MOE_MXFP4_UP":         "development selector of the up tile of localai_ext_moe_mxfp4 (0 to 9; unset 1 up to 8,192 tokens a call, 9 above): the tiles give the same bits, only the time changes, for A/B tests",
	"LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE":    "development selector of the gate+up tile of localai.moe.fp4, the NVFP4 form (0 to 6, unset 2): the tiles give the same bits, only the time changes, for A/B tests",
	"LLAMA_LOCALAI_EXT_HC_GATE_SCHED":        "development selector of the gate tile kernel of localai_ext_hc_gate_tile (0, 1 or 2; unset: the schedule of the device): the schedules give the same bits, only the time changes, for A/B tests",
	"LLAMA_LOCALAI_EXT_TEST_HASH":            "test mode of the hc op tests of the ggml extension: fills the inputs from a fixed seed and prints a hash of each output, to compare two runs bit for bit; tests only",
	"LLAMA_LOCALAI_EXT_MOE_FP4_ROWS":         "0 keeps the first tile of the down kernel of localai.moe.fp4 (same bits, slower), for measurement",
	"LLAMA_LOCALAI_EXT_MOE_FP4_FUSE":         "0 quantises the hidden columns of localai.moe.fp4 in a pass of their own, for measurement",
	"LLAMA_LOCALAI_EXT_MOE_FP4_STEP_BITS":    "the rounding step of the sum of localai.moe.fp4 (8 to 22 bits under the bound), for measurement",
	"LLAMA_LOCALAI_EXT_IMPL":                 "development selector of the ggml extension, hc.pre:old or hc.pre:new: new also takes the op on files that keep the down and inject weights in one tensor, old keeps the upstream nodes",
	"LLAMA_LOCALAI_EXT_ROWS16_F32":           "development selector of the 16-bit rows of the ggml extension, read only when LLAMA_LOCALAI_EXT_ROWS16 is on: the same nodes with F32 rows, to separate the gain of the nodes from the gain of the bytes in a measurement",
	"LLAMA_LOCALAI_GDN_HEADS_TRACE":          "prints a line on stderr the first time and every 256th time a head layout is sent to the chunked GDN kernels (0320), for debugging",
	"LLAMA_LOCALAI_QKV_CONV_TRACE":           "prints a line per run of the in-place convolution of 0322, for debugging and tests",
	"LLAMA_LOCALAI_MOE_CACHE_PRELOAD_TOKENS": "the size of the batch that fills the MoE cache at load (512), for tuning",
	"LLAMA_LOCALAI_PROMPT_LANE_MIN":          "the shortest prompt part that the prompt lane of 0361 reads (4096 tokens), for tuning; the switch localai_prompt_lane turns the lane on",
	"LLAMA_LOCALAI_PROMPT_LANE_SHARE":        "the decode share of the pacing of 0361 while the lane reads (0.45; 1 or more: no pacing), for tuning",
	"LLAMA_LOCALAI_PROMPT_LANE_BUF_MIB":      "the most memory of the host buffer that 0361 reserves for the state move (1024 MiB; 0: no reserve), for tuning",
}

// retiredSwitches are options whose kernel went upstream: the patch keeps the
// name so that existing model files and the patch report still work, but it
// reads no variable and the switch changes nothing.
var retiredSwitches = map[string]string{
	"LLAMA_LOCALAI_SPLIT_GATE": "the gate weight loop of 0024 is in the llama.cpp pin and always on",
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
			"localai_moe_reduce_order":     "LLAMA_LOCALAI_MOE_REDUCE_ORDER",
			"localai_metal_moe_fewrow":     "LLAMA_LOCALAI_METAL_MOE_FEWROW",
			"localai_metal_fa_gqa":         "LLAMA_LOCALAI_METAL_FA_GQA",
			"localai_moe_stream":           "LLAMA_LOCALAI_MOE_STREAM",
			"localai_moe_prefetch":         "LLAMA_LOCALAI_MOE_PREFETCH",
			"localai_moe_cache_preload":    "LLAMA_LOCALAI_MOE_CACHE_PRELOAD",
			"localai_prompt_sweep":         "LLAMA_LOCALAI_PROMPT_SWEEP",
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
			"localai_gdn_heads":            "LLAMA_LOCALAI_GDN_HEADS",
			"localai_qkv_conv":             "LLAMA_LOCALAI_QKV_CONV",
			"localai_qkv_conv_replay":      "LLAMA_LOCALAI_QKV_CONV_REPLAY",
			"localai_prompt_lane":          "LLAMA_LOCALAI_PROMPT_LANE",
			"localai_exact_verify":         "LLAMA_LOCALAI_EXACT_VERIFY",
			"localai_gdn_close_split":      "LLAMA_LOCALAI_GDN_CLOSE_SPLIT",
			"localai_attn_glue":            "LLAMA_LOCALAI_ATTN_GLUE",
			"localai_prefill_fusion":       "LLAMA_LOCALAI_PREFILL_FUSION",
			"localai_ext_hc_pre":           "LLAMA_LOCALAI_EXT_HC_PRE",
			"localai_ext_hc_gate_mma":      "LLAMA_LOCALAI_EXT_HC_GATE_MMA",
			"localai_ext_hc_gate_tile":     "LLAMA_LOCALAI_EXT_HC_GATE_TILE",
			"localai_ext_moe_fp4":          "LLAMA_LOCALAI_EXT_MOE_FP4",
			"localai_ext_moe_mxfp4":        "LLAMA_LOCALAI_EXT_MOE_MXFP4",
			"localai_ext_hc_post":          "LLAMA_LOCALAI_EXT_HC_POST",
			"localai_ext_ffn_post":         "LLAMA_LOCALAI_EXT_FFN_POST",
			"localai_int8_dense_wide":      "LLAMA_LOCALAI_INT8_DENSE_WIDE",
			"localai_int8_dense_band":      "LLAMA_LOCALAI_INT8_DENSE_BAND",
			"localai_ext_rows16":           "LLAMA_LOCALAI_EXT_ROWS16",
			"localai_nvfp4_mmvq_geom":      "LLAMA_LOCALAI_NVFP4_MMVQ_GEOM",
			"localai_ext_moe_few":          "LLAMA_LOCALAI_EXT_MOE_FEW",
			"localai_ext_hc_few":           "LLAMA_LOCALAI_EXT_HC_FEW",
			"localai_ext_gdn":              "LLAMA_LOCALAI_EXT_GDN",
			"localai_ext_gdp":              "LLAMA_LOCALAI_EXT_GDP",
			"localai_ext_gdn_replay":       "LLAMA_LOCALAI_EXT_GDN_REPLAY",
			"localai_gdn_qkv_bf16":         "LLAMA_LOCALAI_GDN_QKV_BF16",
			"localai_gdn_z_bf16":           "LLAMA_LOCALAI_GDN_Z_BF16",
			"localai_int8_dense_tma":       "LLAMA_LOCALAI_INT8_DENSE_TMA",
			"localai_int8_dense_early":     "LLAMA_LOCALAI_INT8_DENSE_EARLY",
			"localai_top_k_chunk":          "LLAMA_LOCALAI_TOP_K_CHUNK",
			"localai_ext_hc_link":          "LLAMA_LOCALAI_EXT_HC_LINK",
			"localai_q1_mmvq":              "LLAMA_LOCALAI_Q1_MMVQ",
			"localai_ext_hc_few_pair":      "LLAMA_LOCALAI_EXT_HC_FEW_PAIR",
			"localai_ext_qsa_pick":         "LLAMA_LOCALAI_EXT_QSA_PICK",
			"localai_ext_qsa_score":        "LLAMA_LOCALAI_EXT_QSA_SCORE",
			"localai_ext_qsa_kv_max":       "LLAMA_LOCALAI_EXT_QSA_KV_MAX",
			"localai_ext_q8_few":           "LLAMA_LOCALAI_EXT_Q8_FEW",
			"localai_ext_hc_few_tr":        "LLAMA_LOCALAI_EXT_HC_FEW_TR",
			"localai_ext_moe_down":         "LLAMA_LOCALAI_EXT_MOE_DOWN",
			"localai_ext_moe_half":         "LLAMA_LOCALAI_EXT_MOE_HALF",
			"localai_ext_moe_tiles":        "LLAMA_LOCALAI_EXT_MOE_TILES",
			"localai_ext_head_screen":      "LLAMA_LOCALAI_EXT_HEAD_SCREEN",
			"localai_ext_head_screen_rows": "LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS",
			"localai_ext_head_sketch":      "LLAMA_LOCALAI_EXT_HEAD_SKETCH",
			"localai_verify_ids":           "LLAMA_LOCALAI_VERIFY_IDS",
			"localai_verify_ids_taps":      "LLAMA_LOCALAI_VERIFY_IDS_TAPS",
			"localai_mxfp4_gb10":           "LLAMA_LOCALAI_MXFP4_GB10",
			"localai_result_batch":         "LLAMA_LOCALAI_RESULT_BATCH",
			"localai_yield_park":           "LLAMA_LOCALAI_YIELD_PARK",
			"localai_kpool_reuse":          "LLAMA_LOCALAI_KPOOL_REUSE",
			"localai_kv_pad":               "LLAMA_LOCALAI_KV_PAD",
			"localai_mtp_prompt_lite":      "LLAMA_LOCALAI_MTP_PROMPT_LITE",
			"localai_mtp_prompt_tail":      "LLAMA_LOCALAI_MTP_PROMPT_TAIL",
			"localai_state_arena":          "LLAMA_LOCALAI_STATE_ARENA",
			"localai_mtp_wide":             "LLAMA_LOCALAI_MTP_WIDE",
			"localai_mtp_one_stream":       "LLAMA_LOCALAI_SPEC_MULTI_STREAMS",
			"localai_mtp_vocab_paired":     "LLAMA_LOCALAI_SPEC_VOCAB_PAIRED",
			"localai_mtp_len_tune":         "LLAMA_LOCALAI_SPEC_LEN_TUNE",
			"localai_draft_window_price":   "LLAMA_LOCALAI_SPEC_WINDOW_PRICE",
			"localai_draft_accept_gate":    "LLAMA_LOCALAI_SPEC_ACCEPT_GATE",
			"localai_dflash_one_stream":    "LLAMA_LOCALAI_DFLASH_ONE_STREAM",
			"localai_draft_quant":          "LLAMA_LOCALAI_DRAFT_QUANT",
			"localai_softcap_relu_sqr":     "LLAMA_LOCALAI_SOFTCAP_RELU_SQR",
			"localai_mmq_few_dense":        "LLAMA_LOCALAI_MMQ_FEW_DENSE",
			"localai_mmq_few_short":        "LLAMA_LOCALAI_MMQ_FEW_SHORT",
			"localai_prompt_chunk":         "LLAMA_LOCALAI_PROMPT_CHUNK",
			"localai_prompt_chunk_slots":   "LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS",
			"localai_gpu_sample_temp":      "LLAMA_LOCALAI_GPU_SAMPLE_TEMP",
			"localai_gpu_sample_penalty":   "LLAMA_LOCALAI_GPU_SAMPLE_PENALTY",
			"localai_fast_logprobs":        "LLAMA_LOCALAI_FAST_LOGPROBS",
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
		// The ggml extension is plain source: every line counts, and a switch names the file that reads it.
		Expect(filepath.WalkDir(filepath.Join(llamaBackendDir, "ggml-ext"), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, ".md") || strings.HasSuffix(path, ".sh") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(llamaBackendDir, path)
			for _, env := range envReads(string(b)) {
				read[env] = filepath.ToSlash(rel)
			}
			return nil
		})).To(Succeed())
		// A switch that is no patch reads its variable in a plain source file of the backend.
		for _, name := range []string{"prompt_chunk.h", "backend_sampling.h"} {
			for _, env := range envReads(readBackendFile(name)) {
				read[env] = name
			}
		}
		// The quantized copy of a drafter is made by draft_quant.h, but the server reads its variable (grpc-server.cpp).
		Expect(readBackendFile("grpc-server.cpp")).To(ContainSubstring(`"LLAMA_LOCALAI_DRAFT_QUANT"`))
		read["LLAMA_LOCALAI_DRAFT_QUANT"] = "draft_quant.h"
		// The drafting policy files read many test variables; only the ones that are switches count here.
		for name, envs := range map[string][]string{
			"draft_policy.h":       {"LLAMA_LOCALAI_SPEC_MULTI_STREAMS", "LLAMA_LOCALAI_SPEC_LEN_TUNE", "LLAMA_LOCALAI_SPEC_WINDOW_PRICE", "LLAMA_LOCALAI_SPEC_ACCEPT_GATE", "LLAMA_LOCALAI_DFLASH_ONE_STREAM"},
			"draft_vocab_policy.h": {"LLAMA_LOCALAI_SPEC_VOCAB_PAIRED"},
		} {
			src := readBackendFile(name)
			for _, env := range envs {
				Expect(src).To(ContainSubstring(`"`+env+`"`), name)
				read[env] = name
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
		for env, why := range retiredSwitches {
			Expect(listed).To(HaveKey(env), "retiredSwitches lists %s, which the switch table no longer has", env)
			Expect(read).ToNot(HaveKey(env), "%s is read again, so it is not retired (%s)", env, why)
			delete(listed, env)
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
			Expect(f.ChangesOutput).To(Equal(s.ChangesOutput), s.Option)
			Expect(f.Quality).To(Equal(s.Quality), s.Option)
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
		Expect(auto).To(Equal([]string{"localai_mmq_stream_k_order", "localai_fa_ncols2", "localai_moe_group_small", "localai_split_gate", "localai_small_k_inclusive", "localai_mmvq_geom", "localai_li_small_tile", "localai_hc_norm", "localai_moe_reduce_order", "localai_moe_prefetch", "localai_mmq_group", "localai_gdn_mma", "localai_expert_pf", "localai_moe_groups", "localai_int8_dense", "localai_glue", "localai_gdn_ninfer", "localai_gdn_heads", "localai_qkv_conv", "localai_gdn_close_split", "localai_attn_glue", "localai_prefill_fusion", "localai_ext_hc_pre", "localai_ext_hc_gate_mma", "localai_ext_hc_gate_tile", "localai_ext_moe_mxfp4", "localai_ext_hc_post", "localai_ext_ffn_post", "localai_int8_dense_wide", "localai_int8_dense_band", "localai_ext_rows16", "localai_nvfp4_mmvq_geom", "localai_ext_moe_few", "localai_ext_hc_few", "localai_ext_gdn", "localai_ext_gdp", "localai_int8_dense_tma", "localai_top_k_chunk", "localai_ext_hc_link", "localai_q1_mmvq", "localai_ext_hc_few_pair", "localai_ext_qsa_pick", "localai_ext_qsa_score", "localai_ext_qsa_kv_max", "localai_ext_q8_few", "localai_ext_hc_few_tr", "localai_ext_moe_down", "localai_ext_moe_half", "localai_ext_moe_tiles", "localai_ext_head_screen", "localai_ext_head_screen_rows", "localai_verify_ids", "localai_verify_ids_taps", "localai_softcap_relu_sqr", "localai_mmq_few_short", "localai_yield_park", "localai_mtp_prompt_lite", "localai_fast_logprobs", "localai_state_arena", "localai_mtp_wide", "localai_mtp_one_stream", "localai_mtp_vocab_paired", "localai_mtp_len_tune", "localai_dflash_one_stream", "localai_draft_quant", "localai_prompt_chunk", "localai_prompt_chunk_slots", "localai_gpu_sample_temp", "localai_gpu_sample_penalty"}))
		// The prompt chunk is Auto only with the NVFP4 expert node and one slot, and its text says so.
		for _, s := range lc.PatchSwitches {
			if s.Option == "localai_prompt_chunk" {
				Expect(s.Doc).To(ContainSubstring("one parallel slot (parallel 1)"))
				Expect(s.Doc).To(ContainSubstring("for any number of slots"))
			}
		}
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
			if strings.HasPrefix(line, "| `0") || strings.HasPrefix(line, "| `ggml-ext/") || strings.HasPrefix(line, "| `prompt_chunk.h`") || strings.HasPrefix(line, "| `backend_sampling.h`") || strings.HasPrefix(line, "| `draft_policy.h`") || strings.HasPrefix(line, "| `draft_vocab_policy.h`") || strings.HasPrefix(line, "| `draft_quant.h`") {
				rows[strings.SplitN(line, "`", 3)[1]] = line
			}
		}
		for _, s := range lc.PatchSwitches {
			if _, ok := retiredSwitches[s.Env]; ok {
				Expect(rows[s.Patch]).To(ContainSubstring("has no effect"), "the row of %s in PATCHES.md", s.Patch)
				continue
			}
			path := filepath.Join("patches", s.Patch)
			if strings.HasPrefix(s.Patch, "ggml-ext/") || s.Patch == "prompt_chunk.h" || s.Patch == "backend_sampling.h" || s.Patch == "draft_policy.h" || s.Patch == "draft_vocab_policy.h" || s.Patch == "draft_quant.h" {
				path = s.Patch // a source file of the extension or of the backend, which is not a patch
			}
			if s.Patch == "draft_quant.h" {
				path = "grpc-server.cpp" // the helper has no getenv: the server reads the variable and the device rule
			}
			src := readBackendFile(path)
			// The patch reads the variable with getenv, or hands its name to a small helper that does.
			Expect(src).To(MatchRegexp(fmt.Sprintf(`\w+\("%s"[,)]`, s.Env)), s.Patch)
			row, ok := rows[s.Patch]
			Expect(ok).To(BeTrue(), "PATCHES.md has no row for %s", s.Patch)
			// A patch that is on by default runs unless the variable is "0";
			// the row says how to turn it off (or on). An auto patch has both.
			var want []string
			offValue := "0"
			if s.OffValue != "" {
				offValue = s.OffValue // the option false writes this, so the row names it
			}
			off := []string{fmt.Sprintf("`%s=%s`", s.Env, offValue), fmt.Sprintf("`%s:false`", s.Option)}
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
		// An entry has the option, the variable and, when the option false does not write 0, the value it writes.
		re := regexp.MustCompile(`\{\s*"([a-z0-9_]+)",\s*"([A-Z0-9_]+)"\s*(?:,\s*"([0-9]+)"\s*)?\}`)
		cpp := map[string]string{}
		cppOff := map[string]string{}
		for _, m := range re.FindAllStringSubmatch(src, -1) {
			cpp[m[1]] = m[2]
			cppOff[m[1]] = m[3]
		}
		goTable := map[string]string{}
		goOff := map[string]string{}
		for _, s := range lc.PatchSwitches {
			goTable[s.Option] = s.Env
			goOff[s.Option] = s.OffValue
		}
		Expect(cpp).To(Equal(goTable))
		Expect(cppOff).To(Equal(goOff), "the value the option false writes differs between patch_switches.h and the Go table")
	})

	Describe("the speed rows of the quick setup", func() {
		var rows map[string]es.SpeedRow
		rowOf := map[string]string{}
		sw := map[string]es.SpeedSwitch{}
		BeforeEach(func() {
			rows = map[string]es.SpeedRow{}
			for _, r := range engine.Schema().SpeedRows {
				rows[r.ID] = r
				for _, s := range r.Switches {
					rowOf[s.Key] = r.ID
					sw[s.Key] = s
				}
			}
		})

		It("offers the rows in the order a person feels them, with no empty row", func() {
			ids := []string{}
			for _, r := range engine.Schema().SpeedRows {
				ids = append(ids, r.ID)
				Expect(r.Switches).ToNot(BeEmpty(), r.ID)
			}
			Expect(ids).To(Equal([]string{"prompts", "replies", "larger_than_memory"}))
		})

		It("puts every switch in a row, or names it as one that only the list of single switches shows", func() {
			advancedOnly := []string{
				"localai_mxfp4_gb10",   // Experimental, opt in only for the measured expert shapes.
				"localai_prompt_lane",  // Prototype, opt in only: it costs a second context and a longer prompt for steadier replies.
				"localai_exact_verify", // Opt in only: it gives each row of a small batch the bits of a one-row step, and costs decode speed.
				"localai_drop_page_cache", "localai_rdna35_q6k_mmq", "localai_rdna35_fa_wmma_nogqa",
				"localai_moe_reduce_order", // Automatic: AMD RDNA3.5 with shared memory; on other hardware only a test switch.
				"localai_metal_moe_fewrow", "localai_metal_fa_gqa",
			}
			for _, s := range lc.PatchSwitches {
				if slices.Contains(advancedOnly, s.Option) {
					Expect(s.Row).To(BeEmpty(), s.Option)
					Expect(rowOf).ToNot(HaveKey(s.Option))
					continue
				}
				Expect(s.Row).ToNot(BeEmpty(), "%s has no speed row; put it in one or in advancedOnly with a reason", s.Option)
				Expect(rowOf).To(HaveKeyWithValue(s.Option, s.Row))
			}
			// The steps of one kind of hardware are never a row: Automatic handles them.
			for option := range rowOf {
				Expect(option).ToNot(HavePrefix("localai_rdna35_"))
				Expect(option).ToNot(HavePrefix("localai_metal_"))
			}
		})

		It("assigns each switch to the row of what it speeds up, as the patch notes measure it", func() {
			want := map[string][]string{
				"prompts": {
					"localai_mmq_stream_k_order", "localai_fa_ncols2", "localai_mmq_fused_iq", "localai_mmq_group", "localai_gdn_mma",
					"localai_gdn_ninfer", "localai_gdn_heads", "localai_qkv_conv", "localai_qkv_conv_replay", "localai_gdn_close_split", "localai_attn_glue", "localai_ssm_conv_prefill", "localai_ext_gdn", "localai_ext_gdn_replay", "localai_ext_gdp", "localai_gdn_qkv_bf16", "localai_gdn_z_bf16", "localai_int8_dense_tma", "localai_int8_dense_early", "localai_top_k_chunk", "localai_ext_hc_link", "localai_hc_norm", "localai_direct_pack", "localai_glue", "localai_int8_dense", "localai_int8_dense_wide", "localai_int8_dense_band", "localai_ext_rows16", "localai_prefill_fusion", "localai_ext_hc_pre", "localai_ext_hc_gate_mma", "localai_ext_hc_gate_tile", "localai_ext_moe_fp4", "localai_ext_hc_post", "localai_ext_ffn_post", "localai_ext_qsa_pick", "localai_ext_qsa_score", "localai_ext_qsa_kv_max", "localai_ext_moe_down", "localai_ext_moe_mxfp4", "localai_softcap_relu_sqr", "localai_prompt_chunk", "localai_prompt_chunk_slots", "localai_mtp_prompt_lite", "localai_mtp_prompt_tail", "localai_state_arena",
				},
				"replies": {
					"localai_pdl_stage", "localai_mmq_few_start", "localai_moe_group_small", "localai_fast_sample", "localai_graph_arenas",
					"localai_split_gate", "localai_small_k_inclusive", "localai_mmvq_geom", "localai_li_small_tile", "localai_fa_q4_0_rows",
					"localai_ngram_auto", "localai_mtp_lookup", "localai_expert_pf", "localai_moe_groups", "localai_nvfp4_mmvq_geom", "localai_ext_moe_few", "localai_ext_hc_few", "localai_q1_mmvq", "localai_ext_hc_few_pair", "localai_ext_q8_few", "localai_ext_hc_few_tr", "localai_ext_moe_half", "localai_ext_moe_tiles", "localai_ext_head_screen", "localai_ext_head_screen_rows", "localai_ext_head_sketch", "localai_verify_ids", "localai_verify_ids_taps",
					"localai_result_batch", "localai_yield_park", "localai_kpool_reuse", "localai_kv_pad", "localai_mtp_wide", "localai_mmq_few_dense", "localai_mmq_few_short", "localai_mtp_one_stream", "localai_mtp_vocab_paired", "localai_mtp_len_tune", "localai_draft_window_price", "localai_draft_accept_gate", "localai_dflash_one_stream", "localai_draft_quant", "localai_gpu_sample_temp", "localai_gpu_sample_penalty", "localai_fast_logprobs",
				},
				"larger_than_memory": {"localai_moe_stream", "localai_moe_prefetch", "localai_moe_cache_preload", "localai_prompt_sweep"},
			}
			for id, options := range want {
				got := []string{}
				for _, s := range rows[id].Switches {
					got = append(got, s.Key)
				}
				Expect(got).To(ConsistOf(options), id)
			}
		})

		It("gives every switch that changes the output a measured line, and no other switch one", func() {
			for _, s := range lc.PatchSwitches {
				if s.ChangesOutput {
					Expect(s.Quality).ToNot(BeEmpty(), s.Option)
				} else {
					Expect(s.Quality).To(BeEmpty(), s.Option)
					Expect(s.Maximum).To(BeFalse(), s.Option)
				}
			}
			for _, s := range lc.PatchSwitches {
				if s.Row == "" {
					continue
				}
				Expect(sw[s.Option].ChangesOutput).To(Equal(s.ChangesOutput), s.Option)
				Expect(sw[s.Option].Quality).To(Equal(s.Quality), s.Option)
				Expect(sw[s.Option].Maximum).To(Equal(s.Maximum), s.Option)
			}
		})

		It("keeps the switches the notes show as exact marked exact", func() {
			for _, option := range []string{
				"localai_pdl_stage", "localai_fast_sample", "localai_graph_arenas", "localai_split_gate", "localai_small_k_inclusive",
				"localai_hc_norm", "localai_glue", "localai_expert_pf", "localai_moe_stream", "localai_moe_prefetch", "localai_moe_cache_preload", "localai_prompt_sweep",
				"localai_ngram_auto", "localai_mtp_lookup", "localai_mmq_group", "localai_ssm_conv_prefill", "localai_direct_pack", "localai_ext_hc_pre", "localai_ext_hc_gate_mma", "localai_ext_hc_gate_tile", "localai_ext_hc_post", "localai_ext_ffn_post", "localai_nvfp4_mmvq_geom", "localai_ext_moe_few", "localai_ext_hc_few", "localai_ext_gdn", "localai_ext_gdp", "localai_int8_dense_tma", "localai_ext_hc_link", "localai_ext_hc_few_pair", "localai_ext_qsa_pick", "localai_ext_qsa_score", "localai_ext_qsa_kv_max", "localai_ext_q8_few", "localai_ext_hc_few_tr", "localai_ext_moe_half", "localai_ext_moe_tiles", "localai_ext_head_screen", "localai_ext_head_screen_rows", "localai_verify_ids", "localai_verify_ids_taps",
				"localai_ext_moe_down",
				"localai_result_batch", "localai_yield_park", "localai_kpool_reuse", "localai_kv_pad", "localai_mtp_wide", "localai_mtp_one_stream", "localai_mtp_vocab_paired", "localai_mtp_len_tune", "localai_draft_window_price", "localai_draft_accept_gate", "localai_dflash_one_stream", "localai_draft_quant", "localai_softcap_relu_sqr", "localai_mmq_few_dense", "localai_qkv_conv", "localai_qkv_conv_replay", "localai_gdn_close_split", "localai_attn_glue", "localai_int8_dense_band",
				"localai_ngram_auto", "localai_mtp_lookup", "localai_mmq_group", "localai_ssm_conv_prefill", "localai_direct_pack", "localai_ext_hc_pre", "localai_ext_hc_gate_mma", "localai_ext_hc_gate_tile", "localai_ext_hc_post", "localai_ext_ffn_post", "localai_nvfp4_mmvq_geom", "localai_ext_moe_few", "localai_ext_hc_few", "localai_ext_gdn", "localai_ext_gdn_replay", "localai_ext_gdp", "localai_ext_hc_link", "localai_ext_hc_few_pair", "localai_ext_qsa_pick", "localai_ext_qsa_score", "localai_ext_qsa_kv_max", "localai_ext_q8_few", "localai_ext_hc_few_tr",
				"localai_result_batch", "localai_yield_park", "localai_kpool_reuse", "localai_kv_pad", "localai_mtp_prompt_lite", "localai_mtp_prompt_tail", "localai_state_arena", "localai_mtp_wide", "localai_mtp_one_stream", "localai_mtp_vocab_paired", "localai_mtp_len_tune", "localai_softcap_relu_sqr", "localai_mmq_few_dense", "localai_qkv_conv", "localai_qkv_conv_replay", "localai_gdn_close_split", "localai_attn_glue", "localai_int8_dense_band",
			} {
				Expect(sw[option].ChangesOutput).To(BeFalse(), option)
			}
			for _, option := range []string{"localai_int8_dense", "localai_int8_dense_wide", "localai_ext_rows16", "localai_gdn_ninfer", "localai_gdn_mma", "localai_mmq_few_start", "localai_li_small_tile", "localai_mmvq_geom", "localai_mmq_few_short", "localai_ext_moe_fp4", "localai_ext_moe_mxfp4", "localai_gdn_heads", "localai_gdn_qkv_bf16", "localai_gdn_z_bf16", "localai_ext_head_sketch", "localai_int8_dense_early"} {
				Expect(sw[option].ChangesOutput).To(BeTrue(), option)
			}
		})

		It("quotes only figures that the patch notes record", func() {
			notes := readBackendFile("PATCHES.md")
			figure := regexp.MustCompile(`\d+(?:\.\d+)?`)
			// Figures that are not measurements: model sizes and names, and counts of tokens.
			allowed := map[string]bool{"35": true, "3": true, "4": true, "2": true, "7": true, "8": true, "100": true}
			rec := func(text string) []string {
				var bad []string
				for _, n := range figure.FindAllString(text, -1) {
					if !allowed[n] && !strings.Contains(notes, n) {
						bad = append(bad, n)
					}
				}
				return bad
			}
			for _, s := range lc.PatchSwitches {
				Expect(rec(s.Quality)).To(BeEmpty(), s.Option)
			}
			for id, r := range rows {
				Expect(rec(r.Quality)).To(BeEmpty(), id)
			}
		})

		It("has a maximum level exactly for a row with a switch that takes part in it", func() {
			Expect(rows["prompts"].Levels).To(Equal([]string{"off", "auto", "max"}))
			Expect(rows["replies"].Levels).To(Equal([]string{"off", "auto", "max"}))
			Expect(rows["larger_than_memory"].Levels).To(Equal([]string{"off", "auto"}))
			for _, r := range rows {
				Expect(r.Quality != "").To(Equal(slices.Contains(r.Levels, "max")), r.ID)
			}
		})

		It("takes only switches that change the output into the maximum level", func() {
			for _, r := range rows {
				for _, s := range r.Switches {
					if s.Maximum {
						Expect(s.ChangesOutput).To(BeTrue(), s.Key)
					}
				}
			}
			// Where a forced run was measured slower, Maximum leaves the switch to Automatic.
			for _, option := range []string{"localai_mmq_stream_k_order", "localai_fa_ncols2", "localai_moe_group_small"} {
				Expect(sw[option].Maximum).To(BeFalse(), option)
			}
		})

		It("shows the larger than memory row only to a model that runs partly from disk", func() {
			Expect(rows["larger_than_memory"].Needs).To(Equal(es.NeedsDisk))
			Expect(rows["prompts"].Needs).To(BeEmpty())
			Expect(rows["replies"].Needs).To(BeEmpty())
		})

		It("serializes the rows with their switches and levels", func() {
			b, err := json.Marshal(engine.Schema())
			Expect(err).ToNot(HaveOccurred())
			var back struct {
				Rows []map[string]any `json:"speed_rows"`
			}
			Expect(json.Unmarshal(b, &back)).To(Succeed())
			Expect(back.Rows).To(HaveLen(3))
			Expect(back.Rows[0]).To(HaveKeyWithValue("id", "prompts"))
			Expect(back.Rows[0]["levels"]).To(Equal([]any{"off", "auto", "max"}))
			Expect(back.Rows[0]["quality"]).To(ContainSubstring("Output differs slightly"))
			Expect(back.Rows[0]).To(HaveKeyWithValue("max_key", "localai_maximum_prompts"))
			Expect(back.Rows[2]).ToNot(HaveKey("max_key"))
		})

		It("is no profile of the patches any more", func() {
			for _, p := range engine.Schema().Presets {
				Expect(p.ID).ToNot(HavePrefix("patches"))
				Expect(p.Settings).ToNot(HaveKey("localai_pdl_stage"), p.ID)
			}
		})

		It("names the option of each Maximum level, which is a LocalAI-only bool and no switch", func() {
			Expect(rows["prompts"].MaxKey).To(Equal("localai_maximum_prompts"))
			Expect(rows["replies"].MaxKey).To(Equal("localai_maximum_replies"))
			Expect(rows["larger_than_memory"].MaxKey).To(BeEmpty())
			byKey := map[string]es.Flag{}
			for _, f := range engine.Schema().Flags {
				byKey[f.Key] = f
			}
			for _, id := range []string{"prompts", "replies"} {
				f, ok := byKey[rows[id].MaxKey]
				Expect(ok).To(BeTrue(), id)
				Expect(f.Target).To(Equal(es.TargetOption))
				Expect(f.Path).To(Equal("options"))
				Expect(f.Option).To(Equal(rows[id].MaxKey))
				Expect(f.Type).To(Equal(es.TypeBool))
				Expect(f.LocalAIOnly).To(BeTrue())
				Expect(f.CLI).To(BeEmpty())
				Expect(f.Env).To(BeEmpty(), "the backend reads the option itself; it sets the variables of the switches")
				Expect(f.Doc).To(ContainSubstring("only on devices where they were measured"))
				Expect(rowOf).ToNot(HaveKey(f.Key))
				for _, s := range lc.PatchSwitches {
					Expect(s.Option).ToNot(Equal(f.Key))
				}
			}
		})

		It("says in the Maximum line where Maximum applies", func() {
			for _, id := range []string{"prompts", "replies"} {
				Expect(rows[id].Quality).To(HavePrefix("Maximum turns its steps on only on the devices where they were measured: Jetson Thor and GB10 today."), id)
			}
		})

		It("reads the Maximum options in the backend, with a device rule for every Maximum switch of the row", func() {
			src := readBackendFile("grpc-server.cpp")
			Expect(src).To(ContainSubstring(`name == "localai_maximum_prompts"`))
			Expect(src).To(ContainSubstring(`name == "localai_maximum_replies"`))
			rules := map[string][]string{}
			for _, m := range regexp.MustCompile(`\{ "(localai_[a-z0-9_]+)",\s+speed_row::([a-z]+),`).FindAllStringSubmatch(readBackendFile("device_rules.h"), -1) {
				rules[m[2]] = append(rules[m[2]], m[1])
			}
			for _, id := range []string{"prompts", "replies"} {
				var want []string
				for _, s := range rows[id].Switches {
					if s.Maximum {
						want = append(want, s.Key)
					}
				}
				Expect(rules[id]).To(ConsistOf(want), "max_rules() in device_rules.h and the Maximum switches of the %s row differ", id)
			}
		})

		It("refuses a max key that is missing, unknown, not a bool, a switch or on a row with no maximum", func() {
			e := lc.Engine()
			e.SpeedRows[0].MaxKey = ""
			Expect(e.Validate()).To(MatchError(ContainSubstring("speed row prompts has a maximum level exactly when it has a max key")))

			e = lc.Engine()
			e.SpeedRows[0].MaxKey = "no_such_key"
			Expect(e.Validate()).To(MatchError(ContainSubstring("unknown max key no_such_key")))

			e = lc.Engine()
			e.SpeedRows[0].MaxKey = "context_size"
			Expect(e.Validate()).To(MatchError(ContainSubstring("the max key context_size is not a bool")))

			e = lc.Engine()
			e.SpeedRows[0].MaxKey = "localai_pdl_stage"
			Expect(e.Validate()).To(MatchError(ContainSubstring("the max key localai_pdl_stage of the speed row prompts is a switch of the speed row replies")))

			e = lc.Engine()
			e.SpeedRows[1].MaxKey = "localai_maximum_prompts"
			Expect(e.Validate()).To(MatchError(ContainSubstring("localai_maximum_prompts is the max key of the speed rows prompts and replies")))

			e = lc.Engine()
			e.SpeedRows[2].MaxKey = "localai_maximum_replies"
			Expect(e.Validate()).To(MatchError(ContainSubstring("speed row larger_than_memory has a maximum level exactly when it has a max key")))
		})

		It("refuses a row that names an unknown key, repeats a switch or misses its quality line", func() {
			e := lc.Engine()
			e.SpeedRows = append(e.SpeedRows, es.SpeedRow{ID: "x", Levels: []string{"off", "auto"}, Switches: []es.SpeedSwitch{{Key: "no_such_key"}}})
			Expect(e.Validate()).To(MatchError(ContainSubstring("unknown key no_such_key")))

			e = lc.Engine()
			e.SpeedRows = append(e.SpeedRows, es.SpeedRow{ID: "again", Levels: []string{"off", "auto"}, Switches: []es.SpeedSwitch{{Key: "localai_pdl_stage"}}})
			Expect(e.Validate()).To(MatchError(ContainSubstring("localai_pdl_stage is in the speed rows")))

			e = lc.Engine()
			e.SpeedRows[0].Switches[0].ChangesOutput = true
			e.SpeedRows[0].Switches[0].Quality = ""
			Expect(e.Validate()).To(MatchError(ContainSubstring("needs a quality line")))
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
