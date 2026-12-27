// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: one quantised image of the mix input for every projection that reads it, and the gate and the mix of the
// streams in the epilogue of the gate product, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0
// (an idea only, no code of it).
//
// localai.hc.few on CUDA: the mix of the hyper-connection streams (localai.hc.pre, see localai-ext-hc.cu) for a decode or
// verify step of 1 to 16 tokens, split layout (hc_down and hc_inject are two tensors). The upstream graph for it is
//
//   RMS_NORM, MUL(w_norm) -> MUL_MAT(hc_down) [quantises xn] -> SCALE -> SILU -> MUL_MAT(hc_up) [quantises lo]
//   -> DSV4_HC_PRE(xn, gate)        and        MUL_MAT(hc_inject) [quantises xn again] -> SCALE
//
// about 11 kernels. This op runs
//
//   1. the norm (rms_norm_f32 with the MUL, as the upstream kernel computes it), xn in F32;
//   2. the input of the matmul that hc_down and hc_inject take at this width, once: the q8_1 rows of the mat-vec (MMVQ),
//      written by the norm kernel, or the image of the few-row MMQ, written by its upstream quantiser;
//   3. the upstream matmul kernels of hc_down and hc_inject on that one image;
//   4. when hc_up takes the mat-vec (Q8_0, 256 columns, up to 8 tokens): one kernel for the SCALE, the SILU, the q8_1
//      rows of lo, the hc_up dot products in the order of the mat-vec kernel, the sigmoid gate and the mean over the
//      streams, and the SCALE of the inject rows. The gate never goes to memory. Otherwise the upstream matmul of hc_up
//      and two small kernels with the expressions of the upstream ones.
//
// Every value is computed with the expression of the upstream kernel it replaces, in the same order, so the output has
// the bits of the upstream nodes at every width (test LOCALAI_HC_FEW_EXACT). Exactness class: EXACT.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>

#ifdef LOCALAI_EXT_CUDA

static constexpr int EXT_HCF_K      = 256; // columns of hc_up (the low rank) the gate kernel takes
static constexpr int EXT_HCF_TI     = 8;   // values of a stream row per block of the gate kernel (one per warp)
static constexpr int EXT_HCF_HC     = 4;   // streams the gate kernel takes
static constexpr int EXT_HCF_MAX_T  = LOCALAI_EXT_HC_FEW_MAX_TOKENS;
static constexpr int EXT_HCF_GATE_T = 8;   // tokens of the gate kernel (MMVQ_MAX_BATCH_SIZE)
static_assert(EXT_HCF_GATE_T == MMVQ_MAX_BATCH_SIZE, "the gate kernel stands for the mat-vec, which takes up to MMVQ_MAX_BATCH_SIZE columns");
static_assert(QR8_0 == 1 && QI8_0 == 8 && VDR_Q8_0_Q8_1_MMVQ == 2, "Q8_0 mat-vec geometry changed: the lane order of the gate kernel must follow");

