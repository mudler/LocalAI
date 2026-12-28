// SPDX-License-Identifier: MIT
//
// Decisions of fit_stream for the MoE streaming engine (patches/0083 and
// later): when the disk-backed host tier of the MoE cache (patches/0080) is
// turned on, how large the host and device tiers are, and the prompt batch
// size. Pure functions of numbers that fit_stream measures, so they are unit
// tested (moe_stream_policy_test.cpp); prepare.sh copies this header to
// llama.cpp/common/.
//
// The tiers, from the design of the engine:
//   SSD (GGUF) -> host tier (pinned RAM) -> device tier (VRAM) -> MUL_MAT_ID
// With the host tier on, every routed expert tensor stays in the file and is
// read on demand; the device tier caches the experts in use.
#pragma once

#include <algorithm>
#include <cstdint>
#include <string>

namespace localai_moe_stream {

constexpr int64_t MiB = 1024 * 1024;

// the slot path of the MoE cache serves ubatches of at most this many tokens
constexpr int64_t slot_path_max_batch = 32;

// tier sizes are multiples of this
constexpr int64_t tier_step = 256 * MiB;

// what fit_stream knows when it decides
struct model_facts {
    bool    gpu           = false; // a GPU backend runs the model (the MoE cache needs one)
    bool    unified       = false; // the GPU allocates from the host RAM (Apple silicon, Jetson, GB10, an integrated GPU that
                                   // really shares it: see igpu_shares_system_ram). An integrated GPU with a memory of its
                                   // own (a large BIOS carve-out) is not unified: it is handled like a discrete GPU.
    bool    apple         = false; // Metal on Apple silicon
    bool    igpu          = false; // a device reports itself as an integrated GPU (CUDA on Jetson and GB10, Vulkan iGPUs)
    bool    rpc           = false; // an RPC device is in use
    bool    spec          = false; // a draft model or an MTP context
    int64_t n_expert      = 0;     // routed experts per MoE layer
    int64_t n_expert_used = 0;     // experts selected per token
    int64_t n_moe_layers  = 0;     // layers with routed experts
    int64_t expert_bytes  = 0;     // bytes of one expert of one layer, all its routed tensors
};

inline int64_t round_down(int64_t x, int64_t step) {
    return x <= 0 ? 0 : x / step * step;
}

inline int64_t round_up(int64_t x, int64_t step) {
    return x <= 0 ? 0 : (x + step - 1) / step * step;
}

// all routed expert bytes of the model
inline int64_t total_expert_bytes(const model_facts & f) {
    return f.n_expert * f.n_moe_layers * f.expert_bytes;
}

// the host tier must hold the distinct experts of one slot-path ubatch, else
// the cache falls back to the mapping for that layer
inline int64_t min_host_tier(const model_facts & f) {
    return round_up(std::min(slot_path_max_batch * f.n_expert_used, f.n_expert) * f.expert_bytes, tier_step);
}

// the device tier must hold the experts of one token of every MoE layer to be useful
inline int64_t min_device_tier(const model_facts & f) {
    return round_up(f.n_expert_used * f.n_moe_layers * f.expert_bytes, tier_step);
}

// Whether an integrated GPU takes its memory out of the system RAM.
//
// ggml gives no flag for it. A Vulkan integrated GPU reports the sum of all
// the heaps of the device (the dedicated part, from a BIOS carve-out, plus the
// GTT window onto system RAM), CUDA on Jetson and GB10 reports the system
// RAM, Metal reports the recommended working set. When the memory comes out of
// the system pool, what the device reports cannot be more than the RAM the
// operating system sees: the OS only sees what is left after a carve-out.
// A device that reports clearly more than that holds memory of its own, and
// its weights do not take RAM. The slack (a quarter) covers a small
// dedicated heap next to a GTT window that spans the whole RAM, and the few
// MiB of difference between the CUDA and the kernel's count on GB10.
//
// A carve-out smaller than about a third of the RAM the OS sees stays under
// the line and counts as shared: the model is judged against the RAM, as
// before. Unknown sizes (no /proc/meminfo: Windows, macOS) count as shared.
inline bool igpu_shares_system_ram(int64_t device_total, int64_t system_total) {
    if (device_total <= 0 || system_total <= 0) {
        return true;
    }
    return device_total <= system_total + system_total / 4;
}

// The RAM of the machine from the two sources LocalAI reads: MemTotal of
// /proc/meminfo and sysinfo(2). Tools such as lxcfs show the limit of a
// container in /proc/meminfo and leave sysinfo alone; a limited MemTotal would
// make a device that shares the RAM report "more than the RAM" and look like
// a carve-out. So the larger value wins; -1 means unknown.
inline int64_t system_ram_total(int64_t meminfo_total, int64_t sysinfo_total) {
    return std::max(meminfo_total, sysinfo_total);
}

struct host_tier_choice {
    bool        on    = false;
    int64_t     bytes = 0;
    std::string reason;
};

// Whether fit_stream turns on the host tier for a load that streams, and its
// size. ram_left is the RAM left after the weights that are not routed
// experts, the context and the compute buffers (less the margin).
//   - needs a GPU, routed experts and no RPC device or speculative context
//     (the MoE cache refuses them or fit_stream does not reserve its device
//     tier then);
//   - unified memory: one pool feeds both tiers, and an inclusive host tier
//     holds a second copy of what the device tier holds, so the host tier
//     stays at the minimum and the device tier gets the memory;
//   - a discrete GPU: the RAM left over, up to all the experts; a host tier
//     too small for one ubatch is not worth it.
inline host_tier_choice choose_host_tier(const model_facts & f, int64_t ram_left) {
    host_tier_choice c;
    if (!f.gpu) {
        c.reason = "no GPU: the MoE cache needs one";
        return c;
    }
    if (f.rpc) {
        c.reason = "an RPC device is in use";
        return c;
    }
    if (f.spec) {
        c.reason = "a draft model or an MTP context is in use";
        return c;
    }
    if (f.n_expert <= 0 || f.n_expert_used <= 0 || f.n_moe_layers <= 0 || f.expert_bytes <= 0) {
        c.reason = "the model has no routed experts";
        return c;
    }
    const int64_t lo = min_host_tier(f);
    if (f.unified) {
        c.on     = true;
        c.bytes  = lo;
        c.reason = "unified memory: smallest host tier, the device tier gets the memory";
        return c;
    }
    const int64_t want = std::min(round_down(ram_left, tier_step), round_up(total_expert_bytes(f), tier_step));
    if (want < lo) {
        c.on     = true;
        c.bytes  = lo;
        c.reason = "little RAM left: smallest host tier";
        return c;
    }
    c.on     = true;
    c.bytes  = want;
    c.reason = "host tier from the RAM left";
    return c;
}

// Whether the host weights (all but the routed experts) stay in the mapped
// file when the host tier is on: no host buffer, no repack, and the RAM check
// counts them as page cache, not as RAM the tiers must leave.
//   - unified memory: yes. A copy in a host buffer takes RAM the device tier
//     needs (a large input table, for example), and the GPU reads the weights
//     where they are.
//   - a discrete GPU: no, they load as on the plain path and the RAM check
//     counts them. With some layers on the CPU, their weights can be many GiB;
//     left out of the count, the host tier (pinned, up to the RAM left) would
//     take the RAM their pages need and they would be read from the disk again
//     for every token. They also keep their repack and their pinned buffer.
//   - not loaded by mapping (mmap off, direct I/O): no, there is no mapping.
inline bool keep_host_weights_mapped(const model_facts & f, bool mmap) {
    return mmap && f.unified;
}

// The RAM a host row of the fit's memory breakdown takes. Mapped host weights
// are page cache, so only the context and the compute buffers count.
inline int64_t host_ram_used(bool mapped, int64_t model, int64_t context, int64_t compute) {
    return (mapped ? 0 : model) + context + compute;
}

// The device tier once the experts are no longer loaded: the device memory
// that is free after the other weights, the context and the compute buffers,
// less the margin of the fit. On unified memory the device and the host share
// the RAM, so it is also capped by the RAM left after the host tier.
// Returns 0 when that is less than one token's experts.
inline int64_t device_tier_bytes(const model_facts & f, int64_t dev_free, int64_t dev_used, int64_t margin,
                                 int64_t ram_left, int64_t host_tier) {
    int64_t room = dev_free - dev_used - margin;
    if (f.unified) {
        room = std::min(room, ram_left - host_tier);
    }
    room = std::min(round_down(room, tier_step), round_up(total_expert_bytes(f), tier_step));
    return room >= min_device_tier(f) ? room : 0;
}

// Prompt batch while streaming: every ubatch above the slot path reads all the
// experts it uses from the file, so a long prompt read in one ubatch reads each
// expert once per layer instead of once per 512 tokens. Raises n_ubatch (and
// n_batch, which bounds it) to `target`, capped by the context; never lowers.
// patches/0326: the bytes that the two tiers, next to what is already placed, take over the budget.
// The device needs its margin free; unified memory also has to hold the host weights, the host tier and
// `ram_reserve` (kept for the system and the mapped pages) out of the same RAM. Zero or less: they fit.
// An unknown RAM figure (negative) leaves the device budget alone.
inline int64_t tiers_over(const model_facts & f, int64_t dev_free, int64_t dev_used, int64_t dev_tier,
                          int64_t margin, int64_t ram_avail, int64_t ram_reserve, int64_t host_used,
                          int64_t host_tier) {
    int64_t over = dev_used + dev_tier + margin - dev_free;
    if (f.unified && ram_avail >= 0) {
        over = std::max(over, dev_used + host_used + dev_tier + host_tier + ram_reserve - ram_avail);
    }
    return over;
}

struct batch_choice {
    uint32_t n_batch  = 0;
    uint32_t n_ubatch = 0;
    bool     changed  = false;
};

inline batch_choice choose_batch(uint32_t n_batch, uint32_t n_ubatch, uint32_t n_ctx, uint32_t target) {
    batch_choice b{ n_batch, n_ubatch, false };
    uint32_t want = target;
    if (n_ctx > 0) {
        want = std::min(want, n_ctx);
    }
    if (want > n_ubatch) {
        b.n_ubatch = want;
        b.changed  = true;
    }
    if (b.n_ubatch > b.n_batch) {
        b.n_batch = b.n_ubatch;
        b.changed = true;
    }
    return b;
}

// How much of the device tier the prompt ubatch may take (patches/0089). When
// the compute buffer of the large ubatch does not fit, fit_stream makes the
// device tier smaller, down to a floor, and lowers the ubatch only below it.
// The floor is the tier the fit reserved before streaming (and at least the
// experts of one token per layer). On Apple silicon the free RAM that macOS
// reports at load moves by a few hundred MiB from run to run, and with that
// floor the ubatch moved between 512 and 2048 tokens: 512 read prompts 1.7x
// slower, while a device tier 1 GiB smaller costs decode a few percent. So
// with ubatch_first the tier may give up to ubatch_first_tier of the reserved
// tier before the ubatch is lowered.
constexpr int64_t ubatch_first_tier = 1024 * MiB;

// auto: on Apple silicon only, where it was measured; on GB10 and Jetson Thor
// the fit already kept the 4096-token ubatch
inline bool ubatch_first_on(bool on, bool automatic, const model_facts & f) {
    return automatic ? f.apple : on;
}

inline int64_t ubatch_tier_floor(const model_facts & f, int64_t reserved_tier, bool ubatch_first) {
    const int64_t keep = ubatch_first ? reserved_tier - ubatch_first_tier : reserved_tier;
    return std::max(min_device_tier(f), keep);
}

// A smaller device tier pays only for a prompt ubatch above the configured
// one: when the fit with ubatch first still ends at the configured ubatch
// (little RAM), it runs again with the reserved tier as the floor. On the
// 16 GB M4 with a 9 GiB budget the smaller tier kept ubatch 512 and made
// decode 6% slower.
inline bool ubatch_first_pays(uint32_t n_ubatch, uint32_t cfg_ubatch) {
    return n_ubatch > cfg_ubatch;
}

// patches/0351: only a device tier that fit_stream reserved itself is sized again. A size that the user
// set (moe_cache_mib) is kept exactly: it does not grow to `want` and nothing is taken out of it.
inline int64_t grown_device_tier(bool fit_reserved, int64_t tier, int64_t want) {
    return fit_reserved ? std::max(tier, want) : tier;
}

// the floor of the fit loop: a user size is its own floor, so only the ubatch gets smaller
inline int64_t device_tier_floor(bool fit_reserved, int64_t tier, int64_t reserved_floor) {
    return fit_reserved ? reserved_floor : tier;
}

// patches/0084 reads ahead into `slots` bytes. They come out of a reserved tier while one token's experts
// stay. Next to a user size they come on top, and read-ahead goes off when that is over the budget.
struct read_ahead_room {
    int64_t dev_tier = 0;
    bool    on       = false;
};

inline read_ahead_room place_read_ahead(bool fit_reserved, int64_t dev_tier, int64_t slots, int64_t over_with_slots,
                                        int64_t min_tier) {
    if (!fit_reserved) {
        return { dev_tier, over_with_slots <= 0 };
    }
    if (dev_tier - slots >= min_tier) {
        return { dev_tier - slots, true };
    }
    return { dev_tier, false };
}

// One step of the fit loop when the device tier and the compute buffer of the
// ubatch are `over` bytes too large: a smaller device tier while it stays at
// the floor or above, else half the ubatch (not below the configured one) and
// half of the excess from the tier, else the floor.
struct over_step {
    int64_t      dev_tier = 0;
    batch_choice batch;
};

inline over_step shrink_for_over(int64_t dev_tier, int64_t over, int64_t floor, const batch_choice & cur,
                                 uint32_t cfg_batch, uint32_t cfg_ubatch, uint32_t n_ctx) {
    over_step s{ dev_tier, cur };
    const int64_t shrunk = round_down(dev_tier - over, tier_step);
    if (shrunk >= floor) {
        s.dev_tier = shrunk;
    } else if (cur.n_ubatch > cfg_ubatch) {
        s.batch    = choose_batch(cfg_batch, cfg_ubatch, n_ctx, std::max<uint32_t>(cfg_ubatch, cur.n_ubatch / 2));
        s.dev_tier = std::max<int64_t>(floor, round_down(dev_tier - over / 2, tier_step));
    } else {
        s.dev_tier = floor;
    }
    return s;
}

} // namespace localai_moe_stream
