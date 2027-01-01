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
#include "mm-small-k.cuh"
#include "mma.cuh"
#include "mmq-few.cuh"
#include "mmvf.cuh"
#include "mmvq.cuh"
#include "unary.cuh"
#include "vecdotq.cuh"
// the kernels of the patch series that localai.gdn runs (0107, 0109, 0128)
#include "localai-gdn-mma.cuh"
#include "localai-gdn-ninfer.cuh"
#include "localai-int8-dense-cast.cuh" // 0376: the BF16 qkv rows of the int8 matmul (localai.gdn)
#include "localai-ssm-conv-policy.cuh"
// the kernels of the patch series that localai.gdp runs or stands for (0320, 0322, 0395)
#include "localai-gdn-heads.cuh"
#include "localai-qkv-conv-policy.cuh"

#include "../localai-ext/localai-ext.h"
#include "localai-device-props.cuh" // the rules of the automatic defaults (backend/cpp/llama-cpp/device_rules.h)

#include <cstddef>

// HIP: only a translation unit that defines LOCALAI_EXT_HIP_HEAD before it includes this file (localai-ext-head-screen.cu: the
// 2-bit sketch of the output head) sees the helpers below. The other ops of the extension are not built for HIP.
#if defined(LOCALAI_EXT_CUDA) || defined(LOCALAI_EXT_HIP_HEAD)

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

