// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: each row of block scores read once and selected in shared memory, and the kept blocks emitted in ascending order
// through a per-block mark, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code
// of it).
//
// localai.qsa.pick and localai.qsa.mask on CUDA: the block selection of the sparse attention of Qwen4 for a prompt batch
// (see localai-ext-qsa.h). The upstream graph runs it as
//
//   ggml_top_k (radix select: init, 4 x histogram + select, gather; every pass reads the whole score matrix)
//   ggml_internal_top_k_rows I32 and F16 (each marks the picks of a group again and writes its output)
//
// about 12 kernels and 5 reads of the score matrix. This file runs two kernels:
//
//   1. localai_ext_qsa_pick_kernel, one block per group of n_group rows: each row is read once into shared memory as
//      ordered keys, an exact radix select of 8 bits a pass in shared memory finds the n_top-th largest key, the keys
//      above it and the first ties at it in column order mark the row's bit of their block; then the marked blocks
//      are listed in ascending block order with their cells, the own cells of each row follow, then the padding: the
//      list of the upstream I32 node, and for each entry the bits of the rows that see it.
//   2. localai_ext_qsa_mask_kernel expands the bits to the F16 mask of the upstream F16 node.
//
// The selection is the one of the upstream radix select (top-k.cu): the threshold is the n_top-th largest ordered key,
// every key above it is kept, and of the keys equal to it the lowest columns. The marks and the lists follow the
// upstream grouped kernel (top-k-mask.cu) entry for entry. The output has the bits of the upstream nodes (test
// LOCALAI_QSA_PICK_EXACT). Exactness class: EXACT.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>

// hook H15 in fattn-common.cuh (it declares them there too: localai-ext.h does not know cudaStream_t)
const int * localai_ext_cuda_qsa_kv_max(const ggml_tensor * mask);
void localai_ext_cuda_qsa_kv_max_fill(const int * src, int * dst, int n_tiles, int n_seq, int ncols1, cudaStream_t stream);

#ifdef LOCALAI_EXT_CUDA

static constexpr int EXT_QSA_NT = 512; // threads of the pick kernel

// the order of top_k_float_to_ordered in top-k.cu: a larger float has a larger key
static __device__ __forceinline__ uint32_t localai_ext_qsa_key(const float v) {
    const uint32_t bits = __float_as_uint(v);
    const uint32_t mask = (uint32_t) (-(int32_t) (bits >> 31)) | 0x80000000U;
    return bits ^ mask;
}

// the key of a score that is > -inf and not NaN: the upstream kernels keep a pick only when its score is > -inf
static __device__ __forceinline__ bool localai_ext_qsa_live(const uint32_t key) {
    return key > 0x007fffffU && key <= 0xff800000U; // above the key of -inf, at most the key of +inf
}

static __device__ __forceinline__ int localai_ext_qsa_cell(const int32_t c, const int n_kv) {
    return c >= 0 && c < n_kv ? c : -1;
}

