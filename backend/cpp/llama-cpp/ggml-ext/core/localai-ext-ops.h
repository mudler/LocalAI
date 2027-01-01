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

#define LOCALAI_EXT_OP_HC_PRE   "localai.hc.pre"
#define LOCALAI_EXT_OP_HC_POST  "localai.hc.post"
#define LOCALAI_EXT_OP_SM_READ  "localai.sm.read"
#define LOCALAI_EXT_OP_SM_WRITE "localai.sm.write"
#define LOCALAI_EXT_OP_MOE_FP4  "localai.moe.fp4"

// The 16-bit row format: IEEE half precision (GGML_TYPE_F16). A tensor of rows (a residual stream, an activation) that
// one extension op writes and another reads can have this type in place of F32, so both move half the bytes. The writer
// rounds to nearest and saturates at the largest half (65504), so a large value never becomes an infinity. Ops that take
// rows read either type; variant 1 of an op is the one that reads or writes 16-bit rows (a numerics variant).
#define LOCALAI_EXT_ROW16_TYPE GGML_TYPE_F16
#define LOCALAI_EXT_ROW16_MAX  65504.0f

// the most streams localai.sm.read and localai.sm.write take
#define LOCALAI_EXT_SM_MAX_STREAMS 8

#define LOCALAI_EXT_PARAMS_VERSION 1

// flags of localai.hc.pre
#define LOCALAI_EXT_HC_PRE_SPLIT 1 // the hc_down and hc_inject weights are two tensors (src[4] is hc_inject)
#define LOCALAI_EXT_HC_PRE_FORCE 2 // the switch was forced on: skip the automatic per-device choice

// flags of localai.moe.fp4
#define LOCALAI_EXT_MOE_FP4_FORCE  1 // the switch is 2, or a test: every device that has the kernel, no half-of-memory rule
#define LOCALAI_EXT_MOE_FP4_SCALES 2 // src[6..8] are the F32 scales of the gate, up and down experts
#define LOCALAI_EXT_MOE_FP4_JOBS   8 // the down kernel takes its first tile (128 values of a step) also where the second one fits: tests and measurement
#define LOCALAI_EXT_MOE_FP4_EXACT  4 // tests only: the CPU reference does not quantise the activations (the CUDA op ignores it)
#define LOCALAI_EXT_MOE_FP4_NOGATE 16 // MXFP4 experts with no gate (localai_ext_moe_mxfp4_new): src[3] and src[4] are both the up weights
#define LOCALAI_EXT_MOE_FP4_SOFTCAP 32 // with NOGATE: the squared ReLU has the soft cap of eps and scale (see localai_ext_moe_mxfp4_new)
#define LOCALAI_EXT_MOE_FP4_FIT    64 // without the half-of-memory rule (the MXFP4 form takes its copy layer by layer, with 8 GiB to spare)
// the up tile of the MXFP4 form, bits 8 to 11 of the flags: 0 the switch LLAMA_LOCALAI_EXT_MOE_MXFP4_UP decides, n the
// tile n - 1 (tests and measurement). Every up tile gives the same bits (see ext_moe_up_tiles in localai-ext-moe-fp4.cu).
#define LOCALAI_EXT_MOE_FP4_UP_SHIFT 8
#define LOCALAI_EXT_MOE_FP4_UP_MASK  (15 << LOCALAI_EXT_MOE_FP4_UP_SHIFT)

// the variant of localai.moe.fp4: the sums of the expert products have another order than the upstream nodes
#define LOCALAI_EXT_MOE_FP4_VARIANT 1

// the 8 int32 slots of an op that follow GGML_INTERNAL_OP_PARAMS
struct localai_ext_params {
    int32_t version; // LOCALAI_EXT_PARAMS_VERSION
    int32_t variant; // 0 = the exact kernel; other values are numerics variants and need their own switch (1 = 16-bit rows)
    int32_t flags;
    float   eps;     // hc.pre: epsilon of the RMS norm
    float   scale;   // hc.pre: 1/hc, the factor of the scale nodes and of the mean over the streams; hc.post: the factor of the sigmoid
    int32_t n_lo;    // hc.pre: rows of the low-rank projection (hc_down rows without the inject rows)
    int32_t spare[2]; // moe.fp4: [0] the free memory of the device in MiB as the model builder saw it (0 = not known), [1] the layers of the model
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
//
// localai.hc.few (localai-ext-hc-few.h) is the same mix for a decode or verify step of 1 to 16 tokens: the same sources,
// parameters and packed result, other kernels, and the same CPU reference.
static inline ggml_tensor * localai_ext_hc_mix_new(ggml_context * ctx, const char * op_id, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, float eps, int flags) {
    const int64_t n_embd = x->ne[0];
    const int64_t hc     = x->ne[1];
    const int64_t T      = x->ne[2];

    ggml_tensor * args[5] = { x, w_norm, w_down, w_up, w_inject };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, (n_embd + hc)*T, 1, 1, 1, args, w_inject ? 5 : 4,
            nullptr, 1, (void *) op_id);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = x->type == LOCALAI_EXT_ROW16_TYPE ? 1 : 0; // 16-bit rows in: the streams are read as half precision
    p.flags   = flags | (w_inject ? LOCALAI_EXT_HC_PRE_SPLIT : 0);
    p.eps     = eps;
    p.scale   = 1.0f/(float) hc;
    p.n_lo    = (int32_t) (w_inject ? w_down->ne[1] : w_down->ne[1] - hc);
    localai_ext_set_params(out, p);
    return out;
}

