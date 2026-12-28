// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// localai.moe.down on CUDA (see localai-ext-moe-down.h for what it computes).
//
// The forward runs the upstream MMQ code of MUL_MAT_ID (ggml_cuda_mul_mat_q) with the up product of the experts as its
// src1, and marks that src1 for this thread. A hook line in mmq.cu, where MUL_MAT_ID quantises its gathered src1, asks
// localai_ext_moe_down_quantize first: for the marked src1 it runs the quantisers below, which apply the activation to
// each value as they read it. Everything else (the routing helper, the tile choice, the product kernels, the narrow
// tails of patch 0106) is the upstream code, so the product has the bits of the upstream node.
//
// The two quantisers are quantize_mmq_q8_1 (non-scatter, one channel) and quantize_mmq_mxfp4 (non-scatter, one channel)
// of quantize.cu with the activation in front of the first use of a value. Their arithmetic must stay the arithmetic of
// those kernels: LOCALAI_MOE_DOWN_EXACT compares the bits with the upstream nodes, and check-hooks.sh checks the upstream
// lines they copy.

#include "localai-ext-adapter.cuh"
#include "../localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>
#include <cstring>

#ifdef LOCALAI_EXT_CUDA

// the src1 that the next quantise of src1 in MUL_MAT_ID on this thread applies the activation to
struct localai_moe_down_mark {
    const ggml_tensor * src1  = nullptr;
    int                 act   = LOCALAI_EXT_MOE_DOWN_ACT_RELU2;
    float               scale = 1.0f;
    float               cap   = 1.0f;
    bool                used  = false;
};
static thread_local localai_moe_down_mark localai_moe_down_cur;

// the four int8 values of a thread in quantize_mmq_q8_1 (mmq_i8x4 of quantize.cu, which is local to that file)
struct alignas(4) localai_moe_down_i8x4 { int8_t x, y, z, w; };
static_assert(sizeof(localai_moe_down_i8x4) == 4);

// the expressions of the upstream nodes: scale (scale*x + 0), tanh, scale (cap*t + 0), relu (fmaxf(x, 0)), sqr (x*x),
// which are also the expressions of the fused kernel of patch 0154
template <int act>
static __device__ __forceinline__ float localai_moe_down_act(const float x, const float scale, const float cap) {
    if constexpr (act == LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP) {
        const float v = tanhf(scale * x) * cap;
        const float r = fmaxf(v, 0.0f);
        return r * r;
    } else {
        const float r = fmaxf(x, 0.0f);
        return r * r;
    }
}

