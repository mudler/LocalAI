// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: a residual stream kept in 16 bits between the kernels of a prompt comes from Basalt (MIT),
// https://github.com/jesdga95/basalt, v0.8.0. An idea only, no code of it (THIRD_PARTY_NOTICES.md).
//
// The ops of the extension that write and read rows in the 16-bit format (localai-ext-rows16.cuh), on CUDA:
//
//   localai.hc.post    qwen4exp: the update of the hyper-connection streams after a block (DSV4_HC_POST with its sigmoid)
//   localai.sm.read    a model with n_stream residual streams, stream index first: the weighted sum of the streams
//   localai.sm.write   the same model: the mix of the streams plus the output of the block
//
// The other reader of 16-bit rows is variant 1 of localai.hc.pre (localai-ext-hc.cu). A prompt of a qwen4exp model reads
// each residual stream three times and writes it once per half layer; these ops are bound by those bytes, and the format
// halves them.
//
// Exactness class. localai.hc.post with F32 rows (variant 0): EXACT, the expression of dsv4_hc_post<gated> on four
// values per thread; behind LLAMA_LOCALAI_EXT_HC_POST. Every node with 16-bit rows on a side (variant 1) and the two
// stream ops: NUMERICS, behind LLAMA_LOCALAI_EXT_ROWS16, off by default on every device. Prompt batches of 32 tokens or
// more, NVIDIA GPUs.

#include "localai-ext-rows16.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <cstring>

#ifdef LOCALAI_EXT_CUDA

// ---- localai.hc.post
//
// One thread: four values of a row of block_out, for all the streams of the token. It reads block_out once for the hc
// streams. out = block_out * (scale * sigmoid(inject)) + residual, the expression of dsv4_hc_post<gated>.
template <typename XI, typename XO>
static __global__ void localai_ext_hc_post_kernel(
        const float * x, const XI * res, const float * inject, XO * dst,
        const int n_embd, const int hc, const int64_t n_tokens, const float scale) {
    ggml_cuda_pdl_lc();
    const int     nq = n_embd/4;
    const int64_t iq = (int64_t) blockIdx.x * blockDim.x + threadIdx.x;
    if (iq >= (int64_t) nq * n_tokens) {
        return;
    }

    ggml_cuda_pdl_sync();

    const int64_t it = iq / nq;
    const int     q  = (int) (iq % nq);

    const float4 xv = ((const float4 *) (x + it*n_embd))[q];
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

static bool localai_ext_row_type_ok(const ggml_type t) {
    return t == GGML_TYPE_F32 || t == LOCALAI_EXT_ROW16_TYPE;
}

// what the node needs of its shapes and types
// A node can be an output of the graph (llama marks the last streams, which the MTP head reads, and the mark reaches the
// node through a view, after the backend took the node). That is fine for F32 rows. A 16-bit tensor is never an output:
// the builder puts a cast in front of every reader that is not an op of the extension.
static bool localai_ext_rows_output_ok(const ggml_tensor * op) {
    return !(op->flags & GGML_TENSOR_FLAG_OUTPUT) || op->type == GGML_TYPE_F32;
}

static bool localai_ext_hc_post_check(const ggml_tensor * op) {
    const ggml_tensor * x   = op->src[0];
    const ggml_tensor * res = op->src[1];
    const ggml_tensor * inj = op->src[2];
    const localai_ext_params p = localai_ext_get_params(op);
    // the linked form (localai-ext-hc-link.h) has the norm weight of the next mix as src[3] and a packed result
    // (and w_inject of the next mix as src[4] with the inject step)
    const bool link = (p.flags & LOCALAI_EXT_POST_LINK) != 0;
    const bool linj = link && (p.flags & LOCALAI_EXT_POST_LINK_INJECT) != 0;
    if (x == nullptr || res == nullptr || inj == nullptr || (op->src[3] != nullptr) != link || (op->src[4] != nullptr) != linj ||
            op->src[5] != nullptr) {
        return false;
    }
    if ((p.flags & ~(LOCALAI_EXT_POST_LINK | LOCALAI_EXT_POST_LINK_INJECT)) != 0 || (!link && p.flags != 0) || !localai_ext_link_check(op)) {
        return false;
    }
    const bool rows16 = localai_ext_is_row16(op) || localai_ext_is_row16(res);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != (rows16 ? 1 : 0)) {
        return false;
    }

    const int64_t n_embd = res->ne[0];
    const int64_t hc     = res->ne[1];
    const int64_t T      = res->ne[2];
    if (!localai_ext_row_type_ok(res->type) || !localai_ext_row_type_ok(op->type) || res->ne[3] != 1 || !ggml_is_contiguous(res) ||
            !ggml_is_contiguous(op) || hc < 1 || hc > 64 || T < 32 || n_embd % 16 != 0 || (res->view_offs % 16) != 0 || (op->view_offs % 16) != 0) {
        return false;
    }
    if (!link && (op->ne[0] != n_embd || op->ne[1] != hc || op->ne[2] != T || op->ne[3] != 1 || !localai_ext_rows_output_ok(op))) {
        return false;
    }
    if (x->type != GGML_TYPE_F32 || x->ne[0] != n_embd || x->ne[1] != T || x->ne[2] != 1 || x->ne[3] != 1 || !ggml_is_contiguous(x) ||
            (x->view_offs % 16) != 0) {
        return false;
    }
    if (inj->type != GGML_TYPE_F32 || inj->ne[0] != hc || inj->ne[1] != T || inj->ne[2] != 1 || inj->ne[3] != 1 || !ggml_is_contiguous(inj)) {
        return false;
    }
    return true;
}

