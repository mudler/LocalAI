// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: a coarse pass over the output head that bounds every logit, and an exact pass only over the rows that can
// still be the largest, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0, its int8 head screen (an
// idea only, no code of it, THIRD_PARTY_NOTICES.md). The planes, the bounds and the exact pass here are our own.
//
// localai.head.screen on CUDA (see localai-ext-head-screen.h for what it computes). Three kernels on the q8_1 image of
// the input (the image the upstream mat-vec reads):
//
//   screen: a warp per row of the head reads the row of the screen planes (the high nibble, one or two more bits of
//           each value and the block scales, 1408 or 1664 bytes where the Q8_0 row has 2176) and writes the upper bound
//           of each column into dst; the largest lower bound of each column goes to an atomic threshold.
//   mark:   every value of dst becomes minus infinity, and the rows whose upper bound reaches the threshold of at
//           least one column go to a list.
//   exact:  a fixed grid takes the rows of the list and computes them for every column with the code of the upstream
//           mat-vec (mmvq.cu): the same vec_dot_q8_0_q8_1, the same lanes, the same sums across the warps and the same
//           butterfly. The number of warps of the upstream launch for this head and this step width is found at load
//           (the load check below). The list has room for every row, so a step whose bounds are loose (many rows
//           survive) is still exact; it only costs more.
//
// A step of 2 to 8 columns (localai_ext_head_screen_rows) uses the screen on int8 tensor cores (hs_screen_mma: a warp
// per tile of 16 rows, one MMA per block of 32 values for all columns, so the screen reads the planes once for all
// columns). Its exact pass follows the upstream kernel of that width: the mat-vec as above, or, where the upstream head
// is the few-row MMQ (mmq-few.cu, 4 to 8 columns on most GPUs), hs_exact_few with the code of that kernel over the tiles
// of 16 rows that hold a kept row, on the image the few-row MMQ reads.
//
// The planes are made once per head from its Q8_0 values (a copy of the top bits, no new rounding) and live until the
// buffer of the weights is freed: n_vocab * row bytes, 350 MB with 5 bits and 413 MB with 6 bits for the head of
// Qwen4-35B-A3B, 554 MB and 654 MB for the head of NemoChonk Nano (262144 rows of 3072 values). The model builder asks for them only when the free memory holds them and 1 GiB more.
//
// The load check (once per head and step width, at the first graph that asks): on a random input it runs the upstream
// kernel of the width (mat-vec or few-row MMQ) over the whole head and the exact kernel over every row (with 1, 2, 4 and 8
// warps for the mat-vec) and takes the variant whose results have the same bits for every row; it also checks that every
// upstream value lies within its bounds.
// When no count matches, or a bound fails, the node is refused for that step width and the upstream head runs.

// HIP: the 2-bit sketch of a 1-row step and its exact pass are built (the 5-bit planes, the tensor-core screens and the
// few-row exact pass are CUDA only); the adapter shows its helpers to a unit that defines this before it includes it
#if defined(GGML_USE_HIP)
#define LOCALAI_EXT_HIP_HEAD 1
#endif

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <algorithm>
#include <atomic>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <mutex>
#include <vector>

#if defined(LOCALAI_EXT_CUDA) || defined(LOCALAI_EXT_HIP_HEAD)

namespace {

constexpr int HS_MAX_COLS      = LOCALAI_EXT_HEAD_SCREEN_MAX_COLS;
constexpr int HS_SCREEN_WARPS  = 8;    // warps of a block of the screen kernel
constexpr int HS_MAX_BLOCKS    = 128;  // blocks of 32 values per row (rows up to 4096 values)
constexpr int HS_EXACT_PER_SM  = 4;    // blocks of the exact kernel per SM
constexpr float HS_MARGIN      = 127.0f/4096.0f; // times sum |d_w d_x| sum |a|: the float rounding of bounds and exact pass
constexpr int HS_NW_FEW        = 16;   // hs_head::nw of a width whose upstream head is the few-row MMQ (mmq-few.cu)
constexpr int HS_TILE          = 16;   // rows of a tile of the tensor-core screen and of the few-row MMQ
constexpr int HS_MMA_WARPS     = 8;    // warps of a block of the tensor-core screen
constexpr int HS_MMA_CB        = 8;    // blocks of 32 values a warp of the tensor-core screen stages at a time
constexpr int HS_FEW_WARPS     = 4;    // warps of a block of the exact pass of the few-row MMQ (MMQ_FEW_NWARPS)
constexpr int HS_FEW_UNIT      = 256;  // values of a unit of the few-row MMQ (QK_K)
constexpr int HS_FEW_STAGE     = 2;    // units of a ring stage of the few-row MMQ for Q8_0 and one column group

// the bytes of a row of the planes: the nibbles (16 per block), the extra bits (4 or 8 per block), the scales (2 per block)
static size_t hs_row_bytes(const int nb, const int bits) {
    const size_t b = (size_t) nb*(16 + (bits == 5 ? 4 : 8) + 2);
    return (b + 15) & ~(size_t) 15;
}

struct hs_head {
    int          device  = -1;
    const void * w       = nullptr;
    int64_t      n_embd  = 0;
    int64_t      n_vocab = 0;
    size_t       nb1     = 0;
    int          bits    = 0;
    uint8_t *    planes  = nullptr;
    size_t       row_bytes = 0;
    size_t       bytes   = 0;
    bool         ok      = false;  // false: no planes (memory, or refused); the upstream head runs
    int          nw[HS_MAX_COLS + 1] = {}; // per step width: the warps of the upstream mat-vec (1 to 8), HS_NW_FEW for the
                                           // few-row MMQ, 0 not checked yet, -1 refused
    int          fast[HS_MAX_COLS + 1] = {}; // per step width of 2 or more: 1 the screen pass takes at most HS_FAST_SHARE of the
                                             // time of the upstream head on this device, -1 it takes more, 0 not timed yet
    int          sk_state = 0;        // the sketch (localai_ext_head_sketch): 1 built and checked, -1 refused, 0 not asked
    int          sk_g     = 1;        // the Hadamard matrix of the sketch: H_K (1) or H12 (x) H_{K/12} (12)
    uint8_t *    sk       = nullptr;  // the mean row, the two bit planes and {A, E} of every row, in one allocation
    size_t       sk_bytes = 0;
};

// the parts of the sketch allocation of a head of K values and V rows
struct hsk_parts {
    float *    mean;
    uint32_t * b1;
    uint32_t * b0;
    float2 *   coef;
};

size_t hsk_plane_words(const int64_t K, const int64_t V) {
    return (size_t) ((V + 31)/32)*32*(size_t) (K/32);
}

size_t hsk_bytes(const int64_t K, const int64_t V) {
    const size_t mean = ((size_t) K*sizeof(float) + 255) & ~(size_t) 255;
    return mean + 2*hsk_plane_words(K, V)*sizeof(uint32_t) + (size_t) ((V + 31)/32)*32*sizeof(float2);
}

hsk_parts hsk_parts_of(uint8_t * base, const int64_t K, const int64_t V) {
    hsk_parts p;
    const size_t mean = ((size_t) K*sizeof(float) + 255) & ~(size_t) 255;
    p.mean = (float *) base;
    p.b1   = (uint32_t *) (base + mean);
    p.b0   = p.b1 + hsk_plane_words(K, V);
    p.coef = (float2 *) (p.b0 + hsk_plane_words(K, V));
    return p;
}

// the Hadamard shape of a width: 1 for a power of two, 12 for 12 times a power of two, 0 when the sketch does not take it
int hsk_shape(const int64_t K) {
    if (K % 128 != 0 || K > 4096) {
        return 0;
    }
    if ((K & (K - 1)) == 0) {
        return 1;
    }
    const int64_t n = K/12;
    return K % 12 == 0 && n >= 32 && (n & (n - 1)) == 0 ? 12 : 0;
}

std::mutex           hs_mutex;
std::vector<hs_head> hs_heads;

// the statistics of LLAMA_LOCALAI_EXT_HEAD_SCREEN_STATS and LLAMA_LOCALAI_EXT_HEAD_SCREEN_CHECK, in mapped host memory
struct hs_stats {
    unsigned long long calls;
    unsigned long long survivors;
    unsigned long long survivors_max;
    unsigned long long bad_values; // a value that is not minus infinity and has other bits than the upstream one
    unsigned long long bad_max;    // a column whose largest value is not the upstream largest value
    unsigned long long bad_ties;   // a row that ties with the upstream largest value and is not exact
};

hs_stats * hs_stats_host = nullptr;
hs_stats * hs_stats_dev  = nullptr;

int hs_env_flag(const char * name) {
    const char * v = std::getenv(name);
    return v != nullptr && *v != '\0' && std::atoi(v) != 0 ? 1 : 0;
}

bool hs_stats_on() {
    static const bool on = hs_env_flag("LLAMA_LOCALAI_EXT_HEAD_SCREEN_STATS") || hs_env_flag("LLAMA_LOCALAI_EXT_HEAD_SCREEN_CHECK");
    return on;
}

bool hs_check_on() {
    static const bool on = hs_env_flag("LLAMA_LOCALAI_EXT_HEAD_SCREEN_CHECK");
    return on;
}

void hs_stats_print() {
    if (hs_stats_host == nullptr) {
        return;
    }
    const hs_stats s = *hs_stats_host;
    fprintf(stderr, "localai-ext: head.screen: %llu steps, %.1f rows per step left by the screen (most %llu)",
        s.calls, s.calls ? (double) s.survivors/(double) s.calls : 0.0, s.survivors_max);
    if (hs_check_on()) {
        fprintf(stderr, "; check against the upstream head: %llu values, %llu largest values, %llu ties differ",
            s.bad_values, s.bad_max, s.bad_ties);
    }
    fprintf(stderr, "\n");
}

hs_stats * hs_stats_device() {
    static std::once_flag once;
    std::call_once(once, [] {
        void * p = nullptr;
        if (cudaHostAlloc(&p, sizeof(hs_stats), cudaHostAllocMapped) != cudaSuccess) {
            (void) cudaGetLastError();
            return;
        }
        memset(p, 0, sizeof(hs_stats));
        void * d = nullptr;
        if (cudaHostGetDevicePointer(&d, p, 0) != cudaSuccess) {
            (void) cudaGetLastError();
            return;
        }
        hs_stats_host = (hs_stats *) p;
        hs_stats_dev  = (hs_stats *) d;
        atexit(hs_stats_print);
    });
    return hs_stats_dev;
}

// ordered keys of floats: a larger float has a larger key
__device__ __forceinline__ unsigned hs_key(const float f) {
    const unsigned b = __float_as_uint(f);
    return (b >> 31) ? ~b : (b | 0x80000000u);
}

__device__ __forceinline__ float hs_unkey(const unsigned k) {
    return __uint_as_float((k >> 31) ? (k & 0x7fffffffu) : ~k);
}

#ifdef LOCALAI_EXT_CUDA
// ---- the planes

// one thread per block of 32 values: the high nibbles, the extra bits and the scale of the block
template <int BITS>
__global__ void hs_pack(const char * w, const size_t nb1, const int64_t n_rows, const int nb, uint8_t * planes, const size_t row_bytes) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n_rows*nb) {
        return;
    }
    const int64_t r = i / nb;
    const int     b = (int) (i % nb);
    const block_q8_0 * src = (const block_q8_0 *) (w + r*nb1) + b;
    uint8_t * row = planes + r*row_bytes;

    // int k of the nibbles holds the values 8k..8k+3 in its low nibbles and 8k+4..8k+7 in its high nibbles
    uint32_t nib[4];
#pragma unroll
    for (int k = 0; k < 4; k++) {
        uint32_t v = 0;
#pragma unroll
        for (int i4 = 0; i4 < 4; i4++) {
            const uint32_t lo = ((uint32_t) (src->qs[8*k + i4]     >> 4)) & 0xf;
            const uint32_t hi = ((uint32_t) (src->qs[8*k + 4 + i4] >> 4)) & 0xf;
            v |= (lo | (hi << 4)) << (8*i4);
        }
        nib[k] = v;
    }
    *(uint4 *) (row + (size_t) b*16) = make_uint4(nib[0], nib[1], nib[2], nib[3]);

    if constexpr (BITS == 5) {
        // bit i: bit 3 of value i
        uint32_t m = 0;
#pragma unroll
        for (int v = 0; v < 32; v++) {
            m |= (((uint32_t) src->qs[v] >> 3) & 1u) << v;
        }
        *(uint32_t *) (row + (size_t) nb*16 + (size_t) b*4) = m;
    } else {
        // two bits per value: value v at word v/16, bits 2 (v % 16)
        uint32_t m[2] = { 0, 0 };
#pragma unroll
        for (int v = 0; v < 32; v++) {
            m[v/16] |= (((uint32_t) src->qs[v] >> 2) & 3u) << (2*(v % 16));
        }
        *(uint2 *) (row + (size_t) nb*16 + (size_t) b*8) = make_uint2(m[0], m[1]);
    }
    const int extra = BITS == 5 ? 4 : 8;
    *(half *) (row + (size_t) nb*(16 + extra) + (size_t) b*2) = src->d;
}

// ---- the screen

// the signed nibbles of 4 values as 4 signed bytes
__device__ __forceinline__ int hs_snib(const uint32_t u) {
    return (int) __vsub4(u ^ 0x08080808u, 0x08080808u);
}

// values 4m..4m+3 of the extra plane as 4 bytes
template <int BITS>
__device__ __forceinline__ int hs_extra(const uint32_t * e, const int m) {
    if constexpr (BITS == 5) {
        const uint32_t t = (e[0] >> (4*m)) & 0xfu;
        return (int) ((t & 1u) | ((t & 2u) << 7) | ((t & 4u) << 14) | ((t & 8u) << 21));
    } else {
        const uint32_t t = (e[m/4] >> (8*(m % 4))) & 0xffu;
        return (int) ((t & 3u) | ((t & 0xcu) << 6) | ((t & 0x30u) << 12) | ((t & 0xc0u) << 18));
    }
}

// shared memory of the screen: per column and block the 8 ints of the q8_1 values, the scale, the sums of the positive and
// of the negative values
static size_t hs_screen_smem(const int ncols, const int nb) {
    return (size_t) ncols*nb*(8*sizeof(int) + sizeof(float) + 2*sizeof(int));
}

