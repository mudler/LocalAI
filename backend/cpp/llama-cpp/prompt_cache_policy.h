// Decisions of the disk prompt cache (patches/0007-prompt-cache-disk-localai.patch).
//
// LocalAI-owned and free of llama.cpp types, so prompt_cache_policy_test.cpp
// tests it without a build of the backend. prepare.sh copies it next to
// tools/server/server-slot-sched.cpp, which includes it; the hooks only
// collect sizes, times and names and act on these answers.
#pragma once

#include <algorithm>
#include <array>
#include <cstddef>
#include <cstdint>
#include <cstdlib>
#include <string>
#include <unordered_map>
#include <vector>

namespace prompt_cache_policy {

using salt_t = std::array<uint8_t, 32>;

// A load costs more than the read: the state is parsed, then copied to the
// device. Rough, and on the safe side for small entries.
constexpr double load_overhead_s = 0.05;

// Prompts shorter than this are never written: on a GPU the saving is below
// about 0.2 s and every save costs a write.
constexpr uint64_t default_min_tokens = 1024;

// Prompt speed is measured on prompts at least this long; short prompts are
// dominated by fixed costs and would underestimate it.
constexpr uint64_t meter_min_tokens = 256;

// Hybrid and recurrent models: a checkpoint is a whole recurrent state (tens
// of MiB), so a file keeps only this many.
constexpr size_t max_checkpoints = 3;

// Fork rule of the RAM prompt cache for hybrid, recurrent and SWA models
// (patches/0101-checkpoint-fork.patch). The switch is on unless its variable
// is "0".
inline bool switch_on(const char * value) {
    return value == nullptr || std::string(value) != "0";
}

// Whether a new prompt forks a cached conversation instead of continuing it: it
// shares less than the last checkpoint of the cached prompt covers. A next turn
// diverges after that checkpoint (4 tokens before the end of the previous
// prompt), another conversation with the same system prompt diverges before it.
// n_ckpt_last is 0 for a prompt without checkpoints.
inline bool is_fork(int64_t n_shared, int64_t n_ckpt_last) {
    return n_shared < n_ckpt_last;
}

// Transfer speed of the cache tier and prompt speed of the model. 0 = not
// known yet. The rule is "transfer time against recompute time", so the same
// gate fits a network tier: there transfer_bps is the measured network read
// speed.
struct speeds {
    double transfer_bps = 0;               // bytes per second, cold read of the cache tier
    double prefill_tps  = 0;               // prompt tokens per second of this model
    double overhead_s   = load_overhead_s; // fixed cost of one load besides the transfer
};

// True when fetching `bytes` from the cache tier is faster than computing
// `n_tokens` prompt tokens again. Unknown speeds do not block: the first start of a model
// has no prompt speed yet, and the gate is meant to stop slow disks, not to
// delay the first hit.
inline bool transfer_beats_recompute(uint64_t bytes, uint64_t n_tokens, const speeds & s) {
    if (s.transfer_bps <= 0 || s.prefill_tps <= 0) {
        return true;
    }
    const double t_read      = (double) bytes / s.transfer_bps + s.overhead_s;
    const double t_recompute = (double) n_tokens / s.prefill_tps;
    return t_read < t_recompute;
}

// Write an entry only if it is long enough and could ever be read back faster
// than it is computed.
inline bool should_write(uint64_t n_tokens, uint64_t bytes, uint64_t min_tokens, const speeds & s) {
    return n_tokens >= min_tokens && transfer_beats_recompute(bytes, n_tokens, s);
}

// Read an entry only if the tokens it adds over what the slot or the RAM cache
// already give (n_have) are cheaper to read than to compute.
inline bool should_read(uint64_t bytes, uint64_t n_reused, uint64_t n_have, const speeds & s) {
    if (n_reused <= n_have) {
        return false;
    }
    return transfer_beats_recompute(bytes, n_reused - n_have, s);
}

// Which checkpoints of a prompt go to disk, oldest first. The first one sits
// near the end of the first user message (system prompt and tools: "same
// agent, new conversation"); the last ones serve "same conversation, next
// turn".
inline std::vector<bool> keep_checkpoints(size_t n, size_t keep = max_checkpoints) {
    std::vector<bool> res(n, false);
    if (keep == 0 || n == 0) {
        return res;
    }
    if (n <= keep) {
        std::fill(res.begin(), res.end(), true);
        return res;
    }
    res[0] = true;
    for (size_t i = n - (keep - 1); i < n; i++) {
        res[i] = true;
    }
    return res;
}

// Moving average of the prompt speed.
struct prefill_meter {
    double tps = 0;

