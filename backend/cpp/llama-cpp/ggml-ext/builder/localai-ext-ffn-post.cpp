// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.moe.sum and localai.ffn.post (LLAMA_LOCALAI_EXT_FFN_POST), qwen4exp only:
//   - build_moe_ffn returns a localai.moe.sum node in place of the MUL, VIEW and ADD nodes of the weighted sum of the
//     experts (hook H9). Those nodes are then never made; the sum is one node.
//   - build_hc_combine of the feed-forward block (hook H10) finds block_out = sum + shexp * sigmoid(g) and emits one
//     localai.ffn.post node in place of the shared-expert tail and the localai.hc.post node. When the sum is a
//     localai.moe.sum node, localai.ffn.post reads its inputs and does the sum too (the reduce form), and the
//     localai.moe.sum node is not in the graph.
// Each function returns null before it makes a node of the graph when one precondition fails, in a fixed order: the
// switch, the model and the layer, the shapes, the localai.hc.post node it stands for, the device (through the backend,
// the proc address ggml_backend_localai_ext_allowed).

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstring>

typedef bool (*localai_ext_ffn_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

// the switch, the model, a layer of the trunk with no adapter and no Hadamard fold, real weights
static bool localai_ext_ffn_post_wanted(const llm_graph_context & g, const int il) {
    return localai_ext::ffn_post_mode() != 0 && g.model.arch == LLM_ARCH_QWEN4EXP && il >= 0 && il < g.n_layer &&
        g.hdmd == nullptr && (g.loras == nullptr || g.loras->empty()) && !g.model.no_alloc();
}

// does the backend of the layer take this node
static bool localai_ext_ffn_ask(const llm_graph_context & g, const int il, const ggml_tensor * node) {
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return false;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_ffn_allowed_fn allowed = reg ? (localai_ext_ffn_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    return allowed != nullptr && allowed(dev, node);
}

static bool localai_ext_is_f32_rows(const ggml_tensor * t, const int64_t ne0, const int64_t ne1, const int64_t ne2) {
    return t != nullptr && t->type == GGML_TYPE_F32 && t->ne[0] == ne0 && t->ne[1] == ne1 && t->ne[2] == ne2 && t->ne[3] == 1;
}

ggml_tensor * localai_ext_build_moe_sum(const llm_graph_context & g, ggml_tensor * weighted, const int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    if (!localai_ext_ffn_post_wanted(g, il) || weighted == nullptr || weighted->op != GGML_OP_MUL) {
        return nullptr;
    }
    // weighted = MUL(x, weights), x the products [n_embd, k, T] or MUL(products, expert scale), the forms of the upstream fusion
    ggml_tensor * x       = weighted->src[0];
    ggml_tensor * weights = weighted->src[1];
    if (x == nullptr || weights == nullptr) {
        return nullptr;
    }
    const int64_t n_embd = x->ne[0], k = x->ne[1], T = x->ne[2];
    if (!localai_ext_is_f32_rows(x, n_embd, k, T) || !localai_ext_is_f32_rows(weights, 1, k, T) || !localai_ext_is_f32_rows(weighted, n_embd, k, T)) {
        return nullptr;
    }
    // the upstream sum adds the first n_expert_used(il) products; the node adds all of them, so the two must agree
    if (k < 2 || k > LOCALAI_EXT_MOE_SUM_MAX_K || k != (int64_t) g.hparams.n_expert_used(il) || T < 32) {
        return nullptr;
    }
    ggml_tensor * experts = x;
    ggml_tensor * scale   = nullptr;
    if (x->op == GGML_OP_MUL && localai_ext_is_f32_rows(x->src[0], n_embd, k, T) && localai_ext_is_f32_rows(x->src[1], 1, k, T)) {
        experts = x->src[0];
        scale   = x->src[1];
    }
    ggml_tensor * node = localai_ext_moe_sum_new(g.ctx0, experts, weights, scale);
    if (!localai_ext_ffn_ask(g, il, node)) {
        return nullptr;
    }
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("localai ext: localai.moe.sum used (the weighted sum of the experts as one node)\n");
    }
    return node;
}

ggml_tensor * localai_ext_build_ffn_post(const llm_graph_context & g, ggml_tensor * residual, ggml_tensor * block_out,
        ggml_tensor * inject, const int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    // 1. the switch, the model, the layer
    if (!localai_ext_ffn_post_wanted(g, il) || residual == nullptr || block_out == nullptr || inject == nullptr) {
        return nullptr;
    }
    // 2. block_out = ADD(sum, MUL(shexp, SIGMOID(g))), the end of build_layer_ffn of qwen4exp, either order of the operands
    if (block_out->op != GGML_OP_ADD) {
        return nullptr;
    }
    const int64_t n_embd = block_out->ne[0], T = block_out->ne[1];
    const auto is_tail = [](const ggml_tensor * t) {
        return t != nullptr && t->op == GGML_OP_MUL &&
            ((t->src[1] != nullptr && t->src[1]->op == GGML_OP_UNARY && ggml_get_unary_op(t->src[1]) == GGML_UNARY_OP_SIGMOID) ||
             (t->src[0] != nullptr && t->src[0]->op == GGML_OP_UNARY && ggml_get_unary_op(t->src[0]) == GGML_UNARY_OP_SIGMOID));
    };
    ggml_tensor * mul = is_tail(block_out->src[1]) ? block_out->src[1] : is_tail(block_out->src[0]) ? block_out->src[0] : nullptr;
    if (mul == nullptr) {
        return nullptr;
    }
    ggml_tensor * sum   = mul == block_out->src[1] ? block_out->src[0] : block_out->src[1];
    const bool sig_second = mul->src[1]->op == GGML_OP_UNARY && ggml_get_unary_op(mul->src[1]) == GGML_UNARY_OP_SIGMOID;
    ggml_tensor * sig   = sig_second ? mul->src[1] : mul->src[0];
    ggml_tensor * shexp = sig_second ? mul->src[0] : mul->src[1];
    ggml_tensor * gate  = sig->src[0];
    if (!localai_ext_is_f32_rows(block_out, n_embd, T, 1) || !localai_ext_is_f32_rows(sum, n_embd, T, 1) || !localai_ext_is_f32_rows(shexp, n_embd, T, 1) ||
            !localai_ext_is_f32_rows(gate, 1, T, 1) || !localai_ext_is_f32_rows(sig, 1, T, 1) || !ggml_is_contiguous(gate)) {
        return nullptr;
    }
    // 3. the localai.hc.post node this one stands for: its switch, its rows and its device decide the type of the result
    ggml_tensor * post = nullptr;
    if (!localai_ext_build_hc_post_node(g, residual, block_out, inject, il, &post) || post == nullptr) {
        return nullptr;
    }
    const char * post_id = localai_ext_op_id(post);
    if (post_id == nullptr || strcmp(post_id, LOCALAI_EXT_OP_HC_POST) != 0) {
        return post;
    }
    const localai_ext_params pp = localai_ext_get_params(post);
    // 4. the form: the sum as a localai.moe.sum node is done inside the node, any other sum is read
    const char * sum_id = localai_ext_op_id(sum);
    const bool reduce = sum_id != nullptr && strcmp(sum_id, LOCALAI_EXT_OP_MOE_SUM) == 0;
    ggml_tensor * node = reduce ?
        localai_ext_ffn_post_new(g.ctx0, sum->src[0], post->src[1], post->src[2], shexp, gate, sum->src[1], sum->src[2], pp.scale, pp.variant, post->type) :
        localai_ext_ffn_post_new(g.ctx0, sum, post->src[1], post->src[2], shexp, gate, nullptr, nullptr, pp.scale, pp.variant, post->type);
    // 5. the device. A refusal keeps the localai.hc.post node, which is what the next hook of build_hc_combine makes.
    // Either node takes its linked form when the next mix reads it (localai-ext-hc-link.cpp).
    if (!localai_ext_ffn_ask(g, il, node)) {
        return localai_ext_build_hc_link(g, post, inject, il);
    }
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("localai ext: localai.ffn.post used (%s form, rows written as %s)\n", reduce ? "reduce" : "sum", ggml_type_name(post->type));
    }
    return localai_ext_build_hc_link(g, node, inject, il);
}
