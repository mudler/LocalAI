// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the norm of the streams and the quantiser of the next matmul in one pass comes from Basalt (MIT),
// https://github.com/jesdga95/basalt, v0.8.0 (an idea only, no code of it).
// The kernels below are the ones of patches/0097 and 0117 of this repository (same arithmetic, same bits), moved
// behind one graph node.
//
// localai.hc.pre on CUDA: the mix of the hyper-connection streams of a prompt batch in one node, for a model whose
// hc_down and hc_inject weights are one tensor (merged) or two (split). The upstream graph for it is
//
//   RMS_NORM, MUL(w_norm)  ->  [the matmul quantises xn to q8_1]  ->  MUL_MAT(hc_down[_inject])  ->  SCALE, SILU
//   ->  MUL_MAT(hc_up)  ->  DSV4_HC_PRE(xn, gate)       and later  MUL_MAT(hc_inject), SCALE  (split)
//
// This op never writes xn: one kernel normalises the stream and writes its q8_1 image, the same upstream matmul
// (MMQ) reads the image for the down and the inject rows, a small kernel applies the scale and the SiLU, and the
// last kernel computes the gate with integer dot products (Q8_0 hc_up of 256 columns, as patches/0117) or reads it
// from the upstream matmul, then applies the sigmoid, the weights of the streams and their mean. Every expression
// is the one of the upstream kernel it replaces, in the same order, so the output has the same bits.
//
// The integer dot products of the gate run on dp4a (localai_ext_hc_gate_pre) or on the int8 tensor cores
// (localai_ext_hc_gate_pre_mma, LLAMA_LOCALAI_EXT_HC_GATE_MMA). Both add the same int32 block sums in the same order, so
// both give the same bits.
//
// Exactness class: EXACT (variant 0). Prompt batches of 32 tokens or more, NVIDIA GPUs.
//
// Variant 1 (LLAMA_LOCALAI_EXT_ROWS16): the streams x are 16-bit rows (localai-ext-rows16.cuh), written by
// localai.hc.post. The kernels are the same templates with another element type of x, so they read half the bytes; the
// values they read were rounded to half precision by the writer, so the output is not the one of variant 0.

#include "localai-ext-adapter.cuh"
#include "localai-ext-rows16.cuh"
#include "localai-ext-hc-gate-tile.cuh" // the pipelined gate kernel (LLAMA_LOCALAI_EXT_HC_GATE_TILE)
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>

#ifdef LOCALAI_EXT_CUDA

// The kernels below repeat the arithmetic of rms_norm_f32 (norm.cu, the float4 path with a block of one row), of
// the MUL that follows it, of quantize_mmq_q8_1 (quantize.cu, layout D4) and of dsv4_hc_pre<gated> (dsv4-hc.cu),
// expression by expression, so that this node gives the same bits as the nodes it replaces. Keep them equal.

// one block per (stream, token): the row of the RMS_NORM, then its q8_1 blocks. The block size and the number of
// float4 per thread are the ones rms_norm_f32_dispatch picks for the same row length.
template <int block_size, int vpt, typename X>
static __global__ void localai_ext_hc_quantize(
        const X * x, const float * w, block_q8_1_mmq * y, float * scales,
        const int ncols, const int64_t n_tokens, const float eps) {
    ggml_cuda_pdl_lc();
    const int hc    = gridDim.x;
    const int row   = blockIdx.x;
    const int token = blockIdx.y;
    const int tid   = threadIdx.x;

    __shared__ float s_sum[32];

    ggml_cuda_pdl_sync();

    const X *      xrow   = x + ((int64_t) token*hc + row)*ncols;
    const float4 * w4     = (const float4 *) (w + (int64_t) row*ncols);
    const int      ncols4 = ncols / 4;

    float4 xs[vpt];
    float  tmp = 0.0f;

#pragma unroll
    for (int k = 0; k < vpt; k++) {
        const int i = tid + k*block_size;
        if (i < ncols4) {
            xs[k] = localai_ext_rows::get4(xrow, i);
            tmp += xs[k].x*xs[k].x + xs[k].y*xs[k].y + xs[k].z*xs[k].z + xs[k].w*xs[k].w;
        }
    }
    tmp = block_reduce<block_reduce_method::SUM, block_size>(tmp, s_sum);
    const float scale = rsqrtf(tmp / ncols + eps);

    if (tid == 0) {
        scales[row + (int64_t) hc*token] = scale;
    }

#pragma unroll
    for (int k = 0; k < vpt; k++) {
        const int  i     = tid + k*block_size;
        const bool valid = i < ncols4;

        float4 r = make_float4(0.0f, 0.0f, 0.0f, 0.0f);
        if (valid) {
            r = make_float4(scale*xs[k].x, scale*xs[k].y, scale*xs[k].z, scale*xs[k].w);
            const float4 m = w4[i];
            r.x *= m.x;
            r.y *= m.y;
            r.z *= m.z;
            r.w *= m.w;
        }

        // quantize_mmq_q8_1, MMQ_Q8_1_DS_LAYOUT_D4: 32 values per scale, 8 threads of 4 values
        float amax = fabsf(r.x);
        amax = fmaxf(amax, fabsf(r.y));
        amax = fmaxf(amax, fabsf(r.z));
        amax = fmaxf(amax, fabsf(r.w));
#pragma unroll
        for (int offset = 32/8; offset > 0; offset >>= 1) {
            amax = fmaxf(amax, ggml_cuda_shfl_xor(amax, offset, WARP_SIZE));
        }

        const float d_inv = 127.0f / amax;
        char4 q;
        q.x = roundf(r.x*d_inv);
        q.y = roundf(r.y*d_inv);
        q.z = roundf(r.z*d_inv);
        q.w = roundf(r.w*d_inv);
        const float d = 1.0f / d_inv;

        if (valid) {
            const int64_t i0  = (int64_t) row*ncols + 4*i; // column in the [hc*ncols] row of the matmul
            const int64_t ib  = (i0 / QK8_1_MMQ)*n_tokens + token;
            const int     iqs = i0 % QK8_1_MMQ;

            ((char4 *) y[ib].qs)[iqs/4] = q;
            if (iqs % 32 == 0) {
                y[ib].d4[iqs/32] = d;
            }
        }
    }
}

