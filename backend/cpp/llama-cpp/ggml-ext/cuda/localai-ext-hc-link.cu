// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the next read of the residual streams done in the pass that writes them comes from Basalt (MIT),
// https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// The linked form of localai.hc.post and localai.ffn.post on CUDA (see localai-ext-hc-link.h). One block per token, one
// thread per four values of a row (the block of the norm kernel of localai.hc.pre for the same row length), all the
// streams of the token: the thread computes the four new values of each stream with the expressions of the update
// kernel, stores them, and keeps the stored values for the norm of the next mix. The sum of squares, its block reduction,
// the row scale, the MUL by the norm weight and the q8_1 blocks then have the expressions of localai_ext_hc_quantize
// (localai-ext-hc.cu) for a block of n_embd/4 threads and one float4 per thread, so the image and the scales have the
// bits that localai.hc.pre would compute from the stored stream.
//
// Bytes per token of Qwen4-35B-A3B (n_embd 2048, 4 streams, 16-bit rows): the plain update and the norm kernel read the
// stream twice (16 KB each); the linked update reads it once. At ub 4096 that is 64 MB less per half layer.
//
// Exactness class: EXACT (LOCALAI_HC_LINK_EXACT). NVIDIA GPUs, prompt batches of 32 tokens or more, 4 streams, n_embd/4
// of 256, 512 or 1024 threads.
//
// The inject step (LOCALAI_EXT_POST_LINK_INJECT, switch LLAMA_LOCALAI_EXT_HC_LINK_INJECT) also computes the inject rows of
// the next mix: each thread multiplies its normalised values (F32, before the int8 rounding) by the Q8_0 weights of the
// 4 inject rows, and a block reduction per row gives the raw rows that the inject matmul of localai.hc.pre would give
// from the int8 image. localai.hc.pre then skips that matmul (it reads the whole image for 4 output rows). The values
// differ from the matmul in the last bits (no rounding of the activations to int8): exactness class NUMERIC
// (LOCALAI_HC_LINK_INJECT against the CPU reference, KLD on the model).

#include "localai-ext-rows16.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <cstdio>
#include <cstring>

#ifdef LOCALAI_EXT_CUDA

static_assert(LOCALAI_EXT_LINK_Q8_BYTES == sizeof(block_q8_1_mmq), "the link layout must follow block_q8_1_mmq");
static_assert(LOCALAI_EXT_LINK_Q8_VALUES == QK8_1_MMQ, "the link layout must follow QK8_1_MMQ");

