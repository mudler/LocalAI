#!/bin/bash
# SPDX-License-Identifier: MIT
# Author: Ettore Di Giacinto <mudler@localai.io>
#
# check-hooks.sh [--tests] [TREE]: the check of the hooks of the LocalAI ggml extension, run by prepare.sh after apply-hooks.sh
# and by the landing gate. Exits non-zero, naming the file, when
#   1. a hook line is missing or twice in its file, or an upstream file has a "LocalAI ext:" line that is not in the table
#   2. the upstream symbols the extension relies on are gone or changed (the internal op table and its entry points, the
#      image of the MMQ matmul, the quantiser, the signature of the matmul entry)
#   3. a file of the extension includes an upstream header that is not its adapter
# so that a bump of the pin that breaks the extension fails here, loudly, and not in a compile error or in a wrong result.

# Plain POSIX-ish bash: prepare.sh runs on macOS too, whose /bin/bash is 3.2 (no associative arrays, no mapfile).
set -eu -o pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
EXT=$(cd "$HERE/.." && pwd)
TESTS=0
if [ "${1:-}" = "--tests" ]; then
    TESTS=1
    shift
fi
TREE=${1:-llama.cpp}

# shellcheck source=hooks.sh
. "$HERE/hooks.sh"

bad=0
fail() {
    echo "check-hooks: FAIL $*" >&2
    bad=1
}

# 1. the hook lines: each exactly once, next to its anchor (the line after it for "before", the line before it for "after"),
# and no other line with the marker in the files that carry hooks
HOOKED_FILES=''
hook() {
    local file=$1 where=$2 anchor=$3 text=$4
    local n ln neighbour
    n=$(grep -cxF -- "$text" "$TREE/$file" 2>/dev/null || true)
    if [ "$n" != 1 ]; then
        fail "$file: hook line found $n times, expected once: $text"
    else
        ln=$(grep -nxF -- "$text" "$TREE/$file" | cut -d: -f1)
        if [ "$where" = before ]; then
            neighbour=$(sed -n "$((ln + 1))p" "$TREE/$file")
        else
            neighbour=$(sed -n "$((ln - 1))p" "$TREE/$file")
        fi
        [ "$neighbour" = "$anchor" ] || fail "$file: the hook is not next to its anchor ($where): $anchor"
    fi
    HOOKED_FILES="$HOOKED_FILES
$file"
}
localai_ext_hooks
if [ "$TESTS" = 1 ]; then
    localai_ext_test_hooks
fi

for f in $(printf '%s\n' "$HOOKED_FILES" | sort -u | grep -v '^$'); do
    want=$(printf '%s\n' "$HOOKED_FILES" | grep -cxF -- "$f" || true)
    n=$(grep -c -F -- "// $LOCALAI_EXT_MARK" "$TREE/$f" 2>/dev/null || true)
    [ "$n" = "$want" ] || fail "$f: $want hook lines in the table, $n lines with the marker in the file"
done