// Jetson Thor (11.0 with memory shared with the CPU): the device of the switches that measured faster there and not on
// GB10 (hc_gate_mma, hc_post, moe_few). The switches measured on both ask their rule in device_rules.h instead.
static inline bool is_thor(const int device) {
    const auto & info = ggml_cuda_info().devices[device];
    return info.cc == 1100 && info.type == GGML_BACKEND_DEVICE_TYPE_IGPU;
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

// ---- localai.hc.few: the matmul of a decode or verify step (1 to 16 columns), as ggml_cuda_mul_mat (mm.cu) picks it

enum class mm_path { other, mmvq, mmq_few, mmq };

// The kernel ggml_cuda_mul_mat runs for MUL_MAT(w, F32 [w->ne[0], n_cols]) with F32 out, for a plain weight (no scale, no
// precision hint, no hadamard hint): the same chain of questions in the same order. "other" for every path the adapter
// does not run (cuBLAS, the float kernels, the small-K kernel).
static inline mm_path mul_mat_path(const ggml_tensor * w, const int64_t n_cols, const int device) {
    if (!ggml_is_quantized(w->type) || w->ne[2] != 1 || w->ne[3] != 1 || w->extra != nullptr || w->nb[0] != ggml_type_size(w->type)) {
        return mm_path::other;
    }
    ggml_tensor src1, dst;
    fake_tensor(src1, GGML_TYPE_F32, w->ne[0], n_cols, nullptr);
    fake_tensor(dst,  GGML_TYPE_F32, w->ne[1], n_cols, nullptr);
    dst.op     = GGML_OP_MUL_MAT;
    dst.src[0] = const_cast<ggml_tensor *>(w);
    dst.src[1] = &src1;

    const int cc        = cc_of(device);
    const int warp_size = warp_size_of(device);
    if (!(GGML_CUDA_CC_IS_NVIDIA(cc) || GGML_CUDA_CC_IS_AMD(cc)) || ggml_cuda_op_mul_mat_use_fwht(&dst) ||
            ggml_cuda_should_use_mm_small_k(w, &src1, &dst)) {
        return mm_path::other;
    }
    const bool few = ggml_cuda_should_use_mmq_few(w, &src1, nullptr, &dst, cc);
    if (!few && ggml_cuda_should_use_mmvf(w, src1.type, dst.type, cc, warp_size, n_cols, false)) {
        return mm_path::other;
    }
    if (ggml_cuda_should_use_mmf(w->type, cc, warp_size, w->ne, w->nb, n_cols, false)) {
        return mm_path::other;
    }
    if (!few && ggml_cuda_should_use_mmvq(w->type, cc, n_cols)) {
        return mm_path::mmvq;
    }
    if (few) {
        return mm_path::mmq_few;
    }
    if (ggml_cuda_should_use_mmq(w->type, cc, n_cols, 0) &&
            ggml_cuda_mmq_get_prec_src1(w->type, ggml_prec_get_src(&dst, 1), cc) != GGML_PREC_Q4) {
        return mm_path::mmq;
    }
    return mm_path::other;
}

// bytes of the q8_1 image of an F32 [ne0, n_cols] activation for the matmul of path mmvq or mmq_few
static inline size_t mul_mat_image_bytes(const mm_path path, const ggml_type weight_type, const int64_t ne0, const int64_t n_cols) {
    GGML_UNUSED(weight_type);
    if (path == mm_path::mmvq) {
        return (size_t) n_cols*GGML_PAD(ne0, MATRIX_ROW_PADDING)/QK8_1*sizeof(block_q8_1);
    }
    GGML_ASSERT(path == mm_path::mmq_few && ne0 % QK_K == 0);
    return (size_t) (ne0/QK_K)*((n_cols + MMQ_FEW_NCOLS - 1)/MMQ_FEW_NCOLS)*MMQ_FEW_Q8_1_INT4*sizeof(int4);
}

// that image, written by the quantiser the matmul itself would run (quantize.cu)
static inline void mul_mat_image_quantize(ggml_backend_cuda_context & ctx, const mm_path path, const ggml_type weight_type,
        const float * x, void * q8, const int64_t ne0, const int64_t n_cols) {
    if (path == mm_path::mmvq) {
        quantize_row_q8_1_cuda(x, GGML_TYPE_F32, q8, ne0, ne0, ne0*n_cols, ne0*n_cols, GGML_PAD(ne0, MATRIX_ROW_PADDING), n_cols, 1, 1, ctx.stream());
    } else {
        GGML_ASSERT(path == mm_path::mmq_few && weight_type == GGML_TYPE_Q8_0);
        quantize_mmq_few_q8_1_cuda(x, GGML_TYPE_F32, q8, MMQ_Q8_1_DS_LAYOUT_D4, false, ne0, ne0, ne0*n_cols, ne0*n_cols, n_cols, 1, 1, ctx.stream());
    }
    CUDA_CHECK(cudaGetLastError());
}

// dst [w->ne[1], n_cols] = MUL_MAT(w, x) with the kernel of path, where q8 is the image of x: the upstream matmul entry
// point itself, told that its src1 is quantised already, so the result has the same bits. The mat-vec reads the image
// through the convert scratch of its src1 ([TAG_CONVERT_SCRATCH], the way a fused RMS_NORM -> MUL hands it its rows):
// src1 here is a MUL with a scratch that holds the image. Few-row MMQ reads it through the glue fields of the context
// (patches/0125), which a hook line in ggml_cuda_mul_mat_q_few honours for Q8_0 (hooks.sh, H11). x is the real F32 data:
// a path that does not take the image (a second stream) quantises it and gets the same values.
static inline void mul_mat_image_run(ggml_backend_cuda_context & ctx, const mm_path path, const ggml_tensor * w, const float * x,
        const void * q8, const int64_t ne10, const int64_t n_cols, float * dst) {
    ggml_tensor src1, out, scratch;
    fake_tensor(src1, GGML_TYPE_F32, ne10, n_cols, const_cast<float *>(x));
    fake_tensor(out,  GGML_TYPE_F32, w->ne[1], n_cols, dst);
    out.op     = GGML_OP_MUL_MAT;
    out.src[0] = const_cast<ggml_tensor *>(w);
    out.src[1] = &src1;
    if (path == mm_path::mmvq) {
        fake_tensor(scratch, GGML_TYPE_I8, 1, 1, const_cast<void *>(q8));
        scratch.op    = GGML_OP_NONE;
        scratch.extra = &src1;
        ggml_set_op_params_i32(&scratch, GGML_CUDA_CONVERT_PARAM_NROWS, (int32_t) n_cols);
        ggml_set_op_params_i32(&scratch, GGML_CUDA_CONVERT_PARAM_TYPE,  (int32_t) GGML_TYPE_Q8_1);
        src1.op    = GGML_OP_MUL;
        src1.extra = &scratch;
        ggml_cuda_mul_mat_vec_q(ctx, w, &src1, nullptr, &out);
    } else {
        GGML_ASSERT(path == mm_path::mmq_few && w->type == GGML_TYPE_Q8_0);
        const void *        keep_q8   = ctx.glue_q8;
        const ggml_tensor * keep_src1 = ctx.glue_src1;
        ctx.glue_q8   = q8;
        ctx.glue_src1 = &src1;
        ggml_cuda_mul_mat_q_few(ctx, w, &src1, nullptr, &out);
        ctx.glue_q8   = keep_q8;
        ctx.glue_src1 = keep_src1;
    }
    CUDA_CHECK(cudaGetLastError());
}

// dst = MUL_MAT(wa, x) and then MUL_MAT(wb, x), the rows of both for each column (column stride wa->ne[1] + wb->ne[1]),
// in one few-row MMQ launch on q8, the image mul_mat_image_quantize wrote (patch 0341). Each row has the bits of
// mul_mat_image_run of its own weight. Returns false, with nothing launched, when the pair does not fit.
static inline bool mul_mat_pair_run(ggml_backend_cuda_context & ctx, const ggml_tensor * wa, const ggml_tensor * wb, const float * x,
        const void * q8, const int64_t ne10, const int64_t n_cols, float * dst) {
    ggml_tensor src1, out;
    fake_tensor(src1, GGML_TYPE_F32, ne10, n_cols, const_cast<float *>(x));
    fake_tensor(out,  GGML_TYPE_F32, wa->ne[1] + wb->ne[1], n_cols, dst);
    if (!ggml_cuda_mul_mat_q_few_pair(ctx, wa, wb, &src1, (const int4 *) q8, &out)) {
        return false;
    }
    CUDA_CHECK(cudaGetLastError());
    return true;
}

// dst = MUL_MAT(w, x) for an F32 x of n_cols columns with the kernel ggml_cuda_mul_mat picks (path mmvq, mmq_few or mmq)
static inline void mul_mat_plain(ggml_backend_cuda_context & ctx, const ggml_tensor * w, const float * x,
        const int64_t ne10, const int64_t n_cols, float * dst) {
    ggml_tensor src1, out;
    fake_tensor(src1, GGML_TYPE_F32, ne10, n_cols, const_cast<float *>(x));
    fake_tensor(out,  GGML_TYPE_F32, w->ne[1], n_cols, dst);
    out.op     = GGML_OP_MUL_MAT;
    out.src[0] = const_cast<ggml_tensor *>(w);
    out.src[1] = &src1;
    switch (mul_mat_path(w, n_cols, ctx.device)) {
        case mm_path::mmvq:    ggml_cuda_mul_mat_vec_q(ctx, w, &src1, nullptr, &out); break;
        case mm_path::mmq_few: ggml_cuda_mul_mat_q_few(ctx, w, &src1, nullptr, &out); break;
        case mm_path::mmq:     ggml_cuda_mul_mat_q(ctx, w, &src1, nullptr, &out);     break;
        default: GGML_ABORT("localai ext: mul_mat_plain has no path for this weight");
    }
    CUDA_CHECK(cudaGetLastError());
}

} // namespace localai_ext_adapter

#endif // LOCALAI_EXT_CUDA || LOCALAI_EXT_HIP_HEAD
