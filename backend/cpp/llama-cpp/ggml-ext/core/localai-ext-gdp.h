// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the convolution, the norm of q and k and the prepare packets of a delta net layer in one kernel, with no F32 rows
// between them, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// LocalAI ggml extension: the prompt chain of a GDP layer of NemoChonk (localai.gdp), the gated delta net with R = 3
// Householder steps per token, H = 24 q/k heads and H value heads of 128 of which V = 64 columns are live. Included at the
// end of localai-ext-ops.h. Public ggml.h API only. The model graph (build_gdp) runs per layer
//
//   mixed = silu(ssm_conv(concat(window, concat(xq, xk, xv)^T), w))      [C, T, S], C = H (128 (1 + R) + R V)
//   q     = pad(l2_norm(view(mixed)))    zeros at steps 0 .. R-2           [128, H, R T, S]
//   k     = l2_norm(view(mixed))                                          [128, H, R T, S]
//   v     = pad(view(mixed), 128 - V)                                     [128, H, R T, S]
//   g     = pad(g_t) (the gate at step 0), beta of each step              [1, H, R T, S]
//   out   = view(gated_delta_net(q, k, v, g, beta, s)): the V columns of the last step, then a copy    [V H, T S]
//
// The node is that chain as one node; its result is the copy of the live output [V, H, T, S]. Three forms (flags), one per
// step of the plan, all exact:
//   LOCALAI_EXT_GDP_CONV   sources [0] xq [1] xk [2] xv (the projections, F32 [n, T S]), [3] the window rows [3 C, S],
//                          [4] the conv cell [3 C, S], [5] w [4, C], [6] g [H, T, S], [7] beta [R H, T, S], [8] the state
//                          rows [128, 128, H, S], [9] the state cell [128 128 H, S]. The node runs the convolution with its
//                          window and store, the norms, the packets and the recurrence; it writes both cells in place.
//   (none)                 sources [0] mixed (the output of the convolution of the model graph, F32 [C, T, S]), [1] g,
//                          [2] beta, [3] the state rows, [4] the state cell: the norms, the packets and the recurrence; the
//                          recurrence reads the live value columns of mixed (no PAD of v).
//   LOCALAI_EXT_GDP_VPAD   as (none) plus [5] v, the padded value rows [128, H, R, T S] of the model graph (the PAD of v stays).
//
// Exactness class: EXACT against the upstream nodes on a device where they run the kernels of 0322 (the convolution) and
// 0128 with 0320 (the recurrence): each value has the expressions of the kernel it replaces, in the same order, and the
// BF16 rows are rounded with the instruction the upstream kernels use. Behind LLAMA_LOCALAI_EXT_GDP.

#pragma once

#include "ggml.h"

#include <cstdlib>

#define LOCALAI_EXT_OP_GDP "localai.gdp"

// flags of localai.gdp
#define LOCALAI_EXT_GDP_FORCE 1 // the switch was forced on, or a test: skip the automatic per-device choice
#define LOCALAI_EXT_GDP_CONV  2 // the node reads the projections and runs the convolution
#define LOCALAI_EXT_GDP_VPAD  4 // the node reads the padded value rows of the model graph

// the layout the kernels take
#define LOCALAI_EXT_GDP_D     128
#define LOCALAI_EXT_GDP_STEPS 3
#define LOCALAI_EXT_GDP_V     64

// the prompt batches for which the model builder emits the node (the range of localai.gdn)
#define LOCALAI_EXT_GDP_MIN_TOKENS 512
#define LOCALAI_EXT_GDP_MAX_TOKENS 16384
#define LOCALAI_EXT_GDP_MAX_SEQS   4

// g [H, T, S], beta [R H, T, S]; eps: the epsilon of the norm of q and k as the model passes it to RMS_NORM (eps/128 for
// the l2 norm), qk_scale the factor after it (1/sqrt(128)). V: the live value columns.
static inline ggml_tensor * localai_ext_gdp_node(ggml_context * ctx, ggml_tensor ** args, int n_args, int64_t V, int64_t H,
        int64_t T, int64_t S, float eps, float qk_scale, int flags) {
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, V, H, T, S, args, n_args, nullptr, 1, (void *) LOCALAI_EXT_OP_GDP);
    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 0;
    p.flags   = flags;
    p.eps     = eps;
    p.scale   = qk_scale;
    localai_ext_set_params(out, p);
    return out;
}

// the full chain (LOCALAI_EXT_GDP_CONV): xq [128 H, T S], xk [128 R H, T S], xv [R V H, T S]; gb [(1 + R) H, T, S] the gates,
// g then beta (one tensor: a node has at most 9 sources, GGML_MAX_SRC - 1)
static inline ggml_tensor * localai_ext_gdp_conv_new(ggml_context * ctx, ggml_tensor * xq, ggml_tensor * xk, ggml_tensor * xv,
        ggml_tensor * window, ggml_tensor * conv_cell, ggml_tensor * w, ggml_tensor * gb, ggml_tensor * state,
        ggml_tensor * state_cell, float eps, float qk_scale, int flags) {
    ggml_tensor * args[9] = { xq, xk, xv, window, conv_cell, w, gb, state, state_cell };
    const int64_t H = xq->ne[0] / LOCALAI_EXT_GDP_D;
    const int64_t R = gb->ne[0] / H - 1;
    return localai_ext_gdp_node(ctx, args, 9, xv->ne[0] / (R * H), H, gb->ne[1], gb->ne[2], eps, qk_scale,
            flags | LOCALAI_EXT_GDP_CONV);
}

// the chain after the convolution of the model graph: mixed [C, T, S]; v_pad the padded value rows or null
static inline ggml_tensor * localai_ext_gdp_mixed_new(ggml_context * ctx, ggml_tensor * mixed, ggml_tensor * g, ggml_tensor * beta,
        ggml_tensor * state, ggml_tensor * state_cell, ggml_tensor * v_pad, int64_t V, float eps, float qk_scale, int flags) {
    ggml_tensor * args[6] = { mixed, g, beta, state, state_cell, v_pad };
    return localai_ext_gdp_node(ctx, args, v_pad ? 6 : 5, V, g->ne[0], g->ne[1], g->ne[2], eps, qk_scale,
            (flags & ~LOCALAI_EXT_GDP_CONV) | (v_pad ? LOCALAI_EXT_GDP_VPAD : 0));
}

namespace localai_ext {
// The switch of localai.gdp: LLAMA_LOCALAI_EXT_GDP, 0 the upstream nodes, 1 on for every NVIDIA GPU that has the kernels
// (sm_90 and newer), unset Automatic: where localai.gdn is automatic (the rule auto_ext_gdn) and the kernels it stands for
// run. Returns -1 for unset, 0 or 1. Read once.
static inline int gdp_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_GDP");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}

// Development selector of the form of localai.gdp, to measure each step of the plan: LLAMA_LOCALAI_EXT_GDP_FORM, 3 (unset)
// the full chain, 2 the chain after the convolution of the model graph, 1 the same with the padded value rows. All forms
// give the same bits.
static inline int gdp_form() {
    static const int form = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_GDP_FORM");
        const int f = v == nullptr || *v == '\0' ? 3 : std::atoi(v);
        return f >= 1 && f <= 3 ? f : 3;
    }();
    return form;
}
} // namespace localai_ext