    void observe(uint64_t n_tokens, double seconds) {
        if (n_tokens < meter_min_tokens || seconds <= 0) {
            return;
        }
        const double v = (double) n_tokens / seconds;
        tps = tps <= 0 ? v : 0.7 * tps + 0.3 * v;
    }
};

// An entry unused for longer than ttl_s is expired. 0 = never.
inline bool expired(int64_t age_s, int64_t ttl_s) {
    return ttl_s > 0 && age_s > ttl_s;
}

// Entries to evict so that a namespace with these entries (sizes, least
// recently used first) can take `incoming` more bytes under `quota` (0 = no
// quota). Returns the count of the oldest entries to remove, or -1 when the
// incoming entry alone exceeds the quota.
inline long quota_evictions(const std::vector<uint64_t> & sizes, uint64_t incoming, uint64_t quota) {
    if (quota == 0) {
        return 0;
    }
    if (incoming > quota) {
        return -1;
    }
    uint64_t total = 0;
    for (auto v : sizes) {
        total += v;
    }
    long n = 0;
    while (total + incoming > quota && n < (long) sizes.size()) {
        total -= sizes[n];
        n++;
    }
    return n;
}

// Entries of the write queue to drop (oldest first) to queue one more of size
// `incoming` under `limit` bytes. -1 when it can never fit.
inline long queue_drops(const std::vector<uint64_t> & queued, uint64_t incoming, uint64_t limit) {
    return quota_evictions(queued, incoming, limit);
}

// Size limit of the write queue: at least half of the RAM cache. Up to a 3
// GiB cache it is the whole cache, above that half of it, and never less than
// 256 MiB. The queue holds states that left the RAM cache and wait for the
// disk, so it adds to cache_ram. A state is never larger than the RAM cache,
// so up to a 3 GiB cache the queue takes any state, and from a 2.5 GiB cache
// up a state of 1.25 GiB (a 40k-token chat of a hybrid 35B model with a q8_0
// KV cache) fits twice. A state larger than the queue is always dropped, so a
// fixed ceiling would drop every long chat of a large cache. 0 (no RAM limit)
// gets 4 GiB. The disk tier keeps its own size limit
// (prompt_cache_disk_max_size_mib): only the queue follows the RAM cache.
constexpr uint64_t queue_floor      = 256ull << 20;
constexpr uint64_t queue_whole_max  = 3ull << 30;
constexpr uint64_t queue_no_limit   = 4ull << 30;

inline uint64_t queue_limit(uint64_t cache_ram_bytes) {
    if (cache_ram_bytes == 0) {
        return queue_no_limit;
    }
    const uint64_t q = std::max(cache_ram_bytes / 2, std::min(cache_ram_bytes, queue_whole_max));
    return std::max(queue_floor, q);
}

// patches/0340: the RAM limit in bytes after a resize to mib, or 0 when the
// cache stays as it is: there is no cache, it has no limit (0), or mib is not
// a size.
inline uint64_t resized_limit(bool has_cache, uint64_t limit_bytes, int64_t mib) {
    if (!has_cache || limit_bytes == 0 || mib <= 0) {
        return 0;
    }
    return (uint64_t) mib << 20;
}

// patches/0340: the write queue limit after the RAM cache is resized to
// cache_bytes. Synchronous writes (a queue limit of 0) stay synchronous.
inline uint64_t resized_queue_limit(uint64_t current, uint64_t cache_bytes) {
    if (current == 0 || cache_bytes == 0) {
        return current;
    }
    return queue_limit(cache_bytes);
}

// The memory a load runs on, for the size of the RAM prompt cache.
enum class host_memory {
    unified,  // the GPU shares the system memory (GB10, Jetson, Apple, APUs)
    discrete, // a GPU with its own memory: the prompt cache is in host RAM, the model is not
    system,   // no GPU: the model and the caches share the system memory
};

// The memory kind of a load: unified when the GPUs share the system memory,
// discrete when some of the weights are in device memory, system when all of
// them are in host memory (no GPU, or no layer offloaded, whatever
// n_gpu_layers asked for).
inline host_memory memory_kind_of(bool unified_gpu, uint64_t device_model_bytes) {
    if (unified_gpu) {
        return host_memory::unified;
    }
    return device_model_bytes > 0 ? host_memory::discrete : host_memory::system;
}

// llama.cpp's default cache_ram, in MiB. Automatic never asks for more, so
// the fit estimates made before the load (which assume it) stay safe.
constexpr long default_cache_ram_mib = 8192;
constexpr long auto_cache_ram_min_mib = 256;

// Host memory the automatic size leaves alone: the larger of 4 GiB and an
// eighth of the memory, for the system, other models and the estimate error.
inline uint64_t auto_reserve(uint64_t total_bytes) {
    return std::max<uint64_t>(4ull << 30, total_bytes / 8);
}

// The smallest RAM cache, in MiB, that keeps the RAM stash of paged serving
// as large as it can need: the stash holds the state of preempted slots that
// cannot be read again (serving_policy::stash_fits, capped by cache_ram), and
// those states together are never larger than the KV cache and recurrent
// state of the contexts (stash_need_bytes). At most default_cache_ram_mib,
// the stash cap the load had before the automatic size. 0 without paged
// serving.
inline long stash_floor_mib(uint64_t stash_need_bytes) {
    if (stash_need_bytes == 0) {
        return 0;
    }
    const uint64_t mib = (stash_need_bytes + (1ull << 20) - 1) >> 20;
    return (long) std::min<uint64_t>(mib, (uint64_t) default_cache_ram_mib);
}

// The RAM prompt cache size, in MiB, of a model file that sets no cache_ram.
// avail_bytes is the free host memory after the model is loaded
// (free_after_load), 0 when it is not known; total_bytes is the host memory.
// The cache and its write queue (at most as large again, queue_limit)
// together take a share of the memory above the reserve: a quarter on
// unified memory and without a GPU, where the same pool holds the model and
// any other model loaded later, a third on a discrete GPU. Between
// auto_cache_ram_min_mib and default_cache_ram_mib, and never below the
// stash floor of paged serving (stash_floor_mib); unknown free memory keeps
// the default.
inline long auto_cache_ram_mib(uint64_t avail_bytes, uint64_t total_bytes, host_memory kind, uint64_t stash_need_bytes = 0) {
    if (avail_bytes == 0) {
        return default_cache_ram_mib;
    }
    const uint64_t reserve = auto_reserve(std::max(total_bytes, avail_bytes));
    const uint64_t spare   = avail_bytes > reserve ? avail_bytes - reserve : 0;
    const uint64_t share   = kind == host_memory::discrete ? spare / 3 : spare / 4;
    const long     mib     = (long) ((share / 2) >> 20);
    const long     sized   = std::min(default_cache_ram_mib, std::max(auto_cache_ram_min_mib, mib));
    return std::max(sized, stash_floor_mib(stash_need_bytes));
}

// The size of the pinned host arena for state saves (patches/0365,
// localai_state_arena), in bytes, 0 for no arena. The RAM prompt cache keeps
// its entries there, so the arena is the cache limit (cache_ram_mib, the
// llama.cpp default for -1, none for 0) plus a quarter of it, at least
// 512 MiB, for the checkpoints of the slots. override_mib, when above 0, is
// the size instead. Pinned memory cannot be paged out, so the arena is at most
// half of the memory available after the load and, without override_mib, an
// eighth of the host memory. Unknown memory and less than 256 MiB give no
// arena: the saves then register their buffers as upstream does.
constexpr uint64_t state_arena_min_bytes = 256ull << 20;
inline uint64_t state_arena_bytes(long cache_ram_mib, uint64_t avail_bytes, uint64_t total_bytes, long override_mib = 0) {
    if (avail_bytes == 0 || total_bytes == 0) {
        return 0;
    }
    uint64_t want = 0;
    if (override_mib > 0) {
        want = (uint64_t) override_mib << 20;
    } else {
        const long     mib   = cache_ram_mib < 0 ? default_cache_ram_mib : cache_ram_mib;
        const uint64_t cache = (uint64_t) mib << 20;
        want = cache + std::max<uint64_t>(cache / 4, 512ull << 20);
        want = std::min(want, total_bytes / 8);
    }
    want = std::min(want, avail_bytes / 2);
    return want >= state_arena_min_bytes ? want : 0;
}

// Whether the backend sizes the RAM prompt cache itself: only when the model
// file says nothing about it (no cache_ram option, no --cache-ram flag).
inline bool auto_cache_ram(bool option_set, bool flag_set) {
    return !option_set && !flag_set;
}

// One cgroup v2 level the backend runs under: memory.max (0 = no limit) and
// memory.current, in bytes.
struct cgroup_level {
    uint64_t max     = 0;
    uint64_t current = 0;
};

// The free host memory after the load, in bytes, 0 when it is not known (no
// MemAvailable: macOS, Windows). MemAvailable counts the page cache as free,
// and with mmap the weights in host memory are page cache: mapped_bytes, the
// host weights of a mapped, not locked load, are taken off, since the model
// reads them on every token. Each cgroup level with a limit caps the result
// at its limit less its use (its use counts the page cache of the mapped
// file, so nothing is taken off twice). A known reading with no room is 1,
// not 0.
inline uint64_t free_after_load(uint64_t mem_available, uint64_t mapped_bytes, const std::vector<cgroup_level> & levels) {
    if (mem_available == 0) {
        return 0;
    }
    uint64_t out = mem_available > mapped_bytes ? mem_available - mapped_bytes : 0;
    for (const auto & l : levels) {
        if (l.max == 0) {
            continue;
        }
        out = std::min(out, l.max > l.current ? l.max - l.current : 0);
    }
    return std::max<uint64_t>(out, 1);
}

// The host memory, in bytes: MemTotal, or the smallest cgroup limit above it.
inline uint64_t host_total(uint64_t mem_total, const std::vector<cgroup_level> & levels) {
    uint64_t out = mem_total;
    for (const auto & l : levels) {
        if (l.max > 0 && (out == 0 || l.max < out)) {
            out = l.max;
        }
    }
    return out;
}

// The cgroup v2 path of this process from /proc/self/cgroup (the "0::" line),
// "" when there is none (cgroup v1, not Linux).
inline std::string cgroup_v2_path(const std::string & proc_self_cgroup) {
    size_t p = 0;
    while (p < proc_self_cgroup.size()) {
        size_t e = proc_self_cgroup.find('\n', p);
        if (e == std::string::npos) {
            e = proc_self_cgroup.size();
        }
        if (proc_self_cgroup.compare(p, 3, "0::") == 0) {
            std::string path = proc_self_cgroup.substr(p + 3, e - p - 3);
            while (!path.empty() && (path.back() == '\r' || path.back() == ' ')) {
                path.pop_back();
            }
            return path;
        }
        p = e + 1;
    }
    return "";
}

// The cgroup directories whose memory limit applies to a process in path,
// from its own up to the root of the mount: every ancestor's limit caps it
// too. A path outside the mount (a cgroup namespace shows "/") gives the
// mount root alone.
inline std::vector<std::string> cgroup_dirs(const std::string & mount, const std::string & path) {
    std::vector<std::string> out;
    std::string p = path;
    while (!p.empty() && p != "/" && p.find("..") == std::string::npos) {
        out.push_back(mount + p);
        const size_t s = p.find_last_of('/');
        p = s == std::string::npos || s == 0 ? std::string() : p.substr(0, s);
    }
    out.push_back(mount);
    return out;
}

// What the load gives the size of the RAM prompt cache.
struct cache_ram_input {
    long        cache_ram_mib = 0;     // after the options: -1 no limit, 0 off
    bool        option_set    = false; // cache_ram in the model file
    bool        flag_set      = false; // --cache-ram among the flags
    uint64_t    avail         = 0;     // free_after_load
    uint64_t    total         = 0;     // host_total
    host_memory kind          = host_memory::system;
    uint64_t    stash_need    = 0;     // KV cache of the contexts with paged serving, else 0
};

// The size decision of a load. resize: the backend sets mib itself. report:
// engine_defaults carries the size (not for a cache that is off or has no
// limit). set_by: "auto" or "model".
struct cache_ram_plan {
    bool        resize = false;
    bool        report = false;
    long        mib    = 0;
    std::string set_by;
};

inline cache_ram_plan plan_cache_ram(const cache_ram_input & in) {
    cache_ram_plan p;
    if (in.cache_ram_mib <= 0) {
        return p;
    }
    p.report = true;
    if (!auto_cache_ram(in.option_set, in.flag_set)) {
        p.mib    = in.cache_ram_mib;
        p.set_by = "model";
        return p;
    }
    p.resize = true;
    p.mib    = auto_cache_ram_mib(in.avail, in.total, in.kind, in.stash_need);
    p.set_by = "auto";
    return p;
}

// The device class of a model, part of the compat id of its disk entries
// (patches/0361). The input is the ggml registry name of the device of each
// layer and of the output layer. A state holds what those devices computed, and
// two kinds of device do not compute the same bits, so an entry stays in its
// class. CUDA and ROCm run the same kernels and share one ("gpu"). A split
// model joins the classes of its devices, the CPU last ("gpu+cpu"). An unknown
// registry is a class of its own. The registry name of an RPC device holds its
// endpoint, which can change at each start, so it is cut.
inline std::string device_class(const std::vector<std::string> & layer_regs) {
    std::vector<std::string> classes;
    bool cpu = layer_regs.empty();
    for (const auto & reg : layer_regs) {
        std::string c;
        if (reg == "CPU") {
            cpu = true;
            continue;
        }
        if (reg == "CUDA" || reg == "ROCm") {
            c = "gpu";
        } else if (reg == "MTL") {
            c = "metal";
        } else {
            for (const char ch : reg.substr(0, reg.find('['))) {
                c += ch >= 'A' && ch <= 'Z' ? (char) (ch - 'A' + 'a') : ch;
            }
        }
        classes.push_back(c);
    }
    std::sort(classes.begin(), classes.end());
    classes.erase(std::unique(classes.begin(), classes.end()), classes.end());
    if (cpu) {
        classes.push_back("cpu");
    }
    std::string res;
    for (const auto & c : classes) {
        res += (res.empty() ? "" : "+") + c;
    }
    return res;
}

inline std::string to_hex(const uint8_t * data, size_t n) {
    static const char hex[] = "0123456789abcdef";
    std::string res;
    res.reserve(2 * n);
    for (size_t i = 0; i < n; i++) {
        res += hex[data[i] >> 4];
        res += hex[data[i] & 0xf];
    }
    return res;
}

// Parses the salt that LocalAI sends (64 hex characters). Empty is the shared
// namespace (all zeros). Anything else is refused.
inline bool parse_salt(const std::string & hex, salt_t & out) {
    out.fill(0);
    if (hex.empty()) {
        return true;
    }
    if (hex.size() != 64) {
        return false;
    }
    for (size_t i = 0; i < 32; i++) {
        uint8_t v = 0;
        for (size_t j = 0; j < 2; j++) {
            const char c = hex[2 * i + j];
            v <<= 4;
            if (c >= '0' && c <= '9') {
                v |= c - '0';
            } else if (c >= 'a' && c <= 'f') {
                v |= c - 'a' + 10;
            } else {
                return false;
            }
        }
        out[i] = v;
    }
    return true;
}

// The salt of a request that must not reach disk (zero-retention, incognito).
// Its prompts must never share a prefix with the prompts of the same user that
// may be saved, otherwise a later saved prompt would carry its cells to disk.
inline salt_t private_salt(const salt_t & salt) {
    salt_t res = salt;
    for (auto & b : res) {
        b ^= 0x5a;
    }
    return res;
}

// The namespace part of a file name: the first 16 hex characters of the salt,
// 16 zeros for the shared namespace. LocalAI computes the same value to purge
// or to apply a quota to one namespace.
inline std::string ns_id(const salt_t & salt) {
    return to_hex(salt.data(), 8);
}

// <compat16>-<ns16>-<hash32>.cache
inline std::string file_name(const std::string & compat, const std::string & ns, const std::string & hash32) {
    return compat + "-" + ns + "-" + hash32 + ".cache";
}

// The namespace of a file name, or "" when the name is not a cache file name.
inline std::string file_ns(const std::string & name) {
    // 16 + 1 + 16 + 1 + 32 + 6
    if (name.size() != 72 || name[16] != '-' || name[33] != '-' || name.compare(66, 6, ".cache") != 0) {
        return "";
    }
    for (size_t i = 0; i < 66; i++) {
        if (i == 16 || i == 33) {
            continue;
        }
        const char c = name[i];
        if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) {
            return "";
        }
    }
    return name.substr(17, 16);
}

