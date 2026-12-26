// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the gate product and the mix of the streams in one tensor-core kernel that keeps its weight tile and streams the
// tokens through it, with the next tokens loaded while the current ones are computed, comes from Basalt (MIT),
// https://github.com/jesdga95/basalt, v0.11.0 (gr_up_mix; an idea only, no code of it).
//
// The pipelined gate kernel of localai.hc.pre (LLAMA_LOCALAI_EXT_HC_GATE_TILE). It computes what
// localai_ext_hc_gate_pre_mma of localai-ext-hc.cu computes, with the same expressions in the same order: one int8 MMA
// (m16n8k32) is one Q8_0 block of the hc_up weight times one q8_1 block of the low-rank image, from zero; the float sum
// over the 8 blocks, the sigmoid, the stream (scale*x*w) and the mean over the streams follow in the order of the dp4a
// kernel. So the output has the same bits (exactness class: EXACT).
//
// What changes is the schedule. A block keeps the weight rows of 32 values of the row (4 streams, 128 rows) in shared
// memory and walks over a segment of tokens in steps of 32. The image of the next step, its streams x and their row
// scales are copied into shared memory with cp.async while the tensor cores work on the current step, so the epilogue
// reads x from shared memory and the step does not wait on global memory. The weight rows come in 16-byte loads; the
// scales of the weight blocks are laid out so that a thread reads those of its two rows in four float4 loads; the rows
// of x are padded so that the four tokens a warp reads at once fall in other banks. Dynamic shared memory: 94,720 bytes
// for F32 streams, 78,336 bytes for 16-bit streams (two blocks per SM on Jetson Thor and GB10).

#include "localai-ext-hc-gate-tile.cuh"
#include "localai-ext-rows16.cuh"

#ifdef LOCALAI_EXT_CUDA

static constexpr int EXT_HCT_TI   = 32;   // values of the row per block
static constexpr int EXT_HCT_TT   = 32;   // tokens per step
static constexpr int EXT_HCT_SEG  = 256;  // tokens per block
static constexpr int EXT_HCT_K    = 256;  // columns of hc_up (n_lo)
static constexpr int EXT_HCT_HC   = 4;    // streams
static constexpr int EXT_HCT_WS   = EXT_HCT_K/4 + 4;  // ints per weight row in shared memory (64 + 4: no bank conflict of ldmatrix)
static constexpr int EXT_HCT_IMGR = 76;   // ints per token of the image in shared memory: 2 blocks of 36 ints (16 bytes of scales, 128 values), 4 of padding
static constexpr int EXT_HCT_WDS  = 20;   // floats per group of 8 rows and 8 blocks of the weight scales (16 + 4: no bank conflict)
static constexpr int EXT_HCT_WRAW = EXT_HCT_K/32*34; // bytes of one Q8_0 weight row (272)

// values per token of the streams x in shared memory: the 4 streams of 32 values and a padding that puts the 4 tokens a
// warp reads at once in other banks (132 floats, 136 halves; a token stays a multiple of 16 bytes for cp.async)
template <typename X> struct localai_ext_hct_xs { static constexpr int v = sizeof(X) == 4 ? 132 : 136; };

template <typename X>
struct localai_ext_hct_layout {
    static constexpr int w_bytes   = EXT_HCT_HC*EXT_HCT_TI*EXT_HCT_WS*4;
    static constexpr int wd_bytes  = EXT_HCT_HC*2*8*EXT_HCT_WDS*4;
    static constexpr int wn_bytes  = EXT_HCT_HC*EXT_HCT_TI*4;
    static constexpr int img_bytes = EXT_HCT_TT*EXT_HCT_IMGR*4;
    static constexpr int x_bytes   = EXT_HCT_TT*localai_ext_hct_xs<X>::v*(int) sizeof(X);
    static constexpr int sc_bytes  = EXT_HCT_TT*EXT_HCT_HC*4;
    static constexpr int buf_bytes = img_bytes + x_bytes + sc_bytes;
    static constexpr int total     = w_bytes + wd_bytes + wn_bytes + 2*buf_bytes;
    static_assert(2*buf_bytes >= EXT_HCT_HC*EXT_HCT_TI*EXT_HCT_WRAW, "the raw weight rows are staged in the buffers");
    static_assert(w_bytes % 16 == 0 && wd_bytes % 16 == 0 && wn_bytes % 16 == 0 && img_bytes % 16 == 0 && x_bytes % 16 == 0 &&
        sc_bytes % 16 == 0, "the parts of the shared memory must start on 16 bytes");
};

