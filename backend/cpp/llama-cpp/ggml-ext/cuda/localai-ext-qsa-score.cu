// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: skipping the block scores that the causal mask hides, so that the score of a prompt batch costs its visible part
// only, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// localai.qsa.score on CUDA: the block scores of the sparse attention of Qwen4 for a prompt batch (see
// localai-ext-qsa.h). The upstream tile kernel of ggml-cuda/lightning-indexer.cu gives each thread 2 blocks of one
// token, so a thread reads 6 values of shared memory for 16 products; it scores every block against every token, also
// the blocks that the causal mask hides (a fifth of the products at a 16K prompt in batches of 4096 tokens).
//
// Here a block of 256 threads scores 128 blocks against 32 tokens. Each thread holds 4 blocks of 4 tokens for the 4
// heads (64 sums in registers), so it reads 24 values of shared memory for 256 products, and the tokens of a warp are
// the same, so the query reads are broadcasts. The keys and the queries are staged 32 dimensions at a time. Before any
// product the block reads its tile of the mask: when all of it is -inf, the block writes -inf and stops.
//
// Every sum has the expressions of the tile kernel in their order: the keys rounded to half, the products of each head
// summed over the dimensions with one fmaf per element in the order of the dimensions, the rectified heads weighted and
// summed in head order, the mask added last. A score has the bits of the upstream one (test LOCALAI_QSA_SCORE_EXACT).
// Exactness class: EXACT.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <type_traits>

#ifdef LOCALAI_EXT_CUDA

