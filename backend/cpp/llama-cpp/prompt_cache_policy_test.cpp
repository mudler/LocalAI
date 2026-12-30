// SPDX-License-Identifier: MIT

#include "prompt_cache_policy.h"
#include "serving_policy.h" // stash_fits: the RAM stash of paged serving is capped by cache_ram

#include <cstdio>
#include <map>
#include <set>
#include <string>

using namespace prompt_cache_policy;

static int failures = 0;

#define EXPECT(cond, msg)                                       \
    do {                                                        \
        if (!(cond)) {                                          \
            std::fprintf(stderr, "FAIL %s:%d: %s\n", __FILE__,  \
                         __LINE__, msg);                        \
            failures++;                                         \
        }                                                       \
    } while (0)

static constexpr uint64_t MiB = 1ull << 20;
static constexpr uint64_t GiB = 1ull << 30;

static salt_t salt_of(uint8_t v) {
    salt_t s;
    s.fill(v);
    return s;
}

// The key: the salt keeps namespaces apart, on disk too.
static void test_salt() {
    salt_t s;
    EXPECT(parse_salt("", s) && s == salt_t{}, "empty is the shared namespace: all zeros");
    EXPECT(ns_id(s) == "0000000000000000", "the shared namespace id is 16 zeros");

    const std::string hex = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff";
    EXPECT(parse_salt(hex, s), "64 lowercase hex characters parse");
    EXPECT(s[0] == 0x00 && s[1] == 0x11 && s[15] == 0xff && s[31] == 0xff, "bytes in order");
    EXPECT(ns_id(s) == "0011223344556677", "the namespace id is the first 16 hex characters");

    EXPECT(!parse_salt(hex.substr(1), s), "63 characters are refused");
    EXPECT(!parse_salt(std::string(64, 'G'), s), "non-hex is refused");
    EXPECT(!parse_salt("00112233445566778899AABBCCDDEEFF00112233445566778899aabbccddeeff", s), "uppercase is refused");

    // a zero-retention request never shares a prefix with its user's saved prompts
    const salt_t user = salt_of(0x11);
    EXPECT(private_salt(user) != user, "the private salt differs from the user's");
    EXPECT(private_salt(salt_t{}) != salt_t{}, "the private salt of the shared namespace differs from it");
    EXPECT(private_salt(user) != private_salt(salt_of(0x12)), "private salts of two users differ");
    EXPECT(ns_id(private_salt(user)) != ns_id(user), "and so do their namespace ids");
}

static void test_file_names() {
    const std::string compat = "0123456789abcdef";
    const std::string ns     = "fedcba9876543210";
    const std::string hash   = "00112233445566778899aabbccddeeff";
    const std::string name   = file_name(compat, ns, hash);
    EXPECT(name == "0123456789abcdef-fedcba9876543210-00112233445566778899aabbccddeeff.cache", "name layout");
    EXPECT(file_ns(name) == ns, "the namespace comes back from the name");
    EXPECT(file_ns(name + ".tmp").empty(), "a partial file is not a cache file");
    EXPECT(file_ns("0123456789abcdef-00112233445566778899aabbccddeeff.cache").empty(), "the upstream name without namespace is not ours");
    EXPECT(file_ns("0123456789abcdef-fedcba987654321X-00112233445566778899aabbccddeeff.cache").empty(), "non-hex is refused");
    EXPECT(file_ns("../../../etc/passwd").empty(), "a path is refused");
}

static void test_gating() {
    speeds unknown;
    EXPECT(transfer_beats_recompute(10 * GiB, 1, unknown), "unknown speeds never block");

    // 8B f16 KV, 8k tokens = 1 GiB; GPU prefill 6000 t/s = 1.37 s
    speeds nvme{ 3e9, 6000 };
    speeds sata{ 0.5e9, 6000 };
    speeds nas { 0.11e9, 6000 };
    EXPECT(transfer_beats_recompute(GiB, 8192, nvme), "NVMe beats a fast GPU");
    EXPECT(!transfer_beats_recompute(GiB, 8192, sata), "SATA loses to a fast GPU");
    EXPECT(!transfer_beats_recompute(GiB, 8192, nas), "1 GbE NAS loses to a fast GPU");

    // the same on CPU: 600 t/s = 13.7 s
    speeds cpu_nas{ 0.11e9, 600 };
    EXPECT(transfer_beats_recompute(GiB, 8192, cpu_nas), "on CPU even a slow NAS wins");

    // the fixed overhead decides for tiny entries
    EXPECT(!transfer_beats_recompute(MiB, 10, nvme), "a tiny prefix is cheaper to compute");

    // writes: at least min_tokens, and only when a read could ever win
    EXPECT(!should_write(1000, 100 * MiB, 1024, nvme), "under 1k tokens: no write");
    EXPECT(should_write(8192, GiB, 1024, nvme), "long and fast: write");
    EXPECT(!should_write(8192, GiB, 1024, nas), "slow disk: no write");
    EXPECT(should_write(8192, GiB, 1024, unknown), "unknown speeds: write");

    // reads: only the tokens the file adds over the slot and RAM count
    EXPECT(!should_read(GiB, 8192, 8192, nvme), "nothing new: no read");
    EXPECT(!should_read(GiB, 8192, 8000, nvme), "192 new tokens do not pay for 1 GiB");
    EXPECT(should_read(GiB, 8192, 0, nvme), "the whole prefix pays for it");
}