template <int BITS, int NC>
__global__ void __launch_bounds__(HS_SCREEN_WARPS*WARP_SIZE)
hs_screen(const uint8_t * planes, const size_t row_bytes, const block_q8_1 * y, const int stride_col_y, const int nb,
        const int64_t n_rows, float * up_out, float * lo_out, unsigned * thr) {
    extern __shared__ int hs_smem[];
    int   * xs = hs_smem;                          // [NC][nb][8]
    float * dx = (float *) (xs + NC*nb*8);          // [NC][nb]
    int   * ps = (int *) (dx + NC*nb);              // [NC][nb]
    int   * ns = ps + NC*nb;                        // [NC][nb]
    __shared__ float best[HS_SCREEN_WARPS][NC];

    const int tid = threadIdx.y*WARP_SIZE + threadIdx.x;
    for (int t = tid; t < NC*nb; t += HS_SCREEN_WARPS*WARP_SIZE) {
        const int j = t / nb, b = t % nb;
        const block_q8_1 * blk = y + (int64_t) j*stride_col_y + b;
        int p = 0, n = 0;
#pragma unroll
        for (int k = 0; k < 8; k++) {
            const int v = get_int_b4(blk->qs, k);
            xs[(j*nb + b)*8 + k] = v;
#pragma unroll
            for (int q = 0; q < 4; q++) {
                const int a = (int8_t) (v >> (8*q));
                p += a > 0 ? a : 0;
                n += a < 0 ? a : 0;
            }
        }
        dx[j*nb + b] = __low2float(blk->ds);
        ps[j*nb + b] = p;
        ns[j*nb + b] = n;
    }
    __syncthreads();

    constexpr int extra   = BITS == 5 ? 4 : 8;
    constexpr int scale_h = BITS == 5 ? 8 : 4; // 2^s
    constexpr int mlow    = scale_h - 1;       // the largest l

    float lane_best[NC];
#pragma unroll
    for (int j = 0; j < NC; j++) {
        lane_best[j] = -INFINITY;
    }

    const int64_t warp  = (int64_t) blockIdx.x*HS_SCREEN_WARPS + threadIdx.y;
    const int64_t warps = (int64_t) gridDim.x*HS_SCREEN_WARPS;
    for (int64_t r = warp; r < n_rows; r += warps) {
        const uint8_t * row = planes + r*row_bytes;
        float u[NC], l[NC], g[NC];
#pragma unroll
        for (int j = 0; j < NC; j++) {
            u[j] = 0.0f; l[j] = 0.0f; g[j] = 0.0f;
        }
        for (int b = threadIdx.x; b < nb; b += WARP_SIZE) {
            const uint4 nv = __ldg((const uint4 *) (row + (size_t) b*16));
            uint32_t e[2];
            if constexpr (BITS == 5) {
                e[0] = __ldg((const uint32_t *) (row + (size_t) nb*16 + (size_t) b*4));
                e[1] = 0;
            } else {
                const uint2 ev = __ldg((const uint2 *) (row + (size_t) nb*16 + (size_t) b*8));
                e[0] = ev.x; e[1] = ev.y;
            }
            const float dw = __half2float(__ldg((const half *) (row + (size_t) nb*(16 + extra) + (size_t) b*2)));
            const uint32_t nw4[4] = { nv.x, nv.y, nv.z, nv.w };
            int lo4[4], hi4[4], ex[8];
#pragma unroll
            for (int k = 0; k < 4; k++) {
                lo4[k] = hs_snib(nw4[k] & 0x0f0f0f0fu);
                hi4[k] = hs_snib((nw4[k] >> 4) & 0x0f0f0f0fu);
            }
#pragma unroll
            for (int m = 0; m < 8; m++) {
                ex[m] = hs_extra<BITS>(e, m);
            }
#pragma unroll
            for (int j = 0; j < NC; j++) {
                const int * xb = xs + (j*nb + b)*8;
                int s4 = 0, se = 0;
#pragma unroll
                for (int k = 0; k < 4; k++) {
                    s4 = ggml_cuda_dp4a(lo4[k], xb[2*k],     s4);
                    s4 = ggml_cuda_dp4a(hi4[k], xb[2*k + 1], s4);
                }
#pragma unroll
                for (int m = 0; m < 8; m++) {
                    se = ggml_cuda_dp4a(ex[m], xb[m], se);
                }
                const int   sh  = (BITS == 5 ? 2 : 4)*s4 + se; // the sum of the screen values times the activations
                const int   P   = ps[j*nb + b], N = ns[j*nb + b];
                const float cc  = dw*dx[j*nb + b];
                const float vhi = cc*(float) (scale_h*sh + mlow*P);
                const float vlo = cc*(float) (scale_h*sh + mlow*N);
                u[j] += fmaxf(vhi, vlo);
                l[j] += fminf(vhi, vlo);
                g[j] += fabsf(cc)*(float) (P - N);
            }
        }
#pragma unroll
        for (int j = 0; j < NC; j++) {
            u[j] = warp_reduce_sum<WARP_SIZE>(u[j]);
            l[j] = warp_reduce_sum<WARP_SIZE>(l[j]);
            g[j] = warp_reduce_sum<WARP_SIZE>(g[j]);
            const float mg = HS_MARGIN*g[j];
            if (threadIdx.x == 0) {
                up_out[(int64_t) j*n_rows + r] = u[j] + mg;
                if (lo_out != nullptr) {
                    lo_out[(int64_t) j*n_rows + r] = l[j] - mg;
                }
            }
            lane_best[j] = fmaxf(lane_best[j], l[j] - mg);
        }
    }
    if (threadIdx.x == 0) {
#pragma unroll
        for (int j = 0; j < NC; j++) {
            best[threadIdx.y][j] = lane_best[j];
        }
    }
    __syncthreads();
    if (tid < NC) {
        float m = -INFINITY;
#pragma unroll
        for (int w = 0; w < HS_SCREEN_WARPS; w++) {
            m = fmaxf(m, best[w][tid]);
        }
        atomicMax(thr + tid, hs_key(m));
    }
}

#endif // LOCALAI_EXT_CUDA: the 5-bit planes, the screens and the few-row exact pass are not built for HIP

// every value becomes minus infinity; a row whose upper bound reaches the threshold of a column goes to the list, and its
// tile of 16 rows to the tile list (tiles may be null)
__global__ void hs_mark(float * dst, const unsigned * thr, const int ncols, const int64_t n_rows, int * list, int * count,
        int * tiles, int * tcount) {
    float t[HS_MAX_COLS];
    for (int j = 0; j < ncols; j++) {
        t[j] = hs_unkey(thr[j]);
    }
    const int64_t stride = (int64_t) gridDim.x*blockDim.x;
    // whole warps go round the loop together, for the ballot
    const int64_t n_pad = (n_rows + WARP_SIZE - 1)/WARP_SIZE*WARP_SIZE;
    for (int64_t r = (int64_t) blockIdx.x*blockDim.x + threadIdx.x; r < n_pad; r += stride) {
        bool keep = false;
        if (r < n_rows) {
            for (int j = 0; j < ncols; j++) {
                float & v = dst[(int64_t) j*n_rows + r];
                keep = keep || !(v < t[j]); // a NaN bound keeps the row
                v = -INFINITY;
            }
        }
        const unsigned mask = (unsigned) ggml_cuda_ballot(keep);
        if (mask == 0) {
            continue;
        }
        const int lane = threadIdx.x % WARP_SIZE;
        // the warp holds 32 rows from a multiple of 32: two tiles
        if (tiles != nullptr && (lane == 0 || lane == HS_TILE) && ((mask >> lane) & 0xffffu) != 0) {
            tiles[atomicAdd(tcount, 1)] = (int) ((r - lane)/HS_TILE + lane/HS_TILE);
        }
        int base = 0;
        if (lane == __ffs(mask) - 1) {
            base = atomicAdd(count, __popc(mask));
        }
        base = ggml_cuda_shfl(base, __ffs(mask) - 1, WARP_SIZE);
        if (keep) {
            list[base + __popc(mask & ((1u << lane) - 1u))] = (int) r;
        }
    }
}

#ifdef LOCALAI_EXT_CUDA
// The tiles of 16 rows whose largest upper bound is not below the threshold of some column (the tensor-core screen): the
// tile list (few-row exact pass) and the list of their rows (mat-vec exact pass). Every row of a kept tile gets its exact
// value; a row that can hold the largest value of a column is in a kept tile.
__global__ void hs_mark_tiles(const float * tile_up, const unsigned * thr, const int ncols, const int64_t n_tiles,
        const int64_t n_rows, int * list, int * count, int * tiles, int * tcount) {
    float t[HS_MAX_COLS];
#pragma unroll
    for (int j = 0; j < HS_MAX_COLS; j++) {
        t[j] = j < ncols ? hs_unkey(thr[j]) : INFINITY;
    }
    for (int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x; i < n_tiles; i += (int64_t) gridDim.x*blockDim.x) {
        bool keep = false;
#pragma unroll
        for (int j = 0; j < HS_MAX_COLS; j++) {
            keep = keep || (j < ncols && !(tile_up[(int64_t) j*n_tiles + i] < t[j]));
        }
        if (!keep) {
            continue;
        }
        tiles[atomicAdd(tcount, 1)] = (int) i;
        const int64_t r0 = i*HS_TILE;
        const int     n  = (int) (n_rows - r0 < HS_TILE ? n_rows - r0 : HS_TILE);
        const int     base = atomicAdd(count, n);
        for (int k = 0; k < n; k++) {
            list[base + k] = (int) (r0 + k);
        }
    }
}

#endif // LOCALAI_EXT_CUDA: the 5-bit planes, the screens and the few-row exact pass are not built for HIP

// ---- the exact pass: the rows of the list (or every row) with the code of mul_mat_vec_q<GGML_TYPE_Q8_0, NC> (mmvq.cu)
// for one row per block of NW warps

template <int NW, int NC>
__global__ void __launch_bounds__(NW*WARP_SIZE)
hs_exact(const void * vx, const int64_t stride_row_x, const block_q8_1 * y, const int stride_col_y, const int blocks_per_row_x,
        const int * list, const int * count, const int64_t n_rows, float * dst) {
    constexpr int qk  = QK8_0;
    constexpr int qi  = QI8_0;
    constexpr int vdr = VDR_Q8_0_Q8_1_MMVQ;
    constexpr int blocks_per_iter = vdr*NW*WARP_SIZE/qi;
    __shared__ float tmp_shared[NW > 1 ? NW - 1 : 1][NC][WARP_SIZE];

    const int     tid = WARP_SIZE*threadIdx.y + threadIdx.x;
    const int64_t n   = list != nullptr ? (int64_t) *count : n_rows;
    for (int64_t it = blockIdx.x; it < n; it += gridDim.x) {
        const int64_t row = list != nullptr ? (int64_t) list[it] : it;
        float tmp[NC] = { 0.0f };
        const int64_t kbx_offset = row*stride_row_x;
        for (int kbx = tid / (qi/vdr); kbx < blocks_per_row_x; kbx += blocks_per_iter) {
            const int kby = kbx * (qk/QK8_1);
            const int kqs = vdr * (tid % (qi/vdr));
#pragma unroll
            for (int j = 0; j < NC; ++j) {
                tmp[j] += vec_dot_q8_0_q8_1(vx, &y[j*stride_col_y + kby], (int) (kbx_offset + kbx), kqs);
            }
        }
        if (threadIdx.y > 0) {
#pragma unroll
            for (int j = 0; j < NC; ++j) {
                tmp_shared[threadIdx.y - 1][j][threadIdx.x] = tmp[j];
            }
        }
        __syncthreads();
        if (threadIdx.y == 0) {
#pragma unroll
            for (int j = 0; j < NC; ++j) {
#pragma unroll
                for (int l = 0; l < NW - 1; ++l) {
                    tmp[j] += tmp_shared[l][j][threadIdx.x];
                }
                tmp[j] = warp_reduce_sum<WARP_SIZE, true>(tmp[j]);
                if (threadIdx.x == 0) {
                    dst[(int64_t) j*n_rows + row] = tmp[j];
                }
            }
        }
        __syncthreads();
    }
}

#ifdef LOCALAI_EXT_CUDA
// ---- 2 to 8 columns: the screen on int8 tensor cores, and the exact pass of the few-row MMQ
//
// The screen of hs_screen does the dot products of each column one after the other, so its time grows with the columns.
// hs_screen_mma takes a tile of 16 rows of the planes per warp and does the dot products of all 8 columns at once with
// one int8 MMA (m16n8k32) per block of 32 values: the A fragments are the screen values h (q >> s, 5 or 6 bits, as int8)
// of the 16 rows, the B fragments the q8_1 values of the 8 columns, the result the exact integer sum of h*a of each row,
// column and block. The bounds are those of hs_screen, written as a centre and a radius:
//   sum q*a = S*sum h*a + sum l*a,  S = 2^s,  sum l*a in [(S - 1)*N, (S - 1)*P]
//   centre  = S*sum h*a + (S - 1)/2*(P + N),  radius = (S - 1)/2*(P - N)
// times d_w*d_x per block, summed over the blocks, and the margin of hs_screen on the sum of the radii.

// the B fragments of one block of 32 values for lane (g, t): the values [4t, 4t + 4) and [16 + 4t, 16 + 4t + 4) of column g
enum hs_yfmt { HS_Y_MMVQ = 0, HS_Y_FEW = 1 };

// per block of 32 values and column: the scale of the activations, P + N and P - N
struct hs_ycol {
    float d;
    int   pn;
    int   dn;
};

// smem of hs_screen_mma: the B fragments of every block and lane, the column data of every block and column, then the
// staging areas of the warps (hs_stage)
static size_t hs_mma_smem(const int nb, const int bits) {
    const size_t stage = (size_t) HS_TILE*((HS_MMA_CB*16 + 16) + (HS_MMA_CB*(bits == 5 ? 4 : 8) + 16) + HS_MMA_CB*2);
    return (size_t) nb*WARP_SIZE*sizeof(int2) + (size_t) nb*HS_MAX_COLS*sizeof(hs_ycol) + HS_MMA_WARPS*stage;
}

// D = A*B for int8 A [16 x 32] (row) and B [32 x 8] (col), the fragment layout of mma.m16n8k32: a[0] row g, a[1] row
// g + 8 (values [4t, 4t + 4)), a[2] row g, a[3] row g + 8 (values [16 + 4t, ...)); c[0], c[1] row g, columns 2t and 2t + 1;
// c[2], c[3] row g + 8. The same instruction as the int8 MMA of mma.cuh: the sums are exact integers.
__device__ __forceinline__ void hs_mma_s8(int (&c)[4], const int (&a)[4], const int2 b) {
#if defined(AMPERE_MMA_AVAILABLE)
    c[0] = 0; c[1] = 0; c[2] = 0; c[3] = 0;
    asm("mma.sync.aligned.m16n8k32.row.col.s32.s8.s8.s32 {%0, %1, %2, %3}, {%4, %5, %6, %7}, {%8, %9}, {%0, %1, %2, %3};"
        : "+r"(c[0]), "+r"(c[1]), "+r"(c[2]), "+r"(c[3])
        : "r"(a[0]), "r"(a[1]), "r"(a[2]), "r"(a[3]), "r"(b.x), "r"(b.y));
#else
    GGML_UNUSED(a); GGML_UNUSED(b);
    c[0] = 0; c[1] = 0; c[2] = 0; c[3] = 0;
    NO_DEVICE_CODE;
#endif
}