static std::atomic<int64_t> localai_ext_rows_fired[3]; // hc.post, sm.read, sm.write

template <typename XI, typename XO>
static void localai_ext_hc_post_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const ggml_tensor * x   = dst->src[0];
    const ggml_tensor * res = dst->src[1];
    const ggml_tensor * inj = dst->src[2];
    const localai_ext_params p = localai_ext_get_params(dst);

    const int     n_embd = (int) res->ne[0];
    const int     hc     = (int) res->ne[1];
    const int64_t T      = res->ne[2];
    const int64_t n      = (int64_t) (n_embd/4) * T;

    const ggml_cuda_kernel_launch_params lp((unsigned) ((n + 255)/256), 256, 0, ctx.stream());
    ggml_cuda_kernel_launch(localai_ext_hc_post_kernel<XI, XO>, lp,
        (const float *) x->data, (const XI *) res->data, (const float *) inj->data, (XO *) dst->data, n_embd, hc, T, p.scale);
    CUDA_CHECK(cudaGetLastError());
}

bool localai_ext_cuda_hc_post_supported(const ggml_tensor * op) {
    return localai_ext_adapter::is_nvidia(ggml_cuda_get_device()) && localai_ext_hc_post_check(op);
}

void localai_ext_cuda_hc_post(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (!localai_ext_hc_post_check(dst)) {
        // the graph changed after the backend took the node: say what the node looks like now
        for (int i = 0; i < 4; ++i) {
            const ggml_tensor * t = i == 0 ? dst : dst->src[i - 1];
            if (t != nullptr) {
                fprintf(stderr, "localai-ext: hc.post %s: op=%s type=%s ne=[%lld,%lld,%lld,%lld] nb0=%lld view_offs=%lld flags=%d contiguous=%d\n",
                    i == 0 ? "node" : i == 1 ? "x" : i == 2 ? "residual" : "inject", ggml_op_name(t->op), ggml_type_name(t->type),
                    (long long) t->ne[0], (long long) t->ne[1], (long long) t->ne[2], (long long) t->ne[3], (long long) t->nb[0],
                    (long long) t->view_offs, (int) t->flags, (int) ggml_is_contiguous(t));
            }
        }
        const localai_ext_params p = localai_ext_get_params(dst);
        GGML_ABORT("localai.hc.post: the node does not pass its check (version %d variant %d)", (int) p.version, (int) p.variant);
    }
    const bool in16  = localai_ext_is_row16(dst->src[1]);
    const bool out16 = localai_ext_is_row16(dst);
    // the kernels load and store four values at a time
    GGML_ASSERT(ggml_cuda_is_aligned(dst->src[0], 16) && ggml_cuda_is_aligned(dst->src[1], in16 ? 8 : 16) && ggml_cuda_is_aligned(dst, out16 ? 8 : 16));
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: hc.post fired T=%lld n_embd=%d hc=%d rows %s to %s\n", (long long) dst->src[1]->ne[2], (int) dst->src[1]->ne[0],
            (int) dst->src[1]->ne[1], in16 ? "16" : "32", out16 ? "16" : "32");
    }
    localai_ext_rows_fired[0].fetch_add(1);
    if (localai_ext_get_params(dst).flags & LOCALAI_EXT_POST_LINK) {
        localai_ext_cuda_link_run(ctx, dst); // localai-ext-hc-link.cu
        return;
    }
    if (in16 && out16) {
        localai_ext_hc_post_run<half, half>(ctx, dst);
    } else if (in16) {
        localai_ext_hc_post_run<half, float>(ctx, dst);
    } else if (out16) {
        localai_ext_hc_post_run<float, half>(ctx, dst);
    } else {
        localai_ext_hc_post_run<float, float>(ctx, dst);
    }
}

