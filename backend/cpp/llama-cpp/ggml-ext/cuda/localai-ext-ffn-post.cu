// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the weighted sum of the experts folded into the next read of the residual streams comes from Basalt (MIT),
// https://github.com/jesdga95/basalt, v0.8.0. An idea only, no code of it (THIRD_PARTY_NOTICES.md).
//
// localai.moe.sum and localai.ffn.post on CUDA (see localai-ext-ffn-post.h for what they compute).
//
// For a prompt batch of 2,048 tokens of Qwen4-35B-A3B (n_embd 2048, top 8, 4 streams in 16-bit rows) the upstream nodes
// move 285 MB per layer after the down product of the experts: the weighted sum reads the 8 products and writes the sum,
// the shared-expert tail reads the sum and the shared expert and writes the block output, and localai.hc.post reads that
// and the streams and writes the streams. localai.ffn.post reads the products, the shared expert and the streams once and
// writes the streams: 218 MB. With localai.moe.fp4 (the sum is a node output) it is 134 MB against 101 MB.
//
// Exactness class: EXACT. Each value has the expressions of the upstream kernels in their order:
//   the sum:   moe_weighted_reduction (moe-weighted-reduction.cu): sum = (x*scale)*w, then sum += (x*scale)*w
//   the tail:  localai_pf_shexp_tail (patch 0139): __fadd_rn(moe, __fmul_rn(shexp, 1/(1 + expf(-g))))
//   the post:  localai.hc.post: block*(scale*(1/(1 + expf(-inject)))) + residual, F32 or 16-bit rows
// The test LOCALAI_FFN_POST_EXACT puts the node and the upstream nodes in one graph and compares the bits.
// Prompt batches of 32 tokens or more, NVIDIA GPUs. Behind LLAMA_LOCALAI_EXT_FFN_POST.

#include "localai-ext-rows16.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <cstring>

#ifdef LOCALAI_EXT_CUDA

// ---- localai.moe.sum: the kernel of moe_weighted_reduction<float>, expression by expression
static __global__ void localai_ext_moe_sum_kernel(const float * __restrict__ experts, const float * __restrict__ expert_scale,
        const float * __restrict__ weights, float * __restrict__ dst, const int64_t n_embd, const int n_expert_used) {
    const int64_t token = blockIdx.x;
    const int64_t col   = (int64_t) blockIdx.y * blockDim.x + threadIdx.x;
    if (col >= n_embd) {
        return;
    }

    const uint64_t first_row   = (uint64_t) token * n_expert_used;
    const float    first_scale = expert_scale != nullptr ? expert_scale[first_row] : 1.0f;
    float          sum         = (experts[first_row * n_embd + col] * first_scale) * weights[first_row];

    for (int expert = 1; expert < n_expert_used; ++expert) {
        const uint64_t row   = first_row + expert;
        const float    scale = expert_scale != nullptr ? expert_scale[row] : 1.0f;
        sum += (experts[row * n_embd + col] * scale) * weights[row];
    }
    dst[token * n_embd + col] = sum;
}