// Free space of the filesystem that holds the cache. LocalAI's janitor uses
// the same numbers (pkg/promptcache), so the backend and the janitor agree on
// when the cache pauses.
enum class disk_level {
    ok,       // writes allowed
    low,      // below the low watermark: no new writes, evict down to it
    critical, // below the critical watermark: the disk tier is off
};

constexpr uint64_t low_watermark_min = 10ull << 30; // 10 GiB, floor of the low watermark
constexpr uint64_t low_watermark_max = 50ull << 30; // 50 GiB, ceiling of the low watermark
constexpr uint64_t critical_watermark_max = 10ull << 30; // 10 GiB, ceiling of the critical watermark

// Free-space thresholds in bytes. 0 keeps the default rule (the same as
// pkg/promptcache): low = 15% of the filesystem clamped between 10 GiB and
// 50 GiB, critical = 5% of the filesystem, at most 10 GiB.
struct watermarks {
    uint64_t low      = 0;
    uint64_t critical = 0;
};

inline uint64_t low_watermark(uint64_t total, const watermarks & w = {}) {
    if (w.low > 0) {
        return w.low;
    }
    return std::min<uint64_t>(std::max<uint64_t>(total / 100 * 15, low_watermark_min), low_watermark_max);
}

inline uint64_t critical_watermark(uint64_t total, const watermarks & w = {}) {
    const uint64_t c = w.critical > 0 ? w.critical : std::min<uint64_t>(total / 100 * 5, critical_watermark_max);
    return std::min(c, low_watermark(total, w)); // never above low
}