// ---- localai.sm.read and localai.sm.write
//
// x holds n_stream values per position, stream index first: (s, i) at i*n_stream + s. One thread: four positions, which
// are 4*n_stream values in a row: n_stream loads of four values (the group starts on 16 bytes of F32, 8 bytes of half).

template <int NS, typename X>
static __global__ void localai_ext_sm_read_kernel(const X * x, const float * w, float * dst, const int64_t n) {
    ggml_cuda_pdl_lc();
    const int64_t i0 = ((int64_t) blockIdx.x * blockDim.x + threadIdx.x)*4;
    if (i0 >= n) {
        return;
    }

    // the weights of the model do not depend on the kernel before this one
    float ws[NS];
#pragma unroll
    for (int s = 0; s < NS; ++s) {
        ws[s] = w[s];
    }

    ggml_cuda_pdl_sync();

    float v[4*NS];
#pragma unroll
    for (int j = 0; j < NS; ++j) {
        const float4 a = localai_ext_rows::get4(x, (i0/4)*NS + j);
        v[4*j] = a.x; v[4*j + 1] = a.y; v[4*j + 2] = a.z; v[4*j + 3] = a.w;
    }

    float o[4];
#pragma unroll
    for (int k = 0; k < 4; ++k) {
        float sum = 0.0f;
#pragma unroll
        for (int s = 0; s < NS; ++s) {
            sum += ws[s] * v[k*NS + s];
        }
        o[k] = sum;
    }
    ((float4 *) dst)[i0/4] = make_float4(o[0], o[1], o[2], o[3]);
}

template <int NS, typename XI, typename XO>
static __global__ void localai_ext_sm_write_kernel(
        const XI * x, const float * mix, const float * w, const float * u, XO * dst, const int64_t n) {
    ggml_cuda_pdl_lc();
    const int64_t i0 = ((int64_t) blockIdx.x * blockDim.x + threadIdx.x)*4;
    if (i0 >= n) {
        return;
    }

    float m[NS*NS];
    float ws[NS];
#pragma unroll
    for (int s = 0; s < NS*NS; ++s) {
        m[s] = mix[s];
    }
#pragma unroll
    for (int s = 0; s < NS; ++s) {
        ws[s] = w[s];
    }

    ggml_cuda_pdl_sync();

    const float4 u4 = ((const float4 *) u)[i0/4];
    const float  uv[4] = { u4.x, u4.y, u4.z, u4.w };

    float v[4*NS];
#pragma unroll
    for (int j = 0; j < NS; ++j) {
        const float4 a = localai_ext_rows::get4(x, (i0/4)*NS + j);
        v[4*j] = a.x; v[4*j + 1] = a.y; v[4*j + 2] = a.z; v[4*j + 3] = a.w;
    }

    float o[4*NS];
#pragma unroll
    for (int k = 0; k < 4; ++k) {
#pragma unroll
        for (int d = 0; d < NS; ++d) {
            float sum = 0.0f;
#pragma unroll
            for (int s = 0; s < NS; ++s) {
                sum += m[s + NS*d] * v[k*NS + s];
            }
            sum += ws[d] * uv[k];
            o[k*NS + d] = sum;
        }
    }
#pragma unroll
    for (int j = 0; j < NS; ++j) {
        localai_ext_rows::put4(dst, (i0/4)*NS + j, make_float4(o[4*j], o[4*j + 1], o[4*j + 2], o[4*j + 3]));
    }
}