// ---- localai.ffn.post
//
// One thread: four values of a row for all the streams of the token, as localai.hc.post. REDUCE: the four values of
// the block are the weighted sum of the k products (the expression of the kernel above on each value); otherwise they
// are read from the sum.
template <typename XI, typename XO, bool REDUCE>
static __global__ void localai_ext_ffn_post_kernel(
        const float * base, const XI * res, const float * inject, const float * shexp, const float * g,
        const float * weights, const float * expert_scale, XO * dst,
        const int n_embd, const int hc, const int k, const int64_t n_tokens, const float scale) {
    ggml_cuda_pdl_lc();
    const int     nq = n_embd/4;
    const int64_t iq = (int64_t) blockIdx.x * blockDim.x + threadIdx.x;
    if (iq >= (int64_t) nq * n_tokens) {
        return;
    }

    ggml_cuda_pdl_sync();

    const int64_t it = iq / nq;
    const int     q  = (int) (iq % nq);

    float4 m;
    if constexpr (REDUCE) {
        const int64_t first_row   = it * k;
        const float   first_scale = expert_scale != nullptr ? expert_scale[first_row] : 1.0f;
        const float   w0          = weights[first_row];
        const float4  x0          = ((const float4 *) (base + first_row * n_embd))[q];
        m.x = (x0.x * first_scale) * w0;
        m.y = (x0.y * first_scale) * w0;
        m.z = (x0.z * first_scale) * w0;
        m.w = (x0.w * first_scale) * w0;
        for (int e = 1; e < k; ++e) {
            const int64_t row = first_row + e;
            const float   s   = expert_scale != nullptr ? expert_scale[row] : 1.0f;
            const float   w   = weights[row];
            const float4  x   = ((const float4 *) (base + row * n_embd))[q];
            m.x += (x.x * s) * w;
            m.y += (x.y * s) * w;
            m.z += (x.z * s) * w;
            m.w += (x.w * s) * w;
        }
    } else {
        m = ((const float4 *) (base + it*n_embd))[q];
    }

    // the shared-expert tail: op_sigmoid, a rounded multiply, a rounded add
    const float  sg = 1.0f / (1.0f + expf(-g[it]));
    const float4 b  = ((const float4 *) (shexp + it*n_embd))[q];
    float4 xv;
    xv.x = __fadd_rn(m.x, __fmul_rn(b.x, sg));
    xv.y = __fadd_rn(m.y, __fmul_rn(b.y, sg));
    xv.z = __fadd_rn(m.z, __fmul_rn(b.z, sg));
    xv.w = __fadd_rn(m.w, __fmul_rn(b.w, sg));

    // the stream update of localai.hc.post
    for (int ih = 0; ih < hc; ++ih) {
        const float   p   = scale * (1.0f / (1.0f + expf(-inject[it*hc + ih])));
        const int64_t row = (it*hc + ih)*n_embd;
        const float4  r   = localai_ext_rows::get4(res + row, q);
        float4 o;
        o.x = xv.x*p + r.x;
        o.y = xv.y*p + r.y;
        o.z = xv.z*p + r.z;
        o.w = xv.w*p + r.w;
        localai_ext_rows::put4(dst + row, q, o);
    }
}

static bool localai_ext_ffn_row_type_ok(const ggml_type t) {
    return t == GGML_TYPE_F32 || t == LOCALAI_EXT_ROW16_TYPE;
}

static bool localai_ext_f32_contig(const ggml_tensor * t) {
    return t != nullptr && t->type == GGML_TYPE_F32 && ggml_is_contiguous(t) && t->ne[3] == 1;
}

// experts [n_embd, k, T], weights and the expert scale [1, k, T]
static bool localai_ext_moe_products_ok(const ggml_tensor * experts, const ggml_tensor * weights, const ggml_tensor * scale,
        const int64_t n_embd, const int64_t T) {
    if (!localai_ext_f32_contig(experts) || !localai_ext_f32_contig(weights) || experts->ne[0] != n_embd || experts->ne[2] != T) {
        return false;
    }
    const int64_t k = experts->ne[1];
    if (k < 2 || k > LOCALAI_EXT_MOE_SUM_MAX_K || weights->ne[0] != 1 || weights->ne[1] != k || weights->ne[2] != T) {
        return false;
    }
    if (scale != nullptr && (!localai_ext_f32_contig(scale) || !ggml_are_same_shape(scale, weights))) {
        return false;
    }
    return true;
}

static bool localai_ext_moe_sum_check(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != 0) {
        return false;
    }
    const bool has_scale = (p.flags & LOCALAI_EXT_FFN_POST_ESCALE) != 0;
    const ggml_tensor * experts = op->src[0], * weights = op->src[1], * scale = has_scale ? op->src[2] : nullptr;
    if (experts == nullptr || weights == nullptr || (has_scale && scale == nullptr) || (!has_scale && op->src[2] != nullptr) || op->src[3] != nullptr) {
        return false;
    }
    const int64_t n_embd = experts->ne[0], T = experts->ne[2];
    if (!localai_ext_moe_products_ok(experts, weights, scale, n_embd, T) || p.n_lo != experts->ne[1]) {
        return false;
    }
    return localai_ext_f32_contig(op) && op->ne[0] == n_embd && op->ne[1] == T && op->ne[2] == 1;
}