template <typename X>
static __global__ void __launch_bounds__(256) localai_ext_hc_gate_tile_kernel(
        const X * x, const float * w, const float * scales, const char * wq, const int64_t wq_nb1,
        const block_q8_1_mmq * y, float * dst,
        const int n_embd, const int64_t n_tokens, const int64_t sd0, const int64_t sd1, const float scale, const bool wq_aligned) {
#if defined(AMPERE_MMA_AVAILABLE) && defined(CP_ASYNC_AVAILABLE)
    using namespace ggml_cuda_mma;
    typedef tile<16, 8, int> tile_A;
    typedef tile< 8, 8, int> tile_B;
    typedef tile<16, 8, int> tile_C;
    typedef localai_ext_hct_layout<X> L;
    constexpr int hc = EXT_HCT_HC;

    ggml_cuda_pdl_lc();
    extern __shared__ int4 s_mem4[];
    char  * s_mem = (char *) s_mem4;
    int   * s_w   = (int *) s_mem;
    float * s_wd  = (float *) (s_mem + L::w_bytes);
    float * s_wn  = (float *) (s_mem + L::w_bytes + L::wd_bytes);
    char  * s_buf = s_mem + L::w_bytes + L::wd_bytes + L::wn_bytes;

    const int     lane   = threadIdx.x;
    const int     wp     = threadIdx.y;
    const int     tid    = wp*32 + lane;
    const int     i0base = blockIdx.y*EXT_HCT_TI;
    const int64_t tseg   = (int64_t) blockIdx.x*EXT_HCT_SEG;
    const int64_t tend   = tseg + EXT_HCT_SEG < n_tokens ? tseg + EXT_HCT_SEG : n_tokens;

    // the weight rows of the block and the norm weights of its 32 values: constants of the model, read before the
    // wait for the kernel before (they are not written by it). The scale of row r (stream h, value ig*16 + i) and block b
    // goes to s_wd[((h*2 + ig)*8 + i%8)*EXT_HCT_WDS + b*2 + i/8], so a thread reads the scales of its two rows in 4 float4.
    auto put_row = [&](const int row, const char * src) {
        const int h  = row / EXT_HCT_TI;
        const int l  = row % EXT_HCT_TI;
        float * wd = s_wd + ((h*2 + l/16)*8 + l%8)*EXT_HCT_WDS + (l%16)/8;
#pragma unroll
        for (int b = 0; b < 8; ++b) {
            const char * blk = src + b*34;
            wd[b*2] = __half2float(*(const half *) blk);
            const unsigned short * q = (const unsigned short *) (blk + 2);
            int * d = &s_w[row*EXT_HCT_WS + b*8];
#pragma unroll
            for (int k = 0; k < 8; ++k) {
                d[k] = (int) q[2*k] | ((int) q[2*k + 1] << 16);
            }
        }
    };
    if (wq_aligned) {
        // the 128 rows of 272 bytes in 16-byte loads to a staging area in the buffers, then into the layout of the MMA
        char * raw = s_buf;
        for (int p = tid; p < hc*EXT_HCT_TI*(EXT_HCT_WRAW/16); p += 256) {
            const int row = p / (EXT_HCT_WRAW/16);
            const int c   = p % (EXT_HCT_WRAW/16);
            const int h   = row / EXT_HCT_TI;
            const int l   = row % EXT_HCT_TI;
            *(int4 *) (raw + row*EXT_HCT_WRAW + c*16) = *(const int4 *) (wq + (int64_t) (h*n_embd + i0base + l)*wq_nb1 + c*16);
        }
        __syncthreads();
        if (tid < hc*EXT_HCT_TI) {
            put_row(tid, raw + tid*EXT_HCT_WRAW);
        }
        __syncthreads(); // the staging area is free for the first step
    } else {
        for (int row = tid; row < hc*EXT_HCT_TI; row += 256) {
            const int h = row / EXT_HCT_TI;
            const int l = row % EXT_HCT_TI;
            put_row(row, wq + (int64_t) (h*n_embd + i0base + l)*wq_nb1);
        }
    }
    for (int p = tid; p < hc*EXT_HCT_TI; p += 256) {
        s_wn[p] = w[(p / EXT_HCT_TI)*n_embd + i0base + p % EXT_HCT_TI];
    }

    ggml_cuda_pdl_sync();

    // one step into buffer bf: the 2 image blocks of each token (144 bytes each), the 32 values of the 4 streams, the row
    // scales. A token past the end gets zeros (its results are not written).
    auto load = [&](const int bf, const int64_t t0) {
        char  * b_img = s_buf + bf*L::buf_bytes;
        char  * b_x   = b_img + L::img_bytes;
        char  * b_sc  = b_x + L::x_bytes;
        for (int p = tid; p < EXT_HCT_TT*18; p += 256) {
            const int tk = p / 18;
            const int kb = (p % 18) / 9;
            const int c  = p % 9;
            const int64_t t = t0 + tk;
            char * d = b_img + tk*EXT_HCT_IMGR*4 + kb*144 + c*16;
            if (t < n_tokens) {
                cp_async_cg_16<0>(ggml_cuda_cvta_generic_to_shared(d), (const char *) (y + kb*n_tokens + t) + c*16);
            } else {
                *(int4 *) d = make_int4(0, 0, 0, 0);
            }
        }
        constexpr int xc = EXT_HCT_TI*(int) sizeof(X)/16; // 16-byte chunks of the 32 values of one stream
        for (int p = tid; p < EXT_HCT_TT*hc*xc; p += 256) {
            const int tk = p / (hc*xc);
            const int h  = (p / xc) % hc;
            const int c  = p % xc;
            const int64_t t = t0 + tk;
            char * d = b_x + (tk*localai_ext_hct_xs<X>::v + h*EXT_HCT_TI)*(int) sizeof(X) + c*16;
            if (t < n_tokens) {
                cp_async_cg_16<0>(ggml_cuda_cvta_generic_to_shared(d), (const char *) (x + (t*hc + h)*n_embd + i0base) + c*16);
            } else {
                *(int4 *) d = make_int4(0, 0, 0, 0);
            }
        }
        if (tid < EXT_HCT_TT) {
            const int64_t t = t0 + tid;
            char * d = b_sc + tid*16;
            if (t < n_tokens) {
                cp_async_cg_16<0>(ggml_cuda_cvta_generic_to_shared(d), scales + t*hc);
            } else {
                *(int4 *) d = make_int4(0, 0, 0, 0);
            }
        }
        cp_async_commit_group();
    };

    const int ig = wp & 1;  // the group of 16 values of the row
    const int tg = wp >> 1; // the group of 8 tokens of a step

    load(0, tseg);
    int bf = 0;
#pragma unroll 1
    for (int64_t t0 = tseg; t0 < tend; t0 += EXT_HCT_TT, bf ^= 1) {
        if (t0 + EXT_HCT_TT < tend) {
            load(bf ^ 1, t0 + EXT_HCT_TT);
        } else {
            cp_async_commit_group();
        }
        cp_async_wait_group<1>();
        __syncthreads(); // the copies of this step (and the weights) are visible to every thread

        const int   * s_a  = (const int *) (s_buf + bf*L::buf_bytes);
        const X     * s_x  = (const X *) (s_buf + bf*L::buf_bytes + L::img_bytes);
        const float * s_sc = (const float *) (s_buf + bf*L::buf_bytes + L::img_bytes + L::x_bytes);

        float sum[hc][tile_C::ne];
#pragma unroll
        for (int h = 0; h < hc; ++h) {
#pragma unroll
            for (int l = 0; l < tile_C::ne; ++l) {
                sum[h][l] = 0.0f;
            }
        }

        // the 8 blocks of the image of the 8 tokens of the warp, then per stream its 16 rows: the sum of each (stream,
        // value, token) takes the blocks in the order 0..7, as in localai_ext_hc_gate_pre_mma
        tile_B B[8];
        float  dB[8][2];
#pragma unroll
        for (int b = 0; b < 8; ++b) {
            const int off = (b >> 2)*36 + 4 + (b & 3)*8; // the values of block b in the row of a token
            load_generic(B[b], s_a + tg*8*EXT_HCT_IMGR + off, EXT_HCT_IMGR);
#pragma unroll
            for (int l = 0; l < 2; ++l) {
                dB[b][l] = ((const float *) s_a)[(tg*8 + tile_C::get_j(l))*EXT_HCT_IMGR + (b >> 2)*36 + (b & 3)];
            }
        }
#pragma unroll
        for (int h = 0; h < hc; ++h) {
            const int row0 = h*EXT_HCT_TI + ig*16;
            float dA[16]; // [b*2 + i/8]: the scales of the rows i and i + 8 of the thread
            const float4 * wd4 = (const float4 *) (s_wd + ((h*2 + ig)*8 + lane/4)*EXT_HCT_WDS);
#pragma unroll
            for (int k = 0; k < 4; ++k) {
                const float4 v = wd4[k];
                dA[4*k] = v.x; dA[4*k + 1] = v.y; dA[4*k + 2] = v.z; dA[4*k + 3] = v.w;
            }
#pragma unroll
            for (int b = 0; b < 8; ++b) {
                tile_A A;
                load_ldmatrix(A, s_w + row0*EXT_HCT_WS + b*8, EXT_HCT_WS);
                tile_C C;
                mma(C, A, B[b]);
#pragma unroll
                for (int l = 0; l < tile_C::ne; ++l) {
                    sum[h][l] += C.x[l]*dA[b*2 + l/2]*dB[b][l % 2];
                }
            }
        }

#pragma unroll
        for (int l = 0; l < tile_C::ne; ++l) {
            const int     il = ig*16 + tile_C::get_i(l);
            const int     tk = tg*8 + tile_C::get_j(l);
            const int64_t it = t0 + tk;
            if (it >= n_tokens) {
                continue;
            }
            // localai_ext_hc_norm_pre, with x, its row scale and w from shared memory
            float s = 0.0f;
#pragma unroll
            for (int ih = 0; ih < hc; ++ih) {
                float xv = s_sc[tk*hc + ih] * localai_ext_rows::get(s_x, (int64_t) tk*localai_ext_hct_xs<X>::v + ih*EXT_HCT_TI + il);
                xv *= s_wn[ih*EXT_HCT_TI + il];
                const float wv = 1.0f / (1.0f + expf(-sum[ih][l]));
                s += xv * wv;
            }
            dst[(i0base + il)*sd0 + it*sd1] = scale * s;
        }
        __syncthreads(); // every thread is done with buffer bf before the next step loads into it
    }
#else
    GGML_UNUSED_VARS(x, w, scales, wq, wq_nb1, y, dst, n_embd, n_tokens, sd0, sd1, scale, wq_aligned);
    NO_DEVICE_CODE;
#endif // defined(AMPERE_MMA_AVAILABLE) && defined(CP_ASYNC_AVAILABLE)
}