# 2. the upstream symbols
need() { # file, fixed string
    grep -qF -- "$2" "$TREE/$1" 2>/dev/null || fail "$1: upstream no longer has: $2"
}
need ggml/src/ggml-cuda/internal-ops.cu 'bool ggml_cuda_internal_op_supported(const ggml_tensor * op) {'
need ggml/src/ggml-cuda/internal-ops.cu 'bool ggml_cuda_op_internal(ggml_backend_cuda_context & ctx, ggml_tensor * dst) {'
need ggml/src/ggml-cuda/internal-ops.cu 'bool (*supported)(const ggml_tensor * op);'
need ggml/src/ggml-cuda/internal-ops.cu 'void (*forward)(ggml_backend_cuda_context & ctx, ggml_tensor * dst);'
need ggml/src/ggml-cuda/internal-ops.cu 'static const ggml_cuda_internal_op ggml_cuda_internal_ops[] = {'
need ggml/src/ggml-cpu/ops.cpp 'static const struct {'
need ggml/src/ggml-cpu/ops.cpp '} ggml_internal_ops[] = {'
need ggml/src/ggml-cpu/ops.cpp 'typedef void (*ggml_internal_op_fun)(const ggml_compute_params * params, ggml_tensor * dst);'
need ggml/src/ggml-cpu/ops.cpp 'static ggml_internal_op_fun ggml_internal_op_find(const char * id) {'
need ggml/include/ggml.h '#define GGML_INTERNAL_OP_PARAMS 8'
need ggml/include/ggml.h 'GGML_API struct ggml_tensor * ggml_custom_4d('
need ggml/src/ggml-impl.h 'static inline const char * ggml_internal_op_id(const struct ggml_tensor * tensor) {'
need ggml/src/ggml-cuda/ggml-cuda.cu 'return ggml_cuda_internal_op_supported(op);'
need ggml/src/ggml-cuda/ggml-cuda.cu 'struct ggml_backend_cuda_device_context {'
# the matmul entry and the image of its input that a producer wrote (patches/0125), which the extension uses
need ggml/src/ggml-cuda/mm.cuh 'ggml_backend_cuda_context & ctx, const ggml_tensor * src0, const ggml_tensor * src1, const ggml_tensor * ids, ggml_tensor * dst,'
need ggml/src/ggml-cuda/mmq.cu 'const void * glue_q8 = (!ids && ctx.glue_q8 != nullptr && ctx.glue_src1 == src1) ? ctx.glue_q8 : nullptr;'
need ggml/src/ggml-cuda/common-context.cuh 'const void *        glue_q8   = nullptr;'
need ggml/src/ggml-cuda/common-context.cuh 'const ggml_tensor * glue_src1 = nullptr;'
need ggml/src/ggml-cuda/quantize.cuh 'void quantize_mmq_q8_1_cuda('
need ggml/src/ggml-cuda/quantize.cuh 'mmq_q8_1_ds_layout mmq_get_q8_1_ds_layout(const ggml_type type_x, const int cc);'
need ggml/src/ggml-cuda/dsv4-hc.cu 'wv = 1.0f / (1.0f + expf(-ggml_cuda_cast<float>(weights[i0*sw0 + ih*sw1 + it*sw2])));'
need ggml/src/ggml-cuda/unary.cuh 'return x / (1.0f + expf(-x));'
need ggml/src/ggml-cuda/scale.cu 'dst[i_dst] = ggml_cuda_cast<T>(scale * ggml_cuda_cast<float>(x[i_src]) + bias);'
# the int8 tensor-core tiles of the gate kernel (localai_ext_hc_gate_pre_mma): the layout of the A, B and C tiles and the
# loads it uses. The kernel relies on the lane being threadIdx.x and on one MMA of 16 x 8 x 32 that starts from zero.
need ggml/src/ggml-cuda/mma.cuh 'tile<16, 8, int> & D, const tile<16, 8, int> & A, const tile<8, 8, int> & B) {'
need ggml/src/ggml-cuda/mma.cuh 'asm("mma.sync.aligned.m16n8k32.row.col.s32.s8.s8.s32 {%0, %1, %2, %3}, {%4, %5, %6, %7}, {%8, %9}, {%0, %1, %2, %3};"'
need ggml/src/ggml-cuda/mma.cuh 'const int * xs = (const int *) xs0 + (threadIdx.x % t.I) * stride + (threadIdx.x / t.I) * (t.J / 2);'
need ggml/src/ggml-cuda/mma.cuh 't.x[l] = xs0[t.get_i(l)*stride + t.get_j(l)];'
need ggml/src/ggml-cuda/mma.cuh 'return ((l / 2) * 8) + (threadIdx.x / 4);'
need ggml/src/ggml-cuda/mma.cuh 'return ((threadIdx.x % 4) * 2) + (l % 2);'
need ggml/src/ggml-cuda/mma.cuh 'return (l * 4) + (threadIdx.x % 4);'
# the K loop and the reduction of mul_mat_vec_q_moe, which localai_ext_mul_mat_vec_q_moe_half repeats with half a warp per
# row (localai-ext-moe-half.cuh): when a pin bump changes them, the copy has to change with them
need ggml/src/ggml-cuda/mmvq.cu '            tmp[i] += vec_dot_q_cuda(vx, &y[kby], kbx_offset + i*stride_row_x + kbx, kqs);'
need ggml/src/ggml-cuda/mmvq.cu '        tmp[i] = i == 0 ? warp_reduce_sum<warp_size, true>(tmp[i]) : warp_reduce_sum<warp_size>(tmp[i]);'
need ggml/src/ggml-cuda/mmvq.cu '    for (int kbx = threadIdx.x / (qi/vdr); kbx < blocks_per_row_x; kbx += blocks_per_iter) {'
# localai.head.screen: its exact pass is the generic mat-vec of one row (the load check also compares the bits)
need ggml/src/ggml-cuda/mmvq.cu '    for (int kbx = tid / (qi/vdr); kbx < blocks_per_row_x; kbx += blocks_per_iter) {'
need ggml/src/ggml-cuda/mmvq.cu '                    tmp[j][i] += vec_dot_q_cuda('
need ggml/src/ggml-cuda/mmvq.cu '                    tmp[j][i] += tmp_shared[l][j][i][threadIdx.x];'
need ggml/src/ggml-cuda/mmvq.cu '                tmp[j][i] = i == 0 ? warp_reduce_sum<warp_size, true>(tmp[j][i]) : warp_reduce_sum<warp_size>(tmp[j][i]);'
need ggml/src/ggml-cuda/vecdotq.cuh '    return vec_dot_q8_0_q8_1_impl<float, VDR_Q8_0_Q8_1_MMVQ>(v, u, bq8_0->d, __low2half(bq8_1->ds));'
need ggml/src/ggml-cuda/cp-async.cuh 'static __device__ __forceinline__ void cp_async_cg_16(const unsigned int dst, const void * src) {' # the pipelined gate kernel
# the tile of mul_mat_q_process_tile and the driver of mul_mat_q, which localai_ext_moe_tiles repeats with persistent blocks
# over the tiles in use (localai-ext-moe-tiles.cuh), and the weight tile of ggml_cuda_mmq_load_tiles_nvfp4_nvfp4, which its
# asynchronous copies write: when a pin bump changes them, the copy has to change with them
need ggml/src/ggml-cuda/mmq.cuh '    int * tile_y = data_mul_mat_q + J;'
need ggml/src/ggml-cuda/mmq.cuh '    float sum[J*I / (nwarps*warp_size)] = {0.0f};'
need ggml/src/ggml-cuda/mmq.cuh '        load_tiles(x, x_gate, tile_x, offset_x + kb0, tile_x_i_max, stride_row_x);'
need ggml/src/ggml-cuda/mmq.cuh '            const int * by0 = y + ncols_y * (kb0 * qk / ne_block) * sz;'
need ggml/src/ggml-cuda/mmq.cuh '            const int * by0 = y + ncols_y * ((kb0 * qk / ne_block) * sz + sz);'
need ggml/src/ggml-cuda/mmq.cuh '        vec_dot(tile_x, tile_y, sum, 0);'
need ggml/src/ggml-cuda/mmq.cuh '        vec_dot(tile_x, tile_y, sum, MMQ_TILE_NE_K);'
need ggml/src/ggml-cuda/mmq.cuh '                sum, ids_dst, (float *) dst + offset_dst, y_scale, stride_col_dst, tile_x_i_max, tile_y_j_sup,'
need ggml/src/ggml-cuda/mmq.cuh '        const int offset_x = fastdiv(wt, sample_ratio)*stride_sample_x + fastdiv(zt, channel_ratio)*stride_channel_x + it*I_dst*stride_row_x;'
need ggml/src/ggml-cuda/mmq.cuh '                ids_dst_shared[j] = direct_pack ? j : ids_dst[col_low + j];'
need ggml/src/ggml-cuda/mmq.cuh '        const float * x_scale_tile    = x_scale    && ids_dst ? x_scale    + zt : x_scale;'
need ggml/src/ggml-cuda/mmq.cuh '    extern __shared__ int ids_dst_shared[]; // Stored at beginning of shared memory.'
need ggml/src/ggml-cuda/mmq-load-tiles.cuh '            x_u32[i*sram_stride + 8*kbx + 2 * sub + 0] = src_qs[2 * sub + 0];'
need ggml/src/ggml-cuda/mmq-load-tiles.cuh '        x_u32_scale[i*sram_stride] = get_int_b4(bxi->d, 0);'
need ggml/src/ggml-cuda/mmq-load-tiles.cuh '    uint32_t * x_u32_scale = x_u32 + 64 + kbx;'
need ggml/src/ggml-cuda/mmq-load-tiles.cuh '        return (const block_t *) x_src + kbx0 + ((i / (2*R))*R + i % R)*stride;'
need ggml/src/ggml-cuda/mmq-config.cuh '    return nbs_ids + nbs_x + y_buffers*GGML_PAD(nbs_y, config.nthreads*sizeof(int));'
need ggml/src/ggml-cuda/mmq.cu '    const int ntj = ggml_cuda_mm_ids_n_tiles(ne02, ne_get_rows, J_best);'
need ggml/src/ggml-cuda/mmid.cuh '    return std::min(ne_get_rows, (ne_get_rows + tile_width - 1) / tile_width + n_experts);'
need ggml/src/ggml-cuda/common.cuh '#define AMPERE_MMA_AVAILABLE'
need ggml/src/ggml-cuda/common-arch.cuh 'constexpr int ggml_cuda_highest_compiled_arch(const int arch) {'
need ggml/src/ggml-cuda/ggml-cuda.cu 'case GGML_OP_CUSTOM:'
need ggml/src/ggml-cuda/ggml-cuda.cu 'struct ggml_backend_cuda_buffer_type_context {'
need ggml/src/ggml-cuda/ggml-cuda.cu 'static bool ggml_backend_buft_is_cuda(ggml_backend_buffer_type_t buft) {'
need ggml/src/ggml-cuda/ggml-cuda.cu 'static void * ggml_backend_cuda_reg_get_proc_address(ggml_backend_reg_t reg, const char * name) {'
# the arithmetic of build_hc_mix, which the node reproduces (hc.pre in README.md): when a pin bump changes one of these lines
# the hook still applies and the node would compute the old arithmetic, so the bump has to look at them first
need src/models/qwen4exp.cpp 'ggml_tensor * xn = ggml_rms_norm(ctx0, x, hparams.f_norm_rms_eps);'
need src/models/qwen4exp.cpp 'xn = ggml_mul(ctx0, xn, w_norm);'
need src/models/qwen4exp.cpp 'lo_inject = ggml_scale(ctx0, lo_inject, 1.0f / (float) hc);'
need src/models/qwen4exp.cpp 'lo = ggml_scale(ctx0, build_lora_mm(w_down, xn), 1.0f / (float) hc);'
need src/models/qwen4exp.cpp 'lo = ggml_silu(ctx0, lo);'
need src/models/qwen4exp.cpp 'ggml_tensor * gate = qwen4exp_to_type(ctx0, build_lora_mm(w_up, lo), x->type);'
need src/models/qwen4exp.cpp 'ggml_reshape_3d(ctx0, gate, n_embd, hc, nt), 1.0f / (float) hc);'
need src/models/qwen4exp.cpp 'ggml_tensor * gated = ggml_mul(ctx0, xn, ggml_sigmoid(ctx0, gate));'
need src/models/qwen4exp.cpp 'mixed = ggml_scale(ctx0, mixed, 1.0f / (float) hc);'
need src/models/qwen4exp.cpp 'inject = ggml_scale(ctx0, build_lora_mm(w_inject, xn), 1.0f / (float) hc);'
need src/models/qwen4exp.cpp 'if (cparams.fused_dsv4_hc_pre && il >= 0) {'
# the arithmetic of build_hc_combine (localai.hc.post) and of the streams of nemochonk (localai.sm.read, localai.sm.write)
need src/models/qwen4exp.cpp 'ggml_tensor * w = ggml_sigmoid(ctx0, inject);'
need src/models/qwen4exp.cpp 'w = ggml_scale(ctx0, w, 2.0f);'
need src/models/qwen4exp.cpp 'cur = ggml_dsv4_hc_post(ctx0, block_out, residual, w, nullptr);'
need src/models/qwen4exp.cpp 'if (cparams.fused_dsv4_hc_post && il >= 0) {'
need src/models/nemochonk.cpp 'auto * streams = ggml_repeat_4d(ctx0, ggml_reshape_2d(ctx0, x, 1, n_embd*n_tokens), n_stream, n_embd*n_tokens, 1, 1);'
need src/models/nemochonk.cpp 'return build_norm(ggml_reshape_2d(ctx0, sum, n_embd, n_tokens), norm, nullptr, LLM_NORM_RMS, il);'
need src/models/nemochonk.cpp 'auto * u = ggml_reshape_2d(ctx0, update, 1, n_embd*n_tokens);'
need src/models/nemochonk.cpp 'streams = ggml_add(ctx0, build_lora_mm(mix, streams), build_lora_mm(w, u));'
need src/models/nemochonk.cpp 'return read(model.hc_head_read, model.output_norm, -1);'
# the graph of build_layer_attn_linear that localai.gdn stands for, and the kernels whose expressions it repeats (0109, 0128)
# the arithmetic of build_gdp that localai.gdp reproduces (its builder repeats the gates, its hook lines the tail)
need src/models/nemochonk.cpp 'auto * mixed = ggml_silu(ctx0, ggml_ssm_conv(ctx0, conv, l.ssm_conv1d));'
need src/models/nemochonk.cpp 'auto * q     = build_gdn_l2_norm(ctx0, part(0,   d, 1), 1e-6f);'
need src/models/nemochonk.cpp 'auto * k     = build_gdn_l2_norm(ctx0, part(h*d, d, r), 1e-6f);'
need src/models/nemochonk.cpp 'auto * value = part(h*d*(1 + r), v, r);'
need src/models/nemochonk.cpp 'auto * beta = ggml_sigmoid(ctx0, build_lora_mm(l.ssm_beta, x));'
need src/models/nemochonk.cpp 'auto * g = ggml_softplus(ctx0, ggml_add(ctx0, build_lora_mm(l.ssm_alpha, x), l.ssm_dt_b));'
need src/models/nemochonk.cpp 'g = ggml_mul(ctx0, g, l.ssm_a);'
need src/models/nemochonk.cpp 'g = ggml_clamp(ctx0, g, hparams.ssm_decay_min, 0.0f);'
need src/models/nemochonk.cpp 'q = ggml_pad_ext(ctx0, q, 0, 0, 0, 0, r - 1, 0, 0, 0);'
need src/models/nemochonk.cpp 'g = ggml_pad(ctx0, ggml_reshape_3d(ctx0, g, h, 1, n_tokens), 0, r - 1, 0, 0);'
need src/models/nemochonk.cpp 'value = ggml_pad(ctx0, value, d - v, 0, 0, 0);'
need src/models/nemochonk.cpp 'out = ggml_view_3d(ctx0, out, v, h, n_tokens, out->nb[1], r*out->nb[2], (r - 1)*out->nb[2]);'
need src/models/nemochonk.cpp 'out = ggml_mul(ctx0, out, ggml_silu(ctx0, build_lora_mm(l.wg, x)));'
need src/models/nemochonk.cpp 'out = ggml_rms_norm(ctx0, ggml_reshape_3d(ctx0, out, v, h, n_tokens), hparams.f_norm_rms_eps);'
need src/models/nemochonk.cpp 'out = ggml_mul(ctx0, ggml_reshape_2d(ctx0, out, v*h, n_tokens), l.ssm_norm);'
need src/models/nemochonk.cpp 'return build_lora_mm(l.wo, out);'
need src/models/qwen4exp.cpp 'ggml_tensor * conv_output_proper = ggml_ssm_conv(ctx0, conv_input, conv_kernel);'
need src/models/qwen4exp.cpp 'ggml_tensor * conv_output_silu = ggml_silu(ctx0, conv_output_proper);'
need src/models/qwen4exp.cpp 'q_conv = build_gdn_l2_norm(ctx0, q_conv, eps_norm);'
need src/models/qwen4exp.cpp 'output = build_recurrent_attn(inp, ssm_states_all, q_conv, k_conv, v_conv, gate, beta, state, il);'
need src/models/qwen4exp.cpp 'ggml_tensor * attn_out_norm = build_norm_gated(output, model.layers[il].ssm_norm, z_2d, il);'
need src/models/qwen4exp.cpp 'cur = build_lora_mm(model.layers[il].ssm_out, final_output);'
need src/models/models.h 'return ggml_scale(ctx, ggml_rms_norm(ctx, x, eps/n), 1.0f/sqrtf(n));'
# localai.gdn in a context with rollback by replay: the layout of its conv history, the ubatch that stays pending, the
# window after the kept tokens, and the memory context members the builder and its reuse guard read
need src/llama-cparams.h 'bool     rs_replay;'
need src/models/delta-net-base.cpp 'const int64_t n_hist       = n_conv + cparams.n_rs_seq + 1;'
need src/models/delta-net-base.cpp 'return n_seq_tokens >= 2 && n_seq_tokens <= (int64_t) cparams.n_rs_seq + 1;'
need src/llama-graph.cpp 'cols[s*n_conv + c] = n_rep + c;'
need src/llama-memory-recurrent.h 'class llama_memory_recurrent_context : public llama_memory_context_i {'
need src/llama-memory-recurrent.h 'uint32_t get_rs_rep(int i) const;'
need src/llama-memory-hybrid.h 'class llama_memory_hybrid_context : public llama_memory_context_i {'
need src/llama-memory-hybrid.h 'const llama_memory_recurrent_context * get_recr() const;'
need src/llama-graph.h 'llm_graph_input_i * add_input(llm_graph_input_ptr input);'
need src/models/delta-net-base.cpp 'kv_head * hparams.n_embd_s() * ggml_element_size(ssm_states_all))));'
need src/llama-graph.cpp 'const size_t cell_offs = mctx_cur->get_head()*row_size + offs;'
need ggml/src/ggml-cuda/localai-ssm-conv-prefill.cuh 'out[i*channels] = ggml_cuda_op_silu_single(sum);'
need ggml/src/ggml-cuda/localai-ssm-conv-prefill.cuh 'return tokens >= 512 && tokens <= 16384 && seqs >= 1 && seqs <= 4 && x->ne[0] == channels && x->ne[3] == 1 &&'
need ggml/src/ggml-cuda/localai-ssm-conv-prefill.cuh '(x->nb[1] == channels*sizeof(float) || x->nb[1] == 12288*sizeof(float)) &&'
need ggml/src/ggml-cuda/localai-ssm-conv-prefill.cuh '(seqs == 1 || x->nb[2] == x->nb[1]*tokens) && store->nb[1] == 3*channels*sizeof(float) &&'
need ggml/src/ggml-cuda/localai-gdn-ninfer.cuh 'bool          x_bf16;     // LocalAI 0376: x holds BF16 values (else F32)'
need ggml/src/ggml-cuda/localai-int8-dense-cast.cuh 'bool localai_int8_dense_takes_on(int device, const ggml_tensor * src0, int64_t T);'
need ggml/src/ggml-cuda/norm.cu 'tmp += xs[k].x*xs[k].x + xs[k].y*xs[k].y + xs[k].z*xs[k].z + xs[k].w*xs[k].w;'
need ggml/src/ggml-cuda/norm.cu 'const float scale = rsqrtf(tmp / ncols + eps);'
# the members of the graph context that the builder reads
need src/llama-graph.h 'const llama_hadamard * hdmd;'
need src/llama-graph.h 'const llama_adapter_loras    * loras;'
need src/llama-graph.h 'const llama_prec_policy & prec_policy;'
need src/llama-graph.h 'ggml_tensor * get_weight_scale(const ggml_tensor * w) const;'
need src/llama-graph.h 'ggml_tensor * get_input_scale(const ggml_tensor * w) const;'
need src/llama-cparams.h 'bool fused_dsv4_hc_pre;'
need src/llama-cparams.h 'bool fused_dsv4_hc_post;'
# the arithmetic that localai.moe.sum and localai.ffn.post repeat: the weighted sum of build_moe_ffn, the shared-expert
# tail of qwen4exp (the shexp_tail family of patch 0139)
need src/llama-graph.cpp 'experts = ggml_mul(ctx0, experts, weights);'
need src/llama-graph.cpp 'moe_out = ggml_add(ctx0, moe_out, cur_experts[i]);'
need ggml/src/ggml-cuda/moe-weighted-reduction.cu 'float          sum         = (ggml_cuda_cast<float>(experts[first_row * n_embd + col]) * first_scale) * weights[first_row];'
need ggml/src/ggml-cuda/moe-weighted-reduction.cu 'sum += (ggml_cuda_cast<float>(experts[row * n_embd + col]) * scale) * weights[row];'
need src/models/qwen4exp.cpp 'shared_gate = ggml_sigmoid(ctx0, shared_gate);'
need src/models/qwen4exp.cpp 'ffn_shexp = ggml_mul(ctx0, ffn_shexp, shared_gate);'
need src/models/qwen4exp.cpp 'cur = build_add_act(moe_out, ffn_shexp);'
need ggml/src/ggml-cuda/localai-pf-fam-shexp_tail.cu 'r.x = __fadd_rn(a.x, __fmul_rn(b.x, s));'
need src/llama-graph.h 'const llama_adapter_cvec     * cvec;'
need src/llama-adapter.h 'ggml_tensor * tensor_for(int il) const;'
need ggml/include/ggml.h 'GGML_API ggml_fp16_t ggml_fp32_to_fp16(float);'
need src/llama-model.h 'ggml_backend_dev_t dev_layer(int il) const;'