template <int NT>
static __global__ void __launch_bounds__(NT) localai_ext_qsa_pick_kernel(
        const float * __restrict__ score, const int32_t * __restrict__ blocks, const int32_t * __restrict__ extra,
        int32_t * __restrict__ list_all, uint8_t * __restrict__ bytes_all, int32_t * __restrict__ kv_max,
        const int n_pool, const int T, const int n_top, const int n_blk, const int n_extra, const int n_kv,
        const int n_res, const int n_group,
        const int64_t ss1, const int64_t sb0, const int64_t sb1, const int64_t se0, const int64_t se1) {
    constexpr int NW = NT / WARP_SIZE;
    extern __shared__ uint32_t localai_ext_qsa_smem[];
    uint32_t * keys    = localai_ext_qsa_smem;
    uint8_t  * rows_of = (uint8_t *) (keys + n_pool);

    __shared__ int      hist[256];
    __shared__ int      warp_count[NW];
    __shared__ uint32_t s_prefix;
    __shared__ int      s_rank;
    __shared__ int      s_last[LOCALAI_EXT_QSA_MAX_GROUP];

    const int tid  = threadIdx.x;
    const int lane = tid % WARP_SIZE;
    const int warp = tid / WARP_SIZE;
    const int g    = blockIdx.x;

    for (int c = tid; c < n_pool; c += NT) {
        rows_of[c] = 0;
    }
    if (tid < LOCALAI_EXT_QSA_MAX_GROUP) {
        s_last[tid] = -1;
    }

    // the exclusive position of this thread among the threads of the block whose flag is set, and their count
    auto block_scan = [&](const bool flag, int & before, int & total) {
        const unsigned ballot = __ballot_sync(0xffffffffu, flag);
        if (lane == 0) {
            warp_count[warp] = __popc(ballot);
        }
        __syncthreads();
        before = 0;
        total  = 0;
        for (int w = 0; w < NW; ++w) {
            before += w < warp ? warp_count[w] : 0;
            total  += warp_count[w];
        }
        before += __popc(ballot & ((1u << lane) - 1u));
        __syncthreads();
    };

    for (int j = 0; j < n_group; ++j) {
        const int i1 = g*n_group + j;
        if (i1 >= T) {
            break;
        }
        const uint8_t bit = (uint8_t) (1u << j);
        const float * row = score + (int64_t) i1*ss1;
        for (int c = tid; c < n_pool; c += NT) {
            keys[c] = localai_ext_qsa_key(row[c]);
        }
        __syncthreads();

        if (n_top >= n_pool) {
            // every block is a pick
            for (int c = tid; c < n_pool; c += NT) {
                if (localai_ext_qsa_live(keys[c])) {
                    rows_of[c] |= bit;
                }
            }
            __syncthreads();
            continue;
        }

        // the radix select of top_k_radix_cuda, 8 bits a pass from the top
        uint32_t prefix = 0;
        uint32_t pmask  = 0;
        int      rank   = n_top;
        for (int shift = 24; shift >= 0; shift -= 8) {
            if (tid < 256) {
                hist[tid] = 0;
            }
            __syncthreads();
            for (int c = tid; c < n_pool; c += NT) {
                const uint32_t k = keys[c];
                if ((k & pmask) == prefix) {
                    atomicAdd(&hist[(k >> shift) & 255], 1);
                }
            }
            __syncthreads();
            if (warp == 0) {
                // lane l holds bins 255 - 8l down to 248 - 8l; the bin where the count from the top reaches the rank
                const int hi = 255 - 8*lane;
                int s = 0;
#pragma unroll
                for (int b = 0; b < 8; ++b) {
                    s += hist[hi - b];
                }
                int incl = s;
#pragma unroll
                for (int o = 1; o < WARP_SIZE; o <<= 1) {
                    const int y = __shfl_up_sync(0xffffffffu, incl, o);
                    if (lane >= o) {
                        incl += y;
                    }
                }
                const int excl = incl - s;
                if (excl < rank && rank <= incl) {
                    int r = rank - excl;
                    int bin = hi - 7;
                    for (int b = 0; b < 8; ++b) {
                        const int h = hist[hi - b];
                        if (h >= r || b == 7) {
                            bin = hi - b;
                            break;
                        }
                        r -= h;
                    }
                    s_prefix = prefix | ((uint32_t) bin << shift);
                    s_rank   = r;
                }
            }
            __syncthreads();
            prefix = s_prefix;
            rank   = s_rank;
            pmask |= 255u << shift;
            __syncthreads();
        }

        // the keys above the threshold, then the first `rank` keys equal to it in column order
        const uint32_t thr = prefix;
        for (int c = tid; c < n_pool; c += NT) {
            const uint32_t k = keys[c];
            if (k > thr && localai_ext_qsa_live(k)) {
                rows_of[c] |= bit;
            }
        }
        if (localai_ext_qsa_live(thr)) {
            int taken = 0;
            for (int c0 = 0; c0 < n_pool && taken < rank; c0 += NT) {
                const int  c   = c0 + tid;
                const bool tie = c < n_pool && keys[c] == thr;
                int before, total;
                block_scan(tie, before, total);
                if (tie && taken + before < rank) {
                    rows_of[c] |= bit;
                }
                taken += total;
            }
        }
        __syncthreads();
    }
    __syncthreads();

    // the list: the marked blocks in ascending order with their cells, the own cells of each row, the padding
    int32_t * list  = list_all  + (int64_t) g*n_res;
    uint8_t * bytes = bytes_all + (int64_t) g*n_res;
    int last[LOCALAI_EXT_QSA_MAX_GROUP]; // the last entry this thread wrote that row j sees
#pragma unroll
    for (int j = 0; j < LOCALAI_EXT_QSA_MAX_GROUP; ++j) {
        last[j] = -1;
    }

    int n_listed = 0;
    for (int p0 = 0; p0 < n_pool; p0 += NT) {
        const int     p    = p0 + tid;
        const uint8_t rows = p < n_pool ? rows_of[p] : 0;
        int before, total;
        block_scan(rows != 0, before, total);
        if (rows != 0) {
            const int e0 = (n_listed + before)*n_blk;
            for (int i = 0; i < n_blk; ++i) {
                const int c = localai_ext_qsa_cell(blocks[i*sb0 + (int64_t) p*sb1], n_kv);
                list[e0 + i]  = c;
                bytes[e0 + i] = c >= 0 ? rows : 0;
                if (c >= 0) {
#pragma unroll
                    for (int j = 0; j < LOCALAI_EXT_QSA_MAX_GROUP; ++j) {
                        last[j] = (rows >> j) & 1 ? e0 + i : last[j];
                    }
                }
            }
        }
        n_listed += total;
    }

    const int e_extra = n_listed*n_blk;
    for (int k = tid; k < n_group*n_extra; k += NT) {
        const int j  = k / n_extra;
        const int i1 = g*n_group + j;
        const int c  = i1 < T ? localai_ext_qsa_cell(extra[(k % n_extra)*se0 + (int64_t) i1*se1], n_kv) : -1;
        list[e_extra + k]  = c;
        bytes[e_extra + k] = c >= 0 ? (uint8_t) (1u << j) : 0;
        if (c >= 0) {
#pragma unroll
            for (int jj = 0; jj < LOCALAI_EXT_QSA_MAX_GROUP; ++jj) {
                last[jj] = jj == j ? max(last[jj], e_extra + k) : last[jj];
            }
        }
    }
    for (int e = e_extra + n_group*n_extra + tid; e < n_res; e += NT) {
        list[e]  = -1;
        bytes[e] = 0;
    }

    // for each row, one past the last tile with an entry it sees: flash_attn_mask_to_KV_max finds the largest of the
    // rows of a tile of queries in the mask
#pragma unroll
    for (int j = 0; j < LOCALAI_EXT_QSA_MAX_GROUP; ++j) {
        if (last[j] >= 0) {
            atomicMax(&s_last[j], last[j]);
        }
    }
    __syncthreads();
    if (tid < LOCALAI_EXT_QSA_MAX_GROUP) {
        kv_max[(int64_t) g*LOCALAI_EXT_QSA_MAX_GROUP + tid] = s_last[tid] >= 0 ? (s_last[tid]/LOCALAI_EXT_QSA_KV_TILE + 1)*LOCALAI_EXT_QSA_KV_TILE : 0;
    }
}