// 1. rms_norm_f32 (norm.cu, the float4 path with a block of one row) and the MUL that follows it: one block per (stream,
// token). The block size and the float4 per thread are the ones rms_norm_f32_dispatch picks for the same row length (the
// choice does not depend on the number of rows). Same expressions as localai_ext_hc_quantize in localai-ext-hc.cu.
// With q8, the kernel also writes the q8_1 rows of the mat-vec ([TAG_CONVERT_SCRATCH] of norm.cu: 8 lanes a block). The
// largest magnitude and the integer sum do not depend on the order, so these are the bits quantize_q8_1 writes.
template <int block_size, int vpt, bool q8>
static __global__ void localai_ext_hc_few_norm(const float * x, const float * w, float * xn, block_q8_1 * yq, const int ncols, const float eps) {
    ggml_cuda_pdl_lc();
    const int hc    = gridDim.x;
    const int row   = blockIdx.x;
    const int token = blockIdx.y;
    const int tid   = threadIdx.x;

    __shared__ float s_sum[32];

    ggml_cuda_pdl_sync();

    const int64_t  off    = ((int64_t) token*hc + row)*ncols;
    const float4 * x4     = (const float4 *) (x + off);
    const float4 * w4     = (const float4 *) (w + (int64_t) row*ncols);
    float4       * d4     = (float4 *) (xn + off);
    const int      ncols4 = ncols / 4;

    float4 xs[vpt];
    float  tmp = 0.0f;

#pragma unroll
    for (int k = 0; k < vpt; k++) {
        const int i = tid + k*block_size;
        if (i < ncols4) {
            xs[k] = x4[i];
            tmp += xs[k].x*xs[k].x + xs[k].y*xs[k].y + xs[k].z*xs[k].z + xs[k].w*xs[k].w;
        }
    }
    tmp = block_reduce<block_reduce_method::SUM, block_size>(tmp, s_sum);
    const float scale = rsqrtf(tmp / ncols + eps);

#pragma unroll
    for (int k = 0; k < vpt; k++) {
        const int i = tid + k*block_size;
        if (i < ncols4) {
            float4 r = make_float4(scale*xs[k].x, scale*xs[k].y, scale*xs[k].z, scale*xs[k].w);
            const float4 m = w4[i];
            r.x *= m.x;
            r.y *= m.y;
            r.z *= m.z;
            r.w *= m.w;
            d4[i] = r;
            xs[k] = r;
        }
    }

    if constexpr (q8) {
        // the row of a token is the hc stream rows one after the other: hc*ncols values, a multiple of MATRIX_ROW_PADDING
        block_q8_1 * q8r = yq + off/QK8_1;
#pragma unroll
        for (int k = 0; k < vpt; k++) {
            const int  i     = tid + k*block_size;
            const bool valid = i < ncols4;

            const float4 v = valid ? xs[k] : make_float4(0.0f, 0.0f, 0.0f, 0.0f);
            float amax = fmaxf(fmaxf(fabsf(v.x), fabsf(v.y)), fmaxf(fabsf(v.z), fabsf(v.w)));
            amax = warp_reduce_max<8>(amax);

            const float d = amax / 127.0f;
            const int8_t q0 = amax == 0.0f ? 0 : roundf(v.x / d);
            const int8_t q1 = amax == 0.0f ? 0 : roundf(v.y / d);
            const int8_t q2 = amax == 0.0f ? 0 : roundf(v.z / d);
            const int8_t q3 = amax == 0.0f ? 0 : roundf(v.w / d);

            const int sum = warp_reduce_sum<8>((int) q0 + q1 + q2 + q3);

            if (valid) {
                block_q8_1 * b = q8r + i/8;
                char4 qv;
                qv.x = q0; qv.y = q1; qv.z = q2; qv.w = q3;
                ((char4 *) b->qs)[i % 8] = qv;
                if (i % 8 == 0) {
                    b->ds = make_half2(d, d * sum);
                }
            }
        }
    }
}

template <int block_size, int vpt>
static void localai_ext_hc_few_norm_launch(const float * x, const float * w, float * xn, block_q8_1 * yq, const int ncols, const int hc,
        const int64_t T, const float eps, cudaStream_t stream) {
    const ggml_cuda_kernel_launch_params lp(dim3((unsigned) hc, (unsigned) T, 1), dim3(block_size, 1, 1), 0, stream);
    if (yq != nullptr) {
        ggml_cuda_kernel_launch(localai_ext_hc_few_norm<block_size, vpt, true>, lp, x, w, xn, yq, ncols, eps);
    } else {
        ggml_cuda_kernel_launch(localai_ext_hc_few_norm<block_size, vpt, false>, lp, x, w, xn, yq, ncols, eps);
    }
}

// yq: the q8_1 rows of the mat-vec to write as well, or nullptr
static void localai_ext_hc_few_norm_run(const float * x, const float * w, float * xn, block_q8_1 * yq, const int ncols, const int hc,
        const int64_t T, const float eps, cudaStream_t stream) {
    const int n4 = ncols / 4;
    if (n4 <= 128) {
        localai_ext_hc_few_norm_launch<128, 1>(x, w, xn, yq, ncols, hc, T, eps, stream);
    } else if (n4 <= 256) {
        localai_ext_hc_few_norm_launch<256, 1>(x, w, xn, yq, ncols, hc, T, eps, stream);
    } else if (n4 <= 512) {
        localai_ext_hc_few_norm_launch<512, 1>(x, w, xn, yq, ncols, hc, T, eps, stream);
    } else if (n4 <= 1024) {
        localai_ext_hc_few_norm_launch<1024, 1>(x, w, xn, yq, ncols, hc, T, eps, stream);
    } else {
        GGML_ASSERT(n4 <= 4096);
        localai_ext_hc_few_norm_launch<1024, 4>(x, w, xn, yq, ncols, hc, T, eps, stream);
    }
    CUDA_CHECK(cudaGetLastError());
}

// 4. The gate kernel. hc_up is Q8_0 with 256 columns, so the mat-vec kernel (mmvq.cu) gives each output row to lane l of
// warp 0 as the term of block l/4 and ints 2 (l%4), 2 (l%4) + 1 (vec_dot_q8_0_q8_1), added to 0.0f, plus the zero
// partial sums of the other warps, then warp_reduce_sum (XOR butterfly 16 .. 1). For any number of warps, rows per block
// and columns that the mat-vec picks, no thread has a second block, so this is the value of every output. Its input is
// quantize_q8_1 (quantize.cu) of lo = silu(scale*raw + bias), which this kernel computes in shared memory: the 8 blocks
// of 32 values of each token, one warp a block. The epilogue is DSV4_HC_PRE<gated> (dsv4-hc.cu) with xn read from
// memory as the upstream kernel reads it.
//
// A block takes EXT_HCF_TI values i0 of the stream row, one per warp; a warp computes the gate of the 4 streams of its
// i0 for every token, so the mean over the streams needs no shared memory.
static_assert(EXT_HCF_TI*WARP_SIZE == EXT_HCF_K, "the prologue of the gate kernel takes one value of the low-rank row a thread");

