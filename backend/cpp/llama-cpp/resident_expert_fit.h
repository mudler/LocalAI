// SPDX-License-Identifier: MIT
#pragma once

#include <cstdint>
#include <string>
#include <utility>
#include <vector>

// Patch 0110. The fitter can spill one partial FFN before a suffix of
// routed banks. Only a complete bank can use the device expert cache.
namespace resident_expert_fit {
constexpr int64_t MiB = 1024 * 1024;
constexpr int64_t runtime = 512 * MiB;
constexpr int64_t host_reserve = 3072 * MiB; // 2 GiB for the OS plus 1 GiB for mapped pages

inline bool context(uint32_t requested, uint32_t fitted, uint32_t slots) {
    return requested > 0 && requested <= 32768 && requested == fitted && slots >= 1 && slots <= 8;
}

// The fit counts the inactive NextN layer. Require at least one complete
// active bank before the adjustment and one active layer left on the GPU.
inline int boundary(const std::vector<std::pair<std::string, bool>> & overrides) {
    if (overrides.size() < 3 || overrides.size() > 40) return -1;
    const int first = 41 - int(overrides.size());
    for (int i = first; i < 41; ++i) {
        const auto & o = overrides[i - first];
        if (!o.second) return -1;
        const auto prefix = "blk\\." + std::to_string(i) + "\\.ffn_";
        if (o.first == prefix + "(up|down|gate_up|gate)_(ch|)exps") continue;
        if (i != first || (o.first != prefix + "down.*" && o.first != prefix + "(gate|gate_up|down).*" &&
                           o.first != prefix + "(gate|up|gate_up|down).*")) return -1;
    }
    return first;
}

enum class outcome { skip, trim, fits };

inline outcome check(int64_t host, int64_t mapped, int64_t available, int64_t device, int64_t free, uint64_t target) {
    if (mapped <= 0 || host <= mapped || available <= host_reserve || host - mapped > available - host_reserve ||
        device <= 0 || free <= runtime || target > uint64_t(free - runtime)) return outcome::skip;
    return device <= free - runtime - int64_t(target) ? outcome::fits : outcome::trim;
}
} // namespace resident_expert_fit
