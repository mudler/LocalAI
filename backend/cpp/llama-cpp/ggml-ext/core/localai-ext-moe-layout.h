// SPDX-License-Identifier: Apache-2.0
//
// The layout of the weight planes and the job list of localai.moe.fp4. The layout of the block scales
// (localai_ext_moe_scale_offset) and the job list of the routing (localai_ext_moe_route_ref repeats on the host what the
// kernels publish) are derived from NInfer, https://github.com/Neroued/ninfer, commit
// 06013e643f84b02ed73b3b01a21ff26dfb3aa224, Apache License 2.0 (src/ops/common/quant/nvfp4.h and
// src/ops/moe/kernels/cuda/block_scaled/grouping.cuh). The licence text is in localai-ext-moe-fp4.LICENSE.
// Changed by Ettore Di Giacinto <mudler@localai.io>, 2026-12: plain functions for the host and the device with the
// shapes as arguments, the repack from the GGUF NVFP4 block, and a host reference of the routing for the unit test.
//
// No ggml header and no CUDA header: the CUDA kernels, the CPU build and the host unit test include this file.

#pragma once

#include <cmath>
#include <cstdint>
#include <vector>

#if defined(__CUDACC__)
#define LOCALAI_EXT_HD __host__ __device__
#else
#define LOCALAI_EXT_HD
#endif

// A GGUF NVFP4 row of k values is k/64 blocks of 36 bytes: 4 E4M3 scales (one per 16 values), then 32 bytes of E2M1
// codes. In the 8 code bytes of 16 values, byte i holds value i in its low nibble and value i + 8 in its high nibble.
#define LOCALAI_EXT_MOE_BLOCK_BYTES 36

// The code plane of the kernels: row-major, k/2 bytes per row, byte p of a row holds value 2p in its low nibble and
// value 2p + 1 in its high nibble. The 8 bytes of one group of 16 values, from the 8 bytes of the GGUF block.
LOCALAI_EXT_HD static inline uint64_t localai_ext_moe_repack_codes(const uint64_t q) {
    uint64_t out = 0;
    for (int j = 0; j < 8; j++) {
        const int i0 = 2*j;
        const int i1 = 2*j + 1;
        const uint64_t v0 = i0 < 8 ? (q >> (8*i0)) & 15 : (q >> (8*(i0 - 8) + 4)) & 15;
        const uint64_t v1 = i1 < 8 ? (q >> (8*i1)) & 15 : (q >> (8*(i1 - 8) + 4)) & 15;
        out |= (v0 | (v1 << 4)) << (8*j);
    }
    return out;
}

// The scale plane of the kernels: the byte of the scale of group `group` (16 values) of row `row` of a matrix with k
// values per row, relative to the first row of the matrix. A block of 128 rows times 64 values is 512 bytes: 32 lines
// of 16 bytes, a line holds the 4 scales of 4 rows that are 32 apart. The tensor-core kernel reads the 4 scales of one
// row as one word.
LOCALAI_EXT_HD static inline int64_t localai_ext_moe_scale_offset(const int row, const int group, const int k) {
    return (int64_t) ((row/128)*(k/64) + group/4)*512 + (row & 31)*16 + ((row & 127) >> 5)*4 + (group & 3);
}

// The hidden columns (the input of the down product) are quantised in pieces of this many values: the scale of a piece
// is a power of two from its own largest value, then every piece moves to the largest exponent of its column.
#define LOCALAI_EXT_MOE_HIDDEN_PIECE 32

// bytes of the planes of n_rows rows of k values (n_rows is a multiple of 128, k of 64)
LOCALAI_EXT_HD static inline int64_t localai_ext_moe_code_bytes(const int64_t n_rows, const int k) {
    return n_rows*(k/2);
}
LOCALAI_EXT_HD static inline int64_t localai_ext_moe_scale_bytes(const int64_t n_rows, const int k) {
    return n_rows*(k/16);
}

// E4M3 code of a scale to its value, as the tensor-core instruction reads it. 0x7F (NaN) reads as 0, as the CPU
// backend of ggml does. Codes with the sign bit are not valid scales.
LOCALAI_EXT_HD static inline float localai_ext_moe_e4m3(const uint8_t code) {
    if (code == 0 || code >= 0x7F) {
        return 0.0f;
    }
    const int   ex  = (code >> 3) & 15;
    const int   man = code & 7;
    float v = ex == 0 ? (float) man/8.0f : 1.0f + (float) man/8.0f;
    int   e = ex == 0 ? -6 : ex - 7;
    while (e > 0) { v *= 2.0f; e--; }
    while (e < 0) { v *= 0.5f; e++; }
    return v;
}

// E2M1 code to its value
LOCALAI_EXT_HD static inline float localai_ext_moe_e2m1(const int code) {
    const int   m = code & 7;
    const float v = m == 0 ? 0.0f : m == 1 ? 0.5f : m == 2 ? 1.0f : m == 3 ? 1.5f : m == 4 ? 2.0f : m == 5 ? 3.0f : m == 6 ? 4.0f : 6.0f;
    return (code & 8) ? -v : v;
}