template <int ncols>
static __global__ void __launch_bounds__(EXT_HCF_TI*WARP_SIZE, 1) localai_ext_hc_few_gate(
        const float * raw_lo, const float * raw_inj, float * inject, const char * wu, const int64_t wu_nb1,
        const float * xn, float * mixed, const int n_embd, const int ld_lo, const int ld_inj, const float scale, const float bias) {
    ggml_cuda_pdl_lc();
    constexpr int hc   = EXT_HCF_HC;
    const int     lane = threadIdx.x % WARP_SIZE;
    const int     warp = threadIdx.x / WARP_SIZE;
    const int     i0   = blockIdx.x*EXT_HCF_TI + warp;

    __shared__ block_q8_1 ys[ncols*(EXT_HCF_K/QK8_1)];

    // the weights are constant: start their reads before the wait for the previous kernel (L2 prefetch, the rows of the
    // warp are 4 x 272 bytes)
    if (lane < hc*3) {
        const int ih = lane / 3;
        const int c  = lane % 3;
        ggml_cuda_prefetch_l2(wu + ((int64_t) ih*n_embd + i0)*wu_nb1 + c*128);
    }

    ggml_cuda_pdl_sync();

    // SCALE (scale.cu: scale*x + bias), SILU (unary.cu), quantize_q8_1 of each block of 32 values
#pragma unroll
    for (int t = 0; t < ncols; ++t) {
        const int   k  = threadIdx.x; // value of the low-rank row, warp = q8_1 block
        const float v  = scale * raw_lo[t*ld_lo + k] + bias;
        const float xi = ggml_cuda_op_silu_single(v);

        const float  amax = warp_reduce_max<QK8_1>(fabsf(xi));
        const float  d    = amax / 127.0f;
        const int8_t q    = amax == 0.0f ? 0 : roundf(xi / d);
        const int    sum  = warp_reduce_sum<QK8_1, true>((int) q);

        block_q8_1 & yb = ys[t*(EXT_HCF_K/QK8_1) + warp];
        yb.qs[lane] = q;
        if (lane == 0) {
            yb.ds = make_half2(d, d * sum);
        }
    }

    // the SCALE of the inject rows
    if (blockIdx.x == 0 && threadIdx.x < hc*ncols) {
        inject[threadIdx.x] = scale * raw_inj[(threadIdx.x/hc)*ld_inj + threadIdx.x%hc] + bias;
    }

    __syncthreads();

    const int kbx = lane / (QI8_0/VDR_Q8_0_Q8_1_MMVQ);
    const int kqs = VDR_Q8_0_Q8_1_MMVQ * (lane % (QI8_0/VDR_Q8_0_Q8_1_MMVQ));

    float g[hc][ncols];
#pragma unroll
    for (int ih = 0; ih < hc; ++ih) {
        const char * row = wu + ((int64_t) ih*n_embd + i0)*wu_nb1;
#pragma unroll
        for (int t = 0; t < ncols; ++t) {
            float tmp = 0.0f;
            tmp += vec_dot_q8_0_q8_1(row, &ys[t*(EXT_HCF_K/QK8_1) + kbx], kbx, kqs);
            g[ih][t] = warp_reduce_sum<WARP_SIZE, true>(tmp);
        }
    }

    // DSV4_HC_PRE<gated>: lane t writes token t
#pragma unroll
    for (int t = 0; t < ncols; ++t) {
        if (lane == t) {
            float sum = 0.0f;
#pragma unroll
            for (int ih = 0; ih < hc; ++ih) {
                const float xv = xn[((int64_t) t*hc + ih)*n_embd + i0];
                const float wv = 1.0f / (1.0f + expf(-g[ih][t]));
                sum += xv * wv;
            }
            mixed[(int64_t) t*n_embd + i0] = scale * sum;
        }
    }
}

