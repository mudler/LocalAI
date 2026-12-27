// SPDX-License-Identifier: MIT
//
// Checks ds4_engram_row.h against the decode of ds4 for all 65536 pairs of code and scale, bit for bit.
//
// reference_e4m3() and reference_bf16() follow e4m3() and init_engram_bf16() of ds4_engram.c,
// https://github.com/antirez/ds4 commit d8d7f5e12b2577042f584db5a46c390a43c2b366, MIT License,
// Copyright (c) the ds4.c authors (THIRD_PARTY_NOTICES.md).
#include "ds4_engram_row.h"

#include <cmath>
#include <cstdio>

static float reference_e4m3(uint8_t byte) {
    const int exponent = (byte >> 3) & 15, mantissa = byte & 7;
    const float value = exponent ? std::ldexp((float) (8 + mantissa), exponent - 10) : std::ldexp((float) mantissa, -9);
    return byte & 128 ? -value : value;
}

// false: ds4 refuses the row
static bool reference_bf16(unsigned code, unsigned scale, uint32_t & bits) {
    if ((code & 127u) == 127u || scale == 255u) {
        return false;
    }
    const float value = std::ldexp(reference_e4m3((uint8_t) code), (int) scale - 127);
    std::memcpy(&bits, &value, sizeof(bits));
    bits = (bits + 0x7fffu + ((bits >> 16) & 1u)) & 0xffff0000u;
    return (bits & 0x7f800000u) != 0x7f800000u;
}

int main() {
    int bad = 0;
    long finite = 0;
    for (unsigned scale = 0; scale < 256; ++scale) {
        // each group of a row gets another scale, so that a wrong scale index shows
        uint8_t row[ds4_gguf::ROW_BYTES];
        float   out[ds4_gguf::ROW_DIM];
        for (int i = 0; i < ds4_gguf::ROW_DIM; ++i) {
            row[i] = (uint8_t) i;
        }
        const int n_block = ds4_gguf::ROW_DIM / ds4_gguf::ROW_BLOCK;
        for (int b = 0; b < n_block; ++b) {
            row[ds4_gguf::ROW_DIM + b] = (uint8_t) (scale + 37*b);
        }
        ds4_gguf::decode_row(row, out);
        for (int i = 0; i < ds4_gguf::ROW_DIM; ++i) {
            uint32_t want = 0, got;
            const bool ok = reference_bf16(row[i], row[ds4_gguf::ROW_DIM + i/ds4_gguf::ROW_BLOCK], want);
            std::memcpy(&got, &out[i], sizeof(got));
            finite += ok;
            if (ok ? got != want : std::isfinite(out[i])) {
                if (bad++ < 10) {
                    std::fprintf(stderr, "code %d scale %d: got %08x want %08x\n", row[i], row[ds4_gguf::ROW_DIM + i/ds4_gguf::ROW_BLOCK], got, want);
                }
            }
        }
    }
    if (bad || finite < 60000) {
        std::fprintf(stderr, "ds4_engram_row_test: %d values differ, %ld are finite\n", bad, finite);
        return 1;
    }
    std::printf("ds4_engram_row_test: ok (%ld finite values)\n", finite);
    return 0;
}