// The level after a new reading. Back to ok only above the low watermark, so
// a disk near a threshold does not flip on every write.
inline disk_level classify(uint64_t free, uint64_t total, disk_level prev, const watermarks & w = {}) {
    if (total == 0) {
        return disk_level::ok; // unknown: the filesystem gave no numbers
    }
    if (free < critical_watermark(total, w)) {
        return disk_level::critical;
    }
    if (free < low_watermark(total, w)) {
        return prev == disk_level::critical ? disk_level::critical : disk_level::low;
    }
    return disk_level::ok;
}

// Bytes the cache must give back to bring the free space up to the low
// watermark. 0 when there is enough free space.
inline uint64_t bytes_to_free(uint64_t free, uint64_t total, const watermarks & w = {}) {
    if (total == 0) {
        return 0;
    }
    const uint64_t low = low_watermark(total, w);
    return free < low ? low - free : 0;
}

// Can a write of `bytes` go ahead without crossing the low watermark?
inline bool room_for(uint64_t bytes, uint64_t free, uint64_t total, const watermarks & w = {}) {
    return total == 0 || (free > bytes && free - bytes >= low_watermark(total, w));
}

// Requests that must share a prefix before it is written.
constexpr uint32_t default_min_reuse = 2;

// Write less: an entry is worth writing only when its prefix was seen in at
// least min_reuse (2) requests (a multi-turn conversation, or a system or tool prefix
// that several requests share). A unique one-shot prompt is never written.
// counts[k] is the number of requests whose prompt held block k of the
// entry's hash chain. Returns the tokens of the longest such prefix.
inline uint64_t reused_tokens(const std::vector<uint32_t> & counts, uint64_t block, uint32_t min_reuse = default_min_reuse) {
    uint64_t k = 0;
    while (k < counts.size() && counts[k] >= std::max<uint32_t>(1, min_reuse)) {
        k++;
    }
    return k * block;
}