// dsv4_hc_pre<gated = true, float> with the stream read as scale*x*w instead of from memory
template <typename X>
static __global__ void localai_ext_hc_norm_pre(
        const X * x, const float * w, const float * scales, const float * gate, float * dst,
        const int64_t n_embd, const int64_t hc, const int64_t n_tokens,
        const int64_t sg0, const int64_t sg1, const int64_t sg2,
        const int64_t sd0, const int64_t sd1, const float scale) {
    ggml_cuda_pdl_lc();
    const int64_t ir = (int64_t) blockIdx.x * blockDim.x + threadIdx.x;
    const int64_t nr = n_embd * n_tokens;

    if (ir >= nr) {
        return;
    }

    ggml_cuda_pdl_sync();

    const int64_t i0 = ir % n_embd;
    const int64_t it = ir / n_embd;

    float sum = 0.0f;
    for (int64_t ih = 0; ih < hc; ++ih) {
        float xv = scales[ih + hc*it] * localai_ext_rows::get(x, (it*hc + ih)*n_embd + i0);
        xv *= w[ih*n_embd + i0];
        const float wv = 1.0f / (1.0f + expf(-gate[i0*sg0 + ih*sg1 + it*sg2]));
        sum += xv * wv;
    }

    dst[i0*sd0 + it*sd1] = scale * sum;
}

// LocalAI 0117: the gate of a mix and its DSV4_HC_PRE in one kernel. The gate is MUL_MAT(w_up, silu(lo)) with w_up Q8_0 of 256
// columns: one MMQ iteration, so each output is the sum over its 8 blocks of 32, in order, of (int dot * d_w) * d_y, as in
// ggml_cuda_mmq_vec_dot_q8_0_q8_1_mma. Integer dot products are exact, so dp4a gives the same value as the MMA of the matmul.
// The gate never goes to memory: the sigmoid, the stream (scale*x*w, as in localai_ext_hc_norm_pre) and the sum over the streams follow.
// One block: 32 values of the row and 32 tokens, 4 streams; a thread: one value, 4 tokens.
static constexpr int EXT_HCG_TI = 32;
static constexpr int EXT_HCG_TT = 32;
static constexpr int EXT_HCG_K  = 256;
static constexpr int EXT_HCG_WS = EXT_HCG_K/4 + 1;