// quantize_mmq_q8_1<float, ds_layout, false> of quantize.cu for one channel (ne2 = 1), with the activation
template <mmq_q8_1_ds_layout ds_layout, int act>
static __global__ void localai_moe_down_q8_1(
        const float * __restrict__ x, const int32_t * __restrict__ ids, void * __restrict__ vy,
        const int64_t ne00, const int64_t s01, const int64_t ne0, const int ne1, const float scale, const float cap) {

    constexpr int vals_per_scale = ds_layout == MMQ_Q8_1_DS_LAYOUT_D2S6 ? 64 : 32;
    constexpr int vals_per_sum   = ds_layout == MMQ_Q8_1_DS_LAYOUT_D2S6 ? 16 : 32;

    const int64_t i0 = ((int64_t)blockDim.x*blockIdx.y + threadIdx.x)*4;

    if (i0 >= ne0) {
        return;
    }

    const int64_t i00 = i0;
    ggml_cuda_pdl_sync();

    const int64_t i01 = ids ? ids[blockIdx.x] : blockIdx.x;
    const int64_t base_idx = i01*s01;

    block_q8_1_mmq * y = (block_q8_1_mmq *) vy;

    const int64_t k_block = i0 / QK8_1_MMQ; // column block in the channel
    const int64_t iqs     = i0 % QK8_1_MMQ; // quant index in block

    float4 xi = make_float4(0.0f, 0.0f, 0.0f, 0.0f);
    if (i0 < ne00) {
        const float4 v = ((const float4 *) x)[(base_idx + i00)/4];
        xi.x = localai_moe_down_act<act>(v.x, scale, cap);
        xi.y = localai_moe_down_act<act>(v.y, scale, cap);
        xi.z = localai_moe_down_act<act>(v.z, scale, cap);
        xi.w = localai_moe_down_act<act>(v.w, scale, cap);
    }
    float amax = fabsf(xi.x);
    amax = fmaxf(amax, fabsf(xi.y));
    amax = fmaxf(amax, fabsf(xi.z));
    amax = fmaxf(amax, fabsf(xi.w));

#pragma unroll
    for (int offset = vals_per_scale/8; offset > 0; offset >>= 1) {
        amax = fmaxf(amax, ggml_cuda_shfl_xor(amax, offset, WARP_SIZE));
    }

    const float d_inv = 127.0f / amax;
    localai_moe_down_i8x4 q;
    q.x = roundf(xi.x*d_inv);
    q.y = roundf(xi.y*d_inv);
    q.z = roundf(xi.z*d_inv);
    q.w = roundf(xi.w*d_inv);
    const float d = 1.0f / d_inv;

    float sum = 0.0f;
    if (ds_layout != MMQ_Q8_1_DS_LAYOUT_D4) {
        int sum_q = int(q.x) + int(q.y) + int(q.z) + int(q.w);

#pragma unroll
        for (int offset = vals_per_sum/8; offset > 0; offset >>= 1) {
            sum_q += ggml_cuda_shfl_xor(sum_q, offset, WARP_SIZE);
        }

        sum = d * float(sum_q);
    }

    const int64_t ib = k_block*ne1 + blockIdx.x;

    ggml_cuda_memcpy_1<4>(y[ib].qs + iqs, &q);

    if (ds_layout == MMQ_Q8_1_DS_LAYOUT_D2S6) {
        if (iqs % 16 == 0 && iqs < 96) {
            y[ib].d2s6[2 + iqs/16] = sum;
            if (iqs % 64 == 0) {
                y[ib].d2s6[iqs/64] = d;
            }
        }
    } else if (iqs % 32 == 0) {
        if (ds_layout == MMQ_Q8_1_DS_LAYOUT_DS4) {
            y[ib].ds4[iqs/32] = make_half2(d, sum);
        } else {
            y[ib].d4[iqs/32]  = d;
        }
    }
}

// compute_e8m0_scale of quantize.cu
static __device__ __forceinline__ uint8_t localai_moe_down_e8m0(float amax) {
    if (!(amax > 0.0f)) {
        return 0;
    }
    constexpr int FP4_E2M1_EMAX = 2;
    const float e = log2f(amax);
    const int e_int = __float2int_rn(e);
    const int shared_exp = e_int - FP4_E2M1_EMAX;
    int biased = shared_exp + 127;
    biased = max(biased, 0);
    biased = min(biased, 254);
    return static_cast<uint8_t>(biased);
}

