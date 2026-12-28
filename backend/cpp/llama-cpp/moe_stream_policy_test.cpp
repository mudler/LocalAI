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

// An integrated GPU shares the RAM only when what it reports fits in the RAM the OS sees.
static void test_igpu_shares_ram() {
    // GB10 and Jetson: the device reports the system RAM (a few MiB of difference)
    CHECK(igpu_shares_system_ram(121 * GiB + 700 * MiB, 121 * GiB + 600 * MiB));
    CHECK(igpu_shares_system_ram(121 * GiB, 122 * GiB));
    // Strix Halo with a small carve-out and a GTT window of half the RAM
    CHECK(igpu_shares_system_ram(64 * GiB + 512 * MiB, 124 * GiB));
    // a GTT window over the whole RAM plus a small dedicated heap
    CHECK(igpu_shares_system_ram(124 * GiB + 512 * MiB, 124 * GiB));
    // Apple silicon: the working set is a share of the RAM
    CHECK(igpu_shares_system_ram(96 * GiB, 128 * GiB));
    // a 96 GiB carve-out: the OS sees 31 GiB, the device reports 114 GiB
    CHECK(!igpu_shares_system_ram(114 * GiB, 31 * GiB));
    // the same box with the RAM capped by the user: the cap does not change MemTotal
    CHECK(!igpu_shares_system_ram(114 * GiB, 31 * GiB));
    // limit: more than a quarter above the RAM
    CHECK(igpu_shares_system_ram(40 * GiB, 32 * GiB));
    CHECK(!igpu_shares_system_ram(40 * GiB + 1, 32 * GiB));
    // unknown sizes: shared, as before
    CHECK(igpu_shares_system_ram(114 * GiB, -1));
    CHECK(igpu_shares_system_ram(114 * GiB, 0));
    CHECK(igpu_shares_system_ram(0, 31 * GiB));
}

// A container limit in /proc/meminfo must not turn a unified device into a carve-out.
static void test_system_ram_total() {
    // GB10 in an LXC container limited to 16 GiB by lxcfs: sysinfo still sees the machine
    const int64_t total = system_ram_total(16 * GiB, 121 * GiB + 600 * MiB);
    CHECK(total == 121 * GiB + 600 * MiB);
    CHECK(igpu_shares_system_ram(121 * GiB + 700 * MiB, total));
    // the same device against the limited value alone would flip
    CHECK(!igpu_shares_system_ram(121 * GiB + 700 * MiB, 16 * GiB));
    // one source unknown
    CHECK(system_ram_total(-1, 31 * GiB) == 31 * GiB);
    CHECK(system_ram_total(31 * GiB, -1) == 31 * GiB);
    CHECK(system_ram_total(-1, -1) == -1);
    // a real carve-out stays one when both sources agree
    CHECK(!igpu_shares_system_ram(114 * GiB, system_ram_total(31 * GiB, 31 * GiB)));
}

// What the facts of a carve-out device and of a shared one change in the tiers.
static void test_igpu_carve_out() {
    // 40 GiB of experts, a 96 GiB device (free 90 GiB, 4 GiB used), 12 GiB of RAM left
    model_facts own = big_moe(false);
    own.igpu = true;
    model_facts shared = own;
    shared.unified = true;
    const int64_t ram_left = 12 * GiB;
    const host_tier_choice h_own = choose_host_tier(own, ram_left);
    const host_tier_choice h_shared = choose_host_tier(shared, ram_left);
    CHECK(h_own.on && h_shared.on);
    // the carve-out device is not capped by the RAM: all the experts fit its tier
    CHECK(device_tier_bytes(own, 90 * GiB, 4 * GiB, 1 * GiB, ram_left, h_own.bytes) == 42 * GiB);
    // the shared device is capped by the RAM left after the host tier
    CHECK(device_tier_bytes(shared, 90 * GiB, 4 * GiB, 1 * GiB, ram_left, h_shared.bytes) == ram_left - h_shared.bytes);
    // a carve-out device keeps its host weights loaded as on a discrete GPU, a shared one maps them
    CHECK(!keep_host_weights_mapped(own, true));
    CHECK(keep_host_weights_mapped(shared, true));
}

