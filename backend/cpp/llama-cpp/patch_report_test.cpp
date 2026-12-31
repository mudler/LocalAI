// SPDX-License-Identifier: MIT

#include "patch_report.h"

#include <cstdio>
#include <cstring>
#include <map>
#include <string>

static int failures = 0;

#define EXPECT(cond)                                                     \
    do {                                                                 \
        if (!(cond)) {                                                   \
            std::fprintf(stderr, "%s:%d: %s\n", __FILE__, __LINE__, #cond); \
            failures++;                                                  \
        }                                                                \
    } while (0)

using llama_grpc::build_engine_defaults;
using llama_grpc::report_device;

static llama_grpc::env_lookup env_of(const std::map<std::string, std::string> & vars) {
    return [vars](const char * name) -> const char * {
        const auto it = vars.find(name);
        return it == vars.end() ? nullptr : it->second.c_str();
    };
}

static const nlohmann::json * find_switch(const nlohmann::json & r, const char * option) {
    for (const auto & s : r["switches"]) {
        if (s["option"] == option) {
            return &s;
        }
    }
    return nullptr;
}

static std::string state_of(const nlohmann::json & r, const char * option) {
    const auto * s = find_switch(r, option);
    return s == nullptr ? "absent" : s->value("state", std::string());
}

// A CUDA report as patches/0090 writes it for one GB10.
static nlohmann::json gb10_report() {
    return nlohmann::json::parse(R"({"devices":[{"index":0,"name":"NVIDIA GB10","arch":"sm_121","integrated":true,
        "switches":{"localai_mmq_group":{"state":"on"},
        "localai_gdn_mma":{"state":"off"},
        "localai_ssm_conv_prefill":{"state":"on"},
        "localai_direct_pack":{"state":"on"},
        "localai_pdl_stage":{"state":"on"},"localai_mmq_few_start":{"state":"on"},
        "localai_moe_group_small":{"state":"on","detail":"q5_0,mxfp4"},
        "localai_mmq_stream_k_order":{"state":"on"},"localai_fa_ncols2":{"state":"off"},"localai_mmq_fused_iq":{"state":"on"},"localai_fa_q4_0_rows":{"state":"on"},"localai_li_small_tile":{"state":"on"},"localai_hc_norm":{"state":"on"},
        "localai_rdna35_q6k_mmq":{"state":"not_used"},"localai_rdna35_fa_wmma_nogqa":{"state":"not_used"}}}]})");
}

