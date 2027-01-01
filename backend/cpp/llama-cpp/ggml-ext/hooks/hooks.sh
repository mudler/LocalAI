#!/bin/bash
# SPDX-License-Identifier: MIT
# Author: Ettore Di Giacinto <mudler@localai.io>
#
# The hook lines of the LocalAI ggml extension in the upstream files, in one table. Sourced by apply-hooks.sh and by
# check-hooks.sh, so that the insertion and the check can not disagree.
#
# A hook is one line that ends in "// LocalAI ext:" (or a "LocalAI ext" comment where a comment has to stand alone; a few
# words may follow the marker where two hook lines of one file would otherwise have the same text: each must be unique), put
# next to an anchor: an upstream line that must exist exactly once, matched as a whole line. When a pin bump moves or
# renames an anchor the insertion fails and says which one.
#
# hook <file> <before|after> <anchor line> <hook line>

LOCALAI_EXT_MARK='LocalAI ext:'

localai_ext_hooks() {
    # H1: the table of internal ops of the CUDA backend
    hook ggml/src/ggml-cuda/internal-ops.cu after \
        '#include "top-k-mask.cuh"' \
        '#include "../localai-ext/localai-ext.h" // LocalAI ext:'
    hook ggml/src/ggml-cuda/internal-ops.cu after \
        '    { "ggml_internal_top_k_rows",   ggml_cuda_internal_top_k_rows_supported,   ggml_cuda_op_top_k_rows         },' \
        '    LOCALAI_EXT_CUDA_OP_ENTRIES // LocalAI ext:'

    # H2: the table of internal ops of the CPU backend
    hook ggml/src/ggml-cpu/ops.cpp before \
        'typedef void (*ggml_internal_op_fun)(const ggml_compute_params * params, ggml_tensor * dst);' \
        '#include "../localai-ext/localai-ext-cpu.inc" // LocalAI ext:'
    hook ggml/src/ggml-cpu/ops.cpp after \
        '    { "ggml_internal_top_k_rows", ggml_compute_forward_top_k_rows     },' \
        '    LOCALAI_EXT_CPU_OP_ENTRIES // LocalAI ext:'

    # H3: the model builder (one call per op, in build_hc_mix of qwen4exp)
    hook src/models/qwen4exp.cpp after \
        '#include "llama-memory-recurrent.h"' \
        '#include "localai-ext-builder.h" // LocalAI ext:'
    hook src/models/qwen4exp.cpp before \
        '    qwen4exp_compute_type ct(ctx0, x->type);' \
        '    { ggml_tensor * ext_mixed = nullptr; ggml_tensor * ext_inject = nullptr; if (localai_ext_build_hc_pre(*this, x, w_norm, w_down, w_up, w_inject, w_down_inject, hparams.f_norm_rms_eps, il, &ext_mixed, &ext_inject)) { return { ext_mixed, ext_inject }; } } x = localai_ext_rows_f32(*this, x); // LocalAI ext: the compute type below takes F32 or BF16 streams'

    # H4: 16-bit rows (LLAMA_LOCALAI_EXT_ROWS16). qwen4exp: the stream update of build_hc_combine as a node that writes the
    # rows, and a cast in front of every upstream reader of the residual. nemochonk: the read and the write of the streams.
    # H12: localai.gdn, the prompt chain of a gated delta net layer of qwen4exp from the raw qkv rows to the core output
    # (localai-ext-gdn.cpp); the tail of the layer (the gated norm and the output projection) is the upstream tail
    hook src/models/qwen4exp.cpp after \
        '    ggml_tensor * ssm_states_all  = mctx_cur ? mctx_cur->get_s_l(il) : nullptr;' \
        '    if (ggml_tensor * ext_attn = localai_ext_build_gdn(*this, inp, conv_states_all, ssm_states_all, qkv_mixed, model.layers[il].ssm_conv1d, gate, beta, num_k_heads, num_v_heads, head_v_dim, hparams.f_norm_rms_eps, il)) { ggml_tensor * ext_z = ggml_view_4d(ctx0, z, head_v_dim, num_v_heads, n_seq_tokens, n_seqs, ggml_row_size(z->type, head_v_dim), z->nb[1], z->nb[1] * n_seq_tokens, 0); ggml_tensor * ext_out = ggml_reshape_2d(ctx0, build_norm_gated(ext_attn, model.layers[il].ssm_norm, ext_z, il), head_v_dim * num_v_heads, n_seq_tokens * n_seqs); cb(ext_out, "final_output", il); cur = build_lora_mm(model.layers[il].ssm_out, ext_out); cb(cur, "linear_attn_out", il); return cur; } // LocalAI ext:'
    hook src/models/qwen4exp.cpp after \
        '    // the converter folded each gamma to (1 + w)' \
        '    x = localai_ext_rows_f32(*this, x); // LocalAI ext:'
    hook src/models/qwen4exp.cpp before \
        '    block_out = qwen4exp_to_type(ctx0, block_out, residual->type);' \
        '    { ggml_tensor * ext_out = nullptr; if (localai_ext_build_hc_post(*this, residual, block_out, inject, il, &ext_out)) { cb(ext_out, "hc_combine", il); return ext_out; } residual = localai_ext_rows_f32(*this, residual); } // LocalAI ext:'
    hook src/models/qwen4exp.cpp before \
        '            res->t_layer_inp[il] = hc_stream_mean(ctx0, res_hc);' \
        '            res_hc = localai_ext_rows_f32(*this, res_hc); // LocalAI ext: the layer input tap reads F32'
    hook src/models/qwen4exp.cpp before \
        '            res_hc = build_ple(inp->get_recr(), ple_emb, res_hc, il);' \
        '            res_hc = localai_ext_rows_f32(*this, res_hc); // LocalAI ext: the PLE module reads F32'
    hook src/models/qwen4exp.cpp after \
        '        if (il == n_layer - 1 && crop_before_nextn(inp_out_ids)) {' \
        '            res_hc = localai_ext_rows_f32(*this, res_hc); // LocalAI ext: the crop to the output rows reads F32'
    hook src/models/qwen4exp.cpp before \
        '        res_hc = build_cvec(res_hc, il);' \
        '        res_hc = localai_ext_rows_for_cvec(*this, res_hc, il); // LocalAI ext:'
    hook src/models/qwen4exp.cpp before \
        '    // the MTP head reads the hc-wide residual, before the final mixer' \
        '    res_hc = localai_ext_rows_f32(*this, res_hc); // LocalAI ext:'
    hook src/models/nemochonk.cpp after \
        '#include "llama-memory-recurrent.h"' \
        '#include "localai-ext-builder.h" // LocalAI ext:'
    hook src/models/nemochonk.cpp before \
        '        auto * sum = build_lora_mm(weights, streams);' \
        '        if (ggml_tensor * ext_sum = localai_ext_build_sm_read(*this, weights, streams, il)) { return build_norm(ggml_reshape_2d(ctx0, ext_sum, n_embd, n_tokens), norm, nullptr, LLM_NORM_RMS, il); } streams = localai_ext_rows_f32(*this, streams); // LocalAI ext:'
    hook src/models/nemochonk.cpp before \
        '        auto * w = ggml_reshape_2d(ctx0, weights, 1, n_stream);' \
        '        if (ggml_tensor * ext_streams = localai_ext_build_sm_write(*this, mix, weights, streams, update)) { streams = ext_streams; return; } streams = localai_ext_rows_f32(*this, streams); // LocalAI ext:'
    # H16: localai.gdp, the prompt chain of a GDP layer of nemochonk (localai-ext-gdp.cpp): the full form in front of the
    # projections, the development forms after the convolution; the tail of the layer (the gate, the norm and the output
    # projection) is the upstream tail, repeated in the hook line
    hook src/models/nemochonk.cpp before \
        '    auto * qkv = ggml_concat(ctx0, build_lora_mm(l.wq, x), build_lora_mm(l.wk, x), 0);' \
        '    if (ggml_tensor * ext_core = localai_ext_build_gdp(*this, inp, x, l.wq, l.wk, l.wv, l.ssm_conv1d, l.ssm_beta, l.ssm_alpha, l.ssm_dt_b, l.ssm_a, hparams.ssm_decay_min, h, d, v, r, il)) { auto * ext_o = ggml_mul(ctx0, ext_core, ggml_silu(ctx0, build_lora_mm(l.wg, x))); ext_o = ggml_rms_norm(ctx0, ggml_reshape_3d(ctx0, ext_o, v, h, n_tokens), hparams.f_norm_rms_eps); ext_o = ggml_mul(ctx0, ggml_reshape_2d(ctx0, ext_o, v*h, n_tokens), l.ssm_norm); return build_lora_mm(l.wo, ext_o); } // LocalAI ext:'
    hook src/models/nemochonk.cpp before \
        '    // decay on the first update, read on the last one' \
        '    if (ggml_tensor * ext_core = localai_ext_build_gdp_mixed(*this, inp, mixed, value, g, beta, h, d, v, r, il)) { auto * ext_o = ggml_mul(ctx0, ext_core, ggml_silu(ctx0, build_lora_mm(l.wg, x))); ext_o = ggml_rms_norm(ctx0, ggml_reshape_3d(ctx0, ext_o, v, h, n_tokens), hparams.f_norm_rms_eps); ext_o = ggml_mul(ctx0, ggml_reshape_2d(ctx0, ext_o, v*h, n_tokens), l.ssm_norm); return build_lora_mm(l.wo, ext_o); } // LocalAI ext: the forms after the convolution'

    # H8: the model builder of the routed experts (one call in build_moe_ffn, in front of the expert nodes)
    hook src/llama-graph.cpp after \
        '#include "llama-memory-recurrent.h"' \
        '#include "models/localai-ext-builder.h" // LocalAI ext:'
    hook src/llama-graph.cpp before \
        '    ggml_tensor * experts = cache.slots == nullptr ?' \
        '    { ggml_tensor * ext_out = localai_ext_build_moe_fp4(*this, cur, selected_experts, weights, gate_exps, up_exps, down_exps, n_expert, n_expert_used, cache.slots == nullptr && !gate_up_exps && !up_exps_b && !gate_exps_b && !down_exps_b && !gate_up_exps_b && !post_exp_norm && !weight_before_ffn && type_op == LLM_FFN_SILU && !llm_arch_mmid_down_bf16(arch) && il >= 0 && !(hparams.swiglu_clamp_exp[il] > 1e-6f) && n_expert_used == (int64_t) hparams.n_expert_used(il), il); if (ext_out) { cb(ext_out, "ffn_moe_out", il); return ext_out; } } // LocalAI ext:'
    hook src/llama-graph.cpp before \
        '    { ggml_tensor * ext_out = localai_ext_build_moe_fp4(*this, cur, selected_experts, weights, gate_exps, up_exps, down_exps, n_expert, n_expert_used, cache.slots == nullptr && !gate_up_exps && !up_exps_b && !gate_exps_b && !down_exps_b && !gate_up_exps_b && !post_exp_norm && !weight_before_ffn && type_op == LLM_FFN_SILU && !llm_arch_mmid_down_bf16(arch) && il >= 0 && !(hparams.swiglu_clamp_exp[il] > 1e-6f) && n_expert_used == (int64_t) hparams.n_expert_used(il), il); if (ext_out) { cb(ext_out, "ffn_moe_out", il); return ext_out; } } // LocalAI ext:' \
        '    { ggml_tensor * ext_out = localai_ext_build_moe_mxfp4(*this, cur, selected_experts, weights, up_exps, down_exps, n_expert, n_expert_used, hparams.relu_clamp, cache.slots == nullptr && !gate_exps && !gate_up_exps && !up_exps_b && !gate_exps_b && !down_exps_b && !gate_up_exps_b && !post_exp_norm && !weight_before_ffn && type_op == LLM_FFN_RELU_SQR && !llm_arch_mmid_down_bf16(arch) && il >= 0 && n_expert_used == (int64_t) hparams.n_expert_used(il), il); if (ext_out) { cb(ext_out, "ffn_moe_out", il); return ext_out; } } // LocalAI ext: MXFP4'

    # H16: localai.moe.down in place of the down MUL_MAT_ID of a block without a gate and of its squared ReLU (the expert
    # lambda of build_moe_ffn, localai-ext-moe.cpp), and the quantise of src1 in the MUL_MAT_ID path of MMQ that applies the
    # activation for the node (localai-ext-moe-down.cu)
    hook src/llama-graph.cpp after \
        '        ggml_tensor * experts = build_lora_mm_id(down_exps, cur, ids, mm_ids, cached, il); // [n_embd, n_expert_used, n_tokens]' \
        '        if (ggml_tensor * ext_down = localai_ext_build_moe_down(*this, experts, cur, down_exps, ids, mm_ids == nullptr && !use_amax && !has_gate && type_op == LLM_FFN_RELU_SQR, il)) { experts = ext_down; } // LocalAI ext: localai.moe.down'
    hook ggml/src/ggml-cuda/mmq.cu after \
        '#include "mmid.cuh"' \
        '#include "../localai-ext/localai-ext.h" // LocalAI ext:'
    hook ggml/src/ggml-cuda/mmq.cu before \
        '    // LocalAI 0134: the producer of src1 may have written its q8_1 MMQ image (prefill framework): gather its rows' \
        '    if (localai_ext_moe_down_quantize(ctx, src1, ids_src1.get(), dedup_bcast, use_native_fp4, (int) mmq_get_q8_1_ds_layout(src0->type, cc), src0->type, src1_q8_1.get(), ne10, ne10_padded, ne11_flat)) {} else // LocalAI ext: localai.moe.down'

    # H9 and H10: localai.moe.sum in place of the weighted sum of build_moe_ffn, localai.ffn.post in place of the
    # shared-expert tail and the stream update of the feed-forward block of qwen4exp (localai-ext-ffn-post.cpp)
    hook src/llama-graph.cpp after \
        '        cb(experts, "ffn_moe_weighted", il);' \
        '        { ggml_tensor * ext_sum = localai_ext_build_moe_sum(*this, experts, il); if (ext_sum) { cb(ext_sum, "ffn_moe_out", il); return ext_sum; } } // LocalAI ext: the weighted sum'
    hook src/models/qwen4exp.cpp after \
        '    const int64_t nt = residual->ne[2];' \
        '    { ggml_tensor * ext_out = localai_ext_build_ffn_post(*this, residual, block_out, inject, il); if (ext_out) { cb(ext_out, "hc_combine", il); return ext_out; } } // LocalAI ext: the end of the feed-forward block'

    # H13: localai.qsa.pick and localai.qsa.mask in place of ggml_top_k and the two ggml_internal_top_k_rows nodes of the
    # grouped block selection of qwen4exp (build_qsa_mask, localai-ext-qsa.cpp)
    hook src/models/qwen4exp.cpp after \
        '        const int64_t n_res   = llm_graph_input_kpool::n_sel_rows(inp_kpool->n_sel, n_group);' \
        '        if (ggml_tensor * ext_sel = localai_ext_build_qsa_pick(*this, score, inp_kpool->pool_idxs, inp_kpool->tail_idxs, n_top_pool, inp_kpool->n_kv, n_res, n_group, type_mask, sel_rows, il)) { res->add_fused_node({LLM_FUSED_OP_FLASH_ATTN_KV_ROWS, *sel_rows, il}); res->add_fused_node({LLM_FUSED_OP_FLASH_ATTN_KV_ROWS, ext_sel, il}); return ext_sel; } // LocalAI ext: the block selection'

    # H14: localai.qsa.score in place of the lightning indexer of a prompt batch of qwen4exp (build_qsa_mask,
    # localai-ext-qsa.cpp)
    hook src/models/qwen4exp.cpp after \
        '    cb(score, "indexer_score", il);' \
        '    if (ggml_tensor * ext_score = localai_ext_build_qsa_score(*this, score, inp_kpool->n_group, il)) { score = ext_score; } // LocalAI ext: the block scores'

    # H15: flash attention takes the kv_max of a trimmed localai.qsa.mask in place of scanning the mask (localai-ext-qsa.cu)
    hook ggml/src/ggml-cuda/fattn-common.cuh after \
        '#include "mma.cuh"' \
        'const int * localai_ext_cuda_qsa_kv_max(const ggml_tensor * mask); void localai_ext_cuda_qsa_kv_max_fill(const int * src, int * dst, int n_tiles, int n_seq, int ncols1, cudaStream_t stream); // LocalAI ext: the kv_max of localai.qsa.pick'
    hook ggml/src/ggml-cuda/fattn-common.cuh before \
        '    if (scan_mask) {' \
        '    if (const int * ext_kv_max = scan_mask && kv_rows ? localai_ext_cuda_qsa_kv_max(mask) : nullptr) { KV_max.alloc(size_t(ntiles_x)*Q->ne[3]); localai_ext_cuda_qsa_kv_max_fill(ext_kv_max, KV_max.ptr, ntiles_x, (int) Q->ne[3], ncols1, main_stream); } else // LocalAI ext: the kv_max of localai.qsa.pick'

    # H5: the answer of the CUDA backend to the model builder, and the row of the patch report
    hook ggml/src/ggml-cuda/ggml-cuda.cu after \
        '#include <vector>' \
        '#include "../localai-ext/localai-ext.h" // LocalAI ext:'
    hook ggml/src/ggml-cuda/ggml-cuda.cu before \
        'static void * ggml_backend_cuda_reg_get_proc_address(ggml_backend_reg_t reg, const char * name) {' \
        'static bool ggml_backend_cuda_localai_ext_allowed(ggml_backend_dev_t dev, const ggml_tensor * op) { return localai_ext_cuda_allowed(((ggml_backend_cuda_device_context *) dev->context)->device, op); } int localai_ext_cuda_buffer_device(const ggml_tensor * t) { return t != nullptr && t->buffer != nullptr && ggml_backend_buft_is_cuda(ggml_backend_buffer_get_type(t->buffer)) ? ((ggml_backend_cuda_buffer_type_context *) ggml_backend_buffer_get_type(t->buffer)->context)->device : -1; } // LocalAI ext:'
    hook ggml/src/ggml-cuda/ggml-cuda.cu after \
        'static void * ggml_backend_cuda_reg_get_proc_address(ggml_backend_reg_t reg, const char * name) {' \
        '    if (strcmp(name, "ggml_backend_localai_ext_allowed") == 0) { return (void *) ggml_backend_cuda_localai_ext_allowed; } // LocalAI ext:'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '#include "localai-hc-norm.cuh"           // 0097' \
        '#include "../localai-ext/localai-ext.h" // LocalAI ext:'
    hook ggml/src/ggml-cuda/localai-patch-report.cu before \
        '            // 0097: the norm of the hyper-connection mix without the normalised stream; the automatic choice runs it on GB10 and Thor.' \
        '            localai_report_switch(out, first, "localai_ext_hc_pre", localai_ext_cuda_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_gate_mma", localai_ext_cuda_gate_mma_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_post", localai_ext_cuda_hc_post_switch_state(id)); localai_report_switch(out, first, "localai_ext_rows16", localai_ext_cuda_rows16_switch_state(id)); localai_report_switch(out, first, "localai_ext_moe_fp4", localai_ext_cuda_moe_fp4_switch_state(id)); localai_report_switch(out, first, "localai_ext_ffn_post", localai_ext_cuda_ffn_post_switch_state(id)); localai_report_switch(out, first, "localai_ext_moe_few", localai_ext_cuda_moe_few_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_few", localai_ext_cuda_hc_few_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_few_pair", localai_ext_cuda_hc_few_pair_switch_state(id)); localai_report_switch(out, first, "localai_ext_gdn", localai_ext_cuda_gdn_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_link", localai_ext_cuda_hc_link_switch_state(id)); // LocalAI ext:'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            bool first = true;' \
        '            localai_report_switch(out, first, "localai_ext_hc_gate_tile", localai_ext_cuda_hc_gate_tile_switch_state(id)); // LocalAI ext: hc gate tile'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_hc_gate_tile", localai_ext_cuda_hc_gate_tile_switch_state(id)); // LocalAI ext: hc gate tile' \
        '            localai_report_switch(out, first, "localai_ext_qsa_pick", localai_ext_cuda_qsa_pick_switch_state(id)); // LocalAI ext: qsa pick'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_qsa_pick", localai_ext_cuda_qsa_pick_switch_state(id)); // LocalAI ext: qsa pick' \
        '            localai_report_switch(out, first, "localai_ext_qsa_score", localai_ext_cuda_qsa_score_switch_state(id)); // LocalAI ext: qsa score'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_qsa_score", localai_ext_cuda_qsa_score_switch_state(id)); // LocalAI ext: qsa score' \
        '            localai_report_switch(out, first, "localai_ext_qsa_kv_max", localai_ext_cuda_qsa_kv_max_switch_state(id)); // LocalAI ext: qsa kv_max'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_qsa_kv_max", localai_ext_cuda_qsa_kv_max_switch_state(id)); // LocalAI ext: qsa kv_max' \
        '            localai_report_switch(out, first, "localai_ext_moe_down", localai_ext_cuda_moe_down_switch_state(id)); // LocalAI ext: moe down'
    # H11: few-row MMQ reads the q8_1 image that localai.hc.few wrote (the adapter sets the glue fields of the context around
    # the call, with a src1 that is no graph tensor), in place of quantising its src1. Q8_0 only.
    hook ggml/src/ggml-cuda/mmq-few.cu before \
        '        src1_q.alloc(int64_t(ne12)*ne13*nunits*ncg*MMQ_FEW_Q8_1_INT4);' \
        '        if (ctx.glue_q8 != nullptr && ctx.glue_src1 == src1 && src0->type == GGML_TYPE_Q8_0 && x_scale_d == nullptr) { launch_mul_mat_q_few_switch_ncg<GGML_TYPE_Q8_0>(src0, src1, dst, (const int4 *) ctx.glue_q8, nullptr, x_scale_d, nullptr, 0, ncg, stream); return; } // LocalAI ext: the image of localai.hc.few'
    # H13: one q8_1 image of an input for the matmuls of a short step that read it (localai-ext-q8-few.cu): the mat-vec and
    # few-row MMQ ask the extension for the image of their src1 before they quantise it; the slots are forgotten at the start
    # of a graph and freed with the context
    hook ggml/src/ggml-cuda/mmvq.cu after \
        '#include "mmvq.cuh"' \
        '#include "../localai-ext/localai-ext.h" // LocalAI ext:'
    hook ggml/src/ggml-cuda/mmvq.cu before \
        '    const size_t  ts_src1     = ggml_type_size(src1->type);' \
        '    if (const void * ext_img = localai_ext_q8_few_mmvq(ctx, src1, GGML_PAD(src1->ne[0], MATRIX_ROW_PADDING))) { return ext_img; } // LocalAI ext: one image of an input'
    # H17: half a warp per row in the MUL_MAT_ID mat-vec of 2 to 8 tokens (localai-ext-moe-half.cuh): the kernel is
    # included after the upstream one, and the launcher asks it first
    hook ggml/src/ggml-cuda/mmvq.cu before \
        'static bool mmvq_has_fusion(const ggml_cuda_mm_fusion_args_device & fusion) {' \
        '#include "localai-ext-moe-half.cuh" // LocalAI ext:'
    hook ggml/src/ggml-cuda/mmvq.cu before \
        '    const auto launch = [&](auto kernel, auto * dst_d) {' \
        '    if (localai_ext_mmvq_moe_half<type>(vx, vy, ids, fusion, dst, type_dst, ncols_x, nchannels_y, nrows_x, stride_row_x, stride_col_y, stride_col_dst, stride_channel_x, stride_channel_y, stride_channel_dst, ncols_dst, ids_stride, warp_size, nchannels_dst, has_fusion, stream)) { return; } // LocalAI ext: half a warp per row'
    hook ggml/src/ggml-cuda/mmq-few.cu after \
        '#include "mmq-few.cuh"' \
        '#include "../localai-ext/localai-ext.h" // LocalAI ext:'
    hook ggml/src/ggml-cuda/mmq-few.cu before \
        '        quantize_mmq_few_q8_1_cuda(src1->data, src1->type, src1_q.get(), mmq_few_ds_layout(src0->type), src0->type == GGML_TYPE_NVFP4,' \
        '        if (src0->type == GGML_TYPE_Q8_0 && x_scale_d == nullptr) { if (const void * localai_q = localai_ext_q8_few_mmq(ctx, src1, (int) mmq_few_ds_layout(src0->type), size_t(ne12)*ne13*nunits*ncg*MMQ_FEW_Q8_1_INT4*sizeof(int4))) { launch_mul_mat_q_few_switch_ncg<GGML_TYPE_Q8_0>(src0, src1, dst, (const int4 *) localai_q, nullptr, x_scale_d, nullptr, 0, ncg, stream); return; } } // LocalAI ext: one image of an input'
    hook ggml/src/ggml-cuda/ggml-cuda.cu after \
        '    cuda_ctx->q8_keep.valid = false; // LocalAI 0125: a tensor of the last graph may have the address of one of this graph' \
        '    localai_ext_q8_few_graph_begin(cuda_ctx); // LocalAI ext:'
    hook ggml/src/ggml-cuda/ggml-cuda.cu after \
        '    localai_pf_free(localai_pf); // LocalAI 0134' \
        '    localai_ext_q8_few_free(this); // LocalAI ext:'
    hook ggml/src/ggml-cuda/localai-patch-report.cu before \
        '            // 0010 and 0012: NVIDIA only, the same test as their hooks in mmq.cuh and fattn.cu;' \
        '            localai_report_switch(out, first, "localai_ext_q8_few", localai_ext_cuda_q8_few_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_few_tr", localai_ext_cuda_hc_few_tr_switch_state(id)); // LocalAI ext: one image of an input'
    hook ggml/src/ggml-cuda/localai-patch-report.cu before \
        '            localai_report_switch(out, first, "localai_ext_q8_few", localai_ext_cuda_q8_few_switch_state(id)); localai_report_switch(out, first, "localai_ext_hc_few_tr", localai_ext_cuda_hc_few_tr_switch_state(id)); // LocalAI ext: one image of an input' \
        '            localai_report_switch(out, first, "localai_ext_moe_half", localai_ext_cuda_moe_half_switch_state(id)); // LocalAI ext: half a warp per row'
    # H18: persistent blocks over the expert tiles in use in the MUL_MAT_ID matmul of 9 to 32 tokens
    # (localai-ext-moe-tiles.cuh): the kernel is included after mmq.cuh, and the host asks it in front of the upstream launch
    hook ggml/src/ggml-cuda/mmq.cu after \
        '#include "mmq.cuh" // LocalAI: 0114, the kernel is instantiated here' \
        '#include "localai-ext-moe-tiles.cuh" // LocalAI ext:'
    hook ggml/src/ggml-cuda/mmq.cu before \
        '    if (direct_pack) {' \
        '    if (!direct_pack && localai_ext_moe_tiles_run(ctx, args, fallback, prec_src1, stream)) { return false; } // LocalAI ext: the expert tiles in use'
    hook ggml/src/ggml-cuda/localai-patch-report.cu before \
        '            localai_report_switch(out, first, "localai_ext_moe_half", localai_ext_cuda_moe_half_switch_state(id)); // LocalAI ext: half a warp per row' \
        '            localai_report_switch(out, first, "localai_ext_moe_tiles", localai_ext_cuda_moe_tiles_switch_state(id)); // LocalAI ext: the expert tiles in use'
    # H19: localai.head.screen, the output head of a greedy step (localai-ext-head-screen.cpp). llama_context marks the
    # steps whose logits only feed the device greedy pick (the conditions of patch 0108, before the graph is built), the
    # mark is a field of the graph parameters and of the reuse key, and qwen4exp emits the node in place of the head
    hook src/llama-graph.h after \
        '    const llama_vocab_subset * vocab_subset = nullptr;' \
        '    int localai_greedy_head = 0; // LocalAI ext: the logits of this step only feed the greedy pick (localai.head.screen): 1 rows of independent sequences, 2 verify rows'
    hook src/llama-graph.h after \
        '            vocab_subset == other.vocab_subset && // LocalAI: llama_set_draft_vocab' \
        '            localai_greedy_head == other.localai_greedy_head && // LocalAI ext:'
    hook src/llama-graph.h after \
        '    const llama_vocab_subset * vocab_subset;' \
        '    const int localai_greedy_head; // LocalAI ext:'
    hook src/llama-graph.cpp after \
        '    vocab_subset     (params.vocab_subset),' \
        '    localai_greedy_head(params.localai_greedy_head), // LocalAI ext:'
    hook src/llama-context.h after \
        '    int decode(const llama_batch_ext & batch_inp, llama_greedy_rows * greedy = nullptr);' \
        '    int localai_greedy_head = 0; // LocalAI ext: set by decode() for the graph of a step that only needs the greedy IDs (2: verify rows)'
    hook src/llama-context.cpp after \
        '        /*.vocab_subset =*/ vocab_subset_active ? vocab_subset.get() : nullptr, // LocalAI: llama_set_draft_vocab' \
        '        /*.localai_greedy_head =*/ localai_greedy_head, // LocalAI ext:'
    hook src/llama-context.cpp before \
        '        const auto * res = process_ubatch(ubatch, ctx_type_to_graph_type(cparams.ctx_type), mctx.get(), status);' \
        '        localai_greedy_head = (greedy != nullptr && logits.data != nullptr && !has_samplers && (greedy->verify || n_outputs >= llama_greedy_rows_min()) && n_outputs <= 8 && llama_greedy_rows_vocab(n_vocab) && n_outputs_prev == 0 && n_outputs == n_outputs_all && n_outputs == n_tokens_all && (greedy->verify || ubatch.n_seqs_unq == n_tokens_all) && !ubatch.embd && !ubatch.embd_state && !embd_all && (!cparams.embeddings_nextn || greedy->idle_mtp || greedy->verify) && !cparams.cb_eval && !cparams.ctx_other && cparams.ctx_type == LLAMA_CONTEXT_TYPE_DEFAULT && !cparams.pipeline_parallel && model.devices.size() == 1 && std::none_of(cparams.embeddings_layer_inp.begin(), cparams.embeddings_layer_inp.end(), [](bool on) { return on; }) && [&] { const auto & ids = balloc->get_out_ids(); if (ids.size() != (size_t) n_outputs) { return false; } for (int i = 0; i < (int) n_outputs; ++i) { if (ids[i] != i || ubatch.n_seq_id[i] != 1) { return false; } } return true; }()) ? (greedy->verify ? 2 : 1) : 0; // LocalAI ext: the conditions of the device greedy pick (0108, 0220, 0367, 0394)'
    hook src/llama-context.cpp after \
        '        const auto * res = process_ubatch(ubatch, ctx_type_to_graph_type(cparams.ctx_type), mctx.get(), status);' \
        '        localai_greedy_head = 0; // LocalAI ext: only the graph of this step'
    hook src/models/qwen4exp.cpp after \
        '    ggml_tensor * cur = head_mix.cur;' \
        '    if (ggml_tensor * ext_logits = localai_ext_build_head_screen(*this, model.output, cur)) { cb(cur, "result_norm", -1); res->t_embd = cur; cb(ext_logits, "result_output", -1); res->t_logits = ext_logits; return; } // LocalAI ext: the screened head'
    hook src/models/nemochonk.cpp before \
        '    res->t_logits = build_lora_mm(model.output, x);' \
        '    if (ggml_tensor * ext_logits = draft ? nullptr : localai_ext_build_head_screen(*this, model.output, x)) { res->t_logits = ext_logits; cb(res->t_logits, "result_output", -1); return; } // LocalAI ext: the screened head'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_moe_down", localai_ext_cuda_moe_down_switch_state(id)); // LocalAI ext: moe down' \
        '            localai_report_switch(out, first, "localai_ext_head_screen", localai_ext_cuda_head_screen_switch_state(id)); // LocalAI ext: head screen'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_head_screen", localai_ext_cuda_head_screen_switch_state(id)); // LocalAI ext: head screen' \
        '            localai_report_switch(out, first, "localai_ext_moe_mxfp4", localai_ext_cuda_moe_mxfp4_switch_state(id), localai_ext_cuda_moe_mxfp4_switch_detail(id)); // LocalAI ext: moe mxfp4'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_moe_mxfp4", localai_ext_cuda_moe_mxfp4_switch_state(id), localai_ext_cuda_moe_mxfp4_switch_detail(id)); // LocalAI ext: moe mxfp4' \
        '            localai_report_switch(out, first, "localai_ext_head_screen_rows", localai_ext_cuda_head_screen_rows_switch_state(id)); // LocalAI ext: head screen rows'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_head_screen_rows", localai_ext_cuda_head_screen_rows_switch_state(id)); // LocalAI ext: head screen rows' \
        '            localai_report_switch(out, first, "localai_ext_head_sketch", localai_ext_cuda_head_sketch_switch_state(id)); // LocalAI ext: head sketch'
    hook ggml/src/ggml-cuda/localai-patch-report.cu after \
        '            localai_report_switch(out, first, "localai_ext_head_sketch", localai_ext_cuda_head_sketch_switch_state(id)); // LocalAI ext: head sketch' \
        '            localai_report_switch(out, first, "localai_ext_gdp", localai_ext_cuda_gdp_switch_state(id)); // LocalAI ext: gdp'
    # H7: a CUDA buffer is freed: the planes of localai.moe.fp4 that came from its weights go with it
    hook ggml/src/ggml-cuda/ggml-cuda.cu after \
        '    localai_int8_dense_forget(ctx->dev_ptr, ggml_backend_buffer_get_size(buffer)); // LocalAI 0122' \
        '    localai_ext_cuda_forget(ctx->dev_ptr, ggml_backend_buffer_get_size(buffer)); // LocalAI ext:'
}