static void test_checkpoints() {
    auto k = keep_checkpoints(0);
    EXPECT(k.empty(), "no checkpoints");
    k = keep_checkpoints(2);
    EXPECT(k.size() == 2 && k[0] && k[1], "fewer than the limit: keep all");
    k = keep_checkpoints(3);
    EXPECT(k[0] && k[1] && k[2], "exactly the limit: keep all");
    k = keep_checkpoints(32);
    size_t n = 0;
    for (bool b : k) {
        n += b;
    }
    EXPECT(n == 3, "32 checkpoints: keep 3");
    EXPECT(k[0] && k[30] && k[31] && !k[1] && !k[29], "keep the first (system prompt) and the last two");
    k = keep_checkpoints(5, 0);
    EXPECT(!k[0] && !k[4], "keep 0: none");
}

static void test_meter() {
    prefill_meter m;
    m.observe(100, 0.1);
    EXPECT(m.tps == 0, "short prompts are not measured");
    m.observe(1000, 0);
    EXPECT(m.tps == 0, "no time, no measure");
    m.observe(1000, 1.0);
    EXPECT(m.tps == 1000, "the first reading is taken as is");
    m.observe(2000, 1.0);
    EXPECT(m.tps > 1000 && m.tps < 2000, "later readings are averaged");
}

static void test_retention() {
    EXPECT(!expired(1000000, 0), "ttl 0 never expires");
    EXPECT(!expired(3600, 7200), "younger than the ttl");
    EXPECT(expired(7201, 7200), "older than the ttl");

    // quota of one namespace, sizes oldest first
    EXPECT(quota_evictions({ 10, 20, 30 }, 5, 0) == 0, "no quota");
    EXPECT(quota_evictions({ 10, 20, 30 }, 5, 100) == 0, "fits");
    EXPECT(quota_evictions({ 10, 20, 30 }, 50, 100) == 1, "evict the oldest only");
    EXPECT(quota_evictions({ 10, 20, 30 }, 80, 100) == 3, "evict all three");
    EXPECT(quota_evictions({ 10, 20, 30 }, 101, 100) == -1, "larger than the quota: skip");

    EXPECT(queue_drops({ 100, 100 }, 50, 300) == 0, "the queue has room");
    EXPECT(queue_drops({ 100, 100 }, 150, 300) == 1, "drop the oldest queued");
    EXPECT(queue_drops({}, 400, 300) == -1, "never fits");

    EXPECT(queue_limit(0) == 4 * GiB, "no RAM limit: 4 GiB");
    EXPECT(queue_limit(128 * MiB) == 256 * MiB, "tiny RAM cache: at least 256 MiB");
    EXPECT(queue_limit(512 * MiB) == 512 * MiB, "small RAM cache: the whole cache, so any state fits");
    EXPECT(queue_limit(2048 * MiB) == 2048 * MiB, "2 GiB: the whole cache");
    EXPECT(queue_limit(4096 * MiB) == 3 * GiB, "4 GiB: 3 GiB, more than half");
    EXPECT(queue_limit(8192 * MiB) == 4 * GiB, "8 GiB: half, above the old 2 GiB ceiling");
    EXPECT(queue_limit(16384 * MiB) == 8 * GiB, "16 GiB: half, no fixed ceiling");

    // The measured case: one state of a 40k-token chat is 1.25 GiB. From a
    // 2.5 GiB cache up it fits the queue twice, and it is never dropped alone.
    const uint64_t state = 1280 * MiB;
    for (uint64_t c = 2560 * MiB; c <= 64 * GiB; c += 512 * MiB) {
        EXPECT(queue_limit(c) >= 2 * state, "a 1.25 GiB state fits the queue twice");
        EXPECT(queue_drops({ state }, state, queue_limit(c)) == 0, "a second 1.25 GiB state drops nothing");
    }
    for (uint64_t c = 256 * MiB; c <= 64 * GiB; c += 256 * MiB) {
        EXPECT(queue_drops({}, std::min<uint64_t>(c, queue_whole_max), queue_limit(c)) == 0,
               "the largest state the RAM cache holds (up to 3 GiB) is never dropped alone");
    }
}