// ---- host references (unit test, CPU reference of the op) ----

// value i of a GGUF NVFP4 row
static inline float localai_ext_moe_gguf_value(const uint8_t * row, const int64_t i) {
    const uint8_t * blk = row + (i >> 6)*LOCALAI_EXT_MOE_BLOCK_BYTES;
    const int s = (int) ((i & 63) >> 4);
    const int j = (int) (i & 15);
    const uint8_t q = blk[4 + s*8 + (j & 7)];
    return localai_ext_moe_e2m1(j < 8 ? (q & 15) : (q >> 4))*localai_ext_moe_e4m3(blk[s]);
}

// value i of row `row` of the planes of one matrix
static inline float localai_ext_moe_plane_value(const uint8_t * codes, const uint8_t * scales, const int row, const int64_t i, const int k) {
    const uint8_t b = codes[(int64_t) row*(k/2) + i/2];
    return localai_ext_moe_e2m1((i & 1) ? (b >> 4) : (b & 15))*localai_ext_moe_e4m3(scales[localai_ext_moe_scale_offset(row, (int) (i/16), k)]);
}

// The planes of one matrix of n_rows rows of k values from its GGUF rows (row_bytes apart), written at row row_offset
// of planes that hold rows_total rows. Returns the number of scale codes that are not valid (sign bit set).
static inline int64_t localai_ext_moe_repack_ref(const uint8_t * src, const int64_t row_bytes, const int k, const int n_rows,
        const int row_offset, uint8_t * codes, uint8_t * scales) {
    int64_t bad = 0;
    for (int r = 0; r < n_rows; r++) {
        const uint8_t * row = src + r*row_bytes;
        for (int g = 0; g < k/16; g++) {
            const uint8_t * blk = row + (g/4)*LOCALAI_EXT_MOE_BLOCK_BYTES;
            uint8_t d = blk[g & 3];
            if (d >= 0x80) {
                bad++;
            }
            if (d >= 0x7F) {
                d = 0;
            }
            scales[localai_ext_moe_scale_offset(row_offset + r, g, k)] = d;
            uint64_t q = 0;
            for (int j = 0; j < 8; j++) {
                q |= (uint64_t) blk[4 + (g & 3)*8 + j] << (8*j);
            }
            const uint64_t c = localai_ext_moe_repack_codes(q);
            for (int j = 0; j < 8; j++) {
                codes[(int64_t) (row_offset + r)*(k/2) + g*8 + j] = (uint8_t) (c >> (8*j));
            }
        }
    }
    return bad;
}

// ---- MXFP4 expert weights (the planes are the same as for NVFP4) ----
//
// A GGUF MXFP4 row of k values is k/32 blocks of 17 bytes: one E8M0 scale e, then 16 bytes of E2M1 codes; byte j holds
// value j in its low nibble and value j + 16 in its high nibble. Value i of a block is e2m1(code) * 2^(e - 127) (ggml
// reads the codes as twice the E2M1 value and the scale as 2^(e - 128)). E8M0 0xFF is not a number.
//
// The planes hold one E4M3 scale per 16 values. Both groups of 16 of a block take the scale 2^(e - top + 8), with top the
// largest e of the matrix of the expert, and the matrix gets the factor 2^(top - 135): the product of the two is the
// value of the block, exactly. E4M3 holds the powers of two from 2^-9 (a subnormal) to 2^8, so a block more than 17
// binades below the largest block of its matrix gets the scale 0. localai_ext_moe_mxfp4_scale_code says which ones.
#define LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES 17

// the E4M3 code of 2^x, x <= 8; 0 below 2^-9
LOCALAI_EXT_HD static inline uint8_t localai_ext_moe_pow2_e4m3(const int x) {
    if (x >= -6) {
        return (uint8_t) ((x + 7) << 3); // normal: exponent field x + 7, no mantissa
    }
    return x == -7 ? 4 : x == -8 ? 2 : x == -9 ? 1 : 0; // subnormal: mantissa/8 * 2^-6
}

// the plane scale of a block with E8M0 scale e in a matrix whose largest E8M0 scale is top
LOCALAI_EXT_HD static inline uint8_t localai_ext_moe_mxfp4_scale_code(const int e, const int top) {
    return localai_ext_moe_pow2_e4m3(e - top + 8);
}

// the factor of a matrix whose largest E8M0 scale is top: 2^(top - 135), built from its exponent (top is at most 254)
LOCALAI_EXT_HD static inline float localai_ext_moe_mxfp4_matrix_scale(const int top) {
    union { uint32_t u; float f; } v;
    const int ex = top - 135; // -135 to 119
    if (ex >= -126) {
        v.u = (uint32_t) (ex + 127) << 23;
    } else {
        v.u = 1u << (ex + 149); // subnormal float
    }
    return v.f;
}