// one thread per 8 entries of a list: the F16 mask of every row of the group over them
// with kv_max, the entries from the kv_max of the group on are -inf for every row without reading the bytes. They are
// still written: with a multi-stage pipeline flash attention runs one K/V block of a stream-k range even when the whole
// range is past kv_max (hook H15), and that block must add nothing, as in the upstream mask.
static __global__ void localai_ext_qsa_mask_kernel(const uint8_t * __restrict__ bytes_all, half * __restrict__ mask,
        const int32_t * __restrict__ kv_max, const int n_res, const int n_group) {
    const int g  = blockIdx.x;
    const int e0 = (blockIdx.y*blockDim.x + threadIdx.x)*8;
    int end = n_res;
    if (kv_max) {
        end = 0;
        for (int j = 0; j < n_group; ++j) {
            end = max(end, kv_max[(int64_t) g*LOCALAI_EXT_QSA_MAX_GROUP + j]);
        }
        end = min(end, n_res);
    }
    if (e0 >= n_res) {
        return;
    }
    uint8_t b[8] = {};
    if (e0 < end) {
        const uint2 b2 = *(const uint2 *) (bytes_all + (int64_t) g*n_res + e0);
        memcpy(b, &b2, sizeof(b));
    }
    const uint16_t zero = 0x0000; // the bits of ggml_cuda_cast<half>(0.0f)
    const uint16_t ninf = 0xfc00; // the bits of ggml_cuda_cast<half>(-INFINITY)
    for (int j = 0; j < n_group; ++j) {
        uint16_t v[8];
#pragma unroll
        for (int i = 0; i < 8; ++i) {
            v[i] = (b[i] >> j) & 1 ? zero : ninf;
        }
        int4 w;
        memcpy(&w, v, sizeof(w));
        *(int4 *) (mask + ((int64_t) g*n_group + j)*n_res + e0) = w;
    }
}