namespace {

constexpr int LINK_HC = 4;

// the four values put4 stores, as get4 reads them back
static __device__ __forceinline__ float4 link_stored4(const float *, const float4 v) {
    return v;
}

static __device__ __forceinline__ float4 link_stored4(const half *, const float4 v) {
    const float2 a = __half22float2(__floats2half2_rn(localai_ext_rows::saturate(v.x), localai_ext_rows::saturate(v.y)));
    const float2 b = __half22float2(__floats2half2_rn(localai_ext_rows::saturate(v.z), localai_ext_rows::saturate(v.w)));
    return make_float4(a.x, a.y, b.x, b.y);
}

// block_reduce<SUM, NT> (common-reduce.cuh) of four values at once: each value takes the same warp sum, the same
// shared slot per warp and the same second warp sum as in four calls, so the same bits, with one barrier in place of
// four. s holds 4 x 32 floats.
template <int NT>
static __device__ __forceinline__ void link_reduce4(float v[LINK_HC], float (*s)[32]) {
    static_assert(NT > WARP_SIZE && NT <= 1024 && NT % WARP_SIZE == 0, "a block of whole warps, more than one");
    const int warp_id = threadIdx.x / WARP_SIZE;
    const int lane_id = threadIdx.x % WARP_SIZE;
#pragma unroll
    for (int i = 0; i < LINK_HC; ++i) {
        v[i] = warp_reduce_sum(v[i]);
    }
    if (lane_id == 0) {
#pragma unroll
        for (int i = 0; i < LINK_HC; ++i) {
            s[i][warp_id] = v[i];
        }
    }
    __syncthreads();
#pragma unroll
    for (int i = 0; i < LINK_HC; ++i) {
        v[i] = 0.0f;
        if (lane_id < NT / WARP_SIZE) {
            v[i] = s[i][lane_id];
        }
        v[i] = warp_reduce_sum(v[i]);
    }
}

// four int8 values of a Q8_0 block, at a 2-byte aligned address (the blocks are 34 bytes)
static __device__ __forceinline__ float4 link_q8_0_4(const char * blk, const int j) {
    const unsigned short * q = (const unsigned short *) (blk + 2 + j);
    const unsigned short a = q[0], b = q[1];
    return make_float4((float) (signed char) (a & 0xff), (float) (signed char) (a >> 8), (float) (signed char) (b & 0xff), (float) (signed char) (b >> 8));
}

// MODE 0: localai.hc.post (base is the block output). MODE 1: localai.ffn.post, sum form. MODE 2: localai.ffn.post, reduce form.
// INJ: the inject step, the raw inject rows of the next mix from the normalised values in F32 (wi: the Q8_0 rows of
// w_inject, one row of hc*n_embd values per stream; inj: [hc, T] F32)
template <int NT, typename XI, typename XO, int MODE, bool INJ>
static __global__ void __launch_bounds__(NT) localai_ext_link_kernel(
        const float * base, const XI * res, const float * inject, const float * shexp, const float * g,
        const float * weights, const float * expert_scale, const float * wn, XO * dst,
        block_q8_1_mmq * y, float * scales, const char * wi, const int64_t wi_nb1, float * inj,
        const int ncols, const int k, const int64_t n_tokens, const float scale, const float eps) {
    ggml_cuda_pdl_lc();
    constexpr int n_embd = 4*NT;
    const int64_t it = blockIdx.x;
    const int     q  = threadIdx.x;

    __shared__ float s_sum[LINK_HC][32];
    __shared__ float s_inj[LINK_HC][32];
    float pj[LINK_HC] = { 0.0f, 0.0f, 0.0f, 0.0f }; // the inject step: this thread's part of each inject row

    ggml_cuda_pdl_sync();

    // the block value of the update: localai_ext_hc_post_kernel, or localai_ext_ffn_post_kernel and its tail
    float4 xv;
    if constexpr (MODE == 0) {
        xv = ((const float4 *) (base + it*n_embd))[q];
    } else {
        float4 m;
        if constexpr (MODE == 2) {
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
        const float  sg = 1.0f / (1.0f + expf(-g[it]));
        const float4 b  = ((const float4 *) (shexp + it*n_embd))[q];
        xv.x = __fadd_rn(m.x, __fmul_rn(b.x, sg));
        xv.y = __fadd_rn(m.y, __fmul_rn(b.y, sg));
        xv.z = __fadd_rn(m.z, __fmul_rn(b.z, sg));
        xv.w = __fadd_rn(m.w, __fmul_rn(b.w, sg));
    }

    // the stream update, and the stored values for the norm
    float4 xs[LINK_HC];
#pragma unroll
    for (int ih = 0; ih < LINK_HC; ++ih) {
        const float   p   = scale * (1.0f / (1.0f + expf(-inject[it*LINK_HC + ih])));
        const int64_t row = (it*LINK_HC + ih)*n_embd;
        const float4  r   = localai_ext_rows::get4(res + row, q);
        float4 o;
        o.x = xv.x*p + r.x;
        o.y = xv.y*p + r.y;
        o.z = xv.z*p + r.z;
        o.w = xv.w*p + r.w;
        localai_ext_rows::put4(dst + row, q, o);
        xs[ih] = link_stored4(dst, o);
    }

    // localai_ext_hc_quantize<NT, 1, XO> for the rows (stream ih, token it): the sums of squares of the 4 rows, reduced
    // together (link_reduce4 keeps the bits of block_reduce)
    float tmp[LINK_HC];
#pragma unroll
    for (int ih = 0; ih < LINK_HC; ++ih) {
        tmp[ih] = 0.0f;
        tmp[ih] += xs[ih].x*xs[ih].x + xs[ih].y*xs[ih].y + xs[ih].z*xs[ih].z + xs[ih].w*xs[ih].w;
    }
    link_reduce4<NT>(tmp, s_sum);
#pragma unroll
    for (int ih = 0; ih < LINK_HC; ++ih) {
        const float rs = rsqrtf(tmp[ih] / ncols + eps); // ncols == n_embd, a run-time value as in the norm kernel

        if (q == 0) {
            scales[ih + (int64_t) LINK_HC*it] = rs;
        }

        float4 r = make_float4(rs*xs[ih].x, rs*xs[ih].y, rs*xs[ih].z, rs*xs[ih].w);
        const float4 mw = ((const float4 *) (wn + (int64_t) ih*n_embd))[q];
        r.x *= mw.x;
        r.y *= mw.y;
        r.z *= mw.z;
        r.w *= mw.w;

        if constexpr (INJ) {
            // the weights of the 4 values of the thread in each inject row: block (ih*n_embd + 4q)/32, values (4q)%32
            const int64_t col = (int64_t) ih*n_embd + 4*q;
            const int64_t off = (col/32)*34;
#pragma unroll
            for (int j = 0; j < LINK_HC; ++j) {
                const char * blk = wi + j*wi_nb1 + off;
                const float  d   = __half2float(*(const half *) blk);
                const float4 w4  = link_q8_0_4(blk, (int) (col % 32));
                pj[j] += d*(w4.x*r.x + w4.y*r.y + w4.z*r.z + w4.w*r.w);
            }
        }

        float amax = fabsf(r.x);
        amax = fmaxf(amax, fabsf(r.y));
        amax = fmaxf(amax, fabsf(r.z));
        amax = fmaxf(amax, fabsf(r.w));
#pragma unroll
        for (int offset = 32/8; offset > 0; offset >>= 1) {
            amax = fmaxf(amax, ggml_cuda_shfl_xor(amax, offset, WARP_SIZE));
        }

        const float d_inv = 127.0f / amax;
        char4 qv;
        qv.x = roundf(r.x*d_inv);
        qv.y = roundf(r.y*d_inv);
        qv.z = roundf(r.z*d_inv);
        qv.w = roundf(r.w*d_inv);
        const float d = 1.0f / d_inv;

        const int64_t i0  = (int64_t) ih*n_embd + 4*q;
        const int64_t ib  = (i0 / QK8_1_MMQ)*n_tokens + it;
        const int     iqs = i0 % QK8_1_MMQ;
        ((char4 *) y[ib].qs)[iqs/4] = qv;
        if (iqs % 32 == 0) {
            y[ib].d4[iqs/32] = d;
        }
    }

    if constexpr (INJ) {
        link_reduce4<NT>(pj, s_inj);
        if (q == 0) {
            *(float4 *) (inj + it*LINK_HC) = make_float4(pj[0], pj[1], pj[2], pj[3]);
        }
    }
}

template <int NT, typename XI, typename XO, int MODE, bool INJ>
static void localai_ext_link_launch(ggml_backend_cuda_context & ctx, ggml_tensor * dst, const int64_t T) {
    const localai_ext_params p = localai_ext_get_params(dst);
    const ggml_tensor * res = dst->src[1];
    const int64_t n_embd = res->ne[0];
    const int64_t hc     = res->ne[1];
    const localai_ext_link_layout l = localai_ext_link_layout_of(n_embd, hc, T, ggml_type_size(dst->type));
    char * buf = (char *) dst->data;

    const ggml_tensor * wn = localai_ext_link_norm(dst);
    const ggml_tensor * wi = localai_ext_link_inject_w(dst);
    const float * shexp   = MODE == 0 ? nullptr : (const float *) dst->src[3]->data;
    const float * g       = MODE == 0 ? nullptr : (const float *) dst->src[4]->data;
    const float * weights = MODE == 2 ? (const float *) dst->src[5]->data : nullptr;
    const float * escale  = MODE == 2 && (p.flags & LOCALAI_EXT_FFN_POST_ESCALE) ? (const float *) dst->src[6]->data : nullptr;

    const ggml_cuda_kernel_launch_params lp(dim3((unsigned) T, 1, 1), dim3(NT, 1, 1), 0, ctx.stream());
    ggml_cuda_kernel_launch(localai_ext_link_kernel<NT, XI, XO, MODE, INJ>, lp,
        (const float *) dst->src[0]->data, (const XI *) res->data, (const float *) dst->src[2]->data, shexp, g, weights, escale,
        (const float *) wn->data, (XO *) buf, (block_q8_1_mmq *) (buf + l.image), (float *) (buf + l.scales),
        INJ ? (const char *) wi->data : nullptr, INJ ? (int64_t) wi->nb[1] : 0, INJ ? (float *) (buf + l.inject) : nullptr, (int) n_embd,
        MODE == 2 ? (int) p.n_lo : 0, T, p.scale, p.eps);
    CUDA_CHECK(cudaGetLastError());
}

template <typename XI, typename XO, int MODE, bool INJ>
static void localai_ext_link_nt_inj(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const int64_t n4 = dst->src[1]->ne[0]/4;
    const int64_t T  = dst->src[1]->ne[2];
    switch (n4) {
        case 256:  localai_ext_link_launch<256,  XI, XO, MODE, INJ>(ctx, dst, T); break;
        case 512:  localai_ext_link_launch<512,  XI, XO, MODE, INJ>(ctx, dst, T); break;
        case 1024: localai_ext_link_launch<1024, XI, XO, MODE, INJ>(ctx, dst, T); break;
        default: GGML_ABORT("localai link: a row of %lld values", (long long) (4*n4));
    }
}

template <typename XI, typename XO, int MODE>
static void localai_ext_link_nt(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (localai_ext_link_has_inject(dst)) {
        localai_ext_link_nt_inj<XI, XO, MODE, true>(ctx, dst);
    } else {
        localai_ext_link_nt_inj<XI, XO, MODE, false>(ctx, dst);
    }
}

template <int MODE>
static void localai_ext_link_types(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const bool in16  = localai_ext_is_row16(dst->src[1]);
    const bool out16 = localai_ext_is_row16(dst);
    if (in16 && out16) {
        localai_ext_link_nt<half, half, MODE>(ctx, dst);
    } else if (in16) {
        localai_ext_link_nt<half, float, MODE>(ctx, dst);
    } else if (out16) {
        localai_ext_link_nt<float, half, MODE>(ctx, dst);
    } else {
        localai_ext_link_nt<float, float, MODE>(ctx, dst);
    }
}

} // namespace

bool localai_ext_link_check(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    if ((p.flags & LOCALAI_EXT_POST_LINK) == 0) {
        return true; // the plain form: nothing to check here
    }
    const ggml_tensor * res = op->src[1];
    const ggml_tensor * wn  = localai_ext_link_norm(op);
    if (res == nullptr || wn == nullptr) {
        return false;
    }
    const int64_t n_embd = res->ne[0];
    const int64_t hc     = res->ne[1];
    const int64_t T      = res->ne[2];
    const int64_t n4     = n_embd/4;
    if (hc != LINK_HC || (n4 != 256 && n4 != 512 && n4 != 1024) || T < 32 || T > UINT16_MAX) {
        return false;
    }
    if (wn->type != GGML_TYPE_F32 || !ggml_is_contiguous(wn) || wn->ne[0] != n_embd || wn->ne[1] != hc || wn->ne[2] != 1 || wn->ne[3] != 1 ||
            (wn->view_offs % 16) != 0) {
        return false;
    }
    const localai_ext_link_layout l = localai_ext_link_layout_of(n_embd, hc, T, ggml_type_size(op->type));
    if (localai_ext_link_has_inject(op)) {
        // the inject step: hc Q8_0 rows of hc*n_embd values, rows on 2 bytes (the scale is a half)
        const ggml_tensor * wi = localai_ext_link_inject_w(op);
        if (wi == nullptr || wi == wn || wi->type != GGML_TYPE_Q8_0 || wi->ne[0] != hc*n_embd || wi->ne[1] != hc || wi->ne[2] != 1 ||
                wi->ne[3] != 1 || wi->nb[0] != ggml_type_size(GGML_TYPE_Q8_0) || (wi->nb[1] % 2) != 0 || ((uintptr_t) wi->view_offs % 2) != 0) {
            return false;
        }
    }
    if (op->ne[1] != 1 || op->ne[2] != 1 || op->ne[3] != 1 || (size_t) op->ne[0]*ggml_type_size(op->type) < l.bytes ||
            !ggml_is_contiguous(op) || (op->view_offs % 16) != 0 || (op->flags & GGML_TENSOR_FLAG_OUTPUT)) {
        return false;
    }
    return true;
}

bool localai_ext_link_device_ok(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    const int mode = localai_ext::hc_link_mode();
    return mode == 1 || (mode == -1 && localai_dev::auto_ext_hc_link(localai_dev_props(device)));
}

void localai_ext_cuda_link_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_ASSERT(localai_ext_link_check(dst) && ggml_cuda_is_aligned(dst, 16)); // the parts of the buffer sit on 256 bytes from its start
    const char * id = localai_ext_op_id(dst);
    const localai_ext_params p = localai_ext_get_params(dst);
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: link fired %s T=%lld n_embd=%lld rows %s to %s\n", id, (long long) dst->src[1]->ne[2],
            (long long) dst->src[1]->ne[0], localai_ext_is_row16(dst->src[1]) ? "16" : "32", localai_ext_is_row16(dst) ? "16" : "32");
    }
    if (strcmp(id, LOCALAI_EXT_OP_HC_POST) == 0) {
        localai_ext_link_types<0>(ctx, dst);
    } else if (p.flags & LOCALAI_EXT_FFN_POST_REDUCE) {
        localai_ext_link_types<2>(ctx, dst);
    } else {
        localai_ext_link_types<1>(ctx, dst);
    }
}

const char * localai_ext_cuda_hc_link_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_link_device_ok(device) ? "on" : "off";
}

#else // HIP and MUSA: the update nodes are not available, so neither is their linked form

bool localai_ext_link_check(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

bool localai_ext_link_device_ok(const int device) {
    GGML_UNUSED(device);
    return false;
}

void localai_ext_cuda_link_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("the linked update is not available on this backend");
}

const char * localai_ext_cuda_hc_link_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