// quantize_mmq_mxfp4<float, false> of quantize.cu for one channel (ne2 = 1), with the activation
template <int act>
static __global__ void localai_moe_down_mxfp4(
        const float * __restrict__ x, const int32_t * __restrict__ ids, void * __restrict__ vy,
        const int64_t ne00, const int64_t s01, const int64_t ne0, const int ne1, const float scale, const float cap) {
    constexpr int vals_per_scale = 32;
    constexpr int vals_per_warp  = 2 * vals_per_scale;

    const int warp_id = threadIdx.y;
    const int lane_id_32 = threadIdx.x;

    const int nwarps = blockDim.y;

    const int64_t warp_start_offset = (blockIdx.y * nwarps + warp_id) * vals_per_warp;

    if (warp_start_offset >= ne0) {
        return;
    }

    const int64_t block_fp4_mmq_size = QK_FP4_MMQ;
    const int64_t k_block            = warp_start_offset / block_fp4_mmq_size;
    const int64_t quad_idx_in_block  = (warp_start_offset % block_fp4_mmq_size) / vals_per_warp;

    const int group_id = lane_id_32 / 4;
    const int lane_in_group = lane_id_32 % 4;
    const int base = group_id * 2;

    ggml_cuda_pdl_sync();
    const int64_t i01 = ids ? ids[blockIdx.x] : blockIdx.x;
    const int64_t base_pos = i01 * s01;

    uint8_t scales[2];
    char2   packed[2];

#pragma unroll
    for (int b = 0; b < 2; ++b) {
        const int64_t i0 = warp_start_offset + b * vals_per_scale + lane_id_32;
        const float xi = (i0 < ne00) ? localai_moe_down_act<act>(x[base_pos + i0], scale, cap) : 0.0f;

        float amax = fabsf(xi);
#pragma unroll
        for (int mask = 16; mask > 0; mask >>= 1) {
            amax = fmaxf(amax, ggml_cuda_shfl_xor(amax, mask, WARP_SIZE));
        }

        const uint8_t e = localai_moe_down_e8m0(amax);
        scales[b] = e;
        const float inv_s = (amax == 0.0f) ? 0.0f : __frcp_rn(ggml_cuda_e8m0_to_fp32(e));

#if CUDART_VERSION >= 12080
        const float scaled_val = xi * inv_s;

        const float val0 = ggml_cuda_shfl(scaled_val, base, WARP_SIZE);
        const float val1 = ggml_cuda_shfl(scaled_val, base + 16, WARP_SIZE);
        const float val2 = ggml_cuda_shfl(scaled_val, base + 1, WARP_SIZE);
        const float val3 = ggml_cuda_shfl(scaled_val, base + 17, WARP_SIZE);

        __nv_fp4x4_e2m1 fp4_packed(make_float4(val0, val1, val2, val3));
        packed[b] = *(char2 *) &fp4_packed;
#else
        const uint8_t q_val = ggml_cuda_float_to_fp4_e2m1(xi, inv_s);

        const uint8_t q_lo_0 = ggml_cuda_shfl(q_val, base,      WARP_SIZE);
        const uint8_t q_lo_1 = ggml_cuda_shfl(q_val, base + 1,  WARP_SIZE);
        const uint8_t q_hi_0 = ggml_cuda_shfl(q_val, base + 16, WARP_SIZE);
        const uint8_t q_hi_1 = ggml_cuda_shfl(q_val, base + 17, WARP_SIZE);

        char2 q;
        q.x = (q_hi_0 << 4) | q_lo_0;
        q.y = (q_hi_1 << 4) | q_lo_1;
        packed[b] = q;
#endif // CUDART_VERSION >= 12080
    }

    block_fp4_mmq * y = (block_fp4_mmq *) vy;
    block_fp4_mmq * yb = y + (k_block * ne1 + blockIdx.x);
    char2 * yqs2 = (char2 *) yb->qs;
    if (lane_in_group == 0) {
        yqs2[quad_idx_in_block * 16 + 0 * 8 + group_id] = packed[0];
        yqs2[quad_idx_in_block * 16 + 1 * 8 + group_id] = packed[1];
    }
    if (lane_id_32 == 0) {
        yb->d4[quad_idx_in_block] = (scales[1] << 8) | scales[0];
    }
}

