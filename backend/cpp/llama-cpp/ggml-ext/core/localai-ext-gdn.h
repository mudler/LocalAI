// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: the convolution, the norm of q and k and the prepare packets of a gated delta net layer in one kernel, with no
// F32 rows between them, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0 (an idea only, no code of it).
//
// LocalAI ggml extension: the prompt chain of a gated delta net (GDN) layer of Qwen4 (localai.gdn), from the raw qkv rows
// to the core output, as one node. Included at the end of localai-ext-ops.h. Public ggml.h API only.
//
//   window  = conv state rows of the ubatch                         [3, C, S]       C = 2 H_k 128 + H 128 channels
//   conv    = silu(ssm_conv(concat(window, x^T), w))               [C, T, S]       x: the qkv rows, w: [4, C]
//   q, k    = scale(rms_norm(view(conv), eps), qk_scale)           [128, H_k, T, S] (the l2 norm of the model graph)
//   v       = view(conv)                                           [128, H, T, S]
//   out     = gated_delta_net(q, k, v, g, beta, s)                 [128, H, T, S]
//   store   = the last three columns of concat(window, x^T)        written into src[2] (the conv cell of the cache)
//   state   = the final state of the recurrence                    written into src[7] (the state cell of the cache)
//
// Sources: [0] x, [1] the window rows, [2] the conv cell, [3] w, [4] g [1, H, T, S], [5] beta [1, H, T, S], [6] the state
// rows [128, 128, H, S], [7] the state cell. The node writes its two cells in place (the upstream graph copies into the
// same cells), so the cells must be tensors of the cache on the device of the layer. The result is the core output only.
//
// Exactness class: EXACT against the upstream nodes on a device where they run the kernels of 0109 (the convolution) and
// 0128 (the recurrence): each value has the expressions of the kernel it replaces, in the same order, and the BF16 value
// rows are rounded with the instruction the recurrence uses. Behind LLAMA_LOCALAI_EXT_GDN.

#pragma once

#include "ggml.h"

#include <cmath>
#include <cstdlib>

#define LOCALAI_EXT_OP_GDN "localai.gdn"

// flags of localai.gdn
#define LOCALAI_EXT_GDN_FORCE 1 // the switch was forced on, or a test: skip the automatic per-device choice

// the prompt batches for which the model builder emits the node: the range of the convolution kernel of 0109
#define LOCALAI_EXT_GDN_MIN_TOKENS 512
#define LOCALAI_EXT_GDN_MAX_TOKENS 16384
#define LOCALAI_EXT_GDN_MAX_SEQS   4

// eps: the epsilon of the norm of q and k as the model passes it to RMS_NORM (eps/128 for the l2 norm), qk_scale the
// factor after it (1/sqrt(128))
static inline ggml_tensor * localai_ext_gdn_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * window, ggml_tensor * conv_cell,
        ggml_tensor * w, ggml_tensor * g, ggml_tensor * beta, ggml_tensor * state, ggml_tensor * state_cell, float eps, float qk_scale,
        int flags) {
    const int64_t S_v = state->ne[0];
    const int64_t H   = g->ne[1];
    const int64_t T   = g->ne[2];
    const int64_t S   = g->ne[3];

    ggml_tensor * args[8] = { x, window, conv_cell, w, g, beta, state, state_cell };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, S_v, H, T, S, args, 8, nullptr, 1, (void *) LOCALAI_EXT_OP_GDN);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 0;
    p.flags   = flags;
    p.eps     = eps;
    p.scale   = qk_scale;
    localai_ext_set_params(out, p);
    return out;
}

namespace localai_ext {
// The switch of localai.gdn: LLAMA_LOCALAI_EXT_GDN, 0 the upstream nodes, 1 on for every NVIDIA GPU that has the kernels
// (sm_90 and newer), unset Automatic: on for the devices where it was measured (localai_ext_gdn_auto_device in
// localai-ext-gdn.cu). The model option localai_ext_gdn writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int gdn_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_GDN");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}

// The switch of localai.gdn in a context that rolls back drafted tokens by replay (rs_replay, a context with a drafter):
// LLAMA_LOCALAI_EXT_GDN_REPLAY, unset or 1 on, 0 off. On: a prompt batch with no pending token to replay runs the node
// where localai.gdn runs without a drafter. The model option localai_ext_gdn_replay writes the variable. Read once.
static inline bool gdn_replay_on() {
    static const bool on = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_GDN_REPLAY");
        return v == nullptr || *v == '\0' || std::atoi(v) != 0;
    }();
    return on;
}
} // namespace localai_ext
