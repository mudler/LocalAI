// SPDX-License-Identifier: MIT

#include "patch_switches.h"

#include <cstdio>
#include <cstring>
#include <iterator>
#include <set>
#include <string>

static int failures = 0;

static void check(bool ok, const char * what) {
    if (!ok) {
        std::fprintf(stderr, "FAIL: %s\n", what);
        failures++;
    }
}

int main() {
    using llama_grpc::find_patch_switch;
    using llama_grpc::patch_switch_value;

    // Every switch has an option and a variable of the LocalAI patches, and
    // no option or variable is listed twice.
    std::set<std::string> options, envs;
    for (const auto & s : llama_grpc::patch_switches) {
        check(std::strncmp(s.option, "localai_", 8) == 0, "option starts with localai_");
        check(std::strncmp(s.env, "LLAMA_LOCALAI_", 14) == 0, "variable starts with LLAMA_LOCALAI_");
        check(options.insert(s.option).second, "option listed once");
        check(envs.insert(s.env).second, "variable listed once");
        check(find_patch_switch(s.option) == &s, "find returns the entry");
    }

    // One switch per patch that has a variable.
    const struct { const char * option; const char * env; const char * patch; } expected[] = {
        { "localai_mmq_stream_k_order",   "LLAMA_LOCALAI_MMQ_STREAM_K_ORDER",   "0010" },
        { "localai_fa_ncols2",            "LLAMA_LOCALAI_FA_NCOLS2",            "0012" },
        { "localai_pdl_stage",            "LLAMA_LOCALAI_PDL_STAGE",            "0014" },
        { "localai_mmq_few_start",        "LLAMA_LOCALAI_MMQ_FEW_START",        "0015" },
        { "localai_moe_group_small",      "LLAMA_LOCALAI_MOE_GROUP_SMALL",      "0016" },
        { "localai_drop_page_cache",      "LLAMA_LOCALAI_DROP_PAGE_CACHE",      "0020" },
        { "localai_fast_sample",          "LLAMA_LOCALAI_FAST_SAMPLE",          "0021" },
        { "localai_graph_arenas",         "LLAMA_LOCALAI_GRAPH_ARENAS",         "0022" },
        { "localai_split_gate",           "LLAMA_LOCALAI_SPLIT_GATE",           "0024" },
        { "localai_small_k_inclusive",    "LLAMA_LOCALAI_SMALL_K_INCLUSIVE",    "0025" },
        { "localai_mmvq_geom",            "LLAMA_LOCALAI_MMVQ_GEOM",            "0026" },
        { "localai_li_small_tile",        "LLAMA_LOCALAI_LI_SMALL_TILE",        "0096" },
        { "localai_hc_norm",              "LLAMA_LOCALAI_HC_NORM",              "0097" },
        { "localai_rdna35_q6k_mmq",       "LLAMA_LOCALAI_RDNA35_Q6K_MMQ",       "0040" },
        { "localai_rdna35_fa_wmma_nogqa", "LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA", "0041" },
        { "localai_metal_moe_fewrow",     "LLAMA_LOCALAI_METAL_MOE_FEWROW",     "0070" },
        { "localai_metal_fa_gqa",         "LLAMA_LOCALAI_METAL_FA_GQA",         "0071" },
        { "localai_moe_stream",           "LLAMA_LOCALAI_MOE_STREAM",           "0082" },
        { "localai_moe_prefetch",         "LLAMA_LOCALAI_MOE_PREFETCH",         "0084" },
        { "localai_moe_cache_preload",    "LLAMA_LOCALAI_MOE_CACHE_PRELOAD",    "0091" },
        { "localai_prompt_sweep",         "LLAMA_LOCALAI_PROMPT_SWEEP",         "0344" },
        { "localai_mmq_fused_iq",         "LLAMA_LOCALAI_MMQ_FUSED_IQ",         "0092" },
        { "localai_fa_q4_0_rows",        "LLAMA_LOCALAI_FA_Q4_0_ROWS",        "0094" },
        { "localai_ngram_auto",           "LLAMA_LOCALAI_NGRAM_AUTO",           "0093" },
        { "localai_mtp_lookup",           "LLAMA_LOCALAI_MTP_LOOKUP",           "0102" },
        { "localai_mmq_group",            "LLAMA_LOCALAI_MMQ_GROUP",            "0106" },
        { "localai_gdn_mma",            "LLAMA_LOCALAI_GDN_MMA",            "0107" },
        { "localai_ssm_conv_prefill",    "LLAMA_LOCALAI_SSM_CONV_PREFILL",    "0109" },
        { "localai_direct_pack",         "LLAMA_LOCALAI_DIRECT_PACK",         "0114" },
        { "localai_expert_pf",            "LLAMA_LOCALAI_EXPERT_PF",            "0120" },
        { "localai_moe_groups",           "LLAMA_LOCALAI_MOE_GROUPS",           "0121" },
        { "localai_int8_dense",           "LLAMA_LOCALAI_INT8_DENSE",           "0122" },
        { "localai_glue",                 "LLAMA_LOCALAI_GLUE",                 "0125" },
        { "localai_gdn_ninfer",           "LLAMA_LOCALAI_GDN_NINFER",           "0128" },
        { "localai_gdn_heads",            "LLAMA_LOCALAI_GDN_HEADS",            "0320" },
        { "localai_qkv_conv",             "LLAMA_LOCALAI_QKV_CONV",             "0322" },
        { "localai_qkv_conv_replay",      "LLAMA_LOCALAI_QKV_CONV_REPLAY",      "0353" },
        { "localai_prompt_lane",          "LLAMA_LOCALAI_PROMPT_LANE",          "0361" },
        { "localai_gdn_close_split",      "LLAMA_LOCALAI_GDN_CLOSE_SPLIT",      "0327" },
        { "localai_attn_glue",            "LLAMA_LOCALAI_ATTN_GLUE",            "0366" },
        { "localai_moe_reduce_order",     "LLAMA_LOCALAI_MOE_REDUCE_ORDER",     "0377" },
        { "localai_verify_ids",           "LLAMA_LOCALAI_VERIFY_IDS",           "0367" },
        { "localai_verify_ids_taps",      "LLAMA_LOCALAI_VERIFY_IDS_TAPS",      "0390" },
        { "localai_exact_verify",         "LLAMA_LOCALAI_EXACT_VERIFY",         "0368" },
        { "localai_q1_mmvq",              "LLAMA_LOCALAI_Q1_MMVQ",              "0333" },
        { "localai_prefill_fusion",       "LLAMA_LOCALAI_PREFILL_FUSION",       "0134" },
        { "localai_ext_hc_pre",           "LLAMA_LOCALAI_EXT_HC_PRE",           "ggml-ext" },
        { "localai_ext_hc_gate_mma",      "LLAMA_LOCALAI_EXT_HC_GATE_MMA",      "ggml-ext" },
        { "localai_ext_hc_gate_tile",     "LLAMA_LOCALAI_EXT_HC_GATE_TILE",     "ggml-ext" },
        { "localai_ext_hc_post",          "LLAMA_LOCALAI_EXT_HC_POST",          "ggml-ext" },
        { "localai_ext_ffn_post",         "LLAMA_LOCALAI_EXT_FFN_POST",         "ggml-ext" },
        { "localai_ext_moe_fp4",          "LLAMA_LOCALAI_EXT_MOE_FP4",          "ggml-ext" },
        { "localai_ext_moe_mxfp4",        "LLAMA_LOCALAI_EXT_MOE_MXFP4",        "ggml-ext" },
        { "localai_ext_moe_few",          "LLAMA_LOCALAI_EXT_MOE_FEW",          "ggml-ext" },
        { "localai_ext_hc_few",           "LLAMA_LOCALAI_EXT_HC_FEW",           "ggml-ext" },
        { "localai_ext_hc_few_pair",      "LLAMA_LOCALAI_EXT_HC_FEW_PAIR",      "ggml-ext" },
        { "localai_ext_q8_few",           "LLAMA_LOCALAI_EXT_Q8_FEW",           "ggml-ext" },
        { "localai_ext_hc_few_tr",        "LLAMA_LOCALAI_EXT_HC_FEW_TR",        "ggml-ext" },
        { "localai_ext_moe_down",         "LLAMA_LOCALAI_EXT_MOE_DOWN",         "ggml-ext" },
        { "localai_ext_moe_half",         "LLAMA_LOCALAI_EXT_MOE_HALF",         "ggml-ext" },
        { "localai_ext_moe_tiles",        "LLAMA_LOCALAI_EXT_MOE_TILES",        "ggml-ext" },
        { "localai_ext_head_screen",      "LLAMA_LOCALAI_EXT_HEAD_SCREEN",      "ggml-ext" },
        { "localai_ext_head_screen_rows", "LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS", "ggml-ext" },
        { "localai_ext_head_sketch",      "LLAMA_LOCALAI_EXT_HEAD_SKETCH",      "ggml-ext" },
        { "localai_ext_gdn",              "LLAMA_LOCALAI_EXT_GDN",              "ggml-ext" },
        { "localai_ext_gdn_replay",       "LLAMA_LOCALAI_EXT_GDN_REPLAY",       "ggml-ext" },
        { "localai_ext_gdp",              "LLAMA_LOCALAI_EXT_GDP",              "ggml-ext" },
        { "localai_gdn_qkv_bf16",         "LLAMA_LOCALAI_GDN_QKV_BF16",         "0376" },
        { "localai_gdn_z_bf16",           "LLAMA_LOCALAI_GDN_Z_BF16",           "0391" },
        { "localai_int8_dense_tma",       "LLAMA_LOCALAI_INT8_DENSE_TMA",       "0392" },
        { "localai_int8_dense_early",     "LLAMA_LOCALAI_INT8_DENSE_EARLY",     "0396" },
        { "localai_top_k_chunk",          "LLAMA_LOCALAI_TOP_K_CHUNK",          "0397" },
        { "localai_ext_hc_link",          "LLAMA_LOCALAI_EXT_HC_LINK",          "ggml-ext" },
        { "localai_ext_qsa_pick",         "LLAMA_LOCALAI_EXT_QSA_PICK",         "ggml-ext" },
        { "localai_ext_qsa_score",        "LLAMA_LOCALAI_EXT_QSA_SCORE",        "ggml-ext" },
        { "localai_ext_qsa_kv_max",       "LLAMA_LOCALAI_EXT_QSA_KV_MAX",       "ggml-ext" },
        { "localai_int8_dense_wide",      "LLAMA_LOCALAI_INT8_DENSE_WIDE",      "0146" },
        { "localai_int8_dense_band",      "LLAMA_LOCALAI_INT8_DENSE_BAND",      "0342" },
        { "localai_ext_rows16",           "LLAMA_LOCALAI_EXT_ROWS16",           "ggml-ext" },
        { "localai_nvfp4_mmvq_geom",      "LLAMA_LOCALAI_NVFP4_MMVQ_GEOM",      "0149" },
        { "localai_mxfp4_gb10",           "LLAMA_LOCALAI_MXFP4_GB10",           "0150" },
        { "localai_softcap_relu_sqr",     "LLAMA_LOCALAI_SOFTCAP_RELU_SQR",     "0154" },
        { "localai_result_batch",         "LLAMA_LOCALAI_RESULT_BATCH",         "0250" },
        { "localai_yield_park",           "LLAMA_LOCALAI_YIELD_PARK",           "0251" },
        { "localai_kpool_reuse",          "LLAMA_LOCALAI_KPOOL_REUSE",          "0253" },
        { "localai_kv_pad",               "LLAMA_LOCALAI_KV_PAD",               "0310" },
        { "localai_mtp_prompt_lite",      "LLAMA_LOCALAI_MTP_PROMPT_LITE",      "0350" },
        { "localai_fast_logprobs",        "LLAMA_LOCALAI_FAST_LOGPROBS",        "0356" },
        { "localai_mtp_prompt_tail",      "LLAMA_LOCALAI_MTP_PROMPT_TAIL",      "0359" },
        { "localai_state_arena",          "LLAMA_LOCALAI_STATE_ARENA",          "0365" },
        { "localai_mmq_few_dense",        "LLAMA_LOCALAI_MMQ_FEW_DENSE",        "0155" },
        { "localai_mmq_few_short",        "LLAMA_LOCALAI_MMQ_FEW_SHORT",        "0156" },
        { "localai_mtp_wide",             "LLAMA_LOCALAI_MTP_WIDE",             "0311" },
        { "localai_prompt_chunk",         "LLAMA_LOCALAI_PROMPT_CHUNK",         "grpc-server" },
        { "localai_prompt_chunk_slots",   "LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS",   "grpc-server" },
        { "localai_gpu_sample_temp",      "LLAMA_LOCALAI_GPU_SAMPLE_TEMP",      "grpc-server" },
        { "localai_gpu_sample_penalty",   "LLAMA_LOCALAI_GPU_SAMPLE_PENALTY",   "grpc-server" },
        { "localai_mtp_one_stream",       "LLAMA_LOCALAI_SPEC_MULTI_STREAMS",   "draft_policy.h" },
        { "localai_mtp_vocab_paired",     "LLAMA_LOCALAI_SPEC_VOCAB_PAIRED",    "draft_vocab_policy.h" },
        { "localai_mtp_len_tune",         "LLAMA_LOCALAI_SPEC_LEN_TUNE",        "draft_policy.h" },
        { "localai_draft_window_price",   "LLAMA_LOCALAI_SPEC_WINDOW_PRICE",    "draft_policy.h" },
        { "localai_draft_accept_gate",    "LLAMA_LOCALAI_SPEC_ACCEPT_GATE",     "draft_policy.h" },
        { "localai_dflash_one_stream",    "LLAMA_LOCALAI_DFLASH_ONE_STREAM",    "draft_policy.h" },
        { "localai_draft_quant",          "LLAMA_LOCALAI_DRAFT_QUANT",          "grpc-server" },
    };
    for (const auto & e : expected) {
        const auto * sw = find_patch_switch(e.option);
        const std::string what = std::string("switch of patch ") + e.patch;
        check(sw != nullptr && std::strcmp(sw->env, e.env) == 0, what.c_str());
    }
    check(std::size(expected) == std::size(llama_grpc::patch_switches), "the table lists no other switch");
    check(find_patch_switch("spec_adaptive") == nullptr, "other options are not switches");
    check(find_patch_switch("localai_metal") == nullptr, "no prefix match");
    check(find_patch_switch("") == nullptr, "empty name");
    check(find_patch_switch(nullptr) == nullptr, "null name");

    // The option writes 1 or 0; unset leaves the patch default.
    check(patch_switch_value(true, nullptr) == std::optional<std::string>("1"), "on writes 1");
    check(patch_switch_value(false, nullptr) == std::optional<std::string>("0"), "off writes 0");
    check(!patch_switch_value(std::nullopt, nullptr).has_value(), "unset writes nothing");
    // A variable already in the environment wins, even an empty one.
    check(!patch_switch_value(false, "1").has_value(), "environment kept over off");
    check(!patch_switch_value(true, "0").has_value(), "environment kept over on");
    check(!patch_switch_value(true, "").has_value(), "empty environment value kept");

    // A switch whose false is not 0: the option writes its own value, and
    // every other switch keeps 0.
    check(std::strcmp(find_patch_switch("localai_mtp_one_stream")->off, "2") == 0, "one stream: false writes 2");
    check(std::strcmp(find_patch_switch("localai_mtp_vocab_paired")->off, "0") == 0, "paired probes: false writes 0");
    check(std::strcmp(find_patch_switch("localai_mtp_wide")->off, "0") == 0, "an ordinary switch writes 0");
    check(patch_switch_value(false, nullptr, "2") == std::optional<std::string>("2"), "off writes the off value");
    check(patch_switch_value(true, nullptr, "2") == std::optional<std::string>("1"), "on writes 1 whatever the off value");
    check(!patch_switch_value(false, "1", "2").has_value(), "environment kept over an off value");

    if (failures) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("patch_switches_test: ok\n");
    return 0;
}