// the int of 4 q8_1 values of block b (32 values) of column j, ints k = 0..7: from the image of the mat-vec (block_q8_1 per
// column, stride_col_y blocks apart) or of the few-row MMQ (quantize.cuh: per unit of 256 values qs int4[4][32], [p][lane]
// the B fragments of blocks 2p and 2p + 1 of lane (g, t), then ds int4[4][4], [t][p] the scales of columns 2t, 2t + 1)
template <int YF>
__device__ __forceinline__ int hs_y_int(const void * y, const int stride_col_y, const int j, const int b, const int k) {
    if constexpr (YF == HS_Y_MMVQ) {
        return get_int_b4(((const block_q8_1 *) y)[(int64_t) j*stride_col_y + b].qs, k);
    } else {
        const int4 * yu = (const int4 *) y + (int64_t) (b/8)*MMQ_FEW_Q8_1_INT4;
        const int s = b % 8;
        const int lane = 4*j + (k % 4);
        const int4 q = yu[(s/2)*WARP_SIZE + lane];
        const int c = 2*(s % 2) + k/4; // int2 of block s: (x, y) for even s, (z, w) for odd s; k/4 = the second half
        return c == 0 ? q.x : c == 1 ? q.y : c == 2 ? q.z : q.w;
    }
}

template <int YF>
__device__ __forceinline__ float hs_y_d(const void * y, const int stride_col_y, const int j, const int b) {
    if constexpr (YF == HS_Y_MMVQ) {
        return __low2float(((const block_q8_1 *) y)[(int64_t) j*stride_col_y + b].ds);
    } else {
        const int4 * yu = (const int4 *) y + (int64_t) (b/8)*MMQ_FEW_Q8_1_INT4;
        const int s = b % 8;
        const float * d = (const float *) &yu[4*WARP_SIZE + 4*(j/2) + s/2];
        return d[2*(s % 2) + j % 2];
    }
}

// the staging area of one warp of hs_screen_mma for HS_MMA_CB blocks of its 16 rows: the nibbles, the extra bits and the
// scales of each row, each row padded so that the 8 rows a fragment load reads fall into different banks
template <int BITS> struct hs_stage {
    static constexpr int ext   = BITS == 5 ? 4 : 8;                 // bytes of extra bits per block
    static constexpr int nib_s = HS_MMA_CB*16 + 16;                 // row stride of the nibbles
    static constexpr int ext_s = HS_MMA_CB*ext + 16;                // row stride of the extra bits
    static constexpr int sc_s  = HS_MMA_CB*2;                       // row stride of the scales
    static constexpr int nib_o = 0;
    static constexpr int ext_o = HS_TILE*nib_s;
    static constexpr int sc_o  = ext_o + HS_TILE*ext_s;
    static constexpr int bytes = sc_o + HS_TILE*sc_s;
    static constexpr int n_nib = HS_TILE*HS_MMA_CB*16/16/WARP_SIZE; // uint4 loads per lane
    static constexpr int n_ext = HS_TILE*HS_MMA_CB*ext/16/WARP_SIZE;
    static constexpr int n_ld  = n_nib + n_ext + 1;                 // and one for the scales (lanes 0 to 15)
};

template <int BITS, int NC, int YF>
__global__ void __launch_bounds__(HS_MMA_WARPS*WARP_SIZE)
hs_screen_mma(const uint8_t * planes, const size_t row_bytes, const void * y, const int stride_col_y, const int nb,
        const int64_t n_rows, float * up_out, float * lo_out, float * tile_up, unsigned * thr) {
    using st = hs_stage<BITS>;
    extern __shared__ int hs_smem[];
    int2    * bf = (int2 *) hs_smem;                     // [nb][32]
    hs_ycol * yc = (hs_ycol *) (bf + nb*WARP_SIZE);      // [nb][8]
    uint8_t * sw = (uint8_t *) (yc + nb*HS_MAX_COLS) + threadIdx.y*st::bytes; // the staging area of this warp
    __shared__ float best[HS_MMA_WARPS][HS_MAX_COLS];

    const int tid  = threadIdx.y*WARP_SIZE + threadIdx.x;
    const int lane = threadIdx.x;
    const int g    = lane / 4;
    const int t    = lane % 4;

    // the activations of every block, once per CUDA block
    for (int e = tid; e < nb*WARP_SIZE; e += HS_MMA_WARPS*WARP_SIZE) {
        const int b = e / WARP_SIZE, l = e % WARP_SIZE, gl = l / 4, tl = l % 4;
        int2 v = make_int2(0, 0);
        if (gl < NC) {
            v.x = hs_y_int<YF>(y, stride_col_y, gl, b, tl);
            v.y = hs_y_int<YF>(y, stride_col_y, gl, b, tl + 4);
        }
        bf[e] = v;
    }
    for (int e = tid; e < nb*HS_MAX_COLS; e += HS_MMA_WARPS*WARP_SIZE) {
        const int b = e / HS_MAX_COLS, j = e % HS_MAX_COLS;
        hs_ycol c = { 0.0f, 0, 0 };
        if (j < NC) {
            int p = 0, n = 0;
#pragma unroll
            for (int k = 0; k < 8; k++) {
                const int v = hs_y_int<YF>(y, stride_col_y, j, b, k);
#pragma unroll
                for (int q = 0; q < 4; q++) {
                    const int a = (int8_t) (v >> (8*q));
                    p += a > 0 ? a : 0;
                    n += a < 0 ? a : 0;
                }
            }
            c.d  = hs_y_d<YF>(y, stride_col_y, j, b);
            c.pn = p + n;
            c.dn = p - n;
        }
        yc[e] = c;
    }
    __syncthreads();

    constexpr int   S      = BITS == 5 ? 8 : 4;    // 2^s
    constexpr float radius = 0.5f*(float) (S - 1);

    float lane_best[2] = { -INFINITY, -INFINITY }; // columns 2t and 2t + 1

    const int64_t n_tiles  = (n_rows + HS_TILE - 1)/HS_TILE;
    const int     n_chunks = nb/HS_MMA_CB;
    const int     wo       = 4*(t/2);              // the nibble word of the values [4t, 4t + 4); + 8 for [16 + 4t, ...)
    const int     sh       = 4*(t % 2);            // its low or high nibbles

    // the coalesced loads of one chunk: lane l takes the 16-byte pieces l, l + 32, ... of the nibbles, then of the
    // extra bits, then (lanes 0 to 15) the scales of row l
    auto src_of = [&](const int64_t tile, const int c, const int k, int & dst) -> const uint4 * {
        const int b0 = c*HS_MMA_CB;
        int row, off;
        if (k < st::n_nib) {
            const int i = lane + WARP_SIZE*k, per = HS_MMA_CB;          // pieces per row
            row = i / per; off = b0*16 + (i % per)*16; dst = st::nib_o + row*st::nib_s + (i % per)*16;
        } else if (k < st::n_nib + st::n_ext) {
            const int i = lane + WARP_SIZE*(k - st::n_nib), per = HS_MMA_CB*st::ext/16;
            row = i / per; off = nb*16 + b0*st::ext + (i % per)*16; dst = st::ext_o + row*st::ext_s + (i % per)*16;
        } else {
            row = lane % HS_TILE; off = nb*(16 + st::ext) + b0*2; dst = st::sc_o + row*st::sc_s;
        }
        int64_t r = tile*HS_TILE + row;
        r = r < n_rows ? r : n_rows - 1;
        return (const uint4 *) (planes + r*row_bytes + off);
    };

    for (int64_t tile = (int64_t) blockIdx.x*HS_MMA_WARPS + threadIdx.y; tile < n_tiles; tile += (int64_t) gridDim.x*HS_MMA_WARPS) {
        float cs[4] = { 0.0f, 0.0f, 0.0f, 0.0f }; // twice the centres
        float gs[4] = { 0.0f, 0.0f, 0.0f, 0.0f }; // the sums of |d_w d_x| (P - N)

        uint4 reg[st::n_ld];
        int   dst[st::n_ld];
#pragma unroll
        for (int k = 0; k < st::n_ld; k++) {
            const uint4 * src = src_of(tile, 0, k, dst[k]);
            reg[k] = (k < st::n_ld - 1 || lane < HS_TILE) ? __ldg(src) : make_uint4(0, 0, 0, 0);
        }
        for (int c = 0; c < n_chunks; c++) {
            __syncwarp();
#pragma unroll
            for (int k = 0; k < st::n_ld; k++) {
                if (k < st::n_ld - 1 || lane < HS_TILE) {
                    *(uint4 *) (sw + dst[k]) = reg[k];
                }
            }
            __syncwarp();
            if (c + 1 < n_chunks) {
#pragma unroll
                for (int k = 0; k < st::n_ld; k++) {
                    const uint4 * src = src_of(tile, c + 1, k, dst[k]);
                    reg[k] = (k < st::n_ld - 1 || lane < HS_TILE) ? __ldg(src) : make_uint4(0, 0, 0, 0);
                }
            }
#pragma unroll
            for (int bb = 0; bb < HS_MMA_CB; bb++) {
                const int b = c*HS_MMA_CB + bb;
                const uint8_t * n0 = sw + st::nib_o + g*st::nib_s + bb*16 + wo;
                const uint8_t * n1 = n0 + 8*st::nib_s;
                const uint32_t n0l = *(const uint32_t *) n0, n0h = *(const uint32_t *) (n0 + 8);
                const uint32_t n1l = *(const uint32_t *) n1, n1h = *(const uint32_t *) (n1 + 8);
                uint32_t e0[2], e1[2];
                const uint8_t * x0 = sw + st::ext_o + g*st::ext_s + bb*st::ext;
                const uint8_t * x1 = x0 + 8*st::ext_s;
                if constexpr (BITS == 5) {
                    e0[0] = *(const uint32_t *) x0; e0[1] = 0;
                    e1[0] = *(const uint32_t *) x1; e1[1] = 0;
                } else {
                    const uint2 v0 = *(const uint2 *) x0, v1 = *(const uint2 *) x1;
                    e0[0] = v0.x; e0[1] = v0.y; e1[0] = v1.x; e1[1] = v1.y;
                }
                const float dw0 = __half2float(*(const half *) (sw + st::sc_o + g*st::sc_s + bb*2));
                const float dw1 = __half2float(*(const half *) (sw + st::sc_o + (g + 8)*st::sc_s + bb*2));

                // h = (S/16)*n + e for 4 values a byte: n the signed high nibble, e the extra bits
                auto hval = [&](const uint32_t nw, const uint32_t * e, const int m) {
                    const int n  = hs_snib((nw >> sh) & 0x0f0f0f0fu);
                    const int n2 = __vadd4(n, n);
                    return (int) (BITS == 5 ? __vadd4(n2, hs_extra<BITS>(e, m)) : __vadd4(__vadd4(n2, n2), hs_extra<BITS>(e, m)));
                };
                const int a[4] = { hval(n0l, e0, t), hval(n1l, e1, t), hval(n0h, e0, 4 + t), hval(n1h, e1, 4 + t) };
                int cc[4];
                hs_mma_s8(cc, a, bf[b*WARP_SIZE + lane]);

#pragma unroll
                for (int q = 0; q < 4; q++) {
                    const int j = 2*t + (q % 2);
                    if (j < NC) {
                        const hs_ycol yj = yc[b*HS_MAX_COLS + j];
                        const float   ad = (q < 2 ? dw0 : dw1)*yj.d;
                        cs[q] += ad*(float) (2*S*cc[q] + (S - 1)*yj.pn);
                        gs[q] += fabsf(ad)*(float) yj.dn;
                    }
                }
            }
        }
        const int64_t r0 = tile*HS_TILE + g;
        float tile_u[2] = { -INFINITY, -INFINITY }; // the largest upper bound of the 16 rows, columns 2t and 2t + 1
#pragma unroll
        for (int q = 0; q < 4; q++) {
            const int     j = 2*t + (q % 2);
            const int64_t r = q < 2 ? r0 : r0 + 8;
            if (j < NC) {
                const float rad = (radius + HS_MARGIN)*gs[q];
                const float u   = 0.5f*cs[q] + rad;
                const float l   = 0.5f*cs[q] - rad;
                if (r < n_rows) {
                    if (tile_up != nullptr) {
                        // a step: the value of a row is minus infinity unless the exact pass writes it
                        up_out[(int64_t) j*n_rows + r] = -INFINITY;
                        tile_u[q % 2] = fmaxf(tile_u[q % 2], u == u ? u : INFINITY); // a NaN bound keeps the tile
                    } else {
                        up_out[(int64_t) j*n_rows + r] = u;
                    }
                    if (lo_out != nullptr) {
                        lo_out[(int64_t) j*n_rows + r] = l;
                    }
                    lane_best[q % 2] = fmaxf(lane_best[q % 2], l);
                }
            }
        }
        if (tile_up != nullptr) {
            // over the 8 lanes of a column pair (same t)
#pragma unroll
            for (int q = 0; q < 2; q++) {
#pragma unroll
                for (int o = 4; o < WARP_SIZE; o *= 2) {
                    tile_u[q] = fmaxf(tile_u[q], ggml_cuda_shfl_xor(tile_u[q], o, WARP_SIZE));
                }
                if (g == 0 && 2*t + q < NC) {
                    tile_up[(int64_t) (2*t + q)*n_tiles + tile] = tile_u[q];
                }
            }
        }
    }
    // the largest lower bound of each column: over the 8 lanes of a column pair (same t), then over the warps
#pragma unroll
    for (int q = 0; q < 2; q++) {
#pragma unroll
        for (int o = 4; o < WARP_SIZE; o *= 2) {
            lane_best[q] = fmaxf(lane_best[q], ggml_cuda_shfl_xor(lane_best[q], o, WARP_SIZE));
        }
    }
    if (g == 0) {
        best[threadIdx.y][2*t]     = lane_best[0];
        best[threadIdx.y][2*t + 1] = lane_best[1];
    }
    __syncthreads();
    if (tid < NC) {
        float m = -INFINITY;
#pragma unroll
        for (int w = 0; w < HS_MMA_WARPS; w++) {
            m = fmaxf(m, best[w][tid]);
        }
        atomicMax(thr + tid, hs_key(m));
    }
}

// ---- the exact pass of a width whose upstream head is the few-row MMQ: the tiles of 16 rows of the list (or every tile)
// with the code of mul_mat_q_few<GGML_TYPE_Q8_0, ncg = 1, nmt = 1> (mmq-few.cu): 4 warps split K in units of 256 values,
// 2 units a stage (warp w: units 2w, 2w + 1, then 8 more), the same MMA, the same scaled sums
// (mmq_few_vec_dot_q8_0_iq4_nl, mmq_few_mma_add) in the same order, the same sum over the warps (warp 0 adds 1, 2, 3).
// Each row of a tile in the list gets its exact value, kept or not. The load check compares the bits with the upstream
// kernel over every row of the head before a width takes this pass.