// Automatic: Jetson Thor and GB10, for batches of EXT_HCT_AUTO_MIN_T tokens or more (measured faster on both at batches of 512
// and 2048 tokens). The discrete GPUs keep the other kernels until they are measured. 1: every NVIDIA GPU that has the int8
// tensor cores in the build and the shared memory for the kernel.
static constexpr int64_t EXT_HCT_AUTO_MIN_T = 256;

bool localai_ext_hc_gate_tile_use(const int device, const int64_t n_tokens, const bool rows16) {
    const int mode = localai_ext::hc_gate_tile_mode();
    if (mode == 0 || !localai_ext_adapter::has_int8_mma(device)) {
        return false;
    }
    const size_t need = rows16 ? localai_ext_hct_layout<half>::total : localai_ext_hct_layout<float>::total;
    if (ggml_cuda_info().devices[device].smpbo < need) {
        return false;
    }
    return mode == 1 || (localai_dev::auto_ext_hc_gate_tile(localai_dev_props(device)) && n_tokens >= EXT_HCT_AUTO_MIN_T);
}

template <typename X>
static void localai_ext_hc_gate_tile_run(const X * x, const float * w, const float * scales, const char * wq, int64_t wq_nb1,
        const void * gq, float * dst, int n_embd, int64_t T, float scale, cudaStream_t stream) {
    GGML_ASSERT(n_embd % EXT_HCT_TI == 0);
    const int smem = localai_ext_hct_layout<X>::total;
    CUDA_SET_SHARED_MEMORY_LIMIT(localai_ext_hc_gate_tile_kernel<X>, smem);
    const dim3 grid((unsigned) ((T + EXT_HCT_SEG - 1)/EXT_HCT_SEG), (unsigned) (n_embd/EXT_HCT_TI), 1);
    const ggml_cuda_kernel_launch_params lp(grid, dim3(32, 8, 1), smem, stream);
    ggml_cuda_kernel_launch(localai_ext_hc_gate_tile_kernel<X>, lp, x, w, scales, wq, wq_nb1, (const block_q8_1_mmq *) gq, dst,
        n_embd, T, (int64_t) 1, (int64_t) n_embd, scale, (uintptr_t) wq % 16 == 0 && wq_nb1 % 16 == 0);
    CUDA_CHECK(cudaGetLastError());
}