// The 8 code bytes of the plane of group g (16 values, g = 0 or 1) of an MXFP4 block from its 16 code bytes: group 0
// is the low nibbles, group 1 the high nibbles; byte p of the plane holds the values 2p and 2p + 1.
LOCALAI_EXT_HD static inline uint64_t localai_ext_moe_mxfp4_codes(const uint8_t * qs, const int g) {
    uint64_t out = 0;
    for (int p = 0; p < 8; p++) {
        const uint64_t v0 = g == 0 ? (qs[2*p] & 15) : (qs[2*p] >> 4);
        const uint64_t v1 = g == 0 ? (qs[2*p + 1] & 15) : (qs[2*p + 1] >> 4);
        out |= (v0 | (v1 << 4)) << (8*p);
    }
    return out;
}

// value i of a GGUF MXFP4 row
static inline float localai_ext_moe_mxfp4_value(const uint8_t * row, const int64_t i) {
    const uint8_t * blk = row + (i >> 5)*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES;
    const int j = (int) (i & 31);
    const uint8_t q = blk[1 + (j & 15)];
    return localai_ext_moe_e2m1(j < 16 ? (q & 15) : (q >> 4))*std::ldexp(1.0f, (int) blk[0] - 127);
}

// The planes of one MXFP4 matrix of n_rows rows of k values, as ext_moe_pack_mxfp4 (CUDA) builds them, and the factor
// of the matrix. Returns the number of blocks whose scale became 0 although the block has a code that is not zero
// (more than 17 binades below the largest block), or -1 when a scale is not a number.
static inline int64_t localai_ext_moe_repack_mxfp4_ref(const uint8_t * src, const int64_t row_bytes, const int k, const int n_rows,
        const int row_offset, uint8_t * codes, uint8_t * scales, float * matrix_scale) {
    int top = 0;
    for (int r = 0; r < n_rows; r++) {
        for (int b = 0; b < k/32; b++) {
            const int e = src[r*row_bytes + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES];
            if (e == 0xFF) {
                return -1;
            }
            top = e > top ? e : top;
        }
    }
    *matrix_scale = localai_ext_moe_mxfp4_matrix_scale(top);
    int64_t lost = 0;
    for (int r = 0; r < n_rows; r++) {
        for (int b = 0; b < k/32; b++) {
            const uint8_t * blk = src + r*row_bytes + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES;
            const uint8_t d = localai_ext_moe_mxfp4_scale_code(blk[0], top);
            bool nonzero = false;
            for (int j = 0; j < 16; j++) {
                nonzero = nonzero || (blk[1 + j] & 0x77) != 0;
            }
            lost += d == 0 && nonzero;
            for (int g = 0; g < 2; g++) {
                scales[localai_ext_moe_scale_offset(row_offset + r, 2*b + g, k)] = d;
                const uint64_t c = localai_ext_moe_mxfp4_codes(blk + 1, g);
                for (int j = 0; j < 8; j++) {
                    codes[(int64_t) (row_offset + r)*(k/2) + (2*b + g)*8 + j] = (uint8_t) (c >> (8*j));
                }
            }
        }
    }
    return lost;
}

// The routing of one batch: the assignments (token*top_k + slot) grouped by expert, and the jobs of at most `columns`
// assignments of one expert. ids[t*ids_stride + slot] is the expert of the slot, negative for an unused slot.
struct localai_ext_moe_route {
    std::vector<int> counts;      // [n_expert] assignments of each expert
    std::vector<int> offsets;     // [n_expert + 1] first packed assignment of each expert
    std::vector<int> assignments; // [offsets[n_expert]] the assignments of an expert are a set: the kernels pack them in any order
    std::vector<int> job_experts; // [jobs]
    std::vector<int> job_columns; // [jobs] first assignment of the job, relative to offsets[expert]
};

static inline localai_ext_moe_route localai_ext_moe_route_ref(const int * ids, const int64_t ids_stride, const int n_tokens,
        const int top_k, const int n_expert, const int columns) {
    localai_ext_moe_route r;
    r.counts.assign(n_expert, 0);
    r.offsets.assign(n_expert + 1, 0);
    for (int t = 0; t < n_tokens; t++) {
        for (int s = 0; s < top_k; s++) {
            const int e = ids[t*ids_stride + s];
            if (e >= 0 && e < n_expert) {
                r.counts[e]++;
            }
        }
    }
    for (int e = 0; e < n_expert; e++) {
        r.offsets[e + 1] = r.offsets[e] + r.counts[e];
        for (int j = 0; j*columns < r.counts[e]; j++) {
            r.job_experts.push_back(e);
            r.job_columns.push_back(j*columns);
        }
    }
    r.assignments.assign(r.offsets[n_expert], -1);
    std::vector<int> cursor(r.offsets.begin(), r.offsets.end() - 1);
    for (int t = 0; t < n_tokens; t++) {
        for (int s = 0; s < top_k; s++) {
            const int e = ids[t*ids_stride + s];
            if (e >= 0 && e < n_expert) {
                r.assignments[cursor[e]++] = t*top_k + s;
            }
        }
    }
    return r;
}

// an upper bound of the number of jobs of a batch, known before the routing: the size of the job list
LOCALAI_EXT_HD static inline int localai_ext_moe_jobs_cap(const int64_t n_assignments, const int n_expert, const int columns) {
    return (int) (n_assignments/columns) + n_expert;
}