template <int NC>
__global__ void __launch_bounds__(HS_FEW_WARPS*WARP_SIZE)
hs_exact_few(const char * x, const int64_t stride_row_x, const int4 * y, const int nunits, const int * tiles, const int * tcount,
        const int64_t n_rows, float * dst) {
#if defined(AMPERE_MMA_AVAILABLE)
    __shared__ float buf[HS_FEW_WARPS - 1][4][WARP_SIZE];
    const int lane = threadIdx.x;
    const int g    = lane / 4;
    const int t    = lane % 4;
    const int64_t n_tiles = (n_rows + HS_TILE - 1)/HS_TILE;
    const int64_t n = tiles != nullptr ? (int64_t) *tcount : n_tiles;
    for (int64_t it = blockIdx.x; it < n; it += gridDim.x) {
        const int64_t tile = tiles != nullptr ? (int64_t) tiles[it] : it;
        const int64_t row0 = tile*HS_TILE;
        const int64_t i0 = row0 + g < n_rows ? row0 + g : n_rows - 1;
        const int64_t i1 = row0 + g + 8 < n_rows ? row0 + g + 8 : n_rows - 1;
        const char * xr0 = x + i0*stride_row_x;
        const char * xr1 = x + i1*stride_row_x;
        float sum[4] = { 0.0f, 0.0f, 0.0f, 0.0f };
        for (int iu0 = HS_FEW_STAGE*threadIdx.y; iu0 < nunits; iu0 += HS_FEW_STAGE*HS_FEW_WARPS) {
#pragma unroll
            for (int k = 0; k < HS_FEW_STAGE; k++) {
                const int iu = iu0 + k;
                // mmq_few_load_y: the B fragments and the scales of the unit
                const int4 * yu = y + (int64_t) iu*MMQ_FEW_Q8_1_INT4;
                int4 qs[4], ds[4];
#pragma unroll
                for (int j = 0; j < 4; j++) {
                    qs[j] = yu[j*WARP_SIZE + lane];
                }
#pragma unroll
                for (int j = 0; j < 4; j++) {
                    ds[j] = yu[4*WARP_SIZE + 4*t + j];
                }
#pragma unroll
                for (int s = 0; s < 8; s++) {
                    const block_q8_0 * b0 = (const block_q8_0 *) (xr0 + (int64_t) iu*(HS_FEW_UNIT/QK8_0)*sizeof(block_q8_0)) + s;
                    const block_q8_0 * b1 = (const block_q8_0 *) (xr1 + (int64_t) iu*(HS_FEW_UNIT/QK8_0)*sizeof(block_q8_0)) + s;
                    const int lo[2] = { get_int_b2(b0->qs, t),      get_int_b2(b1->qs, t) };
                    const int hi[2] = { get_int_b2(b0->qs + 16, t), get_int_b2(b1->qs + 16, t) };
                    const float ls[2] = { __half2float(b0->d), __half2float(b1->d) };
                    const int4 q = qs[s/2];
                    const int2 bb = s % 2 == 0 ? make_int2(q.x, q.y) : make_int2(q.z, q.w);
                    const int a[4] = { lo[0], lo[1], hi[0], hi[1] };
                    int C[4];
                    hs_mma_s8(C, a, bb);
                    const float * dp = (const float *) &ds[s/2];
                    const float2 d = make_float2(dp[2*(s % 2) + 0], dp[2*(s % 2) + 1]);
                    sum[0] += d.x * float(C[0]*ls[0]);
                    sum[1] += d.y * float(C[1]*ls[0]);
                    sum[2] += d.x * float(C[2]*ls[1]);
                    sum[3] += d.y * float(C[3]*ls[1]);
                }
            }
        }
        // the sum over the warps, as one flat array (mul_mat_q_few with ksplit)
        __syncthreads();
        if (threadIdx.y > 0) {
#pragma unroll
            for (int i = 0; i < 4; i++) {
                buf[threadIdx.y - 1][i][lane] = sum[i];
            }
        }
        __syncthreads();
        if (threadIdx.y == 0) {
#pragma unroll
            for (int w = 0; w < HS_FEW_WARPS - 1; w++) {
#pragma unroll
                for (int i = 0; i < 4; i++) {
                    sum[i] += buf[w][i][lane];
                }
            }
#pragma unroll
            for (int l = 0; l < 4; l++) {
                const int64_t i = row0 + g + 8*(l/2);
                const int     j = 2*t + l % 2;
                if (i < n_rows && j < NC) {
                    dst[(int64_t) j*n_rows + i] = sum[l];
                }
            }
        }
    }
#else
    GGML_UNUSED_VARS(x, stride_row_x, y, nunits, tiles, tcount, n_rows, dst);
    NO_DEVICE_CODE;
#endif
}

#endif // LOCALAI_EXT_CUDA: the 5-bit planes, the screens and the few-row exact pass are not built for HIP

// ---- the check: the values of the node against the upstream ones

__global__ void hs_cmp_bits(const float * a, const float * b, const int64_t n, unsigned long long * bad) {
    int local = 0;
    for (int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x; i < n; i += (int64_t) gridDim.x*blockDim.x) {
        local += __float_as_uint(a[i]) != __float_as_uint(b[i]);
    }
    if (local) {
        atomicAdd(bad, (unsigned long long) local);
    }
}

__global__ void hs_cmp_bounds(const float * ref, const float * up, const float * lo, const int64_t n, unsigned long long * bad) {
    int local = 0;
    for (int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x; i < n; i += (int64_t) gridDim.x*blockDim.x) {
        local += !(lo[i] <= ref[i] && ref[i] <= up[i]);
    }
    if (local) {
        atomicAdd(bad, (unsigned long long) local);
    }
}

// the largest value of each column of a and of b (keys)
__global__ void hs_col_max(const float * a, const float * b, const int64_t n_rows, unsigned * keys) {
    const int j = blockIdx.y;
    unsigned ka = 0, kb = 0;
    for (int64_t r = (int64_t) blockIdx.x*blockDim.x + threadIdx.x; r < n_rows; r += (int64_t) gridDim.x*blockDim.x) {
        ka = max(ka, hs_key(a[(int64_t) j*n_rows + r]));
        kb = max(kb, hs_key(b[(int64_t) j*n_rows + r]));
    }
    atomicMax(keys + 2*j, ka);
    atomicMax(keys + 2*j + 1, kb);
}

// dst against ref: a value that is not minus infinity with other bits, a row that ties with the largest ref value and
// is not exact, a column whose largest value differs
__global__ void hs_check_step(const float * dst, const float * ref, const int64_t n_rows, const unsigned * keys, hs_stats * st) {
    const int j = blockIdx.y;
    const unsigned kmax = keys[2*j + 1];
    int bad_v = 0, bad_t = 0;
    for (int64_t r = (int64_t) blockIdx.x*blockDim.x + threadIdx.x; r < n_rows; r += (int64_t) gridDim.x*blockDim.x) {
        const float d = dst[(int64_t) j*n_rows + r], f = ref[(int64_t) j*n_rows + r];
        const bool exact = __float_as_uint(d) == __float_as_uint(f);
        bad_v += d != -INFINITY && !exact;
        bad_t += hs_key(f) == kmax && !exact;
    }
    if (bad_v) {
        atomicAdd(&st->bad_values, (unsigned long long) bad_v);
    }
    if (bad_t) {
        atomicAdd(&st->bad_ties, (unsigned long long) bad_t);
    }
    if (blockIdx.x == 0 && threadIdx.x == 0 && keys[2*j] != kmax) {
        atomicAdd(&st->bad_max, 1ull);
    }
}

__global__ void hs_count_stats(const int * count, hs_stats * st) {
    const unsigned long long c = (unsigned long long) *count;
    atomicAdd(&st->calls, 1ull);
    atomicAdd(&st->survivors, c);
    atomicMax(&st->survivors_max, c);
}

// a random input for the load check: values in [-1, 1], every seventh one four times larger
__global__ void hs_fill_input(float * x, const int64_t n, const uint32_t seed) {
    const int64_t i = (int64_t) blockIdx.x*blockDim.x + threadIdx.x;
    if (i >= n) {
        return;
    }
    uint32_t h = (uint32_t) i*2654435761u ^ seed;
    h ^= h >> 15; h *= 2246822519u; h ^= h >> 13; h *= 3266489917u; h ^= h >> 16;
    const float v = (float) (h & 0xffffff)/(float) 0x800000 - 1.0f;
    x[i] = (i % 7 == 0) ? 4.0f*v : v;
}

// ---- the sketch (localai_ext_head_sketch)
//
// Idea: the head sketch of gufo (MIT), https://github.com/gufo-org/gufo, a RaBitQ-style code of the rotated head rows
// (Gao and Long, SIGMOD 2024); an idea only, no code of it. The layout, the rotation for 3072 values, the 2-bit level
// code and the bounds here are our own.
//
// At load, per head: the mean row m of the dequantised head; for every row r = w - m rotated by
// R = (1/K) H D2 H D1 (D1, D2 fixed random signs, H the Hadamard matrix of size K: Sylvester for K = 2^a, the Paley
// matrix of size 12 times Sylvester for K = 12 * 2^a); a level code c of 2 bits per value (-3, -1, +1, +3: the sign, and
// whether |y| is above a threshold t of the row, the best of 11 multiples of the rms of y), and two floats per row:
//   A = |r| / (|c| cos),  E = eps |r| sqrt(1 - cos^2) / (cos sqrt(K - 1)) + 2^-13 |w|,  cos = <c, y> / (|c| |y|).
// Per step, with q = R x~ (x~ the dequantised q8_1 image that the exact pass reads):
//   est = A <c, q> + <m, x~>,   upper = est + E |q|,   lower = est - E |q|.
// The rounding of r into c leaves an error vector whose direction the random rotation makes random, so its product with
// q is a sum of many small random terms: |error| < E |q| fails with the probability of a normal variable beyond eps
// standard deviations. eps = 9.1: 2 * 4.6e-20 per row, under 2^-45 per token for 262144 rows (the union over the rows).
// This is a probabilistic bound, not a proof: it is a property of the fixed rotation and the inputs, and the load check
// can only test it on random inputs. The term 2^-13 |w| |q| covers the float rounding of the sketch and the exact pass.
//
// Layout: tiles of 32 rows; the two bit planes of a tile (b1 the sign, b0 with c = 2 b0 + 4 b1 - 3) are stored each as
// 32-bit words, word g of row l of the tile at ((tile K/128 + g/4) 32 + l) 4 + g%4, so that a warp reads 128 values of
// each of its 32 rows with one 16-byte load per lane. The pass keeps a table of the 16 sums of every group of 4 values
// of q in shared memory (K * 16 bytes) and adds one entry per 4 values and plane.

constexpr float HSK_EPS        = 9.1f;
constexpr int   HSK_BUILD_T    = 1024;  // threads of a block of the build and query kernels
constexpr int   HSK_PASS_T     = 256;   // threads of a block of the pass
constexpr int   HSK_CHECKS     = 4;     // random inputs of the load check of the sketch

// the rows of the Paley matrix of size 12 (q = 11): bit j set where entry j is -1
__constant__ uint16_t hsk_h12[12] = { 0x000, 0xb89, 0x713, 0xe25, 0xc4b, 0x897, 0x12f, 0x25d, 0x4b9, 0x971, 0x2e3, 0x5c5 };

// a read-only load of the sketch planes (HIP has no __ldg for every type)
__device__ __forceinline__ uint4 hsk_ldg(const uint4 * p) {
#if defined(GGML_USE_HIP)
    return *p;
#else
    return __ldg(p);
#endif
}

__device__ __forceinline__ float2 hsk_ldg(const float2 * p) {
#if defined(GGML_USE_HIP)
    return *p;
#else
    return __ldg(p);
#endif
}

__device__ __forceinline__ float hsk_sign(const uint32_t j, const uint32_t seed) {
    uint32_t h = j*0x9E3779B1u ^ seed;
    h ^= h >> 15; h *= 0x2C1B3C6Du; h ^= h >> 12; h *= 0x297A2D39u; h ^= h >> 15;
    return (h & 1) ? -1.0f : 1.0f;
}

// b = H b / sqrt(K) in shared memory, H = H12 (x) H_N when g == 12, else H_N (N = K / g, a power of two)
__device__ void hsk_hadamard(float * b, const int K, const int g) {
    const int N = K/g;
    for (int len = 1; len < N; len <<= 1) {
        for (int p = threadIdx.x; p < K/2; p += blockDim.x) {
            const int c = p/(N/2), r = p%(N/2);
            const int i = c*N + (r/len)*2*len + r%len;
            const float a = b[i], d = b[i + len];
            b[i] = a + d;
            b[i + len] = a - d;
        }
        __syncthreads();
    }
    if (g == 12) {
        for (int col = threadIdx.x; col < N; col += blockDim.x) {
            float v[12];
            for (int a = 0; a < 12; a++) {
                v[a] = b[a*N + col];
            }
            for (int a = 0; a < 12; a++) {
                float s = 0.0f;
                for (int c = 0; c < 12; c++) {
                    s += ((hsk_h12[a] >> c) & 1) ? -v[c] : v[c];
                }
                b[a*N + col] = s;
            }
        }
        __syncthreads();
    }
    const float sc = rsqrtf((float) K);
    for (int j = threadIdx.x; j < K; j += blockDim.x) {
        b[j] *= sc;
    }
    __syncthreads();
}

__device__ void hsk_rotate(float * b, const int K, const int g) {
    for (int j = threadIdx.x; j < K; j += blockDim.x) {
        b[j] *= hsk_sign((uint32_t) j, 0x51ED2701u);
    }
    __syncthreads();
    hsk_hadamard(b, K, g);
    for (int j = threadIdx.x; j < K; j += blockDim.x) {
        b[j] *= hsk_sign((uint32_t) j, 0xA5A5F00Du);
    }
    __syncthreads();
    hsk_hadamard(b, K, g);
}

// the sum over the block (red: blockDim.x / WARP_SIZE floats of shared memory)
__device__ float hsk_block_sum(float v, float * red) {
    for (int o = WARP_SIZE/2; o > 0; o >>= 1) {
        v += ggml_cuda_shfl_xor(v, o, WARP_SIZE);
    }
    __syncthreads();
    if (threadIdx.x % WARP_SIZE == 0) {
        red[threadIdx.x/WARP_SIZE] = v;
    }
    __syncthreads();
    float s = 0.0f;
    for (int i = 0; i < (int) blockDim.x/WARP_SIZE; i++) {
        s += red[i];
    }
    __syncthreads();
    return s;
}

// the column sums of the dequantised head (sum: K doubles, zeroed)
__global__ void hsk_col_sums(const block_q8_0 * w, const int64_t stride_row, const int K, const int64_t V, double * sum) {
    const int nb = K/QK8_0;
    for (int j = threadIdx.x; j < K; j += blockDim.x) {
        double s = 0.0;
        for (int64_t i = blockIdx.x; i < V; i += gridDim.x) {
            const block_q8_0 & q = w[i*stride_row + j/QK8_0];
            s += (double) __half2float(q.d)*q.qs[j%QK8_0];
        }
#if defined(GGML_USE_HIP) || !defined(__CUDA_ARCH__) || __CUDA_ARCH__ >= 600
        atomicAdd(&sum[j], s); // atomicAdd on a double needs compute capability 6.0 (the sketch runs from 8.0)
#else
        GGML_UNUSED(s);
        NO_DEVICE_CODE;
#endif
    }
    GGML_UNUSED(nb);
}

