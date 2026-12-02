// SPDX-License-Identifier: MIT

#include "moe_stream_policy.h"

#include <cstdio>

using namespace localai_moe_stream;

static int failures = 0;

#define CHECK(cond)                                                          \
    do {                                                                     \
        if (!(cond)) {                                                       \
            std::fprintf(stderr, "%s:%d: check failed: %s\n", __FILE__,      \
                         __LINE__, #cond);                                   \
            failures++;                                                      \
        }                                                                    \
    } while (0)

constexpr int64_t GiB = 1024 * MiB;

// 48 layers, 512 experts, top-10, 1.75 MiB per expert (a 512-expert model at about 3 bits)
static model_facts big_moe(bool unified) {
    model_facts f;
    f.gpu           = true;
    f.unified       = unified;
    f.n_expert      = 512;
    f.n_expert_used = 10;
    f.n_moe_layers  = 48;
    f.expert_bytes  = 7 * MiB / 4;
    return f;
}

static void test_minimums() {
    const model_facts f = big_moe(false);
    // 32 tokens x 10 experts x 1.75 MiB = 560 MiB, rounded up to 768 MiB
    CHECK(min_host_tier(f) == 768 * MiB);
    // 10 experts x 48 layers x 1.75 MiB = 840 MiB, rounded up to 1 GiB
    CHECK(min_device_tier(f) == 1 * GiB);
    CHECK(total_expert_bytes(f) == 42 * GiB);

    // fewer experts than one ubatch selects: the host tier holds them all
    model_facts small = f;
    small.n_expert = 64;
    CHECK(min_host_tier(small) == round_up(64 * f.expert_bytes, tier_step));
}

static void test_host_tier() {
    model_facts f = big_moe(true);
    host_tier_choice c = choose_host_tier(f, 100 * GiB);
    CHECK(c.on && c.bytes == 768 * MiB); // unified: the minimum, whatever RAM is left

    f = big_moe(false);
    c = choose_host_tier(f, 20 * GiB + 100 * MiB);
    CHECK(c.on && c.bytes == 20 * GiB); // discrete: the RAM left, rounded down
    c = choose_host_tier(f, 200 * GiB);
    CHECK(c.on && c.bytes == 42 * GiB); // never more than all the experts
    c = choose_host_tier(f, 100 * MiB);
    CHECK(c.on && c.bytes == 768 * MiB); // too little RAM: the minimum
    c = choose_host_tier(f, -5);
    CHECK(c.on && c.bytes == 768 * MiB);

    model_facts g = f;
    g.gpu = false;
    CHECK(!choose_host_tier(g, 10 * GiB).on);
    g = f;
    g.rpc = true;
    CHECK(!choose_host_tier(g, 10 * GiB).on);
    g = f;
    g.spec = true;
    CHECK(!choose_host_tier(g, 10 * GiB).on);
    g = f;
    g.n_expert = 0;
    CHECK(!choose_host_tier(g, 10 * GiB).on);
    CHECK(!choose_host_tier(g, 10 * GiB).reason.empty());
}

static void test_device_tier() {
    const model_facts d = big_moe(false);
    // 24 GiB free, 5 GiB used by the rest, 1 GiB margin: 18 GiB
    CHECK(device_tier_bytes(d, 24 * GiB, 5 * GiB, 1 * GiB, 0, 0) == 18 * GiB);
    // capped by all the experts
    CHECK(device_tier_bytes(d, 100 * GiB, 1 * GiB, 1 * GiB, 0, 0) == 42 * GiB);
    // less than one token's experts: no device tier
    CHECK(device_tier_bytes(d, 8 * GiB, 7 * GiB, 512 * MiB, 0, 0) == 0);

    const model_facts u = big_moe(true);
    // unified: the device reports 100 GiB free, but only 20 GiB of RAM are left and the host tier takes 768 MiB
    CHECK(device_tier_bytes(u, 100 * GiB, 5 * GiB, 1 * GiB, 20 * GiB, 768 * MiB) == 19 * GiB + 256 * MiB);
}

static void test_host_weights() {
    // unified memory, loaded by mapping: the host weights stay in the file and count as page cache
    CHECK(keep_host_weights_mapped(big_moe(true), true));
    CHECK(host_ram_used(true, 30 * GiB, 1 * GiB, 2 * GiB) == 3 * GiB);
    // a discrete GPU: they load and count as on the plain path, mapping or not
    CHECK(!keep_host_weights_mapped(big_moe(false), true));
    CHECK(!keep_host_weights_mapped(big_moe(false), false));
    CHECK(host_ram_used(false, 30 * GiB, 1 * GiB, 2 * GiB) == 33 * GiB);
    // no mapping (mmap off, direct I/O): nothing stays mapped
    CHECK(!keep_host_weights_mapped(big_moe(true), false));
}

// A discrete GPU with partial offload: 64 GiB RAM, the layers on the CPU hold
// 30 GiB of weights that are not routed experts. The host tier must leave
// their RAM, else their pages are read from the disk for every token.
static void test_discrete_partial_offload() {
    const model_facts f = big_moe(false);
    const int64_t ram_avail = 64 * GiB, ram_margin = 2 * GiB;
    const int64_t cpu_weights = 30 * GiB, context = 1 * GiB, compute = 1 * GiB;
    const bool mapped = keep_host_weights_mapped(f, true);
    const int64_t left = ram_avail - ram_margin - host_ram_used(mapped, cpu_weights, context, compute);
    const host_tier_choice c = choose_host_tier(f, left);
    CHECK(c.on && c.bytes == 30 * GiB);
    CHECK(c.bytes + cpu_weights + context + compute + ram_margin <= ram_avail);

    // most of the RAM taken by the CPU layers: the smallest host tier, not the weights' RAM
    const int64_t left2 = ram_avail - ram_margin - host_ram_used(mapped, 61 * GiB, 512 * MiB, 256 * MiB);
    CHECK(choose_host_tier(f, left2).bytes == min_host_tier(f));
}

static void test_batch() {
    batch_choice b = choose_batch(512, 512, 8192, 4096);
    CHECK(b.changed && b.n_ubatch == 4096 && b.n_batch == 4096);
    b = choose_batch(2048, 512, 2048, 4096); // capped by the context
    CHECK(b.changed && b.n_ubatch == 2048 && b.n_batch == 2048);
    b = choose_batch(8192, 8192, 32768, 4096); // never lowered
    CHECK(!b.changed && b.n_ubatch == 8192 && b.n_batch == 8192);
    b = choose_batch(4096, 512, 0, 4096); // context from the model (0): the target
    CHECK(b.changed && b.n_ubatch == 4096 && b.n_batch == 4096);
}

int main() {
    test_minimums();
    test_host_tier();
    test_device_tier();
    test_host_weights();
    test_discrete_partial_offload();
    test_batch();
    if (failures == 0) {
        std::printf("moe_stream_policy_test: ok\n");
    }
    return failures == 0 ? 0 : 1;
}