namespace {

constexpr int QS_NT   = 256; // threads
constexpr int QS_KR   = 4;   // blocks (keys) per thread, 32 apart
constexpr int QS_TR   = 4;   // tokens per thread, the same in a warp
constexpr int QS_KT   = WARP_SIZE*QS_KR;              // keys per tile: 128
constexpr int QS_TT   = (QS_NT/WARP_SIZE)*QS_TR;      // tokens per tile: 32
constexpr int QS_CC   = 32;  // dimensions staged at a time
constexpr int QS_D    = 128; // dimensions of a head
constexpr int QS_H    = 4;   // heads

template <typename TK>
__global__ void __launch_bounds__(QS_NT) localai_ext_qsa_score_kernel(
        const float * __restrict__ Q, const char * __restrict__ K, const float * __restrict__ W,
        const half * __restrict__ M, float * __restrict__ dst, const int n_pool, const int T,
        const int64_t sq1, const int64_t sq2, const int64_t sk2, const int64_t sw1, const int64_t sm1, const int64_t sd1) {
    __shared__ half2 ks[QS_KT][QS_CC/2 + 1];  // the row padding keeps the keys of a warp in distinct banks
    __shared__ float4 qs[QS_TT][QS_H][QS_CC/4];

    const int tid  = threadIdx.x;
    const int kl   = tid % WARP_SIZE;
    const int warp = tid / WARP_SIZE;
    const int k0   = blockIdx.x*QS_KT;
    const int t0   = blockIdx.y*QS_TT;

    // a tile that is masked everywhere has no products (the mask is read again at the end, not kept in registers)
    bool live = false;
#pragma unroll
    for (int i = 0; i < QS_TR; ++i) {
        const int t = t0 + warp*QS_TR + i;
#pragma unroll
        for (int j = 0; j < QS_KR; ++j) {
            const int kv = k0 + kl + j*WARP_SIZE;
            const float mv = kv < n_pool && t < T ? __half2float(M[(int64_t) t*sm1 + kv]) : -INFINITY;
            live = live || !(mv == -INFINITY);
        }
    }
    if (!__syncthreads_or(live)) {
#pragma unroll
        for (int i = 0; i < QS_TR; ++i) {
            const int t = t0 + warp*QS_TR + i;
#pragma unroll
            for (int j = 0; j < QS_KR; ++j) {
                const int kv = k0 + kl + j*WARP_SIZE;
                if (kv < n_pool && t < T) {
                    dst[(int64_t) t*sd1 + kv] = -INFINITY;
                }
            }
        }
        return;
    }

    float acc[QS_H][QS_TR][QS_KR];
#pragma unroll
    for (int h = 0; h < QS_H; ++h) {
#pragma unroll
        for (int i = 0; i < QS_TR; ++i) {
#pragma unroll
            for (int j = 0; j < QS_KR; ++j) {
                acc[h][i][j] = 0.0f;
            }
        }
    }

    for (int c0 = 0; c0 < QS_D; c0 += QS_CC) {
        // the keys of the chunk in half precision, rows past n_pool are zero
        if constexpr (std::is_same_v<TK, float>) {
#pragma unroll
            for (int f = tid; f < QS_KT*(QS_CC/4); f += QS_NT) {
                const int r  = f / (QS_CC/4);
                const int c4 = f % (QS_CC/4);
                half2 lo = make_half2(0.0f, 0.0f);
                half2 hi = lo;
                if (k0 + r < n_pool) {
                    const float4 v = *(const float4 *) (K + (int64_t) (k0 + r)*sk2 + (c0 + 4*c4)*sizeof(float));
                    lo = make_half2(v.x, v.y);
                    hi = make_half2(v.z, v.w);
                }
                ks[r][2*c4 + 0] = lo;
                ks[r][2*c4 + 1] = hi;
            }
        } else {
#pragma unroll
            for (int f = tid; f < QS_KT*(QS_CC/2); f += QS_NT) {
                const int r  = f / (QS_CC/2);
                const int c2 = f % (QS_CC/2);
                half2 v = make_half2(0.0f, 0.0f);
                if (k0 + r < n_pool) {
                    v = *(const half2 *) (K + (int64_t) (k0 + r)*sk2 + (c0 + 2*c2)*sizeof(half));
                }
                ks[r][c2] = v;
            }
        }
        // the queries of the chunk, tokens past T are zero
#pragma unroll
        for (int f = tid; f < QS_TT*QS_H*(QS_CC/4); f += QS_NT) {
            const int c4 = f % (QS_CC/4);
            const int h  = f / (QS_CC/4) % QS_H;
            const int r  = f / (QS_CC/4*QS_H);
            float4 v = make_float4(0.0f, 0.0f, 0.0f, 0.0f);
            if (t0 + r < T) {
                v = *(const float4 *) (Q + h*sq1 + (int64_t) (t0 + r)*sq2 + c0 + 4*c4);
            }
            qs[r][h][c4] = v;
        }
        __syncthreads();

#pragma unroll 2
        for (int c4 = 0; c4 < QS_CC/4; ++c4) {
            float2 ka[QS_KR];
            float2 kb[QS_KR];
#pragma unroll
            for (int j = 0; j < QS_KR; ++j) {
                ka[j] = __half22float2(ks[kl + j*WARP_SIZE][2*c4 + 0]);
                kb[j] = __half22float2(ks[kl + j*WARP_SIZE][2*c4 + 1]);
            }
#pragma unroll
            for (int h = 0; h < QS_H; ++h) {
#pragma unroll
                for (int i = 0; i < QS_TR; ++i) {
                    const float4 qv = qs[warp*QS_TR + i][h][c4];
#pragma unroll
                    for (int j = 0; j < QS_KR; ++j) {
                        float a = acc[h][i][j];
                        a = fmaf(ka[j].x, qv.x, a);
                        a = fmaf(ka[j].y, qv.y, a);
                        a = fmaf(kb[j].x, qv.z, a);
                        a = fmaf(kb[j].y, qv.w, a);
                        acc[h][i][j] = a;
                    }
                }
            }
        }
        __syncthreads();
    }

    // the rectified heads, weighted in head order, then the mask, as the tile kernel writes them
#pragma unroll
    for (int i = 0; i < QS_TR; ++i) {
        const int t = t0 + warp*QS_TR + i;
        if (t >= T) {
            continue;
        }
        float wt[QS_H];
#pragma unroll
        for (int h = 0; h < QS_H; ++h) {
            wt[h] = W[(int64_t) t*sw1 + h];
        }
#pragma unroll
        for (int j = 0; j < QS_KR; ++j) {
            const int kv = k0 + kl + j*WARP_SIZE;
            float score = 0.0f;
#pragma unroll
            for (int h = 0; h < QS_H; ++h) {
                score += fmaxf(acc[h][i][j], 0.0f) * wt[h];
            }
            if (kv < n_pool) {
                dst[(int64_t) t*sd1 + kv] = score + __half2float(M[(int64_t) t*sm1 + kv]);
            }
        }
    }
}

} // namespace

