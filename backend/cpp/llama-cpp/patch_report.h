// SPDX-License-Identifier: MIT

#pragma once

// What the hardware of a load is and what each runtime switch of LocalAI's
// llama.cpp patches (patch_switches.h) does on it: the engine_defaults object
// of the LoadModel result, which LocalAI returns as
// loaded_models[].engine_defaults in GET /system and the model editor shows
// as "Automatic: on for this GPU".
//
// The CUDA and HIP patches answer for themselves: patches/0090 gives ggml-cuda
// a report function (ggml_backend_localai_patch_report) that asks each
// patch's own switch reader and GPU test. The other switches have no GPU
// test; their rule is below and in PATCHES.md:
//   0010, 0012 (CUDA)     through the CUDA report, like 0014 to 0016
//   0020 drop_page_cache  an integrated GPU (ggml device type IGPU; Linux), and
//                         weights read into memory, not mapped: the loader
//                         skips it under mmap (detail "mmap")
//   0021 fast_sample      every backend
//   0022 graph_arenas     every backend
//   0250 result_batch     every backend (server loop)
//   0251 yield_park       every backend (server loop); off unless its variable is 1, which
//                         grpc-server.cpp sets for a unified-memory load
//   0253 kpool_reuse      every backend (it acts only on a model with a pooled indexer)
//   0350 mtp_prompt_lite  every backend (an MTP draft context); off unless its variable is 1, which grpc-server.cpp
//                         sets for a load of NVIDIA GPUs that share the CPU memory, 11.0 or newer
//   0356 fast_logprobs    every backend (server, log-probabilities); off unless its variable is 1, which
//                         grpc-server.cpp sets for a load whose GPUs share the CPU memory
//   0359 mtp_prompt_tail  every backend (an MTP draft context); off unless its variable is 1 or a window of tokens
//   0310 kv_pad           every backend (pads for several decoding sequences; grpc-server.cpp sets 0 for a load
//                         that is not unified-memory)
//   0311 mtp_wide         every backend (automatic MTP drafting at one stream); off unless its variable is 1,
//                         which grpc-server.cpp sets on NVIDIA Thor for an MTP head in the model file
//   ggml-ext gdn_replay   every backend (it acts only where localai.gdn runs, in a context with a drafter)
//   draft_policy.h, draft_vocab_policy.h (mtp_one_stream, mtp_vocab_paired)
//                         every backend; off unless the variable is 1, which grpc-server.cpp sets on a GB10 or
//                         AMD shared-memory load with an MTP head in the model file (mtp_one_stream false writes 2)
//   draft_policy.h (mtp_len_tune)
//                         every backend; off unless the variable is 1, which grpc-server.cpp sets on a load
//                         whose GPUs are all NVIDIA cards with their own memory, for an MTP head in the model file
//   draft_policy.h (draft_window_price, draft_accept_gate)
//                         every backend; off unless the variable is 1, which grpc-server.cpp sets on a GPU load
//                         with an MTP head in the model file
//   draft_policy.h (dflash_one_stream)
//                         every backend; off unless the variable is 1, which grpc-server.cpp sets on a GPU load with
//                         a DFlash-family drafter by its device rule (device_rules.h, auto_dflash_one_stream)
//   draft_quant.h (draft_quant)
//                         every backend; off unless the variable is 1. grpc-server.cpp writes it when the device
//                         rule (device_rules.h, auto_draft_quant) turns it on for a load with a draft model
//   0361 prompt_lane      every backend (server loop); off unless its variable is 1. The device rule of
//                         grpc-server.cpp (device_rules.h, auto_prompt_lane) keeps it off on every load
//   0368 exact_verify     a GPU (it acts only in the CUDA backend); off unless its variable is 1. No device rule
//                         turns it on, and Maximum does not
//   0070, 0071 (Metal)    a Metal device
//   0082 moe_stream       any GPU (it acts only on a MoE model streamed from disk)
// A switch this file does not know, or a CUDA switch without the CUDA report
// (a fork without 0090), is left out: the editor then shows the plain default.
//
// Pure functions over plain inputs, so patch_report_test.cpp can test them
// without a model or a GPU.

