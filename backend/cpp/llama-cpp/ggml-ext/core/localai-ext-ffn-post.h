// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the end of the feed-forward block of a qwen4exp layer as one node. Included at the end of
// localai-ext-ops.h, so every part of the extension sees these ids and constructors. Public ggml.h API only.
//
// The upstream graph after the routed experts of a prompt batch is
//
//   moe    = sum over k of experts[k] * weights[k]                 (MUL, VIEWs and ADDs: the moe_weighted_reduction fusion)
//   block  = moe + shexp * sigmoid(g)                              (SIGMOID, MUL, ADD: the shared-expert tail)
//   out[h] = block * (scale * sigmoid(inject[h])) + residual[h]    (localai.hc.post, for each of the hc streams)
//
// Each step writes a tensor that the next one reads once. localai.ffn.post does the three steps in one pass, so the
// sum and the block output are never written. It has two forms:
//   - sum form: src[0] is the sum of the routed experts as some other node wrote it (localai.moe.fp4, or the upstream
//     nodes): the shared-expert tail and the stream update.
//   - reduce form (LOCALAI_EXT_FFN_POST_REDUCE): src[0] is the [n_embd, k, T] output of the down product of the experts;
//     the node does the weighted sum too.
// localai.moe.sum is the weighted sum alone, with the arithmetic of the moe_weighted_reduction kernel. The model builder
// returns it from build_moe_ffn in place of the MUL, VIEW and ADD nodes; localai.ffn.post then reads its inputs and the
// node itself is not in the graph. Where no localai.ffn.post takes it, it runs as one kernel, as the upstream fusion did.
//
// Exactness class: EXACT for both ops and both forms. Every value is computed with the expressions of the upstream
// kernels in the same order (moe-weighted-reduction.cu, the shexp_tail family of patch 0139, localai.hc.post), so the
// output has the bits of the upstream nodes; with 16-bit rows it has the bits of localai.hc.post variant 1.

#pragma once

#include "ggml.h"

#include <cstdlib>

#define LOCALAI_EXT_OP_MOE_SUM  "localai.moe.sum"
#define LOCALAI_EXT_OP_FFN_POST "localai.ffn.post"

// flags of localai.ffn.post and localai.moe.sum
#define LOCALAI_EXT_FFN_POST_REDUCE 1 // ffn.post: src[0] is [n_embd, k, T], src[5] the router weights [1, k, T]
#define LOCALAI_EXT_FFN_POST_ESCALE 2 // the products have an expert scale [1, k, T]: ffn.post src[6], moe.sum src[2]

// the most experts per token of the weighted sum (the bound of the upstream fusion)
#define LOCALAI_EXT_MOE_SUM_MAX_K 15

namespace localai_ext {
// The switch of localai.ffn.post and localai.moe.sum: LLAMA_LOCALAI_EXT_FFN_POST, 0 the upstream nodes, 1 on for every
// NVIDIA GPU, unset Automatic: on for the devices where it was measured (localai_ext_ffn_post_auto_device in
// localai-ext-ffn-post.cu). The node only replaces a localai.hc.post node, so it does nothing where that node is not
// used. The model option localai_ext_ffn_post writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int ffn_post_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_FFN_POST");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext

// localai.moe.sum: out[:, t] = sum over k of (experts[:, k, t] * scale[k, t]) * weights[k, t], in the order of k.
// experts [n_embd, k, T] F32, weights [1, k, T] F32, scale [1, k, T] F32 or null; out [n_embd, T] F32.
static inline ggml_tensor * localai_ext_moe_sum_new(ggml_context * ctx, ggml_tensor * experts, ggml_tensor * weights, ggml_tensor * scale) {
    ggml_tensor * args[3] = { experts, weights, scale };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, experts->ne[0], experts->ne[2], 1, 1, args, scale ? 3 : 2,
            nullptr, 1, (void *) LOCALAI_EXT_OP_MOE_SUM);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.flags   = scale ? LOCALAI_EXT_FFN_POST_ESCALE : 0;
    p.n_lo    = (int32_t) experts->ne[1];
    localai_ext_set_params(out, p);
    return out;
}

// localai.ffn.post: the stream update of build_hc_combine for the feed-forward block, with the shared-expert tail and,
// in the reduce form, the weighted sum of the experts.
//   sum form:    base = moe [n_embd, T]
//   reduce form: base = experts [n_embd, k, T], weights [1, k, T], scale [1, k, T] or null
// residual [n_embd, hc, T] (F32 or 16-bit rows), inject [hc, T], shexp [n_embd, T], g [1, T] (the gate logits of the
// shared expert); the result has the type row_type, `scale_hc` and `variant` are the ones of the localai.hc.post node
// this node stands for.
static inline ggml_tensor * localai_ext_ffn_post_new(ggml_context * ctx, ggml_tensor * base, ggml_tensor * residual, ggml_tensor * inject,
        ggml_tensor * shexp, ggml_tensor * g, ggml_tensor * weights, ggml_tensor * scale, float scale_hc, int variant, ggml_type row_type) {
    const bool reduce = weights != nullptr;
    ggml_tensor * args[7] = { base, residual, inject, shexp, g, weights, scale };
    const int n_args = !reduce ? 5 : scale ? 7 : 6;
    ggml_tensor * out = ggml_custom_4d(ctx, row_type, residual->ne[0], residual->ne[1], residual->ne[2], 1, args, n_args,
            nullptr, 1, (void *) LOCALAI_EXT_OP_FFN_POST);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = variant;
    p.flags   = (reduce ? LOCALAI_EXT_FFN_POST_REDUCE : 0) | (reduce && scale ? LOCALAI_EXT_FFN_POST_ESCALE : 0);
    p.scale   = scale_hc;
    p.n_lo    = reduce ? (int32_t) base->ne[1] : 0;
    localai_ext_set_params(out, p);
    return out;
}
