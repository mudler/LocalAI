// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the op ids, their op_params layout and the graph constructors.
// Included by the CUDA part, the CPU reference, the model builder and the test cases, so it
// uses the public ggml.h API only (no ggml-impl.h, no backend header).
//
// An op is an upstream "internal op": a GGML_OP_CUSTOM node without a function, whose
// userdata is the id below (ggml_custom_4d). Its parameters sit in op_params from
// GGML_INTERNAL_OP_PARAMS (8 int32 slots), laid out as localai_ext_params.

#pragma once

#include "ggml.h"

#include <cstdint>
#include <cstring>

#define LOCALAI_EXT_OP_HC_PRE "localai.hc.pre"

#define LOCALAI_EXT_PARAMS_VERSION 1

// flags of localai.hc.pre
#define LOCALAI_EXT_HC_PRE_SPLIT 1 // the hc_down and hc_inject weights are two tensors (src[4] is hc_inject)
#define LOCALAI_EXT_HC_PRE_FORCE 2 // the switch was forced on: skip the automatic per-device choice

// the 8 int32 slots of an op that follow GGML_INTERNAL_OP_PARAMS
struct localai_ext_params {
    int32_t version; // LOCALAI_EXT_PARAMS_VERSION
    int32_t variant; // 0 = the exact kernel; other values are numerics variants and need their own switch
    int32_t flags;
    float   eps;     // hc.pre: epsilon of the RMS norm
    float   scale;   // hc.pre: 1/hc, the factor of the scale nodes and of the mean over the streams
    int32_t n_lo;    // hc.pre: rows of the low-rank projection (hc_down rows without the inject rows)
    int32_t spare[2];
};
static_assert(sizeof(localai_ext_params) == 8*sizeof(int32_t), "localai_ext_params must fill the 8 slots of an internal op");

static inline localai_ext_params localai_ext_get_params(const ggml_tensor * op) {
    localai_ext_params p;
    memcpy(&p, op->op_params + GGML_INTERNAL_OP_PARAMS, sizeof(p));
    return p;
}

static inline void localai_ext_set_params(ggml_tensor * op, const localai_ext_params & p) {
    memcpy(op->op_params + GGML_INTERNAL_OP_PARAMS, &p, sizeof(p));
}

// the id of a LocalAI op, or NULL (a regular node, or another internal op)
static inline const char * localai_ext_op_id(const ggml_tensor * t) {
    if (t == nullptr || t->op != GGML_OP_CUSTOM) {
        return nullptr;
    }
    struct { ggml_custom_op_t fun; int n_tasks; void * userdata; } p;
    static_assert(sizeof(p) <= GGML_INTERNAL_OP_PARAMS*sizeof(int32_t), "layout of ggml_custom_op_params");
    memcpy(&p, t->op_params, sizeof(p));
    if (p.fun != nullptr || p.userdata == nullptr) {
        return nullptr;
    }
    const char * id = (const char *) p.userdata;
    return strncmp(id, "localai.", 8) == 0 ? id : nullptr;
}

// localai.hc.pre: the mix of the hyper-connection streams of a qwen4exp layer, for a batch of prompt tokens.
//
//   xn      = rms_norm(x) * w_norm                             x [n_embd, hc, T]
//   lo      = silu(mul_mat(w_down, xn) / hc)                   merged: w_down holds the hc_inject rows after the n_lo rows
//   inject  = mul_mat(w_inject, xn) / hc                       split: w_inject is a second tensor
//   gate    = mul_mat(w_up, lo)                                [hc*n_embd, T]
//   mixed   = mean over the streams of xn * sigmoid(gate)
//
// The result is one packed F32 buffer: mixed [n_embd, T], then inject [hc, T] (rule P of the design: both
// views are contiguous, so the consumers that read them are the upstream ones). w_inject is null for the
// merged layout.
static inline ggml_tensor * localai_ext_hc_pre_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, float eps, int flags) {
    const int64_t n_embd = x->ne[0];
    const int64_t hc     = x->ne[1];
    const int64_t T      = x->ne[2];

    ggml_tensor * args[5] = { x, w_norm, w_down, w_up, w_inject };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, (n_embd + hc)*T, 1, 1, 1, args, w_inject ? 5 : 4,
            nullptr, 1, (void *) LOCALAI_EXT_OP_HC_PRE);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 0;
    p.flags   = flags | (w_inject ? LOCALAI_EXT_HC_PRE_SPLIT : 0);
    p.eps     = eps;
    p.scale   = 1.0f/(float) hc;
    p.n_lo    = (int32_t) (w_inject ? w_down->ne[1] : w_down->ne[1] - hc);
    localai_ext_set_params(out, p);
    return out;
}

// the two outputs of localai.hc.pre as contiguous views of the packed result
static inline ggml_tensor * localai_ext_hc_pre_mixed(ggml_context * ctx, ggml_tensor * out, const ggml_tensor * x) {
    const int64_t n_embd = x->ne[0];
    const int64_t T      = x->ne[2];
    return ggml_view_2d(ctx, out, n_embd, T, n_embd*sizeof(float), 0);
}

static inline ggml_tensor * localai_ext_hc_pre_inject(ggml_context * ctx, ggml_tensor * out, const ggml_tensor * x) {
    const int64_t n_embd = x->ne[0];
    const int64_t hc     = x->ne[1];
    const int64_t T      = x->ne[2];
    return ggml_view_2d(ctx, out, hc, T, hc*sizeof(float), n_embd*T*sizeof(float));
}
