// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the one place that includes the internals of ggml-cuda. The kernels and forwards of the
// extension include this file and no other upstream header, so a change of upstream shows up here, either as a
// compile error or as one of the static_asserts below. check-hooks.sh fails when another file of the extension
// includes an upstream header.

#pragma once

#if !defined(GGML_USE_HIP) && !defined(GGML_USE_MUSA)
#define LOCALAI_EXT_CUDA 1
#endif

#include "common.cuh"
#include "common-arch.cuh"
#include "common-context.cuh"
#include "common-float.cuh"
#include "common-launch.cuh"
#include "common-math.cuh"
#include "common-reduce.cuh"
#include "cp-async.cuh"
#include "quantize.cuh"
#include "fwht.cuh"
#include "mm.cuh"
#include "mma.cuh"
#include "mmq-few.cuh"
#include "mmvf.cuh"
#include "mmvq.cuh"
#include "unary.cuh"
#include "vecdotq.cuh"

#include "../localai-ext/localai-ext.h"

#include <cstddef>

#ifdef LOCALAI_EXT_CUDA

// the q8_1 image of an activation as the MMQ kernels read it: blocks of 128 values, block (column block, token) at
// column block * n_tokens + token, the quantised values after 16 bytes of scales
static_assert(sizeof(block_q8_1_mmq) == 144, "block_q8_1_mmq changed: the image writers of the extension must follow");
static_assert(offsetof(block_q8_1_mmq, qs) == 16, "block_q8_1_mmq changed: the image writers of the extension must follow");
static_assert(QK8_1_MMQ == 128, "QK8_1_MMQ changed: the image writers of the extension must follow");
static_assert(MATRIX_ROW_PADDING == 512, "MATRIX_ROW_PADDING changed: the shapes the extension accepts must follow");
// localai.moe.few calls vec_dot_nvfp4_q8_1 with the lane order of the one-warp mat-vec (two lanes per block of 64 values)
static_assert(QK_NVFP4 == 64 && QI_NVFP4 == 8 && VDR_NVFP4_Q8_1_MMVQ == 4 && sizeof(block_nvfp4) == 36, "NVFP4 changed: localai.moe.few must follow");
static_assert(QK8_1 == 32 && sizeof(block_q8_1) == 36, "block_q8_1 changed: localai.moe.few must follow");
static_assert(sizeof(block_q8_0) == 34, "block_q8_0 changed: the gate kernel reads Q8_0 rows directly");

