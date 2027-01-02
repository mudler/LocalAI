// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// localai.moe.fp4 on CUDA: the routed experts of a MoE feed-forward block with NVFP4 expert weights, for a batch of
// prompt tokens, as one node. The upstream graph for it is
//
//   MUL_MAT_ID(up), MUL_MAT_ID(gate)  ->  SWIGLU  ->  MUL_MAT_ID(down)  ->  MUL(weights)  ->  views and ADDs
//
// The node runs the expert products on the FP4 tensor-core instruction with a pipeline of TMA loads. That kernel and the
// sort of the routes by expert are a port of NInfer (Apache-2.0) and live in localai-ext-moe-fp4-tma.cuh, which lists
// what was changed. This file is our own code around it:
//
//   1. the planes of the weights (pack_*): the kernel reads row-major code planes and a scale plane in the order of
//      its scale words, not the GGUF block. They are built once per layer, the first time the node is asked for, and
//      only on a device that runs the node. They are a second copy of the expert weights of that layer (the upstream
//      kernels of short batches and of decoding still read the GGUF block), so the builder gives the free memory of the
//      device and the node refuses the layer when the copy does not fit.
//   2. the quantiser of the two inputs (quantize_*): the arithmetic of the upstream matmul (quantize.cu,
//      quantize_nvfp4_subblock and quantize_mmq_nvfp4), expression by expression: one scale per column from its
//      largest value, then for every 16 values the E4M3 scale with the lowest squared error out of 5 candidates. Only
//      the order of the nibbles in the output differs. So the node has the quantisation error of the upstream path.
//      The input is quantised that way, by token. The hidden columns (the input of the down product) are quantised by
//      the gate kernel itself, with the same search of the E4M3 scale; the scale of a column is then a power of two
//      (emit_hidden_fp4 in the kernel file, finish_hidden here), because no block of the kernel sees a whole column.
//      LLAMA_LOCALAI_EXT_MOE_FP4_FUSE=0 keeps a pass of its own over FP32 columns with the upstream column scale.
//   3. the quantum of each token (quantum_tokens): the down kernel adds the K terms of a token with atomic adds, in
//      any order. Every term is rounded to a multiple of 2^n, with n chosen per token from a bound of the sum of the
//      absolute terms such that every partial sum has at most 24 bits: the float adds are then exact and the result
//      does not depend on their order. The bound is the Cauchy-Schwarz bound of each product (largest row norm of the
//      down weights of the expert times the norm of the quantised column). The rounding moves a term by at most half
//      of 2^-22 of that bound.
//
// Exactness class: NUMERICS (variant 1). The quantised inputs are the ones of the upstream path; the sums of the
// products have another order, the hidden column is not rounded to F16 on its way as an upstream fusion may do, and
// its quantiser has another scale of the column. Two runs give the same bits.
// Runs on sm_120a and sm_121a only (the FP4 tensor-core instruction); every other GPU keeps the upstream nodes.

#include "localai-ext-adapter.cuh"
#include "localai-ext-moe-fp4-tma.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <mutex>
#include <vector>

#ifdef LOCALAI_EXT_MOE_FP4

using namespace localai_ext_moe;

// the tiles (the ones NInfer uses on a DGX Spark for 128 columns): gate, down for long batches (the tasks go over the
// jobs first, then over the row tiles), down for short batches
typedef shape<true,  128, 128, 3, 4, 4, 128, false, 1> ext_moe_gate_shape;
static_assert(ext_moe_gate_shape::warp_features == LOCALAI_EXT_MOE_HIDDEN_PIECE, "a warp of the gate kernel holds one piece of a hidden column");
typedef shape<false, 128,  64, 2, 2, 4, 256, true,  1> ext_moe_down_rows_shape;
// the gate kernel of MXFP4 experts with no gate: one branch (the up rows) and the squared ReLU
typedef shape<true,  128, 128, 3, 4, 4, 128, false, 1, 1> ext_moe_up_shape;
static_assert(ext_moe_up_shape::warp_features == ext_moe_gate_shape::warp_features, "the pieces of a hidden column are the same in both gate kernels");
typedef shape<false, 128,  64, 2, 2, 4, 128, false, 2> ext_moe_down_shape;
// the up tiles of the MXFP4 form (LLAMA_LOCALAI_EXT_MOE_MXFP4_UP): 0 the one above; 1 K step 256 (half the stages a
// job); 2 five stages; 3 64 rows; 4 256 assignments x 64 rows; 5 64 assignments; 6 256 assignments; 7 256 x 64 at K 256.
// A warp always holds 32 rows (one piece of a hidden column), and each value is the same chain of MMAs over K in the
// same order, so every tile gives the same bits; the tiles differ in how much a weight tile is reused and how many
// bytes are in flight. Tiles of 64 or 256 assignments take a job list of their own (build_jobs). The jobs of one expert
// run next to each other in every tile (get_job), the expert-major order that Basalt (MIT) also uses; the idea only.
typedef shape<true, 128, 128, 2, 4, 4, 256, false, 1, 1> ext_moe_up1_shape;
typedef shape<true, 128, 128, 5, 4, 4, 128, false, 1, 1> ext_moe_up2_shape;
typedef shape<true, 128,  64, 4, 2, 8, 128, false, 1, 1> ext_moe_up3_shape;
typedef shape<true, 256,  64, 3, 2, 8, 128, false, 1, 1> ext_moe_up4_shape;
typedef shape<true,  64, 128, 5, 4, 4, 128, false, 1, 1> ext_moe_up5_shape;
typedef shape<true, 256, 128, 2, 4, 4, 128, false, 1, 1> ext_moe_up6_shape;
typedef shape<true, 256,  64, 2, 2, 8, 256, false, 1, 1> ext_moe_up7_shape;
// 8 and 9: 64 assignments at K 256, 3 or 2 stages
typedef shape<true,  64, 128, 3, 4, 4, 256, false, 1, 1> ext_moe_up8_shape;
typedef shape<true,  64, 128, 2, 4, 4, 256, false, 1, 1> ext_moe_up9_shape;
// the gate tiles of the NVFP4 form (LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE): 0 the tile above (128 assignments x 128 rows a
// branch, K step 128, 3 stages). A tile of two branches with 128 rows and a K step of 256 needs 106 KB of shared memory,
// more than a block has on 12.x, so the K step 256 tiles take 64 rows a branch (one warp still holds 32 rows of each
// branch) or 64 assignments. 1 128 x 64 rows, K 256, 2 stages; 2 64 x 128 rows, K 256, 2 stages; 3 192 x 64, K 256,
// 2 stages; 4 128 x 64, K 128, 4 stages; 5 64 x 64, K 256, 3 stages; 6 256 x 64, K 128, 3 stages. Every tile adds the same
// products in the same order over K, so every tile gives the same bits. Tiles of another column count than
// EXT_MOE_COLUMNS take a job list of their own (build_jobs).
typedef shape<true, 128,  64, 2, 2, 8, 256, false, 1> ext_moe_gate1_shape;
typedef shape<true,  64, 128, 2, 4, 4, 256, false, 1> ext_moe_gate2_shape;
typedef shape<true, 192,  64, 2, 2, 6, 256, false, 1> ext_moe_gate3_shape;
typedef shape<true, 128,  64, 4, 2, 8, 128, false, 1> ext_moe_gate4_shape;
typedef shape<true,  64,  64, 3, 2, 4, 256, false, 1> ext_moe_gate5_shape;
typedef shape<true, 256,  64, 3, 2, 8, 128, false, 1> ext_moe_gate6_shape;
// the other down tiles of the MXFP4 form (LLAMA_LOCALAI_EXT_MOE_MXFP4_DOWN 2, 3, 4): the row tiles of a job run next
// to each other, so the hidden columns of the job are read from L2 by every row tile
typedef shape<false, 128,  64, 2, 2, 4, 256, false, 1> ext_moe_down_s256_shape;
typedef shape<false, 128, 128, 3, 4, 4, 128, false, 1> ext_moe_down_f128_shape;
typedef shape<false, 128, 128, 3, 2, 4, 128, false, 1> ext_moe_down_f128w8_shape;

#define EXT_MOE_COLUMNS        128  // assignments of one job, the same for the three tiles
#define EXT_MOE_MAX_TOP_K      64
#define EXT_MOE_QUANT_THREADS  256

static_assert(ext_moe_up_shape::columns == EXT_MOE_COLUMNS, "one job list for the tiles");
static_assert(ext_moe_gate_shape::columns == EXT_MOE_COLUMNS && ext_moe_down_rows_shape::columns == EXT_MOE_COLUMNS &&
        ext_moe_down_shape::columns == EXT_MOE_COLUMNS && ext_moe_down_s256_shape::columns == EXT_MOE_COLUMNS &&
        ext_moe_down_f128_shape::columns == EXT_MOE_COLUMNS && ext_moe_down_f128w8_shape::columns == EXT_MOE_COLUMNS, "one job list for the tiles");
static_assert(sizeof(block_nvfp4) == LOCALAI_EXT_MOE_BLOCK_BYTES, "block_nvfp4 changed: the repack must follow");
static_assert(QK_NVFP4 == 64 && QK_NVFP4_SUB == 16, "block_nvfp4 changed: the repack must follow");

// the up tile n of the MXFP4 form: f(tag) with tag a value of its shape type
template <class F>
static void ext_moe_up_tile(const int n, F && f) {
    switch (n) {
        case 1:  f(ext_moe_up1_shape{}); break;
        case 2:  f(ext_moe_up2_shape{}); break;
        case 3:  f(ext_moe_up3_shape{}); break;
        case 4:  f(ext_moe_up4_shape{}); break;
        case 5:  f(ext_moe_up5_shape{}); break;
        case 6:  f(ext_moe_up6_shape{}); break;
        case 7:  f(ext_moe_up7_shape{}); break;
        case 8:  f(ext_moe_up8_shape{}); break;
        case 9:  f(ext_moe_up9_shape{}); break;
        default: f(ext_moe_up_shape{}); break;
    }
}