template <typename X>
static __global__ void __launch_bounds__(256) localai_ext_hc_gate_pre(
        const X * x, const float * w, const float * scales, const char * wq, const int64_t wq_nb1,
        const block_q8_1_mmq * y, float * dst,
        const int n_embd, const int64_t n_tokens, const int64_t sd0, const int64_t sd1, const float scale) {
    ggml_cuda_pdl_lc();
    constexpr int hc = 4;
    __shared__ int   s_w[hc*EXT_HCG_TI*EXT_HCG_WS];
    __shared__ float s_wd[hc*EXT_HCG_TI*9];
    __shared__ int   s_a[EXT_HCG_TT*(EXT_HCG_K/4)];
    __shared__ float s_ad[EXT_HCG_TT*8];

    const int     tid    = threadIdx.x;
    const int     i0base = blockIdx.y*EXT_HCG_TI;
    const int64_t t0     = (int64_t) blockIdx.x*EXT_HCG_TT;

    ggml_cuda_pdl_sync();

    // the weight rows h*n_embd + i0base + l of the 4 streams, 8 blocks of Q8_0 (2 byte scale, 32 values) each
    for (int p = tid; p < hc*EXT_HCG_TI*8; p += 256) {
        const int row = p >> 3;
        const int b   = p & 7;
        const int h   = row / EXT_HCG_TI;
        const int l   = row % EXT_HCG_TI;
        const char * src = wq + (int64_t) (h*n_embd + i0base + l)*wq_nb1 + b*34;
        s_wd[row*9 + b] = __half2float(*(const half *) src);
        const unsigned short * q = (const unsigned short *) (src + 2);
        int * d = &s_w[row*EXT_HCG_WS + b*8];
#pragma unroll
        for (int k = 0; k < 8; ++k) {
            d[k] = (int) q[2*k] | ((int) q[2*k + 1] << 16);
        }
    }
    // the quantised input: block kb of token t is y[kb*n_tokens + t]
    for (int p = tid; p < EXT_HCG_TT*2*32; p += 256) {
        const int j  = p & 31;
        const int kb = (p >> 5) & 1;
        const int tk = p >> 6;
        const int64_t t = t0 + tk;
        s_a[tk*(EXT_HCG_K/4) + kb*32 + j] = t < n_tokens ? ((const int *) y[kb*n_tokens + t].qs)[j] : 0;
    }
    {
        const int tk = tid >> 3;
        const int b  = tid & 7;
        const int64_t t = t0 + tk;
        s_ad[tk*8 + b] = t < n_tokens ? y[(b >> 2)*n_tokens + t].d4[b & 3] : 0.0f;
    }
    __syncthreads();

    const int lane = tid & 31;
    const int wp   = tid >> 5;

    float sum[4][hc];
#pragma unroll
    for (int tg = 0; tg < 4; ++tg) {
#pragma unroll
        for (int h = 0; h < hc; ++h) {
            sum[tg][h] = 0.0f;
        }
    }

#pragma unroll 1
    for (int b = 0; b < 8; ++b) {
        int acc[4][hc];
#pragma unroll
        for (int tg = 0; tg < 4; ++tg) {
#pragma unroll
            for (int h = 0; h < hc; ++h) {
                acc[tg][h] = 0;
            }
        }
#pragma unroll
        for (int kk = 0; kk < 8; ++kk) {
            int wv[hc];
#pragma unroll
            for (int h = 0; h < hc; ++h) {
                wv[h] = s_w[(h*EXT_HCG_TI + lane)*EXT_HCG_WS + b*8 + kk];
            }
#pragma unroll
            for (int tg = 0; tg < 4; ++tg) {
                const int a = s_a[(wp*4 + tg)*(EXT_HCG_K/4) + b*8 + kk];
#pragma unroll
                for (int h = 0; h < hc; ++h) {
                    acc[tg][h] = ggml_cuda_dp4a(wv[h], a, acc[tg][h]);
                }
            }
        }
        float dA[hc];
#pragma unroll
        for (int h = 0; h < hc; ++h) {
            dA[h] = s_wd[(h*EXT_HCG_TI + lane)*9 + b];
        }
#pragma unroll
        for (int tg = 0; tg < 4; ++tg) {
            const float dB = s_ad[(wp*4 + tg)*8 + b];
#pragma unroll
            for (int h = 0; h < hc; ++h) {
                sum[tg][h] += acc[tg][h]*dA[h]*dB;
            }
        }
    }

    const int i0 = i0base + lane;
#pragma unroll
    for (int tg = 0; tg < 4; ++tg) {
        const int64_t it = t0 + wp*4 + tg;
        if (it >= n_tokens) {
            continue;
        }
        // localai_ext_hc_norm_pre
        float s = 0.0f;
#pragma unroll
        for (int ih = 0; ih < hc; ++ih) {
            float xv = scales[ih + hc*it] * localai_ext_rows::get(x, (int64_t) (it*hc + ih)*n_embd + i0);
            xv *= w[ih*n_embd + i0];
            const float wv = 1.0f / (1.0f + expf(-sum[tg][ih]));
            s += xv * wv;
        }
        dst[i0*sd0 + it*sd1] = scale * s;
    }
}

// The same gate and mix as localai_ext_hc_gate_pre, with the integer dot products on the int8 tensor cores. One MMA
// (16 weight rows, 8 tokens, 32 values) is one Q8_0 block of 16 rows against one q8_1 block of 8 tokens, from zero: its int32
// results are the block dot products of the dp4a kernel, and the float sum over the 8 blocks is the same expression in the
// same order. So the gate has the same bits; the mix that follows is the same code.
// One block: 32 values of the row (128 weight rows, read once) and up to 256 tokens in steps of 32. A warp: one group of 16
// values of the row and one group of 8 tokens; a thread: 2 values of the row, 2 tokens, 4 streams.
// The rows in shared memory are 68 ints apart (64 + 4), so that the 8 rows one tile load reads fall on 32 different banks.
static constexpr int EXT_HCM_TI  = 32;
static constexpr int EXT_HCM_TT  = 32;
static constexpr int EXT_HCM_SEG = 256;
static constexpr int EXT_HCM_WS  = EXT_HCG_K/4 + 4;