# localai.moe.fp4: the nodes of build_moe_ffn that the node stands for, and the members its hook line reads
need src/llama-graph.cpp 'cur = ggml_reshape_3d(ctx0, cur, n_embd, 1, n_tokens);'
need src/llama-graph.cpp 'up = build_lora_mm_id(up_exps, cur, ids, mm_ids, cached, il); // [n_ff, n_expert_used, n_tokens]'
need src/llama-graph.cpp 'cur = build_lora_mm_id(gate_exps, cur, ids, mm_ids, cached, il); // [n_ff, n_expert_used, n_tokens]'
need src/llama-graph.cpp 'cur = ggml_swiglu_split(ctx0, cur, up);'
need src/llama-graph.cpp 'ggml_tensor * experts = build_lora_mm_id(down_exps, cur, ids, mm_ids, cached, il); // [n_embd, n_expert_used, n_tokens]'
need src/llama-graph.cpp 'experts = ggml_mul(ctx0, experts, weights);'
need src/llama-graph.cpp 'cb(moe_out, "ffn_moe_out", il);'
need src/llama-graph.cpp 'ggml_mul_mat_id_ext(ctx0, w, cur_mm, ids, w_s, x_s) :'
need src/llama-graph.cpp '    ggml_tensor * w_s = get_weight_scale(w);'
need src/llama-graph.cpp '    ggml_tensor * x_s = get_input_scale(w);'
# the input scale of MUL_MAT_ID (src[4]) is read by no CUDA matmul: localai.moe.fp4 does not read it either
for f in mmq.cu mmid.cu mm.cu quantize.cu; do
    if grep -qF -- 'src[4]' "$TREE/ggml/src/ggml-cuda/$f" 2>/dev/null; then
        fail "ggml/src/ggml-cuda/$f: reads src[4] now: the input scale of MUL_MAT_ID may be in use, localai.moe.fp4 must follow"
    fi
