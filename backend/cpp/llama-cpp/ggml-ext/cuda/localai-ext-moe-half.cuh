// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The MUL_MAT_ID mat-vec of 2 to 8 tokens (mul_mat_vec_q_moe of mmvq.cu) for matrices with short rows, with half a
// warp per row (LLAMA_LOCALAI_EXT_MOE_HALF, see core/localai-ext-moe-half.h). Included into mmvq.cu by a hook line
// after the upstream kernel, so it is built with the device functions of that file.
//
// The upstream kernel gives every row of a block one warp of 32 lanes: lane l takes the quant blocks l / (qi/vdr),
// l / (qi/vdr) + blocks_per_iter, ... of the row. A row of K values has K/qk quant blocks. When the row has no more
// quant blocks than half a warp can take in one pass (the down projection of an expert with K = 512 has 8 NVFP4
// blocks, which 16 lanes take), lanes 16 to 31 of each warp add only zeros. Here the two halves of a warp take
// different rows, with the lane mapping of the first half of the upstream warp: so a block of 4 rows has 2 rows per
// half, and the warp reads 4 rows in the time of 2.
//
// Exactness class: EXACT. Each output is the sum of the same products in the same order: the upstream lanes 16 to 31
// add 0.0f, and the XOR reduction over 32 lanes adds those zeros last in each step of its tree, which leaves each
// partial sum as it is (x + 0.0f == x, the sign of an exact zero sum aside); the reduction over 16 lanes is the same
// tree without them. The epilogue (scales, bias, gate, GLU) is the upstream one.

#pragma once

// localai_ext_cuda_moe_half_on (cuda/localai-ext-moe-half.cu) comes with localai-ext.h, which the hook H13 includes
// at the top of mmvq.cu.

// rows of a block (2 per half warp), tuned on Jetson Thor at 2 to 8 tokens: 4 was faster than 2 and 8
static constexpr int LOCALAI_EXT_MOE_HALF_ROWS = 4;