template <typename X>
static __global__ void __launch_bounds__(256) localai_ext_hc_gate_pre_mma(
        const X * x, const float * w, const float * scales, const char * wq, const int64_t wq_nb1,
        const block_q8_1_mmq * y, float * dst,
        const int n_embd, const int64_t n_tokens, const int64_t sd0, const int64_t sd1, const float scale) {
#if defined(AMPERE_MMA_AVAILABLE)
    using namespace ggml_cuda_mma;
    typedef tile<16, 8, int> tile_A;
    typedef tile< 8, 8, int> tile_B;
    typedef tile<16, 8, int> tile_C;

    ggml_cuda_pdl_lc();
    constexpr int hc = 4;
    // one int4 array, declared first, for the weights and the input: the tile loads need rows that start on 16 bytes
    __shared__ int4  s_q4[(hc*EXT_HCM_TI + EXT_HCM_TT)*EXT_HCM_WS/4];
    __shared__ float s_wd[hc*EXT_HCM_TI*8];
    __shared__ float s_ad[EXT_HCM_TT*8];
    int * s_w = (int *) s_q4;
    int * s_a = s_w + hc*EXT_HCM_TI*EXT_HCM_WS;

    // the block is 32 x 8 threads: the tile helpers take the lane from threadIdx.x
    const int     lane   = threadIdx.x;
    const int     wp     = threadIdx.y;
    const int     tid    = wp*32 + lane;
    const int     i0base = blockIdx.y*EXT_HCM_TI;
    const int64_t tseg   = (int64_t) blockIdx.x*EXT_HCM_SEG;
    const int64_t tend   = tseg + EXT_HCM_SEG < n_tokens ? tseg + EXT_HCM_SEG : n_tokens;

    ggml_cuda_pdl_sync();

    // the weight rows h*n_embd + i0base + l of the 4 streams, 8 blocks of Q8_0 (2 byte scale, 32 values) each
    for (int p = tid; p < hc*EXT_HCM_TI*8; p += 256) {
        const int row = p >> 3;
        const int b   = p & 7;
        const int h   = row / EXT_HCM_TI;
        const int l   = row % EXT_HCM_TI;
        const char * src = wq + (int64_t) (h*n_embd + i0base + l)*wq_nb1 + b*34;
        s_wd[row*8 + b] = __half2float(*(const half *) src);
        const unsigned short * q = (const unsigned short *) (src + 2);
        int * d = &s_w[row*EXT_HCM_WS + b*8];
#pragma unroll
        for (int k = 0; k < 8; ++k) {
            d[k] = (int) q[2*k] | ((int) q[2*k + 1] << 16);
        }
    }

    const int ig = wp & 1;  // the group of 16 values of the row
    const int tg = wp >> 1; // the group of 8 tokens of a step

#pragma unroll 1
    for (int64_t t0 = tseg; t0 < tend; t0 += EXT_HCM_TT) {
        __syncthreads(); // the step before has read its input
        // the quantised input: block kb of token t is y[kb*n_tokens + t]
        for (int p = tid; p < EXT_HCM_TT*2*32; p += 256) {
            const int j  = p & 31;
            const int kb = (p >> 5) & 1;
            const int tk = p >> 6;
            const int64_t t = t0 + tk;
            s_a[tk*EXT_HCM_WS + kb*32 + j] = t < n_tokens ? ((const int *) y[kb*n_tokens + t].qs)[j] : 0;
        }
        {
            const int tk = tid >> 3;
            const int b  = tid & 7;
            const int64_t t = t0 + tk;
            s_ad[tk*8 + b] = t < n_tokens ? y[(b >> 2)*n_tokens + t].d4[b & 3] : 0.0f;
        }
        __syncthreads();

        float sum[hc][tile_C::ne];
#pragma unroll
        for (int h = 0; h < hc; ++h) {
#pragma unroll
            for (int l = 0; l < tile_C::ne; ++l) {
                sum[h][l] = 0.0f;
            }
        }

#pragma unroll
        for (int b = 0; b < 8; ++b) {
            tile_B B;
            load_generic(B, s_a + tg*8*EXT_HCM_WS + b*8, EXT_HCM_WS);
            float dB[2];
#pragma unroll
            for (int l = 0; l < 2; ++l) {
                dB[l] = s_ad[(tg*8 + tile_C::get_j(l))*8 + b];
            }
#pragma unroll
            for (int h = 0; h < hc; ++h) {
                const int row0 = h*EXT_HCM_TI + ig*16;
                tile_A A;
                load_ldmatrix(A, s_w + row0*EXT_HCM_WS + b*8, EXT_HCM_WS);
                tile_C C;
                mma(C, A, B);
#pragma unroll
                for (int l = 0; l < tile_C::ne; ++l) {
                    const float dA = s_wd[(row0 + tile_C::get_i(l))*8 + b];
                    sum[h][l] += C.x[l]*dA*dB[l % 2];
                }
            }
        }

#pragma unroll
        for (int l = 0; l < tile_C::ne; ++l) {
            const int     i0 = i0base + ig*16 + tile_C::get_i(l);
            const int64_t it = t0 + tg*8 + tile_C::get_j(l);
            if (it >= n_tokens) {
                continue;
            }
            // localai_ext_hc_norm_pre
            float s = 0.0f;
#pragma unroll
            for (int ih = 0; ih < hc; ++ih) {
                float xv = scales[ih + hc*it] * localai_ext_rows::get(x, (int64_t) (it*hc + ih)*n_embd + i0);
                xv *= w[ih*n_embd + i0];
                const float wv = 1.0f / (1.0f + expf(-sum[ih][l]));
                s += xv * wv;
            }
            dst[i0*sd0 + it*sd1] = scale * s;
        }
    }
#else
    GGML_UNUSED_VARS(x, w, scales, wq, wq_nb1, y, dst, n_embd, n_tokens, sd0, sd1, scale);
    NO_DEVICE_CODE;
#endif // defined(AMPERE_MMA_AVAILABLE)
}

// ggml_scale (scale.cu: scale*x + bias, the bias an argument, so the compiler cannot drop it) and ggml_silu (unary.cu) of
// the low-rank rows, in one pass. Merged layout: row r < n_lo of a token is a low-rank row, the next hc rows are the
// inject rows. Split layout: the inject rows are in their own buffer, already written, and scaled in place (or read
// from inject_src, the raw rows of the inject step of a linked update, localai-ext-hc-link.h).
static __global__ void localai_ext_hc_lo(
        const float * raw, float * lo, float * inject, const float * inject_src, const int n_lo, const int hc, const int64_t n_tokens,
        const int64_t raw_stride, const bool merged, const float scale, const float bias) {
    ggml_cuda_pdl_lc();
    const int64_t i = (int64_t) blockIdx.x * blockDim.x + threadIdx.x;
    const int     n = n_lo + hc;
    if (i >= (int64_t) n * n_tokens) {
        return;
    }

    ggml_cuda_pdl_sync();

    const int64_t t = i / n;
    const int     r = i % n;
    if (r < n_lo) {
        const float v = scale * raw[t*raw_stride + r] + bias;
        lo[t*n_lo + r] = ggml_cuda_op_silu_single(v);
    } else {
        const int j = r - n_lo;
        float * d = inject + t*hc + j;
        const float v = merged ? raw[t*raw_stride + r] : inject_src[t*hc + j];
        *d = scale * v + bias;
    }
}

