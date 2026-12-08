// SPDX-License-Identifier: MIT
//
// Read planning of the MoE streaming engine (patches/0082 and later).
//
// The engine reads routed expert bytes from the GGUF files and uploads them
// to the device. This header holds the parts that need no ggml and no I/O, so
// that they are unit tested (moe_stream_io_test.cpp) and the same code is
// built into llama.cpp: prepare.sh copies it to llama.cpp/src/.
//
// - coalesce(): merges reads that are contiguous in the file and in the
//   destination, so the experts of one layer become a few long reads.
// - plan_chunks(): cuts the reads into pieces of at most max_piece bytes (the
//   unit of work of one I/O thread) and packs them into chunks of at most
//   staging bytes (one pinned staging buffer, uploaded with one or a few
//   copies).
// - direct_span_for(): the aligned superset of a read for O_DIRECT.
// - parse_mode(), choose_direct() and parse_mem_available(): the auto|on|off
//   switch of direct I/O and the free memory it reads.
// - preload_slots_per_layer() and preload_pick(): which experts patches/0091
//   puts in the MoE cache at load.
#pragma once

#include <algorithm>
#include <cctype>
#include <cstdint>
#include <string>
#include <vector>

namespace localai_moe_stream {

// one read: size bytes of file `file` at file_off go to dst_off of the destination
struct read_req {
    int      file     = 0;
    uint64_t file_off = 0;
    uint64_t dst_off  = 0;
    uint64_t size     = 0;
};

// a piece of a read placed in a staging buffer
struct staged_piece {
    int      file        = 0;
    uint64_t file_off    = 0;
    uint64_t size        = 0;
    uint64_t staging_off = 0;
    uint64_t dst_off     = 0;
};

// the pieces read into one staging buffer before it is uploaded
struct chunk {
    std::vector<staged_piece> pieces;
    uint64_t used = 0; // bytes of the staging buffer in use, padding included
};

// sorts by file and file offset, drops empty reads and merges reads that
// continue each other in the file and in the destination
inline std::vector<read_req> coalesce(std::vector<read_req> reqs) {
    reqs.erase(std::remove_if(reqs.begin(), reqs.end(), [](const read_req & r) { return r.size == 0; }), reqs.end());
    std::sort(reqs.begin(), reqs.end(), [](const read_req & a, const read_req & b) {
        return a.file != b.file ? a.file < b.file : a.file_off < b.file_off;
    });
    std::vector<read_req> out;
    out.reserve(reqs.size());
    for (const read_req & r : reqs) {
        if (!out.empty()) {
            read_req & p = out.back();
            if (p.file == r.file && p.file_off + p.size == r.file_off && p.dst_off + p.size == r.dst_off) {
                p.size += r.size;
                continue;
            }
        }
        out.push_back(r);
    }
    return out;
}

inline uint64_t align_up(uint64_t x, uint64_t a) {
    return a <= 1 ? x : (x + a - 1) / a * a;
}

inline uint64_t align_down(uint64_t x, uint64_t a) {
    return a <= 1 ? x : x / a * a;
}

// cuts reads into pieces of at most max_piece bytes and packs them, in order,
// into chunks of at most staging bytes; each piece starts at a staging offset
// aligned to align. A piece never spans two chunks. Returns no chunks when
// staging or max_piece is 0.
inline std::vector<chunk> plan_chunks(const std::vector<read_req> & reqs, uint64_t staging, uint64_t max_piece, uint64_t align) {
    std::vector<chunk> out;
    if (staging == 0 || max_piece == 0) {
        return out;
    }
    max_piece = std::min(max_piece, staging);
    chunk cur;
    for (const read_req & r : reqs) {
        uint64_t done = 0;
        while (done < r.size) {
            uint64_t off = align_up(cur.used, align);
            if (off >= staging) {
                out.push_back(std::move(cur));
                cur = chunk();
                off = 0;
            }
            const uint64_t n = std::min({ r.size - done, max_piece, staging - off });
            cur.pieces.push_back({ r.file, r.file_off + done, n, off, r.dst_off + done });
            cur.used = off + n;
            done += n;
        }
    }
    if (!cur.pieces.empty()) {
        out.push_back(std::move(cur));
    }
    return out;
}

// O_DIRECT needs the file offset, the length and the buffer aligned: read
// [begin, begin + length) and copy size bytes from skip
struct direct_span {
    uint64_t begin  = 0;
    uint64_t length = 0;
    uint64_t skip   = 0;
};

inline direct_span direct_span_for(uint64_t off, uint64_t size, uint64_t align) {
    direct_span s;
    s.begin  = align_down(off, align);
    s.skip   = off - s.begin;
    s.length = align_up(off + size, align) - s.begin;
    return s;
}

enum class mode { off = 0, on = 1, automatic = 2, invalid = 3 };

// "auto", "on", "off", "1", "0", "true", "false"; anything else is invalid
inline mode parse_mode(const std::string & value) {
    std::string v;
    for (char c : value) {
        v.push_back((char) std::tolower((unsigned char) c));
    }
    if (v == "auto") {
        return mode::automatic;
    }
    if (v == "on" || v == "1" || v == "true") {
        return mode::on;
    }
    if (v == "off" || v == "0" || v == "false") {
        return mode::off;
    }
    return mode::invalid;
}

// room left in the page cache beyond the model files read through it, for
// the other mapped files of the model and the rest of the system
inline constexpr uint64_t page_cache_margin = 4ull << 30;

enum class direct_reason {
    forced_on,         // LLAMA_LOCALAI_MOE_STREAM_DIRECT=on
    forced_off,        // LLAMA_LOCALAI_MOE_STREAM_DIRECT=off
    fits,              // not streaming, the file fits in half of the memory
    too_big,           // not streaming, the file is larger than half of the memory
    spare_ram,         // streaming, the available memory holds the files and the margin
    tight,             // streaming, it does not
    memory_unknown,    // streaming, the available memory is not known (not Linux)
};

struct direct_choice {
    bool          direct;
    direct_reason why;
};

// direct reads (O_DIRECT, F_NOCACHE) skip the page cache. They pay off when
// the page cache cannot hold the expert bytes anyway: then a buffered read
// evicts other pages and copies twice. A file the page cache can hold is
// better read through it: the next prompt finds the experts in RAM.
//
// auto, not streaming: direct when the file is larger than half of the
// memory. auto, streaming (the host weights did not fit the memory budget of
// the fit): through the page cache only when the memory that is free now
// holds the file, the files already read through the page cache and a
// margin; direct when it does not, or when it is not known. The budget of the
// fit does not change: the page cache is memory the kernel takes back.
//
// avail_bytes: MemAvailable when the file is first read, after the model, its
// caches and buffers are allocated (so on a GPU that shares the memory, after
// the device allocations too); 0 when not known. cached_bytes: the model files
// this engine already reads through the page cache.
inline direct_choice choose_direct(mode m, bool streaming, uint64_t file_bytes, uint64_t mem_bytes,
                                   uint64_t avail_bytes, uint64_t cached_bytes) {
    switch (m) {
        case mode::on:  return { true, direct_reason::forced_on };
        case mode::off: return { false, direct_reason::forced_off };
        default:        break;
    }
    if (!streaming) {
        return mem_bytes > 0 && file_bytes > mem_bytes / 2 ? direct_choice{ true, direct_reason::too_big }
                                                           : direct_choice{ false, direct_reason::fits };
    }
    if (avail_bytes == 0) {
        return { true, direct_reason::memory_unknown };
    }
    return avail_bytes >= cached_bytes + file_bytes + page_cache_margin ? direct_choice{ false, direct_reason::spare_ram }
                                                                         : direct_choice{ true, direct_reason::tight };
}

inline const char * direct_reason_text(direct_reason r) {
    switch (r) {
        case direct_reason::forced_on:      return "forced on";
        case direct_reason::forced_off:     return "forced off";
        case direct_reason::fits:           return "the file fits in half of the memory";
        case direct_reason::too_big:        return "the file is larger than half of the memory";
        case direct_reason::spare_ram:      return "streaming, the free memory holds the model files and the margin";
        case direct_reason::tight:          return "streaming, the free memory does not hold the model files and the margin";
        case direct_reason::memory_unknown: return "streaming, the free memory is not known";
    }
    return "";
}

// the MemAvailable line of /proc/meminfo in bytes, 0 when it is missing
inline uint64_t parse_mem_available(const std::string & meminfo) {
    const std::string key = "MemAvailable:";
    size_t p = meminfo.find(key);
    if (p == std::string::npos || (p > 0 && meminfo[p - 1] != '\n')) {
        return 0;
    }
    p += key.size();
    while (p < meminfo.size() && (meminfo[p] == ' ' || meminfo[p] == '\t')) {
        p++;
    }
    uint64_t kib = 0;
    bool digits = false;
    while (p < meminfo.size() && meminfo[p] >= '0' && meminfo[p] <= '9') {
        kib = kib * 10 + (uint64_t) (meminfo[p] - '0');
        digits = true;
        p++;
    }
    return digits ? kib * 1024 : 0;
}

// a cgroup v2 memory file (memory.max, memory.current): the number of bytes,
// 0 for "max" (no limit) or when it is not a number
inline uint64_t parse_cgroup_bytes(const std::string & text) {
    uint64_t v = 0;
    bool digits = false;
    for (char c : text) {
        if (c < '0' || c > '9') {
            break;
        }
        v = v * 10 + (uint64_t) (c - '0');
        digits = true;
    }
    return digits ? v : 0;
}

// the memory a buffered read can use: MemAvailable, and in a cgroup with a
// memory limit no more than the limit less what the cgroup uses now (its use
// counts its page cache, so this is the smaller estimate). 0 when not known.
inline uint64_t usable_memory(uint64_t mem_available, uint64_t cgroup_max, uint64_t cgroup_current) {
    if (cgroup_max == 0) {
        return mem_available;
    }
    const uint64_t room = cgroup_max > cgroup_current ? cgroup_max - cgroup_current : 0;
    if (room == 0) {
        return 1; // known, and no room: not 0, which means not known
    }
    return mem_available == 0 ? room : std::min(mem_available, room);
}

// patches/0091: the MoE cache starts empty, so the first prompts read every
// expert they use from the model file. At load a preload batch counts how often
// each layer selects each expert, and the cache is filled with the most used
// ones. Each layer of a group of the cache gets the same share of its slots,
// so that no layer evicts another's experts during the fill.
inline int32_t preload_slots_per_layer(int32_t n_slots, int32_t n_layers) {
    if (n_layers <= 0 || n_slots <= 0) {
        return 0;
    }
    return n_slots / n_layers;
}

// the experts to preload in a layer: the at most `budget` experts with the most
// uses (count > 0), ties to the lower index, returned in index order so that
// experts next to each other in the file are read together
inline std::vector<int32_t> preload_pick(const std::vector<uint32_t> & counts, int32_t budget) {
    std::vector<int32_t> used;
    for (size_t e = 0; e < counts.size(); ++e) {
        if (counts[e] > 0) {
            used.push_back((int32_t) e);
        }
    }
    if (budget <= 0) {
        return {};
    }
    if ((int32_t) used.size() > budget) {
        std::stable_sort(used.begin(), used.end(), [&](int32_t a, int32_t b) { return counts[a] > counts[b]; });
        used.resize(budget);
        std::sort(used.begin(), used.end());
    }
    return used;
}

} // namespace localai_moe_stream