// 4b. The gate kernel with the warp sums reduced together (localai_ext_hc_few_tr, core/localai-ext-hc-few-tr.h). The
// prologue, the dot products and the epilogue are the ones of localai_ext_hc_few_gate. The 4 x ncols sums of a warp
// (index t*4 + ih, padded with zeros to NP, a power of two) are reduced in the 5 steps of warp_reduce_sum (XOR 16 ..
// 1): while a lane holds n > 1 values, it keeps the upper half when its bit of the step is set, else the lower half,
// sends the other half to its partner and adds what the partner sends: keep + received, the two terms of x +
// shfl_xor(x) (an addition of two floats does not depend on their order). Each value is the same tree of additions as
// warp_reduce_sum of it, so it has its bits. After the steps lane l holds value l >> (5 - log2(NP)).
template <int NP, bool is_max = false>
static __device__ __forceinline__ float localai_ext_hc_few_tr_reduce(float (&v)[NP], const int lane) {
    static_assert(NP >= 1 && NP <= 32 && (NP & (NP - 1)) == 0, "the values of a warp are a power of two up to 32");
    int n = NP;
#pragma unroll
    for (int m = WARP_SIZE/2; m > 0; m >>= 1) {
        if (n > 1) {
            const bool up = (lane & m) != 0;
#pragma unroll
            for (int i = 0; i < NP/2; ++i) {
                if (i < n/2) {
                    const float keep = up ? v[i + n/2] : v[i];
                    const float send = up ? v[i] : v[i + n/2];
                    const float recv = ggml_cuda_shfl_xor(send, m, WARP_SIZE);
                    v[i] = is_max ? fmaxf(keep, recv) : keep + recv;
                }
            }
            n /= 2;
        } else {
            const float recv = ggml_cuda_shfl_xor(v[0], m, WARP_SIZE);
            v[0] = is_max ? fmaxf(v[0], recv) : v[0] + recv;
        }
    }
    return v[0];
}

template <int ncols>
static __global__ void __launch_bounds__(EXT_HCF_TI*WARP_SIZE, 1) localai_ext_hc_few_gate_tr(
        const float * raw_lo, const float * raw_inj, float * inject, const char * wu, const int64_t wu_nb1,
        const float * xn, float * mixed, const int n_embd, const int ld_lo, const int ld_inj, const float scale, const float bias) {
    ggml_cuda_pdl_lc();
    constexpr int hc   = EXT_HCF_HC;
    constexpr int NV   = hc*ncols;
    constexpr int NP   = NV <= 4 ? 4 : NV <= 8 ? 8 : NV <= 16 ? 16 : 32;
    constexpr int sh   = NP == 4 ? 3 : NP == 8 ? 2 : NP == 16 ? 1 : 0; // value j is in lane j << sh
    static_assert(NV <= 32, "the gate kernel takes up to 8 tokens");
    const int     lane = threadIdx.x % WARP_SIZE;
    const int     warp = threadIdx.x / WARP_SIZE;
    const int     i0   = blockIdx.x*EXT_HCF_TI + warp;

    __shared__ block_q8_1 ys[ncols*(EXT_HCF_K/QK8_1)];

    if (lane < hc*3) {
        const int ih = lane / 3;
        const int c  = lane % 3;
        ggml_cuda_prefetch_l2(wu + ((int64_t) ih*n_embd + i0)*wu_nb1 + c*128);
    }

    ggml_cuda_pdl_sync();

    // the amax of each token over the 32 values of the block of this warp, reduced together as the sums below (a
    // maximum does not depend on the order: the same value as warp_reduce_max)
    constexpr int NT  = ncols <= 1 ? 1 : ncols <= 2 ? 2 : ncols <= 4 ? 4 : 8;
    constexpr int sht = NT == 1 ? 5 : NT == 2 ? 4 : NT == 4 ? 3 : 2; // the amax of token t is in lane t << sht
    float xs[ncols];
    float am[NT];
#pragma unroll
    for (int t = 0; t < NT; ++t) {
        am[t] = 0.0f;
    }
#pragma unroll
    for (int t = 0; t < ncols; ++t) {
        const float v = scale * raw_lo[t*ld_lo + threadIdx.x] + bias;
        xs[t] = ggml_cuda_op_silu_single(v);
        am[t] = fabsf(xs[t]);
    }
    const float aml = NT == 1 ? warp_reduce_max<QK8_1>(am[0]) : localai_ext_hc_few_tr_reduce<NT, true>(am, lane);

#pragma unroll
    for (int t = 0; t < ncols; ++t) {
        const float xi = xs[t];

        const float  amax = NT == 1 ? aml : ggml_cuda_shfl(aml, t << sht, WARP_SIZE);
        const float  d    = amax / 127.0f;
        const int8_t q    = amax == 0.0f ? 0 : roundf(xi / d);
        const int    sum  = warp_reduce_sum<QK8_1, true>((int) q);

        block_q8_1 & yb = ys[t*(EXT_HCF_K/QK8_1) + warp];
        yb.qs[lane] = q;
        if (lane == 0) {
            yb.ds = make_half2(d, d * sum);
        }
    }

    if (blockIdx.x == 0 && threadIdx.x < hc*ncols) {
        inject[threadIdx.x] = scale * raw_inj[(threadIdx.x/hc)*ld_inj + threadIdx.x%hc] + bias;
    }

    __syncthreads();

    const int kbx = lane / (QI8_0/VDR_Q8_0_Q8_1_MMVQ);
    const int kqs = VDR_Q8_0_Q8_1_MMVQ * (lane % (QI8_0/VDR_Q8_0_Q8_1_MMVQ));

    float g[NP];
#pragma unroll
    for (int j = NV; j < NP; ++j) {
        g[j] = 0.0f;
    }
#pragma unroll
    for (int ih = 0; ih < hc; ++ih) {
        const char * row = wu + ((int64_t) ih*n_embd + i0)*wu_nb1;
#pragma unroll
        for (int t = 0; t < ncols; ++t) {
            float tmp = 0.0f;
            tmp += vec_dot_q8_0_q8_1(row, &ys[t*(EXT_HCF_K/QK8_1) + kbx], kbx, kqs);
            g[t*hc + ih] = tmp;
        }
    }
    const float gl = localai_ext_hc_few_tr_reduce<NP>(g, lane);

    // DSV4_HC_PRE<gated>: lane t writes token t, with its 4 gates from the lanes that hold them
    const int tl = lane < ncols ? lane : ncols - 1;
    float gt[hc];
#pragma unroll
    for (int ih = 0; ih < hc; ++ih) {
        gt[ih] = ggml_cuda_shfl(gl, (tl*hc + ih) << sh, WARP_SIZE);
    }
    if (lane < ncols) {
        float sum = 0.0f;
#pragma unroll
        for (int ih = 0; ih < hc; ++ih) {
            const float xv = xn[((int64_t) lane*hc + ih)*n_embd + i0];
            const float wv = 1.0f / (1.0f + expf(-gt[ih]));
            sum += xv * wv;
        }
        mixed[(int64_t) lane*n_embd + i0] = scale * sum;
    }
}