inline bool likely_reused(uint64_t reused, uint64_t min_tokens, uint64_t block) {
    return reused >= std::max(min_tokens, block);
}

// The prompts are split in blocks of this many tokens for the reuse counter. A
// prompt shorter than one block is never written.
constexpr uint64_t block_tokens = 64;

inline uint64_t mix64(uint64_t h, uint64_t v) {
    h ^= v + 0x9e3779b97f4a7c15ULL + (h << 6) + (h >> 2);
    h *= 0xff51afd7ed558ccdULL;
    h ^= h >> 33;
    return h;
}

// Chain of block hashes of a prompt: entry k covers the first (k + 1) * block
// tokens and the salt, so two prompts share entries exactly as far as their
// tokens agree and only inside one namespace. The tail after the last full
// block is not hashed. media holds {start index, n tokens, id hash} of every
// media chunk, a chunk is mixed into the block of its first token.
// The hash only counts requests (a collision means one extra write), the
// lookup of a file compares the tokens themselves.
inline std::vector<uint64_t> block_chain(const int32_t * tokens, size_t n, const salt_t & salt, uint64_t block,
                                         const std::vector<std::array<uint64_t, 3>> & media = {}) {
    std::vector<uint64_t> res;
    if (block == 0) {
        return res;
    }

    uint64_t h = 0x243f6a8885a308d3ULL;
    for (size_t i = 0; i < salt.size(); i += 8) {
        uint64_t v = 0;
        for (size_t j = 0; j < 8; j++) {
            v = (v << 8) | salt[i + j];
        }
        h = mix64(h, v);
    }

    const size_t n_blocks = n / block;
    res.reserve(n_blocks);

    auto it_media = media.begin();
    for (size_t k = 0; k < n_blocks; k++) {
        for (size_t i = k * block; i < (k + 1) * block; i++) {
            h = mix64(h, (uint32_t) tokens[i]);
        }
        for (; it_media != media.end() && (*it_media)[0] < (k + 1) * block; ++it_media) {
            h = mix64(h, (*it_media)[0]);
            h = mix64(h, (*it_media)[1]);
            h = mix64(h, (*it_media)[2]);
        }
        res.push_back(h);
    }

    return res;
}