void localai_ext_hc_gate_tile(const float * x, const float * w, const float * scales, const char * wq, int64_t wq_nb1,
        const void * gq, float * dst, int n_embd, int64_t T, float scale, cudaStream_t stream) {
    localai_ext_hc_gate_tile_run<float>(x, w, scales, wq, wq_nb1, gq, dst, n_embd, T, scale, stream);
}

void localai_ext_hc_gate_tile(const half * x, const float * w, const float * scales, const char * wq, int64_t wq_nb1,
        const void * gq, float * dst, int n_embd, int64_t T, float scale, cudaStream_t stream) {
    localai_ext_hc_gate_tile_run<half>(x, w, scales, wq, wq_nb1, gq, dst, n_embd, T, scale, stream);
}

const char * localai_ext_cuda_hc_gate_tile_switch_state(const int device) {
    if (!localai_ext_adapter::is_nvidia(device) || !localai_ext_adapter::has_int8_mma(device)) {
        return "not_used";
    }
    // the state of the device for a prompt batch: a batch below the automatic limit keeps the other kernels
    return localai_ext_hc_gate_tile_use(device, EXT_HCT_AUTO_MIN_T, true) ? "on" : "off";
}

#else // HIP and MUSA: the node itself is not available

const char * localai_ext_cuda_hc_gate_tile_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