// The path where hc_up does not take the mat-vec. SCALE and SILU of the low-rank rows (localai_ext_hc_lo of
// localai-ext-hc.cu, the expressions of scale.cu and unary.cu) and the SCALE of the inject rows.
static __global__ void localai_ext_hc_few_lo(
        const float * raw_lo, float * lo, const float * raw_inj, float * inject, const int n_lo, const int hc, const int T,
        const int ld_lo, const int ld_inj, const float scale, const float bias) {
    ggml_cuda_pdl_lc();
    const int i = blockIdx.x * blockDim.x + threadIdx.x;
    if (i >= (n_lo + hc)*T) {
        return;
    }
    ggml_cuda_pdl_sync();
    if (i < n_lo*T) {
        const float v = scale * raw_lo[(i/n_lo)*ld_lo + i%n_lo] + bias;
        lo[i] = ggml_cuda_op_silu_single(v);
    } else {
        const int j = i - n_lo*T;
        inject[j] = scale * raw_inj[(j/hc)*ld_inj + j%hc] + bias;
    }
}

// DSV4_HC_PRE<gated> (dsv4-hc.cu) with xn and the gate from memory, contiguous [n_embd, hc, T]
static __global__ void localai_ext_hc_few_mix(
        const float * xn, const float * gate, float * mixed, const int n_embd, const int hc, const int T, const float scale) {
    ggml_cuda_pdl_lc();
    const int64_t ir = (int64_t) blockIdx.x * blockDim.x + threadIdx.x;
    if (ir >= (int64_t) n_embd*T) {
        return;
    }
    ggml_cuda_pdl_sync();
    const int64_t i0 = ir % n_embd;
    const int64_t it = ir / n_embd;
    float sum = 0.0f;
    for (int64_t ih = 0; ih < hc; ++ih) {
        const float xv = xn[(it*hc + ih)*n_embd + i0];
        const float wv = 1.0f / (1.0f + expf(-gate[(it*hc + ih)*n_embd + i0]));
        sum += xv * wv;
    }
    mixed[it*n_embd + i0] = scale * sum;
}

// the gate kernel takes this hc_up at this width on this device: Q8_0 rows of 256 values as stored, 4 streams, and the
// upstream matmul would run the mat-vec
static bool localai_ext_hc_few_gate_is_kernel(const ggml_tensor * wu, const int64_t n_lo, const int64_t hc, const int64_t n_embd,
        const int64_t T, const int device) {
    return wu->type == GGML_TYPE_Q8_0 && n_lo == EXT_HCF_K && hc == EXT_HCF_HC && T <= EXT_HCF_GATE_T &&
        wu->nb[1] == (EXT_HCF_K/QK8_0)*sizeof(block_q8_0) && (n_embd % EXT_HCF_TI) == 0 && (wu->view_offs % 2) == 0 &&
        localai_ext_adapter::mul_mat_path(wu, T, device) == localai_ext_adapter::mm_path::mmvq;
}

