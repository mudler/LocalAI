// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: localai.qsa.score, the block scores of the sparse attention of Qwen4 (qwen4exp
// build_qsa_mask) for a prompt batch, and its switch. Uses the parameter block of localai-ext-qsa.h. Included at the end
// of localai-ext-ops.h. Public ggml.h API only.

#pragma once

#include "localai-ext-qsa.h"

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_QSA_SCORE: 0 the upstream kernel, 1 the node on every NVIDIA GPU, unset Automatic: the rule
// auto_ext_qsa_score of device_rules.h. The model option localai_ext_qsa_score writes the variable. Returns
// -1 for unset, 0 or 1. Read once.
static inline int qsa_score_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_QSA_SCORE");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext

// localai.qsa.score: the block scores of the sparse attention of Qwen4 for a prompt batch, in place of
// ggml_lightning_indexer(q, k, w, mask) with 4 heads of 128 and 8 tokens or more (the tile kernel of
// ggml-cuda/lightning-indexer.cu). q F32 [128, 4, T], k F32 or F16 [128, 1, n_pool] (the pooled keys), w F32 [4, T]
// (the head weights), mask F16 [n_pool, T]. Returns F32 [n_pool, T]: for each block and token
//   sum over the heads h of max(q_h . half(k), 0) * w_h, plus the mask
// with the products of each head summed over the dimensions in their order, as the tile kernel does, so a score has the
// bits of the upstream one. A score whose whole tile of blocks and tokens is masked is -inf without its products: the
// upstream score is then -inf too (NaN only when an input is not finite), and the selection does not keep it either way.
//
// Exactness class: EXACT (test LOCALAI_QSA_SCORE_EXACT). Behind LLAMA_LOCALAI_EXT_QSA_SCORE.
#define LOCALAI_EXT_OP_QSA_SCORE "localai.qsa.score"

static inline ggml_tensor * localai_ext_qsa_score_new(ggml_context * ctx, ggml_tensor * q, ggml_tensor * k,
        ggml_tensor * w, ggml_tensor * mask, int flags) {
    ggml_tensor * args[4] = { q, k, w, mask };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, k->ne[2], q->ne[2], 1, 1, args, 4,
            nullptr, GGML_N_TASKS_MAX, const_cast<char *>(LOCALAI_EXT_OP_QSA_SCORE));
    localai_ext_qsa_params p = {};
    p.version = 1;
    p.flags   = flags;
    memcpy(out->op_params + GGML_INTERNAL_OP_PARAMS, &p, sizeof(p));
    return out;
}
