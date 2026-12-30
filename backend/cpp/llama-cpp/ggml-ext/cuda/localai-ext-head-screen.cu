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
// The planes are made once per head from its Q8_0 values (a copy of the top bits, no new rounding) and live until the
// buffer of the weights is freed: n_vocab * row bytes, 350 MB with 5 bits and 413 MB with 6 bits for the head of
// Qwen4-35B-A3B. The model builder asks for them only when the free memory holds them and 1 GiB more.
//
// The load check (once per head and step width, at the first graph that asks): on a random input it runs the upstream
// mat-vec over the whole head and the exact kernel over every row, with 1, 2, 4 and 8 warps, and takes the warp count
// whose results have the same bits for every row; it also checks that every upstream value lies within its bounds.
// When no count matches, or a bound fails, the node is refused for that step width and the upstream head runs.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <mutex>
#include <vector>

#ifdef LOCALAI_EXT_CUDA

namespace {

constexpr int HS_MAX_COLS      = LOCALAI_EXT_HEAD_SCREEN_MAX_COLS;
constexpr int HS_SCREEN_WARPS  = 8;    // warps of a block of the screen kernel
constexpr int HS_MAX_BLOCKS    = 128;  // blocks of 32 values per row (rows up to 4096 values)
constexpr int HS_EXACT_PER_SM  = 4;    // blocks of the exact kernel per SM
constexpr float HS_MARGIN      = 127.0f/4096.0f; // times sum |d_w d_x| sum |a|: the float rounding of bounds and exact pass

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
    int          nw[HS_MAX_COLS + 1] = {}; // per step width: the warps of the upstream mat-vec, 0 not checked yet, -1 refused
};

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

// every value becomes minus infinity; a row whose upper bound reaches the threshold of a column goes to the list
__global__ void hs_mark(float * dst, const unsigned * thr, const int ncols, const int64_t n_rows, int * list, int * count) {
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
        const unsigned mask = __ballot_sync(0xffffffffu, keep);
        if (mask == 0) {
            continue;
        }
        const int lane = threadIdx.x % WARP_SIZE;
        int base = 0;
        if (lane == __ffs(mask) - 1) {
            base = atomicAdd(count, __popc(mask));
        }
        base = __shfl_sync(0xffffffffu, base, __ffs(mask) - 1);
        if (keep) {
            list[base + __popc(mask & ((1u << lane) - 1u))] = (int) r;
        }
    }
}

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

// ---- launches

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

void hs_launch_exact(const int nw, const int ncols, const void * vx, const int64_t stride_row_x, const block_q8_1 * y,
        const int stride_col_y, const int blocks_per_row_x, const int * list, const int * count, const int64_t n_rows, float * dst,
        const int grid, cudaStream_t stream) {
#define HS_EXACT_CALL(NW, NC) hs_exact<NW, NC><<<grid, dim3(WARP_SIZE, NW, 1), 0, stream>>>(vx, stride_row_x, y, stride_col_y, blocks_per_row_x, list, count, n_rows, dst)
#define HS_EXACT_NW(NC) switch (nw) { case 1: HS_EXACT_CALL(1, NC); break; case 2: HS_EXACT_CALL(2, NC); break; \
        case 4: HS_EXACT_CALL(4, NC); break; case 8: HS_EXACT_CALL(8, NC); break; default: GGML_ABORT("localai.head.screen: %d warps", nw); }
    switch (ncols) {
        case 1: HS_EXACT_NW(1) break;
        case 2: HS_EXACT_NW(2) break;
        case 3: HS_EXACT_NW(3) break;
        case 4: HS_EXACT_NW(4) break;
        case 5: HS_EXACT_NW(5) break;
        case 6: HS_EXACT_NW(6) break;
        case 7: HS_EXACT_NW(7) break;
        case 8: HS_EXACT_NW(8) break;
        default: GGML_ABORT("localai.head.screen: %d columns", ncols);
    }
#undef HS_EXACT_NW
#undef HS_EXACT_CALL
    CUDA_CHECK(cudaGetLastError());
}

int hs_nsm(const int device) {
    return ggml_cuda_info().devices[device].nsm;
}

