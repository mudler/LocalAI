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
// - parse_mode() and choose_direct(): the auto|on|off switches.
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

// direct reads (O_DIRECT, F_NOCACHE) skip the page cache. They pay off when
// the page cache cannot hold the expert bytes anyway: then a buffered read
// evicts other pages and copies twice. auto: direct when the host weights
// were found not to fit (streaming) or the file is larger than half of the
// memory; a file that fits is read through the page cache, which is faster
// on the second read.
inline bool choose_direct(mode m, bool streaming, uint64_t file_bytes, uint64_t mem_bytes) {
    switch (m) {
        case mode::on:  return true;
        case mode::off: return false;
        default:        return streaming || (mem_bytes > 0 && file_bytes > mem_bytes / 2);
    }
}

} // namespace localai_moe_stream