// the shapes the kernel takes: those of the tile kernel of ggml_lightning_indexer with 4 heads of 128 and 8 tokens or more
static bool localai_ext_qsa_score_check(const ggml_tensor * op) {
    const ggml_tensor * q = op->src[0];
    const ggml_tensor * k = op->src[1];
    const ggml_tensor * w = op->src[2];
    const ggml_tensor * m = op->src[3];
    if (q == nullptr || k == nullptr || w == nullptr || m == nullptr || op->type != GGML_TYPE_F32) {
        return false;
    }
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(op);
    const int64_t T = q->ne[2];
    const int64_t n_pool = k->ne[2];
    if (p.version != 1 || q->type != GGML_TYPE_F32 || (k->type != GGML_TYPE_F32 && k->type != GGML_TYPE_F16) ||
            w->type != GGML_TYPE_F32 || m->type != GGML_TYPE_F16) {
        return false;
    }
    if (q->ne[0] != QS_D || q->ne[1] != QS_H || q->ne[3] != 1 || q->nb[0] != sizeof(float) || q->nb[1] % 16 != 0 || q->nb[2] % 16 != 0 ||
            k->ne[0] != QS_D || k->ne[1] != 1 || k->ne[3] != 1 || k->nb[0] != ggml_type_size(k->type) || k->nb[2] % 16 != 0 ||
            w->ne[0] != QS_H || w->ne[1] != T || w->ne[2] != 1 || w->ne[3] != 1 || w->nb[0] != sizeof(float) ||
            m->ne[0] != n_pool || m->ne[1] != T || m->ne[2] != 1 || m->ne[3] != 1 || m->nb[0] != sizeof(half) ||
            op->ne[0] != n_pool || op->ne[1] != T || op->nb[0] != sizeof(float)) {
        return false;
    }
    return T >= 8 && n_pool >= 1 && n_pool <= INT32_MAX && T <= INT32_MAX/2;
}

bool localai_ext_cuda_qsa_score_supported(const ggml_tensor * op) {
    return localai_ext_qsa_score_check(op);
}

void localai_ext_cuda_qsa_score(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const ggml_tensor * q = dst->src[0];
    const ggml_tensor * k = dst->src[1];
    const ggml_tensor * w = dst->src[2];
    const ggml_tensor * m = dst->src[3];
    GGML_ASSERT(localai_ext_qsa_score_check(dst));
    const int T      = (int) q->ne[2];
    const int n_pool = (int) k->ne[2];

    const dim3 grid((unsigned) ((n_pool + QS_KT - 1)/QS_KT), (unsigned) ((T + QS_TT - 1)/QS_TT), 1);
    const int64_t sq1 = q->nb[1]/sizeof(float), sq2 = q->nb[2]/sizeof(float);
    const int64_t sw1 = w->nb[1]/sizeof(float), sm1 = m->nb[1]/sizeof(half), sd1 = dst->nb[1]/sizeof(float);
    if (k->type == GGML_TYPE_F32) {
        localai_ext_qsa_score_kernel<float><<<grid, QS_NT, 0, ctx.stream()>>>((const float *) q->data, (const char *) k->data,
            (const float *) w->data, (const half *) m->data, (float *) dst->data, n_pool, T, sq1, sq2, (int64_t) k->nb[2], sw1, sm1, sd1);
    } else {
        localai_ext_qsa_score_kernel<half><<<grid, QS_NT, 0, ctx.stream()>>>((const float *) q->data, (const char *) k->data,
            (const float *) w->data, (const half *) m->data, (float *) dst->data, n_pool, T, sq1, sq2, (int64_t) k->nb[2], sw1, sm1, sd1);
    }
    CUDA_CHECK(cudaGetLastError());

    if (localai_ext::trace()) {
        static std::atomic<bool> said{false};
        if (!said.exchange(true)) {
            fprintf(stderr, "localai ext: localai.qsa.score ran (%d blocks, %d tokens)\n", n_pool, T);
        }
    }
}

// The devices where the switch, unset, turns the node on: the ones where it was measured (PATCHES.md). A discrete GPU
// is not in the list: there the node runs only with LLAMA_LOCALAI_EXT_QSA_SCORE=1.
static bool localai_ext_qsa_score_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE) {
        return false;
    }
    const int mode = localai_ext::qsa_score_mode();
    return force || mode == 1 || (mode == -1 && localai_dev::auto_ext_qsa_score(localai_dev_props(device)));
}

bool localai_ext_cuda_qsa_score_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_qsa_get_params(op).flags & LOCALAI_EXT_QSA_FORCE) != 0;
    return localai_ext_qsa_score_device_ok(device, force) && localai_ext_qsa_score_check(op);
}

const char * localai_ext_cuda_qsa_score_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_qsa_score_device_ok(device, false) ? "on" : "off";
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream node

bool localai_ext_cuda_qsa_score_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_qsa_score(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.qsa.score is not available on this backend");
}

bool localai_ext_cuda_qsa_score_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_qsa_score_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
