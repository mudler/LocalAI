// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the graph helpers a model builder calls. Each one returns false before it creates any node of
// the graph when one precondition fails, so the caller then builds the upstream nodes and the graph is the upstream
// graph node for node.

#pragma once

#include "ggml.h"

struct llm_graph_context;

// the graph runs in F32 activations (the default). With upstream's opt-in BF16 activations (--act-type bf16) every extension
// helper returns before it creates a node: the extension ops read F32 streams, so the graph is the upstream graph.
bool localai_ext_act_f32(const llm_graph_context & g);

// localai.hc.pre for the mix of a hyper-connection layer (qwen4exp build_hc_mix). w_down_inject is the merged weight,
// or null with w_down and w_inject for the split layout. On true, *mixed is the [n_embd, T] stream and *inject the
// [hc, T] scatter weights.
bool localai_ext_build_hc_pre(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject,
        float eps, int il, ggml_tensor ** mixed, ggml_tensor ** inject);

// ---- localai.hc.post (LLAMA_LOCALAI_EXT_HC_POST) and the 16-bit rows (LLAMA_LOCALAI_EXT_ROWS16), localai-ext-rows16.cpp.
// A function below returns before it creates a node when its switch is off or the device says no, and
// localai_ext_rows_f32 returns its argument when it gets F32 rows, so the graph is then the upstream graph.

// x as F32: x itself, or a cast of 16-bit rows for a consumer that does not read them
ggml_tensor * localai_ext_rows_f32(const llm_graph_context & g, ggml_tensor * x);

// the same in front of the control vector of a layer, which is added with an F32 op: a cast only when the layer has one
ggml_tensor * localai_ext_rows_for_cvec(const llm_graph_context & g, ggml_tensor * x, int il);

// localai.hc.post for the stream update of a hyper-connection layer (qwen4exp build_hc_combine), when the mix before it
// was a localai.hc.pre node. inject holds the raw scatter weights. On true, *out is the new residual: F32 rows (the bits
// of the upstream op), or 16-bit rows when the switch of the rows is on for the device.
bool localai_ext_build_hc_post(const llm_graph_context & g, ggml_tensor * residual, ggml_tensor * block_out,
        ggml_tensor * inject, int il, ggml_tensor ** out);

// the same node without its linked form: the builder of localai.ffn.post starts from it
bool localai_ext_build_hc_post_node(const llm_graph_context & g, ggml_tensor * residual, ggml_tensor * block_out,
        ggml_tensor * inject, int il, ggml_tensor ** out);

// ---- the hc link (LLAMA_LOCALAI_EXT_HC_LINK), localai-ext-hc-link.cpp: an update node `post` (localai.hc.post or
// localai.ffn.post) in its linked form, which also writes the int8 image and the row scales of the next mix. Returns the
// stream view of the linked node, or `post` itself when the link does not apply.
ggml_tensor * localai_ext_build_hc_link(const llm_graph_context & g, ggml_tensor * post, ggml_tensor * inject, int il);

// would localai.hc.pre take this mix (the decision of localai_ext_build_hc_pre without a log line or a node)
bool localai_ext_hc_pre_would_build(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject, float eps, int il);

// localai.sm.read and localai.sm.write for the streams of a nemochonk layer: the weighted sum of the streams (F32), or
// the new streams (16-bit rows). They return null when the node is not emitted.
ggml_tensor * localai_ext_build_sm_read(const llm_graph_context & g, ggml_tensor * w, ggml_tensor * streams, int il);
ggml_tensor * localai_ext_build_sm_write(const llm_graph_context & g, ggml_tensor * mix, ggml_tensor * w,
        ggml_tensor * streams, ggml_tensor * update);

// localai.moe.fp4 for the routed experts of a MoE feed-forward block (build_moe_ffn of llama-graph.cpp), from the expert
// input to the sum over the selected experts. `plain` is false when the block has something the node does not compute (a
// bias, a merged gate_up tensor, an activation other than the split SwiGLU, a clamp, a norm after the experts, weights
// before the experts, the MoE cache). Returns the [n_embd, T] sum, or null: the caller then builds the upstream nodes.
ggml_tensor * localai_ext_build_moe_fp4(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_gate, ggml_tensor * w_up, ggml_tensor * w_down, int64_t n_expert, int64_t n_expert_used, bool plain, int il);

// localai.moe.fp4 for MXFP4 expert weights with no gate (localai_ext_moe_mxfp4_new): the routed experts of a block whose
// activation is the squared ReLU, with the soft cap of build_relu_clamp when relu_clamp > 0. `plain` is false when the
// block has something the node does not compute (a gate, a bias, a norm after the experts, weights before the experts,
// the MoE cache, an activation other than the squared ReLU). Returns the [n_embd, T] sum, or null.
ggml_tensor * localai_ext_build_moe_mxfp4(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_up, ggml_tensor * w_down, int64_t n_expert, int64_t n_expert_used, float relu_clamp, bool plain, int il);