template <class S>
static constexpr bool ext_moe_up_tile_ok() {
    return S::warp_features == LOCALAI_EXT_MOE_HIDDEN_PIECE && S::act == 1 && S::gate &&
        sizeof(tile_t<S>) + sizeof(dest_t<S>) <= 99*1024; // the shared memory of a block on 12.x
}
static_assert(ext_moe_up_tile_ok<ext_moe_up_shape>() && ext_moe_up_tile_ok<ext_moe_up1_shape>() && ext_moe_up_tile_ok<ext_moe_up2_shape>() &&
        ext_moe_up_tile_ok<ext_moe_up3_shape>() && ext_moe_up_tile_ok<ext_moe_up4_shape>() && ext_moe_up_tile_ok<ext_moe_up5_shape>() &&
        ext_moe_up_tile_ok<ext_moe_up6_shape>() && ext_moe_up_tile_ok<ext_moe_up7_shape>() && ext_moe_up_tile_ok<ext_moe_up8_shape>() &&
        ext_moe_up_tile_ok<ext_moe_up9_shape>(), "an up tile of the MXFP4 form");

// the gate tile n of the NVFP4 form: f(tag) with tag a value of its shape type
template <class F>
static void ext_moe_gate_tile(const int n, F && f) {
    switch (n) {
        case 1:  f(ext_moe_gate1_shape{}); break;
        case 2:  f(ext_moe_gate2_shape{}); break;
        case 3:  f(ext_moe_gate3_shape{}); break;
        case 4:  f(ext_moe_gate4_shape{}); break;
        case 5:  f(ext_moe_gate5_shape{}); break;
        case 6:  f(ext_moe_gate6_shape{}); break;
        default: f(ext_moe_gate_shape{}); break;
    }
}

template <class S>
static constexpr bool ext_moe_gate_tile_ok() {
    return S::warp_features == LOCALAI_EXT_MOE_HIDDEN_PIECE && S::act == 0 && S::gate && S::branches == 2 &&
        sizeof(tile_t<S>) + sizeof(dest_t<S>) <= 99*1024; // the shared memory of a block on 12.x
}
static_assert(ext_moe_gate_tile_ok<ext_moe_gate_shape>() && ext_moe_gate_tile_ok<ext_moe_gate1_shape>() && ext_moe_gate_tile_ok<ext_moe_gate2_shape>() &&
        ext_moe_gate_tile_ok<ext_moe_gate3_shape>() && ext_moe_gate_tile_ok<ext_moe_gate4_shape>() && ext_moe_gate_tile_ok<ext_moe_gate5_shape>() &&
        ext_moe_gate_tile_ok<ext_moe_gate6_shape>(), "a gate tile of the NVFP4 form");

// ---- 1. the planes of the weights ----

// one thread per group of 16 values of a matrix [k, rows, n_expert]
static __global__ void ext_moe_pack(const uint8_t * src, const int64_t row_bytes, const int64_t expert_bytes, const int rows, const int k,
        const int row_offset, const int bank_rows, uint8_t * codes, uint8_t * scales, int * bad, const int64_t n) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    const int groups = k/16;
    const int g = (int) (i % groups);
    const int r = (int) ((i/groups) % rows);
    const int64_t e = i/groups/rows;

    const uint8_t * blk = src + e*expert_bytes + r*row_bytes + (g/4)*LOCALAI_EXT_MOE_BLOCK_BYTES;
    uint8_t d = blk[g & 3];
    if (d >= 0x80) {
        atomicAdd(bad, 1);
    }
    if (d >= 0x7F) {
        d = 0;
    }
    uint64_t q = 0;
#pragma unroll
    for (int j = 0; j < 8; j++) {
        q |= (uint64_t) blk[4 + (g & 3)*8 + j] << (8*j);
    }
    const int64_t bank_row = e*bank_rows + row_offset + r;
    *reinterpret_cast<uint64_t *>(codes + bank_row*(k/2) + g*8) = localai_ext_moe_repack_codes(q);
    scales[e*localai_ext_moe_scale_bytes(bank_rows, k) + localai_ext_moe_scale_offset(row_offset + r, g, k)] = d;
}

// one thread per row of a matrix [k, rows, n_expert]: the largest squared norm of a row of each expert
static __global__ void ext_moe_row_norm(const uint8_t * src, const int64_t row_bytes, const int64_t expert_bytes, const int rows, const int k,
        unsigned * norm_sq, const int64_t n) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    const int     r = (int) (i % rows);
    const int64_t e = i/rows;
    const uint8_t * row = src + e*expert_bytes + r*row_bytes;
    float sum = 0.0f;
    for (int g = 0; g < k/16; g++) {
        const uint8_t * blk = row + (g/4)*LOCALAI_EXT_MOE_BLOCK_BYTES;
        const float d = localai_ext_moe_e4m3(blk[g & 3]);
        float s = 0.0f;
#pragma unroll
        for (int j = 0; j < 8; j++) {
            const uint8_t q  = blk[4 + (g & 3)*8 + j];
            const float   v0 = localai_ext_moe_e2m1(q & 15);
            const float   v1 = localai_ext_moe_e2m1(q >> 4);
            s += v0*v0 + v1*v1;
        }
        sum += s*d*d;
    }
    // positive floats compare as their bits
    atomicMax(norm_sq + e, __float_as_uint(sum));
}

// MXFP4 (localai-ext-moe-layout.h). One thread per block of 32 values of a matrix [k, rows, n_expert]: the largest E8M0
// scale of each expert, and the count of scales that are not a number
static __global__ void ext_moe_mxfp4_top(const uint8_t * src, const int64_t row_bytes, const int64_t expert_bytes, const int rows, const int k,
        int * top, int * bad, const int64_t n) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    const int blocks = k/32;
    const int b = (int) (i % blocks);
    const int r = (int) ((i/blocks) % rows);
    const int64_t e = i/blocks/rows;
    const int x = src[e*expert_bytes + r*row_bytes + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES];
    if (x == 0xFF) {
        atomicAdd(bad, 1);
        return;
    }
    atomicMax(top + e, x);
}

// one thread per expert: the factor of its matrix
static __global__ void ext_moe_mxfp4_scales(const int * top, float * scale, const int n_expert) {
    const int e = blockIdx.x*blockDim.x + threadIdx.x;
    if (e < n_expert) {
        scale[e] = localai_ext_moe_mxfp4_matrix_scale(top[e]);
    }
}

// one thread per block of 32 values: its two groups of 16 in the planes, and the count of blocks whose scale became 0
// although a code is not zero
static __global__ void ext_moe_pack_mxfp4(const uint8_t * src, const int64_t row_bytes, const int64_t expert_bytes, const int rows, const int k,
        const int row_offset, const int bank_rows, const int * top, uint8_t * codes, uint8_t * scales, unsigned long long * lost, const int64_t n) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    const int blocks = k/32;
    const int b = (int) (i % blocks);
    const int r = (int) ((i/blocks) % rows);
    const int64_t e = i/blocks/rows;
    const uint8_t * blk = src + e*expert_bytes + r*row_bytes + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES;
    uint8_t qs[16];
    bool nonzero = false;
#pragma unroll
    for (int j = 0; j < 16; j++) {
        qs[j] = blk[1 + j];
        nonzero = nonzero || (qs[j] & 0x77) != 0;
    }
    const uint8_t d = blk[0] == 0xFF ? 0 : localai_ext_moe_mxfp4_scale_code(blk[0], top[e]);
    if (d == 0 && nonzero) {
        atomicAdd(lost, 1ull);
    }
    const int64_t bank_row = e*bank_rows + row_offset + r;
#pragma unroll
    for (int g = 0; g < 2; g++) {
        *reinterpret_cast<uint64_t *>(codes + bank_row*(k/2) + (2*b + g)*8) = localai_ext_moe_mxfp4_codes(qs, g);
        scales[e*localai_ext_moe_scale_bytes(bank_rows, k) + localai_ext_moe_scale_offset(row_offset + r, 2*b + g, k)] = d;
    }
}

// one thread per row of an MXFP4 matrix [k, rows, n_expert]: the largest squared norm of a row of each expert, in the
// values of the planes (the factor of the matrix is not in it, as the scale of an NVFP4 expert is not)
static __global__ void ext_moe_row_norm_mxfp4(const uint8_t * src, const int64_t row_bytes, const int64_t expert_bytes, const int rows, const int k,
        const int * top, unsigned * norm_sq, const int64_t n) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    const int     r = (int) (i % rows);
    const int64_t e = i/rows;
    const uint8_t * row = src + e*expert_bytes + r*row_bytes;
    float sum = 0.0f;
    for (int b = 0; b < k/32; b++) {
        const uint8_t * blk = row + b*LOCALAI_EXT_MOE_MXFP4_BLOCK_BYTES;
        const float d = blk[0] == 0xFF ? 0.0f : localai_ext_moe_e4m3(localai_ext_moe_mxfp4_scale_code(blk[0], top[e]));
        float s = 0.0f;
#pragma unroll
        for (int j = 0; j < 16; j++) {
            const float v0 = localai_ext_moe_e2m1(blk[1 + j] & 15);
            const float v1 = localai_ext_moe_e2m1(blk[1 + j] >> 4);
            s += v0*v0 + v1*v1;
        }
        sum += s*d*d;
    }
    atomicMax(norm_sq + e, __float_as_uint(sum));
}