template <ggml_type type, int c_rows_per_block, bool has_fusion, ggml_type type_dst>
__launch_bounds__(get_mmvq_mmid_max_batch_for_device<type>()*ggml_cuda_get_physical_warp_size(), 1)
static __global__ void localai_ext_mul_mat_vec_q_moe_half(
        const void * vx_ptr, const void * vy_ptr, const int32_t * ids_ptr, const ggml_cuda_mm_fusion_args_device fusion,
        ggml_cuda_float_type_t<type_dst> * dst_ptr,
        const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t nrows_x,
        const uint32_t stride_row_x, const uint32_t stride_col_y, uint32_t stride_col_dst,
        const uint32_t stride_channel_x, const uint32_t stride_channel_y, const uint32_t stride_channel_dst,
        const uint32_t ncols_dst, const uint32_t ids_stride) {
    typedef ggml_cuda_float_type_t<type_dst> dst_t;

    const void    * GGML_CUDA_RESTRICT vx  = vx_ptr;
    const void    * GGML_CUDA_RESTRICT vy  = vy_ptr;
    const int32_t * GGML_CUDA_RESTRICT ids = ids_ptr;
    dst_t         * GGML_CUDA_RESTRICT dst = dst_ptr;

    constexpr int qk        = ggml_cuda_type_traits<type>::qk;
    constexpr int qi        = ggml_cuda_type_traits<type>::qi;
    constexpr int vdr       = get_vdr_mmvq(type);
    constexpr int warp_size = ggml_cuda_get_physical_warp_size();
    constexpr int half_size = warp_size/2;
    constexpr int nr        = c_rows_per_block/2; // rows of a half warp
    static_assert(c_rows_per_block % 2 == 0 && nr <= half_size, "unsupported rows per block");

    constexpr vec_dot_q_cuda_t vec_dot_q_cuda = get_vec_dot_q_cuda(type);

    const bool shared_expert = has_fusion && fusion.shared_up && blockIdx.y == gridDim.y - 1;
    if (shared_expert) {
        vx = fusion.shared_up;
        dst = (dst_t *) fusion.shared_dst;
        stride_col_dst = fusion.shared_stride_col_dst;
    }

    bool use_gate = false;
    const void  * vgate      = nullptr;
    const float * x_bias     = nullptr;
    const float * gate_bias  = nullptr;
    const float * x_scale    = nullptr;
    const float * gate_scale = nullptr;
    ggml_glu_op   active_glu = GGML_GLU_OP_SWIGLU;
    float         glu_limit  = 0.0f;

    if constexpr (has_fusion) {
        use_gate   = fusion.gate != nullptr;
        vgate      = shared_expert ? fusion.shared_gate : fusion.gate;
        x_bias     = (const float *) fusion.x_bias;
        gate_bias  = (const float *) fusion.gate_bias;
        active_glu = fusion.glu_op;
        glu_limit  = fusion.glu_limit;
        if constexpr (type == GGML_TYPE_NVFP4) {
            x_scale    = (const float *) fusion.x_scale;
            gate_scale = (const float *) fusion.gate_scale;
        }
    }

    const uint32_t token_idx        = threadIdx.y;
    const int      row0             = c_rows_per_block*blockIdx.x;
    const int      blocks_per_row_x = ncols_x / qk;
    const int      lane             = threadIdx.x % half_size;    // the lane of the upstream warp
    const int      rbase            = (threadIdx.x / half_size)*nr; // the first row of this half in the block

    const uint32_t channel_dst = shared_expert ? 0 : blockIdx.y;

    if (token_idx >= ncols_dst) {
        return;
    }

    ggml_cuda_pdl_sync();
    const int32_t id = shared_expert ? 0 : ids[channel_dst + token_idx * ids_stride];
    if (id < 0) {
        // a negative id skips the expert, its rows of the result are zero
        if (threadIdx.x < c_rows_per_block && uint32_t(row0 + threadIdx.x) < nrows_x) {
            dst[channel_dst*stride_channel_dst + token_idx*stride_col_dst + row0 + threadIdx.x] = ggml_cuda_cast<dst_t>(0.0f);
        }
        return;
    }
    const uint32_t channel_x = id;
    const uint32_t channel_y = fastmodulo(channel_dst, nchannels_y);

    const block_q8_1 * y = ((const block_q8_1 *) vy) + channel_y*stride_channel_y + token_idx*stride_col_y;
    const int kbx_offset  = channel_x*stride_channel_x + row0*stride_row_x;

    if (fusion.localai_pdl_stage & LOCALAI_EXPERT_PF_ROWS) { // the L2 prefetch of the expert rows (0120), over the whole block
        localai_expert_pf_mmvq<type>(fusion.localai_pdl_stage & LOCALAI_EXPERT_PF_ROWS, vx, use_gate ? vgate : nullptr, kbx_offset,
            blocks_per_row_x, stride_row_x, min(c_rows_per_block, int(nrows_x) - row0), threadIdx.x, warp_size);
    }

    // the rows of the block past the end of the matrix: read the last row (the result is not written)
    int row_off[nr];
#pragma unroll
    for (int i = 0; i < nr; ++i) {
        row_off[i] = min(rbase + i, int(nrows_x) - 1 - row0)*stride_row_x;
    }

    float tmp[nr]      = {0.0f};
    float tmp_gate[nr] = {0.0f};

    // one pass: the caller admits only rows with blocks_per_row_x * (qi/vdr) <= half_size
    const int kbx = lane / (qi/vdr);
    if (kbx < blocks_per_row_x) {
        const int kby = kbx * (qk/QK8_1);
        const int kqs = vdr * (lane % (qi/vdr));

#pragma unroll
        for (int i = 0; i < nr; ++i) {
            tmp[i] += vec_dot_q_cuda(vx, &y[kby], kbx_offset + row_off[i] + kbx, kqs);
            if constexpr (has_fusion) {
                if (use_gate) {
                    tmp_gate[i] += vec_dot_q_cuda(vgate, &y[kby], kbx_offset + row_off[i] + kbx, kqs);
                }
            }
        }
    }

    ggml_cuda_pdl_lc();

#pragma unroll
    for (int i = 0; i < nr; ++i) {
        tmp[i] = warp_reduce_sum<half_size>(tmp[i]);
        if constexpr (has_fusion) {
            if (use_gate) {
                tmp_gate[i] = warp_reduce_sum<half_size>(tmp_gate[i]);
            }
        }
    }

    // lane i of each half writes the row rbase + i
    const int row = row0 + rbase + lane;
    if (lane < nr && uint32_t(row) < nrows_x) {
        float result = tmp[lane];
        if constexpr (has_fusion) {
            const uint32_t bias_idx = channel_x*stride_channel_dst + row;

            if constexpr (type == GGML_TYPE_NVFP4) {
                if (x_scale) {
                    result *= x_scale[channel_x];
                }
            }
            if (x_bias) {
                result += x_bias[bias_idx];
            }
            if (use_gate) {
                float gate_value = tmp_gate[lane];
                if constexpr (type == GGML_TYPE_NVFP4) {
                    if (gate_scale) {
                        gate_value *= gate_scale[channel_x];
                    }
                }
                if (gate_bias) {
                    gate_value += gate_bias[bias_idx];
                }
                switch (active_glu) {
                    case GGML_GLU_OP_SWIGLU:
                        result *= ggml_cuda_op_silu_single(gate_value);
                        break;
                    case GGML_GLU_OP_GEGLU:
                        result *= ggml_cuda_op_gelu_single(gate_value);
                        break;
                    case GGML_GLU_OP_SWIGLU_OAI:
                        result = ggml_cuda_op_swiglu_oai_single(gate_value, result);
                        break;
                    case GGML_GLU_OP_SWIGLU_CLAMP:
                        result = ggml_cuda_op_swiglu_clamp_single(gate_value, result, glu_limit);
                        break;
                    default:
                        result = result * gate_value;
                        break;
                }
            }
        }
        dst[channel_dst*stride_channel_dst + token_idx*stride_col_dst + row] = ggml_cuda_cast<dst_t>(result);
    }

    if constexpr (!has_fusion) {
        GGML_UNUSED_VARS(use_gate, tmp_gate, vgate, x_bias, gate_bias, active_glu, glu_limit, x_scale, gate_scale);
    } else if constexpr (type != GGML_TYPE_NVFP4) {
        GGML_UNUSED_VARS(x_scale, gate_scale);
    }
}

