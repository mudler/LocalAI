// SPDX-License-Identifier: MIT
#pragma once

#include <algorithm>
#include <cstdint>
#include <limits>
#include <vector>

namespace engram_fit {
struct device {
    uint64_t need, available, reserve;
    bool shared;
};

// Host and device needs include weights, context and runtime allocations.
// A shared device contributes usage (not extra capacity) to the host pool.
struct estimate {
    uint64_t host, host_model;
    std::vector<device> devices;
};

enum class outcome { fits, over, unknown };
inline outcome check(const estimate & e, int64_t ram, uint64_t reserve, uint64_t mapped = 0) {
    if (ram < 0 || mapped > e.host_model || e.host_model > e.host) {
        return outcome::unknown;
    }
    uint64_t host = e.host - mapped;
    bool over = false;
    for (const auto & d : e.devices) {
        if (!d.available) {
            return outcome::unknown;
        }
        over |= d.reserve > d.available || d.need > d.available - d.reserve;
        if (d.shared) {
            if (d.need > std::numeric_limits<uint64_t>::max() - host) {
                return outcome::unknown;
            }
            host += d.need;
            reserve = std::max(reserve, d.reserve);
        }
    }
    return over || reserve > uint64_t(ram) || host > uint64_t(ram) - reserve ? outcome::over : outcome::fits;
}

// Only subtract bytes that the no_alloc loader actually placed in the lazy CPU
// buffer. A same-named tensor without the architecture flag gets no discount.
inline outcome check_mapping(const estimate & e, int64_t ram, uint64_t reserve,
                             uint64_t stored, uint64_t loader_mapped) {
    return stored && stored == loader_mapped ? check(e, ram, reserve, stored) : outcome::unknown;
}

inline bool can_intervene(bool auto_load, bool cpu_mapping, bool matching_override) {
    return auto_load && cpu_mapping && !matching_override;
}

// Host memory that the server can still take after a resident table. A resident table sits in a
// pinned host buffer that the kernel cannot reclaim (it counts as RssShmem), unlike the pages of a
// lazy file mapping. The RAM prompt cache, the context checkpoints of every slot and the rest of the
// process then have to fit in what is left, or the OOM killer ends the server (issue 14058).
// cache_ram_mib follows --cache-ram: below 0 is no limit, 0 is off. A checkpoint is assumed to hold
// at most 128 MiB (the recurrent state of Qwen4-35B is 63 to 76 MiB).
constexpr uint64_t resident_floor = uint64_t(2) << 30;
constexpr uint64_t checkpoint_cap = uint64_t(128) << 20;
inline uint64_t resident_headroom(int64_t cache_ram_mib, int64_t n_checkpoints, int64_t n_slots) {
    if (cache_ram_mib < 0) {
        return std::numeric_limits<uint64_t>::max(); // an unlimited cache can use all the RAM: never resident
    }
    const uint64_t slots = uint64_t(std::max<int64_t>(n_slots, 1));
    const uint64_t ckpts = uint64_t(std::max<int64_t>(n_checkpoints, 0));
    return resident_floor + (uint64_t(cache_ram_mib) << 20) + slots * ckpts * checkpoint_cap;
}

enum class policy { normal, file_backed, defer };
inline policy decide(outcome normal, outcome mapped) {
    if (normal == outcome::fits) {
        return policy::normal;
    }
    return normal == outcome::over && mapped == outcome::fits ? policy::file_backed : policy::defer;
}
} // namespace engram_fit