struct ext_moe_packed {
    int          device = -1;
    const void * gate   = nullptr;
    const void * up     = nullptr;
    const void * down   = nullptr;
    size_t       gate_bytes = 0, up_bytes = 0, down_bytes = 0;
    uint8_t    * gu_codes  = nullptr; // [n_expert*2*n_ff][n_embd/2]
    uint8_t    * gu_scales = nullptr;
    uint8_t    * dn_codes  = nullptr; // [n_expert*n_embd][n_ff/2]
    uint8_t    * dn_scales = nullptr;
    float      * dn_norm_sq = nullptr; // [n_expert]
    float      * gu_scale = nullptr; // MXFP4: [n_expert] the factor of the up matrix of each expert
    float      * dn_scale = nullptr; // MXFP4: [n_expert] the factor of the down matrix
    bool         mxfp4  = false;     // MXFP4 with no gate: the gate-up bank holds only the up rows (n_ff per expert)
    size_t       bytes = 0;
    bool         ok    = false; // false: the weights have scale codes the kernel can not read, the layer stays upstream
};

static std::mutex                  ext_moe_mutex;
static std::vector<ext_moe_packed> ext_moe_cache;
static std::atomic<int64_t>        ext_moe_cache_bytes{0};
static std::atomic<int64_t>        ext_moe_fired{0};

static void ext_moe_free(ext_moe_packed & p) {
    ggml_cuda_set_device(p.device);
    for (void * ptr : { (void *) p.gu_codes, (void *) p.gu_scales, (void *) p.dn_codes, (void *) p.dn_scales, (void *) p.dn_norm_sq,
                        (void *) p.gu_scale, (void *) p.dn_scale }) {
        if (ptr != nullptr) {
            CUDA_CHECK(cudaFree(ptr));
        }
    }
    ext_moe_cache_bytes.fetch_sub((int64_t) p.bytes);
}

static void * ext_moe_alloc(const size_t n) {
    void * ptr = nullptr;
    if (cudaMalloc(&ptr, n) != cudaSuccess) {
        (void) cudaGetLastError();
        return nullptr;
    }
    return ptr;
}

// the memory the MXFP4 form leaves free on the device when it takes the copy of a layer: the prompt cache and the
// buffers that a server allocates after the first batch live in the same memory on a GPU that shares it with the CPU
#define EXT_MOE_MXFP4_RESERVE ((size_t) 8 << 30)
// the margin of the memory rule (switch at 1): the free memory the device keeps after the copy of all the MXFP4 layers.
// Measured on GB10 with NemoChonk Nano and the default load (8 slots, context 98304): 15.4 GB were free after the copy;
// the server then took the RAM prompt cache at its floor and the pinned state arena, and during 16K prompts and 8
// streams the lowest free memory was 8.1 GB, so the server needed 7.3 GB. The margin adds 4 GiB for other processes and
// the error of the estimate. Programs that allocate more after the first batch (llama-perplexity at 16K keeps the
// logits of a whole chunk, 8.6 GB more) need the measurement switch (2) or a smaller context.
#define EXT_MOE_MXFP4_MARGIN ((size_t) 12 << 30)
// per device: the memory rule turned the MXFP4 form off for this load (the report row says off, detail "memory")
static bool ext_moe_mxfp4_memory_off[GGML_CUDA_MAX_DEVICES] = { false };

// bytes of the planes of one layer; branches: 2 (gate and up rows) or 1 (MXFP4 with no gate, and its two factors)
static size_t ext_moe_plane_bytes(const int64_t n_embd, const int64_t n_ff, const int64_t n_expert, const int branches = 2) {
    return (size_t) (n_expert*(localai_ext_moe_code_bytes(branches*n_ff, (int) n_embd) + localai_ext_moe_scale_bytes(branches*n_ff, (int) n_embd) +
            localai_ext_moe_code_bytes(n_embd, (int) n_ff) + localai_ext_moe_scale_bytes(n_embd, (int) n_ff)) +
            n_expert*(int64_t) sizeof(float)*(branches == 1 ? 3 : 1));
}

// The planes of a layer, built on the first call. free_mib is the free memory of the device as the caller knows it
// (0: not known, try; negative: answer only for planes that exist) and n_layers the number of layers that will ask.
// The first layer of a device is taken only when the planes of all the layers fit with 2 GiB to spare, so that a model
// either gets the node in every layer or keeps the upstream nodes and the memory. With the switch at 1 (forced false)
// the planes of all the layers must also be at most half of the free memory: the node does not take most of what
// other models could use. A later layer needs its own planes and 1 GiB. False when the planes do not fit or
// the weights can not be read by the kernel. *out is a copy of the entry: its pointers stay valid until the buffer of
// the weights is freed.
static bool ext_moe_planes(const int device, const ggml_tensor * gate, const ggml_tensor * up, const ggml_tensor * down,
        const int free_mib, const int n_layers, const bool forced, ext_moe_packed * out) {
    std::lock_guard<std::mutex> lock(ext_moe_mutex);
    for (const ext_moe_packed & p : ext_moe_cache) {
        if (p.device == device && p.gate == gate->data && p.up == up->data && p.down == down->data) {
            if (out != nullptr) {
                *out = p;
            }
            return p.ok;
        }
    }

    if (free_mib < 0) {
        return false;
    }

    const int64_t n_embd = gate->ne[0], n_ff = gate->ne[1], n_expert = gate->ne[2];
    const bool    mxfp4  = gate == up && gate->type == GGML_TYPE_MXFP4; // the node of localai_ext_moe_mxfp4_new
    const int     branches = mxfp4 ? 1 : 2;
    const size_t  bytes  = ext_moe_plane_bytes(n_embd, n_ff, n_expert, branches);
    ext_moe_packed p;
    p.device = device;
    p.gate = gate->data; p.gate_bytes = ggml_nbytes(gate);
    p.up   = up->data;   p.up_bytes   = ggml_nbytes(up);
    p.down = down->data; p.down_bytes = ggml_nbytes(down);
    if (free_mib > 0) {
        bool first = true;
        for (const ext_moe_packed & p : ext_moe_cache) {
            first = first && !(p.device == device && p.ok);
        }
        const size_t all  = (size_t) std::max(1, n_layers)*bytes;
        // MXFP4 form at 2 (measurement): layer by layer, each copy while EXT_MOE_MXFP4_RESERVE stays free (the layers
        // that do not fit keep the upstream nodes). MXFP4 form at 1 (the memory rule) and the NVFP4 form: all layers or
        // none, the first layer decides
        const bool mx_layers = mxfp4 && localai_ext::moe_mxfp4_mode() == 2;
        if (mxfp4 && !mx_layers && ext_moe_mxfp4_memory_off[device]) {
            ext_moe_cache.push_back(p);
            return false;
        }
        const size_t need = mx_layers ? bytes + EXT_MOE_MXFP4_RESERVE :
            !first ? bytes + ((size_t) 1 << 30) :
            mxfp4 ? all + EXT_MOE_MXFP4_MARGIN : std::max(all + ((size_t) 2 << 30), forced ? (size_t) 0 : 2*all);
        if ((size_t) free_mib*1024*1024 < need) {
            if (mxfp4 && !mx_layers && first) {
                ext_moe_mxfp4_memory_off[device] = true;
                fprintf(stderr, "localai-ext: localai_ext_moe_mxfp4 is off for this load on device %d: the copy of %d MXFP4 layers (%.0f MiB) and a margin of %.0f MiB need %.0f MiB, %d MiB are free\n",
                    device, std::max(1, n_layers), (double) all/1048576.0, (double) EXT_MOE_MXFP4_MARGIN/1048576.0, (double) need/1048576.0, free_mib);
            }
            if (localai_ext::trace()) {
                fprintf(stderr, "localai-ext: moe.%s planes do not fit: %d MiB free, %.0f MiB needed (%d layers of %.1f MiB)\n", mxfp4 ? "mxfp4" : "fp4",
                    free_mib, (double) need/1048576.0, first && !mxfp4 ? std::max(1, n_layers) : 1, (double) bytes/1048576.0);
            }
            // remember the answer for this layer: its weights keep the upstream nodes until their buffer is freed
            ext_moe_cache.push_back(p);
            return false;
        }
    }

    ggml_cuda_set_device(device);
    p.bytes = bytes;
    p.mxfp4 = mxfp4;
    p.gu_codes   = (uint8_t *) ext_moe_alloc((size_t) (n_expert*localai_ext_moe_code_bytes(branches*n_ff, (int) n_embd)));
    p.gu_scales  = (uint8_t *) ext_moe_alloc((size_t) (n_expert*localai_ext_moe_scale_bytes(branches*n_ff, (int) n_embd)));
    p.dn_codes   = (uint8_t *) ext_moe_alloc((size_t) (n_expert*localai_ext_moe_code_bytes(n_embd, (int) n_ff)));
    p.dn_scales  = (uint8_t *) ext_moe_alloc((size_t) (n_expert*localai_ext_moe_scale_bytes(n_embd, (int) n_ff)));
    p.dn_norm_sq = (float *)   ext_moe_alloc((size_t) n_expert*sizeof(float));
    if (mxfp4) {
        p.gu_scale = (float *) ext_moe_alloc((size_t) n_expert*sizeof(float));
        p.dn_scale = (float *) ext_moe_alloc((size_t) n_expert*sizeof(float));
    }
    // bad[0]: scale codes the kernel can not read; MXFP4: bad[1] the lost blocks (a 64-bit count), then the top scales
    int * bad    = (int *)     ext_moe_alloc(sizeof(int)*(4 + (mxfp4 ? 2*n_expert : 0)));
    ext_moe_cache_bytes.fetch_add((int64_t) bytes);
    if (p.gu_codes == nullptr || p.gu_scales == nullptr || p.dn_codes == nullptr || p.dn_scales == nullptr || p.dn_norm_sq == nullptr || bad == nullptr ||
            (mxfp4 && (p.gu_scale == nullptr || p.dn_scale == nullptr))) {
        ext_moe_free(p);
        if (bad != nullptr) {
            CUDA_CHECK(cudaFree(bad));
        }
        p.gu_codes = p.gu_scales = p.dn_codes = p.dn_scales = nullptr;
        p.dn_norm_sq = p.gu_scale = p.dn_scale = nullptr;
        p.bytes = 0;
        ext_moe_cache.push_back(p); // out of memory: remembered as above
        return false;
    }

    cudaStream_t stream = nullptr; // the default stream: the planes are ready when this function returns
    CUDA_CHECK(cudaMemsetAsync(bad, 0, sizeof(int)*(4 + (mxfp4 ? 2*n_expert : 0)), stream));
    CUDA_CHECK(cudaMemsetAsync(p.dn_norm_sq, 0, (size_t) n_expert*sizeof(float), stream));
    unsigned long long n_lost = 0;
    if (mxfp4) {
        unsigned long long * lost = reinterpret_cast<unsigned long long *>(bad + 2);
        int * top_up = bad + 4, * top_dn = bad + 4 + n_expert;
        const auto pack_mx = [&](const ggml_tensor * w, const int k, const int rows, int * top, float * scale, uint8_t * codes, uint8_t * scales) {
            const int64_t n = (int64_t) n_expert*rows*(k/32);
            ext_moe_mxfp4_top<<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const uint8_t *) w->data, (int64_t) w->nb[1], (int64_t) w->nb[2], rows, k, top, bad, n);
            ext_moe_mxfp4_scales<<<(unsigned) ((n_expert + 255)/256), 256, 0, stream>>>(top, scale, (int) n_expert);
            ext_moe_pack_mxfp4<<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const uint8_t *) w->data, (int64_t) w->nb[1], (int64_t) w->nb[2], rows, k,
                    0, rows, top, codes, scales, lost, n);
            CUDA_CHECK(cudaGetLastError());
        };
        pack_mx(up,   (int) n_embd, (int) n_ff,   top_up, p.gu_scale, p.gu_codes, p.gu_scales);
        pack_mx(down, (int) n_ff,   (int) n_embd, top_dn, p.dn_scale, p.dn_codes, p.dn_scales);
        const int64_t n = n_expert*n_embd;
        ext_moe_row_norm_mxfp4<<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const uint8_t *) down->data, (int64_t) down->nb[1], (int64_t) down->nb[2],
                (int) n_embd, (int) n_ff, top_dn, (unsigned *) p.dn_norm_sq, n);
        CUDA_CHECK(cudaGetLastError());
        CUDA_CHECK(cudaMemcpy(&n_lost, lost, sizeof(n_lost), cudaMemcpyDeviceToHost));
    }
    const auto pack = [&](const ggml_tensor * w, const int k, const int rows, const int row_offset, const int bank_rows, uint8_t * codes, uint8_t * scales) {
        const int64_t n = (int64_t) n_expert*rows*(k/16);
        ext_moe_pack<<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const uint8_t *) w->data, (int64_t) w->nb[1], (int64_t) w->nb[2], rows, k,
                row_offset, bank_rows, codes, scales, bad, n);
        CUDA_CHECK(cudaGetLastError());
    };
    if (!mxfp4) {
    pack(gate, (int) n_embd, (int) n_ff,   0,          (int) (2*n_ff), p.gu_codes, p.gu_scales);
    pack(up,   (int) n_embd, (int) n_ff,   (int) n_ff, (int) (2*n_ff), p.gu_codes, p.gu_scales);
    pack(down, (int) n_ff,   (int) n_embd, 0,          (int) n_embd,   p.dn_codes, p.dn_scales);
    }
    if (!mxfp4) {
        const int64_t n = n_expert*n_embd;
        ext_moe_row_norm<<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const uint8_t *) down->data, (int64_t) down->nb[1], (int64_t) down->nb[2],
                (int) n_embd, (int) n_ff, (unsigned *) p.dn_norm_sq, n);
        CUDA_CHECK(cudaGetLastError());
    }
    int n_bad = 0;
    CUDA_CHECK(cudaMemcpy(&n_bad, bad, sizeof(int), cudaMemcpyDeviceToHost)); // waits for the kernels
    CUDA_CHECK(cudaFree(bad));
    p.ok = n_bad == 0;
    if (!p.ok) {
        // remember the refusal, free the planes
        ext_moe_free(p);
        p.gu_codes = p.gu_scales = p.dn_codes = p.dn_scales = nullptr;
        p.dn_norm_sq = p.gu_scale = p.dn_scale = nullptr;
        p.bytes = 0;
    }
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.%s planes %s: %.1f MiB for this layer, %.1f MiB in all (n_embd=%lld n_ff=%lld n_expert=%lld, %d MiB free before, %llu blocks below the scale range)\n",
            mxfp4 ? "mxfp4" : "fp4", p.ok ? "built" : mxfp4 ? "refused (scales that are not a number)" : "refused (scale codes with the sign bit)",
            (double) p.bytes/1048576.0, (double) ext_moe_cache_bytes.load()/1048576.0,
            (long long) n_embd, (long long) n_ff, (long long) n_expert, free_mib, n_lost);
    }
    ext_moe_cache.push_back(p);
    if (out != nullptr) {
        *out = p;
    }
    return p.ok;
}