// Launches the half-warp kernel in place of mul_mat_vec_q_moe and returns true, or returns false with nothing
// launched: the switch is off for the device, the rows are too long for half a warp, the warp is not 32 lanes wide,
// or the result type is not F32 or BF16.
#if !defined(GGML_USE_HIP) && !defined(GGML_USE_MUSA)
template <ggml_type type>
static bool localai_ext_mmvq_moe_half(
        const void * vx, const void * vy, const int32_t * ids, const ggml_cuda_mm_fusion_args_device & fusion, void * dst,
        const ggml_type type_dst, const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t nrows_x,
        const uint32_t stride_row_x, const uint32_t stride_col_y, const uint32_t stride_col_dst,
        const uint32_t stride_channel_x, const uint32_t stride_channel_y, const uint32_t stride_channel_dst,
        const uint32_t ncols_dst, const uint32_t ids_stride,
        const int warp_size, const int nchannels_dst, const bool has_fusion, cudaStream_t stream) {
    constexpr int qk  = ggml_cuda_type_traits<type>::qk;
    constexpr int qi  = ggml_cuda_type_traits<type>::qi;
    constexpr int vdr = get_vdr_mmvq(type);
    constexpr int R   = LOCALAI_EXT_MOE_HALF_ROWS;
    if (warp_size != 32 || int64_t(ncols_x / qk) * (qi / vdr) > warp_size / 2 || ncols_dst < 2 ||
            (type_dst != GGML_TYPE_F32 && type_dst != GGML_TYPE_BF16) || !localai_ext_cuda_moe_half_on(ggml_cuda_get_device())) {
        return false;
    }
    const dim3 block_nums((nrows_x + R - 1) / R, nchannels_dst + (fusion.shared_up != nullptr));
    const dim3 block_dims(warp_size, ncols_dst);
    const ggml_cuda_kernel_launch_params params(block_nums, block_dims, 0, stream);
    const auto go = [&](auto kernel, auto * dst_d) {
        ggml_cuda_kernel_launch(kernel, params, vx, vy, ids, fusion, dst_d, ncols_x, nchannels_y, nrows_x,
            stride_row_x, stride_col_y, stride_col_dst, stride_channel_x, stride_channel_y, stride_channel_dst, ncols_dst, ids_stride);
    };
    if (type_dst == GGML_TYPE_F32) {
        if (has_fusion) {
            go(localai_ext_mul_mat_vec_q_moe_half<type, R, true,  GGML_TYPE_F32>, (float *) dst);
        } else {
            go(localai_ext_mul_mat_vec_q_moe_half<type, R, false, GGML_TYPE_F32>, (float *) dst);
        }
    } else {
        if (has_fusion) {
            go(localai_ext_mul_mat_vec_q_moe_half<type, R, true,  GGML_TYPE_BF16>, (nv_bfloat16 *) dst);
        } else {
            go(localai_ext_mul_mat_vec_q_moe_half<type, R, false, GGML_TYPE_BF16>, (nv_bfloat16 *) dst);
        }
    }
    return true;
}
#else // HIP and MUSA: the upstream kernel
template <ggml_type type>
static bool localai_ext_mmvq_moe_half(
        const void * vx, const void * vy, const int32_t * ids, const ggml_cuda_mm_fusion_args_device & fusion, void * dst,
        const ggml_type type_dst, const uint32_t ncols_x, const uint3 nchannels_y, const uint32_t nrows_x,
        const uint32_t stride_row_x, const uint32_t stride_col_y, const uint32_t stride_col_dst,
        const uint32_t stride_channel_x, const uint32_t stride_channel_y, const uint32_t stride_channel_dst,
        const uint32_t ncols_dst, const uint32_t ids_stride,
        const int warp_size, const int nchannels_dst, const bool has_fusion, cudaStream_t stream) {
    GGML_UNUSED_VARS(vx, vy, ids, fusion, dst, type_dst, ncols_x, nchannels_y, nrows_x, stride_row_x, stride_col_y, stride_col_dst,
        stride_channel_x, stride_channel_y, stride_channel_dst, ncols_dst, ids_stride, warp_size, nchannels_dst, has_fusion, stream);
    return false;
}
#endif // !defined(GGML_USE_HIP) && !defined(GGML_USE_MUSA)