__global__ void hsk_mean(const double * sum, const int K, const int64_t V, float * mean) {
    const int j = blockIdx.x*blockDim.x + threadIdx.x;
    if (j < K) {
        mean[j] = (float) (sum[j]/(double) V);
    }
}

// one block per row: the rotated residual, the level code and {A, E}
__global__ void __launch_bounds__(HSK_BUILD_T)
hsk_build(const block_q8_0 * w, const int64_t stride_row, const float * mean, const int K, const int g, const int64_t V,
        uint32_t * b1, uint32_t * b0, float2 * coef) {
    extern __shared__ float sm[];
    float * b   = sm;
    float * red = sm + K;
    const int W = K/32;
    for (int64_t i = blockIdx.x; i < V; i += gridDim.x) {
        float w2 = 0.0f;
        for (int j = threadIdx.x; j < K; j += blockDim.x) {
            const block_q8_0 & q = w[i*stride_row + j/QK8_0];
            const float v = __half2float(q.d)*q.qs[j%QK8_0];
            w2 += v*v;
            b[j] = v - mean[j];
        }
        __syncthreads();
        w2 = hsk_block_sum(w2, red);
        hsk_rotate(b, K, g);
        float n2 = 0.0f;
        for (int j = threadIdx.x; j < K; j += blockDim.x) {
            n2 += b[j]*b[j];
        }
        n2 = hsk_block_sum(n2, red);
        const float nr = sqrtf(n2), rms = nr*rsqrtf((float) K);
        // the magnitude threshold: the multiple of the rms whose code has the largest cosine with y
        float best_cos = -1.0f, best_t = rms, best_cn = sqrtf((float) K);
        for (int k = 0; k < 11; k++) {
            const float t = (0.6f + 0.1f*k)*rms;
            float sa = 0.0f, nbig = 0.0f;
            for (int j = threadIdx.x; j < K; j += blockDim.x) {
                const float a = fabsf(b[j]);
                const bool big = a > t;
                sa   += big ? 3.0f*a : a;
                nbig += big ? 1.0f : 0.0f;
            }
            sa   = hsk_block_sum(sa, red);
            nbig = hsk_block_sum(nbig, red);
            const float cn = sqrtf((float) K + 8.0f*nbig);
            const float c  = nr > 0.0f ? sa/(cn*nr) : 0.0f;
            if (c > best_cos) {
                best_cos = c;
                best_t   = t;
                best_cn  = cn;
            }
        }
        // the planes: thread j of a warp holds value j % 32 of word j / 32 (the block has whole warps, K % 128 == 0)
        const int64_t tile = i/32, lane = i%32;
        for (int j = threadIdx.x; j < K; j += blockDim.x) {
            const unsigned s  = (unsigned) ggml_cuda_ballot(b[j] > 0.0f);
            const unsigned gb = (unsigned) ggml_cuda_ballot(fabsf(b[j]) > best_t);
            if (j % 32 == 0) {
                const int wd = j/32;
                const int64_t at = ((tile*(W/4) + wd/4)*32 + lane)*4 + wd%4;
                b1[at] = s;
                b0[at] = ~(s ^ gb); // c = 2 b0 + 4 b1 - 3: +3 and -1 have b0 set
            }
        }
        if (threadIdx.x == 0) {
            const float slack = 1.220703125e-4f*sqrtf(w2); // 2^-13 |w|
            if (best_cos > 1e-3f) {
                const float s2 = fmaxf(0.0f, 1.0f - best_cos*best_cos);
                coef[i] = make_float2(nr/(best_cn*best_cos), HSK_EPS*nr*sqrtf(s2)/(best_cos*sqrtf((float) K - 1.0f)) + slack);
            } else {
                // the row is its mean (or the code says nothing about it): no estimate, a bound that keeps it
                coef[i] = make_float2(0.0f, nr > 0.0f ? INFINITY : slack);
            }
        }
        __syncthreads();
    }
}

// the query of a step: q = R x~, the table of the 16 sums of every 4 values of q (K * 4 floats), then S = sum q, |q| and
// <m, x~> (3 floats). One block of HSK_BUILD_T threads.
__global__ void __launch_bounds__(HSK_BUILD_T)
hsk_query(const block_q8_1 * y, const float * mean, const int K, const int g, float * lut, float * misc) {
    extern __shared__ float sm[];
    float * b   = sm;
    float * red = sm + K;
    float mx = 0.0f;
    for (int j = threadIdx.x; j < K; j += blockDim.x) {
        const block_q8_1 & q = y[j/QK8_1];
        b[j] = __low2float(q.ds)*q.qs[j%QK8_1];
        mx += b[j]*mean[j];
    }
    __syncthreads();
    mx = hsk_block_sum(mx, red);
    hsk_rotate(b, K, g);
    float s = 0.0f, n2 = 0.0f;
    for (int j = threadIdx.x; j < K; j += blockDim.x) {
        s  += b[j];
        n2 += b[j]*b[j];
    }
    s  = hsk_block_sum(s, red);
    n2 = hsk_block_sum(n2, red);
    for (int e = threadIdx.x; e < K*4; e += blockDim.x) {
        const int p = e/16, n = e%16;
        float v = 0.0f;
        for (int k = 0; k < 4; k++) {
            v += ((n >> k) & 1) ? b[4*p + k] : 0.0f;
        }
        lut[e] = v;
    }
    if (threadIdx.x == 0) {
        misc[0] = s;
        misc[1] = sqrtf(n2);
        misc[2] = mx;
    }
}

// the pass: a warp per tile of 32 rows, a lane per row; the upper bound of every row into up, the largest lower bound
// into the threshold (the key of hs_key), as the screen does
__global__ void __launch_bounds__(HSK_PASS_T)
hsk_pass(const uint4 * b1, const uint4 * b0, const float2 * coef, const float * lut_g, const float * misc, const int K,
        const int64_t V, float * up, float * lo, unsigned * thr) {
    extern __shared__ float lut[];
    for (int e = threadIdx.x; e < K*4; e += blockDim.x) {
        lut[e] = lut_g[e];
    }
    __syncthreads();
    const float S = misc[0], qn = misc[1], mx = misc[2];
    const int lane = threadIdx.x % WARP_SIZE;
    const int G4 = K/128; // 16-byte groups of a row in each plane
    const int64_t n_tiles = (V + 31)/32;
    float lmax = -INFINITY;
    for (int64_t tile = (int64_t) blockIdx.x*(blockDim.x/WARP_SIZE) + threadIdx.x/WARP_SIZE; tile < n_tiles;
            tile += (int64_t) gridDim.x*(blockDim.x/WARP_SIZE)) {
        const uint4 * c1 = b1 + tile*G4*32 + lane;
        const uint4 * c0 = b0 + tile*G4*32 + lane;
        float a1 = 0.0f, a0 = 0.0f;
#pragma unroll 2
        for (int gi = 0; gi < G4; gi++) {
            const uint4 u = hsk_ldg(c1 + gi*32), v = hsk_ldg(c0 + gi*32);
            const float * L = lut + gi*4*8*16;
            const unsigned w1[4] = { u.x, u.y, u.z, u.w };
            const unsigned w0[4] = { v.x, v.y, v.z, v.w };
#pragma unroll
            for (int k = 0; k < 4; k++) {
#pragma unroll
                for (int n = 0; n < 8; n++) {
                    a1 += L[(k*8 + n)*16 + ((w1[k] >> (4*n)) & 15)];
                    a0 += L[(k*8 + n)*16 + ((w0[k] >> (4*n)) & 15)];
                }
            }
        }
        const int64_t i = tile*32 + lane;
        if (i < V) {
            const float2 cf = hsk_ldg(coef + i);
            const float est = cf.x*(2.0f*a0 + 4.0f*a1 - 3.0f*S) + mx;
            const float e   = cf.y*qn;
            up[i] = est + e;
            if (lo != nullptr) {
                lo[i] = est - e;
            }
            lmax = fmaxf(lmax, est - e);
        }
    }
    for (int o = WARP_SIZE/2; o > 0; o >>= 1) {
        lmax = fmaxf(lmax, ggml_cuda_shfl_xor(lmax, o, WARP_SIZE));
    }
    if (lane == 0 && lmax > -INFINITY) {
        atomicMax(thr, hs_key(lmax));
    }
}

// ---- launches

#ifdef LOCALAI_EXT_CUDA
template <int BITS>
void hs_launch_screen(const int ncols, const uint8_t * planes, const size_t row_bytes, const block_q8_1 * y, const int stride_col_y,
        const int nb, const int64_t n_rows, float * up, float * lo, unsigned * thr, const int nsm, cudaStream_t stream) {
    const size_t smem = hs_screen_smem(ncols, nb);
    const dim3   block(WARP_SIZE, HS_SCREEN_WARPS, 1);
    const int    grid = (int) std::min<int64_t>((n_rows + HS_SCREEN_WARPS - 1)/HS_SCREEN_WARPS, (int64_t) nsm*8);
    switch (ncols) {
#define HS_SCREEN_CASE(NC) case NC: hs_screen<BITS, NC><<<grid, block, smem, stream>>>(planes, row_bytes, y, stride_col_y, nb, n_rows, up, lo, thr); break;
        HS_SCREEN_CASE(1) HS_SCREEN_CASE(2) HS_SCREEN_CASE(3) HS_SCREEN_CASE(4)
        HS_SCREEN_CASE(5) HS_SCREEN_CASE(6) HS_SCREEN_CASE(7) HS_SCREEN_CASE(8)
#undef HS_SCREEN_CASE
        default: GGML_ABORT("localai.head.screen: %d columns", ncols);
    }
    CUDA_CHECK(cudaGetLastError());
}

#endif // LOCALAI_EXT_CUDA: the 5-bit planes, the screens and the few-row exact pass are not built for HIP

void hs_launch_exact(const int nw, const int ncols, const void * vx, const int64_t stride_row_x, const block_q8_1 * y,
        const int stride_col_y, const int blocks_per_row_x, const int * list, const int * count, const int64_t n_rows, float * dst,
        const int grid, cudaStream_t stream) {
#define HS_EXACT_CALL(NW, NC) hs_exact<NW, NC><<<grid, dim3(WARP_SIZE, NW, 1), 0, stream>>>(vx, stride_row_x, y, stride_col_y, blocks_per_row_x, list, count, n_rows, dst)
#define HS_EXACT_NW(NC) switch (nw) { case 1: HS_EXACT_CALL(1, NC); break; case 2: HS_EXACT_CALL(2, NC); break; \
        case 4: HS_EXACT_CALL(4, NC); break; case 8: HS_EXACT_CALL(8, NC); break; default: GGML_ABORT("localai.head.screen: %d warps", nw); }
    switch (ncols) {
        case 1: HS_EXACT_NW(1) break;
#ifdef LOCALAI_EXT_CUDA
        case 2: HS_EXACT_NW(2) break;
        case 3: HS_EXACT_NW(3) break;
        case 4: HS_EXACT_NW(4) break;
        case 5: HS_EXACT_NW(5) break;
        case 6: HS_EXACT_NW(6) break;
        case 7: HS_EXACT_NW(7) break;
        case 8: HS_EXACT_NW(8) break;
#endif
        default: GGML_ABORT("localai.head.screen: %d columns", ncols);
    }
#undef HS_EXACT_NW
#undef HS_EXACT_CALL
    CUDA_CHECK(cudaGetLastError());
}

#ifdef LOCALAI_EXT_CUDA
// one launch of a hs_screen_mma instance: the shared memory limit raised once per instance (the template parameters
// make the static flags of CUDA_SET_SHARED_MEMORY_LIMIT one per instance) for the largest head, a grid of as many blocks
// as fit on the device at once (each warp then walks the tiles)
template <int BITS, int NC, int YF>
void hs_mma_go(const size_t smem, const int64_t n_tiles, const int nsm, const dim3 block, cudaStream_t stream,
        const uint8_t * planes, const size_t row_bytes, const void * y, const int stride_col_y, const int nb,
        const int64_t n_rows, float * up, float * lo, float * tile_up, unsigned * thr) {
    CUDA_SET_SHARED_MEMORY_LIMIT((hs_screen_mma<BITS, NC, YF>), hs_mma_smem(HS_MAX_BLOCKS, 6));
    int per_sm = 0;
    CUDA_CHECK(cudaOccupancyMaxActiveBlocksPerMultiprocessor(&per_sm, hs_screen_mma<BITS, NC, YF>, HS_MMA_WARPS*WARP_SIZE, smem));
    const int64_t want = (n_tiles + HS_MMA_WARPS - 1)/HS_MMA_WARPS;
    const int     grid = (int) std::min<int64_t>(want, (int64_t) nsm*(per_sm > 0 ? per_sm : 1));
    hs_screen_mma<BITS, NC, YF><<<grid, block, smem, stream>>>(planes, row_bytes, y, stride_col_y, nb, n_rows, up, lo, tile_up, thr);
}

template <int BITS>
void hs_launch_screen_mma(const int ncols, const int yf, const uint8_t * planes, const size_t row_bytes, const void * y,
        const int stride_col_y, const int nb, const int64_t n_rows, float * up, float * lo, float * tile_up, unsigned * thr,
        const int nsm, cudaStream_t stream) {
    const size_t  smem    = hs_mma_smem(nb, BITS);
    const dim3    block(WARP_SIZE, HS_MMA_WARPS, 1);
    const int64_t n_tiles = (n_rows + HS_TILE - 1)/HS_TILE;
#define HS_MMA_CASE(NC) case NC: \
        if (yf == HS_Y_FEW) { hs_mma_go<BITS, NC, HS_Y_FEW>(smem, n_tiles, nsm, block, stream, planes, row_bytes, y, stride_col_y, nb, n_rows, up, lo, tile_up, thr); } \
        else                { hs_mma_go<BITS, NC, HS_Y_MMVQ>(smem, n_tiles, nsm, block, stream, planes, row_bytes, y, stride_col_y, nb, n_rows, up, lo, tile_up, thr); } \
        break;
    switch (ncols) {
        HS_MMA_CASE(1) HS_MMA_CASE(2) HS_MMA_CASE(3) HS_MMA_CASE(4)
        HS_MMA_CASE(5) HS_MMA_CASE(6) HS_MMA_CASE(7) HS_MMA_CASE(8)
        default: GGML_ABORT("localai.head.screen: %d columns", ncols);
    }
#undef HS_MMA_CASE
    CUDA_CHECK(cudaGetLastError());
}