static void test_state_arena() {
    // the cache limit plus a quarter (at least 512 MiB) for the checkpoints
    EXPECT(state_arena_bytes(8192, 70 * GiB, 128 * GiB) == 10240 * MiB, "8 GiB cache, 70 of 128 GiB free: 10 GiB");
    EXPECT(state_arena_bytes(1024, 70 * GiB, 128 * GiB) == 1536 * MiB, "1 GiB cache: 512 MiB more");
    EXPECT(state_arena_bytes(-1, 70 * GiB, 128 * GiB) == 10240 * MiB, "no limit: the llama.cpp default");
    EXPECT(state_arena_bytes(0, 70 * GiB, 128 * GiB) == 512 * MiB, "no cache: the checkpoints only");
    // the caps: an eighth of the host, half of the free memory
    EXPECT(state_arena_bytes(8192, 70 * GiB, 32 * GiB) == 4 * GiB, "32 GiB host: an eighth");
    EXPECT(state_arena_bytes(8192, 3 * GiB, 128 * GiB) == 1536 * MiB, "3 GiB free: half of it");
    EXPECT(state_arena_bytes(8192, 400 * MiB, 128 * GiB) == 0, "under 512 MiB free: no arena");
    EXPECT(state_arena_bytes(8192, 0, 128 * GiB) == 0, "unknown free memory: no arena");
    EXPECT(state_arena_bytes(8192, 70 * GiB, 0) == 0, "unknown host memory: no arena");
    // the size override is still at most half of the free memory, and not under 256 MiB
    EXPECT(state_arena_bytes(8192, 70 * GiB, 128 * GiB, 300) == 300 * MiB, "override 300 MiB");
    EXPECT(state_arena_bytes(8192, 70 * GiB, 16 * GiB, 4096) == 4 * GiB, "override above an eighth of the host");
    EXPECT(state_arena_bytes(8192, 2 * GiB, 128 * GiB, 4096) == 1 * GiB, "override above half of the free memory");
    EXPECT(state_arena_bytes(8192, 70 * GiB, 128 * GiB, 100) == 0, "override under 256 MiB: no arena");
}

static void test_auto_cache_ram() {
    EXPECT(auto_cache_ram(false, false), "nothing set: the backend sizes the cache");
    EXPECT(!auto_cache_ram(true, false), "cache_ram in the model file wins");
    EXPECT(!auto_cache_ram(false, true), "--cache-ram in the flags wins");

    EXPECT(auto_cache_ram_mib(0, 128 * GiB, host_memory::unified) == 8192, "unknown free memory: llama.cpp's default");

    // Worked by hand. 128 GiB unified, 70 GiB free: reserve 16 GiB (an eighth),
    // 54 GiB spare, a quarter is 13.5 GiB, half of it for the cache: 6912 MiB.
    EXPECT(auto_cache_ram_mib(70 * GiB, 128 * GiB, host_memory::unified) == 6912, "unified, 70 of 128 GiB free: 6912 MiB");
    EXPECT(auto_cache_ram_mib(70 * GiB, 128 * GiB, host_memory::system) == 6912, "system memory: the same quarter");
    // 64 GiB, 40 GiB free: reserve 8 GiB, 32 GiB spare. Discrete: a third, halved, 5461 MiB;
    // system: a quarter, halved, 4096 MiB.
    EXPECT(auto_cache_ram_mib(40 * GiB, 64 * GiB, host_memory::discrete) == 5461, "discrete, 40 of 64 GiB free: 5461 MiB");
    EXPECT(auto_cache_ram_mib(40 * GiB, 64 * GiB, host_memory::system) == 4096, "system, 40 of 64 GiB free: 4096 MiB");
    // 32 GiB, 20 GiB free: reserve 4 GiB (the floor of the reserve), 16 GiB spare, 2048 MiB.
    EXPECT(auto_cache_ram_mib(20 * GiB, 32 * GiB, host_memory::unified) == 2048, "small host: the 4 GiB reserve floor");
    EXPECT(auto_cache_ram_mib(100 * GiB, 128 * GiB, host_memory::discrete) == 8192, "plenty of host RAM: capped at 8192 MiB");
    EXPECT(auto_cache_ram_mib(512 * GiB, 512 * GiB, host_memory::unified) == 8192, "never above 8192 MiB");
    EXPECT(auto_cache_ram_mib(3 * GiB, 16 * GiB, host_memory::system) == 256, "below the reserve: the 256 MiB floor");
    EXPECT(auto_cache_ram_mib(5 * GiB, 16 * GiB, host_memory::system) == 256, "just above the reserve: the floor");
    EXPECT(auto_cache_ram_mib(1, 16 * GiB, host_memory::system) == 256, "known, and no room at all: the floor");

    // Whatever the reading, the cache and its queue stay below the free memory less the smallest
    // reserve (4 GiB), or the cache is at the floor.
    for (uint64_t avail = 1 * GiB; avail <= 256 * GiB; avail += 3 * GiB) {
        for (auto kind : { host_memory::unified, host_memory::discrete, host_memory::system }) {
            const uint64_t c = (uint64_t) auto_cache_ram_mib(avail, 256 * GiB, kind) * MiB;
            EXPECT(c == 256 * MiB || (avail > 4 * GiB && c + queue_limit(c) <= avail - 4 * GiB), "cache and queue fit the free memory");
            EXPECT(c <= 8192 * MiB, "at most 8192 MiB");
        }
    }
}