static inline ggml_tensor * localai_ext_hc_pre_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, float eps, int flags) {
    return localai_ext_hc_mix_new(ctx, LOCALAI_EXT_OP_HC_PRE, x, w_norm, w_down, w_up, w_inject, eps, flags);
}

// the two outputs of localai.hc.pre and localai.hc.few as contiguous views of the packed result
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

// true when one operand or the result of an op is a tensor of 16-bit rows
static inline bool localai_ext_is_row16(const ggml_tensor * t) {
    return t != nullptr && t->type == LOCALAI_EXT_ROW16_TYPE;
}

// localai.hc.post: the update of the hyper-connection streams of a qwen4exp layer after a block (build_hc_combine).
//
//   p        = scale * sigmoid(inject)                           inject [hc, T], the raw scatter weights of localai.hc.pre
//   out      = block_out * p + residual                          block_out [n_embd, T], residual and out [n_embd, hc, T]
//
// The residual is F32 or 16-bit rows; the result has the type row_type (F32 or LOCALAI_EXT_ROW16_TYPE). With F32 on both
// sides it is the arithmetic of DSV4_HC_POST with its fused SIGMOID and SCALE; with a 16-bit side it is variant 1.
static inline ggml_tensor * localai_ext_hc_post_new(ggml_context * ctx, ggml_tensor * block_out, ggml_tensor * residual,
        ggml_tensor * inject, float scale, ggml_type row_type) {
    const int64_t n_embd = residual->ne[0];
    const int64_t hc     = residual->ne[1];
    const int64_t T      = residual->ne[2];

    ggml_tensor * args[3] = { block_out, residual, inject };
    ggml_tensor * out = ggml_custom_4d(ctx, row_type, n_embd, hc, T, 1, args, 3, nullptr, 1, (void *) LOCALAI_EXT_OP_HC_POST);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = (row_type == LOCALAI_EXT_ROW16_TYPE || residual->type == LOCALAI_EXT_ROW16_TYPE) ? 1 : 0;
    p.scale   = scale;
    localai_ext_set_params(out, p);
    return out;
}

// localai.sm.read: the weighted sum of the streams of a model that keeps n_stream residual streams per value, stream
// index first (x [n_stream, n], n = n_embd * tokens).
//
//   out[i] = sum over s of w[s] * x[s, i]                         w [n_stream] F32, out [n] F32
//
// x is F32 or 16-bit rows. It replaces MUL_MAT(w, x) of a [n_stream, 1] weight; the sum runs in stream order in F32,
// which is not the order of every matmul kernel, so the node is a numerics variant (variant 1) for both row types.
static inline ggml_tensor * localai_ext_sm_read_new(ggml_context * ctx, ggml_tensor * w, ggml_tensor * x) {
    ggml_tensor * args[2] = { w, x };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, x->ne[1], 1, 1, 1, args, 2, nullptr, 1, (void *) LOCALAI_EXT_OP_SM_READ);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 1;
    localai_ext_set_params(out, p);
    return out;
}

// localai.sm.write: the update of the streams after a block.
//
//   out[d, i] = sum over s of mix[s, d] * x[s, i]  +  w[d] * u[i]   mix [n_stream, n_stream] and w [n_stream] F32, u [n] F32
//
// mix is the weight of MUL_MAT(mix, x): element (s, d) at s + n_stream*d. x is F32 or 16-bit rows, the result has the
// type row_type. It replaces ADD(MUL_MAT(mix, x), MUL_MAT(w, u)); variant 1 as localai.sm.read.
static inline ggml_tensor * localai_ext_sm_write_new(ggml_context * ctx, ggml_tensor * mix, ggml_tensor * w, ggml_tensor * x,
        ggml_tensor * u, ggml_type row_type) {
    ggml_tensor * args[4] = { mix, w, x, u };
    ggml_tensor * out = ggml_custom_4d(ctx, row_type, x->ne[0], x->ne[1], 1, 1, args, 4, nullptr, 1, (void *) LOCALAI_EXT_OP_SM_WRITE);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 1;
    localai_ext_set_params(out, p);
    return out;
}