// what the node needs of its shapes and types, and on this device the matmul paths it stands for
static bool localai_ext_hc_few_check(const ggml_tensor * op, const int device) {
    const ggml_tensor * x  = op->src[0];
    const ggml_tensor * wn = op->src[1];
    const ggml_tensor * wd = op->src[2];
    const ggml_tensor * wu = op->src[3];
    const ggml_tensor * wi = op->src[4];
    if (x == nullptr || wn == nullptr || wd == nullptr || wu == nullptr || wi == nullptr) {
        return false; // the split layout only
    }

    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != 0 || (p.flags & LOCALAI_EXT_HC_PRE_SPLIT) == 0) {
        return false;
    }

    const int64_t n_embd = x->ne[0];
    const int64_t hc     = x->ne[1];
    const int64_t T      = x->ne[2];
    const int64_t n_lo   = p.n_lo;

    // F32 streams, 1 to 16 tokens, the float4 path of the norm with a block that the row fills (as localai.hc.pre)
    if (x->type != GGML_TYPE_F32 || x->ne[3] != 1 || !ggml_is_contiguous(x) || hc < 2 || T < 1 || T > EXT_HCF_MAX_T ||
            n_embd % 128 != 0 || n_embd/4 > 4096 || (hc*n_embd) % MATRIX_ROW_PADDING != 0 || (x->view_offs % 16) != 0) {
        return false;
    }
    {
        const int64_t n4 = n_embd/4;
        if (!(n4 == 128 || n4 == 256 || n4 == 512 || n4 == 1024 || (n4 > 1024 && n4 % 512 == 0))) {
            return false;
        }
    }
    if (wn->type != GGML_TYPE_F32 || !ggml_is_contiguous(wn) || wn->ne[0] != n_embd || wn->ne[1] != hc ||
            wn->ne[2] != 1 || wn->ne[3] != 1 || (wn->view_offs % 16) != 0) {
        return false;
    }
    if (op->type != GGML_TYPE_F32 || op->ne[0] != (n_embd + hc)*T || op->ne[1] != 1 || op->ne[2] != 1 || op->ne[3] != 1 ||
            !ggml_is_contiguous(op)) {
        return false;
    }
    if (n_lo < 1 || p.scale != 1.0f/(float) hc || (op->flags & GGML_TENSOR_FLAG_OUTPUT)) {
        return false;
    }
    auto weight_ok = [](const ggml_tensor * w) {
        return ggml_is_quantized(w->type) && w->type != GGML_TYPE_NVFP4 && w->ne[2] == 1 && w->ne[3] == 1 && w->extra == nullptr &&
            w->nb[0] == ggml_type_size(w->type) && !(w->buffer && ggml_backend_buffer_get_usage(w->buffer) == GGML_BACKEND_BUFFER_USAGE_COMPUTE);
    };
    if (!weight_ok(wd) || !weight_ok(wi) || !weight_ok(wu)) {
        return false;
    }
    if (wd->ne[0] != hc*n_embd || wd->ne[1] != n_lo || wi->ne[0] != hc*n_embd || wi->ne[1] != hc ||
            wu->ne[0] != n_lo || wu->ne[1] != hc*n_embd) {
        return false;
    }

    if (device >= 0) {
        if (!localai_ext_adapter::is_nvidia(device) || localai_ext_adapter::warp_size_of(device) != WARP_SIZE) {
            return false;
        }
        // hc_down and hc_inject read one image: both take the same matmul at this width, the mat-vec or few-row MMQ of Q8_0
        const auto pd = localai_ext_adapter::mul_mat_path(wd, T, device);
        const auto pi = localai_ext_adapter::mul_mat_path(wi, T, device);
        if (pd != pi || wd->type != wi->type) {
            return false;
        }
        if (pd != localai_ext_adapter::mm_path::mmvq && !(pd == localai_ext_adapter::mm_path::mmq_few && wd->type == GGML_TYPE_Q8_0)) {
            return false;
        }
        // hc_up: the gate kernel, or the upstream matmul when it is one of the three the adapter can run
        if (!localai_ext_hc_few_gate_is_kernel(wu, n_lo, hc, n_embd, T, device) &&
                localai_ext_adapter::mul_mat_path(wu, T, device) == localai_ext_adapter::mm_path::other) {
            return false;
        }
    }
    return true;
}

static std::atomic<int64_t> localai_ext_hc_few_fired{0};

// The devices where the pair (the down and inject rows in one few-row MMQ launch, patch 0341) runs with its switch
// unset: NVIDIA GB10 only. On Jetson Thor a step of 4 tokens was 0.9% slower on the mean (PATCHES.md), so it stays off
// there. LLAMA_LOCALAI_EXT_HC_FEW_PAIR=1 runs it on every NVIDIA GPU that runs the node, 0 keeps two launches.
static bool localai_ext_hc_few_pair_on(const int device) {
    const int mode = localai_ext::hc_few_pair_mode();
    return mode == 1 || (mode == -1 && device >= 0 && device < ggml_cuda_info().device_count &&
                         ggml_cuda_info().devices[device].cc == GGML_CUDA_CC_GB10);
}