template <int act>
static void localai_moe_down_launch(const bool native_fp4, const int ds_layout, const float * x, const int32_t * ids, void * vy,
        const int64_t ne00, const int64_t s01, const int64_t ne0, const int64_t ne1, const float scale, const float cap, cudaStream_t stream) {
    if (native_fp4) {
        GGML_ASSERT(ne0 % (2 * QK_MXFP4) == 0);
        constexpr int nwarps = 8;
        constexpr int vals_per_block = nwarps * 2 * QK_MXFP4;
        const dim3 num_blocks(ne1, (ne0 + vals_per_block - 1) / vals_per_block, 1);
        const dim3 block_size(WARP_SIZE, nwarps, 1);
        localai_moe_down_mxfp4<act><<<num_blocks, block_size, 0, stream>>>(x, ids, vy, ne00, s01, ne0, (int) ne1, scale, cap);
        return;
    }
    GGML_ASSERT(ne00 % 4 == 0 && ne0 % QK8_1_MMQ == 0);
    const dim3 num_blocks(ne1, (ne0 + 4*CUDA_QUANTIZE_BLOCK_SIZE_MMQ - 1) / (4*CUDA_QUANTIZE_BLOCK_SIZE_MMQ), 1);
    const dim3 block_size(CUDA_QUANTIZE_BLOCK_SIZE_MMQ, 1, 1);
    switch ((mmq_q8_1_ds_layout) ds_layout) {
        case MMQ_Q8_1_DS_LAYOUT_D4:
            localai_moe_down_q8_1<MMQ_Q8_1_DS_LAYOUT_D4, act><<<num_blocks, block_size, 0, stream>>>(x, ids, vy, ne00, s01, ne0, (int) ne1, scale, cap);
            break;
        case MMQ_Q8_1_DS_LAYOUT_DS4:
            localai_moe_down_q8_1<MMQ_Q8_1_DS_LAYOUT_DS4, act><<<num_blocks, block_size, 0, stream>>>(x, ids, vy, ne00, s01, ne0, (int) ne1, scale, cap);
            break;
        case MMQ_Q8_1_DS_LAYOUT_D2S6:
            localai_moe_down_q8_1<MMQ_Q8_1_DS_LAYOUT_D2S6, act><<<num_blocks, block_size, 0, stream>>>(x, ids, vy, ne00, s01, ne0, (int) ne1, scale, cap);
            break;
        default:
            GGML_ABORT("localai.moe.down: unknown q8_1 layout");
    }
}

bool localai_ext_moe_down_quantize(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int32_t * ids_src1, const bool scatter,
        const bool native_fp4, const int ds_layout, const ggml_type type_src0, void * dst, const int64_t ne10, const int64_t ne10_padded,
        const int64_t ne11_flat) {
    localai_moe_down_mark & m = localai_moe_down_cur;
    if (m.src1 == nullptr || m.src1 != src1) {
        return false;
    }
    // localai_ext_moe_down_check refuses the shapes that take these paths; a change of the upstream code that reaches them
    // stops here instead of reading the hidden rows without the activation
    if (scatter || src1->type != GGML_TYPE_F32 || (native_fp4 && type_src0 != GGML_TYPE_MXFP4)) {
        GGML_ABORT("localai.moe.down: the product took a quantise path the node does not have");
    }
    const int64_t s01 = src1->nb[1] / sizeof(float);
    const float * x = (const float *) src1->data;
    cudaStream_t stream = ctx.stream();
    if (m.act == LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP) {
        localai_moe_down_launch<LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP>(native_fp4, ds_layout, x, ids_src1, dst, ne10, s01, ne10_padded, ne11_flat, m.scale, m.cap, stream);
    } else {
        localai_moe_down_launch<LOCALAI_EXT_MOE_DOWN_ACT_RELU2>(native_fp4, ds_layout, x, ids_src1, dst, ne10, s01, ne10_padded, ne11_flat, m.scale, m.cap, stream);
    }
    m.used = true;
    return true;
}

// the MUL_MAT_ID the node stands for: same result tensor, op, sources and precision hints of the upstream node
static void localai_moe_down_as_mm(const ggml_tensor * op, ggml_tensor & mm) {
    const localai_ext_params p = localai_ext_get_params(op);
    mm = *op;
    memset(mm.op_params, 0, sizeof(mm.op_params));
    for (int i = 0; i < GGML_MAX_SRC; i++) {
        mm.src[i] = nullptr;
    }
    mm.op     = GGML_OP_MUL_MAT_ID;
    mm.src[0] = op->src[1];
    mm.src[1] = op->src[0];
    mm.src[2] = op->src[2];
    ggml_prec_set_acc(&mm, (ggml_prec) p.spare[1]);
    ggml_prec_set_src(&mm, (ggml_prec) p.spare[0], 1);
}