static void test_ubatch_first() {
    model_facts f = big_moe(true);
    CHECK(!ubatch_first_on(false, true, f));
    f.apple = true;
    CHECK(ubatch_first_on(false, true, f));
    CHECK(!ubatch_first_on(false, false, f));
    CHECK(ubatch_first_on(true, false, big_moe(false)));

    // floor: the reserved tier, or 1 GiB less with ubatch first, never below one token's experts
    CHECK(ubatch_tier_floor(f, 4 * GiB, false) == 4 * GiB);
    CHECK(ubatch_tier_floor(f, 4 * GiB, true) == 3 * GiB);
    CHECK(ubatch_tier_floor(f, 1536 * MiB, true) == 1 * GiB);
    CHECK(ubatch_tier_floor(f, 0, false) == 1 * GiB);

    const batch_choice ub4k{ 4096, 4096, true };
    // the 16 GB M4 case: reserved 4096 MiB, the compute buffer of 4096 tokens is 700 MiB over
    over_step s = shrink_for_over(4 * GiB, 700 * MiB, ubatch_tier_floor(f, 4 * GiB, true), ub4k, 2048, 512, 32768);
    CHECK(s.dev_tier == 3 * GiB + 256 * MiB);
    CHECK(s.batch.n_ubatch == 4096);
    // the same without ubatch first: the tier stays and the ubatch halves
    s = shrink_for_over(4 * GiB, 700 * MiB, ubatch_tier_floor(f, 4 * GiB, false), ub4k, 2048, 512, 32768);
    CHECK(s.dev_tier == 4 * GiB);
    CHECK(s.batch.n_ubatch == 2048);
    CHECK(s.batch.n_batch == 2048);
    // too far over for the floor: the ubatch halves even with ubatch first, the tier keeps the floor
    s = shrink_for_over(4 * GiB, 2 * GiB, ubatch_tier_floor(f, 4 * GiB, true), ub4k, 2048, 512, 32768);
    CHECK(s.dev_tier == 3 * GiB);
    CHECK(s.batch.n_ubatch == 2048);
    // the configured ubatch is reached: only the floor is left
    s = shrink_for_over(4 * GiB, 2 * GiB, 3 * GiB, batch_choice{ 2048, 512, false }, 2048, 512, 32768);
    CHECK(s.dev_tier == 3 * GiB);
    CHECK(s.batch.n_ubatch == 512);
    // a smaller tier pays only for a ubatch above the configured one
    CHECK(ubatch_first_pays(2048, 512));
    CHECK(!ubatch_first_pays(512, 512));
    // nothing over: a step that only rounds keeps the tier
    s = shrink_for_over(4 * GiB, 0, 3 * GiB, ub4k, 2048, 512, 32768);
    CHECK(s.dev_tier == 4 * GiB);
    CHECK(s.batch.n_ubatch == 4096);
}

// patches/0351: a device tier that the user set keeps its size
static void test_user_tier() {
    CHECK(grown_device_tier(true, 4 * GiB, 80 * GiB) == 80 * GiB);
    CHECK(grown_device_tier(true, 4 * GiB, 0) == 4 * GiB);
    CHECK(grown_device_tier(false, 64 * GiB, 80 * GiB) == 64 * GiB);
    CHECK(grown_device_tier(false, 512 * MiB, 80 * GiB) == 512 * MiB);

    CHECK(device_tier_floor(true, 4 * GiB, 3 * GiB) == 3 * GiB);
    CHECK(device_tier_floor(false, 4 * GiB, 3 * GiB) == 4 * GiB);
    CHECK(device_tier_floor(false, 512 * MiB, 1 * GiB) == 512 * MiB);
    // over the budget: only the ubatch gives way, also for a size that is no tier step
    const int64_t user = 4 * GiB + 100 * MiB;
    over_step s = shrink_for_over(user, 2 * GiB, device_tier_floor(false, user, 3 * GiB),
                                  batch_choice{ 4096, 4096, true }, 2048, 512, 32768);
    CHECK(s.dev_tier == user);
    CHECK(s.batch.n_ubatch == 2048);
    s = shrink_for_over(user, 2 * GiB, user, batch_choice{ 2048, 512, false }, 2048, 512, 32768);
    CHECK(s.dev_tier == user);

    const int64_t slots = 384 * MiB;
    read_ahead_room r = place_read_ahead(true, 4 * GiB, slots, 0, 1 * GiB);
    CHECK(r.on && r.dev_tier == 4 * GiB - slots);
    r = place_read_ahead(true, 1 * GiB, slots, 0, 1 * GiB);
    CHECK(!r.on && r.dev_tier == 1 * GiB);
    r = place_read_ahead(false, 4 * GiB, slots, 0, 1 * GiB);
    CHECK(r.on && r.dev_tier == 4 * GiB);
    r = place_read_ahead(false, 4 * GiB, slots, 1, 1 * GiB);
    CHECK(!r.on && r.dev_tier == 4 * GiB);
}

// patches/0326: experts resident on the device leave no room for the tiers
static void test_tiers_over() {
    model_facts f = big_moe(true);
    const int64_t margin = 1 * GiB, reserve = 3 * GiB;
    // 100 GiB free and 100 GiB of RAM, 90 GiB resident, a 4 GiB device tier and a 2 GiB host tier
    CHECK(tiers_over(f, 100 * GiB, 90 * GiB, 4 * GiB, margin, 100 * GiB, reserve, 0, 2 * GiB) == -1 * GiB);
    // the fit filled the device: 95 GiB resident leaves the RAM 4 GiB short
    CHECK(tiers_over(f, 100 * GiB, 95 * GiB, 4 * GiB, margin, 100 * GiB, reserve, 0, 2 * GiB) == 4 * GiB);
    // no RAM figure, or a discrete GPU: the device budget alone
    CHECK(tiers_over(f, 100 * GiB, 95 * GiB, 4 * GiB, margin, -1, reserve, 0, 2 * GiB) == 0);
    f.unified = false;
    CHECK(tiers_over(f, 100 * GiB, 95 * GiB, 4 * GiB, margin, 100 * GiB, reserve, 0, 2 * GiB) == 0);
}

int main() {
    test_tiers_over();
    test_user_tier();
    test_minimums();
    test_host_tier();
    test_device_tier();
    test_host_weights();
    test_discrete_partial_offload();
    test_batch();
    test_igpu_shares_ram();
    test_igpu_carve_out();
    test_system_ram_total();
    test_ubatch_first();
    if (failures == 0) {
        std::printf("moe_stream_policy_test: ok\n");
    }
    return failures == 0 ? 0 : 1;
}