// the gate kernel with its warp sums reduced together (localai_ext_hc_few_tr): LLAMA_LOCALAI_EXT_HC_FEW_TR=1 on every
// NVIDIA GPU that runs the node, 0 off, unset the devices of localai_dev::auto_ext_hc_few_tr
static bool localai_ext_hc_few_tr_on(const int device) {
    static const int mode = localai_ext::hc_few_tr_mode();
    if (mode == 0 || device < 0 || device >= ggml_cuda_info().device_count) {
        return false;
    }
    return mode == 1 || localai_dev::auto_ext_hc_few_tr(localai_dev_props(device));
}

static int localai_ext_hc_few_device(const ggml_tensor * op) {
    // the device of the node is the one of its weights; a weight in no buffer yet (test-backend-ops asks before it
    // allocates) has no device but the current one
    return op->src[2] == nullptr ? -1 : op->src[2]->buffer == nullptr ? ggml_cuda_get_device() : localai_ext_cuda_buffer_device(op->src[2]);
}

bool localai_ext_cuda_hc_few_supported(const ggml_tensor * op) {
    const int device = localai_ext_hc_few_device(op);
    return device >= 0 && localai_ext_hc_few_check(op, device);
}

template <int ncols>
static void localai_ext_hc_few_gate_launch(const float * raw_lo, const float * raw_inj, float * inject, const ggml_tensor * wu,
        const float * xn, float * mixed, const int n_embd, const int ld_lo, const int ld_inj, const float scale, cudaStream_t stream) {
    const ggml_cuda_kernel_launch_params lp(dim3((unsigned) (n_embd/EXT_HCF_TI), 1, 1), dim3(EXT_HCF_TI*WARP_SIZE, 1, 1), 0, stream);
    if (localai_ext_hc_few_tr_on(ggml_cuda_get_device())) {
        ggml_cuda_kernel_launch(localai_ext_hc_few_gate_tr<ncols>, lp, raw_lo, raw_inj, inject, (const char *) wu->data, (int64_t) wu->nb[1],
            xn, mixed, n_embd, ld_lo, ld_inj, scale, 0.0f);
        return;
    }
    ggml_cuda_kernel_launch(localai_ext_hc_few_gate<ncols>, lp, raw_lo, raw_inj, inject, (const char *) wu->data, (int64_t) wu->nb[1],
        xn, mixed, n_embd, ld_lo, ld_inj, scale, 0.0f);
}