static bool localai_ext_ffn_post_check(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    const ggml_tensor * base = op->src[0], * res = op->src[1], * inj = op->src[2], * shexp = op->src[3], * g = op->src[4];
    const bool reduce    = (p.flags & LOCALAI_EXT_FFN_POST_REDUCE) != 0;
    const bool has_scale = (p.flags & LOCALAI_EXT_FFN_POST_ESCALE) != 0;
    const bool link      = (p.flags & LOCALAI_EXT_POST_LINK) != 0; // the linked form: one more source, a packed result
    const bool linj      = link && (p.flags & LOCALAI_EXT_POST_LINK_INJECT) != 0; // and w_inject with the inject step
    const int  n_src     = (!reduce ? 5 : has_scale ? 7 : 6) + (link ? 1 : 0) + (linj ? 1 : 0);
    for (int i = 0; i < GGML_MAX_SRC; ++i) {
        if ((op->src[i] != nullptr) != (i < n_src)) {
            return false;
        }
    }
    const bool rows16 = localai_ext_is_row16(op) || localai_ext_is_row16(res);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != (rows16 ? 1 : 0) || (has_scale && !reduce) || !localai_ext_link_check(op)) {
        return false;
    }
    const int64_t n_embd = res->ne[0];
    const int64_t hc     = res->ne[1];
    const int64_t T      = res->ne[2];
    // the residual and the result: the checks of localai.hc.post
    if (!localai_ext_ffn_row_type_ok(res->type) || !localai_ext_ffn_row_type_ok(op->type) || res->ne[3] != 1 || !ggml_is_contiguous(res) ||
            !ggml_is_contiguous(op) || hc < 1 || hc > 64 || T < 32 || n_embd % 16 != 0 || (res->view_offs % 16) != 0 || (op->view_offs % 16) != 0) {
        return false;
    }
    if (!link && (op->ne[0] != n_embd || op->ne[1] != hc || op->ne[2] != T || op->ne[3] != 1 || ((op->flags & GGML_TENSOR_FLAG_OUTPUT) && op->type != GGML_TYPE_F32))) {
        return false;
    }
    if (!localai_ext_f32_contig(inj) || inj->ne[0] != hc || inj->ne[1] != T || inj->ne[2] != 1) {
        return false;
    }
    if (!localai_ext_f32_contig(shexp) || shexp->ne[0] != n_embd || shexp->ne[1] != T || shexp->ne[2] != 1 || (shexp->view_offs % 16) != 0) {
        return false;
    }
    if (!localai_ext_f32_contig(g) || g->ne[0] != 1 || g->ne[1] != T || g->ne[2] != 1) {
        return false;
    }
    if (reduce) {
        if (!localai_ext_moe_products_ok(base, op->src[5], has_scale ? op->src[6] : nullptr, n_embd, T) || p.n_lo != base->ne[1] ||
                (base->view_offs % 16) != 0) {
            return false;
        }
    } else if (!localai_ext_f32_contig(base) || base->ne[0] != n_embd || base->ne[1] != T || base->ne[2] != 1 || (base->view_offs % 16) != 0) {
        return false;
    }
    return true;
}

static std::atomic<int64_t> localai_ext_ffn_post_fired[2]; // moe.sum, ffn.post

template <typename XI, typename XO>
static void localai_ext_ffn_post_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst, const bool reduce) {
    const localai_ext_params p = localai_ext_get_params(dst);
    const ggml_tensor * res = dst->src[1];
    const int     n_embd = (int) res->ne[0];
    const int     hc     = (int) res->ne[1];
    const int64_t T      = res->ne[2];
    const int64_t n      = (int64_t) (n_embd/4) * T;
    const float * weights = reduce ? (const float *) dst->src[5]->data : nullptr;
    const float * escale  = reduce && (p.flags & LOCALAI_EXT_FFN_POST_ESCALE) ? (const float *) dst->src[6]->data : nullptr;

    const ggml_cuda_kernel_launch_params lp((unsigned) ((n + 255)/256), 256, 0, ctx.stream());
    if (reduce) {
        ggml_cuda_kernel_launch(localai_ext_ffn_post_kernel<XI, XO, true>, lp, (const float *) dst->src[0]->data, (const XI *) res->data,
            (const float *) dst->src[2]->data, (const float *) dst->src[3]->data, (const float *) dst->src[4]->data, weights, escale, (XO *) dst->data,
            n_embd, hc, (int) p.n_lo, T, p.scale);
    } else {
        ggml_cuda_kernel_launch(localai_ext_ffn_post_kernel<XI, XO, false>, lp, (const float *) dst->src[0]->data, (const XI *) res->data,
            (const float *) dst->src[2]->data, (const float *) dst->src[3]->data, (const float *) dst->src[4]->data, weights, escale, (XO *) dst->data,
            n_embd, hc, 0, T, p.scale);
    }
    CUDA_CHECK(cudaGetLastError());
}

bool localai_ext_cuda_moe_sum_supported(const ggml_tensor * op) {
    return localai_ext_adapter::is_nvidia(ggml_cuda_get_device()) && localai_ext_moe_sum_check(op);
}

