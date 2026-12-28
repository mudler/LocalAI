// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the activation and the down product of the routed experts of a MoE block whose experts have
// no gate (a squared ReLU, optionally behind a tanh soft cap), as one node. Included at the end of localai-ext-ops.h.
// Public ggml.h API only.
//
// Upstream, a prompt batch computes the up product of the experts (MUL_MAT_ID, F32 [n_ff, k, T]), then the activation as
// its own kernel (F32 in, F32 out: the hidden rows are read and written once more), then the down MUL_MAT_ID, whose MMQ
// path reads the hidden rows a third time to quantise them (to the q8_1 tiles of MMQ, or to the FP4 tiles of the native
// FP4 product on Blackwell). With n_ff = 4096 and k = 10 the hidden rows are 160 KiB per token in F32, so the two extra
// passes are a large part of the expert time of a prompt. localai.moe.down runs the down product through the same MMQ
// code and computes the activation inside its quantiser: the hidden rows are read once, as F32, and the activated rows
// are never written.
//
//   h      = act(x)                                  x [n_ff, k, T] F32, the up product
//   out[k] = mul_mat(w_down[e], h[k])                e = ids[k, t], out [n_embd, k, T] F32 (what MUL_MAT_ID returns)
//
//   act, LOCALAI_EXT_MOE_DOWN_ACT_RELU2:    r = max(x, 0), h = r*r
//   act, LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP:  v = tanh(x*scale)*cap, r = max(v, 0), h = r*r
//
// The weighted sum of the experts stays the upstream nodes after it (and the upstream fusion of that sum still applies).
//
// Exactness class: EXACT. The activation has the float expressions of the upstream kernels in their order (the scale, tanh,
// scale, relu and sqr nodes, or the fused kernel of patch 0154), the quantiser has the expressions of quantize_mmq_q8_1
// and quantize_mmq_mxfp4, and the product is the upstream MMQ code with the same tiles. The test LOCALAI_MOE_DOWN_EXACT
// puts the node and the upstream nodes in one graph and compares the bits.
//
// Generic in the model: any MoE block with a squared ReLU and no gate, and any weight type the MMQ path of MUL_MAT_ID
// takes (q8_1 tiles), plus MXFP4 with the native FP4 tiles. Behind LLAMA_LOCALAI_EXT_MOE_DOWN.

#pragma once

#include "ggml.h"

#include <cstdlib>

#define LOCALAI_EXT_OP_MOE_DOWN "localai.moe.down"

// flags of localai.moe.down
#define LOCALAI_EXT_MOE_DOWN_FORCE 1 // the switch is 1, or a test: every NVIDIA GPU

// the activation of the node (localai_ext_params.n_lo)
#define LOCALAI_EXT_MOE_DOWN_ACT_RELU2   0
#define LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP 1

namespace localai_ext {
// The switch of localai.moe.down: LLAMA_LOCALAI_EXT_MOE_DOWN, 0 the upstream nodes, 1 on for every NVIDIA GPU, unset
// Automatic: on for the devices of the rule auto_ext_moe_down (device_rules.h). The model option localai_ext_moe_down
// writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int moe_down_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_DOWN");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext

// localai.moe.down: x [n_ff, k, T] F32 contiguous (the up product of the experts), w_down [n_ff, n_embd, n_expert],
// ids [k, T] I32 (a view of the top-k rows is fine). act, scale and cap as above (scale and cap are read for
// LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP only). prec_src1 and prec_acc are the precision hints of the upstream MUL_MAT_ID
// (ggml_prec values), so the product reads its input with the same precision. Result [n_embd, k, T] F32.
static inline ggml_tensor * localai_ext_moe_down_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * w_down, ggml_tensor * ids,
        int act, float scale, float cap, int prec_src1, int prec_acc, int flags) {
    ggml_tensor * args[3] = { x, w_down, ids };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, w_down->ne[1], ids->ne[0], ids->ne[1], 1, args, 3,
            nullptr, 1, (void *) LOCALAI_EXT_OP_MOE_DOWN);

    localai_ext_params p = {};
    p.version  = LOCALAI_EXT_PARAMS_VERSION;
    p.variant  = 0;
    p.flags    = flags;
    p.n_lo     = act;
    p.scale    = scale;
    p.eps      = cap;
    p.spare[0] = prec_src1;
    p.spare[1] = prec_acc;
    localai_ext_set_params(out, p);
    return out;
}
