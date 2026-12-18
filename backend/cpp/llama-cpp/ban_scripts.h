#pragma once

// The `ban_scripts` model option: ban every token that writes a character of a
// Unicode script, so the model cannot produce that script. grpc-server.cpp asks
// this about each token of the vocabulary at model load.

#include <algorithm>
#include <cstddef>
#include <cstdint>
#include <string>
#include <vector>

namespace llama_grpc {

struct codepoint_range {
    uint32_t lo;
    uint32_t hi; // inclusive
};

struct script_def {
    const char * name;
    std::vector<codepoint_range> ranges;
};

// Letters and ideographs only. Shared punctuation (for example U+3001 and the
// fullwidth forms) is in no script here.
inline const std::vector<script_def> & script_defs() {
    static const std::vector<script_def> defs = {
        // 3400-9FFF is one range: the hexagrams at 4DC0 sit between the two CJK
        // blocks, and a gap would let the lead byte E4 through.
        {"han", {{0x2E80, 0x2FDF}, {0x3005, 0x3005}, {0x3007, 0x3007}, {0x3021, 0x3029},
                 {0x3038, 0x303B}, {0x3400, 0x9FFF}, {0xF900, 0xFAFF}, {0x20000, 0x3FFFF}}},
        {"hiragana", {{0x3040, 0x309F}, {0x1B001, 0x1B11F}}},
        {"katakana", {{0x30A0, 0x30FF}, {0x31F0, 0x31FF}, {0xFF66, 0xFF9F}, {0x1AFF0, 0x1B000},
                      {0x1B120, 0x1B16F}}},
        {"hangul", {{0x1100, 0x11FF}, {0x3130, 0x318F}, {0xA960, 0xA97F}, {0xAC00, 0xD7FF},
                    {0xFFA0, 0xFFDC}}},
        {"cyrillic", {{0x0400, 0x052F}, {0x1C80, 0x1C8F}, {0x2DE0, 0x2DFF}, {0xA640, 0xA69F},
                      {0x1E030, 0x1E08F}}},
    };
    return defs;
}

// Adds the ranges of the scripts in a comma separated list to `ranges`.
// Returns the names that no script has.
inline std::vector<std::string> add_banned_scripts(const std::string & list, std::vector<codepoint_range> & ranges) {
    std::vector<std::string> unknown;
    for (size_t pos = 0; pos <= list.size();) {
        size_t end = list.find(',', pos);
        if (end == std::string::npos) {
            end = list.size();
        }
        const std::string name = list.substr(pos, end - pos);
        pos = end + 1;
        if (name.empty()) {
            continue;
        }
        const auto & defs = script_defs();
        const auto it = std::find_if(defs.begin(), defs.end(), [&](const script_def & d) { return name == d.name; });
        if (it == defs.end()) {
            unknown.push_back(name);
        } else {
            ranges.insert(ranges.end(), it->ranges.begin(), it->ranges.end());
        }
    }
    std::sort(ranges.begin(), ranges.end(),
              [](const codepoint_range & a, const codepoint_range & b) { return a.lo < b.lo; });
    return unknown;
}

// True when `ranges` (sorted by lo) holds every code point of [lo, hi].
inline bool ranges_cover(const std::vector<codepoint_range> & ranges, uint32_t lo, uint32_t hi) {
    for (const auto & r : ranges) {
        if (r.lo > lo) {
            break;
        }
        if (r.hi >= lo) {
            if (r.hi >= hi) {
                return true;
            }
            lo = r.hi + 1;
        }
    }
    return false;
}

// True when the bytes of a token write a banned character. A token can end in
// the middle of a character. Such a tail is banned when every character that it
// can still become is banned. Continuation bytes at the start of a token belong
// to the character of an earlier token and are not looked at.
inline bool token_writes_banned_script(const std::string & piece, const std::vector<codepoint_range> & ranges) {
    for (size_t i = 0; i < piece.size();) {
        const auto lead = static_cast<unsigned char>(piece[i]);
        const size_t len = lead >= 0xC2 && lead <= 0xDF ? 2 : lead >= 0xE0 && lead <= 0xEF ? 3
                         : lead >= 0xF0 && lead <= 0xF4 ? 4 : 0;
        if (len == 0) {
            i++; // ASCII, a stray continuation byte or an invalid byte
            continue;
        }
        uint32_t cp = lead & (0x7F >> len);
        size_t n = 1;
        while (n < len && i + n < piece.size() && (static_cast<unsigned char>(piece[i + n]) & 0xC0) == 0x80) {
            cp = (cp << 6) | (static_cast<unsigned char>(piece[i + n]) & 0x3F);
            n++;
        }
        if (n == len) {
            if (ranges_cover(ranges, cp, cp)) {
                return true;
            }
        } else if (i + n == piece.size()) {
            const unsigned shift = 6 * static_cast<unsigned>(len - n);
            uint32_t lo = cp << shift;
            uint32_t hi = lo | ((1u << shift) - 1);
            // Leave out what UTF-8 cannot encode: overlong forms and surrogates.
            lo = std::max<uint32_t>(lo, len == 3 ? 0x800 : len == 4 ? 0x10000 : 0x80);
            if (lo <= 0xD7FF && hi >= 0xD800 && hi <= 0xDFFF) {
                hi = 0xD7FF;
            }
            if (lo <= hi && ranges_cover(ranges, lo, hi)) {
                return true;
            }
        }
        i += n;
    }
    return false;
}

} // namespace llama_grpc