// localai.moe.sum (in build_moe_ffn, from the weighted products) and localai.ffn.post (in build_hc_combine of qwen4exp),
// localai-ext-ffn-post.cpp. Both return null when the node is not emitted.
ggml_tensor * localai_ext_build_moe_sum(const llm_graph_context & g, ggml_tensor * weighted, int il);
// localai.moe.down (in the expert lambda of build_moe_ffn, right after the down MUL_MAT_ID): the node in place of that
// MUL_MAT_ID and of the squared ReLU (optionally soft-capped) that made its input, or nullptr. experts is the upstream
// MUL_MAT_ID, h its input. plain says that the block has nothing the node leaves out (no expert cache slots, no rescale of
// the activations, no gate).
ggml_tensor * localai_ext_build_moe_down(const llm_graph_context & g, ggml_tensor * experts, ggml_tensor * h, ggml_tensor * w_down,
        ggml_tensor * ids, bool plain, int il);
ggml_tensor * localai_ext_build_ffn_post(const llm_graph_context & g, ggml_tensor * residual, ggml_tensor * block_out, ggml_tensor * inject, int il);

// localai.gdn for the prompt chain of a gated delta net layer of qwen4exp (build_layer_attn_linear), from the raw qkv rows
// x [channels, T, S] to the core output [128, H, T, S], localai-ext-gdn.cpp. The node reads the state rows of the ubatch and
// writes the new convolution window and the new state into the cells of the cache, as the upstream graph does. Returns
// null, before it creates any node, when the node is not emitted.
struct llm_graph_input_rs;
ggml_tensor * localai_ext_build_gdn(const llm_graph_context & g, llm_graph_input_rs * inp, ggml_tensor * conv_states_all,
        ggml_tensor * ssm_states_all, ggml_tensor * x, ggml_tensor * conv_w, ggml_tensor * gate, ggml_tensor * beta,
        int64_t n_k_heads, int64_t n_v_heads, int64_t head_dim, float eps_norm, int il);
// localai.gdp for the prompt chain of a GDP layer of nemochonk (build_gdp), localai-ext-gdp.cpp. localai_ext_build_gdp (the
// full form) builds the q, k and v projections and the gates itself and returns the core output [V H, T S] (the live value
// columns of the last step); localai_ext_build_gdp_mixed (the development forms 1 and 2 of LLAMA_LOCALAI_EXT_GDP_FORM)
// starts from the output of the convolution of the model graph. The node writes the new convolution window (full form)
// and the new state into the cells of the cache. Both return null, before they create any node, when the node is not
// emitted.
ggml_tensor * localai_ext_build_gdp(const llm_graph_context & g, llm_graph_input_rs * inp, ggml_tensor * x, ggml_tensor * wq,
        ggml_tensor * wk, ggml_tensor * wv, ggml_tensor * conv_w, ggml_tensor * w_beta, ggml_tensor * w_alpha, ggml_tensor * dt_b,
        ggml_tensor * a, float decay_min, int64_t h, int64_t d, int64_t v, int64_t r, int il);
ggml_tensor * localai_ext_build_gdp_mixed(const llm_graph_context & g, llm_graph_input_rs * inp, ggml_tensor * mixed,
        ggml_tensor * value, ggml_tensor * gg, ggml_tensor * beta, int64_t h, int64_t d, int64_t v, int64_t r, int il);
// localai.qsa.pick and localai.qsa.mask (localai-ext-qsa.cpp) for the block selection of the sparse attention of qwen4exp
// (build_qsa_mask, the grouped path of a prompt batch), in place of ggml_top_k and the two ggml_internal_top_k_rows
// nodes. Returns the F16 mask of the rows and sets *sel_rows to the I32 cell lists, or returns null: the caller then
// builds the upstream nodes.
ggml_tensor * localai_ext_build_qsa_pick(const llm_graph_context & g, ggml_tensor * score, ggml_tensor * blocks,
        ggml_tensor * extra, int64_t n_top, int64_t n_kv, int64_t n_res, int64_t n_group, ggml_type type_mask,
        ggml_tensor ** sel_rows, int il);

// localai.qsa.score (localai-ext-qsa.cpp) for the block scores of a prompt batch of qwen4exp (build_qsa_mask, the grouped
// path), in place of the ggml_lightning_indexer node `score`. Returns the node, or null: the caller keeps `score`.
ggml_tensor * localai_ext_build_qsa_score(const llm_graph_context & g, ggml_tensor * score, int64_t n_group, int il);

// localai.head.screen (localai-ext-head-screen.cpp) for the output head of a step whose only consumer is the greedy pick
// (llm_graph_params::localai_greedy_head): the node in place of mul_mat(w, cur), or null: the caller builds the upstream
// head. Every column of the node has the largest value of mul_mat(w, cur) with its bits; see localai-ext-head-screen.h.
ggml_tensor * localai_ext_build_head_screen(const llm_graph_context & g, ggml_tensor * w, ggml_tensor * cur);