void hs_launch_exact_few(const int ncols, const ggml_tensor * w, const int4 * y, const int * tiles, const int * tcount, float * dst,
        const int grid, cudaStream_t stream) {
    const int nunits = (int) (w->ne[0]/HS_FEW_UNIT);
    const dim3 block(WARP_SIZE, HS_FEW_WARPS, 1);
#define HS_FEW_CASE(NC) case NC: hs_exact_few<NC><<<grid, block, 0, stream>>>((const char *) w->data, (int64_t) w->nb[1], y, nunits, tiles, tcount, w->ne[1], dst); break;
    switch (ncols) {
        HS_FEW_CASE(1) HS_FEW_CASE(2) HS_FEW_CASE(3) HS_FEW_CASE(4)
        HS_FEW_CASE(5) HS_FEW_CASE(6) HS_FEW_CASE(7) HS_FEW_CASE(8)
        default: GGML_ABORT("localai.head.screen: %d columns", ncols);
    }
#undef HS_FEW_CASE
    CUDA_CHECK(cudaGetLastError());
}

// LLAMA_LOCALAI_EXT_HEAD_SCREEN_KERNEL, a development selector for measurements: 1 the screen with a warp per row (hs_screen)
// for every width, 2 the tensor-core screen (hs_screen_mma) for every width; unset: hs_screen for 1 column, hs_screen_mma
// for 2 to 8 (the measured choice)
bool hs_use_mma(const int ncols) {
    static const int k = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HEAD_SCREEN_KERNEL");
        return v != nullptr && *v != '\0' ? std::atoi(v) : 0;
    }();
    return k == 2 || (k != 1 && ncols > 1);
}

// one screen launch: the image y has the format yf (HS_Y_MMVQ: block_q8_1 columns stride_col_y blocks apart, HS_Y_FEW:
// the image of the few-row MMQ)
// tile_up (tensor-core screen of a step only): the largest upper bound of each tile of 16 rows and column, and minus
// infinity in up for every row; without it the bound of every row in up
void hs_run_screen(const hs_head & h, const int ncols, const int yf, const void * y, const int stride_col_y, const int nb,
        const int64_t V, float * up, float * lo, unsigned * thr, const int nsm, cudaStream_t stream, float * tile_up = nullptr) {
    if (yf == HS_Y_MMVQ && !hs_use_mma(ncols)) {
        if (h.bits == 5) {
            hs_launch_screen<5>(ncols, h.planes, h.row_bytes, (const block_q8_1 *) y, stride_col_y, nb, V, up, lo, thr, nsm, stream);
        } else {
            hs_launch_screen<6>(ncols, h.planes, h.row_bytes, (const block_q8_1 *) y, stride_col_y, nb, V, up, lo, thr, nsm, stream);
        }
        return;
    }
    if (h.bits == 5) {
        hs_launch_screen_mma<5>(ncols, yf, h.planes, h.row_bytes, y, stride_col_y, nb, V, up, lo, tile_up, thr, nsm, stream);
    } else {
        hs_launch_screen_mma<6>(ncols, yf, h.planes, h.row_bytes, y, stride_col_y, nb, V, up, lo, tile_up, thr, nsm, stream);
    }
}

#endif // LOCALAI_EXT_CUDA: the 5-bit planes, the screens and the few-row exact pass are not built for HIP

int hs_nsm(const int device) {
    return ggml_cuda_info().devices[device].nsm;
}

// the planes of a head on a device (the lock is held). False: no planes.
// MemAvailable of /proc/meminfo in bytes, 0 when it cannot be read
size_t hs_mem_available() {
    size_t kb = 0;
#if defined(__linux__)
    if (FILE * f = std::fopen("/proc/meminfo", "r")) {
        char line[256];
        while (std::fgets(line, sizeof(line), f) != nullptr) {
            unsigned long long v = 0;
            if (std::sscanf(line, "MemAvailable: %llu kB", &v) == 1) {
                kb = (size_t) v;
                break;
            }
        }
        std::fclose(f);
    }
#endif
    return kb*1024;
}

#ifndef LOCALAI_EXT_CUDA
// HIP: the sketch needs no planes
bool hs_build(hs_head & h, const ggml_tensor * w, const bool force) {
    GGML_UNUSED(w);
    GGML_UNUSED(force);
    h.bits      = 0;
    h.row_bytes = 0;
    h.bytes     = 0;
    h.planes    = nullptr;
    return true;
}
#else
bool hs_build(hs_head & h, const ggml_tensor * w, const bool force) {
    const int nb   = (int) (w->ne[0]/QK8_0);
    h.bits      = localai_ext::head_screen_bits();
    h.row_bytes = hs_row_bytes(nb, h.bits);
    h.bytes     = h.row_bytes*(size_t) w->ne[1];
    ggml_cuda_set_device(h.device);
    size_t free_b = 0, total_b = 0;
    if (cudaMemGetInfo(&free_b, &total_b) != cudaSuccess) {
        (void) cudaGetLastError();
        free_b = 0;
    }
    // a GPU that shares the memory of the CPU: cudaMemGetInfo leaves out the page cache, which the kernel gives back on
    // demand (after the load of a large model file it holds most of the memory), so count the memory the system reports
    // as available, as the CUDA backend of ggml does for such a device
    int integrated = 0;
    if (cudaDeviceGetAttribute(&integrated, cudaDevAttrIntegrated, h.device) != cudaSuccess) {
        (void) cudaGetLastError();
        integrated = 0;
    }
    if (integrated) {
        free_b = std::max(free_b, hs_mem_available());
    }
    if (!force && free_b < h.bytes + ((size_t) 1 << 30)) {
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.screen planes do not fit: %.0f MiB free, %.0f MiB needed and 1 GiB more\n",
                (double) free_b/1048576.0, (double) h.bytes/1048576.0);
        }
        return false;
    }
    void * p = nullptr;
    if (cudaMalloc(&p, h.bytes) != cudaSuccess) {
        (void) cudaGetLastError();
        return false;
    }
    h.planes = (uint8_t *) p;
    const int64_t n = w->ne[1]*nb;
    cudaStream_t stream = nullptr; // the default stream: the planes are ready when this function returns
    if (h.bits == 5) {
        hs_pack<5><<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const char *) w->data, w->nb[1], w->ne[1], nb, h.planes, h.row_bytes);
    } else {
        hs_pack<6><<<(unsigned) ((n + 255)/256), 256, 0, stream>>>((const char *) w->data, w->nb[1], w->ne[1], nb, h.planes, h.row_bytes);
    }
    CUDA_CHECK(cudaGetLastError());
    CUDA_CHECK(cudaStreamSynchronize(stream));
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: head.screen planes built: %d bits, %.1f MiB (%lld rows of %zu bytes)\n",
            h.bits, (double) h.bytes/1048576.0, (long long) w->ne[1], h.row_bytes);
    }
    return true;
}
#endif

// The load check of one step width: the warps of the upstream mat-vec for this head, HS_NW_FEW where the upstream head of
// this width is the few-row MMQ, or -1 (the lock is held)
int hs_check(const hs_head & h, const ggml_tensor * w, const int ncols) {
    using namespace localai_ext_adapter;
    const int device = h.device;
    const mm_path path = mul_mat_path(w, ncols, device);
    const int64_t K = w->ne[0], V = w->ne[1];
#ifdef LOCALAI_EXT_CUDA
    if (path != mm_path::mmvq && !(path == mm_path::mmq_few && K % (HS_FEW_STAGE*HS_FEW_UNIT) == 0)) {
#else
    if (path != mm_path::mmvq) { // HIP: the sketch takes one column, and the head of one column is the mat-vec
#endif
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.screen refused for %d columns: the upstream head takes neither the mat-vec nor the few-row MMQ\n", ncols);
        }
        return -1;
    }
    const bool few = path == mm_path::mmq_few;
    ggml_cuda_set_device(device);
    ggml_backend_cuda_context tmp(device);
    cudaStream_t stream = tmp.stream();
    const int64_t Kp = GGML_PAD(K, MATRIX_ROW_PADDING);
    const int nb = (int) (K/QK8_0);

    ggml_cuda_pool_alloc<float> x(tmp.pool(), (size_t) K*ncols);
    ggml_cuda_pool_alloc<char>  q8(tmp.pool(), mul_mat_image_bytes(path, GGML_TYPE_Q8_0, K, ncols));
    ggml_cuda_pool_alloc<float> ref(tmp.pool(), (size_t) V*ncols);
    ggml_cuda_pool_alloc<float> out(tmp.pool(), (size_t) V*ncols);
#ifdef LOCALAI_EXT_CUDA
    ggml_cuda_pool_alloc<float> lo(tmp.pool(), (size_t) V*ncols);
#endif
    ggml_cuda_pool_alloc<unsigned> thr(tmp.pool(), HS_MAX_COLS);
    ggml_cuda_pool_alloc<unsigned long long> bad(tmp.pool(), 1);

    hs_fill_input<<<(unsigned) ((K*ncols + 255)/256), 256, 0, stream>>>(x.get(), K*ncols, 0x9e3779b9u + (uint32_t) ncols);
    CUDA_CHECK(cudaGetLastError());
    mul_mat_image_quantize(tmp, path, GGML_TYPE_Q8_0, x.get(), q8.get(), K, ncols);
    mul_mat_image_run(tmp, path, w, x.get(), q8.get(), K, ncols, ref.get());

    const int blocks = std::min<int64_t>((V*ncols + 255)/256, 1024);
    unsigned long long n_bad = 0;
#ifdef LOCALAI_EXT_CUDA
    const int yf = few ? HS_Y_FEW : HS_Y_MMVQ;
    const int stride_col_y = few ? 0 : (int) (Kp/QK8_1);

    // the bounds hold for every upstream value
    CUDA_CHECK(cudaMemsetAsync(thr.get(), 0, HS_MAX_COLS*sizeof(unsigned), stream));
    CUDA_CHECK(cudaMemsetAsync(bad.get(), 0, sizeof(unsigned long long), stream));
    hs_run_screen(h, ncols, yf, q8.get(), stride_col_y, nb, V, out.get(), lo.get(), thr.get(), hs_nsm(device), stream);
    hs_cmp_bounds<<<blocks, 256, 0, stream>>>(ref.get(), out.get(), lo.get(), V*ncols, bad.get());
    CUDA_CHECK(cudaGetLastError());
    CUDA_CHECK(cudaMemcpyAsync(&n_bad, bad.get(), sizeof(n_bad), cudaMemcpyDeviceToHost, stream));
    CUDA_CHECK(cudaStreamSynchronize(stream));
    if (n_bad != 0) {
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.screen refused for %d columns: %llu values outside their bounds\n", ncols, n_bad);
        }
        return -1;
    }
#endif

    const int grid = hs_nsm(device)*HS_EXACT_PER_SM;
#ifdef LOCALAI_EXT_CUDA
    if (few) {
        // the exact pass of the few-row MMQ over every tile has the bits of the upstream kernel
        CUDA_CHECK(cudaMemsetAsync(bad.get(), 0, sizeof(unsigned long long), stream));
        hs_launch_exact_few(ncols, w, (const int4 *) q8.get(), nullptr, nullptr, out.get(), grid, stream);
        hs_cmp_bits<<<blocks, 256, 0, stream>>>(out.get(), ref.get(), V*ncols, bad.get());
        CUDA_CHECK(cudaGetLastError());
        CUDA_CHECK(cudaMemcpyAsync(&n_bad, bad.get(), sizeof(n_bad), cudaMemcpyDeviceToHost, stream));
        CUDA_CHECK(cudaStreamSynchronize(stream));
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.screen %s for %d columns: the exact pass of the few-row MMQ has %llu values with other bits\n",
                n_bad == 0 ? "checked" : "refused", ncols, n_bad);
        }
        return n_bad == 0 ? HS_NW_FEW : -1;
    }
#endif

    // the exact kernel over every row with the bits of the upstream mat-vec
    for (const int nw : { 4, 2, 8, 1 }) {
        CUDA_CHECK(cudaMemsetAsync(bad.get(), 0, sizeof(unsigned long long), stream));
        hs_launch_exact(nw, ncols, w->data, (int64_t) (w->nb[1]/sizeof(block_q8_0)), (const block_q8_1 *) q8.get(), (int) (Kp/QK8_1), nb,
            nullptr, nullptr, V, out.get(), grid, stream);
        hs_cmp_bits<<<blocks, 256, 0, stream>>>(out.get(), ref.get(), V*ncols, bad.get());
        CUDA_CHECK(cudaGetLastError());
        CUDA_CHECK(cudaMemcpyAsync(&n_bad, bad.get(), sizeof(n_bad), cudaMemcpyDeviceToHost, stream));
        CUDA_CHECK(cudaStreamSynchronize(stream));
        if (n_bad == 0) {
            if (localai_ext::trace()) {
                fprintf(stderr, "localai-ext: head.screen checked for %d columns: the exact pass has the bits of the upstream mat-vec with %d warps\n", ncols, nw);
            }
            return nw;
        }
    }
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: head.screen refused for %d columns: no warp count gives the bits of the upstream mat-vec\n", ncols);
    }
    return -1;
}


// ---- the sketch: launches, build and load check

// the floats of the query of a step: the table (K * 4) and S, |q|, <m, x~>
size_t hsk_query_floats(const int64_t K) {
    return (size_t) K*4 + 4;
}

// one sketch screen of a step of 1 row: the upper bounds into up (and the lower bounds into lo, the load check), the
// largest lower bound into thr[0]. q: the floats of hsk_query_floats
void hsk_run(const hs_head & h, const block_q8_1 * y, float * q, float * up, float * lo, unsigned * thr, const int nsm,
        cudaStream_t stream) {
    const int K = (int) h.n_embd;
    const hsk_parts p = hsk_parts_of(h.sk, h.n_embd, h.n_vocab);
    const size_t smem_q = ((size_t) K + HSK_BUILD_T/WARP_SIZE)*sizeof(float);
    hsk_query<<<1, HSK_BUILD_T, smem_q, stream>>>(y, p.mean, K, h.sk_g, q, q + (size_t) K*4);
    const int64_t n_tiles = (h.n_vocab + 31)/32;
    const int64_t per_block = HSK_PASS_T/WARP_SIZE;
    const unsigned blocks = (unsigned) std::min<int64_t>((n_tiles + per_block - 1)/per_block, (int64_t) nsm*16);
    hsk_pass<<<blocks, HSK_PASS_T, (size_t) K*16, stream>>>((const uint4 *) p.b1, (const uint4 *) p.b0, p.coef, q,
        q + (size_t) K*4, K, h.n_vocab, up, lo, thr);
    CUDA_CHECK(cudaGetLastError());
}

// the free memory of the device, with the memory the system reports as available on a GPU that shares it
size_t hsk_free_memory(const int device) {
    size_t free_b = 0, total_b = 0;
    if (cudaMemGetInfo(&free_b, &total_b) != cudaSuccess) {
        (void) cudaGetLastError();
        free_b = 0;
    }
    const bool integrated = ggml_cuda_info().devices[device].type == GGML_BACKEND_DEVICE_TYPE_IGPU;
    return integrated ? std::max(free_b, hs_mem_available()) : free_b;
}