// a CUDA buffer is freed: drop the planes of the weights that lived in it
void localai_ext_cuda_forget(const void * base, const size_t size) {
    localai_ext_cuda_head_screen_forget(base, size); // the planes of localai.head.screen
    if (base == nullptr || size == 0) {
        return;
    }
    std::lock_guard<std::mutex> lock(ext_moe_mutex);
    const char * lo = (const char *) base;
    const char * hi = lo + size;
    for (size_t i = 0; i < ext_moe_cache.size();) {
        ext_moe_packed & p = ext_moe_cache[i];
        const auto inside = [&](const void * ptr) { return (const char *) ptr >= lo && (const char *) ptr < hi; };
        if (inside(p.gate) || inside(p.up) || inside(p.down)) {
            if (p.ok) {
                ext_moe_free(p);
            }
            ext_moe_cache.erase(ext_moe_cache.begin() + i);
        } else {
            i++;
        }
    }
    // the memory rule of the MXFP4 form decides again for the next load of a device whose layers are all gone
    for (int d = 0; d < GGML_CUDA_MAX_DEVICES; ++d) {
        bool any = false;
        for (const ext_moe_packed & p : ext_moe_cache) {
            any = any || p.device == d;
        }
        if (!any) {
            ext_moe_mxfp4_memory_off[d] = false;
        }
    }
}

// ---- 2. the quantiser of the inputs ----

#if defined(BLACKWELL_MMA_AVAILABLE)
// The arithmetic of quantize_nvfp4_subblock and nvfp4_native_scale_error (quantize.cu) for 16 values divided by col_scale.
// Keep them equal. lo and hi get the 8 code bytes in the order of the kernel planes: byte p holds the values 2p and 2p + 1
// in its low and high nibble. Returns the E4M3 code of the scale.
static __device__ __forceinline__ uint8_t ext_moe_quantize_group(const float (&vals)[16], const float col_scale, uint32_t & lo, uint32_t & hi) {
    const float inv_col_scale = col_scale > 0.0f ? 1.0f / col_scale : 0.0f;

    float amax_sub = 0.0f;
#pragma unroll
    for (int k = 0; k < 16; ++k) {
        amax_sub = fmaxf(amax_sub, fabsf(vals[k] * inv_col_scale));
    }

    static constexpr int test_offsets[5] = { 0, -1, 1, -2, 2 };
    const int first_fp8_code = (int) ggml_cuda_fp32_to_ue4m3(amax_sub / 6.0f);

    uint8_t fp8_code       = (uint8_t) first_fp8_code;
    float   subblock_scale = ggml_cuda_ue4m3_to_fp32(fp8_code);

    bool  valid[5];
    float test_scale[5];
    float test_inv_scale[5];
    float err[5];
#pragma unroll
    for (int i = 0; i < 5; ++i) {
        const int test_code = first_fp8_code + test_offsets[i];
        valid[i]          = i == 0 || (test_code >= 0 && test_code <= 0x7e);
        test_scale[i]     = ggml_cuda_ue4m3_to_fp32((uint8_t) (valid[i] ? test_code : first_fp8_code));
        test_inv_scale[i] = test_scale[i] > 0.0f ? 0.5f / test_scale[i] : 0.0f;
        err[i]            = 0.0f;
    }

#pragma unroll
    for (int k = 0; k < 16; k += 4) {
        const float v0 = vals[k + 0] * inv_col_scale;
        const float v1 = vals[k + 1] * inv_col_scale;
        const float v2 = vals[k + 2] * inv_col_scale;
        const float v3 = vals[k + 3] * inv_col_scale;

#pragma unroll
        for (int c = 0; c < 5; ++c) {
            const float scale_dequant = 2.0f * test_scale[c];

            const __nv_fp4x4_e2m1 q(make_float4(v0 * test_inv_scale[c], v1 * test_inv_scale[c], v2 * test_inv_scale[c], v3 * test_inv_scale[c]));
            const __nv_fp4x4_storage_t q_storage = q.__x;
            const __nv_fp4x2_storage_t q_lo = static_cast<__nv_fp4x2_storage_t>(q_storage);
            const __nv_fp4x2_storage_t q_hi = static_cast<__nv_fp4x2_storage_t>(q_storage >> 8U);

            const __half2_raw hraw2_lo = __nv_cvt_fp4x2_to_halfraw2(q_lo, __NV_E2M1);
            const __half2_raw hraw2_hi = __nv_cvt_fp4x2_to_halfraw2(q_hi, __NV_E2M1);
            const float2 dq_lo = __half22float2(static_cast<__half2>(hraw2_lo));
            const float2 dq_hi = __half22float2(static_cast<__half2>(hraw2_hi));

            const float err0 = fabsf(v0) - fabsf(dq_lo.x) * scale_dequant;
            const float err1 = fabsf(v1) - fabsf(dq_lo.y) * scale_dequant;
            const float err2 = fabsf(v2) - fabsf(dq_hi.x) * scale_dequant;
            const float err3 = fabsf(v3) - fabsf(dq_hi.y) * scale_dequant;

            err[c] = fmaf(err0, err0, err[c]);
            err[c] = fmaf(err1, err1, err[c]);
            err[c] = fmaf(err2, err2, err[c]);
            err[c] = fmaf(err3, err3, err[c]);
        }
    }

    float best_err = err[0];
#pragma unroll
    for (int i = 1; i < 5; ++i) {
        if (valid[i] && err[i] < best_err) {
            best_err       = err[i];
            fp8_code       = (uint8_t) (first_fp8_code + test_offsets[i]);
            subblock_scale = test_scale[i];
        }
    }

    const float inv_scale = subblock_scale > 0.0f ? 0.5f / subblock_scale : 0.0f;
    const float s = inv_col_scale * inv_scale;

    lo = 0;
    hi = 0;
#pragma unroll
    for (int k = 0; k < 4; ++k) {
        const __nv_fp4x4_e2m1 q(make_float4(vals[4*k + 0] * s, vals[4*k + 1] * s, vals[4*k + 2] * s, vals[4*k + 3] * s));
        const uint32_t two = (uint32_t) (uint16_t) q.__x;
        if (k < 2) {
            lo |= two << (16*k);
        } else {
            hi |= two << (16*(k - 2));
        }
    }
    return fp8_code;
}

