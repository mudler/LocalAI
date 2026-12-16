#!/bin/bash
# SPDX-License-Identifier: MIT
# Run from the LocalAI backend after prepare.sh. No GPU is required.
set -euo pipefail

src=llama.cpp/src/llama-moe-cache.cpp
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT

# Use the pinned cache planner and the planning step of preload_copy.
sed -n '/^struct moe_cache_lru {$/,/^};$/p' "$src" >"$build/lru.inc"
sed -n '/^        if (!pre_done\[b.il\]) {$/,/^        }$/p' "$src" >"$build/plan.inc"
cat >"$build/check.cpp" <<'CPP'
#include "moe_stream_io.h"
#include <cassert>
#include <cmath>
#include <cstdlib>
#include <cstring>

#define GGML_ASSERT assert
#define GGML_ABORT(...) std::abort()
#include "lru.inc"

static void check(bool replace) {
    struct {
        moe_cache_lru lru;
        int n_slots = 2;
        std::vector<int> layers = {0};
        struct { bool host_newer = false; } dev;
    } g;
    struct { int il = 0; } b;
    const int n_zero = 0;
    std::vector<moe_cache_lru::fill> fills, cpu, pre_fills[1];
    size_t pre_experts = 0;
    bool pre_done[1] = {};

    // State downloaded after a small in-graph warmup fills both slots.
    g.lru.init(1, 4, g.n_slots);
    std::vector<int32_t> slots(4, g.lru.empty);
    g.lru.slot_map[0] = slots.data();
    const int32_t ids[] = {0, 1};
    size_t hits = 0;
    assert(g.lru.plan(0, ids, 2, 1, 2, n_zero, [](size_t) { return size_t(0); }, fills, cpu, hits));
    auto device_slots = slots;
    auto bank = g.lru.key_of;

    std::vector<uint32_t> usage[] = {replace ? std::vector<uint32_t>{0, 0, 2, 3}
                                            : std::vector<uint32_t>{2, 3, 0, 0}};
#include "plan.inc"
    assert(pre_done[0] && pre_experts == (replace ? 2u : 0u));
    for (const auto & f : pre_fills[0]) {
        bank[f.slot] = f.expert;
    }

    // upload() refreshes the map only when the host marks its state newer.
    if (g.dev.host_newer) {
        device_slots = slots;
    }
    for (int e = 0; e < 4; ++e) {
        const int slot = device_slots[e];
        assert(slot == g.lru.empty || bank.at(slot) == e);
    }
    assert(device_slots == slots);
    assert(g.dev.host_newer); // even an all-hit plan updates recency
}

int main() {
    check(true);
    check(false);
}
CPP
"${CXX:-c++}" -std=c++17 -I. "$build/check.cpp" -o "$build/check"
"$build/check"