// Paged serving keeps preempted slots that cannot be read again in a RAM stash capped by cache_ram
// (serving_policy::stash_fits). The automatic size must leave it room for the KV cache of the
// contexts, up to the 8192 MiB cap it had before.
static void test_paged_stash_floor() {
    EXPECT(stash_floor_mib(0) == 0, "no paged serving: no floor");
    EXPECT(stash_floor_mib(1) == 1, "a byte needs a MiB");
    EXPECT(stash_floor_mib(6 * GiB + 1) == 6145, "rounded up to whole MiB");
    EXPECT(stash_floor_mib(20 * GiB) == 8192, "at most the default the stash had before");

    // Little free memory: on its own the size is the 256 MiB floor, which would refuse every stash.
    const uint64_t kv = 6 * GiB;
    EXPECT(!serving_policy::stash_fits(0, kv, auto_cache_ram_mib(3 * GiB, 16 * GiB, host_memory::system)),
           "without the floor a 6 GiB KV cache does not fit the stash");
    const long floored = auto_cache_ram_mib(3 * GiB, 16 * GiB, host_memory::system, kv);
    EXPECT(floored == 6144, "the floor is the KV cache");
    EXPECT(serving_policy::stash_fits(0, kv, floored), "with the floor the whole KV cache fits the stash");
    EXPECT(serving_policy::stash_fits(kv / 2, kv / 2, floored), "two halves fit together");
    EXPECT(auto_cache_ram_mib(70 * GiB, 128 * GiB, host_memory::unified, 2 * GiB) == 6912, "a floor below the size changes nothing");

    // Over 8 GiB of KV cache the stash keeps the 8192 MiB cap llama.cpp's default gave it.
    const long big = auto_cache_ram_mib(3 * GiB, 16 * GiB, host_memory::system, 20 * GiB);
    EXPECT(big == 8192, "a 20 GiB KV cache: the stash keeps 8192 MiB");
    for (uint64_t need = 64 * MiB; need <= 32 * GiB; need += 448 * MiB) {
        for (uint64_t avail : { (uint64_t) 0, (uint64_t) 1, 2 * GiB, 8 * GiB, 64 * GiB }) {
            const long mib = auto_cache_ram_mib(avail, 64 * GiB, host_memory::unified, need);
            EXPECT(serving_policy::stash_fits(0, std::min<uint64_t>(need, 8192 * MiB), mib),
                   "the stash takes the KV cache up to 8192 MiB, whatever the free memory");
        }
    }
}

// size_prompt_cache: what a load decides from its options and its memory.
static void test_plan_cache_ram() {
    cache_ram_input in;
    in.avail = 70 * GiB;
    in.total = 128 * GiB;
    in.kind  = host_memory::unified;

    in.cache_ram_mib = 8192;
    auto p = plan_cache_ram(in);
    EXPECT(p.resize && p.report && p.mib == 6912 && p.set_by == "auto", "nothing set: sized, reported as auto");

    in.option_set = true;
    in.cache_ram_mib = 4096;
    p = plan_cache_ram(in);
    EXPECT(!p.resize && p.report && p.mib == 4096 && p.set_by == "model", "cache_ram in the file: kept, reported as model");

    in.option_set = false;
    in.flag_set = true;
    in.cache_ram_mib = 2048;
    p = plan_cache_ram(in);
    EXPECT(!p.resize && p.mib == 2048 && p.set_by == "model", "--cache-ram: kept");

    in.flag_set = false;
    in.cache_ram_mib = 0;
    p = plan_cache_ram(in);
    EXPECT(!p.resize && !p.report, "cache_ram 0: off, nothing to report, never turned on");
    in.cache_ram_mib = -1;
    p = plan_cache_ram(in);
    EXPECT(!p.resize && !p.report, "no limit: left alone");

    in.cache_ram_mib = 8192;
    in.avail = 3 * GiB;
    in.total = 16 * GiB;
    in.kind = host_memory::system;
    in.stash_need = 5 * GiB;
    p = plan_cache_ram(in);
    EXPECT(p.resize && p.mib == 5120, "paged serving: the stash floor holds on a small host");
}