// the norm kernel with the launch choice of rms_norm_f32_dispatch for a vectorised row
template <int block_size, int vpt, typename X>
static void localai_ext_hc_quantize_launch(const X * x, const float * w, void * q8, float * scales,
        const int ncols, const int hc, const int64_t T, const float eps, cudaStream_t stream) {
    const dim3 grid((unsigned) hc, (unsigned) T, 1);
    const ggml_cuda_kernel_launch_params launch_params(grid, dim3(block_size, 1, 1), 0, stream);
    ggml_cuda_kernel_launch(localai_ext_hc_quantize<block_size, vpt, X>, launch_params,
        x, w, (block_q8_1_mmq *) q8, scales, ncols, T, eps);
}

template <typename X>
static void localai_ext_hc_quantize_run(const X * x, const float * w, void * q8, float * scales,
        const int ncols, const int hc, const int64_t T, const float eps, cudaStream_t stream) {
    const int n4 = ncols / 4;
    if (n4 <= 32) {
        localai_ext_hc_quantize_launch<32, 1, X>(x, w, q8, scales, ncols, hc, T, eps, stream);
    } else if (n4 <= 128) {
        localai_ext_hc_quantize_launch<128, 1, X>(x, w, q8, scales, ncols, hc, T, eps, stream);
    } else if (n4 <= 256) {
        localai_ext_hc_quantize_launch<256, 1, X>(x, w, q8, scales, ncols, hc, T, eps, stream);
    } else if (n4 <= 512) {
        localai_ext_hc_quantize_launch<512, 1, X>(x, w, q8, scales, ncols, hc, T, eps, stream);
    } else if (n4 <= 1024) {
        localai_ext_hc_quantize_launch<1024, 1, X>(x, w, q8, scales, ncols, hc, T, eps, stream);
    } else {
        GGML_ASSERT(n4 <= 4096);
        localai_ext_hc_quantize_launch<1024, 4, X>(x, w, q8, scales, ncols, hc, T, eps, stream);
    }
    CUDA_CHECK(cudaGetLastError());
}

// the one predicate for "the gate runs in the integer kernel": the check and the forward use it, so that they can not
// disagree about a weight (a view with an odd offset, a padded row) that the kernel would read wrongly
static bool localai_ext_hc_gate_is_kernel(const ggml_tensor * wu, const int64_t n_lo, const int64_t hc, const int64_t n_embd) {
    return wu->type == GGML_TYPE_Q8_0 && n_lo == EXT_HCG_K && hc == 4 && wu->nb[1] == (EXT_HCG_K/32)*sizeof(block_q8_0) &&
        (n_embd % EXT_HCG_TI) == 0 && (wu->view_offs % 2) == 0;
}

// Does the integer gate kernel of this device run its dot products on the int8 tensor cores? The switch off: no. A build
// that has no arch with the int8 MMA for this device: no (the dp4a kernel stays). The switch on: yes. Unset: on Jetson
// Thor, where it measured faster, and there only for a batch of EXT_HCM_AUTO_MIN_T tokens or more: the prompts that
// measured faster ran batches of 2048 tokens, and a prompt of 512 tokens did not gain in the mean, so a smaller batch
// keeps the dp4a kernel. On GB10 the dp4a kernel measured faster, so GB10 keeps it. The two kernels give the same bits,
// so the choice per device and per batch is free.
static constexpr int64_t EXT_HCM_AUTO_MIN_T = 1024;

static bool localai_ext_hc_gate_use_mma(const int device, const int64_t n_tokens) {
    const int mode = localai_ext::hc_gate_mma_mode();
    if (mode == 0 || !localai_ext_adapter::has_int8_mma(device)) {
        return false;
    }
    return mode == 1 || (localai_ext_adapter::is_thor(device) && n_tokens >= EXT_HCM_AUTO_MIN_T);
}

