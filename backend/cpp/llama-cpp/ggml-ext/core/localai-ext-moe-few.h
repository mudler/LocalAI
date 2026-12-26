// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the routed experts of a MoE block for a step of 1 to 16 tokens (a decoding step, or the
// verification of a few drafted tokens) as one node. Included at the end of localai-ext-ops.h. Public ggml.h API only.
//
// For one token the upstream CUDA graph of the experts is five kernels: the input to Q8_1, the fused gate/up/SwiGLU
// mat-vec of the k experts, the hidden values to Q8_1, the down mat-vec of the k experts, the weighted sum. For 2 to 8
// tokens it is the same five kernels with the multi-token mat-vec, which reads the weights of an expert once for every
// token that uses it. localai.moe.few is three kernels: a prologue (the input to Q8_1 and the list of the distinct experts
// of the step); gate/up/SwiGLU with the conversion of the hidden values to Q8_1 in it, where a CUDA block reads and
// decodes the rows of one expert once for all the tokens of the step that use it; and down with the weighted sum in it.
//
//   gate[k] = scale_gate[e] * mul_mat(w_gate[e], x)     e = ids[k, t], x [n_embd, T]
//   up[k]   = scale_up[e]   * mul_mat(w_up[e],   x)
//   h[k]    = silu(gate[k]) * up[k]                     [n_ff]
//   out     = sum over k of (scale_down[e] * mul_mat(w_down[e], h[k])) * weights[k, t]     [n_embd, T]
//
// Both matmuls read their input as Q8_1, as the upstream mat-vec does. A slot with a negative id adds a zero product.
//
// Exactness class: EXACT. Each value of a token has the expressions of the upstream mat-vec kernels for one token in
// their order (the lane order of the one-warp geometry of patch 0149, which has the bits of the upstream geometry), and
// the sum has the expressions of moe_weighted_reduction. The result of a token does not depend on the other tokens of
// the step, so a token has the same bits in a step of 1 token and in a verification step of up to 16 tokens.
//
// The node is generic in the model family through its parameters: the activation (only SwiGLU now, the one of Qwen4)
// and the shapes. Rows of up to 2048 values for both matmuls (the shapes where the one-warp order is the upstream order).
// Behind LLAMA_LOCALAI_EXT_MOE_FEW.

#pragma once

#include "ggml.h"

#include <cstdlib>

#define LOCALAI_EXT_OP_MOE_FEW "localai.moe.few"

// flags of localai.moe.few
#define LOCALAI_EXT_MOE_FEW_FORCE  1 // the switch is 1, or a test: every NVIDIA GPU
#define LOCALAI_EXT_MOE_FEW_SCALES 2 // src[6..8] are the F32 scales of the gate, up and down experts ([n_expert])

// the activation of the node (localai_ext_params.n_lo)
#define LOCALAI_EXT_MOE_FEW_ACT_SWIGLU 0

// the most tokens of a step, and the longest row of both matmuls
#define LOCALAI_EXT_MOE_FEW_MAX_TOKENS  16
// the most tokens of a step for which the model builder emits the node: up to 8 tokens the upstream graph runs the
// mat-vec kernels whose sums the node keeps, so the output is bit-identical. From 9 tokens the upstream graph runs
// MMQ, which adds in another order; there the node was not faster (Jetson Thor, 16 tokens: 1% faster) and would change
// the output, so the builder keeps the upstream nodes. The kernels take up to LOCALAI_EXT_MOE_FEW_MAX_TOKENS.
#define LOCALAI_EXT_MOE_FEW_MAX_BUILD_TOKENS 8
#define LOCALAI_EXT_MOE_FEW_MAX_K       15 // the bound of the upstream fusion of the weighted sum, whose order the node keeps
#define LOCALAI_EXT_MOE_FEW_MAX_ROW     2048
#define LOCALAI_EXT_MOE_FEW_MAX_EXPERTS 1024 // experts of a layer (the route of a step is built in shared memory)

namespace localai_ext {
// The switch of localai.moe.few: LLAMA_LOCALAI_EXT_MOE_FEW, 0 the upstream nodes, 1 on for every NVIDIA GPU, unset
// Automatic: on for the devices where it was measured (localai_ext_moe_few_auto_device in localai-ext-moe-few.cu). The
// model option localai_ext_moe_few writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int moe_few_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_FEW");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext

// localai.moe.few: x [n_embd, T] F32, ids [k, T] I32 (a view of the top-k rows is fine), weights [1, k, T] F32,
// w_gate and w_up [n_embd, n_ff, n_expert] NVFP4, w_down [n_ff, n_embd, n_expert] NVFP4, the three scales [n_expert]
// F32 or all null. Result [n_embd, T] F32.
static inline ggml_tensor * localai_ext_moe_few_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_gate, ggml_tensor * w_up, ggml_tensor * w_down,
        ggml_tensor * s_gate, ggml_tensor * s_up, ggml_tensor * s_down, int flags) {
    const int64_t n_embd = w_down->ne[1];
    const int64_t T      = ids->ne[1];
    const bool    scales = s_gate != nullptr && s_up != nullptr && s_down != nullptr;

    ggml_tensor * args[9] = { x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, n_embd, T, 1, 1, args, scales ? 9 : 6,
            nullptr, 1, (void *) LOCALAI_EXT_OP_MOE_FEW);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 0;
    p.flags   = flags | (scales ? LOCALAI_EXT_MOE_FEW_SCALES : 0);
    p.n_lo    = LOCALAI_EXT_MOE_FEW_ACT_SWIGLU;
    localai_ext_set_params(out, p);
    return out;
}