// The sketch of a head (the lock is held): built from the Q8_0 values, then checked on HSK_CHECKS random inputs against
// the upstream mat-vec, every row: a bound that does not hold refuses the sketch (a fault of the build; on such inputs
// the probabilistic bound fails far too rarely to be seen). Returns 1 or -1.
int hsk_build_head(hs_head & h, const ggml_tensor * w) {
    using namespace localai_ext_adapter;
    const int64_t K = w->ne[0], V = w->ne[1];
    h.sk_g = hsk_shape(K);
    if (h.sk_g == 0) {
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.sketch refused: %lld values per row (a multiple of 128 up to 4096, a power of two or 12 times one)\n",
                (long long) K);
        }
        return -1;
    }
    ggml_cuda_set_device(h.device);
    const size_t bytes = hsk_bytes(K, V);
    if (hsk_free_memory(h.device) < bytes + ((size_t) 1 << 30)) {
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.sketch does not fit: %.0f MiB needed and 1 GiB more\n", (double) bytes/1048576.0);
        }
        return -1;
    }
    void * mem = nullptr;
    if (cudaMalloc(&mem, bytes) != cudaSuccess) {
        (void) cudaGetLastError();
        return -1;
    }
    h.sk = (uint8_t *) mem;
    h.sk_bytes = bytes;
    const hsk_parts p = hsk_parts_of(h.sk, K, V);
    ggml_backend_cuda_context tmp(h.device);
    cudaStream_t stream = tmp.stream();
    const int nsm = hs_nsm(h.device);
    const int64_t stride_row = (int64_t) (w->nb[1]/sizeof(block_q8_0));
#ifdef LOCALAI_EXT_CUDA
    static std::once_flag attr_once;
    std::call_once(attr_once, [] {
        CUDA_CHECK(cudaFuncSetAttribute(hsk_pass, cudaFuncAttributeMaxDynamicSharedMemorySize, 4096*16));
    });
#endif

    // the planes of the rows past V in the last tile stay zero, and their bounds are never written
    CUDA_CHECK(cudaMemsetAsync(h.sk, 0, bytes, stream));
    {
        ggml_cuda_pool_alloc<double> sums(tmp.pool(), (size_t) K);
        CUDA_CHECK(cudaMemsetAsync(sums.get(), 0, (size_t) K*sizeof(double), stream));
        hsk_col_sums<<<nsm*8, 256, 0, stream>>>((const block_q8_0 *) w->data, stride_row, (int) K, V, sums.get());
        hsk_mean<<<(unsigned) ((K + 255)/256), 256, 0, stream>>>(sums.get(), (int) K, V, p.mean);
        CUDA_CHECK(cudaGetLastError());
        CUDA_CHECK(cudaStreamSynchronize(stream));
    }
    const size_t smem_b = ((size_t) K + HSK_BUILD_T/WARP_SIZE)*sizeof(float);
    hsk_build<<<(unsigned) std::min<int64_t>(V, (int64_t) nsm*16), HSK_BUILD_T, smem_b, stream>>>((const block_q8_0 *) w->data, stride_row,
        p.mean, (int) K, h.sk_g, V, p.b1, p.b0, p.coef);
    CUDA_CHECK(cudaGetLastError());

    // the load check
    const mm_path path = mm_path::mmvq;
    const int64_t Kp = GGML_PAD(K, MATRIX_ROW_PADDING);
    ggml_cuda_pool_alloc<float> x(tmp.pool(), (size_t) K);
    ggml_cuda_pool_alloc<char>  q8(tmp.pool(), mul_mat_image_bytes(path, GGML_TYPE_Q8_0, K, 1));
    ggml_cuda_pool_alloc<float> ref(tmp.pool(), (size_t) V);
    ggml_cuda_pool_alloc<float> up(tmp.pool(), (size_t) V);
    ggml_cuda_pool_alloc<float> lo(tmp.pool(), (size_t) V);
    ggml_cuda_pool_alloc<float> q(tmp.pool(), hsk_query_floats(K));
    ggml_cuda_pool_alloc<unsigned> thr(tmp.pool(), 1);
    ggml_cuda_pool_alloc<unsigned long long> bad(tmp.pool(), 1);
    GGML_UNUSED(Kp);
    unsigned long long n_bad = 0;
    for (int c = 0; c < HSK_CHECKS && n_bad == 0; c++) {
        hs_fill_input<<<(unsigned) ((K + 255)/256), 256, 0, stream>>>(x.get(), K, 0x5eed1234u + 7919u*(uint32_t) c);
        CUDA_CHECK(cudaGetLastError());
        mul_mat_image_quantize(tmp, path, GGML_TYPE_Q8_0, x.get(), q8.get(), K, 1);
        mul_mat_image_run(tmp, path, w, x.get(), q8.get(), K, 1, ref.get());
        CUDA_CHECK(cudaMemsetAsync(thr.get(), 0, sizeof(unsigned), stream));
        CUDA_CHECK(cudaMemsetAsync(bad.get(), 0, sizeof(unsigned long long), stream));
        hsk_run(h, (const block_q8_1 *) q8.get(), q.get(), up.get(), lo.get(), thr.get(), nsm, stream);
        hs_cmp_bounds<<<(unsigned) std::min<int64_t>((V + 255)/256, 1024), 256, 0, stream>>>(ref.get(), up.get(), lo.get(), V, bad.get());
        CUDA_CHECK(cudaGetLastError());
        CUDA_CHECK(cudaMemcpyAsync(&n_bad, bad.get(), sizeof(n_bad), cudaMemcpyDeviceToHost, stream));
        CUDA_CHECK(cudaStreamSynchronize(stream));
    }
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: head.sketch %s: %.1f MiB (%lld rows, H %s), %llu values outside their bounds on %d random inputs\n",
            n_bad == 0 ? "built and checked" : "refused", (double) bytes/1048576.0, (long long) V, h.sk_g == 12 ? "12 x 2^a" : "2^a",
            n_bad, HSK_CHECKS);
    }
    if (n_bad != 0) {
        CUDA_CHECK(cudaFree(h.sk));
        h.sk = nullptr;
        h.sk_bytes = 0;
        return -1;
    }
    return 1;
}

// whether a 1-row step of this node takes the sketch: the switch (or the test flag) and a head the sketch takes
bool hsk_wanted(const ggml_tensor * op) {
    return (localai_ext_get_params(op).flags & LOCALAI_EXT_HEAD_SCREEN_SKETCH) != 0 || localai_ext::head_sketch_mode() == 1;
}

#ifdef LOCALAI_EXT_CUDA
// The timing of a step width of 2 or more at load (the lock is held): the screen pass against the upstream head of this
// width, on the input of the load check. The screen time does not depend on the input; the exact pass of the kept tiles
// comes on top, so the screen must leave a share of the upstream time for it. Without this rule a width whose screen is
// slower than the upstream head on some GPU (memory bandwidth, cache, number of SMs) would make every step slower.
constexpr float HS_FAST_SHARE = 0.85f;
constexpr int   HS_TIME_REPS  = 5;

bool hs_timed_fast(const hs_head & h, const ggml_tensor * w, const int ncols) {
    using namespace localai_ext_adapter;
    const int device = h.device;
    const mm_path path = mul_mat_path(w, ncols, device);
    const bool few = path == mm_path::mmq_few;
    const int64_t K = w->ne[0], V = w->ne[1];
    const int64_t Kp = GGML_PAD(K, MATRIX_ROW_PADDING);
    const int nb = (int) (K/QK8_0);
    ggml_cuda_set_device(device);
    ggml_backend_cuda_context tmp(device);
    cudaStream_t stream = tmp.stream();

    ggml_cuda_pool_alloc<float> x(tmp.pool(), (size_t) K*ncols);
    ggml_cuda_pool_alloc<char>  q8(tmp.pool(), mul_mat_image_bytes(path, GGML_TYPE_Q8_0, K, ncols));
    ggml_cuda_pool_alloc<float> ref(tmp.pool(), (size_t) V*ncols);
    ggml_cuda_pool_alloc<float> up(tmp.pool(), (size_t) V*ncols);
    ggml_cuda_pool_alloc<unsigned> thr(tmp.pool(), HS_MAX_COLS);
    ggml_cuda_pool_alloc<float> tile_up(tmp.pool(), (size_t) ((V + HS_TILE - 1)/HS_TILE)*ncols);
    float * tu = hs_use_mma(ncols) || few ? tile_up.get() : nullptr;
    hs_fill_input<<<(unsigned) ((K*ncols + 255)/256), 256, 0, stream>>>(x.get(), K*ncols, 0x7f4a7c15u + (uint32_t) ncols);
    CUDA_CHECK(cudaGetLastError());
    mul_mat_image_quantize(tmp, path, GGML_TYPE_Q8_0, x.get(), q8.get(), K, ncols);
    const int yf = few ? HS_Y_FEW : HS_Y_MMVQ;
    const int stride_col_y = few ? 0 : (int) (Kp/QK8_1);

    cudaEvent_t ev[3];
    for (cudaEvent_t & e : ev) {
        CUDA_CHECK(cudaEventCreateWithFlags(&e, 0));
    }
    // one call of each first (lazy module loads, caches), then the timed calls
    mul_mat_image_run(tmp, path, w, x.get(), q8.get(), K, ncols, ref.get());
    hs_run_screen(h, ncols, yf, q8.get(), stride_col_y, nb, V, up.get(), nullptr, thr.get(), hs_nsm(device), stream, tu);
    CUDA_CHECK(cudaEventRecord(ev[0], stream));
    for (int r = 0; r < HS_TIME_REPS; r++) {
        mul_mat_image_run(tmp, path, w, x.get(), q8.get(), K, ncols, ref.get());
    }
    CUDA_CHECK(cudaEventRecord(ev[1], stream));
    for (int r = 0; r < HS_TIME_REPS; r++) {
        hs_run_screen(h, ncols, yf, q8.get(), stride_col_y, nb, V, up.get(), nullptr, thr.get(), hs_nsm(device), stream, tu);
    }
    CUDA_CHECK(cudaEventRecord(ev[2], stream));
    CUDA_CHECK(cudaEventSynchronize(ev[2]));
    float t_up = 0.0f, t_screen = 0.0f;
    CUDA_CHECK(cudaEventElapsedTime(&t_up, ev[0], ev[1]));
    CUDA_CHECK(cudaEventElapsedTime(&t_screen, ev[1], ev[2]));
    for (cudaEvent_t & e : ev) {
        CUDA_CHECK(cudaEventDestroy(e));
    }
    const bool fast = t_screen <= HS_FAST_SHARE*t_up;
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: head.screen %s for %d columns: screen pass %.0f us, upstream head %.0f us\n",
            fast ? "timed" : "refused", ncols, 1000.0f*t_screen/HS_TIME_REPS, 1000.0f*t_up/HS_TIME_REPS);
    }
    return fast;
}

#endif // LOCALAI_EXT_CUDA: the 5-bit planes, the screens and the few-row exact pass are not built for HIP

// LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS_MAX, a development selector for measurements: the widest step the screen takes
// without a forced node (1 to 8, default 8)
int hs_rows_max() {
    static const int m = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS_MAX");
        const int n = v != nullptr && *v != '\0' ? std::atoi(v) : HS_MAX_COLS;
        return n < 1 ? 1 : n > HS_MAX_COLS ? HS_MAX_COLS : n;
    }();
    return m;
}

bool hs_shape_ok(const ggml_tensor * op, const bool force) {
    const ggml_tensor * w = op->src[0];
    const ggml_tensor * x = op->src[1];
    if (w == nullptr || x == nullptr || w->type != GGML_TYPE_Q8_0 || x->type != GGML_TYPE_F32 || op->type != GGML_TYPE_F32) {
        return false;
    }
    const int64_t K = w->ne[0];
    if (K % 256 != 0 || K/QK8_0 > HS_MAX_BLOCKS || w->ne[2] != 1 || w->ne[3] != 1 || w->nb[0] != sizeof(block_q8_0) ||
            w->nb[1] != (size_t) (K/QK8_0)*sizeof(block_q8_0) || w->extra != nullptr) {
        return false;
    }
    if (x->ne[0] != K || x->ne[1] < 1 || x->ne[1] > HS_MAX_COLS || x->ne[2] != 1 || x->ne[3] != 1 || !ggml_is_contiguous(x)) {
        return false;
    }
    if (op->ne[0] != w->ne[1] || op->ne[1] != x->ne[1] || !ggml_is_contiguous(op)) {
        return false;
    }
#ifndef LOCALAI_EXT_CUDA
    if (x->ne[1] != 1) {
        return false; // HIP: a step of 1 row (the sketch)
    }
#endif
    // a head that is small enough to read does not need a screen. 2 to 8 columns, and the verify rows of speculative
    // decoding, take it with localai_ext_head_screen_rows only (the tensor-core screen, see hs_rows_ok); with the screen of a
    // warp per row 2 or more columns measured slower than the upstream head on Jetson Thor
    const bool rows = (localai_ext_get_params(op).flags & LOCALAI_EXT_HEAD_SCREEN_ROWS) != 0;
    return force || (w->ne[1] >= 32768 && (x->ne[1] == 1 || rows) && x->ne[1] <= hs_rows_max());
}

// the head entry of w on the device, built if needed (the lock is held); nullptr when it has no planes
hs_head * hs_get(const int device, const ggml_tensor * w, const bool force, const bool build) {
    for (hs_head & h : hs_heads) {
        if (h.device == device && h.w == w->data && h.n_embd == w->ne[0] && h.n_vocab == w->ne[1]) {
            return h.ok ? &h : nullptr;
        }
    }
    if (!build) {
        return nullptr;
    }
    hs_head h;
    h.device  = device;
    h.w       = w->data;
    h.n_embd  = w->ne[0];
    h.n_vocab = w->ne[1];
    h.nb1     = w->nb[1];
    h.ok      = hs_build(h, w, force);
    hs_heads.push_back(h);
    return h.ok ? &hs_heads.back() : nullptr;
}

// the warps of the exact pass for this step width, checked once; -1 refused (the lock is held)
int hs_warps(hs_head & h, const ggml_tensor * w, const int ncols) {
    if (h.nw[ncols] == 0) {
        h.nw[ncols] = hs_check(h, w, ncols);
    }
    return h.nw[ncols];
}

#ifndef LOCALAI_EXT_CUDA
// HIP: an AMD GPU with a wave of 32 lanes (the tiles of the sketch are 32 rows). The sketch is the only form of the node
// here, so the node needs its switch (localai_ext_head_sketch, or the test flag); localai_ext_head_screen 0 turns it off too.
bool hs_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !GGML_CUDA_CC_IS_AMD(localai_ext_adapter::cc_of(device)) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE) {
        return false;
    }
    return force || (localai_ext::head_screen_mode() != 0 && localai_ext::head_sketch_mode() == 1);
}
#else
bool hs_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE || localai_ext_adapter::cc_of(device) < GGML_CUDA_CC_AMPERE) {
        return false;
    }
    const int mode = localai_ext::head_screen_mode();
    return force || mode == 1 || (mode == -1 && localai_dev::auto_ext_head_screen(localai_dev_props(device)));
}
#endif