// One block per column of k values. Writes the codes and the scales of the column in the planes of the kernel and returns
// the scale of the column (largest value / (6*448), as quantize_mmq_nvfp4). *sum_sq gets, for the thread 0, the sum
// over the groups of the squared E4M3 scales (a bound of the norm of the quantised column: a value is at most 6 scales).
static __device__ __forceinline__ float ext_moe_quantize_column(const float * x, const int k, uint8_t * codes, uint8_t * scales, float * sum_sq) {
    __shared__ float shared_max[EXT_MOE_QUANT_THREADS/32];
    __shared__ float shared_sum[EXT_MOE_QUANT_THREADS/32];
    __shared__ float shared_scale;
    const int groups = k/16;
    const int lane = threadIdx.x % 32, warp = threadIdx.x/32, n_warps = blockDim.x/32;

    float amax = 0.0f;
    for (int g = threadIdx.x; g < groups; g += blockDim.x) {
#pragma unroll
        for (int j = 0; j < 4; ++j) {
            const float4 v = reinterpret_cast<const float4 *>(x + g*16)[j];
            amax = fmaxf(amax, fmaxf(fmaxf(fabsf(v.x), fabsf(v.y)), fmaxf(fabsf(v.z), fabsf(v.w))));
        }
    }
    amax = warp_reduce_max<32>(amax);
    if (lane == 0) {
        shared_max[warp] = amax;
    }
    __syncthreads();
    if (threadIdx.x == 0) {
        float m = 0.0f;
        for (int w = 0; w < n_warps; ++w) {
            m = fmaxf(m, shared_max[w]);
        }
        shared_scale = m / (6.0f * 448.0f);
    }
    __syncthreads();
    const float col_scale = shared_scale;

    float sum = 0.0f;
    for (int g = threadIdx.x; g < groups; g += blockDim.x) {
        float vals[16];
#pragma unroll
        for (int j = 0; j < 4; ++j) {
            const float4 v = reinterpret_cast<const float4 *>(x + g*16)[j];
            vals[4*j + 0] = v.x; vals[4*j + 1] = v.y; vals[4*j + 2] = v.z; vals[4*j + 3] = v.w;
        }
        uint32_t lo, hi;
        const uint8_t code = ext_moe_quantize_group(vals, col_scale, lo, hi);
        *reinterpret_cast<uint2 *>(codes + g*8) = make_uint2(lo, hi);
        scales[g] = code;
        const float e4m3 = 2.0f*ggml_cuda_ue4m3_to_fp32(code);
        sum += e4m3*e4m3;
    }
    // a fixed order of the sum: the lanes of a warp, then the warps
    sum = warp_reduce_sum<32>(sum);
    if (lane == 0) {
        shared_sum[warp] = sum;
    }
    __syncthreads();
    if (threadIdx.x == 0) {
        float total = 0.0f;
        for (int w = 0; w < n_warps; ++w) {
            total += shared_sum[w];
        }
        *sum_sq = total;
    }
    return col_scale;
}
#endif // defined(BLACKWELL_MMA_AVAILABLE)

// grid: one block per token. x [tokens][k]
static __global__ void ext_moe_quantize_input(const float * x, const int k, uint8_t * codes, uint8_t * scales, float * col_scale) {
#if defined(BLACKWELL_MMA_AVAILABLE)
    const int64_t t = blockIdx.x;
    float sum_sq = 0.0f;
    const float s = ext_moe_quantize_column(x + t*k, k, codes + t*(k/2), scales + t*(k/16), &sum_sq);
    if (threadIdx.x == 0) {
        col_scale[t] = s;
    }
#else
    GGML_UNUSED_VARS(x, k, codes, scales, col_scale);
    NO_DEVICE_CODE;
#endif
}

// what the quantiser of the hidden columns needs besides the columns
struct ext_moe_product_args {
    const int   * assignments; // packed -> token*top_k + slot
    const int   * offsets;     // [n_expert + 1]
    const int   * ids;
    int           ids_stride;
    int           top_k;
    int           n_expert;
    const float * weights;     // [tokens*top_k] router weights
    const float * scale_down;  // per expert, or one value, or null
    int           scale_down_n;
    const float * norm_sq;     // [n_expert] largest squared row norm of the down weights
    float       * coef;        // [packed] factor of the products of the column: weight * column scale * expert scale
    float       * bound;       // [token*top_k + slot] bound of the absolute value of every term of the column
};

// grid: one block per packed assignment. h [assignments][k]
static __global__ void ext_moe_quantize_hidden(const float * h, const int k, uint8_t * codes, uint8_t * scales, const ext_moe_product_args P) {
#if defined(BLACKWELL_MMA_AVAILABLE)
    const int64_t c = blockIdx.x;
    if (c >= P.offsets[P.n_expert]) {
        return;
    }
    float sum_sq = 0.0f;
    const float s = ext_moe_quantize_column(h + c*k, k, codes + c*(k/2), scales + c*(k/16), &sum_sq);
    if (threadIdx.x == 0) {
        const int   a = P.assignments[c];
        const int   e = route_id(P.ids, P.ids_stride, P.top_k, a);
        const float coef = P.weights[a]*s*(P.scale_down == nullptr ? 1.0f : P.scale_down[P.scale_down_n == 1 ? 0 : e]);
        P.coef[c]  = coef;
        // |sum_j w_j h_j| <= |w| |h|, and a quantised value is at most 6 of its E4M3 scale: |h|^2 <= 16 * 36 * sum of scale^2
        P.bound[a] = fabsf(coef)*sqrtf(P.norm_sq[e]*576.0f*sum_sq);
    }
#else
    GGML_UNUSED_VARS(h, k, codes, scales, P);
    NO_DEVICE_CODE;
#endif
}

// One thread per packed assignment, after a gate kernel that quantised the hidden columns itself: h_exp [assignments][pieces]
// holds the exponent of the power of two each piece of a column was divided by. The scale of the column is the largest
// one; the E4M3 scale of every group of a piece with a smaller exponent moves down by the difference, which is exact
// while the scale stays a normal number (a group more than 2^14 below the largest of its column loses digits, as it
// does when the column is quantised with one scale from the start). Then the factor and the bound of the column, as
// ext_moe_quantize_hidden.
static __global__ void ext_moe_finish_hidden(const int8_t * h_exp, const int pieces, const int groups_per_piece, uint8_t * scales, const ext_moe_product_args P) {
#if defined(BLACKWELL_MMA_AVAILABLE)
    const int64_t c = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (c >= P.offsets[P.n_expert]) {
        return;
    }
    int e_col = LOCALAI_EXT_MOE_NO_EXP;
    for (int i = 0; i < pieces; ++i) {
        e_col = max(e_col, (int) h_exp[c*pieces + i]);
    }
    uint8_t * s = scales + c*pieces*groups_per_piece;
    float sum_sq = 0.0f;
    for (int i = 0; i < pieces; ++i) {
        const int e = h_exp[c*pieces + i];
        for (int j = 0; j < groups_per_piece; ++j) {
            uint8_t code = s[i*groups_per_piece + j];
            if (e != e_col && code != 0) {
                code = e == LOCALAI_EXT_MOE_NO_EXP ? 0 : ggml_cuda_fp32_to_ue4m3(ldexpf(2.0f*ggml_cuda_ue4m3_to_fp32(code), e - e_col)); // the helper returns half the E4M3 value
                s[i*groups_per_piece + j] = code;
            }
            const float e4m3 = 2.0f*ggml_cuda_ue4m3_to_fp32(code);
            sum_sq += e4m3*e4m3;
        }
    }
    const float col_scale = e_col == LOCALAI_EXT_MOE_NO_EXP ? 0.0f : ldexpf(1.0f, e_col);
    const int   a = P.assignments[c];
    const int   e = route_id(P.ids, P.ids_stride, P.top_k, a);
    const float coef = P.weights[a]*col_scale*(P.scale_down == nullptr ? 1.0f : P.scale_down[P.scale_down_n == 1 ? 0 : e]);
    P.coef[c]  = coef;
    P.bound[a] = fabsf(coef)*sqrtf(P.norm_sq[e]*576.0f*sum_sq);
#else
    GGML_UNUSED_VARS(h_exp, pieces, groups_per_piece, scales, P);
    NO_DEVICE_CODE;
#endif
}