#include "patch_switches.h"

#include <nlohmann/json.hpp>

#include <cstdint>
#include <cstdlib>
#include <functional>
#include <map>
#include <string>
#include <vector>

namespace llama_grpc {

// One device the model was loaded on, as ggml names it.
struct report_device {
    std::string name;        // ggml device name, e.g. "CUDA0", "MTL0", "Vulkan0"
    std::string backend;     // its backend registry, e.g. "CUDA", "ROCm", "Metal", "Vulkan"
    std::string description; // e.g. "NVIDIA GB10"
    bool        integrated = false; // GGML_BACKEND_DEVICE_TYPE_IGPU
};

// Where each switch got its value: "default" (nothing set), "model" (the
// model option) or "environment" (the variable was set when the backend
// started; it wins over the option).
using switch_origin = std::map<std::string, std::string>;

using env_lookup = std::function<const char *(const char *)>;

inline bool report_is_metal(const report_device & d) {
    return d.backend == "Metal" || d.backend == "MTL" || d.name.rfind("MTL", 0) == 0;
}

// The device index in the CUDA report for a ggml device name such as "CUDA1"
// or "ROCm0", or -1.
inline int report_cuda_index(const report_device & d) {
    const std::string & n = d.name;
    size_t i = n.size();
    while (i > 0 && n[i - 1] >= '0' && n[i - 1] <= '9') {
        i--;
    }
    if (i == n.size() || i == 0) {
        return -1;
    }
    const std::string prefix = n.substr(0, i);
    if (prefix != "CUDA" && prefix != "ROCm" && prefix != "HIP" && prefix != "MUSA") {
        return -1;
    }
    return std::atoi(n.c_str() + i);
}

// The order of strength when devices disagree: a patch that runs on one of the
// model's GPUs is on for the load.
inline int report_state_rank(const std::string & s) {
    if (s == "on") {
        return 2;
    }
    if (s == "off") {
        return 1;
    }
    return 0;
}

// A switch's variable turns its patch off with "0", the value the model
// option writes for false.
inline bool report_env_off(const env_lookup & env, const char * var) {
    const char * v = env ? env(var) : nullptr;
    return v != nullptr && std::string(v) == "0";
}

// A patch that is off by default runs only with "1", the value the model
// option writes for true.
inline bool report_env_on(const env_lookup & env, const char * var) {
    const char * v = env ? env(var) : nullptr;
    return v != nullptr && std::string(v) == "1";
}

// A switch that is off unless its variable asks for it (any value but "0" or
// an empty one).
inline bool report_env_asked(const env_lookup & env, const char * var) {
    const char * v = env ? env(var) : nullptr;
    return v != nullptr && *v != '\0' && std::string(v) != "0";
}

// Where a switch's patch can run. Every switch of patch_switches.h needs a
// rule here; patch_report_test checks it.
enum class report_rule { unknown, cuda, integrated_gpu, every_backend, every_backend_opt_in, metal, any_gpu, opt_in_gpu, auto_integrated_gpu };

inline report_rule report_rule_of(const std::string & option) {
    static const std::map<std::string, report_rule> rules = {
        { "localai_mmq_stream_k_order",   report_rule::cuda           }, // 0010
        { "localai_fa_ncols2",            report_rule::cuda           }, // 0012
        { "localai_pdl_stage",            report_rule::cuda           }, // 0014
        { "localai_mmq_few_start",        report_rule::cuda           }, // 0015
        { "localai_moe_group_small",      report_rule::cuda           }, // 0016
        { "localai_drop_page_cache",      report_rule::integrated_gpu }, // 0020
        { "localai_fast_sample",          report_rule::every_backend  }, // 0021
        { "localai_graph_arenas",         report_rule::every_backend  }, // 0022
        { "localai_split_gate",           report_rule::cuda           }, // 0024
        { "localai_small_k_inclusive",    report_rule::cuda           }, // 0025
        { "localai_mmvq_geom",            report_rule::cuda           }, // 0026
        { "localai_li_small_tile",        report_rule::cuda           }, // 0096
        { "localai_hc_norm",              report_rule::cuda           }, // 0097
        { "localai_rdna35_q6k_mmq",       report_rule::cuda           }, // 0040 (HIP, through the CUDA report)
        { "localai_rdna35_fa_wmma_nogqa", report_rule::cuda           }, // 0041 (HIP, through the CUDA report)
        { "localai_metal_moe_fewrow",     report_rule::metal          }, // 0070
        { "localai_metal_fa_gqa",         report_rule::metal          }, // 0071
        { "localai_moe_stream",           report_rule::any_gpu        }, // 0082 and 0083
        { "localai_moe_prefetch",         report_rule::any_gpu        }, // 0084
        { "localai_moe_cache_preload",    report_rule::any_gpu        }, // 0091
        { "localai_prompt_sweep",         report_rule::any_gpu        }, // 0344
        { "localai_mmq_fused_iq",         report_rule::cuda           }, // 0092
        { "localai_fa_q4_0_rows",        report_rule::cuda           }, // 0094
        { "localai_ngram_auto",           report_rule::every_backend  }, // 0093
        { "localai_mtp_lookup",           report_rule::every_backend  }, // 0102
        { "localai_mmq_group",            report_rule::cuda           }, // 0106
        { "localai_gdn_mma",            report_rule::cuda           }, // 0107
        { "localai_ssm_conv_prefill",    report_rule::cuda           }, // 0109, 0113
        { "localai_direct_pack",         report_rule::cuda           }, // 0114
        { "localai_expert_pf",           report_rule::cuda           }, // 0120
        { "localai_moe_groups",          report_rule::cuda           }, // 0121
        { "localai_int8_dense",          report_rule::cuda           }, // 0122
        { "localai_glue",                report_rule::cuda           }, // 0125
        { "localai_gdn_ninfer",          report_rule::cuda           }, // 0128
        { "localai_gdn_heads",           report_rule::cuda           }, // 0320
        { "localai_qkv_conv",            report_rule::cuda           }, // 0322
        { "localai_qkv_conv_replay",     report_rule::cuda           }, // 0353
        { "localai_gdn_close_split",     report_rule::cuda           }, // 0327
        { "localai_attn_glue",           report_rule::cuda           }, // 0366
        { "localai_moe_reduce_order",    report_rule::cuda           }, // 0377 (CUDA and HIP)
        { "localai_verify_ids",          report_rule::cuda           }, // 0367
        { "localai_verify_ids_taps",     report_rule::cuda           }, // 0390
        { "localai_exact_verify",        report_rule::opt_in_gpu     }, // 0368 (off unless the variable is 1; no device rule turns it on)
        { "localai_q1_mmvq",             report_rule::cuda           }, // 0333
        { "localai_prefill_fusion",      report_rule::cuda           }, // 0134
        { "localai_ext_hc_pre",          report_rule::cuda           }, // ggml-ext
        { "localai_ext_hc_gate_mma",     report_rule::cuda           }, // ggml-ext
        { "localai_ext_hc_gate_tile",    report_rule::cuda           }, // ggml-ext
        { "localai_ext_hc_post",         report_rule::cuda           }, // ggml-ext
        { "localai_ext_ffn_post",        report_rule::cuda           }, // ggml-ext
        { "localai_ext_moe_fp4",         report_rule::cuda           }, // ggml-ext
        { "localai_ext_moe_mxfp4",       report_rule::cuda           }, // ggml-ext, the MXFP4 form of localai.moe.fp4
        { "localai_ext_moe_few",         report_rule::cuda           }, // ggml-ext
        { "localai_ext_hc_few",          report_rule::cuda           }, // ggml-ext
        { "localai_ext_hc_few_pair",     report_rule::cuda           }, // ggml-ext, patch 0341
        { "localai_ext_q8_few",          report_rule::cuda           }, // ggml-ext
        { "localai_ext_hc_few_tr",       report_rule::cuda           }, // ggml-ext
        { "localai_ext_moe_down",        report_rule::cuda           }, // ggml-ext
        { "localai_ext_moe_half",        report_rule::cuda           }, // ggml-ext
        { "localai_ext_moe_tiles",       report_rule::cuda           }, // ggml-ext
        { "localai_ext_head_screen",     report_rule::cuda           }, // ggml-ext
        { "localai_ext_head_screen_rows", report_rule::cuda          }, // ggml-ext
        { "localai_ext_head_sketch",     report_rule::cuda           }, // ggml-ext
        { "localai_state_arena",         report_rule::cuda           }, // 0365
        { "localai_ext_gdn",             report_rule::cuda           }, // ggml-ext
        { "localai_ext_gdn_replay",      report_rule::every_backend  }, // ggml-ext, localai.gdn in a replay context
        { "localai_ext_gdp",             report_rule::cuda           }, // ggml-ext
        { "localai_gdn_qkv_bf16",        report_rule::cuda           }, // 0376
        { "localai_gdn_z_bf16",          report_rule::cuda           }, // 0391
        { "localai_int8_dense_tma",      report_rule::cuda           }, // 0392
        { "localai_int8_dense_early",    report_rule::cuda           }, // 0396
        { "localai_top_k_chunk",         report_rule::cuda           }, // 0397
        { "localai_ext_hc_link",         report_rule::cuda           }, // ggml-ext
        { "localai_ext_qsa_pick",        report_rule::cuda           }, // ggml-ext
        { "localai_ext_qsa_score",       report_rule::cuda           }, // ggml-ext
        { "localai_ext_qsa_kv_max",      report_rule::cuda           }, // ggml-ext
        { "localai_int8_dense_wide",     report_rule::cuda           }, // 0146
        { "localai_int8_dense_band",     report_rule::cuda           }, // 0342
        { "localai_ext_rows16",          report_rule::cuda           }, // ggml-ext
        { "localai_nvfp4_mmvq_geom",     report_rule::cuda           }, // 0149
        { "localai_mxfp4_gb10",          report_rule::cuda           }, // 0150
        { "localai_softcap_relu_sqr",    report_rule::cuda           }, // 0154
        { "localai_result_batch",        report_rule::every_backend  }, // 0250
        { "localai_yield_park",          report_rule::every_backend_opt_in }, // 0251
        { "localai_kpool_reuse",         report_rule::every_backend  }, // 0253
        { "localai_kv_pad",              report_rule::every_backend  }, // 0310
        { "localai_mtp_prompt_lite",     report_rule::every_backend_opt_in }, // 0350
        { "localai_fast_logprobs",       report_rule::every_backend_opt_in }, // 0356
        { "localai_mtp_prompt_tail",     report_rule::every_backend_opt_in }, // 0359
        { "localai_mtp_wide",            report_rule::every_backend_opt_in }, // 0311
        { "localai_mtp_one_stream",      report_rule::every_backend_opt_in }, // draft_policy.h (the variable is "1" on a GB10 or AMD shared-memory MTP load)
        { "localai_mtp_vocab_paired",    report_rule::every_backend_opt_in }, // draft_vocab_policy.h
        { "localai_mtp_len_tune",        report_rule::every_backend_opt_in }, // draft_policy.h (the variable is "1" on a discrete NVIDIA MTP load)
        { "localai_draft_window_price",  report_rule::every_backend_opt_in }, // draft_policy.h (opt-in, no Automatic rule)
        { "localai_prompt_lane",         report_rule::every_backend_opt_in }, // 0361 (off on every device class, device_rules.h)
        { "localai_draft_accept_gate",   report_rule::every_backend_opt_in }, // draft_policy.h (opt-in, no Automatic rule)
        { "localai_dflash_one_stream",   report_rule::every_backend_opt_in }, // draft_policy.h (the variable is "1" on a Thor or GB10 DFlash load)
        { "localai_draft_quant",         report_rule::every_backend_opt_in }, // grpc-server.cpp, draft_quant.h (the server writes the variable when the device rule turns it on)
        { "localai_mmq_few_dense",       report_rule::cuda           }, // 0155
        { "localai_mmq_few_short",       report_rule::cuda           }, // 0156
        { "localai_prompt_chunk",        report_rule::opt_in_gpu     }, // grpc-server.cpp, off unless asked or the moe.fp4 rule (report_mark_on)
        { "localai_prompt_chunk_slots",  report_rule::any_gpu        }, // grpc-server.cpp, prompt_chunk.h, on unless "0"
        { "localai_gpu_sample_temp",     report_rule::auto_integrated_gpu }, // grpc-server.cpp, backend_sampling.h
        { "localai_gpu_sample_penalty",  report_rule::auto_integrated_gpu }, // grpc-server.cpp, backend_sampling.h
    };
    const auto it = rules.find(option);
    return it == rules.end() ? report_rule::unknown : it->second;
}

// report_load_mapped says whether a load mode, as llama_load_mode_name names
// it, maps the model file: 1 yes, 0 no, -1 unknown. "auto" maps unless the
// loader falls back, as llama-model-loader does.
inline int report_load_mapped(const std::string & load_mode) {
    if (load_mode == "mmap" || load_mode == "mmap+mlock" || load_mode == "auto") {
        return 1;
    }
    if (load_mode == "none" || load_mode == "mlock" || load_mode == "dio") {
        return 0;
    }
    return -1;
}

// build_engine_defaults returns
//   {"devices":[{"name","backend","memory":"shared"|"separate","generation"}],
//    "switches":[{"option","state":"on"|"off"|"not_used","set_by","detail"?}]}
// cuda_report is the parsed JSON of ggml_backend_localai_patch_report, or null.
// load_mode is the memory fit's load_mode ("" when unknown).
inline nlohmann::json build_engine_defaults(const std::vector<report_device> & devices,
                                            const nlohmann::json & cuda_report,
                                            const switch_origin & origin,
                                            const env_lookup & env,
                                            const std::string & load_mode = "") {
    // The CUDA report's entry of each model device that has one.
    std::vector<const nlohmann::json *> cuda_entries;
    bool cuda_device = false;
    bool any_gpu = false, igpu = false, metal = false;

    nlohmann::json out_devices = nlohmann::json::array();
    for (const auto & d : devices) {
        const bool is_metal = report_is_metal(d);
        const int  idx      = report_cuda_index(d);
        const nlohmann::json * entry = nullptr;
        if (idx >= 0) {
            cuda_device = true;
            if (cuda_report.is_object() && cuda_report.contains("devices") && cuda_report["devices"].is_array()) {
                for (const auto & e : cuda_report["devices"]) {
                    if (e.is_object() && e.value("index", -1) == idx) {
                        entry = &e;
                        break;
                    }
                }
            }
            if (entry != nullptr) {
                cuda_entries.push_back(entry);
            }
        }
        // Apple GPUs always share the system memory.
        const bool shared = d.integrated || is_metal || (entry != nullptr && entry->value("integrated", false));
        any_gpu = true;
        // 0020 tests ggml's device type, which is GPU, not IGPU, for Metal.
        igpu    = igpu || d.integrated || (entry != nullptr && entry->value("integrated", false));
        metal   = metal || is_metal;

        std::string name = d.description;
        if (entry != nullptr && !entry->value("name", std::string()).empty()) {
            name = entry->value("name", std::string());
        }
        nlohmann::json dev = {
            { "name", name.empty() ? d.name : name },
            { "backend", d.backend },
            { "memory", shared ? "shared" : "separate" },
        };
        const std::string arch = entry != nullptr ? entry->value("arch", std::string()) : std::string();
        if (!arch.empty()) {
            dev["generation"] = arch;
        }
        out_devices.push_back(dev);
    }

    nlohmann::json out_switches = nlohmann::json::array();
    for (const auto & s : patch_switches) {
        const report_rule rule = report_rule_of(s.option);
        std::string state;
        std::string detail;
        switch (rule) {
            case report_rule::unknown:
                continue;
            case report_rule::cuda:
                if (cuda_device && cuda_entries.empty()) {
                    continue; // a CUDA device without the report: unknown
                }
                state = "not_used";
                for (const auto * e : cuda_entries) {
                    if (!e->contains("switches") || !(*e)["switches"].is_object() || !(*e)["switches"].contains(s.option)) {
                        continue;
                    }
                    const auto & sw = (*e)["switches"][s.option];
                    const std::string st = sw.value("state", std::string());
                    if (report_state_rank(st) > report_state_rank(state)) {
                        state  = st;
                        detail = sw.value("detail", std::string());
                    }
                }
                break;
            case report_rule::integrated_gpu:
#if defined(__linux__)
                if (igpu && report_load_mapped(load_mode) == 1) {
                    state  = "not_used"; // the loader drops the page cache only when it reads the file
                    detail = "mmap";
                    break;
                }
                state = !igpu ? "not_used" : report_env_off(env, s.env) ? "off" : "on";
#else
                state = "not_used"; // the patch drops the page cache with posix_fadvise, on Linux only
#endif
                break;
            case report_rule::metal:
                state = !metal ? "not_used" : report_env_off(env, s.env) ? "off" : "on";
                break;
            case report_rule::any_gpu:
                state = !any_gpu ? "not_used" : report_env_off(env, s.env) ? "off" : "on";
                break;
            case report_rule::every_backend:
                state = report_env_off(env, s.env) ? "off" : "on";
                break;
            case report_rule::every_backend_opt_in:
                state = report_env_on(env, s.env) ? "on" : "off";
                break;
            case report_rule::opt_in_gpu:
                // Off unless the variable asks for it: "1", or a chunk size.
                state = !any_gpu ? "not_used" : report_env_asked(env, s.env) ? "on" : "off";
                break;
            case report_rule::auto_integrated_gpu:
                // On a GPU that shares memory unless the variable says "0"; on a discrete GPU only when it asks for it.
                state = !any_gpu ? "not_used" : report_env_off(env, s.env) ? "off" : (igpu || report_env_asked(env, s.env)) ? "on" : "off";
                break;
        }

        const auto o = origin.find(s.option);
        nlohmann::json sw = {
            { "option", s.option },
            { "state", state },
            { "set_by", o != origin.end() ? o->second : "default" },
        };
        if (!detail.empty()) {
            sw["detail"] = detail;
        }
        out_switches.push_back(sw);
    }

    return nlohmann::json{ { "devices", out_devices }, { "switches", out_switches } };
}

// report_mark_on turns the entry of `option` in the switches list of
// build_engine_defaults to "on" with `detail`, for a switch whose rule with the
// variable unset is decided at load (the prompt chunk with the localai.moe.fp4
// node, prompt_chunk.h). An entry that is not there is left out.
inline void report_mark_on(nlohmann::json & out, const std::string & option, const std::string & detail) {
    if (!out.is_object() || !out.contains("switches") || !out["switches"].is_array()) {
        return;
    }
    for (auto & sw : out["switches"]) {
        if (sw.is_object() && sw.value("option", std::string()) == option) {
            sw["state"]  = "on";
            sw["detail"] = detail;
        }
    }
}

// prefill_budget_switch is the entry of the switches list for the prefill
// budget of a load, so the model editor can say what its default resolved
// to: "on" when a budget (adaptive or fixed) runs, "off" when prompts are read
// in whole batches. detail is "auto" for the adaptive budget or the fixed
// number of tokens. set_by is "model" when the model set prefill_budget.
inline nlohmann::json prefill_budget_switch(int32_t budget, bool set_by_model) {
    nlohmann::json sw = {
        { "option", "prefill_budget" },
        { "state", budget != 0 ? "on" : "off" },
        { "set_by", set_by_model ? "model" : "default" },
    };
    if (budget != 0) {
        sw["detail"] = budget < 0 ? std::string("auto") : std::to_string(budget);
    }
    return sw;
}

} // namespace llama_grpc