// the planes of a head on a device (the lock is held). False: no planes.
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

// The load check of one step width: the warps of the upstream mat-vec for this head, or -1 (the lock is held)
int hs_check(const hs_head & h, const ggml_tensor * w, const int ncols) {
    using namespace localai_ext_adapter;
    const int device = h.device;
    if (mul_mat_path(w, ncols, device) != mm_path::mmvq) {
        if (localai_ext::trace()) {
            fprintf(stderr, "localai-ext: head.screen refused for %d columns: the upstream head does not take the mat-vec\n", ncols);
        }
        return -1;
    }
    ggml_cuda_set_device(device);
    ggml_backend_cuda_context tmp(device);
    cudaStream_t stream = tmp.stream();
    const int64_t K = w->ne[0], V = w->ne[1];
    const int64_t Kp = GGML_PAD(K, MATRIX_ROW_PADDING);
    const int nb = (int) (K/QK8_0);

    ggml_cuda_pool_alloc<float> x(tmp.pool(), (size_t) K*ncols);
    ggml_cuda_pool_alloc<char>  q8(tmp.pool(), mul_mat_image_bytes(mm_path::mmvq, GGML_TYPE_Q8_0, K, ncols));
    ggml_cuda_pool_alloc<float> ref(tmp.pool(), (size_t) V*ncols);
    ggml_cuda_pool_alloc<float> out(tmp.pool(), (size_t) V*ncols);
    ggml_cuda_pool_alloc<float> lo(tmp.pool(), (size_t) V*ncols);
    ggml_cuda_pool_alloc<unsigned> thr(tmp.pool(), HS_MAX_COLS);
    ggml_cuda_pool_alloc<unsigned long long> bad(tmp.pool(), 1);

    hs_fill_input<<<(unsigned) ((K*ncols + 255)/256), 256, 0, stream>>>(x.get(), K*ncols, 0x9e3779b9u + (uint32_t) ncols);
    CUDA_CHECK(cudaGetLastError());
    mul_mat_image_quantize(tmp, mm_path::mmvq, GGML_TYPE_Q8_0, x.get(), q8.get(), K, ncols);
    mul_mat_image_run(tmp, mm_path::mmvq, w, x.get(), q8.get(), K, ncols, ref.get());

    const int blocks = std::min<int64_t>((V*ncols + 255)/256, 1024);
    unsigned long long n_bad = 0;

    // the bounds hold for every upstream value
    CUDA_CHECK(cudaMemsetAsync(thr.get(), 0, HS_MAX_COLS*sizeof(unsigned), stream));
    CUDA_CHECK(cudaMemsetAsync(bad.get(), 0, sizeof(unsigned long long), stream));
    if (h.bits == 5) {
        hs_launch_screen<5>(ncols, h.planes, h.row_bytes, (const block_q8_1 *) q8.get(), (int) (Kp/QK8_1), nb, V, out.get(), lo.get(), thr.get(), hs_nsm(device), stream);
    } else {
        hs_launch_screen<6>(ncols, h.planes, h.row_bytes, (const block_q8_1 *) q8.get(), (int) (Kp/QK8_1), nb, V, out.get(), lo.get(), thr.get(), hs_nsm(device), stream);
    }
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

    // the exact kernel over every row with the bits of the upstream mat-vec
    const int grid = hs_nsm(device)*HS_EXACT_PER_SM;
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
    // a head that is small enough to read does not need a screen; 2 or more columns measured slower than the upstream
    // head on Jetson Thor (the screen time grows with each column), so only a forced node takes them
    return force || (w->ne[1] >= 32768 && x->ne[1] == 1);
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

bool hs_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE || localai_ext_adapter::cc_of(device) < GGML_CUDA_CC_AMPERE) {
        return false;
    }
    const int mode = localai_ext::head_screen_mode();
    return force || mode == 1 || (mode == -1 && localai_dev::auto_ext_head_screen(localai_dev_props(device)));
}

} // namespace

bool localai_ext_cuda_head_screen_supported(const ggml_tensor * op) {
    return hs_shape_ok(op, true);
}