// a small F32 weight of the model, read as stored
static bool localai_ext_sm_weight_ok(const ggml_tensor * w, const int64_t n_values) {
    return w != nullptr && w->type == GGML_TYPE_F32 && ggml_nelements(w) == n_values && ggml_is_contiguous(w);
}

// the streams: [n_stream, n] rows, 2 to 4 streams (the kernels are instances per stream count), whole groups of 4 positions
static bool localai_ext_sm_rows_ok(const ggml_tensor * x) {
    return x != nullptr && localai_ext_row_type_ok(x->type) && x->ne[0] >= 2 && x->ne[0] <= 4 && x->ne[1] >= 32 && x->ne[1] % 4 == 0 &&
        x->ne[2] == 1 && x->ne[3] == 1 && ggml_is_contiguous(x) && (x->view_offs % 16) == 0;
}

// The kernels load and store four values of the streams at a time. A stream tensor is one contiguous block whose rows
// (one position, n_stream values) are not a multiple of 16 bytes, so only the start of the block is tested.
static bool localai_ext_sm_rows_aligned(const ggml_tensor * x) {
    return (reinterpret_cast<uintptr_t>(x->data) % 16) == 0;
}

static bool localai_ext_sm_read_check(const ggml_tensor * op) {
    const ggml_tensor * w = op->src[0];
    const ggml_tensor * x = op->src[1];
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != 1 || op->src[2] != nullptr || !localai_ext_sm_rows_ok(x)) {
        return false;
    }
    return localai_ext_sm_weight_ok(w, x->ne[0]) && op->type == GGML_TYPE_F32 && op->ne[0] == x->ne[1] && op->ne[1] == 1 && op->ne[2] == 1 &&
        op->ne[3] == 1 && ggml_is_contiguous(op) && (op->view_offs % 16) == 0;
}

static bool localai_ext_sm_write_check(const ggml_tensor * op) {
    const ggml_tensor * mix = op->src[0];
    const ggml_tensor * w   = op->src[1];
    const ggml_tensor * x   = op->src[2];
    const ggml_tensor * u   = op->src[3];
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != 1 || op->src[4] != nullptr || !localai_ext_sm_rows_ok(x)) {
        return false;
    }
    const int64_t ns = x->ne[0];
    if (!localai_ext_sm_weight_ok(mix, ns*ns) || mix->ne[0] != ns || !localai_ext_sm_weight_ok(w, ns)) {
        return false;
    }
    if (u == nullptr || u->type != GGML_TYPE_F32 || ggml_nelements(u) != x->ne[1] || !ggml_is_contiguous(u) || (u->view_offs % 16) != 0) {
        return false;
    }
    return localai_ext_row_type_ok(op->type) && op->ne[0] == ns && op->ne[1] == x->ne[1] && op->ne[2] == 1 && op->ne[3] == 1 &&
        ggml_is_contiguous(op) && (op->view_offs % 16) == 0 && localai_ext_rows_output_ok(op);
}