static size_t localai_ext_qsa_smem_bytes(const int64_t n_pool) {
    return (size_t) n_pool*sizeof(uint32_t) + (size_t) ((n_pool + 15)/16*16);
}

// The pick kernel also has static shared arrays (the histogram, the warp counts, the group ends). The limits of a
// block count them with the dynamic part, so every comparison with a limit adds this bound of their size.
static constexpr size_t EXT_QSA_SMEM_STATIC = 2048;

// the shapes and types the kernels take
static bool localai_ext_qsa_pick_check(const ggml_tensor * op, const int device) {
    const ggml_tensor * score  = op->src[0];
    const ggml_tensor * blocks = op->src[1];
    const ggml_tensor * extra  = op->src[2];
    if (score == nullptr || blocks == nullptr || extra == nullptr || op->type != GGML_TYPE_I32) {
        return false;
    }
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(op);
    const int64_t n_pool = score->ne[0];
    const int64_t T      = score->ne[1];
    if (p.version != 1 || p.n_group < 2 || p.n_group > LOCALAI_EXT_QSA_MAX_GROUP || p.n_top < 1 || p.n_res % 8 != 0 ||
            p.n_kv <= 0) {
        return false;
    }
    if (score->type != GGML_TYPE_F32 || blocks->type != GGML_TYPE_I32 || extra->type != GGML_TYPE_I32 ||
            score->ne[2] != 1 || score->ne[3] != 1 || score->nb[0] != sizeof(float) ||
            blocks->ne[1] != n_pool || blocks->ne[2] != 1 || blocks->ne[3] != 1 ||
            extra->ne[1] != T || extra->ne[2] != 1 || extra->ne[3] != 1 || n_pool < 1 || T < 1) {
        return false;
    }
    const int64_t n_grp = localai_ext_qsa_n_grp(T, p.n_group);
    if (op->ne[0] != localai_ext_qsa_size(p.n_res, n_grp) || std::min<int64_t>(n_pool, (int64_t) p.n_group*p.n_top)*blocks->ne[0] +
            p.n_group*extra->ne[0] > p.n_res || localai_ext_qsa_size(p.n_res, n_grp) > INT32_MAX) {
        return false;
    }
    // the upstream top-k gives these shapes to the bitonic sort or to CUB, whose ties are not the lowest columns: the
    // node takes only the shapes where every block is a pick or upstream runs the radix select (top-k.cu thresholds)
    if (p.n_top < n_pool) {
        const int nsm = ggml_cuda_info().devices[device].nsm;
        if (n_pool <= 512 || T <= 2 || (n_pool <= 1024 && T <= nsm)) {
            return false;
        }
    }
    return localai_ext_qsa_smem_bytes(n_pool) + EXT_QSA_SMEM_STATIC <= ggml_cuda_info().devices[device].smpbo;
}

bool localai_ext_cuda_qsa_pick_supported(const ggml_tensor * op) {
    const int device = ggml_cuda_get_device();
    return localai_ext_qsa_pick_check(op, device);
}

bool localai_ext_cuda_qsa_mask_supported(const ggml_tensor * op) {
    const ggml_tensor * pick = op->src[0];
    if (pick == nullptr || localai_ext_op_id(pick) == nullptr || strcmp(localai_ext_op_id(pick), LOCALAI_EXT_OP_QSA_PICK) != 0) {
        return false;
    }
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(op);
    return op->type == GGML_TYPE_F16 && ggml_is_contiguous(op) && p.n_res % 8 == 0 && p.n_group >= 2 &&
        p.n_group <= LOCALAI_EXT_QSA_MAX_GROUP && op->ne[0] == p.n_res;
}