// The free memory: MemAvailable counts a mapped model as free; the cgroups cap it.
static void test_free_after_load() {
    EXPECT(free_after_load(0, 10 * GiB, {}) == 0, "no MemAvailable: not known");
    EXPECT(free_after_load(60 * GiB, 0, {}) == 60 * GiB, "a model read into memory is already used");
    EXPECT(free_after_load(60 * GiB, 20 * GiB, {}) == 40 * GiB, "the mapped weights are taken off");
    EXPECT(free_after_load(10 * GiB, 20 * GiB, {}) == 1, "a mapping larger than the free memory: known, no room");
    EXPECT(free_after_load(60 * GiB, 20 * GiB, { { 32 * GiB, 30 * GiB } }) == 2 * GiB, "a cgroup with 2 GiB of room caps it");
    EXPECT(free_after_load(60 * GiB, 0, { { 0, 5 * GiB } }) == 60 * GiB, "a level without a limit does nothing");
    EXPECT(free_after_load(60 * GiB, 0, { { 48 * GiB, 8 * GiB }, { 16 * GiB, 12 * GiB } }) == 4 * GiB,
           "the tightest level of the hierarchy wins");
    EXPECT(free_after_load(60 * GiB, 0, { { 8 * GiB, 9 * GiB } }) == 1, "a cgroup over its limit: known, no room");

    EXPECT(host_total(128 * GiB, {}) == 128 * GiB, "MemTotal");
    EXPECT(host_total(128 * GiB, { { 0, 0 }, { 32 * GiB, 0 }, { 64 * GiB, 0 } }) == 32 * GiB, "the smallest cgroup limit");
    EXPECT(host_total(0, { { 32 * GiB, 0 } }) == 32 * GiB, "no MemTotal: the limit");

    EXPECT(cgroup_v2_path("0::/system.slice/localai.service\n") == "/system.slice/localai.service", "the v2 line");
    EXPECT(cgroup_v2_path("12:memory:/docker/abc\n0::/\n") == "/", "v1 lines first");
    EXPECT(cgroup_v2_path("12:memory:/docker/abc\n") == "", "cgroup v1 only: none");
    EXPECT(cgroup_v2_path("0::/a/b\r\n") == "/a/b", "a carriage return is not part of the path");
    const auto dirs = cgroup_dirs("/sys/fs/cgroup", "/system.slice/localai.service");
    EXPECT(dirs.size() == 3 && dirs[0] == "/sys/fs/cgroup/system.slice/localai.service" &&
           dirs[1] == "/sys/fs/cgroup/system.slice" && dirs[2] == "/sys/fs/cgroup", "own level, the parents, the root");
    EXPECT(cgroup_dirs("/sys/fs/cgroup", "/").size() == 1, "a cgroup namespace: the root of the mount");
    EXPECT(cgroup_dirs("/sys/fs/cgroup", "").size() == 1, "no path: the root of the mount");
    EXPECT(cgroup_dirs("/sys/fs/cgroup", "/../etc").size() == 1, "a path that leaves the mount is not followed");
}

static void test_memory_kind() {
    EXPECT(memory_kind_of(true, 0) == host_memory::unified, "a unified GPU");
    EXPECT(memory_kind_of(true, 10 * GiB) == host_memory::unified, "a unified GPU with weights on it");
    EXPECT(memory_kind_of(false, 10 * GiB) == host_memory::discrete, "weights in device memory: discrete");
    EXPECT(memory_kind_of(false, 0) == host_memory::system,
           "no weights on a device (n_gpu_layers -1 placed none, or 0): system");
}

// patches/0340: the resize and the write queue that follows it.
static void test_resize() {
    EXPECT(resized_limit(true, 8192 * MiB, 6912) == 6912 * MiB, "a cache with a limit takes the new size");
    EXPECT(resized_limit(false, 0, 6912) == 0, "no cache (a decision model): no resize");
    EXPECT(resized_limit(true, 0, 6912) == 0, "a cache without a limit stays without one");
    EXPECT(resized_limit(true, 8192 * MiB, 0) == 0, "0 is no size: the cache is not turned off");
    EXPECT(resized_limit(true, 8192 * MiB, -1) == 0, "-1 is no size");

    EXPECT(resized_queue_limit(0, 6912 * MiB) == 0, "synchronous writes stay synchronous");
    EXPECT(resized_queue_limit(4 * GiB, 6912 * MiB) == 3456 * MiB, "the queue follows the new size: half of 6912 MiB");
    EXPECT(resized_queue_limit(4 * GiB, 2 * GiB) == 2 * GiB, "a 2 GiB cache: the whole cache");
    EXPECT(resized_queue_limit(4 * GiB, 0) == 4 * GiB, "no size: unchanged");
}