template <int NS, typename X>
static void localai_ext_sm_read_launch(ggml_backend_cuda_context & ctx, const ggml_tensor * x, const ggml_tensor * w, ggml_tensor * dst) {
    const int64_t n = x->ne[1];
    const ggml_cuda_kernel_launch_params lp((unsigned) ((n/4 + 255)/256), 256, 0, ctx.stream());
    ggml_cuda_kernel_launch(localai_ext_sm_read_kernel<NS, X>, lp, (const X *) x->data, (const float *) w->data, (float *) dst->data, n);
    CUDA_CHECK(cudaGetLastError());
}

template <typename X>
static void localai_ext_sm_read_run(ggml_backend_cuda_context & ctx, const ggml_tensor * x, const ggml_tensor * w, ggml_tensor * dst) {
    switch (x->ne[0]) {
        case 2: localai_ext_sm_read_launch<2, X>(ctx, x, w, dst); break;
        case 3: localai_ext_sm_read_launch<3, X>(ctx, x, w, dst); break;
        case 4: localai_ext_sm_read_launch<4, X>(ctx, x, w, dst); break;
        default: GGML_ABORT("localai.sm.read: %d streams", (int) x->ne[0]);
    }
}

template <int NS, typename XI, typename XO>
static void localai_ext_sm_write_launch(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const ggml_tensor * x = dst->src[2];
    const int64_t n = x->ne[1];
    const ggml_cuda_kernel_launch_params lp((unsigned) ((n/4 + 255)/256), 256, 0, ctx.stream());
    ggml_cuda_kernel_launch(localai_ext_sm_write_kernel<NS, XI, XO>, lp, (const XI *) x->data, (const float *) dst->src[0]->data,
        (const float *) dst->src[1]->data, (const float *) dst->src[3]->data, (XO *) dst->data, n);
    CUDA_CHECK(cudaGetLastError());
}

template <typename XI, typename XO>
static void localai_ext_sm_write_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    switch (dst->src[2]->ne[0]) {
        case 2: localai_ext_sm_write_launch<2, XI, XO>(ctx, dst); break;
        case 3: localai_ext_sm_write_launch<3, XI, XO>(ctx, dst); break;
        case 4: localai_ext_sm_write_launch<4, XI, XO>(ctx, dst); break;
        default: GGML_ABORT("localai.sm.write: %d streams", (int) dst->src[2]->ne[0]);
    }
}

bool localai_ext_cuda_sm_read_supported(const ggml_tensor * op) {
    return localai_ext_adapter::is_nvidia(ggml_cuda_get_device()) && localai_ext_sm_read_check(op);
}

bool localai_ext_cuda_sm_write_supported(const ggml_tensor * op) {
    return localai_ext_adapter::is_nvidia(ggml_cuda_get_device()) && localai_ext_sm_write_check(op);
}

void localai_ext_cuda_sm_read(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(localai_ext_sm_read_check(dst));
    const ggml_tensor * w = dst->src[0];
    const ggml_tensor * x = dst->src[1];
    GGML_ASSERT(ggml_cuda_is_aligned(dst, 16) && localai_ext_sm_rows_aligned(x));
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: sm.read fired n=%lld streams=%d rows %s\n", (long long) x->ne[1], (int) x->ne[0],
            localai_ext_is_row16(x) ? "16" : "32");
    }
    localai_ext_rows_fired[1].fetch_add(1);
    if (localai_ext_is_row16(x)) {
        localai_ext_sm_read_run<half>(ctx, x, w, dst);
    } else {
        localai_ext_sm_read_run<float>(ctx, x, w, dst);
    }
}

void localai_ext_cuda_sm_write(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(localai_ext_sm_write_check(dst));
    const ggml_tensor * x = dst->src[2];
    const bool in16  = localai_ext_is_row16(x);
    const bool out16 = localai_ext_is_row16(dst);
    GGML_ASSERT(ggml_cuda_is_aligned(dst->src[3], 16) && localai_ext_sm_rows_aligned(x) && localai_ext_sm_rows_aligned(dst));
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: sm.write fired n=%lld streams=%d rows %s to %s\n", (long long) x->ne[1], (int) x->ne[0],
            in16 ? "16" : "32", out16 ? "16" : "32");
    }
    localai_ext_rows_fired[2].fetch_add(1);
    if (in16 && out16) {
        localai_ext_sm_write_run<half, half>(ctx, dst);
    } else if (in16) {
        localai_ext_sm_write_run<half, float>(ctx, dst);
    } else if (out16) {
        localai_ext_sm_write_run<float, half>(ctx, dst);
    } else {
        localai_ext_sm_write_run<float, float>(ctx, dst);
    }
}