namespace localai_ext_adapter {

// the compute capability and the warp size of a device
static inline int cc_of(const int device) {
    return ggml_cuda_info().devices[device].cc;
}

static inline int warp_size_of(const int device) {
    return ggml_cuda_info().devices[device].warp_size;
}

static inline bool is_nvidia(const int device) {
    return GGML_CUDA_CC_IS_NVIDIA(cc_of(device));
}

// the devices where an op that measured faster runs when the switch is unset: DGX Spark (compute capability 12.1)
// and Jetson Thor (11.0 with memory shared with the CPU)
static inline bool is_thor(const int device) {
    const auto & info = ggml_cuda_info().devices[device];
    return info.cc == 1100 && info.type == GGML_BACKEND_DEVICE_TYPE_IGPU;
}
static inline bool is_auto_device(const int device) {
    return is_thor(device) || ggml_cuda_info().devices[device].cc == GGML_CUDA_CC_GB10;
}

// does the build have code with the int8 tensor-core instruction (mma m16n8k32, Ampere and newer) for this device
static inline bool has_int8_mma(const int device) {
    const int cc = cc_of(device);
    return GGML_CUDA_CC_IS_NVIDIA(cc) && ggml_cuda_highest_compiled_arch(cc) >= GGML_CUDA_CC_AMPERE;
}

// a tensor that only has a shape and a type, to ask the dispatch of the upstream matmul a question, or to give
// ggml_cuda_mul_mat_q a src1 and a dst
static inline void fake_tensor(ggml_tensor & t, const ggml_type type, const int64_t ne0, const int64_t ne1, void * data) {
    memset(&t, 0, sizeof(t));
    t.type  = type;
    t.ne[0] = ne0;
    t.ne[1] = ne1;
    t.ne[2] = 1;
    t.ne[3] = 1;
    t.nb[0] = ggml_type_size(type);
    t.nb[1] = ggml_row_size(type, ne0);
    t.nb[2] = t.nb[1]*ne1;
    t.nb[3] = t.nb[2];
    t.data  = data;
}

// Does ggml_cuda_mul_mat send MUL_MAT(w, F32 [w->ne[0], n_cols]) to the MMQ kernel with the q8_1 image of its input? The
// same chain of questions as ggml_cuda_mul_mat (mm.cu), for a plain weight (no scale, no hadamard hint) and F32 in and out.
static inline bool mul_mat_takes_mmq(const ggml_tensor * w, const int64_t n_cols, const int device) {
    if (!ggml_is_quantized(w->type) || w->ne[2] != 1 || w->ne[3] != 1 || w->extra != nullptr || w->nb[0] != ggml_type_size(w->type)) {
        return false;
    }
    ggml_tensor src1, dst;
    fake_tensor(src1, GGML_TYPE_F32, w->ne[0], n_cols, nullptr);
    fake_tensor(dst,  GGML_TYPE_F32, w->ne[1], n_cols, nullptr);
    dst.op     = GGML_OP_MUL_MAT;
    dst.src[0] = const_cast<ggml_tensor *>(w);
    dst.src[1] = &src1;

    const int cc        = cc_of(device);
    const int warp_size = warp_size_of(device);
    return GGML_CUDA_CC_IS_NVIDIA(cc) && !ggml_cuda_op_mul_mat_use_fwht(&dst) &&
        !ggml_cuda_should_use_mmq_few(w, &src1, nullptr, &dst, cc) &&
        !ggml_cuda_should_use_mmvf(w, src1.type, dst.type, cc, warp_size, n_cols, false) &&
        !ggml_cuda_should_use_mmf(w->type, cc, warp_size, w->ne, w->nb, n_cols, false) &&
        !ggml_cuda_should_use_mmvq(w->type, cc, n_cols) &&
        ggml_cuda_should_use_mmq(w->type, cc, n_cols, 0) &&
        ggml_cuda_mmq_get_prec_src1(w->type, ggml_prec_get_src(&dst, 1), cc) != GGML_PREC_Q4;
}

// is the q8_1 layout of the MMQ kernel for this weight the one with one scale per 32 values (what our norm kernel writes)
static inline bool image_layout_is_d4(const ggml_type weight_type, const int device) {
    // the layout of Q2_K depends on the GPU; without a device (a check of shapes and types only) take a GPU with MMA
    return mmq_get_q8_1_ds_layout(weight_type, device >= 0 ? cc_of(device) : GGML_CUDA_CC_AMPERE) == MMQ_Q8_1_DS_LAYOUT_D4;
}

// dst[t*dst_stride + r] = MUL_MAT(w, x)[r, t] with the MMQ kernel, where x was quantised already: q8 is its image of
// n_cols columns of ne10 values. Runs the same code as the matmul node would (the tile shapes and the order of the sums
// depend on the shapes only), so the result has the same bits.
static inline void mul_mat_q_image(ggml_backend_cuda_context & ctx, const ggml_tensor * w, const void * q8,
        const int64_t ne10, const int64_t n_cols, float * dst, const int64_t dst_stride) {
    ggml_tensor src1, out;
    fake_tensor(src1, GGML_TYPE_F32, ne10, n_cols, const_cast<void *>(q8));
    fake_tensor(out,  GGML_TYPE_F32, w->ne[1], n_cols, dst);
    out.nb[1]  = dst_stride*sizeof(float);
    out.nb[2]  = out.nb[1]*n_cols;
    out.nb[3]  = out.nb[2];
    out.op     = GGML_OP_MUL_MAT;
    out.src[0] = const_cast<ggml_tensor *>(w);
    out.src[1] = &src1;

    // the matmul takes the image of src1 from the context when the producer named the tensor (patches/0125)
    const void *        keep_q8   = ctx.glue_q8;
    const ggml_tensor * keep_src1 = ctx.glue_src1;
    ctx.glue_q8   = q8;
    ctx.glue_src1 = &src1;
    ggml_cuda_mul_mat_q(ctx, w, &src1, nullptr, &out);
    ctx.glue_q8   = keep_q8;
    ctx.glue_src1 = keep_src1;
}

// dst = MUL_MAT(w, x) for an F32 x of n_cols columns, quantised by the matmul itself
static inline void mul_mat_q_plain(ggml_backend_cuda_context & ctx, const ggml_tensor * w, const float * x,
        const int64_t ne10, const int64_t n_cols, float * dst) {
    ggml_tensor src1, out;
    fake_tensor(src1, GGML_TYPE_F32, ne10, n_cols, const_cast<float *>(x));
    fake_tensor(out,  GGML_TYPE_F32, w->ne[1], n_cols, dst);
    out.op     = GGML_OP_MUL_MAT;
    out.src[0] = const_cast<ggml_tensor *>(w);
    out.src[1] = &src1;
    ggml_cuda_mul_mat_q(ctx, w, &src1, nullptr, &out);
}

// the q8_1 image of an F32 [ne0, n_cols] activation for the matmuls of a weight of this type
static inline void quantize_image(ggml_backend_cuda_context & ctx, const float * x, void * q8, const ggml_type weight_type,
        const int64_t ne0, const int64_t n_cols) {
    quantize_mmq_q8_1_cuda(x, GGML_TYPE_F32, nullptr, q8, weight_type, ne0, ne0, ne0*n_cols, ne0*n_cols,
            GGML_PAD(ne0, MATRIX_ROW_PADDING), n_cols, 1, 1, ctx.stream());
    CUDA_CHECK(cudaGetLastError());
}

} // namespace localai_ext_adapter

#endif // LOCALAI_EXT_CUDA