// The watermarks use a fake filesystem: free and total bytes as numbers.
static void test_watermarks() {
    const uint64_t big = 1000 * GiB; // low = 50 GiB (ceiling), critical = 10 GiB (ceiling)
    EXPECT(low_watermark(big) == 50 * GiB, "large disk: 15% clamped to the 50 GiB ceiling");
    EXPECT(low_watermark(200 * GiB) == 30 * GiB, "middle disk: 15%");
    EXPECT(low_watermark(20 * GiB) == 10 * GiB, "small disk: at least 10 GiB");
    EXPECT(low_watermark(1900 * GiB) == 50 * GiB, "a 1.9 TB disk asks for 50 GiB, not 285 GiB");
    EXPECT(critical_watermark(big) == 10 * GiB, "critical: 5% clamped to 10 GiB");
    EXPECT(critical_watermark(100 * GiB) == 5 * GiB, "critical on a small disk: 5%");

    using L = disk_level;
    EXPECT(classify(500 * GiB, big, L::ok) == L::ok, "plenty of space");
    EXPECT(classify(195 * GiB, 1900 * GiB, L::ok) == L::ok, "195 GiB free on a big disk keeps the cache on");
    EXPECT(classify(40 * GiB, big, L::ok) == L::low, "below the low watermark: low");
    EXPECT(classify(5 * GiB, big, L::low) == L::critical, "below the critical watermark: critical");
    EXPECT(classify(40 * GiB, big, L::critical) == L::critical, "from critical, stay off until above low");
    EXPECT(classify(60 * GiB, big, L::critical) == L::ok, "above low again: back on");
    EXPECT(classify(40 * GiB, big, L::low) == L::low, "low stays low");
    EXPECT(classify(0, 0, L::critical) == L::ok, "no numbers: no watermark");

    EXPECT(bytes_to_free(60 * GiB, big) == 0, "nothing to give back");
    EXPECT(bytes_to_free(40 * GiB, big) == 10 * GiB, "give back down to the low watermark");

    EXPECT(room_for(GiB, 100 * GiB, big), "a write that stays above low");
    EXPECT(!room_for(GiB, 50 * GiB, big), "a write that would cross low");
    EXPECT(!room_for(300 * GiB, 200 * GiB, big), "a write larger than the free space");
    EXPECT(room_for(GiB, 0, 0), "no numbers: allowed");

    // settable thresholds: a small disk or a test
    watermarks w;
    w.low      = 2 * GiB;
    w.critical = GiB;
    EXPECT(classify(3 * GiB, big, L::ok, w) == L::ok, "above the set low watermark");
    EXPECT(classify(1536 * MiB, big, L::ok, w) == L::low, "below the set low watermark");
    EXPECT(classify(512 * MiB, big, L::low, w) == L::critical, "below the set critical watermark");
    EXPECT(bytes_to_free(GiB + GiB / 2, big, w) == GiB / 2, "give back down to the set low watermark");
    watermarks inverted;
    inverted.low      = GiB;
    inverted.critical = 4 * GiB;
    EXPECT(critical_watermark(big, inverted) == GiB, "critical never above low");
    disk_options o;
    o.low_free_mib  = 1024;
    o.crit_free_mib = 512;
    EXPECT(watermarks_of(o).low == GiB && watermarks_of(o).critical == GiB / 2, "options in MiB");
}

// Write less: only prefixes seen in two requests.
static void test_reuse() {
    EXPECT(reused_tokens({}, 64) == 0, "no blocks");
    EXPECT(reused_tokens({ 1, 1, 1 }, 64) == 0, "seen once: not reused");
    EXPECT(reused_tokens({ 3, 2, 2, 1 }, 64) == 192, "the first three blocks were seen twice");
    EXPECT(reused_tokens({ 2, 1, 2 }, 64) == 64, "a prefix ends at the first block seen once");

    EXPECT(!likely_reused(960, 1024, 64), "under min tokens");
    EXPECT(likely_reused(1024, 1024, 64), "at min tokens");
    EXPECT(!likely_reused(0, 0, 64), "at least one block");

    seen_counter<salt_t, sha_bucket> seen(4);
    const std::vector<salt_t> sys  = { salt_of(1), salt_of(2) };
    const std::vector<salt_t> turn = { salt_of(1), salt_of(2), salt_of(3) };
    seen.observe(sys);
    EXPECT(reused_tokens(seen.counts(turn), 64) == 0, "one request: nothing is reused");
    seen.observe(turn);
    EXPECT(reused_tokens(seen.counts(turn), 64) == 128, "the shared system prompt is reused, the tail is not");

    // bounded: old hashes are forgotten, recent ones kept
    seen_counter<salt_t, sha_bucket> small(2);
    small.observe({ salt_of(10) });
    small.observe({ salt_of(10) });
    small.observe({ salt_of(11), salt_of(12) });
    small.observe({ salt_of(13), salt_of(14) });
    EXPECT(small.count(salt_of(10)) == 0, "the oldest generation is dropped");
    EXPECT(small.count(salt_of(13)) == 1, "the newest is kept");
    small.observe({ salt_of(13) });
    EXPECT(small.count(salt_of(13)) == 2, "a count survives a generation move");
}