// The block hashes are already well mixed.
struct u64_bucket {
    size_t operator()(uint64_t h) const {
        return (size_t) h;
    }
};

// Counts the requests that held each prefix block hash. Bounded: two
// generations of at most `cap` hashes each; when the current one is full the
// older one is dropped, so a hash not seen for a while is forgotten.
template <typename Hash, typename HashFn>
struct seen_counter {
    explicit seen_counter(size_t cap = 100000) : cap(cap) {}

    void observe(const std::vector<Hash> & chain) {
        for (const auto & h : chain) {
            if (cur.size() >= cap) {
                old = std::move(cur);
                cur.clear();
            }
            uint32_t prev = 0;
            auto it_old = old.find(h);
            if (it_old != old.end()) {
                prev = it_old->second;
                old.erase(it_old);
            }
            cur[h] += prev + 1;
        }
    }

    uint32_t count(const Hash & h) const {
        uint32_t res = 0;
        auto it = cur.find(h);
        if (it != cur.end()) {
            res += it->second;
        }
        it = old.find(h);
        if (it != old.end()) {
            res += it->second;
        }
        return res;
    }

    std::vector<uint32_t> counts(const std::vector<Hash> & chain) const {
        std::vector<uint32_t> res;
        res.reserve(chain.size());
        for (const auto & h : chain) {
            res.push_back(count(h));
        }
        return res;
    }

private:
    size_t cap;
    std::unordered_map<Hash, uint32_t, HashFn> cur;
    std::unordered_map<Hash, uint32_t, HashFn> old;
};