// localai_ext_head_screen_rows: steps of 2 to 8 rows and the verify rows of speculative decoding (the node has the flag
// LOCALAI_EXT_HEAD_SCREEN_ROWS). Needs the head screen itself (hs_device_ok) as well.
bool hs_rows_ok(const int device, const bool force) {
    const int mode = localai_ext::head_screen_rows_mode();
    return force || mode == 1 || (mode == -1 && localai_dev::auto_ext_head_screen_rows(localai_dev_props(device)));
}

} // namespace

bool localai_ext_cuda_head_screen_supported(const ggml_tensor * op) {
#ifdef LOCALAI_EXT_CUDA
    return hs_shape_ok(op, true);
#else
    return hs_shape_ok(op, true) && hsk_wanted(op); // HIP: the node is the sketch
#endif
}

bool localai_ext_cuda_head_screen_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_get_params(op).flags & LOCALAI_EXT_HEAD_SCREEN_FORCE) != 0;
    // the weight must hold its data here (the planes are made from it); supported() is also asked before allocation
    if (!hs_device_ok(device, force) || !hs_shape_ok(op, force) || op->src[0]->data == nullptr) {
        return false;
    }
#ifdef LOCALAI_EXT_CUDA
    if ((localai_ext_get_params(op).flags & LOCALAI_EXT_HEAD_SCREEN_ROWS) != 0 && !hs_rows_ok(device, force)) {
        return false;
    }
#else
    // HIP: no verify rows (the node of a step of 1 row only), and only when the sketch is wanted
    if ((localai_ext_get_params(op).flags & LOCALAI_EXT_HEAD_SCREEN_ROWS) != 0 || !hsk_wanted(op)) {
        return false;
    }
#endif
    std::lock_guard<std::mutex> lock(hs_mutex);
    hs_head * h = hs_get(device, op->src[0], force, true);
    const int ncols = (int) op->src[1]->ne[1];
    if (h == nullptr || hs_warps(*h, op->src[0], ncols) <= 0) {
        return false;
    }
    if (ncols == 1 && h->sk_state == 0 && hsk_wanted(op)) {
        h->sk_state = hsk_build_head(*h, op->src[0]);
    }
#ifndef LOCALAI_EXT_CUDA
    return h->sk_state == 1; // HIP: without the sketch there is no screen
#else
    // a forced node (the op tests) takes every width the load check accepts
    if (force || ncols == 1) {
        return true;
    }
    if (h->fast[ncols] == 0) {
        h->fast[ncols] = hs_timed_fast(*h, op->src[0], ncols) ? 1 : -1;
    }
    return h->fast[ncols] > 0;
#endif
}

#ifdef LOCALAI_EXT_CUDA

void localai_ext_cuda_head_screen(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    using namespace localai_ext_adapter;
    const ggml_tensor * w = dst->src[0];
    const ggml_tensor * x = dst->src[1];
    const int     ncols = (int) x->ne[1];
    const int64_t K = w->ne[0], V = w->ne[1];
    const int64_t Kp = GGML_PAD(K, MATRIX_ROW_PADDING);
    const int     nb = (int) (K/QK8_0);
    cudaStream_t  stream = ctx.stream();

    int nw = -1;
    hs_head head;
    {
        std::lock_guard<std::mutex> lock(hs_mutex);
        cudaStreamCaptureStatus cap = cudaStreamCaptureStatusNone;
        CUDA_CHECK(cudaStreamIsCapturing(stream, &cap));
        // a graph that is captured does not build planes or run the load check (both wait for the device)
        const bool idle = cap == cudaStreamCaptureStatusNone;
        hs_head * h = hs_get(ctx.device, w, true, idle);
        if (h != nullptr && (h->nw[ncols] != 0 || idle)) {
            nw = hs_warps(*h, w, ncols);
            if (idle && ncols == 1 && nw > 0 && h->sk_state == 0 && hsk_wanted(dst)) {
                h->sk_state = hsk_build_head(*h, w);
            }
            head = *h;
        }
        ggml_cuda_set_device(ctx.device);
    }
    if (nw <= 0) {
        // no planes or a refused width: the upstream head
        mul_mat_plain(ctx, w, (const float *) x->data, K, ncols, (float *) dst->data);
        return;
    }

    const bool few = nw == HS_NW_FEW;
    const mm_path path = few ? mm_path::mmq_few : mm_path::mmvq;
    // the image of the input the upstream kernel of this width reads: the q8_1 blocks of the mat-vec, or the fragments of
    // the few-row MMQ
    const void * q8 = few ? nullptr : localai_ext_q8_few_mmvq(ctx, x, Kp);
    ggml_cuda_pool_alloc<char> q8_own(ctx.pool());
    if (q8 == nullptr) {
        q8_own.alloc(mul_mat_image_bytes(path, GGML_TYPE_Q8_0, K, ncols));
        mul_mat_image_quantize(ctx, path, GGML_TYPE_Q8_0, (const float *) x->data, q8_own.get(), K, ncols);
        q8 = q8_own.get();
    }

    // the thresholds, then the length of the row list, then the length of the tile list
    ggml_cuda_pool_alloc<unsigned> thr(ctx.pool(), HS_MAX_COLS + 2);
    ggml_cuda_pool_alloc<int>      list(ctx.pool(), (size_t) V);
    const int64_t n_tiles = (V + HS_TILE - 1)/HS_TILE;
    // localai_ext_head_sketch: a step of 1 row reads the 2-bit sketch in place of the planes (a probabilistic bound)
    const bool    sketch  = ncols == 1 && !few && head.sk_state == 1 && hsk_wanted(dst);
    const bool    mma     = !sketch && (few || hs_use_mma(ncols));
    ggml_cuda_pool_alloc<int>      tiles(ctx.pool(), mma || few ? (size_t) n_tiles : 1);
    ggml_cuda_pool_alloc<float>    tile_up(ctx.pool(), mma ? (size_t) n_tiles*ncols : 1);
    int * count  = (int *) (thr.get() + HS_MAX_COLS);
    int * tcount = (int *) (thr.get() + HS_MAX_COLS + 1);
    CUDA_CHECK(cudaMemsetAsync(thr.get(), 0, (HS_MAX_COLS + 2)*sizeof(unsigned), stream));

    float * out = (float *) dst->data;
    const int nsm = hs_nsm(ctx.device);
    if (sketch) {
        ggml_cuda_pool_alloc<float> q(ctx.pool(), hsk_query_floats(K));
        hsk_run(head, (const block_q8_1 *) q8, q.get(), out, nullptr, thr.get(), nsm, stream);
    } else {
        hs_run_screen(head, ncols, few ? HS_Y_FEW : HS_Y_MMVQ, q8, few ? 0 : (int) (Kp/QK8_1), nb, V, out, nullptr, thr.get(), nsm, stream,
            mma ? tile_up.get() : nullptr);
    }
    if (mma) {
        hs_mark_tiles<<<(unsigned) ((n_tiles + 255)/256), 256, 0, stream>>>(tile_up.get(), thr.get(), ncols, n_tiles, V, list.get(), count,
            tiles.get(), tcount);
    } else {
        hs_mark<<<nsm*8, 256, 0, stream>>>(out, thr.get(), ncols, V, list.get(), count, few ? tiles.get() : nullptr, tcount);
    }
    CUDA_CHECK(cudaGetLastError());
    if (few) {
        hs_launch_exact_few(ncols, w, (const int4 *) q8, tiles.get(), tcount, out, nsm*HS_EXACT_PER_SM, stream);
    } else {
        hs_launch_exact(nw, ncols, w->data, (int64_t) (w->nb[1]/sizeof(block_q8_0)), (const block_q8_1 *) q8, (int) (Kp/QK8_1), nb,
            list.get(), count, V, out, nsm*HS_EXACT_PER_SM, stream);
    }

    if (hs_stats_on()) {
        hs_stats * st = hs_stats_device();
        if (st != nullptr) {
            hs_count_stats<<<1, 1, 0, stream>>>(count, st);
            CUDA_CHECK(cudaGetLastError());
            if (hs_check_on()) {
                ggml_cuda_pool_alloc<float>    ref(ctx.pool(), (size_t) V*ncols);
                ggml_cuda_pool_alloc<unsigned> keys(ctx.pool(), 2*HS_MAX_COLS);
                mul_mat_image_run(ctx, path, w, (const float *) x->data, q8, K, ncols, ref.get());
                CUDA_CHECK(cudaMemsetAsync(keys.get(), 0, 2*HS_MAX_COLS*sizeof(unsigned), stream));
                hs_col_max<<<dim3(64, ncols), 256, 0, stream>>>(out, ref.get(), V, keys.get());
                hs_check_step<<<dim3(64, ncols), 256, 0, stream>>>(out, ref.get(), V, keys.get(), st);
                CUDA_CHECK(cudaGetLastError());
            }
        }
    }
}

#else // HIP: the sketch of a step of 1 row and the exact pass over the rows it keeps

void localai_ext_cuda_head_screen(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    using namespace localai_ext_adapter;
    const ggml_tensor * w = dst->src[0];
    const ggml_tensor * x = dst->src[1];
    const int64_t K = w->ne[0], V = w->ne[1];
    const int64_t Kp = GGML_PAD(K, MATRIX_ROW_PADDING);
    const int     nb = (int) (K/QK8_0);
    cudaStream_t  stream = ctx.stream();

    int nw = -1;
    hs_head head;
    {
        std::lock_guard<std::mutex> lock(hs_mutex);
        hipStreamCaptureStatus cap = hipStreamCaptureStatusNone;
        CUDA_CHECK(hipStreamIsCapturing(stream, &cap));
        // a graph that is captured does not build the sketch or run the load check (both wait for the device)
        const bool idle = cap == hipStreamCaptureStatusNone;
        hs_head * h = hs_get(ctx.device, w, true, idle);
        if (h != nullptr && (h->nw[1] != 0 || idle)) {
            nw = hs_warps(*h, w, 1);
            if (idle && nw > 0 && h->sk_state == 0 && hsk_wanted(dst)) {
                h->sk_state = hsk_build_head(*h, w);
            }
            head = *h;
        }
        ggml_cuda_set_device(ctx.device);
    }
    if (nw <= 0 || head.sk_state != 1 || !hsk_wanted(dst)) {
        // no sketch or a refused head: the upstream head
        mul_mat_plain(ctx, w, (const float *) x->data, K, 1, (float *) dst->data);
        return;
    }

    const mm_path path = mm_path::mmvq;
    ggml_cuda_pool_alloc<char> q8_own(ctx.pool());
    q8_own.alloc(mul_mat_image_bytes(path, GGML_TYPE_Q8_0, K, 1));
    mul_mat_image_quantize(ctx, path, GGML_TYPE_Q8_0, (const float *) x->data, q8_own.get(), K, 1);

    // the threshold, then the length of the row list
    ggml_cuda_pool_alloc<unsigned> thr(ctx.pool(), HS_MAX_COLS + 2);
    ggml_cuda_pool_alloc<int>      list(ctx.pool(), (size_t) V);
    int * count  = (int *) (thr.get() + HS_MAX_COLS);
    int * tcount = (int *) (thr.get() + HS_MAX_COLS + 1);
    CUDA_CHECK(cudaMemsetAsync(thr.get(), 0, (HS_MAX_COLS + 2)*sizeof(unsigned), stream));

    float * out = (float *) dst->data;
    const int nsm = hs_nsm(ctx.device);
    ggml_cuda_pool_alloc<float> q(ctx.pool(), hsk_query_floats(K));
    hsk_run(head, (const block_q8_1 *) q8_own.get(), q.get(), out, nullptr, thr.get(), nsm, stream);
    hs_mark<<<nsm*8, 256, 0, stream>>>(out, thr.get(), 1, V, list.get(), count, nullptr, tcount);
    CUDA_CHECK(cudaGetLastError());
    hs_launch_exact(nw, 1, w->data, (int64_t) (w->nb[1]/sizeof(block_q8_0)), (const block_q8_1 *) q8_own.get(), (int) (Kp/QK8_1), nb,
        list.get(), count, V, out, nsm*HS_EXACT_PER_SM, stream);

    if (hs_stats_on()) {
        hs_stats * st = hs_stats_device();
        if (st != nullptr) {
            hs_count_stats<<<1, 1, 0, stream>>>(count, st);
            CUDA_CHECK(cudaGetLastError());
            if (hs_check_on()) {
                ggml_cuda_pool_alloc<float>    ref(ctx.pool(), (size_t) V);
                ggml_cuda_pool_alloc<unsigned> keys(ctx.pool(), 2*HS_MAX_COLS);
                mul_mat_image_run(ctx, path, w, (const float *) x->data, q8_own.get(), K, 1, ref.get());
                CUDA_CHECK(cudaMemsetAsync(keys.get(), 0, 2*HS_MAX_COLS*sizeof(unsigned), stream));
                hs_col_max<<<dim3(64, 1), 256, 0, stream>>>(out, ref.get(), V, keys.get());
                hs_check_step<<<dim3(64, 1), 256, 0, stream>>>(out, ref.get(), V, keys.get(), st);
                CUDA_CHECK(cudaGetLastError());
            }
        }
    }
}

#endif

// a CUDA buffer is freed: the planes of the heads that lived in it go with it
void localai_ext_cuda_head_screen_forget(const void * base, const size_t size) {
    if (base == nullptr || size == 0) {
        return;
    }
    std::lock_guard<std::mutex> lock(hs_mutex);
    const char * lo = (const char *) base;
    const char * hi = lo + size;
    for (size_t i = 0; i < hs_heads.size();) {
        hs_head & h = hs_heads[i];
        if ((const char *) h.w >= lo && (const char *) h.w < hi) {
            if (h.planes != nullptr) {
                ggml_cuda_set_device(h.device);
                CUDA_CHECK(cudaFree(h.planes));
            }
            if (h.sk != nullptr) {
                ggml_cuda_set_device(h.device);
                CUDA_CHECK(cudaFree(h.sk));
            }
            hs_heads.erase(hs_heads.begin() + (std::ptrdiff_t) i);
        } else {
            i++;
        }
    }
}

const char * localai_ext_cuda_head_screen_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return hs_device_ok(device, false) ? "on" : "off";
}

const char * localai_ext_cuda_head_screen_rows_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return hs_device_ok(device, false) && hs_rows_ok(device, false) ? "on" : "off";
}

const char * localai_ext_cuda_head_sketch_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count ||
            !(localai_ext_adapter::is_nvidia(device) || GGML_CUDA_CC_IS_AMD(localai_ext_adapter::cc_of(device)))) {
        return "not_used";
    }
    return hs_device_ok(device, false) && localai_ext::head_sketch_mode() == 1 ? "on" : "off";
}

#else // MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_cuda_head_screen_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

bool localai_ext_cuda_head_screen_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_head_screen(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.head.screen is not available on this backend");
}

void localai_ext_cuda_head_screen_forget(const void * base, const size_t size) {
    GGML_UNUSED(base);
    GGML_UNUSED(size);
}

const char * localai_ext_cuda_head_screen_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_head_screen_rows_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_head_sketch_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA || LOCALAI_EXT_HIP_HEAD