done
need src/llama-graph.cpp '    ggml_tensor * cur_mm = build_hadamard_input(w, cur);'
need src/llama-arch.h 'bool llm_arch_mmid_down_bf16(const llm_arch & arch);'
need src/llama-hparams.h 'std::array<float, LLAMA_MAX_LAYERS> swiglu_clamp_exp;'
need src/llama-hparams.h 'uint32_t n_expert_used(uint32_t il = 0) const;'
need src/llama-model.h '    bool no_alloc() const;'
need src/llama-model.h 'std::unordered_map<const ggml_tensor *, ggml_prec> prec_src1;'
# the MXFP4 form (localai_ext_moe_mxfp4_new): the squared ReLU of build_moe_ffn with the soft cap of build_relu_clamp,
# the MXFP4 block of ggml (17 bytes: E8M0 scale, then the codes, value j and j + 16 in one byte), and the layers it counts
need src/llama-graph.cpp 'cur = build_relu_clamp(ctx0, cur, hparams.relu_clamp);'
need src/llama-graph.cpp '        x = ggml_scale(ctx, ggml_tanh(ctx, ggml_scale(ctx, x, 1.0f/limit)), limit);'
need src/llama-hparams.h '    float    relu_clamp = 0.0f;'
need src/llama-model.h '    std::vector<llama_layer> layers;'
need ggml/src/ggml-common.h '    uint8_t e; // E8M0'
need ggml/src/ggml-quants.c '            y[i*qk + j + qk/2] = x1*d;'
# the quantiser of the upstream NVFP4 matmul, which the node repeats (ext_moe_quantize_group, ext_moe_quantize_column)
need ggml/src/ggml-cuda/quantize.cu 'warp_amax[0] = amax / (6.0f * 448.0f);'
need ggml/src/ggml-cuda/quantize.cu 'static constexpr int test_offsets[5] = { 0, -1, 1, -2, 2 };'
need ggml/src/ggml-cuda/quantize.cu 'const int first_fp8_code = (int) ggml_cuda_fp32_to_ue4m3(amax_sub / 6.0f);'
need ggml/src/ggml-cuda/quantize.cu 'valid[i]          = i == 0 || (test_code >= 0 && test_code <= 0x7e);'
need ggml/src/ggml-cuda/quantize.cu 'test_inv_scale[i] = test_scale[i] > 0.0f ? 0.5f / test_scale[i] : 0.0f;'
need ggml/src/ggml-cuda/quantize.cu 'const float scale_dequant = 2.0f * scale[c];'
need ggml/src/ggml-cuda/common-float.cuh 'static __device__ __forceinline__ uint8_t ggml_cuda_fp32_to_ue4m3(float x) {'
need ggml/src/ggml-cuda/common-float.cuh 'static __device__ __forceinline__ float ggml_cuda_ue4m3_to_fp32(uint8_t x) {'
need ggml/src/ggml-cuda/common.cuh '#    define BLACKWELL_MMA_AVAILABLE'
# the driver API of the tensor maps is linked unless GGML_CUDA_NO_VMM is set (the node is compiled out then)
need ggml/src/ggml-cuda/CMakeLists.txt 'target_link_libraries(ggml-cuda PRIVATE CUDA::cuda_driver)'
need ggml/src/ggml-cuda/CMakeLists.txt 'add_compile_definitions(GGML_CUDA_NO_VMM)'