// what the node needs of its shapes and types. device < 0: the shapes and types only
static bool localai_ext_hc_pre_check(const ggml_tensor * op, const int device) {
    const ggml_tensor * x  = op->src[0];
    const ggml_tensor * wn = op->src[1];
    const ggml_tensor * wd = op->src[2];
    const ggml_tensor * wu = op->src[3];
    const ggml_tensor * wi = op->src[4];
    if (x == nullptr || wn == nullptr || wd == nullptr || wu == nullptr) {
        return false;
    }

    const localai_ext_params p = localai_ext_get_params(op);
    // variant 1 is the node that reads 16-bit rows: the variant and the type of x say the same thing, or the node is not ours
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || (p.variant != 0 && p.variant != 1) || (p.variant == 1) != localai_ext_is_row16(x)) {
        return false;
    }
    const bool split = (p.flags & LOCALAI_EXT_HC_PRE_SPLIT) != 0;
    if (split != (wi != nullptr)) {
        return false;
    }

    const int64_t n_embd = x->ne[0];
    const int64_t hc     = x->ne[1];
    const int64_t T      = x->ne[2];
    const int64_t n_lo   = p.n_lo;

    // prompt batches only (below 32 tokens the matmul does not take the MMQ path), the norm kernel launches one block per
    // stream and token, whole q8_1 blocks of 128 values, no padding of the row of the matmul, the float4 path of the norm
    if ((x->type != GGML_TYPE_F32 && !localai_ext_is_row16(x)) || x->ne[3] != 1 || !ggml_is_contiguous(x) || hc < 2 || T < 32 || T > UINT16_MAX ||
            n_embd % 128 != 0 || n_embd/4 > 4096 || (hc*n_embd) % MATRIX_ROW_PADDING != 0 || (x->view_offs % 16) != 0) {
        return false;
    }
    // widths whose float4 count fills the block of the norm (128, 256, 512 or 1024) or is a multiple of 512 above 1024 give the
    // bits of the upstream nodes; a row that leaves part of the single block idle (n_embd 640, 1152 or 1536) does not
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
    // the linked form (localai-ext-hc-link.h): src[5] is the update node that wrote x, the image and the row scales of
    // this norm (the same weight and epsilon, the same row type); x is its stream view
    if (p.flags & LOCALAI_EXT_HC_PRE_LINKED) {
        const ggml_tensor * link = op->src[5];
        // the inject step: the update computed the inject rows with this w_inject, and this node skips its matmul
        const bool inj = (p.flags & LOCALAI_EXT_HC_PRE_LINK_INJECT) != 0;
        if (link != nullptr && (inj != localai_ext_link_has_inject(link) || (inj && localai_ext_link_inject_w(link) != wi))) {
            return false;
        }
        if (!split || link == nullptr || op->src[6] != nullptr || localai_ext_link_source(x) != link || localai_ext_link_norm(link) != wn ||
                localai_ext_get_params(link).eps != p.eps || link->type != x->type || link->src[1] == nullptr ||
                link->src[1]->ne[0] != n_embd || link->src[1]->ne[1] != hc || link->src[1]->ne[2] != T || !localai_ext_link_check(link)) {
            return false;
        }
    } else if (op->src[5] != nullptr || (p.flags & LOCALAI_EXT_HC_PRE_LINK_INJECT)) {
        return false;
    }

    // the weights as the MMQ kernel reads them: plain rows, in a buffer of the model
    // the types the MMQ kernels take and the quantiser of the generic path knows (it aborts on any other quantised type);
    // NVFP4 stays out: the model builder gives its matmul a precision hint that this node does not carry
    auto type_ok = [](const ggml_type t) {
        switch (t) {
            case GGML_TYPE_Q8_0: case GGML_TYPE_Q5_0: case GGML_TYPE_Q4_0: case GGML_TYPE_Q4_1: case GGML_TYPE_Q5_1:
            case GGML_TYPE_Q2_K: case GGML_TYPE_Q3_K: case GGML_TYPE_Q4_K: case GGML_TYPE_Q5_K: case GGML_TYPE_Q6_K:
            case GGML_TYPE_IQ4_XS: case GGML_TYPE_IQ4_NL:
                return true;
            default:
                return false;
        }
    };
    if (!type_ok(wd->type) || !type_ok(wu->type) || (wi && !type_ok(wi->type))) {
        return false;
    }
    auto weight_ok = [](const ggml_tensor * w) {
        return w->ne[2] == 1 && w->ne[3] == 1 && w->extra == nullptr && w->nb[0] == ggml_type_size(w->type) &&
            !(w->buffer && ggml_backend_buffer_get_usage(w->buffer) == GGML_BACKEND_BUFFER_USAGE_COMPUTE);
    };
    if (!weight_ok(wd) || !weight_ok(wu) || (wi && !weight_ok(wi))) {
        return false;
    }
    if (wd->ne[0] != hc*n_embd || wd->ne[1] != (split ? n_lo : n_lo + hc) ||
            !ggml_is_quantized(wd->type) || !localai_ext_adapter::image_layout_is_d4(wd->type, device)) {
        return false;
    }
    if (wi && (wi->ne[0] != hc*n_embd || wi->ne[1] != hc ||
            !ggml_is_quantized(wi->type) || !localai_ext_adapter::image_layout_is_d4(wi->type, device))) {
        return false;
    }
    if (wu->ne[0] != n_lo || wu->ne[1] != hc*n_embd) {
        return false;
    }

    if (device >= 0) {
        if (!localai_ext_adapter::is_nvidia(device)) {
            return false;
        }
        if (!localai_ext_adapter::mul_mat_takes_mmq(wd, T, device) || (wi && !localai_ext_adapter::mul_mat_takes_mmq(wi, T, device))) {
            return false;
        }
        // the gate: the integer kernel of the Q8_0 weight of 256 columns, or the upstream matmul when that takes the MMQ path
        if (!localai_ext_hc_gate_is_kernel(wu, n_lo, hc, n_embd) && !localai_ext_adapter::mul_mat_takes_mmq(wu, T, device)) {
            return false;
        }
    }
    return true;
}

static std::atomic<int64_t> localai_ext_hc_pre_fired[2]; // split, merged

bool localai_ext_cuda_hc_pre_supported(const ggml_tensor * op) {
    // the device of the node is the one of its weights (the builder asked localai_ext_cuda_hc_pre_allowed about the device of the
    // layer, and the thread may have another device current)
    if (op->src[2] == nullptr) {
        return false;
    }
    // a weight that is in no buffer yet (test-backend-ops asks before it allocates) has no device but the current one;
    // a weight in a buffer that is not a CUDA buffer is not ours
    const int device = op->src[2]->buffer == nullptr ? ggml_cuda_get_device() : localai_ext_cuda_buffer_device(op->src[2]);
    return device >= 0 && localai_ext_hc_pre_check(op, device);
}