# the hooks of the test cases: not applied by prepare.sh, like the test diffs of the patches (apply-hooks.sh --tests)
localai_ext_test_hooks() {
    hook tests/test-backend-ops/other.cpp before \
        'void add_eval_cases_other(std::vector<std::unique_ptr<test_case>> & test_cases) {' \
        '#include "localai-ext-test-cases.inc" // LocalAI ext:'
    hook tests/test-backend-ops/other.cpp after \
        'void add_eval_cases_other(std::vector<std::unique_ptr<test_case>> & test_cases) {' \
        '    localai_ext_register_tests(test_cases); // LocalAI ext:'
    hook tests/test-backend-ops/other.cpp after \
        'void add_perf_cases_other(std::vector<std::unique_ptr<test_case>> & test_cases) {' \
        '    localai_ext_register_perf(test_cases); // LocalAI ext: the perf cases'
    hook tests/test-backend-ops/fusion.cpp before \
        'void add_perf_cases_fusion(std::vector<std::unique_ptr<test_case>> & test_cases) {' \
        '#include "localai-ext-perf-cases.inc" // LocalAI ext:'
    hook tests/test-backend-ops/fusion.cpp after \
        'void add_perf_cases_fusion(std::vector<std::unique_ptr<test_case>> & test_cases) {' \
        '    localai_ext_register_perf_tests(test_cases); // LocalAI ext:'
}

