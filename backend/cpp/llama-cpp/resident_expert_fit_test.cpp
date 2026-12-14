// SPDX-License-Identifier: MIT
#include "resident_expert_fit.h"

#include <cassert>

using namespace resident_expert_fit;

int main() {
    assert(context(32768, 32768, 1));
    assert(context(32768, 32768, 8));
    assert(!context(0, 0, 1));
    assert(!context(32769, 32769, 8));
    assert(!context(32768, 16384, 1));
    assert(!context(512, 512, 0));
    assert(!context(512, 512, 9));

    // The automatic fit lists a contiguous suffix, including NextN.
    const std::string bank = "(up|down|gate_up|gate)_(ch|)exps";
    std::vector<std::pair<std::string, bool>> layers;
    for (int i = 40; i >= 0; --i) {
        const auto prefix = "blk\\." + std::to_string(i) + "\\.ffn_";
        layers.insert(layers.begin(), {prefix + bank, true});
        const int expected = i >= 39 || i == 0 ? -1 : i;
        for (auto part : {"down.*", "(gate|gate_up|down).*", "(gate|up|gate_up|down).*"}) {
            layers.front().first = prefix + part;
            assert(boundary(layers) == expected);
        }
        layers.front().first = prefix + bank;
        assert(boundary(layers) == expected);
    }
    layers.erase(layers.begin(), layers.begin() + 27);
    assert(boundary(layers) == 27);
    layers.back().second = false;
    assert(boundary(layers) == -1);
    layers.back().second = true;
    layers[1].first = "blk\\.28\\.ffn_down.*";
    assert(boundary(layers) == -1);
    layers[1] = layers.front();
    assert(boundary(layers) == -1);
    assert(boundary({}) == -1);

    // Check exactly on the margin, then one byte short on each side.
    constexpr int64_t mapped = 20752 * MiB;
    constexpr int64_t host = mapped + 11000 * MiB;
    constexpr int64_t available = host - mapped + host_reserve;
    constexpr int64_t device = 30000 * MiB;
    constexpr int64_t target = 1024 * MiB;
    constexpr int64_t free_gpu = device + runtime + target;
    assert(check(host, mapped, available, device, free_gpu, target) == outcome::fits);
    assert(check(host, mapped, available - 1, device, free_gpu, target) == outcome::skip);
    assert(check(host, mapped, available, device, free_gpu - 1, target) == outcome::trim);
    assert(check(host, mapped, available, device - 256 * MiB, free_gpu - 1, target) == outcome::fits);
    assert(check(host, mapped, available, device, free_gpu, UINT64_MAX) == outcome::skip);
    assert(check(host, mapped, available, device, -1, target) == outcome::skip);
    assert(check(host, mapped, -1, device, free_gpu, target) == outcome::skip);
    assert(check(host, 0, available, device, free_gpu, target) == outcome::skip);
    assert(check(host, host, available, device, free_gpu, target) == outcome::skip);
    assert(check(host, mapped, available, INT64_MAX, INT64_MAX, target) == outcome::trim);
}