int main() {
    // Every switch has a rule, so a new switch cannot be left out by accident.
    for (const auto & s : llama_grpc::patch_switches) {
        EXPECT(llama_grpc::report_rule_of(s.option) != llama_grpc::report_rule::unknown);
    }

    // Device names to report indices.
    EXPECT(llama_grpc::report_cuda_index({"CUDA0", "CUDA", "", false}) == 0);
    EXPECT(llama_grpc::report_cuda_index({"CUDA12", "CUDA", "", false}) == 12);
    EXPECT(llama_grpc::report_cuda_index({"ROCm1", "ROCm", "", false}) == 1);
    EXPECT(llama_grpc::report_cuda_index({"Vulkan0", "Vulkan", "", false}) == -1);
    EXPECT(llama_grpc::report_cuda_index({"CUDA", "CUDA", "", false}) == -1);

    // GB10: the CUDA patches answer for themselves, the shared memory turns
    // 0020 on, the Metal patches are not used.
    {
        const auto r = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(r["devices"].size() == 1);
        EXPECT(r["devices"][0]["name"] == "NVIDIA GB10");
        EXPECT(r["devices"][0]["memory"] == "shared");
        EXPECT(r["devices"][0]["generation"] == "sm_121");
        EXPECT(r["devices"][0]["backend"] == "CUDA");
        EXPECT(state_of(r, "localai_pdl_stage") == "on");
        EXPECT(state_of(r, "localai_moe_group_small") == "on");
        EXPECT(find_switch(r, "localai_moe_group_small")->value("detail", std::string()) == "q5_0,mxfp4");
        EXPECT(state_of(r, "localai_rdna35_q6k_mmq") == "not_used");
        EXPECT(state_of(r, "localai_drop_page_cache") == "on");
        EXPECT(state_of(r, "localai_fast_sample") == "on");
        EXPECT(state_of(r, "localai_result_batch") == "on");
        EXPECT(state_of(r, "localai_yield_park") == "off"); // off by default
        EXPECT(state_of(r, "localai_kpool_reuse") == "on");
        EXPECT(state_of(r, "localai_kv_pad") == "on");
        EXPECT(state_of(r, "localai_mtp_prompt_lite") == "off"); // off by default
        EXPECT(state_of(r, "localai_fast_logprobs") == "off"); // off by default
        EXPECT(state_of(r, "localai_mtp_prompt_tail") == "off"); // off by default
        EXPECT(state_of(r, "localai_ext_gdn_replay") == "on");
        EXPECT(state_of(r, "localai_mtp_wide") == "off"); // off by default
        EXPECT(state_of(r, "localai_metal_fa_gqa") == "not_used");
        EXPECT(state_of(r, "localai_mmq_stream_k_order") == "on");
        EXPECT(state_of(r, "localai_fa_ncols2") == "off");
        EXPECT(state_of(r, "localai_moe_stream") == "on");
        EXPECT(state_of(r, "localai_moe_prefetch") == "on");
        EXPECT(state_of(r, "localai_moe_cache_preload") == "on");
        EXPECT(state_of(r, "localai_prompt_sweep") == "on");
        EXPECT(state_of(r, "localai_mmq_fused_iq") == "on");
        EXPECT(state_of(r, "localai_fa_q4_0_rows") == "on");
        EXPECT(state_of(r, "localai_ngram_auto") == "on");
        EXPECT(state_of(r, "localai_mtp_lookup") == "on");
        EXPECT(state_of(r, "localai_mmq_group") == "on");
        EXPECT(state_of(r, "localai_gdn_mma") == "off");
        EXPECT(state_of(r, "localai_ssm_conv_prefill") == "on");
        EXPECT(state_of(r, "localai_direct_pack") == "on");
        const auto off = build_engine_defaults({}, nullptr, {}, env_of({{"LLAMA_LOCALAI_MTP_LOOKUP", "0"}}));
        EXPECT(state_of(off, "localai_mtp_lookup") == "off");
        EXPECT(state_of(r, "localai_li_small_tile") == "on");
        EXPECT(state_of(r, "localai_hc_norm") == "on");
        EXPECT(find_switch(r, "localai_pdl_stage")->value("set_by", std::string()) == "default");
    }

    // The CUDA report describes device eligibility, even before a matching operation runs.
    {
        auto report = gb10_report();
        for (const char * state : {"off", "on", "not_used"}) {
            report["devices"][0]["switches"]["localai_mxfp4_gb10"]["state"] = state;
            const auto r = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, report, {}, env_of({}));
            EXPECT(state_of(r, "localai_mxfp4_gb10") == state);
        }
    }

    // 0020 under mmap: the loader skips it, whatever the switch says.
    {
        const auto mapped = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}), "mmap");
        EXPECT(state_of(mapped, "localai_drop_page_cache") == "not_used");
        EXPECT(find_switch(mapped, "localai_drop_page_cache")->value("detail", std::string()) == "mmap");
        const auto read = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}), "none");
        EXPECT(state_of(read, "localai_drop_page_cache") == "on");
        EXPECT(llama_grpc::report_load_mapped("auto") == 1);
        EXPECT(llama_grpc::report_load_mapped("dio") == 0);
        EXPECT(llama_grpc::report_load_mapped("") == -1);
    }

    // Thor: the automatic choice of 0024 and 0025 is on, and the report says so.
    {
        const auto rep = nlohmann::json::parse(R"({"devices":[{"index":0,"name":"NVIDIA Thor","arch":"sm_110","integrated":false,
            "switches":{"localai_split_gate":{"state":"on"},"localai_small_k_inclusive":{"state":"on"},"localai_mmvq_geom":{"state":"on"},"localai_li_small_tile":{"state":"on"}}}]})");
        const auto r = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA Thor", true}}, rep, {}, env_of({}));
        EXPECT(state_of(r, "localai_split_gate") == "on");
        EXPECT(state_of(r, "localai_small_k_inclusive") == "on");
        EXPECT(state_of(r, "localai_direct_pack") == "not_used");
        EXPECT(state_of(r, "localai_mmvq_geom") == "on");
        EXPECT(state_of(r, "localai_li_small_tile") == "on");
    }

    // RDNA 3.5 permits both mat-vec overrides. HIP excludes the norm fusion.
    {
        const auto rep = nlohmann::json::parse(R"({"devices":[{"index":0,"name":"AMD Radeon 8060S Graphics","arch":"gfx1151",
            "switches":{"localai_ssm_conv_prefill":{"state":"on"},"localai_moe_group_small":{"state":"on"},"localai_mmvq_geom":{"state":"on"},"localai_hc_norm":{"state":"not_used"}}}]})");
        const auto r = build_engine_defaults({{"ROCm0", "ROCm", "AMD Radeon 8060S Graphics", true}}, rep,
            {{"localai_moe_group_small", "model"}, {"localai_mmvq_geom", "model"}, {"localai_hc_norm", "model"}},
            env_of({{"LLAMA_LOCALAI_MOE_GROUP_SMALL", "1"}, {"LLAMA_LOCALAI_MMVQ_GEOM", "1"}, {"LLAMA_LOCALAI_HC_NORM", "1"}}));
        EXPECT(r["devices"][0]["generation"] == "gfx1151");
        EXPECT(state_of(r, "localai_ssm_conv_prefill") == "on");
        EXPECT(state_of(r, "localai_moe_group_small") == "on");
        EXPECT(state_of(r, "localai_mmvq_geom") == "on");
        EXPECT(state_of(r, "localai_hc_norm") == "not_used");
        EXPECT(state_of(r, "localai_direct_pack") == "not_used");
        EXPECT(find_switch(r, "localai_hc_norm")->value("set_by", std::string()) == "model");
    }

    // A discrete card: separate memory, 0020 not used.
    {
        const auto rep = nlohmann::json::parse(R"({"devices":[{"index":0,"name":"NVIDIA GeForce RTX 5090","arch":"sm_120","integrated":false,
            "switches":{"localai_pdl_stage":{"state":"on"},"localai_mmq_few_start":{"state":"not_used"},
            "localai_moe_group_small":{"state":"off"}}}]})");
        const auto r = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, rep, {}, env_of({}));
        EXPECT(r["devices"][0]["memory"] == "separate");
        EXPECT(state_of(r, "localai_mmq_few_start") == "not_used");
        EXPECT(state_of(r, "localai_moe_group_small") == "off");
        EXPECT(state_of(r, "localai_drop_page_cache") == "not_used");
        // a switch the report does not name stays not used
        EXPECT(state_of(r, "localai_rdna35_q6k_mmq") == "not_used");
    }

    // SM120 alone does not determine eligibility. Preserve the device report.
    {
        auto rep = nlohmann::json::parse(R"({"devices":[{"index":0,"name":"NVIDIA GeForce RTX 5090","arch":"sm_120","integrated":false,
            "switches":{"localai_direct_pack":{"state":"on"}}}]})");
        const std::vector<report_device> devices = {{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}};
        for (const char * state : {"on", "off", "not_used"}) {
            rep["devices"][0]["switches"]["localai_direct_pack"]["state"] = state;
            const auto r = build_engine_defaults(devices, rep, {}, env_of({}));
            EXPECT(r["devices"][0]["generation"] == "sm_120");
            EXPECT(state_of(r, "localai_direct_pack") == state);
        }
    }

    // Two GPUs: a patch on for one of them is on for the load.
    {
        const auto rep = nlohmann::json::parse(R"({"devices":[
            {"index":0,"name":"A","arch":"sm_86","integrated":false,"switches":{"localai_pdl_stage":{"state":"not_used"}}},
            {"index":1,"name":"B","arch":"sm_90","integrated":false,"switches":{"localai_pdl_stage":{"state":"on"}}}]})");
        const auto r = build_engine_defaults({{"CUDA0", "CUDA", "A", false}, {"CUDA1", "CUDA", "B", false}}, rep, {}, env_of({}));
        EXPECT(r["devices"].size() == 2);
        EXPECT(state_of(r, "localai_pdl_stage") == "on");
    }

    // A CUDA device but no report (a fork without patches/0090): the CUDA
    // switches are unknown and left out, the others still answer.
    {
        const auto r = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, nullptr, {}, env_of({}));
        EXPECT(state_of(r, "localai_pdl_stage") == "absent");
        EXPECT(state_of(r, "localai_fast_sample") == "on");
        EXPECT(r["devices"][0]["memory"] == "shared");
        EXPECT(!r["devices"][0].contains("generation"));
    }

    // The prompt chunk is off unless its variable asks for it, and not used without a GPU.
    {
        const auto off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(off, "localai_prompt_chunk") == "off");
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_PROMPT_CHUNK", "1"}}));
        EXPECT(state_of(on, "localai_prompt_chunk") == "on");
        const auto zero = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_PROMPT_CHUNK", "0"}}));
        EXPECT(state_of(zero, "localai_prompt_chunk") == "off");
        const auto cpu = build_engine_defaults({}, nullptr, {}, env_of({{"LLAMA_LOCALAI_PROMPT_CHUNK", "1"}}));
        EXPECT(state_of(cpu, "localai_prompt_chunk") == "not_used");
        // Unset, the load marks it on when the localai.moe.fp4 node will run.
        auto mark = off;
        llama_grpc::report_mark_on(mark, "localai_prompt_chunk", "moe_fp4");
        EXPECT(state_of(mark, "localai_prompt_chunk") == "on");
        EXPECT(state_of(mark, "localai_ext_moe_fp4") == state_of(off, "localai_ext_moe_fp4"));
        auto none = nlohmann::json::object();
        llama_grpc::report_mark_on(none, "localai_prompt_chunk", "moe_fp4");
        EXPECT(none.empty());
    }

    // The slots switch is on unless its variable is "0", and not used without a GPU.
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(on, "localai_prompt_chunk_slots") == "on");
        const auto zero = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS", "0"}}));
        EXPECT(state_of(zero, "localai_prompt_chunk_slots") == "off");
        const auto cpu = build_engine_defaults({}, nullptr, {}, env_of({}));
        EXPECT(state_of(cpu, "localai_prompt_chunk_slots") == "not_used");
    }

    // One stream with an MTP head: off unless the variable is "1" (the server writes it on a GB10 load, 2 goes back).
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_MULTI_STREAMS", "1"}, {"LLAMA_LOCALAI_SPEC_VOCAB_PAIRED", "1"}}));
        EXPECT(state_of(on, "localai_mtp_one_stream") == "on");
        EXPECT(state_of(on, "localai_mtp_vocab_paired") == "on");
        const auto old = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_MULTI_STREAMS", "2"}, {"LLAMA_LOCALAI_SPEC_VOCAB_PAIRED", "0"}}));
        EXPECT(state_of(old, "localai_mtp_one_stream") == "off");
        EXPECT(state_of(old, "localai_mtp_vocab_paired") == "off");
        const auto unset = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(unset, "localai_mtp_one_stream") == "off");
    }

    // The measured MTP draft length: off unless the variable is "1" (the server writes it for a discrete NVIDIA MTP load).
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_LEN_TUNE", "1"}}));
        EXPECT(state_of(on, "localai_mtp_len_tune") == "on");
        const auto off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_LEN_TUNE", "0"}}));
        EXPECT(state_of(off, "localai_mtp_len_tune") == "off");
        const auto unset = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(unset, "localai_mtp_len_tune") == "off");
    }

    // The window price of the draft length: off unless the variable is "1" (the server writes it for a GPU MTP load).
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_WINDOW_PRICE", "1"}}));
        EXPECT(state_of(on, "localai_draft_window_price") == "on");
        const auto off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_WINDOW_PRICE", "0"}}));
        EXPECT(state_of(off, "localai_draft_window_price") == "off");
        const auto unset = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(unset, "localai_draft_window_price") == "off");
    }

    // The prompt lane: off unless the variable is "1", on every backend; no device turns it on.
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_PROMPT_LANE", "1"}}));
        EXPECT(state_of(on, "localai_prompt_lane") == "on");
        const auto off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_PROMPT_LANE", "0"}}));
        EXPECT(state_of(off, "localai_prompt_lane") == "off");
        const auto shared = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(shared, "localai_prompt_lane") == "off");
        const auto own = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(own, "localai_prompt_lane") == "off");
        const auto cpu = build_engine_defaults({}, nullptr, {}, env_of({{"LLAMA_LOCALAI_PROMPT_LANE", "1"}}));
        EXPECT(state_of(cpu, "localai_prompt_lane") == "on");
    }

    // One stream with a DFlash-family drafter: off unless the variable is "1" (the server writes it by the device rule).
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_DFLASH_ONE_STREAM", "1"}}));
        EXPECT(state_of(on, "localai_dflash_one_stream") == "on");
        const auto zero = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_DFLASH_ONE_STREAM", "0"}}));
        EXPECT(state_of(zero, "localai_dflash_one_stream") == "off");
        const auto unset = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(unset, "localai_dflash_one_stream") == "off");
    }

    // A quantized copy of a full-precision drafter: the report shows the variable only ("1" on, "0" and unset off).
    // The server reads the variable and the device rule (auto_draft_quant) itself and does not write the variable back.
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_DRAFT_QUANT", "1"}}));
        EXPECT(state_of(on, "localai_draft_quant") == "on");
        const auto zero = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_DRAFT_QUANT", "0"}}));
        EXPECT(state_of(zero, "localai_draft_quant") == "off");
        const auto unset = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(unset, "localai_draft_quant") == "off");
    }

    // The acceptance gate of the draft length: off unless the variable is "1"; no Automatic rule on any device.
    {
        const auto on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_ACCEPT_GATE", "1"}}));
        EXPECT(state_of(on, "localai_draft_accept_gate") == "on");
        const auto off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_SPEC_ACCEPT_GATE", "0"}}));
        EXPECT(state_of(off, "localai_draft_accept_gate") == "off");
        const auto unset = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(unset, "localai_draft_accept_gate") == "off");
    }

    // Temperature sampling on the backend: on where the memory is shared, on elsewhere only when asked, off with "0".
    {
        const auto gb10 = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({}));
        EXPECT(state_of(gb10, "localai_gpu_sample_temp") == "on");
        const auto gb10_off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_GPU_SAMPLE_TEMP", "0"}}));
        EXPECT(state_of(gb10_off, "localai_gpu_sample_temp") == "off");
        const auto card = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, nullptr, {}, env_of({}));
        EXPECT(state_of(card, "localai_gpu_sample_temp") == "off");
        const auto card_on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, nullptr, {}, env_of({{"LLAMA_LOCALAI_GPU_SAMPLE_TEMP", "1"}}));
        EXPECT(state_of(card_on, "localai_gpu_sample_temp") == "on");
        const auto cpu = build_engine_defaults({}, nullptr, {}, env_of({}));
        EXPECT(state_of(cpu, "localai_gpu_sample_temp") == "not_used");
        // Penalties on the backend: the same rule.
        EXPECT(state_of(gb10, "localai_gpu_sample_penalty") == "on");
        const auto pen_off = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GB10", true}}, gb10_report(), {}, env_of({{"LLAMA_LOCALAI_GPU_SAMPLE_PENALTY", "0"}}));
        EXPECT(state_of(pen_off, "localai_gpu_sample_penalty") == "off");
        EXPECT(state_of(card, "localai_gpu_sample_penalty") == "off");
        const auto pen_on = build_engine_defaults({{"CUDA0", "CUDA", "NVIDIA GeForce RTX 5090", false}}, nullptr, {}, env_of({{"LLAMA_LOCALAI_GPU_SAMPLE_PENALTY", "1"}}));
        EXPECT(state_of(pen_on, "localai_gpu_sample_penalty") == "on");
        EXPECT(state_of(cpu, "localai_gpu_sample_penalty") == "not_used");
    }

    // Metal: shared memory, the Metal patches on, the CUDA ones not used.
    {
        const auto r = build_engine_defaults({{"MTL0", "Metal", "Apple M4 Max", false}}, nullptr, {}, env_of({}));
        EXPECT(r["devices"][0]["memory"] == "shared");
        EXPECT(state_of(r, "localai_metal_moe_fewrow") == "on");
        EXPECT(state_of(r, "localai_pdl_stage") == "not_used");
        // ggml calls a Metal device GPU, not IGPU, so 0020 does not run there
        EXPECT(state_of(r, "localai_drop_page_cache") == "not_used");
    }

    // CPU only: no devices, only the backend-wide patches run.
    {
        const auto r = build_engine_defaults({}, nullptr, {}, env_of({}));
        EXPECT(r["devices"].empty());
        EXPECT(state_of(r, "localai_fast_sample") == "on");
        EXPECT(state_of(r, "localai_graph_arenas") == "on");
        EXPECT(state_of(r, "localai_ngram_auto") == "on");
        EXPECT(state_of(r, "localai_pdl_stage") == "not_used");
        EXPECT(state_of(r, "localai_moe_stream") == "not_used");
        EXPECT(state_of(r, "localai_moe_prefetch") == "not_used");
        EXPECT(state_of(r, "localai_moe_cache_preload") == "not_used");
        EXPECT(state_of(r, "localai_prompt_sweep") == "not_used");
        EXPECT(state_of(r, "localai_drop_page_cache") == "not_used");
    }

    // Switched off by the model option or the environment, and who set it.
    {
        const llama_grpc::switch_origin origin = {
            {"localai_fast_sample", "model"}, {"localai_metal_fa_gqa", "environment"}, {"localai_yield_park", "model"},
            {"localai_result_batch", "model"},
        };
        const auto r = build_engine_defaults({{"MTL0", "Metal", "Apple M4", false}}, nullptr, origin,
            env_of({{"LLAMA_LOCALAI_FAST_SAMPLE", "0"}, {"LLAMA_LOCALAI_METAL_FA_GQA", "0"}, {"LLAMA_LOCALAI_GRAPH_ARENAS", "1"},
                    {"LLAMA_LOCALAI_YIELD_PARK", "1"}, {"LLAMA_LOCALAI_RESULT_BATCH", "0"}}));
        EXPECT(state_of(r, "localai_yield_park") == "on"); // turned on by the model
        EXPECT(find_switch(r, "localai_yield_park")->value("set_by", std::string()) == "model");
        EXPECT(state_of(r, "localai_result_batch") == "off");
        EXPECT(state_of(r, "localai_kpool_reuse") == "on");
        EXPECT(state_of(r, "localai_mtp_prompt_lite") == "off");
        EXPECT(state_of(r, "localai_mtp_prompt_tail") == "off");
        EXPECT(state_of(r, "localai_ext_gdn_replay") == "on");
        EXPECT(state_of(r, "localai_fast_sample") == "off");
        EXPECT(find_switch(r, "localai_fast_sample")->value("set_by", std::string()) == "model");
        EXPECT(state_of(r, "localai_metal_fa_gqa") == "off");
        EXPECT(find_switch(r, "localai_metal_fa_gqa")->value("set_by", std::string()) == "environment");
        EXPECT(state_of(r, "localai_graph_arenas") == "on");
    }

    // The prefill budget entry: what the default resolved to, and who set it.
    {
        const auto off = llama_grpc::prefill_budget_switch(0, false);
        EXPECT(off.value("option", std::string()) == "prefill_budget");
        EXPECT(off.value("state", std::string()) == "off");
        EXPECT(off.value("set_by", std::string()) == "default");
        EXPECT(!off.contains("detail"));
        const auto adaptive = llama_grpc::prefill_budget_switch(-1, false);
        EXPECT(adaptive.value("state", std::string()) == "on");
        EXPECT(adaptive.value("detail", std::string()) == "auto");
        const auto fixed = llama_grpc::prefill_budget_switch(512, true);
        EXPECT(fixed.value("state", std::string()) == "on");
        EXPECT(fixed.value("set_by", std::string()) == "model");
        EXPECT(fixed.value("detail", std::string()) == "512");
    }

    if (failures > 0) {
        std::fprintf(stderr, "%d failure(s)\n", failures);
        return 1;
    }
    std::printf("patch_report_test: OK\n");
    return 0;
}