// The first 8 bytes of a SHA-256 are a good enough bucket hash.
struct sha_bucket {
    size_t operator()(const salt_t & h) const {
        uint64_t v = 0;
        for (size_t i = 0; i < 8; i++) {
            v = (v << 8) | h[i];
        }
        return (size_t) v;
    }
};

// The model options of the disk tier. Unset fields keep the defaults.
struct disk_options {
    int  enabled        = -1; // -1 unset, 0 off, 1 on
    long ttl_hours      = -1; // -1 unset (7 days), 0 never expires
    long min_tokens     = -1; // -1 unset (default_min_tokens)
    long quota_mib      = 0;  // per cache namespace, 0 none
    long max_size_mib   = 0;  // of this model's directory, 0 none
    long low_free_mib   = 0;  // low free-space watermark, 0 default rule
    long crit_free_mib  = 0;  // critical free-space watermark, 0 default rule
    long min_reuse      = -1; // -1 unset (default_min_reuse)
    long max_ckpt       = -1; // -1 unset (max_checkpoints)
    long overhead_ms    = -1; // -1 unset (load_overhead_s)
};

inline watermarks watermarks_of(const disk_options & o) {
    watermarks w;
    w.low      = (uint64_t) std::max(0L, o.low_free_mib) << 20;
    w.critical = (uint64_t) std::max(0L, o.crit_free_mib) << 20;
    return w;
}