// ---- 3. the quantum of each token ----

// One thread per token: quantum[2t] = 2^n with 2^(n + 22) above the sum of the bounds of the terms of the token,
// quantum[2t + 1] = 2^-n. Both are built from their exponent, so they are exact powers of two.
static __global__ void ext_moe_quantum_tokens(const int * ids, const int ids_stride, const int top_k, const int n_expert, const float * bound,
        float * quantum, const int n_tokens, const int step_bits) {
    const int t = blockIdx.x*blockDim.x + threadIdx.x;
    if (t >= n_tokens) {
        return;
    }
    float sum = 0.0f;
    for (int s = 0; s < top_k; ++s) {
        const int e = ids[(int64_t) t*ids_stride + s];
        if (e >= 0 && e < n_expert) {
            sum += bound[t*top_k + s];
        }
    }
    // 2^eb <= sum < 2^(eb + 1)
    const int eb = (int) ((__float_as_uint(sum) >> 23) & 0xff) - 127;
    const int n  = max(-100, min(100, eb + 1 - step_bits));
    quantum[2*t + 0] = __uint_as_float((unsigned) (n + 127) << 23);
    quantum[2*t + 1] = __uint_as_float((unsigned) (127 - n) << 23);
}

// ---- the node ----

static bool ext_moe_scale_ok(const ggml_tensor * s, const int64_t n_expert) {
    return s != nullptr && s->type == GGML_TYPE_F32 && ggml_is_contiguous(s) && (ggml_nelements(s) == 1 || ggml_nelements(s) == n_expert);
}

static bool ext_moe_weight_ok(const ggml_tensor * w, const int64_t k, const int64_t rows, const int64_t n_expert, const bool mxfp4 = false) {
    const int64_t row_bytes = mxfp4 ? k/QK_MXFP4*(int64_t) sizeof(block_mxfp4) : k/QK_NVFP4*(int64_t) sizeof(block_nvfp4);
    return w != nullptr && w->type == (mxfp4 ? GGML_TYPE_MXFP4 : GGML_TYPE_NVFP4) && w->ne[0] == k && w->ne[1] == rows && w->ne[2] == n_expert &&
        w->ne[3] == 1 && w->extra == nullptr && (int64_t) w->nb[1] == row_bytes && w->nb[2] == w->nb[1]*(size_t) rows;
}

// the structure the kernels take: shapes, types and strides
static bool ext_moe_check(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != LOCALAI_EXT_MOE_FP4_VARIANT) {
        return false;
    }
    const ggml_tensor * x = op->src[0], * ids = op->src[1], * weights = op->src[2];
    const ggml_tensor * gate = op->src[3], * up = op->src[4], * down = op->src[5];
    if (x == nullptr || ids == nullptr || weights == nullptr || gate == nullptr || up == nullptr || down == nullptr) {
        return false;
    }
    const int64_t n_embd = gate->ne[0], n_ff = gate->ne[1], n_expert = gate->ne[2];
    const int64_t top_k = ids->ne[0], T = ids->ne[1];
    if (n_embd <= 0 || n_ff <= 0 || T <= 0 || n_embd % 256 != 0 || n_ff % 256 != 0 || n_embd > 65536 || n_ff > 65536 ||
            n_expert < 32 || n_expert % 32 != 0 || n_expert > LOCALAI_EXT_MOE_MAX_EXPERTS || top_k < 1 || top_k > EXT_MOE_MAX_TOP_K ||
            T*top_k > (1 << 28) || n_expert*2*n_ff > INT32_MAX/2 || n_expert*n_embd > INT32_MAX/2) {
        return false;
    }
    // MXFP4 with no gate: src[3] is src[4] (the up weights), no weight scales
    const bool mxfp4 = (p.flags & LOCALAI_EXT_MOE_FP4_NOGATE) != 0;
    if (mxfp4 && (gate != up || (p.flags & LOCALAI_EXT_MOE_FP4_SCALES) != 0)) {
        return false;
    }
    if (!ext_moe_weight_ok(gate, n_embd, n_ff, n_expert, mxfp4) || !ext_moe_weight_ok(up, n_embd, n_ff, n_expert, mxfp4) ||
            !ext_moe_weight_ok(down, n_ff, n_embd, n_expert, mxfp4)) {
        return false;
    }
    if (x->type != GGML_TYPE_F32 || !ggml_is_contiguous(x) || x->ne[0] != n_embd || ggml_nelements(x) != n_embd*T) {
        return false;
    }
    if (ids->type != GGML_TYPE_I32 || ids->ne[2] != 1 || ids->ne[3] != 1 || ids->nb[0] != sizeof(int32_t) || ids->nb[1] % sizeof(int32_t) != 0) {
        return false;
    }
    if (weights->type != GGML_TYPE_F32 || !ggml_is_contiguous(weights) || ggml_nelements(weights) != top_k*T) {
        return false;
    }
    if (op->type != GGML_TYPE_F32 || op->ne[0] != n_embd || op->ne[1] != T || ggml_nelements(op) != n_embd*T) {
        return false;
    }
    if ((p.flags & LOCALAI_EXT_MOE_FP4_SCALES) != 0) {
        if (!ext_moe_scale_ok(op->src[6], n_expert) || !ext_moe_scale_ok(op->src[7], n_expert) || !ext_moe_scale_ok(op->src[8], n_expert)) {
            return false;
        }
    }
    return true;
}

// does the build have the kernel for this device: the FP4 tensor-core instruction of sm_120a and sm_121a
static bool ext_moe_device_ok(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count) {
        return false;
    }
    const int cc = localai_ext_adapter::cc_of(device);
    return GGML_CUDA_CC_IS_NVIDIA(cc) && cc >= GGML_CUDA_CC_BLACKWELL && cc < GGML_CUDA_CC_RUBIN &&
        ggml_cuda_highest_compiled_arch(cc) >= GGML_CUDA_CC_BLACKWELL;
}

// the devices where the node runs when the switch is 1: DGX Spark (GB10), where it was measured
static bool ext_moe_auto_device(const int device) {
    return localai_ext_adapter::cc_of(device) == GGML_CUDA_CC_GB10;
}

// the devices where the MXFP4 form runs: 0 none; unset (Automatic) the rule localai_dev::auto_ext_moe_mxfp4; 1 and 2
// every device with the kernel. The memory rule comes after (ext_moe_planes).
static bool ext_moe_mxfp4_device(const int device) {
    const int mode = localai_ext::moe_mxfp4_mode();
    if (mode == 0 || !ext_moe_device_ok(device)) {
        return false;
    }
    return mode > 0 || localai_dev::auto_ext_moe_mxfp4(localai_dev_props(device));
}

bool localai_ext_cuda_moe_fp4_supported(const ggml_tensor * op) {
    if (op->src[3] == nullptr) {
        return false;
    }
    const int device = op->src[3]->buffer == nullptr ? ggml_cuda_get_device() : localai_ext_cuda_buffer_device(op->src[3]);
    return ext_moe_device_ok(device) && ext_moe_check(op);
}

bool localai_ext_cuda_moe_fp4_allowed(const int device, const ggml_tensor * op) {
    if (!ext_moe_device_ok(device) || !ext_moe_check(op)) {
        return false;
    }
    const localai_ext_params p = localai_ext_get_params(op);
    // the switch of the MXFP4 form at 1 or 2 acts on every device that has the kernel; Automatic (unset) on the devices
    // of its rule (the builder asks only when it is not 0)
    if ((p.flags & (LOCALAI_EXT_MOE_FP4_FORCE | LOCALAI_EXT_MOE_FP4_NOGATE)) == 0 && !ext_moe_auto_device(device)) {
        return false;
    }
    if ((p.flags & LOCALAI_EXT_MOE_FP4_NOGATE) != 0 && !ext_moe_mxfp4_device(device)) {
        return false;
    }
    // GGML_CUDA_MMQ_PREC=q8 asks every quantised matmul for 8-bit activations: the node has NVFP4 activations only
    if (const char * prec = getenv("GGML_CUDA_MMQ_PREC")) {
        if ((prec[0] == 'q' || prec[0] == 'Q') && prec[1] == '8' && prec[2] == '\0') {
            return false;
        }
    }
    // the planes of the layer, now: a layer whose planes do not fit keeps the upstream nodes
    return ext_moe_planes(device, op->src[3], op->src[4], op->src[5], p.spare[0], p.spare[1],
            (p.flags & (LOCALAI_EXT_MOE_FP4_FORCE | LOCALAI_EXT_MOE_FP4_FIT)) != 0, nullptr);
}

const char * localai_ext_cuda_moe_mxfp4_switch_state(const int device) {
    if (!ext_moe_device_ok(device)) {
        return "not_used";
    }
    return ext_moe_mxfp4_device(device) && !ext_moe_mxfp4_memory_off[device] ? "on" : "off";
}

const char * localai_ext_cuda_moe_mxfp4_switch_detail(const int device) {
    const int mode = localai_ext::moe_mxfp4_mode();
    return ext_moe_mxfp4_device(device) && mode != 2 && ext_moe_mxfp4_memory_off[device] ? "memory" : "";
}

const char * localai_ext_cuda_moe_fp4_switch_state(const int device) {
    if (!ext_moe_device_ok(device)) {
        return "not_used";
    }
    const int mode = localai_ext::moe_fp4_mode();
    if (mode == 0) {
        return "off";
    }
    return mode == 2 || ext_moe_auto_device(device) ? "on" : "off";
}