void localai_ext_cuda_hc_few(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (!localai_ext_hc_few_check(dst, ctx.device)) {
        GGML_ABORT("localai.hc.few: the node does not pass its check (the graph changed after the backend took it)");
    }
    const ggml_tensor * x  = dst->src[0];
    const ggml_tensor * wn = dst->src[1];
    const ggml_tensor * wd = dst->src[2];
    const ggml_tensor * wu = dst->src[3];
    const ggml_tensor * wi = dst->src[4];

    const localai_ext_params p = localai_ext_get_params(dst);
    const int     n_embd = (int) x->ne[0];
    const int     hc     = (int) x->ne[1];
    const int     T      = (int) x->ne[2];
    const int     n_lo   = p.n_lo;
    const int64_t K      = (int64_t) hc*n_embd;
    cudaStream_t  stream = ctx.stream();

    GGML_ASSERT(ggml_cuda_is_aligned(x, 16) && ggml_cuda_is_aligned(wn, 16));

    const auto path = localai_ext_adapter::mul_mat_path(wd, T, ctx.device);
    const bool gate = localai_ext_hc_few_gate_is_kernel(wu, n_lo, hc, n_embd, T, ctx.device);
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: hc.few fired T=%d n_embd=%d hc=%d n_lo=%d down=%s gate=%s pair=%d\n", T, n_embd, hc, n_lo,
            path == localai_ext_adapter::mm_path::mmvq ? "mmvq" : "mmq_few", gate ? "kernel" : "matmul",
            path != localai_ext_adapter::mm_path::mmvq && localai_ext_hc_few_pair_on(ctx.device) ? 1 : 0);
    }
    localai_ext_hc_few_fired.fetch_add(1);

    float * mixed  = (float *) dst->data;
    float * inject = mixed + (int64_t) n_embd*T;

    // one pool buffer: xn, its image, the raw down and inject rows
    auto align = [](size_t n) { return (n + 255) & ~(size_t) 255; };
    const size_t q8_bytes = localai_ext_adapter::mul_mat_image_bytes(path, wd->type, K, T);
    const size_t o_q8  = align((size_t) K*T*sizeof(float));
    const size_t o_lo  = o_q8 + align(q8_bytes);
    const size_t o_inj = o_lo + align((size_t) (n_lo + hc)*T*sizeof(float)); // room for the rows of the pair
    const size_t size  = o_inj + align((size_t) hc*T*sizeof(float));
    ggml_cuda_pool_alloc<char> buf(ctx.pool(), size);
    float * xn      = (float *) buf.get();
    void  * q8      = buf.get() + o_q8;
    float * raw_lo  = (float *) (buf.get() + o_lo);
    float * raw_inj = (float *) (buf.get() + o_inj);

    // 1. the norm, and 2. one image of xn: the q8_1 rows of the mat-vec in the same kernel, or the few-row MMQ quantiser
    const bool mmvq = path == localai_ext_adapter::mm_path::mmvq;
    localai_ext_hc_few_norm_run((const float *) x->data, (const float *) wn->data, xn, mmvq ? (block_q8_1 *) q8 : nullptr, n_embd, hc, T,
        p.eps, stream);
    if (!mmvq) {
        localai_ext_adapter::mul_mat_image_quantize(ctx, path, wd->type, xn, q8, K, T);
    }

    // 3. the down and the inject rows: with the pair (patch 0341, few-row MMQ) one launch writes both, the down rows and
    // then the inject rows of each token; else one launch each
    int ld_lo  = n_lo;
    int ld_inj = hc;
    if (!mmvq && localai_ext_hc_few_pair_on(ctx.device) &&
            localai_ext_adapter::mul_mat_pair_run(ctx, wd, wi, xn, q8, K, T, raw_lo)) {
        ld_lo   = n_lo + hc;
        ld_inj  = n_lo + hc;
        raw_inj = raw_lo + n_lo;
    } else {
        localai_ext_adapter::mul_mat_image_run(ctx, path, wd, xn, q8, K, T, raw_lo);
        localai_ext_adapter::mul_mat_image_run(ctx, path, wi, xn, q8, K, T, raw_inj);
    }

    // 4. the gate and the mean of the streams
    if (gate) {
        switch (T) {
            case 1: localai_ext_hc_few_gate_launch<1>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 2: localai_ext_hc_few_gate_launch<2>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 3: localai_ext_hc_few_gate_launch<3>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 4: localai_ext_hc_few_gate_launch<4>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 5: localai_ext_hc_few_gate_launch<5>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 6: localai_ext_hc_few_gate_launch<6>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 7: localai_ext_hc_few_gate_launch<7>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            case 8: localai_ext_hc_few_gate_launch<8>(raw_lo, raw_inj, inject, wu, xn, mixed, n_embd, ld_lo, ld_inj, p.scale, stream); break;
            default: GGML_ABORT("localai.hc.few: the gate kernel takes up to 8 tokens");
        }
        CUDA_CHECK(cudaGetLastError());
        return;
    }

    ggml_cuda_pool_alloc<float> lo(ctx.pool(), (size_t) n_lo*T);
    ggml_cuda_pool_alloc<float> g(ctx.pool(), (size_t) K*T);
    {
        const int n = (n_lo + hc)*T;
        ggml_cuda_kernel_launch(localai_ext_hc_few_lo, ggml_cuda_kernel_launch_params((unsigned) ((n + 255)/256), 256, 0, stream),
            (const float *) raw_lo, lo.get(), (const float *) raw_inj, inject, n_lo, hc, T, ld_lo, ld_inj, p.scale, 0.0f);
        CUDA_CHECK(cudaGetLastError());
    }
    localai_ext_adapter::mul_mat_plain(ctx, wu, lo.get(), n_lo, T, g.get());
    {
        const int64_t n = (int64_t) n_embd*T;
        ggml_cuda_kernel_launch(localai_ext_hc_few_mix, ggml_cuda_kernel_launch_params((unsigned) ((n + 255)/256), 256, 0, stream),
            (const float *) xn, (const float *) g.get(), mixed, n_embd, hc, T, p.scale);
        CUDA_CHECK(cudaGetLastError());
    }
}

// The devices where the switch, unset, turns the node on: the ones where it was measured faster (PATCHES.md). A
// discrete GPU is not in the list: there the node runs only with LLAMA_LOCALAI_EXT_HC_FEW=1.
static bool localai_ext_hc_few_auto_device(const int device) {
    return localai_dev::auto_ext_hc_few(localai_dev_props(device));
}

static bool localai_ext_hc_few_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device) ||
            localai_ext_adapter::warp_size_of(device) != WARP_SIZE) {
        return false;
    }
    const int mode = localai_ext::hc_few_mode();
    return force || mode == 1 || (mode == -1 && localai_ext_hc_few_auto_device(device));
}

bool localai_ext_cuda_hc_few_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_get_params(op).flags & LOCALAI_EXT_HC_PRE_FORCE) != 0;
    return localai_ext_hc_few_device_ok(device, force) && localai_ext_hc_few_check(op, device);
}

const char * localai_ext_cuda_hc_few_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_hc_few_device_ok(device, false) ? "on" : "off";
}

const char * localai_ext_cuda_hc_few_tr_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_hc_few_tr_on(device) ? "on" : "off";
}

const char * localai_ext_cuda_hc_few_pair_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_hc_few_pair_on(device) ? "on" : "off";
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_cuda_hc_few_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_hc_few(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.hc.few is not available on this backend");
}

bool localai_ext_cuda_hc_few_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_hc_few_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_hc_few_tr_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_hc_few_pair_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