// localai.moe.fp4: the routed experts of a MoE feed-forward block whose expert weights are NVFP4, for a batch of prompt
// tokens, as one node. It stands for the upstream nodes of build_moe_ffn from the expert input to the sum:
//
//   gate[k] = scale_gate[e] * mul_mat(w_gate[e], x)     e = ids[k, t], x [n_embd, T]
//   up[k]   = scale_up[e]   * mul_mat(w_up[e],   x)
//   h[k]    = silu(gate[k]) * up[k]                     [n_ff]
//   out     = sum over k of weights[k, t] * scale_down[e] * mul_mat(w_down[e], h[k])     [n_embd, T]
//
// A slot with a negative id adds nothing. Both matmuls quantise their input to NVFP4 as the upstream CUDA matmul does
// (one scale per column, the E4M3 scale of 16 values chosen from 5 candidates). The scales are per expert ([n_expert]) or
// one value; null for all three when the weights have none.
static inline ggml_tensor * localai_ext_moe_fp4_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_gate, ggml_tensor * w_up, ggml_tensor * w_down,
        ggml_tensor * s_gate, ggml_tensor * s_up, ggml_tensor * s_down, int flags, int free_mib, int n_layers = 1) {
    const int64_t n_embd = w_down->ne[1];
    const int64_t T      = ids->ne[1];
    const bool    scales = s_gate != nullptr && s_up != nullptr && s_down != nullptr;

    ggml_tensor * args[9] = { x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, n_embd, T, 1, 1, args, scales ? 9 : 6,
            nullptr, 1, (void *) LOCALAI_EXT_OP_MOE_FP4);

    localai_ext_params p = {};
    p.version  = LOCALAI_EXT_PARAMS_VERSION;
    p.variant  = LOCALAI_EXT_MOE_FP4_VARIANT;
    p.flags    = flags | (scales ? LOCALAI_EXT_MOE_FP4_SCALES : 0);
    p.spare[0] = free_mib;
    p.spare[1] = n_layers;
    localai_ext_set_params(out, p);
    return out;
}

// localai.moe.fp4 for MXFP4 expert weights with no gate (NemoChonk Nano): the same node and kernels, with one product
// in front of the activation:
//
//   u[k]   = mul_mat(w_up[e], x)                        e = ids[k, t], x [n_embd, T]
//   h[k]   = r*r, r = max(u[k], 0)                      (softcap false)
//   h[k]   = r*r, r = max(tanh(u[k]*scale)*cap, 0)      (softcap true: build_relu_clamp with limit cap, scale 1/cap)
//   out    = sum over k of weights[k, t] * mul_mat(w_down[e], h[k])     [n_embd, T]
//
// The inputs of both products are quantised to NVFP4 as in localai_ext_moe_fp4_new. The weights are read exactly: the
// planes hold every MXFP4 block with a power-of-two E4M3 scale and one factor per matrix (localai-ext-moe-layout.h).
static inline ggml_tensor * localai_ext_moe_mxfp4_new(ggml_context * ctx, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_up, ggml_tensor * w_down, bool softcap, float scale, float cap, int flags, int free_mib, int n_layers = 1) {
    const int64_t n_embd = w_down->ne[1];
    const int64_t T      = ids->ne[1];

    ggml_tensor * args[6] = { x, ids, weights, w_up, w_up, w_down };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, n_embd, T, 1, 1, args, 6, nullptr, 1, (void *) LOCALAI_EXT_OP_MOE_FP4);

    localai_ext_params p = {};
    p.version  = LOCALAI_EXT_PARAMS_VERSION;
    p.variant  = LOCALAI_EXT_MOE_FP4_VARIANT;
    p.flags    = (flags & ~LOCALAI_EXT_MOE_FP4_SCALES) | LOCALAI_EXT_MOE_FP4_NOGATE | (softcap ? LOCALAI_EXT_MOE_FP4_SOFTCAP : 0);
    p.eps      = softcap ? scale : 1.0f;
    p.scale    = softcap ? cap : 1.0f;
    p.spare[0] = free_mib;
    p.spare[1] = n_layers;
    localai_ext_set_params(out, p);
    return out;
}

#include "localai-ext-ffn-post.h" // localai.moe.sum and localai.ffn.post
#include "localai-ext-moe-few.h"  // localai.moe.few
#include "localai-ext-moe-down.h" // localai.moe.down
#include "localai-ext-hc-few.h"   // localai.hc.few
#include "localai-ext-hc-few-pair.h" // the pair of localai.hc.few
#include "localai-ext-head-screen.h" // localai.head.screen
#include "localai-ext-gdn.h"      // localai.gdn
#include "localai-ext-gdp.h"      // localai.gdp
#include "localai-ext-hc-link.h"  // the linked form of localai.hc.post and localai.ffn.post
#include "localai-ext-qsa.h"     // localai.qsa.pick, localai.qsa.mask
#include "localai-ext-qsa-score.h" // localai.qsa.score
#include "localai-ext-qsa-kv-max.h" // the end of the mask of localai.qsa.mask
#include "localai-ext-q8-few.h"   // one q8_1 image of an input for the matmuls of a short step
#include "localai-ext-hc-few-tr.h"  // the gate kernel of localai.hc.few, its warp sums reduced together
#include "localai-ext-moe-half.h"  // half a warp per row in the MUL_MAT_ID mat-vec of 2 to 8 tokens
#include "localai-ext-moe-tiles.h" // persistent blocks over the expert tiles in use, MUL_MAT_ID matmul of 9 to 32 tokens