# the files of the extension and where prepare.sh puts them, relative to the llama.cpp tree: "<source in ggml-ext/> <destination>"
LOCALAI_EXT_FILES='
cuda/localai-ext-hc.cu ggml/src/ggml-cuda/localai-ext-hc.cu
cuda/localai-ext-hc-few.cu ggml/src/ggml-cuda/localai-ext-hc-few.cu
cuda/localai-ext-q8-few.cu ggml/src/ggml-cuda/localai-ext-q8-few.cu
cuda/localai-ext-moe-half.cu ggml/src/ggml-cuda/localai-ext-moe-half.cu
cuda/localai-ext-moe-half.cuh ggml/src/ggml-cuda/localai-ext-moe-half.cuh
cuda/localai-ext-moe-tiles.cu ggml/src/ggml-cuda/localai-ext-moe-tiles.cu
cuda/localai-ext-moe-tiles.cuh ggml/src/ggml-cuda/localai-ext-moe-tiles.cuh
core/localai-ext-moe-tiles.h ggml/src/localai-ext/localai-ext-moe-tiles.h
core/localai-ext-moe-half.h ggml/src/localai-ext/localai-ext-moe-half.h
core/localai-ext-hc-few-tr.h ggml/src/localai-ext/localai-ext-hc-few-tr.h
core/localai-ext-q8-few.h ggml/src/localai-ext/localai-ext-q8-few.h
cuda/localai-ext-hc-gate-tile.cu ggml/src/ggml-cuda/localai-ext-hc-gate-tile.cu
cuda/localai-ext-hc-gate-tile.cuh ggml/src/ggml-cuda/localai-ext-hc-gate-tile.cuh
cuda/localai-ext-rows16.cu ggml/src/ggml-cuda/localai-ext-rows16.cu
cuda/localai-ext-rows16.cuh ggml/src/ggml-cuda/localai-ext-rows16.cuh
cuda/localai-ext-moe-fp4.cu ggml/src/ggml-cuda/localai-ext-moe-fp4.cu
cuda/localai-ext-moe-fp4-tma.cuh ggml/src/ggml-cuda/localai-ext-moe-fp4-tma.cuh
cuda/localai-ext-moe-fp4.LICENSE ggml/src/ggml-cuda/localai-ext-moe-fp4.LICENSE
core/localai-ext-moe-layout.h ggml/src/localai-ext/localai-ext-moe-layout.h
core/localai-ext-ffn-post.h ggml/src/localai-ext/localai-ext-ffn-post.h
cuda/localai-ext-ffn-post.cu ggml/src/ggml-cuda/localai-ext-ffn-post.cu
core/localai-ext-moe-few.h ggml/src/localai-ext/localai-ext-moe-few.h
core/localai-ext-moe-down.h ggml/src/localai-ext/localai-ext-moe-down.h
cuda/localai-ext-moe-down.cu ggml/src/ggml-cuda/localai-ext-moe-down.cu
core/localai-ext-hc-few.h ggml/src/localai-ext/localai-ext-hc-few.h
core/localai-ext-hc-few-pair.h ggml/src/localai-ext/localai-ext-hc-few-pair.h
cuda/localai-ext-moe-few.cu ggml/src/ggml-cuda/localai-ext-moe-few.cu
core/localai-ext-gdn.h ggml/src/localai-ext/localai-ext-gdn.h
cuda/localai-ext-gdn.cu ggml/src/ggml-cuda/localai-ext-gdn.cu
builder/localai-ext-gdn.cpp src/models/localai-ext-gdn.cpp
core/localai-ext-gdp.h ggml/src/localai-ext/localai-ext-gdp.h
cuda/localai-ext-gdp.cu ggml/src/ggml-cuda/localai-ext-gdp.cu
builder/localai-ext-gdp.cpp src/models/localai-ext-gdp.cpp
cuda/localai-ext-qsa.cu ggml/src/ggml-cuda/localai-ext-qsa.cu
cuda/localai-ext-qsa-score.cu ggml/src/ggml-cuda/localai-ext-qsa-score.cu
core/localai-ext-qsa.h ggml/src/localai-ext/localai-ext-qsa.h
core/localai-ext-qsa-score.h ggml/src/localai-ext/localai-ext-qsa-score.h
core/localai-ext-qsa-kv-max.h ggml/src/localai-ext/localai-ext-qsa-kv-max.h
builder/localai-ext-qsa.cpp src/models/localai-ext-qsa.cpp
builder/localai-ext-ffn-post.cpp src/models/localai-ext-ffn-post.cpp
builder/localai-ext-moe.cpp src/models/localai-ext-moe.cpp
adapter/localai-ext-adapter.cuh ggml/src/ggml-cuda/localai-ext-adapter.cuh
include/localai-ext.h ggml/src/localai-ext/localai-ext.h
core/localai-ext-ops.h ggml/src/localai-ext/localai-ext-ops.h
core/localai-ext-switches.h ggml/src/localai-ext/localai-ext-switches.h
builder/localai-ext-hc.cpp src/models/localai-ext-hc.cpp
builder/localai-ext-hc-link.cpp src/models/localai-ext-hc-link.cpp
core/localai-ext-hc-link.h ggml/src/localai-ext/localai-ext-hc-link.h
cuda/localai-ext-hc-link.cu ggml/src/ggml-cuda/localai-ext-hc-link.cu
builder/localai-ext-rows16.cpp src/models/localai-ext-rows16.cpp
builder/localai-ext-builder.h src/models/localai-ext-builder.h
core/localai-ext-head-screen.h ggml/src/localai-ext/localai-ext-head-screen.h
cuda/localai-ext-head-screen.cu ggml/src/ggml-cuda/localai-ext-head-screen.cu
builder/localai-ext-head-screen.cpp src/models/localai-ext-head-screen.cpp
'