// Does ggml_cuda_mul_mat_id (mm.cu) send this product to ggml_cuda_mul_mat_q, with a quantise of src1 that the node has:
// the same questions in the same order, for an F32 input and output, no weight scale and no fused op.
static bool localai_moe_down_takes_mmq(const ggml_tensor * op, const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    const ggml_tensor * x = op->src[0], * w = op->src[1], * ids = op->src[2];
    const int cc = localai_ext_adapter::cc_of(device);
    if (!ggml_is_quantized(w->type)) {
        return false;
    }
    ggml_tensor mm;
    localai_moe_down_as_mm(op, mm);
    if (ggml_cuda_should_use_mmq_few(w, x, ids, &mm, cc)) {
        return false;
    }
    const int64_t T = mm.ne[2];
    if (T <= MMVQ_MAX_BATCH_SIZE && T <= get_mmvq_mmid_max_batch(w->type, cc)) {
        return false;
    }
    if (!ggml_cuda_should_use_mmq(w->type, cc, x->ne[2], w->ne[2])) {
        return false;
    }
    const ggml_prec requested = ggml_prec_get_src(&mm, 1);
    if (!ggml_cuda_mmq_prec_src1_supported(requested)) {
        return false;
    }
    // the native FP4 tiles: the node has the MXFP4 quantiser only (NVFP4 also writes a scale per column)
    if (ggml_cuda_mmq_get_prec_src1(w->type, requested, cc) == GGML_PREC_Q4 && w->type != GGML_TYPE_MXFP4) {
        return false;
    }
    // a broadcast src1 (one row per token) takes the scatter quantiser, which the node does not have
    return !(x->ne[1] == 1 && ids->ne[0] > 1);
}

static bool localai_ext_moe_down_check(const ggml_tensor * op) {
    const localai_ext_params p = localai_ext_get_params(op);
    if (p.version != LOCALAI_EXT_PARAMS_VERSION || p.variant != 0 ||
            (p.n_lo != LOCALAI_EXT_MOE_DOWN_ACT_RELU2 && p.n_lo != LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP)) {
        return false;
    }
    for (int i = 0; i < GGML_MAX_SRC; ++i) {
        if ((op->src[i] != nullptr) != (i < 3)) {
            return false;
        }
    }
    const ggml_tensor * x = op->src[0], * w = op->src[1], * ids = op->src[2];
    const int64_t n_ff = w->ne[0], n_embd = w->ne[1], k = ids->ne[0], T = ids->ne[1];
    if (x->type != GGML_TYPE_F32 || !ggml_is_contiguous(x) || x->ne[0] != n_ff || x->ne[1] != k || x->ne[2] != T || x->ne[3] != 1 ||
            n_ff % 4 != 0 || (uintptr_t) x->data % sizeof(float4) != 0) {
        return false;
    }
    if (w->ne[3] != 1 || w->nb[0] != ggml_type_size(w->type) || k > w->ne[2]) {
        return false;
    }
    if (ids->type != GGML_TYPE_I32 || ids->nb[0] != sizeof(int32_t) || ids->ne[2] != 1 || ids->ne[3] != 1) {
        return false;
    }
    return op->type == GGML_TYPE_F32 && ggml_is_contiguous(op) && op->ne[0] == n_embd && op->ne[1] == k && op->ne[2] == T && op->ne[3] == 1;
}

static std::atomic<int64_t> localai_ext_moe_down_fired{0};

bool localai_ext_cuda_moe_down_supported(const ggml_tensor * op) {
    return localai_ext_moe_down_check(op) && localai_moe_down_takes_mmq(op, ggml_cuda_get_device());
}