constexpr long default_ttl_hours = 7 * 24;

struct disk_decision {
    bool        on = false;
    std::string info; // why it is off, for the log; empty when there is nothing to say
};

// The disk tier is on by default. It needs a directory from the node that
// started the backend (root) and the RAM prompt cache, which it sits under.
inline disk_decision resolve_disk(const disk_options & o, const std::string & root, long cache_ram_mib) {
    disk_decision d;
    if (o.enabled == 0) {
        return d;
    }
    if (root.empty()) {
        if (o.enabled == 1) {
            d.info = "prompt_cache_disk: LocalAI gave no cache directory (no data path), the disk prompt cache stays off";
        }
        return d;
    }
    if (cache_ram_mib == 0) {
        if (o.enabled == 1) {
            d.info = "prompt_cache_disk: needs the RAM prompt cache, cache_ram is 0, the disk prompt cache stays off";
        }
        return d;
    }
    d.on = true;
    return d;
}

inline int64_t ttl_seconds(const disk_options & o) {
    const long h = o.ttl_hours < 0 ? default_ttl_hours : o.ttl_hours;
    return (int64_t) h * 3600;
}

inline uint64_t min_tokens(const disk_options & o) {
    return o.min_tokens < 0 ? default_min_tokens : (uint64_t) o.min_tokens;
}

inline uint32_t min_reuse(const disk_options & o) {
    return o.min_reuse < 1 ? default_min_reuse : (uint32_t) o.min_reuse;
}

inline size_t max_checkpoints_of(const disk_options & o) {
    return o.max_ckpt < 0 ? max_checkpoints : (size_t) o.max_ckpt;
}

inline double overhead_seconds(const disk_options & o) {
    return o.overhead_ms < 0 ? load_overhead_s : o.overhead_ms / 1000.0;
}

// The policy numbers come from the node that starts the backend, as
// environment variables (the contract in .agents/prompt-cache-backends.md),
// so every backend that implements the disk tier uses the same numbers.
// A model option of the same meaning wins over the environment. `get` is
// std::getenv in the backend and a map in the test.
struct env_name {
    const char * name;
    long disk_options::*field;
};

constexpr env_name env_names[] = {
    { "LOCALAI_PROMPT_CACHE_TTL_HOURS",          &disk_options::ttl_hours },
    { "LOCALAI_PROMPT_CACHE_MIN_TOKENS",         &disk_options::min_tokens },
    { "LOCALAI_PROMPT_CACHE_QUOTA_MIB",          &disk_options::quota_mib },
    { "LOCALAI_PROMPT_CACHE_MAX_SIZE_MIB",       &disk_options::max_size_mib },
    { "LOCALAI_PROMPT_CACHE_LOW_FREE_MIB",       &disk_options::low_free_mib },
    { "LOCALAI_PROMPT_CACHE_CRITICAL_FREE_MIB",  &disk_options::crit_free_mib },
    { "LOCALAI_PROMPT_CACHE_MIN_REUSE",          &disk_options::min_reuse },
    { "LOCALAI_PROMPT_CACHE_MAX_CHECKPOINTS",    &disk_options::max_ckpt },
    { "LOCALAI_PROMPT_CACHE_LOAD_OVERHEAD_MS",   &disk_options::overhead_ms },
};

// Fills the fields the environment sets. A missing, empty or malformed value
// (not a whole number of 0 or more) leaves the field as it is.
template <typename Get>
inline void apply_env(disk_options & o, Get get) {
    for (const auto & e : env_names) {
        const char * v = get(e.name);
        if (v == nullptr || *v == '\0') {
            continue;
        }
        char * end = nullptr;
        const long n = std::strtol(v, &end, 10);
        if (end == v || *end != '\0' || n < 0) {
            continue;
        }
        o.*(e.field) = n;
    }
}

} // namespace prompt_cache_policy
