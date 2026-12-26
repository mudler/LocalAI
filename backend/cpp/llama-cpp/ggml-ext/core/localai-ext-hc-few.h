// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the mix of the hyper-connection streams of Qwen4 (localai.hc.pre, see localai-ext-ops.h) for a
// decoding step of one token or the verification of a few drafted tokens, 1 to 16 tokens, as one node. Included at the
// end of localai-ext-ops.h. Public ggml.h API only.
//
//   xn     = rms_norm(x) * w_norm                                 [n_embd, hc, T]
//   lo     = silu(mul_mat(w_down, xn) / hc)                       [n_lo, T]
//   mixed  = dsv4_hc_pre_gated(xn, mul_mat(w_up, lo), 1/hc)       [n_embd, T]
//   inject = mul_mat(w_inject, xn) / hc                           [hc, T]
//
// The sources, the parameters and the packed result (mixed, then inject) are the ones of localai.hc.pre, and so is the
// CPU reference. The split layout only (w_down and w_inject are two tensors, the public NVFP4 file of Qwen4-35B-A3B).
//
// Exactness class: EXACT. Each value has the expressions of the upstream kernel it replaces, in the same order: the
// matmuls of w_down and w_inject are the upstream matmul kernels on one q8_1 image of xn, and the gate kernel for a Q8_0
// w_up of 256 columns has the lane order of the upstream mat-vec. The output has the bits of the upstream nodes at every
// width. Behind LLAMA_LOCALAI_EXT_HC_FEW.

#pragma once

#include "ggml.h"

#include <cstdlib>

#define LOCALAI_EXT_OP_HC_FEW "localai.hc.few"

// the most tokens of a step for which the model builder emits the node (a prompt batch of 32 tokens or more takes
// localai.hc.pre)
#define LOCALAI_EXT_HC_FEW_MAX_TOKENS 16

static inline ggml_tensor * localai_ext_hc_few_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, float eps, int flags) {
    return localai_ext_hc_mix_new(ctx, LOCALAI_EXT_OP_HC_FEW, x, w_norm, w_down, w_up, w_inject, eps, flags);
}

namespace localai_ext {
// The switch of localai.hc.few: LLAMA_LOCALAI_EXT_HC_FEW, 0 the upstream nodes, 1 on for every NVIDIA GPU, unset
// Automatic: on for the devices where it was measured (localai_ext_hc_few_auto_device in localai-ext-hc-few.cu). The
// model option localai_ext_hc_few writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int hc_few_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HC_FEW");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
