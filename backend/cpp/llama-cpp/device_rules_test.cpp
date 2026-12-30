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
        { "localai_ext_hc_link",       per_device(old_thor_or_gb10), per_device(auto_ext_hc_link) },
        { "localai_yield_park",        old_unified_load, auto_yield_park },
        { "localai_gpu_sample_temp",   old_unified_load, auto_gpu_sample_temp },
        { "localai_gpu_sample_penalty", old_unified_load, auto_gpu_sample_penalty },
        { "localai_mtp_len_tune",      [](const std::vector<props> &) { return false; }, auto_mtp_len_tune },
        // new with its rule: off on every class (a choice, not a default; see device_rules.h)
        { "localai_prompt_lane",       [](const std::vector<props> &) { return false; }, auto_prompt_lane },
        // new with its rule: the state measured on GB10 and Jetson Thor is the first state of the table
        { "localai_mtp_prompt_lite",   auto_mtp_prompt_lite, auto_mtp_prompt_lite },
        { "localai_fast_logprobs",     auto_fast_logprobs, auto_fast_logprobs },
        // new with its rule: the state measured on Jetson Thor (and GB10 by the same rule) is the first state of the table
        { "localai_ext_head_screen",   per_device(auto_ext_head_screen), per_device(auto_ext_head_screen) },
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
                                "localai_ext_hc_pre", "localai_ext_hc_gate_tile", "localai_ext_ffn_post", "localai_ext_hc_few", "localai_ext_gdn",
                                "localai_ext_rows16", "localai_ext_hc_link",
                                "localai_ext_qsa_pick", "localai_ext_qsa_score", "localai_ext_qsa_kv_max",
                                "localai_ext_q8_few", "localai_ext_hc_few_tr", "localai_ext_moe_down", "localai_ext_moe_half" }) {
            c[{ o, "integrated NVIDIA cc 13.0 (hypothetical)" }] = later;
            c[{ o, "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        }
        c[{ "localai_prefill_fusion", "discrete NVIDIA cc 11.0 (hypothetical)" }] = disc;
        // localai_ext_moe_tiles is new: "NVIDIA, shares the CPU memory, cc >= 12.0", measured on GB10
        c[{ "localai_ext_moe_tiles", "integrated NVIDIA cc 13.0 (hypothetical)" }] = "integrated NVIDIA at or above the measured 12.0: the generic rule admits it (no such device yet)";
        c[{ "localai_ext_moe_tiles", "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        // localai_ext_hc_few_pair: "NVIDIA, shares the CPU memory, cc >= 11.0" in place of the card test of GB10
        c[{ "localai_ext_hc_few_pair", "integrated NVIDIA cc 13.0 (hypothetical)" }] = later;
        c[{ "localai_ext_hc_few_pair", "discrete NVIDIA cc 12.1 (hypothetical)" }]   = disc;
        // the bit-identical switches whose op tests pass on Jetson AGX Orin: floor 8.0 with shared memory
        // the measured draft length is new: on for a discrete NVIDIA load, where fixed 3 and fixed 4 beat automatic mode
        // and stock llama.cpp by 4% to 16% (RTX 5090, Qwen4-35B-A3B NVFP4 MTP, 3 rounds)
        for (const device_class & dc : classes()) {
            if (!dc.gpus.empty() && auto_mtp_len_tune(dc.gpus)) {
                c[{ "localai_mtp_len_tune", dc.name }] = "discrete NVIDIA card: the draft length is measured on the machine (RTX 5090, MTP, 3 rounds)";
            }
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
        const char * rtx5090    = "RTX 5090, 3 rounds: Maximum with MTP 17% below stock MTP (mmvq_geom + int8_dense_wide), int8_dense and gdn_ninfer past the KL floor, the rest one round only";
        for (const max_rule & m : max_rules()) {
            const std::string o = std::string("max:") + m.option;
            for (const device_class & dc : classes()) {
                // admitted: the measured devices and a later integrated NVIDIA part; a CPU load gets nothing either way
                // (Maximum wrote the switch before, but no CUDA switch acts there)
                if (dc.gpus.empty() || std::strncmp(dc.name, "GB10", 4) == 0 || std::strncmp(dc.name, "Jetson Thor", 11) == 0 ||
                    std::strncmp(dc.name, "integrated NVIDIA cc 13.0", 25) == 0) {
                    continue;
                }
                c[{ o, dc.name }] = std::strncmp(dc.name, "RTX 5090", 8) == 0 ? rtx5090 : unmeasured;
            }
        }
    }
    return c;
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
    // The measured devices keep their state, whatever the rules become.
    for (const rule & r : rules()) {
        for (const device_class & dc : classes()) {
            // the Maximum rows were measured on GB10 and Jetson Thor only
            const bool max_row  = r.option.compare(0, 4, "max:") == 0;
            const bool measured = std::strncmp(dc.name, "GB10", 4) == 0 || std::strncmp(dc.name, "Jetson Thor", 11) == 0 ||
                                  (!max_row && std::strncmp(dc.name, "Strix Halo", 10) == 0);
            if (measured && r.before(dc.gpus) != r.after(dc.gpus)) {
                std::fprintf(stderr, "FAIL: %s changed on %s, a device it was measured on\n", r.option.c_str(), dc.name);
                failures++;
            }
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