bool localai_ext_cuda_hc_pre_allowed(const int device, const ggml_tensor * op) {
    if (device < 0 || device >= ggml_cuda_info().device_count) {
        return false;
    }
    const char * id = localai_ext_op_id(op);
    if (id == nullptr) {
        return false;
    }
    if (strcmp(id, LOCALAI_EXT_OP_GDN) == 0) {
        return localai_ext_cuda_gdn_allowed(device, op); // localai-ext-gdn.cu
    }
    if (strcmp(id, LOCALAI_EXT_OP_GDP) == 0) {
        return localai_ext_cuda_gdp_allowed(device, op); // localai-ext-gdp.cu
    }
    if (strcmp(id, LOCALAI_EXT_OP_HC_PRE) != 0) {
        return localai_ext_rows_allowed(device, op); // the ops of localai-ext-rows16.cu
    }
    if (!localai_ext_hc_pre_check(op, device)) {
        return false;
    }
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.variant == 1 && !localai_ext_rows16_device_ok(device)) {
        return false; // 16-bit rows in: only where the switch of the rows is on for the device
    }
    return (p.flags & LOCALAI_EXT_HC_PRE_FORCE) != 0 || localai_dev::auto_ext_hc_pre(localai_dev_props(device));
}

const char * localai_ext_cuda_switch_state(const int device) {
    if (!localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    const int mode = localai_ext::hc_pre_mode();
    if (mode == 0) {
        return "off";
    }
    return mode == 1 || localai_dev::auto_ext_hc_pre(localai_dev_props(device)) ? "on" : "off";
}

const char * localai_ext_cuda_gate_mma_switch_state(const int device) {
    if (!localai_ext_adapter::is_nvidia(device) || !localai_ext_adapter::has_int8_mma(device)) {
        return "not_used";
    }
    // the state of the device: the largest batch decides, a batch below the automatic limit still runs dp4a
    return localai_ext_hc_gate_use_mma(device, EXT_HCM_AUTO_MIN_T) ? "on" : "off";
}

template <typename X>
static void localai_ext_hc_pre_run(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    const ggml_tensor * x  = dst->src[0];
    const ggml_tensor * wn = dst->src[1];
    const ggml_tensor * wd = dst->src[2];
    const ggml_tensor * wu = dst->src[3];
    const ggml_tensor * wi = dst->src[4];

    GGML_ASSERT(localai_ext_hc_pre_check(dst, ctx.device));
    const localai_ext_params p = localai_ext_get_params(dst);
    const bool    split  = (p.flags & LOCALAI_EXT_HC_PRE_SPLIT) != 0;
    const int     n_embd = (int) x->ne[0];
    const int     hc     = (int) x->ne[1];
    const int64_t T      = x->ne[2];
    const int     n_lo   = p.n_lo;
    const int     n_rows = split ? n_lo : n_lo + hc;
    cudaStream_t  stream = ctx.stream();

    // the kernels of the norm read the float4 path of the upstream norm, which needs aligned rows
    GGML_ASSERT(ggml_cuda_is_aligned(x, 16) && ggml_cuda_is_aligned(wn, 16));

    float * mixed  = (float *) dst->data;
    float * inject = mixed + (int64_t) n_embd*T;

    if (localai_ext::trace()) {
        const bool kernel = localai_ext_hc_gate_is_kernel(wu, n_lo, hc, n_embd);
        fprintf(stderr, "localai-ext: hc.pre fired %s T=%lld n_embd=%d hc=%d n_lo=%d gate=%s%s%s%s\n", split ? "split" : "merged",
            (long long) T, n_embd, hc, n_lo, kernel ? "kernel" : "matmul",
            kernel && localai_ext_hc_gate_tile_use(ctx.device, T, p.variant == 1) ? " tile" :
            kernel && localai_ext_hc_gate_use_mma(ctx.device, T) ? " mma" : "", p.variant == 1 ? " rows16" : "",
            (p.flags & LOCALAI_EXT_HC_PRE_LINK_INJECT) ? " linked inject" : (p.flags & LOCALAI_EXT_HC_PRE_LINKED) ? " linked" : "");
    }
    localai_ext_hc_pre_fired[split ? 0 : 1].fetch_add(1);

    // 1. the norm and the q8_1 image of xn, as one pass; the row scales stay for the last kernel. A linked node finds both
    // in the buffer of the update node that wrote x (localai-ext-hc-link.cu computed them with the same expressions).
    const bool linked = (p.flags & LOCALAI_EXT_HC_PRE_LINKED) != 0;
    const size_t q8_bytes = (size_t) (hc*n_embd/QK8_1_MMQ) * T * sizeof(block_q8_1_mmq) + 65536;
    ggml_cuda_pool_alloc<char>  q8_own;
    ggml_cuda_pool_alloc<float> scales_own;
    void *  q8_ptr     = nullptr;
    float * scales_ptr = nullptr;
    const float * inject_src = inject; // the split inject rows: written by the matmul below, or by the inject step
    const bool link_inject = linked && (p.flags & LOCALAI_EXT_HC_PRE_LINK_INJECT) != 0;
    if (linked) {
        const localai_ext_link_layout l = localai_ext_link_layout_of(n_embd, hc, T, ggml_type_size(dst->src[5]->type));
        q8_ptr     = (char *) dst->src[5]->data + l.image;
        scales_ptr = (float *) ((char *) dst->src[5]->data + l.scales);
        if (link_inject) {
            inject_src = (const float *) ((char *) dst->src[5]->data + l.inject);
        }
    } else {
        q8_ptr     = q8_own.alloc(ctx.pool(), q8_bytes);
        scales_ptr = scales_own.alloc(ctx.pool(), (size_t) hc*T);
        localai_ext_hc_quantize_run((const X *) x->data, (const float *) wn->data, q8_ptr, scales_ptr, n_embd, hc, T, p.eps, stream);
    }

    // 2. the matmuls of the down (and inject) rows on the image: the upstream MMQ kernel, the shapes of the upstream nodes
    ggml_cuda_pool_alloc<float> raw(ctx.pool(), (size_t) n_rows*T);
    localai_ext_adapter::mul_mat_q_image(ctx, wd, q8_ptr, (int64_t) hc*n_embd, T, raw.get(), n_rows);
    if (split && !link_inject) {
        localai_ext_adapter::mul_mat_q_image(ctx, wi, q8_ptr, (int64_t) hc*n_embd, T, inject, hc);
    }

    // 3. scale and SiLU of the low-rank rows, scale of the inject rows
    ggml_cuda_pool_alloc<float> lo(ctx.pool(), (size_t) n_lo*T);
    {
        const int64_t n = (int64_t) (n_lo + hc)*T;
        const ggml_cuda_kernel_launch_params lp((unsigned) ((n + 255)/256), 256, 0, stream);
        ggml_cuda_kernel_launch(localai_ext_hc_lo, lp, (const float *) raw.get(), lo.get(), inject, inject_src, n_lo, hc, T,
            (int64_t) n_rows, !split, p.scale, 0.0f);
        CUDA_CHECK(cudaGetLastError());
    }

    // 4. the gate and the mean of the streams
    const bool gate_kernel = localai_ext_hc_gate_is_kernel(wu, n_lo, hc, n_embd);
    if (gate_kernel) {
        const size_t gq_bytes = (size_t) 4 * T * sizeof(block_q8_1_mmq) + (1u << 20);
        ggml_cuda_pool_alloc<char> gq(ctx.pool(), gq_bytes);
        localai_ext_adapter::quantize_image(ctx, lo.get(), gq.get(), wu->type, n_lo, T);

        if (localai_ext_hc_gate_tile_use(ctx.device, T, p.variant == 1)) {
            localai_ext_hc_gate_tile((const X *) x->data, (const float *) wn->data, (const float *) scales_ptr,
                (const char *) wu->data, (int64_t) wu->nb[1], gq.get(), mixed, n_embd, T, p.scale, stream);
        } else if (localai_ext_hc_gate_use_mma(ctx.device, T)) {
            const dim3 grid((unsigned) ((T + EXT_HCM_SEG - 1)/EXT_HCM_SEG), (unsigned) (n_embd/EXT_HCM_TI), 1);
            const ggml_cuda_kernel_launch_params gate_params(grid, dim3(32, 8, 1), 0, stream);
            ggml_cuda_kernel_launch(localai_ext_hc_gate_pre_mma<X>, gate_params,
                (const X *) x->data, (const float *) wn->data, (const float *) scales_ptr,
                (const char *) wu->data, (int64_t) wu->nb[1], (const block_q8_1_mmq *) gq.get(), mixed,
                n_embd, T, (int64_t) 1, (int64_t) n_embd, p.scale);
        } else {
            const dim3 grid((unsigned) ((T + EXT_HCG_TT - 1)/EXT_HCG_TT), (unsigned) (n_embd/EXT_HCG_TI), 1);
            const ggml_cuda_kernel_launch_params gate_params(grid, dim3(256, 1, 1), 0, stream);
            ggml_cuda_kernel_launch(localai_ext_hc_gate_pre<X>, gate_params,
                (const X *) x->data, (const float *) wn->data, (const float *) scales_ptr,
                (const char *) wu->data, (int64_t) wu->nb[1], (const block_q8_1_mmq *) gq.get(), mixed,
                n_embd, T, (int64_t) 1, (int64_t) n_embd, p.scale);
        }
        CUDA_CHECK(cudaGetLastError());
    } else {
        ggml_cuda_pool_alloc<float> gate(ctx.pool(), (size_t) hc*n_embd*T);
        localai_ext_adapter::mul_mat_q_plain(ctx, wu, lo.get(), n_lo, T, gate.get());

        const int block_size = 256;
        const int64_t nr = (int64_t) n_embd*T;
        const ggml_cuda_kernel_launch_params lp((unsigned) ((nr + block_size - 1)/block_size), block_size, 0, stream);
        ggml_cuda_kernel_launch(localai_ext_hc_norm_pre<X>, lp,
            (const X *) x->data, (const float *) wn->data, (const float *) scales_ptr, (const float *) gate.get(), mixed,
            (int64_t) n_embd, (int64_t) hc, T, (int64_t) 1, (int64_t) n_embd, (int64_t) n_embd*hc, (int64_t) 1, (int64_t) n_embd, p.scale);
        CUDA_CHECK(cudaGetLastError());
    }
}

void localai_ext_cuda_hc_pre(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (localai_ext_is_row16(dst->src[0])) {
        localai_ext_hc_pre_run<half>(ctx, dst);
    } else {
        localai_ext_hc_pre_run<float>(ctx, dst);
    }
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_cuda_hc_pre_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_hc_pre(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.hc.pre is not available on this backend");
}

bool localai_ext_cuda_hc_pre_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

const char * localai_ext_cuda_gate_mma_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