void localai_ext_cuda_moe_fp4(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(ext_moe_device_ok(ctx.device) && ext_moe_check(dst));
    const localai_ext_params p = localai_ext_get_params(dst);
    const ggml_tensor * x = dst->src[0], * ids = dst->src[1], * weights = dst->src[2];
    const ggml_tensor * gate = dst->src[3], * up = dst->src[4], * down = dst->src[5];
    const bool has_scales = (p.flags & LOCALAI_EXT_MOE_FP4_SCALES) != 0;
    const bool mxfp4      = (p.flags & LOCALAI_EXT_MOE_FP4_NOGATE) != 0; // one product (up) in front of the squared ReLU
    const ggml_tensor * s_gate = has_scales ? dst->src[6] : nullptr;
    const ggml_tensor * s_up   = has_scales ? dst->src[7] : nullptr;
    const ggml_tensor * s_down = has_scales ? dst->src[8] : nullptr;

    const int n_embd = (int) gate->ne[0], n_ff = (int) gate->ne[1], n_expert = (int) gate->ne[2];
    const int top_k  = (int) ids->ne[0];
    const int T      = (int) ids->ne[1];
    const int n_asg  = T*top_k;
    const int ids_stride = (int) (ids->nb[1]/sizeof(int32_t));
    cudaStream_t stream = ctx.stream();

    ext_moe_packed packed;
    const ext_moe_packed * planes = &packed;
    if (!ext_moe_planes(ctx.device, gate, up, down, 0, 1, true, &packed)) {
        GGML_ABORT("localai.moe.fp4: the planes of the expert weights are not available (out of memory, or scale codes the kernel can not read)");
    }

    const int  level = localai_ext::trace_level();
    const bool timed = level >= 2;
    double times[6] = { 0.0, 0.0, 0.0, 0.0, 0.0, 0.0 };
    auto t_last = std::chrono::steady_clock::now();
    const auto mark = [&](const int i) {
        if (timed) {
            CUDA_CHECK(cudaStreamSynchronize(stream));
            const auto now = std::chrono::steady_clock::now();
            times[i] = std::chrono::duration<double, std::milli>(now - t_last).count();
            t_last = now;
        }
    };
    if (timed) {
        CUDA_CHECK(cudaStreamSynchronize(stream));
        t_last = std::chrono::steady_clock::now();
    }

    // the buffers of the batch
    const int jobs_cap = localai_ext_moe_jobs_cap(n_asg, n_expert, EXT_MOE_COLUMNS);
    const int tiles    = (n_asg + LOCALAI_EXT_MOE_HIST_ASSIGNMENTS - 1)/LOCALAI_EXT_MOE_HIST_ASSIGNMENTS;
    // the up tile of the MXFP4 form, and its own job list when its column count is not EXT_MOE_COLUMNS
    // (the NVFP4 form has the same field for its gate tile, LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE)
    const int up_field = (p.flags & LOCALAI_EXT_MOE_FP4_UP_MASK) >> LOCALAI_EXT_MOE_FP4_UP_SHIFT;
    const auto with_tile = [&](const int n, auto && f) {
        if (mxfp4) {
            ext_moe_up_tile(n, f);
        } else {
            ext_moe_gate_tile(n, f);
        }
    };
    int up_tile = mxfp4 ? (up_field > 0 ? std::min(up_field - 1, 9) : localai_ext::moe_mxfp4_up_tile(T)) :
                          (up_field > 0 ? std::min(up_field - 1, 6) : localai_ext::moe_fp4_gate_tile(T));
    int up_columns = EXT_MOE_COLUMNS;
    with_tile(up_tile, [&](auto tag) {
        // a K step of 256 needs n_embd in whole steps: the default tile takes the others
        if (n_embd % decltype(tag)::step_k != 0) {
            up_tile = 0;
        }
    });
    with_tile(up_tile, [&](auto tag) { up_columns = decltype(tag)::columns; });
    const int up_jobs_cap = up_columns == EXT_MOE_COLUMNS ? 0 : localai_ext_moe_jobs_cap(n_asg, n_expert, up_columns);
    ggml_cuda_pool_alloc<int> route(ctx.pool(), (size_t) tiles*n_expert + 3*n_expert + 1 + 2*jobs_cap + 4 + n_asg + 2*up_jobs_cap + 4);
    int * hist = route.get();
    groups_t g;
    g.counts      = hist + (size_t) tiles*n_expert;
    g.offsets     = g.counts + n_expert;
    g.cursors     = g.offsets + n_expert + 1;
    g.job_experts = g.cursors + n_expert;
    g.job_columns = g.job_experts + jobs_cap;
    g.jobs        = g.job_columns + jobs_cap;
    g.assignments = g.jobs + 4;
    groups_t g_up = g;
    if (up_jobs_cap > 0) {
        g_up.job_experts = g.assignments + n_asg;
        g_up.job_columns = g_up.job_experts + up_jobs_cap;
        g_up.jobs        = g_up.job_columns + up_jobs_cap;
    }

    ggml_cuda_pool_alloc<uint8_t> in_codes(ctx.pool(), (size_t) T*(n_embd/2));
    ggml_cuda_pool_alloc<uint8_t> in_scales(ctx.pool(), (size_t) T*(n_embd/16));
    ggml_cuda_pool_alloc<float>   in_scale(ctx.pool(), (size_t) T);
    // the gate kernel quantises the hidden columns itself, or writes them as FP32 for a pass of their own
    const bool fused = localai_ext::moe_fp4_fuse() != 0;
    const int  pieces = n_ff/ext_moe_gate_shape::warp_features;
    ggml_cuda_pool_alloc<float>   hidden(ctx.pool());
    ggml_cuda_pool_alloc<int8_t>  h_exp(ctx.pool());
    if (fused) {
        h_exp.alloc((size_t) n_asg*pieces);
    } else {
        hidden.alloc((size_t) n_asg*n_ff);
    }
    ggml_cuda_pool_alloc<uint8_t> h_codes(ctx.pool(), (size_t) n_asg*(n_ff/2));
    ggml_cuda_pool_alloc<uint8_t> h_scales(ctx.pool(), (size_t) n_asg*(n_ff/16));
    ggml_cuda_pool_alloc<float>   coef(ctx.pool(), (size_t) n_asg);
    ggml_cuda_pool_alloc<float>   bound(ctx.pool(), (size_t) n_asg);
    ggml_cuda_pool_alloc<float>   quantum(ctx.pool(), (size_t) 2*T);

    // the tensor maps of the two kernels
    // the down tile: 0 rows, 1 jobs, 2 s256, 3 f128, 4 f128w8 (see moe_mxfp4_down); the NVFP4 form takes rows or jobs
    const bool rows_ok   = (p.flags & LOCALAI_EXT_MOE_FP4_JOBS) == 0 && n_ff % 512 == 0;
    const int  mx_down   = localai_ext::moe_mxfp4_down();
    const int  down_tile = mxfp4 ? (mx_down == 0 || mx_down == 2 ? (rows_ok ? mx_down : 1) : mx_down) :
                                   (rows_ok && localai_ext::moe_fp4_rows() != 0 ? 0 : 1);
    const bool down_rows = down_tile == 0;
    static const char * const down_names[] = { "rows", "jobs", "s256", "f128", "f128w8" };
    maps_t gate_maps, down_maps;
    {
        planes_t pg = { in_codes.get(), in_scales.get(), T, planes->gu_codes, planes->gu_scales, (int64_t) n_expert*(mxfp4 ? 1 : 2)*n_ff };
        planes_t pd = { h_codes.get(), h_scales.get(), n_asg, planes->dn_codes, planes->dn_scales, (int64_t) n_expert*n_embd };
        bool up_ok = false;
        with_tile(up_tile, [&](auto tag) {
            up_ok = localai_ext_moe::make_maps<decltype(tag)>(gate_maps, pg, n_embd, CU_TENSOR_MAP_L2_PROMOTION_L2_128B);
        });
        const bool ok = up_ok &&
            (down_tile == 0 ? localai_ext_moe::make_maps<ext_moe_down_rows_shape>(down_maps, pd, n_ff, CU_TENSOR_MAP_L2_PROMOTION_NONE) :
             down_tile == 2 ? localai_ext_moe::make_maps<ext_moe_down_s256_shape>(down_maps, pd, n_ff, CU_TENSOR_MAP_L2_PROMOTION_NONE) :
             down_tile == 3 ? localai_ext_moe::make_maps<ext_moe_down_f128_shape>(down_maps, pd, n_ff, CU_TENSOR_MAP_L2_PROMOTION_NONE) :
             down_tile == 4 ? localai_ext_moe::make_maps<ext_moe_down_f128w8_shape>(down_maps, pd, n_ff, CU_TENSOR_MAP_L2_PROMOTION_NONE) :
                              localai_ext_moe::make_maps<ext_moe_down_shape>(down_maps, pd, n_ff, CU_TENSOR_MAP_L2_PROMOTION_NONE));
        if (!ok) {
            GGML_ABORT("localai.moe.fp4: cuTensorMapEncodeTiled failed");
        }
    }

    if (level >= 1) {
        // hidden: the hidden columns are quantised by the gate kernel (fused), or by a pass of their own
        fprintf(stderr, "localai-ext: moe.%s fired T=%d n_embd=%d n_ff=%d n_expert=%d top_k=%d down=%s hidden=%s up=%d\n", mxfp4 ? "mxfp4" : "fp4", T, n_embd, n_ff,
            n_expert, top_k, down_names[down_tile], fused ? "fused" : "pass", up_tile);
    }
    ext_moe_fired.fetch_add(1);

    // 1. the routes by expert, the jobs
    count_routes<<<tiles, n_expert, 0, stream>>>((const int *) ids->data, ids_stride, top_k, hist, n_asg);
    scan_routes<<<1, n_expert, 0, stream>>>(g, hist, tiles, EXT_MOE_COLUMNS);
    pack_routes<<<(n_asg + 255)/256, 256, 0, stream>>>((const int *) ids->data, ids_stride, top_k, n_expert, g, hist, n_asg);
    if (up_jobs_cap > 0) {
        build_jobs<<<1, n_expert, 0, stream>>>(g_up, up_columns);
    }
    CUDA_CHECK(cudaGetLastError());
    mark(0);
    int n_jobs = 0, n_active = 0;
    if (timed) {
        // the size of the work: the jobs and the experts with a token (each job reads the rows of its expert once)
        std::vector<int> counts(n_expert);
        CUDA_CHECK(cudaMemcpy(&n_jobs, g.jobs, sizeof(int), cudaMemcpyDeviceToHost));
        CUDA_CHECK(cudaMemcpy(counts.data(), g.counts, (size_t) n_expert*sizeof(int), cudaMemcpyDeviceToHost));
        for (const int c : counts) {
            n_active += c > 0;
        }
        t_last = std::chrono::steady_clock::now();
    }

    // 2. the input as NVFP4, by token; the output starts at zero
    const int quant_in_threads = std::max(32, std::min(EXT_MOE_QUANT_THREADS, (n_embd/16 + 31)/32*32));
    ext_moe_quantize_input<<<T, quant_in_threads, 0, stream>>>((const float *) x->data, n_embd, in_codes.get(), in_scales.get(), in_scale.get());
    CUDA_CHECK(cudaGetLastError());
    CUDA_CHECK(cudaMemsetAsync(dst->data, 0, ggml_nbytes(dst), stream));
    mark(1);

    const int n_sm = ggml_cuda_info().devices[ctx.device].nsm;

    // 3. gate and up of every assignment, h = silu(gate) * up
    {
        args_t A = {};
        A.g               = g;
        A.k               = n_embd;
        A.rows            = n_ff;
        A.top_k           = top_k;
        A.in_scale_stride = n_embd/16;
        A.bank_rows       = (mxfp4 ? 1 : 2)*n_ff;
        A.out_stride      = n_ff;
        A.token_scales    = in_scales.get();
        A.col_a           = in_scale.get();
        A.scale_a         = s_gate ? (const float *) s_gate->data : nullptr;
        A.scale_b         = mxfp4 ? planes->gu_scale : s_up ? (const float *) s_up->data : nullptr;
        A.scale_a_n       = s_gate ? (int) ggml_nelements(s_gate) : 1;
        A.scale_b_n       = mxfp4 ? n_expert : s_up ? (int) ggml_nelements(s_up) : 1;
        A.out             = fused ? nullptr : hidden.get();
        A.h_codes         = fused ? h_codes.get() : nullptr;
        A.h_scales        = fused ? h_scales.get() : nullptr;
        A.h_exp           = fused ? h_exp.get() : nullptr;
        A.act_softcap     = (p.flags & LOCALAI_EXT_MOE_FP4_SOFTCAP) != 0;
        A.act_scale       = p.eps;
        A.act_cap         = p.scale;
        with_tile(up_tile, [&](auto tag) {
            using U = decltype(tag);
            args_t U_args = A;
            U_args.g     = g_up;
            U_args.steps = n_embd/U::step_k;
            localai_ext_moe::launch<U>(gate_maps, U_args, up_jobs_cap > 0 ? up_jobs_cap : jobs_cap, n_sm, 1, stream);
        });
    }
    mark(2);

    // 4. h as NVFP4, by assignment, with the factor and the bound of its terms; the quantum of each token
    {
        ext_moe_product_args P = {};
        P.assignments  = g.assignments;
        P.offsets      = g.offsets;
        P.ids          = (const int *) ids->data;
        P.ids_stride   = ids_stride;
        P.top_k        = top_k;
        P.n_expert     = n_expert;
        P.weights      = (const float *) weights->data;
        P.scale_down   = mxfp4 ? planes->dn_scale : s_down ? (const float *) s_down->data : nullptr;
        P.scale_down_n = mxfp4 ? n_expert : s_down ? (int) ggml_nelements(s_down) : 1;
        P.norm_sq      = planes->dn_norm_sq;
        P.coef         = coef.get();
        P.bound        = bound.get();
        const int quant_h_threads = std::max(32, std::min(EXT_MOE_QUANT_THREADS, (n_ff/16 + 31)/32*32));
        if (fused) {
            ext_moe_finish_hidden<<<(n_asg + 255)/256, 256, 0, stream>>>(h_exp.get(), pieces, ext_moe_gate_shape::warp_features/16, h_scales.get(), P);
        } else {
            ext_moe_quantize_hidden<<<n_asg, quant_h_threads, 0, stream>>>(hidden.get(), n_ff, h_codes.get(), h_scales.get(), P);
        }
        ext_moe_quantum_tokens<<<(T + 255)/256, 256, 0, stream>>>((const int *) ids->data, ids_stride, top_k, n_expert, bound.get(), quantum.get(), T, localai_ext::moe_fp4_step_bits());
        CUDA_CHECK(cudaGetLastError());
    }
    mark(3);

    // 5. down of every assignment, added to its token
    {
        args_t A = {};
        A.g               = g;
        A.k               = n_ff;
        A.rows            = n_embd;
        A.top_k           = top_k;
        A.in_scale_stride = n_ff/16;
        A.bank_rows       = n_embd;
        A.out_stride      = n_embd;
        A.col_a           = coef.get();
        A.col_b           = quantum.get();
        A.scale_a_n       = 1;
        A.scale_b_n       = 1;
        A.out             = (float *) dst->data;
        if (down_rows) {
            A.steps = n_ff/ext_moe_down_rows_shape::step_k;
            localai_ext_moe::launch<ext_moe_down_rows_shape>(down_maps, A, jobs_cap, n_sm, 1, stream);
        } else if (down_tile == 2) {
            A.steps = n_ff/ext_moe_down_s256_shape::step_k;
            localai_ext_moe::launch<ext_moe_down_s256_shape>(down_maps, A, jobs_cap, n_sm, 1, stream);
        } else if (down_tile == 3) {
            A.steps = n_ff/ext_moe_down_f128_shape::step_k;
            localai_ext_moe::launch<ext_moe_down_f128_shape>(down_maps, A, jobs_cap, n_sm, 1, stream);
        } else if (down_tile == 4) {
            A.steps = n_ff/ext_moe_down_f128w8_shape::step_k;
            localai_ext_moe::launch<ext_moe_down_f128w8_shape>(down_maps, A, jobs_cap, n_sm, 1, stream);
        } else {
            A.steps = n_ff/ext_moe_down_shape::step_k;
            localai_ext_moe::launch<ext_moe_down_shape>(down_maps, A, jobs_cap, n_sm, 2, stream);
        }
    }
    mark(4);

    if (timed) {
        fprintf(stderr, "localai-ext: moe.fp4 times T=%d route=%.3f quant_in=%.3f gate=%.3f quant_h=%.3f down=%.3f total=%.3f jobs=%d active=%d ms\n", T,
            times[0], times[1], times[2], times[3], times[4], times[0] + times[1] + times[2] + times[3] + times[4], n_jobs, n_active);
    }
}