static void test_block_chain() {
    std::vector<int32_t> a(200);
    for (size_t i = 0; i < a.size(); i++) {
        a[i] = (int32_t) (i * 7 + 1);
    }
    const salt_t zero = salt_of(0);

    const auto ca = block_chain(a.data(), a.size(), zero, 64);
    EXPECT(ca.size() == 3, "200 tokens hold three full blocks of 64");
    EXPECT(block_chain(a.data(), 63, zero, 64).empty(), "under one block: no chain");
    EXPECT(block_chain(a.data(), a.size(), zero, 0).empty(), "block 0 is refused");

    // a longer prompt with the same start shares the chain as far as the tokens agree
    std::vector<int32_t> b = a;
    b[100] = -5; // second block (64..127) differs
    const auto cb = block_chain(b.data(), b.size(), zero, 64);
    EXPECT(cb[0] == ca[0], "the first block is shared");
    EXPECT(cb[1] != ca[1] && cb[2] != ca[2], "a block after the change differs, the chain never rejoins");

    // the tail after the last block does not matter
    std::vector<int32_t> c(a.begin(), a.begin() + 192);
    EXPECT(block_chain(c.data(), c.size(), zero, 64) == ca, "same blocks, same chain");

    // another namespace shares nothing
    const auto cs = block_chain(a.data(), a.size(), salt_of(9), 64);
    EXPECT(cs[0] != ca[0] && cs[1] != ca[1] && cs[2] != ca[2], "the salt seeds the chain");

    // media: same placeholder tokens, another image
    const std::vector<std::array<uint64_t, 3>> m1 = { { 70, 16, 111 } };
    const std::vector<std::array<uint64_t, 3>> m2 = { { 70, 16, 222 } };
    const auto d1 = block_chain(a.data(), a.size(), zero, 64, m1);
    const auto d2 = block_chain(a.data(), a.size(), zero, 64, m2);
    EXPECT(d1[0] == ca[0] && d2[0] == ca[0], "blocks before the media chunk are unchanged");
    EXPECT(d1[1] != d2[1] && d1[1] != ca[1], "the media id changes the block of its first token");

    // it counts requests with the seen counter
    seen_counter<uint64_t, u64_bucket> seen;
    seen.observe(ca);
    seen.observe(cb);
    EXPECT(reused_tokens(seen.counts(ca), block_tokens) == 64, "two requests share the first block only");
}

static void test_resolve() {
    disk_options o;
    EXPECT(resolve_disk(o, "/data/prompt-cache", 8192).on, "on by default");
    EXPECT(resolve_disk(o, "", 8192).info.empty(), "no root and not asked for: off, quietly");
    EXPECT(!resolve_disk(o, "", 8192).on, "no root: off");
    o.enabled = 1;
    EXPECT(!resolve_disk(o, "", 8192).info.empty(), "asked for without a root: off, with a reason");
    EXPECT(!resolve_disk(o, "/data", 0).on, "no RAM cache: off");
    o.enabled = 0;
    EXPECT(!resolve_disk(o, "/data", 8192).on, "prompt_cache_disk:false wins");

    disk_options d;
    EXPECT(ttl_seconds(d) == 7 * 24 * 3600, "default ttl: 7 days");
    d.ttl_hours = 0;
    EXPECT(ttl_seconds(d) == 0, "ttl 0: never");
    EXPECT(min_tokens(d) == 1024, "default min tokens");
    d.min_tokens = 64;
    EXPECT(min_tokens(d) == 64, "min tokens option");
}