void localai_ext_cuda_moe_down(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    if (!localai_ext_moe_down_check(dst) || !localai_moe_down_takes_mmq(dst, ctx.device)) {
        GGML_ABORT("localai.moe.down: the node does not pass its check (the graph changed after the backend took it)");
    }
    const localai_ext_params p = localai_ext_get_params(dst);
    ggml_tensor mm;
    localai_moe_down_as_mm(dst, mm);
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.down fired T=%d n_ff=%d n_embd=%d k=%d %s\n", (int) dst->ne[2], (int) dst->src[1]->ne[0],
            (int) dst->ne[0], (int) dst->ne[1], ggml_type_name(dst->src[1]->type));
    }
    localai_ext_moe_down_fired.fetch_add(1);

    localai_moe_down_mark & m = localai_moe_down_cur;
    m.src1  = dst->src[0];
    m.act   = p.n_lo;
    m.scale = p.scale;
    m.cap   = p.eps;
    m.used  = false;
    ggml_cuda_mul_mat_q(ctx, mm.src[0], mm.src[1], mm.src[2], &mm);
    const bool used = m.used;
    m = localai_moe_down_mark();
    if (!used) {
        GGML_ABORT("localai.moe.down: the product did not quantise its input through the node");
    }
}

// The devices where the switch, unset, turns the node on: the rule auto_ext_moe_down of device_rules.h, from the devices
// where it was measured (PATCHES.md). Elsewhere the node runs only with LLAMA_LOCALAI_EXT_MOE_DOWN=1.
static bool localai_ext_moe_down_device_ok(const int device, const bool force) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return false;
    }
    const int mode = localai_ext::moe_down_mode();
    return force || mode == 1 || (mode == -1 && localai_dev::auto_ext_moe_down(localai_dev_props(device)));
}

bool localai_ext_cuda_moe_down_allowed(const int device, const ggml_tensor * op) {
    const bool force = (localai_ext_get_params(op).flags & LOCALAI_EXT_MOE_DOWN_FORCE) != 0;
    return localai_ext_moe_down_device_ok(device, force) && localai_ext_moe_down_check(op) && localai_moe_down_takes_mmq(op, device);
}

const char * localai_ext_cuda_moe_down_switch_state(const int device) {
    if (device < 0 || device >= ggml_cuda_info().device_count || !localai_ext_adapter::is_nvidia(device)) {
        return "not_used";
    }
    return localai_ext_moe_down_device_ok(device, false) ? "on" : "off";
}

#else // HIP and MUSA: the op is not available, the model builder emits the upstream graph

bool localai_ext_moe_down_quantize(ggml_backend_cuda_context & ctx, const ggml_tensor * src1, const int32_t * ids_src1, const bool scatter,
        const bool native_fp4, const int ds_layout, const ggml_type type_src0, void * dst, const int64_t ne10, const int64_t ne10_padded,
        const int64_t ne11_flat) {
    GGML_UNUSED(ctx); GGML_UNUSED(src1); GGML_UNUSED(ids_src1); GGML_UNUSED(scatter); GGML_UNUSED(native_fp4); GGML_UNUSED(ds_layout);
    GGML_UNUSED(type_src0); GGML_UNUSED(dst); GGML_UNUSED(ne10); GGML_UNUSED(ne10_padded); GGML_UNUSED(ne11_flat);
    return false;
}

bool localai_ext_cuda_moe_down_supported(const ggml_tensor * op) {
    GGML_UNUSED(op);
    return false;
}

void localai_ext_cuda_moe_down(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {
    GGML_UNUSED(ctx);
    GGML_UNUSED(dst);
    GGML_ABORT("localai.moe.down is not available on this backend");
}

bool localai_ext_cuda_moe_down_allowed(const int device, const ggml_tensor * op) {
    GGML_UNUSED(device);
    GGML_UNUSED(op);
    return false;
}

const char * localai_ext_cuda_moe_down_switch_state(const int device) {
    GGML_UNUSED(device);
    return "not_used";
}

#endif // LOCALAI_EXT_CUDA