#else // the node is not available in this build (HIP, MUSA, no driver API, a CUDA toolkit before 12.8)

void localai_ext_cuda_forget(const void * base, const size_t size) {
    localai_ext_cuda_head_screen_forget(base, size); // the planes of localai.head.screen
}

bool localai_ext_cuda_moe_fp4_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

bool localai_ext_cuda_moe_fp4_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_moe_fp4_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_moe_mxfp4_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_moe_mxfp4_switch_detail(const int device) {
    GGML_UNUSED(device);
    return "";
}

void localai_ext_cuda_moe_fp4(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.moe.fp4 is not available in this build");
}

#endif // LOCALAI_EXT_MOE_FP4

// the answer of the backend to the model builder, for every op of the extension
bool localai_ext_cuda_allowed(const int device, const ggml_tensor * op) {
    const char * id = localai_ext_op_id(op);
    if (id == nullptr) {
        return false;
    }
    if (strcmp(id, LOCALAI_EXT_OP_MOE_FP4) == 0) {
        return localai_ext_cuda_moe_fp4_allowed(device, op);
    }
    if (strcmp(id, LOCALAI_EXT_OP_MOE_FEW) == 0) { return localai_ext_cuda_moe_few_allowed(device, op); } // localai-ext-moe-few.cu
    if (strcmp(id, LOCALAI_EXT_OP_MOE_DOWN) == 0) { return localai_ext_cuda_moe_down_allowed(device, op); } // localai-ext-moe-down.cu
    if (strcmp(id, LOCALAI_EXT_OP_HC_FEW) == 0) { return localai_ext_cuda_hc_few_allowed(device, op); } // localai-ext-hc-few.cu
    if (strcmp(id, LOCALAI_EXT_OP_HEAD_SCREEN) == 0) { return localai_ext_cuda_head_screen_allowed(device, op); } // localai-ext-head-screen.cu
    if (strcmp(id, LOCALAI_EXT_OP_QSA_PICK) == 0 || strcmp(id, LOCALAI_EXT_OP_QSA_MASK) == 0) { return localai_ext_cuda_qsa_allowed(device, op); } // localai-ext-qsa.cu
    if (strcmp(id, LOCALAI_EXT_OP_QSA_SCORE) == 0) { return localai_ext_cuda_qsa_score_allowed(device, op); } // localai-ext-qsa-score.cu
    if (strcmp(id, LOCALAI_EXT_OP_MOE_SUM) == 0 || strcmp(id, LOCALAI_EXT_OP_FFN_POST) == 0) { return localai_ext_cuda_ffn_post_allowed(device, op); } // localai-ext-ffn-post.cu
    // localai.hc.pre and the ops of the 16-bit rows (localai.hc.post, localai.sm.read, localai.sm.write):
    // localai-ext-hc.cu checks the device and gives the row ops to localai-ext-rows16.cu
    return localai_ext_cuda_hc_pre_allowed(device, op);
}