# localai.moe.down: the graph of the squared ReLU it stands for, the members of the expert lambda its hook line reads, the
# kernels whose expressions it repeats (the activation, quantize_mmq_q8_1, quantize_mmq_mxfp4) and the MMQ calls it relies on
need src/llama-graph.cpp 'x = ggml_scale(ctx, ggml_tanh(ctx, ggml_scale(ctx, x, 1.0f/limit)), limit);'
need src/llama-graph.cpp 'return ggml_relu(ctx, x);'
need src/llama-graph.cpp 'cur = ggml_sqr(ctx0, cur);'
need src/llama-graph.cpp 'const bool has_gate = gate_exps || gate_up_exps;'
need src/llama-graph.cpp 'const bool use_amax = llm_arch_mmid_down_bf16(arch) && prec_policy.get_src1(down_exps) != GGML_PREC_BF16;'
need src/llama-graph.cpp 'auto build_experts = [&](ggml_tensor * cur, ggml_tensor * ids, ggml_tensor * mm_ids, bool cached) {'
need ggml/src/ggml-cuda/unary.cu 'return tanhf(x);'
need ggml/src/ggml-cuda/unary.cu 'return fmaxf(x, 0);'
need ggml/src/ggml-cuda/unary.cu 'return x * x;'
need ggml/src/ggml-cuda/softcap.cu 'const float v = tanhf(scale * x[i]) * softcap;'
need ggml/src/ggml-cuda/quantize.cu 'const float4 xi = i0 < ne00 ? quantize_load4(x, (base_idx + i00)/4) : make_float4(0.0f, 0.0f, 0.0f, 0.0f);'
need ggml/src/ggml-cuda/quantize.cu 'const float d_inv = 127.0f / amax;'
need ggml/src/ggml-cuda/quantize.cu 'ib = ib0 + k_block*ne1 + blockIdx.x;'
need ggml/src/ggml-cuda/quantize.cu 'y[ib].ds4[iqs/32] = make_half2(d, sum);'
need ggml/src/ggml-cuda/quantize.cu 'const float xi = (i0 < ne00) ? ggml_cuda_cast<float>(x[base_pos + i0]) : 0.0f;'
need ggml/src/ggml-cuda/quantize.cu 'const float inv_s = (amax == 0.0f) ? 0.0f : __frcp_rn(ggml_cuda_e8m0_to_fp32(e));'
need ggml/src/ggml-cuda/quantize.cu '__nv_fp4x4_e2m1 fp4_packed(make_float4(val0, val1, val2, val3));'
need ggml/src/ggml-cuda/quantize.cu 'yb->d4[quad_idx_in_block] = (scales[1] << 8) | scales[0];'
need ggml/src/ggml-cuda/quantize.cu 'const int e_int = __float2int_rn(e);'
need ggml/src/ggml-cuda/quantize.cu 'biased = min(biased, 254);'
need ggml/src/ggml-cuda/mmq.cu 'quantize_mmq_q8_1_cuda(src1->data, src1->type, ids_src1.get(), src1_q8_1.get(), src0->type, ne10, s11, s12, s13,'
need ggml/src/ggml-cuda/mmq.cu 'quantize_mmq_fp4_cuda(src1->data, src1->type, ids_src1.get(), src1_q8_1.get(), src1_scale.ptr, src0->type, use_aligned_float8, ne10, s11, s12, s13,'
need ggml/src/ggml-cuda/mm.cu 'ggml_cuda_mul_mat_q(ctx, src0, src1, ids, dst, scale_fold ? &fusion : nullptr);'
need ggml/src/ggml-cuda/mm.cu 'const bool use_mmq_few = ggml_cuda_should_use_mmq_few(src0, src1, ids, dst, cc);'
need ggml/src/ggml-cuda/mm.cu 'if (ggml_cuda_should_use_mmq(src0->type, cc, ne12, /*n_experts=*/ne02)) {'

