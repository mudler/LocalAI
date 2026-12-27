// SPDX-License-Identifier: MIT
//
// One row of an Engram table in the GGUF files of the ds4 engine (ds4_gguf.h), encoding "e4m3_e8m0_32_row264":
// 256 E4M3 codes, then 8 E8M0 scales, one for each 32 codes. value = e4m3(code) * 2^(scale - 127), rounded to
// BF16. A code or a scale that is not a number gives NaN.
//
// Standard library only: ds4_engram_row_test.cpp checks it against the decode of ds4.
#pragma once

#include <cstdint>
#include <cstring>
#include <limits>

namespace ds4_gguf {

constexpr int ROW_DIM   = 256; // values in a row
constexpr int ROW_BLOCK = 32;  // values that share a scale
constexpr int ROW_BYTES = ROW_DIM + ROW_DIM / ROW_BLOCK;

inline float bits_to_float(uint32_t bits) {
    float f;
    std::memcpy(&f, &bits, sizeof(f));
    return f;
}

inline uint32_t float_to_bits(float f) {
    uint32_t bits;
    std::memcpy(&bits, &f, sizeof(bits));
    return bits;
}

// E4M3 without infinities: 0x7F and 0xFF are NaN
inline float e4m3_to_float(uint8_t code) {
    const uint32_t exp  = (code >> 3) & 15;
    const uint32_t man  = code & 7;
    const uint32_t sign = uint32_t(code & 0x80) << 24;
    if (exp == 15 && man == 7) {
        return std::numeric_limits<float>::quiet_NaN();
    }
    const float mag = exp ? bits_to_float(((exp + 120) << 23) | (man << 20)) : float(man) / 512.0f;
    return bits_to_float(float_to_bits(mag) | sign);
}

// E8M0: a power of two, 0xFF is NaN
inline float e8m0_to_float(uint8_t code) {
    if (code == 0xFF) {
        return std::numeric_limits<float>::quiet_NaN();
    }
    return bits_to_float(code ? uint32_t(code) << 23 : 0x00400000u); // 2^-127 is subnormal
}

// round to nearest, ties to even. the product has 4 significant bits, so this only changes values at the ends of the range
inline float round_to_bf16(float f) {
    const uint32_t bits = float_to_bits(f);
    if ((bits & 0x7FFFFFFFu) > 0x7F800000u) {
        return f; // NaN
    }
    return bits_to_float((bits + 0x7FFFu + ((bits >> 16) & 1u)) & 0xFFFF0000u);
}

// one row: ROW_BYTES bytes in, ROW_DIM floats out
inline void decode_row(const uint8_t * row, float * out) {
    for (int b = 0; b < ROW_DIM / ROW_BLOCK; ++b) {
        const float scale = e8m0_to_float(row[ROW_DIM + b]);
        for (int i = b * ROW_BLOCK; i < (b + 1) * ROW_BLOCK; ++i) {
            out[i] = round_to_bf16(e4m3_to_float(row[i]) * scale);
        }
    }
}

} // namespace ds4_gguf