bool localai_ext_cuda_head_screen_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_get_params(op).flags & LOCALAI_EXT_HEAD_SCREEN_FORCE) != 0;
    // the weight must hold its data here (the planes are made from it); supported() is also asked before allocation
    if (!hs_device_ok(device, force) || !hs_shape_ok(op, force) || op->src[0]->data == nullptr) {
        return false;
    }
    std::lock_guard<std::mutex> lock(hs_mutex);
    hs_head * h = hs_get(device, op->src[0], force, true);
    return h != nullptr && hs_warps(*h, op->src[0], (int) op->src[1]->ne[1]) > 0;
}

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
            head = *h;
        }
        ggml_cuda_set_device(ctx.device);
    }
    if (nw <= 0) {
        // no planes or a refused width: the upstream head
        mul_mat_plain(ctx, w, (const float *) x->data, K, ncols, (float *) dst->data);
        return;
    }

    // the q8_1 image of the input, the one the upstream mat-vec reads
    const void * q8 = localai_ext_q8_few_mmvq(ctx, x, Kp);
    ggml_cuda_pool_alloc<char> q8_own(ctx.pool());
    if (q8 == nullptr) {
        q8_own.alloc(mul_mat_image_bytes(mm_path::mmvq, GGML_TYPE_Q8_0, K, ncols));
        mul_mat_image_quantize(ctx, mm_path::mmvq, GGML_TYPE_Q8_0, (const float *) x->data, q8_own.get(), K, ncols);
        q8 = q8_own.get();
    }

    ggml_cuda_pool_alloc<unsigned> thr(ctx.pool(), HS_MAX_COLS + 1); // the thresholds, then the length of the list
    ggml_cuda_pool_alloc<int>      list(ctx.pool(), (size_t) V);
    int * count = (int *) (thr.get() + HS_MAX_COLS);
    CUDA_CHECK(cudaMemsetAsync(thr.get(), 0, (HS_MAX_COLS + 1)*sizeof(unsigned), stream));

    float * out = (float *) dst->data;
    const int nsm = hs_nsm(ctx.device);
    if (head.bits == 5) {
        hs_launch_screen<5>(ncols, head.planes, head.row_bytes, (const block_q8_1 *) q8, (int) (Kp/QK8_1), nb, V, out, nullptr, thr.get(), nsm, stream);
    } else {
        hs_launch_screen<6>(ncols, head.planes, head.row_bytes, (const block_q8_1 *) q8, (int) (Kp/QK8_1), nb, V, out, nullptr, thr.get(), nsm, stream);
    }
    hs_mark<<<nsm*8, 256, 0, stream>>>(out, thr.get(), ncols, V, list.get(), count);
    CUDA_CHECK(cudaGetLastError());
    hs_launch_exact(nw, ncols, w->data, (int64_t) (w->nb[1]/sizeof(block_q8_0)), (const block_q8_1 *) q8, (int) (Kp/QK8_1), nb,
        list.get(), count, V, out, nsm*HS_EXACT_PER_SM, stream);

    if (hs_stats_on()) {
        hs_stats * st = hs_stats_device();
        if (st != nullptr) {
            hs_count_stats<<<1, 1, 0, stream>>>(count, st);
            CUDA_CHECK(cudaGetLastError());
            if (hs_check_on()) {
                ggml_cuda_pool_alloc<float>    ref(ctx.pool(), (size_t) V*ncols);
                ggml_cuda_pool_alloc<unsigned> keys(ctx.pool(), 2*HS_MAX_COLS);
                mul_mat_image_run(ctx, mm_path::mmvq, w, (const float *) x->data, q8, K, ncols, ref.get());
                CUDA_CHECK(cudaMemsetAsync(keys.get(), 0, 2*HS_MAX_COLS*sizeof(unsigned), stream));
                hs_col_max<<<dim3(64, ncols), 256, 0, stream>>>(out, ref.get(), V, keys.get());
                hs_check_step<<<dim3(64, ncols), 256, 0, stream>>>(out, ref.get(), V, keys.get(), st);
                CUDA_CHECK(cudaGetLastError());
            }
        }
    }
}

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

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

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

#endif // LOCALAI_EXT_CUDA