// ---- the switches and the answer to the model builder

// The devices where a switch that is unset turns the ops of this file on. Each list holds the devices with a measurement
// in PATCHES.md, and the two lists are apart because the two steps do not gain on the same devices:
// - the 16-bit rows (speed and the change of the output, both measured at 4K and 16K on both models): Jetson Thor and
//   NVIDIA GB10. A discrete GPU is not in the list: nothing is measured there.
// - localai.hc.post with F32 rows (same bits, so speed only): Jetson Thor. On GB10 it measured no gain, so there the
//   node runs only together with the 16-bit rows.
static bool localai_ext_rows16_auto_device(const int device) {
    return localai_dev::auto_ext_rows16(localai_dev_props(device));
}

static bool localai_ext_hc_post_auto_device(const int device) {
    return localai_ext_adapter::is_thor(device);
}

bool localai_ext_rows16_device_ok(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    const int mode = localai_ext::rows16_mode();
    return mode == 2 || (mode == 1 && localai_ext_rows16_auto_device(device));
}

// localai.hc.post with F32 rows gives the bits of the upstream op, so it has an automatic mode: Jetson Thor, where it
// measured faster. Other GPUs take it with the switch at 1.
static bool localai_ext_hc_post_device_ok(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    const int mode = localai_ext::hc_post_mode();
    return mode == 1 || (mode == -1 && localai_ext_hc_post_auto_device(device));
}

bool localai_ext_rows_allowed(const int device, const ggml_tensor * op) {
    const char * id = localai_ext_op_id(op);
    if (id == nullptr) {
        return false;
    }
    if (strcmp(id, LOCALAI_EXT_OP_HC_POST) == 0) {
        if (!localai_ext_hc_post_check(op)) {
            return false;
        }
        // F32 rows: the switch of the node. 16-bit rows on a side (variant 1): the switch of the rows decides, and the
        // switch of the node only when it is 0 (so a device can take the rows where the F32 node alone gains nothing).
        if ((localai_ext_get_params(op).flags & LOCALAI_EXT_POST_LINK) && !localai_ext_link_device_ok(device)) {
            return false;
        }
        if (localai_ext_get_params(op).variant == 0) {
            return localai_ext_hc_post_device_ok(device);
        }
        return localai_ext::hc_post_mode() != 0 && localai_ext_rows16_device_ok(device);
    }
    if (!localai_ext_rows16_device_ok(device)) {
        return false;
    }
    if (strcmp(id, LOCALAI_EXT_OP_SM_READ) == 0) {
        return localai_ext_sm_read_check(op);
    }
    if (strcmp(id, LOCALAI_EXT_OP_SM_WRITE) == 0) {
        return localai_ext_sm_write_check(op);
    }
    return false;
}

const char * localai_ext_cuda_rows16_switch_state(const int device) {
    if (!localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_rows16_device_ok(device) ? "on" : "off";
}

const char * localai_ext_cuda_hc_post_switch_state(const int device) {
    if (!localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_hc_post_device_ok(device) ? "on" : "off";
}

#else // HIP and MUSA: the ops are not available, the model builder emits the upstream graph

bool localai_ext_cuda_hc_post_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

bool localai_ext_cuda_sm_read_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

bool localai_ext_cuda_sm_write_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_hc_post(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.hc.post is not available on this backend");
}

void localai_ext_cuda_sm_read(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.sm.read is not available on this backend");
}

void localai_ext_cuda_sm_write(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.sm.write is not available on this backend");
}

bool localai_ext_rows16_device_ok(const int device) {
    GGML_UNUSED(device);
    return false;
}

bool localai_ext_rows_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_rows16_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_hc_post_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