# the test cases, copied with --tests
LOCALAI_EXT_TEST_FILES='
tests/localai-ext-test-cases.inc tests/test-backend-ops/localai-ext-test-cases.inc
tests/localai-ext-perf-cases.inc tests/test-backend-ops/localai-ext-perf-cases.inc
tests/localai-ext-ffn-post-cases.inc tests/test-backend-ops/localai-ext-ffn-post-cases.inc
tests/localai-ext-gdn-cases.inc tests/test-backend-ops/localai-ext-gdn-cases.inc
tests/localai-ext-gdp-cases.inc tests/test-backend-ops/localai-ext-gdp-cases.inc
tests/localai-ext-moe-down-cases.inc tests/test-backend-ops/localai-ext-moe-down-cases.inc
tests/localai-ext-moe-mxfp4-cases.inc tests/test-backend-ops/localai-ext-moe-mxfp4-cases.inc
tests/localai-ext-moe-tiles-cases.inc tests/test-backend-ops/localai-ext-moe-tiles-cases.inc
tests/localai-ext-hc-link-cases.inc tests/test-backend-ops/localai-ext-hc-link-cases.inc
tests/localai-ext-qsa-cases.inc tests/test-backend-ops/localai-ext-qsa-cases.inc
tests/localai-ext-head-screen-cases.inc tests/test-backend-ops/localai-ext-head-screen-cases.inc
'