void localai_ext_cuda_qsa_pick(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const ggml_tensor * score  = dst->src[0];
    const ggml_tensor * blocks = dst->src[1];
    const ggml_tensor * extra  = dst->src[2];
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(dst);
    const int64_t n_pool = score->ne[0];
    const int64_t T      = score->ne[1];
    const int64_t n_grp  = localai_ext_qsa_n_grp(T, p.n_group);
    GGML_ASSERT(localai_ext_qsa_pick_check(dst, ctx.device));

    const size_t smem = localai_ext_qsa_smem_bytes(n_pool);
    static std::atomic<size_t> smem_set[GGML_CUDA_MAX_DEVICES] = {};
    // without the attribute a block has 48 KiB of shared memory, static arrays included
    if (smem + EXT_QSA_SMEM_STATIC > 48*1024 && smem_set[ctx.device].load() < smem) {
        CUDA_CHECK(cudaFuncSetAttribute(localai_ext_qsa_pick_kernel<EXT_QSA_NT>, cudaFuncAttributeMaxDynamicSharedMemorySize, (int) smem));
        smem_set[ctx.device].store(smem);
    }

    int32_t * out = (int32_t *) dst->data;
    localai_ext_qsa_pick_kernel<EXT_QSA_NT><<<(unsigned) n_grp, EXT_QSA_NT, smem, ctx.stream()>>>(
        (const float *) score->data, (const int32_t *) blocks->data, (const int32_t *) extra->data,
        out, (uint8_t *) (out + localai_ext_qsa_bytes_offset(p.n_res, n_grp)), out + localai_ext_qsa_kv_max_offset(p.n_res, n_grp),
        (int) n_pool, (int) T, p.n_top, (int) blocks->ne[0], (int) extra->ne[0], p.n_kv, p.n_res, p.n_group,
        (int64_t) (score->nb[1]/sizeof(float)), (int64_t) (blocks->nb[0]/sizeof(int32_t)), (int64_t) (blocks->nb[1]/sizeof(int32_t)),
        (int64_t) (extra->nb[0]/sizeof(int32_t)), (int64_t) (extra->nb[1]/sizeof(int32_t)));
    CUDA_CHECK(cudaGetLastError());

    if (localai_ext::trace()) {
        static std::atomic<bool> said{false};
        if (!said.exchange(true)) {
            fprintf(stderr, "localai ext: localai.qsa.pick ran (%lld blocks, %lld tokens, %d picks, groups of %d)\n",
                    (long long) n_pool, (long long) T, p.n_top, p.n_group);
        }
    }
}

void localai_ext_cuda_qsa_mask(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const ggml_tensor * pick = dst->src[0];
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(dst);
    const int64_t n_grp = localai_ext_qsa_n_grp(pick->src[0]->ne[1], p.n_group);
    GGML_ASSERT(localai_ext_cuda_qsa_mask_supported(dst));

    const int32_t * buf = (const int32_t *) pick->data;
    const int per_block = 256*8;
    const dim3 grid((unsigned) n_grp, (unsigned) ((p.n_res + per_block - 1)/per_block), 1);
    const int32_t * kv_max = (p.flags & LOCALAI_EXT_QSA_TRIM) ? buf + localai_ext_qsa_kv_max_offset(p.n_res, n_grp) : nullptr;
    localai_ext_qsa_mask_kernel<<<grid, 256, 0, ctx.stream()>>>(
        (const uint8_t *) (buf + localai_ext_qsa_bytes_offset(p.n_res, n_grp)), (half *) dst->data, kv_max, p.n_res, p.n_group);
    CUDA_CHECK(cudaGetLastError());
}

// Hook H15 (ggml-cuda/fattn-common.cuh): the kv_max of the rows when the mask of a flash attention node with kv_rows is
// a trimmed localai.qsa.mask node (through its views), else null. The value of a tile of queries is the one that
// flash_attn_mask_to_KV_max finds in the whole mask: one past the last tile of 256 entries that a row of it sees.
const int * localai_ext_cuda_qsa_kv_max(const ggml_tensor * mask) {
    const ggml_tensor * m = mask;
    while (m != nullptr && m->view_src != nullptr) {
        m = m->view_src;
    }
    const char * id = m ? localai_ext_op_id(m) : nullptr;
    if (id == nullptr || strcmp(id, LOCALAI_EXT_OP_QSA_MASK) != 0) {
        return nullptr;
    }
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(m);
    if (!(p.flags & LOCALAI_EXT_QSA_TRIM)) {
        return nullptr;
    }
    const ggml_tensor * pick = m->src[0];
    const int64_t n_grp = localai_ext_qsa_n_grp(pick->src[0]->ne[1], p.n_group);
    // the mask of the attention is [n_res, n_group, 1, n_grp]: one sequence per group
    GGML_ASSERT(mask->ne[0] == p.n_res && mask->ne[1] == p.n_group && mask->ne[2] == 1 && mask->ne[3] == n_grp);
    return (const int32_t *) pick->data + localai_ext_qsa_kv_max_offset(p.n_res, n_grp);
}