void localai_ext_cuda_moe_sum(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(localai_ext_moe_sum_check(dst));
    const ggml_tensor * experts = dst->src[0];
    const ggml_tensor * weights = dst->src[1];
    const ggml_tensor * scale   = dst->src[2];
    const int64_t n_embd = experts->ne[0];
    const int64_t T      = experts->ne[2];
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.sum fired T=%lld n_embd=%lld k=%lld\n", (long long) T, (long long) n_embd, (long long) experts->ne[1]);
    }
    localai_ext_ffn_post_fired[0].fetch_add(1);
    // the launch of launch_moe_weighted_reduction
    constexpr int threads = 256;
    const dim3 blocks((unsigned) T, (unsigned) ((n_embd + threads - 1) / threads), 1);
    localai_ext_moe_sum_kernel<<<blocks, threads, 0, ctx.stream()>>>((const float *) experts->data, scale ? (const float *) scale->data : nullptr,
        (const float *) weights->data, (float *) dst->data, n_embd, (int) experts->ne[1]);
    CUDA_CHECK(cudaGetLastError());
}

bool localai_ext_cuda_ffn_post_supported(const ggml_tensor * op) {
    return localai_ext_adapter::is_nvidia(ggml_cuda_get_device()) && localai_ext_ffn_post_check(op);
}

void localai_ext_cuda_ffn_post(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (!localai_ext_ffn_post_check(dst)) {
        GGML_ABORT("localai.ffn.post: the node does not pass its check (the graph changed after the backend took it)");
    }
    const bool reduce = (localai_ext_get_params(dst).flags & LOCALAI_EXT_FFN_POST_REDUCE) != 0;
    const bool in16   = localai_ext_is_row16(dst->src[1]);
    const bool out16  = localai_ext_is_row16(dst);
    GGML_ASSERT(ggml_cuda_is_aligned(dst->src[0], 16) && ggml_cuda_is_aligned(dst->src[3], 16) &&
        ggml_cuda_is_aligned(dst->src[1], in16 ? 8 : 16) && ggml_cuda_is_aligned(dst, out16 ? 8 : 16));
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: ffn.post fired T=%lld n_embd=%d hc=%d %s rows %s to %s\n", (long long) dst->src[1]->ne[2], (int) dst->src[1]->ne[0],
            (int) dst->src[1]->ne[1], reduce ? "reduce" : "sum", in16 ? "16" : "32", out16 ? "16" : "32");
    }
    localai_ext_ffn_post_fired[1].fetch_add(1);
    if (localai_ext_get_params(dst).flags & LOCALAI_EXT_POST_LINK) {
        localai_ext_cuda_link_run(ctx, dst); // localai-ext-hc-link.cu
        return;
    }
    if (in16 && out16) {
        localai_ext_ffn_post_run<half, half>(ctx, dst, reduce);
    } else if (in16) {
        localai_ext_ffn_post_run<half, float>(ctx, dst, reduce);
    } else if (out16) {
        localai_ext_ffn_post_run<float, half>(ctx, dst, reduce);
    } else {
        localai_ext_ffn_post_run<float, float>(ctx, dst, reduce);
    }
}

// The devices where the switch, unset, turns the two ops on: Jetson Thor and NVIDIA GB10, where they are measured
// (PATCHES.md). A discrete GPU is not in the list. The node replaces a localai.hc.post node, which these devices use
// by default; elsewhere it needs that node too.
static bool localai_ext_ffn_post_auto_device(const int device) {
    return localai_dev::auto_ext_ffn_post(localai_dev_props(device));
}

static bool localai_ext_ffn_post_device_ok(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    const int mode = localai_ext::ffn_post_mode();
    return mode == 1 || (mode == -1 && localai_ext_ffn_post_auto_device(device));
}

bool localai_ext_cuda_ffn_post_allowed(const int device, const ggml_tensor * op) {
    const char * id = localai_ext_op_id(op);
    if (id == nullptr || !localai_ext_ffn_post_device_ok(device)) {
        return false;
    }
    if (strcmp(id, LOCALAI_EXT_OP_FFN_POST) == 0) {
        if ((localai_ext_get_params(op).flags & LOCALAI_EXT_POST_LINK) && !localai_ext_link_device_ok(device)) {
            return false;
        }
        return localai_ext_ffn_post_check(op);
    }
    if (strcmp(id, LOCALAI_EXT_OP_MOE_SUM) == 0) {
        return localai_ext_moe_sum_check(op);
    }
    return false;
}

const char * localai_ext_cuda_ffn_post_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_ffn_post_device_ok(device) ? "on" : "off";
}

#else // HIP and MUSA: the ops are not available, the model builder emits the upstream graph

bool localai_ext_cuda_moe_sum_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_moe_sum(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.moe.sum is not available on this backend");
}

bool localai_ext_cuda_ffn_post_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_ffn_post(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.ffn.post is not available on this backend");
}

bool localai_ext_cuda_ffn_post_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_ffn_post_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
