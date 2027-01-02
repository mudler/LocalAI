// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The table of device classes for device_rules.h: for each class, the Automatic state of each switch before the
// rules became generic (a literal copy of the old device tests) and after (the rule). A difference without a reason
// in `changes` fails, and so does a reason for a difference that is not there. Run it after any change of a rule.

#include "device_rules.h"

#include <cstdio>
#include <cstring>
#include <functional>
#include <map>
#include <string>
#include <utility>
#include <vector>

using namespace localai_dev;

namespace {

struct device_class {
    const char *       name;
    std::vector<props> gpus; // the GPU devices of a load of this class; empty for a CPU load
};

props nvidia(const int cc, const bool shares, const int sms, const size_t l2_mib, const bool fp4) {
    props p;
    p.v                 = vendor::nvidia;
    p.cc                = cc;
    p.shares_cpu_memory = shares;
    p.sm_count          = sms;
    p.l2_bytes          = l2_mib << 20;
    p.warp_size         = 32;
    p.int8_mma          = cc >= 800;
    p.fp4_mma           = fp4;
    return p;
}

props amd(const int gfx, const bool shares, const int cus) {
    props p;
    p.v                 = vendor::amd;
    p.cc                = gfx;
    p.shares_cpu_memory = shares;
    p.sm_count          = cus;
    p.warp_size         = 32;
    return p;
}

// Metal reports its device as GGML_BACKEND_DEVICE_TYPE_GPU (ggml-metal.cpp), so the load rules see it as discrete.
props apple() {
    props p;
    p.v                 = vendor::other;
    p.shares_cpu_memory = false;
    return p;
}

// The Maximum rows that follow an Automatic rule that admits Jetson Thor only (device_rules.h: auto_mmvq_geom, auto_moe_groups).
bool thor_only_row(const std::string & option) {
    return option == "localai_mmvq_geom" || option == "localai_moe_groups";
}

// the Maximum rows that leave Jetson Thor out on purpose: 0391 and 0396 made MTP on structured prompts slower there (see changes())
bool thor_off_row(const std::string & option) {
    return option == "localai_gdn_z_bf16" || option == "localai_int8_dense_early";
}

const std::vector<device_class> & classes() {
    static const std::vector<device_class> c = {
        { "GB10 (DGX Spark, cc 12.1, integrated)",           { nvidia(1210, true, 48, 24, true) } },
        { "Jetson Thor (cc 11.0, integrated)",                { nvidia(1100, true, 20, 32, false) } },
        { "Jetson AGX Orin (cc 8.7, integrated)",             { nvidia(870, true, 16, 4, false) } },
        { "A100 (cc 8.0)",                                    { nvidia(800, false, 108, 40, false) } },
        { "H100 (cc 9.0)",                                    { nvidia(900, false, 132, 50, false) } },
        { "RTX 4090 (cc 8.9)",                                { nvidia(890, false, 128, 72, false) } },
        { "RTX 5090 (cc 12.0, 170 SMs)",                      { nvidia(1200, false, 170, 96, true) } },
        { "RTX PRO 6000 (cc 12.0, 188 SMs)",                  { nvidia(1200, false, 188, 128, true) } },
        { "Strix Halo (gfx1151, integrated)",                 { amd(0x1151, true, 40) } },
        { "RX 7900 XTX (gfx1100)",                            { amd(0x1100, false, 96) } },
        { "CPU only",                                         {} },
        { "Apple (Metal)",                                    { apple() } },
        { "integrated + discrete NVIDIA in one load",         { nvidia(1100, true, 20, 32, false), nvidia(1200, false, 170, 96, true) } },
        // not a device that exists today: shows what the generic rule does for the next integrated NVIDIA part
        { "integrated NVIDIA cc 13.0 (hypothetical)",         { nvidia(1300, true, 64, 32, true) } },
        { "discrete NVIDIA cc 11.0 (hypothetical)",           { nvidia(1100, false, 100, 64, false) } },
        { "discrete NVIDIA cc 12.1 (hypothetical)",           { nvidia(1210, false, 100, 64, true) } },
    };
    return c;
}

// ---- the device tests as they were in the patches before device_rules.h (literal copies, do not change)

bool old_thor(const props & d) { // `info.cc == 1100 && info.type == GGML_BACKEND_DEVICE_TYPE_IGPU`
    return d.v == vendor::nvidia && d.cc == 1100 && d.shares_cpu_memory;
}
bool old_gb10(const props & d) { // `info.cc == GGML_CUDA_CC_GB10`
    return d.v == vendor::nvidia && d.cc == 1210;
}
bool old_thor_or_gb10(const props & d) {
    return old_thor(d) || old_gb10(d);
}
// grpc-server.cpp localai_gpu_unified_memory(): every GPU is sm_121 (the patch report), or no discrete GPU and at least
// one integrated GPU
bool old_unified_load(const std::vector<props> & gpus) {
    bool all_gb10 = !gpus.empty();
    for (const props & d : gpus) {
        all_gb10 = all_gb10 && old_gb10(d);
    }
    if (all_gb10) {
        return true;
    }
    bool igpu = false;
    for (const props & d : gpus) {
        if (!d.shares_cpu_memory) {
            return false;
        }
        igpu = true;
    }
    return igpu;
}

// A rule of one device asks the first GPU of the load (the CUDA tests run per device; every class above but the mixed
// one has a single GPU). A CUDA rule does not run on a CPU load.
using dev_rule  = std::function<bool(const props &)>;
using load_rule = std::function<bool(const std::vector<props> &)>;

struct rule {
    std::string  option;
    load_rule    before;
    load_rule    after;
};

load_rule per_device(dev_rule r) {
    return [r](const std::vector<props> & gpus) {
        return !gpus.empty() && r(gpus.front());
    };
}

const std::vector<rule> & rules() {
    static std::vector<rule> r = {
        { "localai_li_small_tile",     per_device(old_thor_or_gb10), per_device(auto_li_small_tile) },
        { "localai_hc_norm",           per_device([](const props & d) { return old_thor_or_gb10(d) || amd_rdna3_5(d); }), per_device(auto_hc_norm) },
        { "localai_gdn_heads",         per_device(old_thor_or_gb10), per_device(auto_gdn_heads) },
        { "localai_qkv_conv",          per_device(old_thor_or_gb10), per_device(auto_qkv_conv) },
        { "localai_gdn_close_split",   per_device(old_thor_or_gb10), per_device(auto_gdn_close_split) },
        { "localai_prefill_fusion",    per_device([](const props & d) { return d.v == vendor::nvidia && (d.cc == 1210 || d.cc == 1100); }), per_device(auto_prefill_fusion) },
        { "localai_softcap_relu_sqr",  per_device(old_thor_or_gb10), per_device(auto_softcap_relu_sqr) },
        { "localai_ext_hc_pre",        per_device(old_thor_or_gb10), per_device(auto_ext_hc_pre) },
        { "localai_ext_hc_gate_tile",  per_device(old_thor_or_gb10), per_device(auto_ext_hc_gate_tile) },
        { "localai_ext_ffn_post",      per_device(old_thor_or_gb10), per_device(auto_ext_ffn_post) },
        { "localai_ext_hc_few",        per_device(old_thor_or_gb10), per_device(auto_ext_hc_few) },
        { "localai_ext_gdn",           per_device(old_thor_or_gb10), per_device(auto_ext_gdn) },
        { "localai_ext_gdp",           per_device(old_thor_or_gb10), per_device(auto_ext_gdp) },
        { "localai_ext_qsa_pick",      per_device(old_thor_or_gb10), per_device(auto_ext_qsa_pick) },
        { "localai_ext_qsa_score",     per_device(old_thor_or_gb10), per_device(auto_ext_qsa_score) },
        { "localai_ext_qsa_kv_max",    per_device(old_thor_or_gb10), per_device(auto_ext_qsa_kv_max) },
        { "localai_ext_moe_down",      per_device(old_thor_or_gb10), per_device(auto_ext_moe_down) },
        { "localai_ext_q8_few",       per_device(old_thor_or_gb10), per_device(auto_ext_q8_few) },
        { "localai_ext_hc_few_tr",    per_device(old_thor_or_gb10), per_device(auto_ext_hc_few_tr) },
        { "localai_ext_moe_half",     per_device(old_thor_or_gb10), per_device(auto_ext_moe_half) },
        // GB10 before, and Jetson Thor since its measurement with localai_ext_hc_few_tr on (PATCHES.md)
        { "localai_ext_hc_few_pair",  per_device([](const props & d) { return old_gb10(d) || old_thor(d); }), per_device(auto_ext_hc_few_pair) },
        { "localai_ext_moe_tiles",    per_device(old_gb10), per_device(auto_ext_moe_tiles) },
        { "localai_ext_rows16",        per_device(old_thor_or_gb10), per_device(auto_ext_rows16) },
        // new with its rule: the state measured on GB10 is the first state of the table (the memory rule of the node then
        // decides at load time; discrete cards are outside the rule)
        { "localai_ext_moe_mxfp4",     per_device(auto_ext_moe_mxfp4), per_device(auto_ext_moe_mxfp4) },
        { "localai_ext_hc_link",       per_device(old_thor_or_gb10), per_device(auto_ext_hc_link) },
        { "localai_yield_park",        old_unified_load, auto_yield_park },
        { "localai_gpu_sample_temp",   old_unified_load, auto_gpu_sample_temp },
        { "localai_gpu_sample_penalty", old_unified_load, auto_gpu_sample_penalty },
        { "localai_mtp_len_tune",      [](const std::vector<props> &) { return false; }, auto_mtp_len_tune },
        // the GB10 rule of grpc-server.cpp (a GB10 load), and the same fixed drafts for an AMD APU
        { "localai_mtp_one_stream",    per_device(old_gb10), [](const std::vector<props> & g) { return per_device(old_gb10)(g) || auto_mtp_shared_fixed(g); } },
        { "localai_mtp_vocab_paired",  per_device(old_gb10), [](const std::vector<props> & g) { return per_device(old_gb10)(g) || auto_mtp_shared_fixed(g); } },
        // new with its rule: off on every class (a choice, not a default; see device_rules.h)
        { "localai_prompt_lane",       [](const std::vector<props> &) { return false; }, auto_prompt_lane },
        // new with its rule: the state measured on GB10 and Jetson Thor is the first state of the table
        { "localai_mtp_prompt_lite",   [](const std::vector<props> & g) { // the rule before the AMD part: every GPU an NVIDIA GPU with shared memory, 11.0 or newer
            bool all = !g.empty();
            for (const props & d : g) { all = all && nvidia_unified_at_least(d, 1100); }
            return all; }, auto_mtp_prompt_lite },
        // new with its rule: the state measured on GB10 and Jetson Thor is the first state of the table
        { "localai_dflash_one_stream", auto_dflash_one_stream, auto_dflash_one_stream },
        { "localai_draft_quant", auto_draft_quant, auto_draft_quant },
        { "localai_fast_logprobs",     auto_fast_logprobs, auto_fast_logprobs },
        // new with its rule: the state measured on Jetson Thor (and GB10 by the same rule) is the first state of the table
        { "localai_ext_head_screen",   per_device(auto_ext_head_screen), per_device(auto_ext_head_screen) },
        // new with its rule: the state measured on Jetson Thor and GB10 is the first state of the table
        { "localai_ext_head_screen_rows", per_device(auto_ext_head_screen_rows), per_device(auto_ext_head_screen_rows) },
        // the Automatic rules of 0026 and 0121 (`cc == 1100 && integrated` in the patches), now written once here
        { "localai_mmvq_geom",         per_device(old_thor), per_device(auto_mmvq_geom) },
        { "localai_moe_groups",        per_device(old_thor), per_device(auto_moe_groups) },
        // new with its rule: the state measured on Jetson Thor (and GB10 by the same rule) is the first state of the table
        { "localai_state_arena",       per_device(auto_state_arena), per_device(auto_state_arena) },
        // Thor and GB10 (cc 11.0 and 12.1, shared memory), off on discrete cards: written apart here from the rule
        { "localai_attn_glue",         per_device(old_thor_or_gb10), per_device(auto_attn_glue) },
        // 0347 ran only on GB10 (`cc == GGML_CUDA_CC_GB10`); 0397 makes it a switch with the rule "NVIDIA, shares the CPU
        // memory, cc >= 12.0"
        { "localai_top_k_chunk",       per_device(old_gb10), per_device(auto_top_k_chunk) },
        // new with its rule (the one-slot chunk): the state measured on GB10 and Jetson Thor is the first state of the table
        { "localai_prompt_chunk_one_slot", auto_prompt_chunk_one_slot, auto_prompt_chunk_one_slot },
        // Thor and GB10 (cc 11.0 and 12.1, shared memory), off on discrete cards: written apart here from the rule
        { "localai_verify_ids",        per_device(old_thor_or_gb10), per_device(auto_verify_ids) },
        // Thor and GB10 (cc 11.0 and 12.1, shared memory), off on discrete cards: the class of 0367
        { "localai_verify_ids_taps",   per_device(old_thor_or_gb10), per_device(auto_verify_ids_taps) },
        // new with its rule: the state measured on GB10 and Jetson Thor is the first state of the table
        { "localai_int8_dense_tma",    per_device(auto_int8_dense_tma), per_device(auto_int8_dense_tma) },
        // new with its rule: AMD RDNA3.5 that shares the CPU memory, measured on Strix Halo; every NVIDIA class stays off
        { "localai_moe_reduce_order",  per_device(auto_moe_reduce_order), per_device(auto_moe_reduce_order) },
    };
    static bool filled = false;
    if (!filled) {
        filled = true;
        // The Maximum level (max:<switch>): before, it wrote the switch true for every load; now max_rules() decides.
        for (const max_rule & m : max_rules()) {
            r.push_back({ std::string("max:") + m.option, [](const std::vector<props> & gpus) { return !gpus.empty(); },
                [m](const std::vector<props> & gpus) { return max_admits(m, gpus); } });
        }
    }
    return r;
}

// The differences between before and after, each with its reason: (option, class) -> why. Only classes that do not
// exist today, or that have a measurement in PATCHES.md, may be here.
const std::map<std::pair<std::string, std::string>, std::string> & changes() {
    // the old load test also took a load of sm_121 GPUs without the integrated type; GB10 reports integrated=1
    // (cudaDeviceProp) like Thor, so the memory type alone gives the same answer on it. No discrete 12.1 card exists.
    static const char * no_arch = "memory type only: GB10 reports a GPU that shares the CPU memory, no discrete 12.1 card exists";
    static std::map<std::pair<std::string, std::string>, std::string> c = {
        { { "localai_yield_park",      "discrete NVIDIA cc 12.1 (hypothetical)" }, no_arch },
        { { "localai_gpu_sample_temp", "discrete NVIDIA cc 12.1 (hypothetical)" }, no_arch },
        { { "localai_gpu_sample_penalty", "discrete NVIDIA cc 12.1 (hypothetical)" }, no_arch },
    };
    static bool filled = false;
    if (!filled) {
        filled = true;
        // the per-device rules became "NVIDIA, shares the CPU memory, cc >= 11.0": the same devices that exist today,
        // and these classes that do not exist yet
        const char * later = "integrated NVIDIA at or above the measured 11.0: the generic rule admits it (no such device yet)";
        const char * disc  = "a discrete card is outside the rule; no discrete card of this compute capability exists";
        for (const char * o : { "localai_li_small_tile", "localai_hc_norm", "localai_gdn_heads", "localai_qkv_conv",
                                "localai_gdn_close_split", "localai_prefill_fusion", "localai_softcap_relu_sqr",
                                "localai_ext_hc_pre", "localai_ext_hc_gate_tile", "localai_ext_ffn_post", "localai_ext_hc_few", "localai_ext_gdn", "localai_ext_gdp",
                                "localai_ext_rows16", "localai_ext_hc_link",
                                "localai_ext_qsa_pick", "localai_ext_qsa_score", "localai_ext_qsa_kv_max",
                                "localai_ext_q8_few", "localai_ext_hc_few_tr", "localai_ext_moe_down", "localai_ext_moe_half", "localai_attn_glue", "localai_verify_ids",
                                "localai_verify_ids_taps" }) {
            c[{ o, "integrated NVIDIA cc 13.0 (hypothetical)" }] = later;
            c[{ o, "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        }
        c[{ "localai_prefill_fusion", "discrete NVIDIA cc 11.0 (hypothetical)" }] = disc;
        // localai_ext_moe_tiles is new: "NVIDIA, shares the CPU memory, cc >= 12.0", measured on GB10
        c[{ "localai_ext_moe_tiles", "integrated NVIDIA cc 13.0 (hypothetical)" }] = "integrated NVIDIA at or above the measured 12.0: the generic rule admits it (no such device yet)";
        c[{ "localai_ext_moe_tiles", "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        // localai_top_k_chunk (0397): "NVIDIA, shares the CPU memory, cc >= 12.0" in place of the card test of GB10 (0347)
        c[{ "localai_top_k_chunk", "integrated NVIDIA cc 13.0 (hypothetical)" }] = "integrated NVIDIA at or above the measured 12.0: the generic rule admits it (no such device yet)";
        c[{ "localai_top_k_chunk", "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        // localai_ext_hc_few_pair: "NVIDIA, shares the CPU memory, cc >= 11.0" in place of the card test of GB10
        c[{ "localai_ext_hc_few_pair", "integrated NVIDIA cc 13.0 (hypothetical)" }] = later;
        c[{ "localai_ext_hc_few_pair", "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        // the bit-identical switches whose op tests pass on Jetson AGX Orin: floor 8.0 with shared memory
        // the measured draft length is new: on for a discrete NVIDIA card, where fixed 3 and fixed 4 beat automatic mode
        // and stock llama.cpp by 4% to 16% (RTX 5090, Qwen4-35B-A3B NVFP4 MTP, 3 rounds). A GPU with its own memory of
        // another vendor (a discrete AMD card) stays off: it was not measured.
        for (const device_class & dc : classes()) {
            if (!dc.gpus.empty() && auto_mtp_len_tune(dc.gpus)) {
                c[{ "localai_mtp_len_tune", dc.name }] = "discrete NVIDIA card: the draft length is measured on the machine (RTX 5090, MTP, 3 rounds)";
            }
        }
        // the fixed one-stream drafts and the paired vocabulary guard of the GB10, for a GPU of the same property
        // (shares the CPU memory, not NVIDIA): a Strix Halo
        for (const char * o : { "localai_mtp_one_stream", "localai_mtp_vocab_paired", "localai_mtp_prompt_lite" }) {
            c[{ o, "Strix Halo (gfx1151, integrated)" }] =
                std::strcmp(o, "localai_mtp_prompt_lite") == 0
                    ? "AMD APU (shares the CPU memory): the first token is 1% to 2% shorter, same output (Strix Halo, Qwen4-35B-A3B IQ2_XS, PATCHES.md)"
                    : "AMD APU: the fixed drafts of 3 and the paired guard replace automatic mode, which decoded below stock llama.cpp (Strix Halo, Qwen4-35B-A3B IQ2_XS, PATCHES.md)";
        }
        const char * orin = "bit-identical, checked on Orin by op tests, no end-to-end speed measurement";
        for (const char * o : { "localai_qkv_conv", "localai_prefill_fusion", "localai_softcap_relu_sqr", "localai_ext_hc_pre",
                                "localai_ext_hc_gate_tile", "localai_ext_ffn_post", "localai_ext_hc_few" }) {
            c[{ o, "Jetson AGX Orin (cc 8.7, integrated)" }] = orin;
        }
        // The Maximum level turns a switch on only where its Maximum effect was measured (Jetson Thor and GB10, and a
        // later integrated NVIDIA part at or above 11.0 by the same rule). Everywhere else it leaves the switch to
        // Automatic. On the RTX 5090 Maximum with MTP was 17% slower than stock MTP and int8_dense moved the output
        // past the accepted KL.
        const char * unmeasured = "no Maximum measurement on this class: Maximum leaves the switch to Automatic";
        // mmvq_geom and moe_groups follow their Automatic rule (Jetson Thor only): on GB10 mmvq_geom costs 2% to 4% of
        // plain decode and moe_groups is within noise, so Maximum no longer turns them on there.
        const char * gb10_off   = "GB10: mmvq_geom loses 2% to 4% of plain decode, moe_groups is within noise: Maximum follows the Automatic rule (Thor only)";
        const char * thor_only  = "the Automatic rule of the switch is Jetson Thor (compute capability 11.0, shared memory) only";
        const char * rtx5090    = "RTX 5090, 3 rounds: Maximum with MTP 17% below stock MTP (mmvq_geom + int8_dense_wide), int8_dense and gdn_ninfer past the KL floor, the rest one round only";
        for (const max_rule & m : max_rules()) {
            const std::string o = std::string("max:") + m.option;
            for (const device_class & dc : classes()) {
                const bool gb10   = std::strncmp(dc.name, "GB10", 4) == 0;
                const bool thor   = std::strncmp(dc.name, "Jetson Thor", 11) == 0;
                const bool future = std::strncmp(dc.name, "integrated NVIDIA cc 13.0", 25) == 0;
                // admitted: the measured devices and a later integrated NVIDIA part (Jetson Thor only for the two rows
                // that follow their Automatic rule); a CPU load gets nothing either way (Maximum wrote the switch
                // before, but no CUDA switch acts there)
                if (thor && thor_off_row(m.option)) {
                    c[{ o, dc.name }] = m.option == std::string("localai_int8_dense_early")
                        ? "Jetson Thor: MTP on the structured prompts was 5% to 11% slower with 0396 (2 boots per arm, outside the spread of the repeated rounds): Maximum leaves it off"
                        : "Jetson Thor: MTP on the structured prompts was 5.3% slower with 0391 (4 boots, beyond the boot spread in both pairs): Maximum leaves it off";
                    continue;
                }
                if (dc.gpus.empty() || thor || (!thor_only_row(m.option) && (gb10 || future))) {
                    continue;
                }
                // the head sketch was measured on Strix Halo as well: Maximum admits it there, as it did before the rules
                if (std::string(m.option) == "localai_ext_head_sketch" && std::strncmp(dc.name, "Strix Halo", 10) == 0) {
                    continue;
                }
                c[{ o, dc.name }] = std::strncmp(dc.name, "RTX 5090", 8) == 0 ? rtx5090
                                  : !thor_only_row(m.option) ? unmeasured
                                  : gb10 ? gb10_off
                                  : future ? thor_only : unmeasured;
            }
        }
    }
    return c;
}


// ---- the order of the Maximum level and the patch report
//
// A fake of the CUDA backend as the patches build it: the device report lists the devices and runs no switch reader;
// the patch report (0090) builds its text once, at its first call, and every reader of a switch caches its
// variable at its first call (a `static const` in the patch). apply_maximum must find the devices without the
// patch report, or a variable that it writes after the first call is missing from the report and from the readers.
struct fake_cuda {
    std::map<std::string, std::string> env;      // the process environment
    bool                               built = false;
    std::map<std::string, bool>        report;   // option -> state, fixed at the first patch_report() call
    std::vector<props>                 devices;
    int                                device_report_calls = 0;
    int                                patch_report_calls  = 0;

    bool env_on(const std::string & option) const { // localai_ext_moe_fp4: off unless the variable asks (Automatic is off)
        const auto it = env.find(option);
        return it != env.end() && it->second == "1";
    }
    const std::vector<props> & device_report() { // no switch reader runs here
        device_report_calls++;
        return devices;
    }
    const std::vector<props> & patch_report() { // the old source of the devices: it builds the whole report
        patch_report_calls++;
        if (!built) {
            built = true;
            for (const max_rule & m : max_rules()) {
                report[m.option] = env_on(m.option);
            }
        }
        return devices;
    }
};

int test_maximum_order() {
    int failures = 0;
    const auto skip_none = [](const max_rule &) { return false; };
    const std::vector<props> gb10 = { nvidia(1210, true, 48, 24, true) };
    const std::vector<props> thor = { nvidia(1100, true, 20, 32, false) };
    const std::vector<props> disc = { nvidia(1200, false, 170, 96, true) };
    const auto state = [](fake_cuda & f, const char * option) { // what the report prints after the load
        f.patch_report();
        return f.report[option];
    };
    // The way grpc-server.cpp does it: devices from the device report, then the variables, then the patch report.
    for (const auto & c : { std::make_pair("GB10", gb10), std::make_pair("Jetson Thor", thor), std::make_pair("discrete", disc) }) {
        for (const speed_row row : { speed_row::prompts, speed_row::replies }) {
            fake_cuda f;
            f.devices = c.second;
            int turned = apply_maximum(row, [&]() -> const std::vector<props> & { return f.device_report(); }, skip_none,
                [&](const max_rule & m) { f.env[m.option] = "1"; });
            if (f.patch_report_calls != 0) {
                std::fprintf(stderr, "FAIL: Maximum built the patch report before it set the variables (%s)\n", c.first);
                failures++;
            }
            int on = 0;
            for (const max_rule & m : max_rules()) {
                if (m.row != row) {
                    continue;
                }
                const bool admitted = max_admits(m, c.second);
                if (state(f, m.option) != admitted) {
                    std::fprintf(stderr, "FAIL: the report prints %s %s on %s, Maximum %s it\n", m.option,
                        state(f, m.option) ? "on" : "off", c.first, admitted ? "turned on" : "left off");
                    failures++;
                }
                on += admitted ? 1 : 0;
            }
            if (turned != on) {
                std::fprintf(stderr, "FAIL: apply_maximum turned on %d steps, the rules admit %d (%s)\n", turned, on, c.first);
                failures++;
            }
        }
    }
    // The old order, to show the test sees the bug: the devices came from the patch report, which was built before
    // the first variable was written, so the step that Maximum turned on shows as off.
    {
        fake_cuda f;
        f.devices = gb10;
        apply_maximum(speed_row::prompts, [&]() -> const std::vector<props> & { return f.patch_report(); }, skip_none,
            [&](const max_rule & m) { f.env[m.option] = "1"; });
        if (state(f, "localai_ext_moe_fp4")) {
            std::fprintf(stderr, "FAIL: the old order printed localai_ext_moe_fp4 on; the test cannot see the bug\n");
            failures++;
        }
    }
    // A step that the model or the environment set is not Maximum's: no variable is written, no device asked.
    {
        fake_cuda f;
        f.devices = thor;
        const int turned = apply_maximum(speed_row::replies, [&]() -> const std::vector<props> & { return f.device_report(); },
            [](const max_rule &) { return true; }, [&](const max_rule & m) { f.env[m.option] = "1"; });
        if (turned != 0 || !f.env.empty() || f.device_report_calls != 0) {
            std::fprintf(stderr, "FAIL: Maximum wrote a step that was set, or asked the devices for nothing\n");
            failures++;
        }
    }
    // The devices are asked once for a row, before the first variable.
    {
        fake_cuda f;
        f.devices = thor;
        int calls_at_first_write = -1;
        apply_maximum(speed_row::prompts, [&]() -> const std::vector<props> & { return f.device_report(); }, skip_none,
            [&](const max_rule & m) {
                if (calls_at_first_write < 0) {
                    calls_at_first_write = f.device_report_calls;
                }
                f.env[m.option] = "1";
            });
        if (calls_at_first_write != 1 || f.device_report_calls != 1) {
            std::fprintf(stderr, "FAIL: the devices were asked %d times before the first write, %d in all (want 1 and 1)\n",
                calls_at_first_write, f.device_report_calls);
            failures++;
        }
    }
    return failures;
}

} // namespace

int main(int argc, char ** argv) {
    const bool print = argc > 1 && std::strcmp(argv[1], "--table") == 0;
    int failures = 0;
    int diffs    = 0;
    for (const rule & r : rules()) {
        for (const device_class & dc : classes()) {
            const bool b = r.before(dc.gpus);
            const bool a = r.after(dc.gpus);
            const auto it = changes().find({ r.option, dc.name });
            if (print) {
                std::printf("%-30s | %-48s | %-3s | %-3s%s%s\n", r.option.c_str(), dc.name, b ? "on" : "off", a ? "on" : "off",
                    it != changes().end() ? " | " : "", it != changes().end() ? it->second.c_str() : "");
            }
            if (a != b) {
                diffs++;
                if (it == changes().end()) {
                    std::fprintf(stderr, "FAIL: %s on %s: was %s, now %s, and no reason is written in changes()\n", r.option.c_str(),
                        dc.name, b ? "on" : "off", a ? "on" : "off");
                    failures++;
                }
            } else if (it != changes().end()) {
                std::fprintf(stderr, "FAIL: %s on %s: a reason is written but the state did not change\n", r.option.c_str(), dc.name);
                failures++;
            }
        }
    }
    for (const auto & kv : changes()) {
        bool known = false;
        for (const rule & r : rules()) {
            for (const device_class & dc : classes()) {
                known = known || (kv.first.first == r.option && kv.first.second == dc.name);
            }
        }
        if (!known) {
            std::fprintf(stderr, "FAIL: reason for an unknown switch or class: %s on %s\n", kv.first.first.c_str(), kv.first.second.c_str());
            failures++;
        }
    }
    // The prompt lane is a choice, not a default: its rule is off on every class, whatever the memory of the GPU.
    for (const device_class & dc : classes()) {
        if (auto_prompt_lane(dc.gpus)) {
            std::fprintf(stderr, "FAIL: localai_prompt_lane is on by default on %s\n", dc.name);
            failures++;
        }
    }
    if (prompt_lane_on_shared_memory || prompt_lane_on_own_memory) {
        std::fprintf(stderr, "FAIL: localai_prompt_lane is on by default for a device class\n");
        failures++;
    }
    // The block order of the expert sum (0377) is an AMD rule: on Strix Halo only, off for every NVIDIA class, a discrete
    // AMD card, Apple and the CPU, so the NVIDIA path does not change.
    for (const device_class & dc : classes()) {
        const bool on   = per_device(auto_moe_reduce_order)(dc.gpus);
        const bool want = std::strncmp(dc.name, "Strix Halo", 10) == 0;
        if (on != want) {
            std::fprintf(stderr, "FAIL: localai_moe_reduce_order is %s on %s\n", on ? "on" : "off", dc.name);
            failures++;
        }
    }
    // auto_mtp_file_vocab_paired: integrated NVIDIA at compute capability 11.0 or newer (GB10, Jetson Thor and a later part),
    // off on every other class. A load of discrete cards keeps the windows.
    for (const device_class & dc : classes()) {
        const bool want = std::strncmp(dc.name, "GB10", 4) == 0 || std::strncmp(dc.name, "Jetson Thor", 11) == 0 ||
                          std::strncmp(dc.name, "integrated NVIDIA cc 13.0", 25) == 0;
        if (auto_mtp_file_vocab_paired(dc.gpus) != want) {
            std::fprintf(stderr, "FAIL: auto_mtp_file_vocab_paired is %s on %s\n", want ? "off" : "on", dc.name);
            failures++;
        }
    }
    // localai_ext_moe_mxfp4: Automatic needs shared memory and the FP4 instruction; a discrete cc 12.0 card stays off
    for (const device_class & dc : classes()) {
        if (dc.gpus.size() != 1 || dc.gpus.front().v != vendor::nvidia) {
            continue;
        }
        const props & d    = dc.gpus.front();
        const bool    want = d.shares_cpu_memory && d.cc >= 1200 && d.fp4_mma;
        if (auto_ext_moe_mxfp4(d) != want || (!d.shares_cpu_memory && auto_ext_moe_mxfp4(d))) {
            std::fprintf(stderr, "FAIL: localai_ext_moe_mxfp4 Automatic is %d on %s\n", auto_ext_moe_mxfp4(d) ? 1 : 0, dc.name);
            failures++;
        }
    }
    // The measured devices keep their state, whatever the rules become.
    for (const rule & r : rules()) {
        for (const device_class & dc : classes()) {
            // the Maximum rows were measured on GB10 and Jetson Thor only
            const bool max_row  = r.option.compare(0, 4, "max:") == 0;
            const bool gb10     = std::strncmp(dc.name, "GB10", 4) == 0;
            // the two rows that follow a Thor-only Automatic rule are off on GB10 on purpose (see changes())
            const bool measured = (gb10 && !(max_row && thor_only_row(r.option.substr(4)))) ||
                                  (std::strncmp(dc.name, "Jetson Thor", 11) == 0 && !(max_row && thor_off_row(r.option.substr(4)))) ||
                                  (!max_row && std::strncmp(dc.name, "Strix Halo", 10) == 0);
            // the two MTP draft rows changed on Strix Halo on purpose: automatic mode decoded below stock llama.cpp
            // there (PATCHES.md, Measured MTP draft length on a Strix Halo)
            const bool strix_mtp = (r.option == "localai_mtp_one_stream" || r.option == "localai_mtp_vocab_paired" || r.option == "localai_mtp_prompt_lite") &&
                                   std::strncmp(dc.name, "Strix Halo", 10) == 0;
            if (measured && !strix_mtp && r.before(dc.gpus) != r.after(dc.gpus)) {
                std::fprintf(stderr, "FAIL: %s changed on %s, a device it was measured on\n", r.option.c_str(), dc.name);
                failures++;
            }
        }
    }
    // The Maximum rows of mmvq_geom and moe_groups admit what their Automatic rule admits: Jetson Thor, not GB10, not a
    // discrete card. The other Maximum rows still admit GB10.
    for (const max_rule & m : max_rules()) {
        if (!thor_only_row(m.option)) {
            continue;
        }
        const std::vector<props> gb10 = { nvidia(1210, true, 48, 24, true) };
        const std::vector<props> thor = { nvidia(1100, true, 20, 32, false) };
        const std::vector<props> disc = { nvidia(1200, false, 170, 96, true) };
        if (max_admits(m, gb10)) {
            std::fprintf(stderr, "FAIL: Maximum admits %s on a GB10-like device (Automatic does not)\n", m.option);
            failures++;
        }
        if (!max_admits(m, thor)) {
            std::fprintf(stderr, "FAIL: Maximum does not admit %s on a Thor-like device\n", m.option);
            failures++;
        }
        if (max_admits(m, disc)) {
            std::fprintf(stderr, "FAIL: Maximum admits %s on a discrete card\n", m.option);
            failures++;
        }
        if (std::string(m.option) == "localai_mmvq_geom" ? !(auto_mmvq_geom(thor[0]) && !auto_mmvq_geom(gb10[0])) :
                                                          !(auto_moe_groups(thor[0]) && !auto_moe_groups(gb10[0]))) {
            std::fprintf(stderr, "FAIL: the Automatic rule of %s is not Thor only\n", m.option);
            failures++;
        }
    }
    for (const max_rule & m : max_rules()) {
        if (!thor_only_row(m.option) && !max_admits(m, { nvidia(1210, true, 48, 24, true) })) {
            std::fprintf(stderr, "FAIL: Maximum no longer admits %s on GB10\n", m.option);
            failures++;
        }
    }
    // 0396 localai_int8_dense_early: Maximum turns it on for GB10, not for Jetson Thor (MTP was slower there) and not for a discrete card.
    for (const max_rule & m : max_rules()) {
        if (std::string(m.option) != "localai_int8_dense_early") {
            continue;
        }
        if (!max_admits(m, { nvidia(1210, true, 48, 24, true) })) {
            std::fprintf(stderr, "FAIL: Maximum does not admit %s on GB10\n", m.option);
            failures++;
        }
        if (max_admits(m, { nvidia(1100, true, 20, 32, false) })) {
            std::fprintf(stderr, "FAIL: Maximum admits %s on Jetson Thor\n", m.option);
            failures++;
        }
        if (max_admits(m, { nvidia(1200, false, 170, 96, true) }) || max_admits(m, { nvidia(860, false, 82, 24, true) })) {
            std::fprintf(stderr, "FAIL: Maximum admits %s on a discrete card\n", m.option);
            failures++;
        }
    }
    failures += test_maximum_order();
    // The rule for one slot of the prompt chunk: GB10 and Jetson Thor (measured) and a later integrated NVIDIA part by the
    // same rule; every discrete card, Orin, AMD, Apple, a CPU load and a mixed load keep 2048.
    for (const device_class & dc : classes()) {
        const bool want = std::strncmp(dc.name, "GB10", 4) == 0 || std::strncmp(dc.name, "Jetson Thor", 11) == 0 ||
                          std::strncmp(dc.name, "integrated NVIDIA cc 13.0", 25) == 0;
        if (auto_prompt_chunk_one_slot(dc.gpus) != want) {
            std::fprintf(stderr, "FAIL: prompt chunk for one slot on %s: want %s\n", dc.name, want ? "on" : "off");
            failures++;
        }
    }
    // The free memory for an allocation: the kernel estimate counts only on a device that shares the memory of the CPU.
    {
        const char * text = "MemTotal:       125000000 kB\nMemFree:          900000 kB\nMemAvailable:   80000000 kB\nHugePages_Total:       0\n";
        const size_t gib = (size_t) 1 << 30;
        props shared     = nvidia(1210, true, 48, 24, true);
        props own        = nvidia(1200, false, 170, 96, true);
        const struct {
            const char * what;
            size_t       got, want;
        } cases[] = {
            { "MemAvailable in bytes", meminfo_available_bytes(text), (size_t) 80000000 * 1024 },
            { "no MemAvailable line", meminfo_available_bytes("MemTotal: 1 kB\nMemFree: 1 kB\n"), 0 },
            { "last line without a newline", meminfo_available_bytes("MemFree: 1 kB\nMemAvailable: 2048 kB"), (size_t) 2048 * 1024 },
            { "reserved huge pages", meminfo_available_bytes("MemAvailable: 2048 kB\nHugePages_Total:    512\n"), 0 },
            { "null text", meminfo_available_bytes(nullptr), 0 },
            { "shared memory takes the larger estimate", free_memory_for_allocation(shared, gib / 2, 70 * gib), 70 * gib },
            { "shared memory keeps a larger driver value", free_memory_for_allocation(shared, 90 * gib, 70 * gib), 90 * gib },
            { "shared memory without an estimate", free_memory_for_allocation(shared, gib / 2, 0), gib / 2 },
            { "own memory keeps the driver value", free_memory_for_allocation(own, gib / 2, 70 * gib), gib / 2 },
        };
        for (const auto & c : cases) {
            if (c.got != c.want) {
                std::fprintf(stderr, "FAIL: free memory, %s: got %zu, want %zu\n", c.what, c.got, c.want);
                failures++;
            }
        }
    }
    if (failures) {
        std::fprintf(stderr, "device_rules_test: %d failure(s)\n", failures);
        return 1;
    }
    std::printf("device_rules_test: OK (%zu rules, %zu device classes, %d explained differences)\n", rules().size(),
        classes().size(), diffs);
    return 0;
}