static __global__ void localai_ext_qsa_kv_max_fill_kernel(const int * __restrict__ src, int * __restrict__ dst,
        const int n_tiles, const int n_seq, const int ncols1) {
    const int i = blockIdx.x*blockDim.x + threadIdx.x;
    if (i < n_tiles*n_seq) {
        const int seq = i / n_tiles;
        const int jt  = i % n_tiles;
        int v = 0;
        for (int r = jt*ncols1; r < (jt + 1)*ncols1; ++r) {
            v = max(v, src[(int64_t) seq*LOCALAI_EXT_QSA_MAX_GROUP + r]);
        }
        dst[i] = v;
    }
}

// KV_max of flash attention is one value per tile of ncols1 queries of a sequence (a group): the largest value of its
// rows, as the scan finds it. The hook runs only where launch_fattn would scan, so the tiles cover the rows of the mask.
void localai_ext_cuda_qsa_kv_max_fill(const int * src, int * dst, const int n_tiles, const int n_seq, const int ncols1, cudaStream_t stream) {
    GGML_ASSERT(n_tiles*ncols1 <= LOCALAI_EXT_QSA_MAX_GROUP);
    const int n = n_tiles*n_seq;
    localai_ext_qsa_kv_max_fill_kernel<<<(n + 255)/256, 256, 0, stream>>>(src, dst, n_tiles, n_seq, ncols1);
    CUDA_CHECK(cudaGetLastError());
}

// The devices where the switch, unset, turns the nodes on: the rule auto_ext_qsa_pick of device_rules.h (measured faster
// there, PATCHES.md). Elsewhere the nodes run only with LLAMA_LOCALAI_EXT_QSA_PICK=1.
static bool localai_ext_qsa_auto_device(const int device) {
    return localai_dev::auto_ext_qsa_pick(localai_dev_props(device));
}

// the same for the kv_max handoff: the rule auto_ext_qsa_kv_max
static bool localai_ext_qsa_kv_max_auto_device(const int device) {
    return localai_dev::auto_ext_qsa_kv_max(localai_dev_props(device));
}

static bool localai_ext_qsa_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE) {
        return false;
    }
    const int mode = localai_ext::qsa_pick_mode();
    return force || mode == 1 || (mode == -1 && localai_ext_qsa_auto_device(device));
}

bool localai_ext_cuda_qsa_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_qsa_get_params(op).flags & LOCALAI_EXT_QSA_FORCE) != 0;
    if (!localai_ext_qsa_device_ok(device, force)) {
        return false;
    }
    const char * id = localai_ext_op_id(op);
    if (id != nullptr && strcmp(id, LOCALAI_EXT_OP_QSA_MASK) == 0) {
        // the trimmed mask: its own switch, on the devices where the pick runs
        if (localai_ext_qsa_get_params(op).flags & LOCALAI_EXT_QSA_TRIM) {
            const int kv_mode = localai_ext::qsa_kv_max_mode();
            return kv_mode == 1 || (kv_mode == -1 && localai_ext_qsa_kv_max_auto_device(device));
        }
        return true;
    }
    return localai_ext_qsa_pick_check(op, device);
}

const char * localai_ext_cuda_qsa_pick_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_qsa_device_ok(device, false) ? "on" : "off";
}

const char * localai_ext_cuda_qsa_kv_max_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    const int kv_mode = localai_ext::qsa_kv_max_mode();
    return localai_ext_qsa_device_ok(device, false) && (kv_mode == 1 || (kv_mode == -1 && localai_ext_qsa_kv_max_auto_device(device))) ? "on" : "off";
}

#else // HIP and MUSA: the ops are not available, the model builder emits the upstream graph

bool localai_ext_cuda_qsa_pick_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

bool localai_ext_cuda_qsa_mask_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_qsa_pick(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.qsa.pick is not available on this backend");
}

void localai_ext_cuda_qsa_mask(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.qsa.mask is not available on this backend");
}

bool localai_ext_cuda_qsa_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_qsa_pick_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_qsa_kv_max_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const int * localai_ext_cuda_qsa_kv_max(const ggml_tensor * mask) {
    GGML_UNUSED(mask);
    return nullptr;
}

void localai_ext_cuda_qsa_kv_max_fill(const int * src, int * dst, const int n_tiles, const int n_seq, const int ncols1, cudaStream_t stream) {
    GGML_UNUSED_VARS(src, dst, n_tiles, n_seq, ncols1, stream);
    GGML_ABORT("localai.qsa.mask is not available on this backend");
}

#endif // LOCALAI_EXT_CUDA
