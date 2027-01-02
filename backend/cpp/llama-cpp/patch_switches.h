// SPDX-License-Identifier: MIT

#pragma once

#include <cstring>
#include <optional>
#include <string>

// Runtime switches of LocalAI's llama.cpp patches. A patch reads its
// environment variable once per process, the first time its code runs, so
// grpc-server.cpp sets the variable from the model option before it loads
// the model (each model runs in its own backend process).
//
// Adding a switch: one entry here, one in PatchSwitches
// (pkg/enginesettings/llamacpp/patches.go), whose test checks that both
// tables agree, the option and the variable in the row of the patch in
// PATCHES.md, and one row in docs/content/models/engine-settings.md.
//
// The option is a bool and writes "1" for true and "0" for false, so a patch
// variable that takes more values (0014 also has "2", for test-backend-ops)
// keeps them for the environment only. A switch whose "false" is another
// value gives it as `off`: localai_mtp_one_stream writes "2" (the earlier
// behaviour), because 0 of its variable is a third mode.

namespace llama_grpc {

struct patch_switch {
    const char * option;
    const char * env;
    const char * off = "0"; // what the option false writes
};

inline constexpr patch_switch patch_switches[] = {
    { "localai_mmq_stream_k_order",   "LLAMA_LOCALAI_MMQ_STREAM_K_ORDER"   }, // patches/0010
    { "localai_fa_ncols2",            "LLAMA_LOCALAI_FA_NCOLS2"            }, // patches/0012
    { "localai_pdl_stage",            "LLAMA_LOCALAI_PDL_STAGE"            }, // patches/0014
    { "localai_mmq_few_start",        "LLAMA_LOCALAI_MMQ_FEW_START"        }, // patches/0015
    { "localai_moe_group_small",      "LLAMA_LOCALAI_MOE_GROUP_SMALL"      }, // patches/0016
    { "localai_drop_page_cache",      "LLAMA_LOCALAI_DROP_PAGE_CACHE"      }, // patches/0020
    { "localai_fast_sample",          "LLAMA_LOCALAI_FAST_SAMPLE"          }, // patches/0021
    { "localai_graph_arenas",         "LLAMA_LOCALAI_GRAPH_ARENAS"         }, // patches/0022
    { "localai_split_gate",           "LLAMA_LOCALAI_SPLIT_GATE"           }, // patches/0024
    { "localai_small_k_inclusive",    "LLAMA_LOCALAI_SMALL_K_INCLUSIVE"    }, // patches/0025
    { "localai_mmvq_geom",            "LLAMA_LOCALAI_MMVQ_GEOM"            }, // patches/0026
    { "localai_li_small_tile",        "LLAMA_LOCALAI_LI_SMALL_TILE"        }, // patches/0096
    { "localai_hc_norm",              "LLAMA_LOCALAI_HC_NORM"              }, // patches/0097
    { "localai_rdna35_q6k_mmq",       "LLAMA_LOCALAI_RDNA35_Q6K_MMQ"       }, // patches/0040
    { "localai_rdna35_fa_wmma_nogqa", "LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA" }, // patches/0041
    { "localai_metal_moe_fewrow",     "LLAMA_LOCALAI_METAL_MOE_FEWROW"     }, // patches/0070
    { "localai_metal_fa_gqa",         "LLAMA_LOCALAI_METAL_FA_GQA"         }, // patches/0071
    { "localai_moe_stream",           "LLAMA_LOCALAI_MOE_STREAM"           }, // patches/0082 and 0083
    { "localai_moe_prefetch",         "LLAMA_LOCALAI_MOE_PREFETCH"         }, // patches/0084
    { "localai_moe_cache_preload",    "LLAMA_LOCALAI_MOE_CACHE_PRELOAD"    }, // patches/0091
    { "localai_prompt_sweep",         "LLAMA_LOCALAI_PROMPT_SWEEP"         }, // patches/0344
    { "localai_mmq_fused_iq",         "LLAMA_LOCALAI_MMQ_FUSED_IQ"         }, // patches/0092
    { "localai_fa_q4_0_rows",        "LLAMA_LOCALAI_FA_Q4_0_ROWS"        }, // patches/0094
    { "localai_ngram_auto",           "LLAMA_LOCALAI_NGRAM_AUTO"           }, // patches/0093
    { "localai_mtp_lookup",           "LLAMA_LOCALAI_MTP_LOOKUP"           }, // patches/0102
    { "localai_mmq_group",            "LLAMA_LOCALAI_MMQ_GROUP"            }, // patches/0106
    { "localai_gdn_mma",            "LLAMA_LOCALAI_GDN_MMA"            }, // patches/0107
    { "localai_ssm_conv_prefill",    "LLAMA_LOCALAI_SSM_CONV_PREFILL"    }, // patches/0109, 0113
    { "localai_direct_pack",          "LLAMA_LOCALAI_DIRECT_PACK"          }, // patches/0114
    { "localai_expert_pf",            "LLAMA_LOCALAI_EXPERT_PF"            }, // patches/0120
    { "localai_moe_groups",           "LLAMA_LOCALAI_MOE_GROUPS"           }, // patches/0121
    { "localai_int8_dense",           "LLAMA_LOCALAI_INT8_DENSE"           }, // patches/0122
    { "localai_glue",                 "LLAMA_LOCALAI_GLUE"                 }, // patches/0125
    { "localai_gdn_ninfer",           "LLAMA_LOCALAI_GDN_NINFER"           }, // patches/0128
    { "localai_gdn_heads",            "LLAMA_LOCALAI_GDN_HEADS"            }, // patches/0320
    { "localai_qkv_conv",             "LLAMA_LOCALAI_QKV_CONV"             }, // patches/0322
    { "localai_qkv_conv_replay",      "LLAMA_LOCALAI_QKV_CONV_REPLAY"      }, // patches/0353
    { "localai_prompt_lane",          "LLAMA_LOCALAI_PROMPT_LANE"          }, // patches/0361
    { "localai_gdn_close_split",      "LLAMA_LOCALAI_GDN_CLOSE_SPLIT"      }, // patches/0327
    { "localai_attn_glue",            "LLAMA_LOCALAI_ATTN_GLUE"            }, // patches/0366
    { "localai_moe_reduce_order",     "LLAMA_LOCALAI_MOE_REDUCE_ORDER"     }, // patches/0377
    { "localai_verify_ids",           "LLAMA_LOCALAI_VERIFY_IDS"           }, // patches/0367
    { "localai_verify_ids_taps",      "LLAMA_LOCALAI_VERIFY_IDS_TAPS"      }, // patches/0390
    { "localai_exact_verify",         "LLAMA_LOCALAI_EXACT_VERIFY"         }, // patches/0368
    { "localai_q1_mmvq",              "LLAMA_LOCALAI_Q1_MMVQ"              }, // patches/0333
    { "localai_prefill_fusion",       "LLAMA_LOCALAI_PREFILL_FUSION"       }, // patches/0134
    { "localai_ext_hc_pre",           "LLAMA_LOCALAI_EXT_HC_PRE"           }, // ggml-ext, op localai.hc.pre
    { "localai_ext_hc_gate_mma",      "LLAMA_LOCALAI_EXT_HC_GATE_MMA"      }, // ggml-ext, the gate kernel of localai.hc.pre
    { "localai_ext_hc_gate_tile",     "LLAMA_LOCALAI_EXT_HC_GATE_TILE"     }, // ggml-ext, the pipelined gate kernel of localai.hc.pre
    { "localai_ext_hc_post",          "LLAMA_LOCALAI_EXT_HC_POST"          }, // ggml-ext, op localai.hc.post
    { "localai_ext_ffn_post",         "LLAMA_LOCALAI_EXT_FFN_POST"         }, // ggml-ext, ops localai.ffn.post and localai.moe.sum
    { "localai_ext_moe_fp4",          "LLAMA_LOCALAI_EXT_MOE_FP4"          }, // ggml-ext, op localai.moe.fp4
    { "localai_ext_moe_mxfp4",        "LLAMA_LOCALAI_EXT_MOE_MXFP4"        }, // ggml-ext, the MXFP4 form of localai.moe.fp4
    { "localai_ext_moe_few",          "LLAMA_LOCALAI_EXT_MOE_FEW"          }, // ggml-ext, op localai.moe.few
    { "localai_ext_hc_few",           "LLAMA_LOCALAI_EXT_HC_FEW"           }, // ggml-ext, op localai.hc.few
    { "localai_ext_hc_few_pair",      "LLAMA_LOCALAI_EXT_HC_FEW_PAIR"      }, // ggml-ext, the pair of localai.hc.few (0341)
    { "localai_ext_q8_few",           "LLAMA_LOCALAI_EXT_Q8_FEW"            }, // ggml-ext
    { "localai_ext_hc_few_tr",        "LLAMA_LOCALAI_EXT_HC_FEW_TR"         }, // ggml-ext
    { "localai_ext_moe_down",         "LLAMA_LOCALAI_EXT_MOE_DOWN"          }, // ggml-ext, op localai.moe.down
    { "localai_ext_moe_half",         "LLAMA_LOCALAI_EXT_MOE_HALF"          }, // ggml-ext
    { "localai_ext_moe_tiles",        "LLAMA_LOCALAI_EXT_MOE_TILES"         }, // ggml-ext
    { "localai_ext_head_screen",      "LLAMA_LOCALAI_EXT_HEAD_SCREEN"       }, // ggml-ext
    { "localai_ext_head_screen_rows", "LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS"  }, // ggml-ext, steps of 2 to 8 rows
    { "localai_ext_head_sketch",      "LLAMA_LOCALAI_EXT_HEAD_SKETCH"       }, // ggml-ext, 2-bit sketch of the head
    { "localai_ext_gdn",              "LLAMA_LOCALAI_EXT_GDN"              }, // ggml-ext, op localai.gdn
    { "localai_ext_gdn_replay",       "LLAMA_LOCALAI_EXT_GDN_REPLAY"       }, // ggml-ext, localai.gdn in a replay context
    { "localai_ext_gdp",              "LLAMA_LOCALAI_EXT_GDP"              }, // ggml-ext, op localai.gdp
    { "localai_gdn_qkv_bf16",         "LLAMA_LOCALAI_GDN_QKV_BF16"         }, // patches/0376
    { "localai_gdn_z_bf16",           "LLAMA_LOCALAI_GDN_Z_BF16"           }, // patches/0391
    { "localai_int8_dense_tma",       "LLAMA_LOCALAI_INT8_DENSE_TMA"       }, // patches/0392
    { "localai_int8_dense_early",     "LLAMA_LOCALAI_INT8_DENSE_EARLY"     }, // patches/0396
    { "localai_top_k_chunk",          "LLAMA_LOCALAI_TOP_K_CHUNK"          }, // patches/0397
    { "localai_ext_hc_link",          "LLAMA_LOCALAI_EXT_HC_LINK"          }, // ggml-ext, linked localai.hc.post / localai.ffn.post
    { "localai_ext_qsa_pick",         "LLAMA_LOCALAI_EXT_QSA_PICK"         }, // ggml-ext, ops localai.qsa.pick and localai.qsa.mask
    { "localai_ext_qsa_score",        "LLAMA_LOCALAI_EXT_QSA_SCORE"        }, // ggml-ext, op localai.qsa.score
    { "localai_ext_qsa_kv_max",       "LLAMA_LOCALAI_EXT_QSA_KV_MAX"       }, // ggml-ext, kv_max of localai.qsa.mask to flash attention
    { "localai_int8_dense_wide",      "LLAMA_LOCALAI_INT8_DENSE_WIDE"      }, // patches/0146
    { "localai_int8_dense_band",      "LLAMA_LOCALAI_INT8_DENSE_BAND"      }, // patches/0342
    { "localai_ext_rows16",           "LLAMA_LOCALAI_EXT_ROWS16"           }, // ggml-ext, 16-bit rows between the extension ops
    { "localai_nvfp4_mmvq_geom",      "LLAMA_LOCALAI_NVFP4_MMVQ_GEOM"      }, // patches/0149
    { "localai_mxfp4_gb10",           "LLAMA_LOCALAI_MXFP4_GB10"           }, // patches/0150
    { "localai_softcap_relu_sqr",     "LLAMA_LOCALAI_SOFTCAP_RELU_SQR"     }, // patches/0154
    { "localai_result_batch",         "LLAMA_LOCALAI_RESULT_BATCH"         }, // patches/0250
    { "localai_yield_park",           "LLAMA_LOCALAI_YIELD_PARK"           }, // patches/0251
    { "localai_kpool_reuse",          "LLAMA_LOCALAI_KPOOL_REUSE"          }, // patches/0253
    { "localai_kv_pad",               "LLAMA_LOCALAI_KV_PAD"               }, // patches/0310
    { "localai_mtp_prompt_lite",      "LLAMA_LOCALAI_MTP_PROMPT_LITE"      }, // patches/0350
    { "localai_fast_logprobs",        "LLAMA_LOCALAI_FAST_LOGPROBS"        }, // patches/0356
    { "localai_mtp_prompt_tail",      "LLAMA_LOCALAI_MTP_PROMPT_TAIL"      }, // patches/0359
    { "localai_state_arena",          "LLAMA_LOCALAI_STATE_ARENA"          }, // patches/0365
    { "localai_mmq_few_dense",        "LLAMA_LOCALAI_MMQ_FEW_DENSE"        }, // patches/0155
    { "localai_mmq_few_short",        "LLAMA_LOCALAI_MMQ_FEW_SHORT"        }, // patches/0156
    { "localai_mtp_wide",             "LLAMA_LOCALAI_MTP_WIDE"             }, // patches/0311
    { "localai_mtp_one_stream",       "LLAMA_LOCALAI_SPEC_MULTI_STREAMS", "2" }, // draft_policy.h
    { "localai_mtp_vocab_paired",     "LLAMA_LOCALAI_SPEC_VOCAB_PAIRED"    }, // draft_vocab_policy.h
    { "localai_mtp_len_tune",         "LLAMA_LOCALAI_SPEC_LEN_TUNE"        }, // draft_policy.h
    { "localai_draft_window_price",   "LLAMA_LOCALAI_SPEC_WINDOW_PRICE"    }, // draft_policy.h
    { "localai_draft_accept_gate",    "LLAMA_LOCALAI_SPEC_ACCEPT_GATE"     }, // draft_policy.h
    { "localai_dflash_one_stream",    "LLAMA_LOCALAI_DFLASH_ONE_STREAM"    }, // draft_policy.h
    { "localai_draft_quant",          "LLAMA_LOCALAI_DRAFT_QUANT"          }, // grpc-server.cpp, draft_quant.h (no patch)
    { "localai_prompt_chunk",         "LLAMA_LOCALAI_PROMPT_CHUNK"         }, // grpc-server.cpp, prompt_chunk.h (no patch)
    { "localai_prompt_chunk_slots",   "LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS"   }, // grpc-server.cpp, prompt_chunk.h (no patch)
    { "localai_gpu_sample_temp",      "LLAMA_LOCALAI_GPU_SAMPLE_TEMP"      }, // grpc-server.cpp, backend_sampling.h (no patch)
    { "localai_gpu_sample_penalty",   "LLAMA_LOCALAI_GPU_SAMPLE_PENALTY"   }, // grpc-server.cpp, backend_sampling.h (no patch)
};

// find_patch_switch returns the switch of a model option name, or nullptr.
inline const patch_switch * find_patch_switch(const char * option) {
    if (option == nullptr) {
        return nullptr;
    }
    for (const auto & s : patch_switches) {
        if (std::strcmp(s.option, option) == 0) {
            return &s;
        }
    }
    return nullptr;
}

// patch_switch_value returns what to write to a switch's variable: "1" for
// true and `off` ("0" unless the switch says otherwise) for false, and
// nothing when the option is unset (the patch default applies) or when the
// variable is already set in the environment (the person who started the
// process wins).
inline std::optional<std::string> patch_switch_value(std::optional<bool> option, const char * env, const char * off = "0") {
    if (!option.has_value() || env != nullptr) {
        return std::nullopt;
    }
    return std::string(*option ? "1" : off);
}

} // namespace llama_grpc