# 3. the extension includes upstream through its adapter only
for f in "$EXT"/cuda/*.cu "$EXT"/cuda/*.cuh "$EXT"/builder/*.cpp "$EXT"/builder/*.h "$EXT"/cpu/*.cpp "$EXT"/core/*.h "$EXT"/include/*.h; do
    [ -f "$f" ] || continue
    while IFS= read -r line; do
        inc=${line#*\"}
        inc=${inc%%\"*}
        case "$inc" in
            localai-ext-*|../localai-ext/*|../../ggml/src/localai-ext/*|models.h|llama-impl.h|ggml.h) ;;
            # the memory contexts, for localai.gdn in a replay context only: the members it reads are pinned in part 2
            llama-memory-recurrent.h|llama-memory-hybrid.h) case "$(basename "$f")" in localai-ext-gdn.cpp|localai-ext-gdp.cpp) ;; *) false;; esac || fail "$(basename "$f"): includes an upstream header other than the adapter: $inc" ;;
            *) fail "$(basename "$f"): includes an upstream header other than the adapter: $inc" ;;
        esac
    done < <(grep -E '^[[:space:]]*#[[:space:]]*include[[:space:]]*"' "$f")
done

if [ "$bad" = 0 ]; then
    echo "check-hooks: OK"
fi
exit $bad
