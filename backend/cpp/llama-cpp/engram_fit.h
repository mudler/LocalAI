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

enum class policy { normal, file_backed, defer };
inline policy decide(outcome normal, outcome mapped) {
    if (normal == outcome::fits) {
        return policy::normal;
    }
    return normal == outcome::over && mapped == outcome::fits ? policy::file_backed : policy::defer;
}
} // namespace engram_fit