// The numbers a node gives every backend through the environment.
static void test_env() {
    std::map<std::string, std::string> env = {
        { "LOCALAI_PROMPT_CACHE_TTL_HOURS", "24" },
        { "LOCALAI_PROMPT_CACHE_MIN_TOKENS", "512" },
        { "LOCALAI_PROMPT_CACHE_MIN_REUSE", "3" },
        { "LOCALAI_PROMPT_CACHE_MAX_CHECKPOINTS", "1" },
        { "LOCALAI_PROMPT_CACHE_LOAD_OVERHEAD_MS", "120" },
        { "LOCALAI_PROMPT_CACHE_QUOTA_MIB", "x" },
        { "LOCALAI_PROMPT_CACHE_LOW_FREE_MIB", "-5" },
        { "LOCALAI_PROMPT_CACHE_CRITICAL_FREE_MIB", "" },
    };
    const auto get = [&](const char * n) -> const char * {
        auto it = env.find(n);
        return it == env.end() ? nullptr : it->second.c_str();
    };
    disk_options o;
    apply_env(o, get);
    EXPECT(ttl_seconds(o) == 24 * 3600, "ttl from the env");
    EXPECT(min_tokens(o) == 512, "min tokens from the env");
    EXPECT(min_reuse(o) == 3, "reuse count from the env");
    EXPECT(max_checkpoints_of(o) == 1, "checkpoints from the env");
    EXPECT(overhead_seconds(o) > 0.119 && overhead_seconds(o) < 0.121, "load overhead from the env");
    EXPECT(o.quota_mib == 0, "a malformed value is ignored");
    EXPECT(o.low_free_mib == 0, "a negative value is ignored");
    EXPECT(o.crit_free_mib == 0, "an empty value is ignored");

    disk_options d;
    apply_env(d, [](const char *) -> const char * { return nullptr; });
    EXPECT(ttl_seconds(d) == 7 * 24 * 3600 && min_tokens(d) == 1024 && min_reuse(d) == 2 &&
           max_checkpoints_of(d) == 3 && overhead_seconds(d) == load_overhead_s, "no env: the defaults");

    // a model option set after the env wins
    apply_env(d, get);
    d.min_tokens = 2048;
    EXPECT(min_tokens(d) == 2048, "a model option wins over the env");

    // the reuse count and the overhead change the decisions
    EXPECT(reused_tokens({ 2, 2, 1 }, 64, 3) == 0, "three requests needed, two seen");
    EXPECT(reused_tokens({ 3, 3, 2 }, 64, 3) == 128, "three requests seen for two blocks");
    speeds s{ 1e9, 1000 };
    EXPECT(transfer_beats_recompute(1000000, 100, s), "default overhead: a small entry pays");
    s.overhead_s = 1.0;
    EXPECT(!transfer_beats_recompute(1000000, 100, s), "a large overhead: it does not");
}

static void test_fork() {
    EXPECT(switch_on(nullptr), "fork");
    EXPECT(switch_on("1"), "fork");
    EXPECT(!switch_on("0"), "fork");
    // next turn: diverges after the checkpoint 4 tokens before the previous prompt end
    EXPECT(!is_fork(997, 996), "fork");
    EXPECT(!is_fork(996, 996), "fork");
    // another conversation with the same system prompt
    EXPECT(is_fork(600, 996), "fork");
    // a prompt without checkpoints is never a fork
    EXPECT(!is_fork(0, 0), "fork");
}

// The device class in the compat id (patches/0361): one class per kind of
// device, CUDA and ROCm share, and a split model is a class of its own.
static void test_device_class() {
    EXPECT(device_class({ "CUDA", "CUDA" }) == "gpu", "device class");
    EXPECT(device_class({ "ROCm", "ROCm" }) == "gpu", "device class");
    EXPECT(device_class({ "CPU" }) == "cpu", "device class");
    EXPECT(device_class({ "MTL" }) == "metal", "device class");
    EXPECT(device_class({ "Vulkan" }) == "vulkan", "device class");
    EXPECT(device_class({ "SYCL" }) == "sycl", "device class");
    EXPECT(device_class({ "CUDA", "CPU" }) == "gpu+cpu", "device class");
    EXPECT(device_class({ "CPU", "CUDA", "CPU" }) == "gpu+cpu", "the order of the layers does not count");
    EXPECT(device_class({ "Vulkan", "CUDA" }) == device_class({ "CUDA", "Vulkan" }), "device class");
    EXPECT(device_class({ "Foo" }) == "foo", "unknown stays separate");
    EXPECT(device_class({ "RPC[127.0.0.1:50052]" }) == "rpc", "not the endpoint, its port can change at each start");
    EXPECT(device_class({}) == "cpu", "device class");
}

int main() {
    test_env();
    test_salt();
    test_file_names();
    test_gating();
    test_checkpoints();
    test_meter();
    test_retention();
    test_watermarks();
    test_auto_cache_ram();
    test_paged_stash_floor();
    test_state_arena();
    test_plan_cache_ram();
    test_free_after_load();
    test_memory_kind();
    test_resize();
    test_reuse();
    test_block_chain();
    test_resolve();
    test_fork();
    test_device_class();
    if (failures > 0) {
        std::fprintf(stderr, "%d prompt cache policy check(s) failed\n", failures);
        return 1;
    }
    std::printf("prompt cache policy: all checks passed\n");
    return 0;
}
