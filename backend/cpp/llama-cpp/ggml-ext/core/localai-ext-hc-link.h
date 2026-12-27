// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the hyper-connection link of qwen4exp. Included at the end of localai-ext-ops.h. Public ggml.h
// API only.
//
// A prompt batch of qwen4exp reads each residual stream three times per half layer: the stream update of the block
// before (localai.hc.post or localai.ffn.post) writes the stream, then the first kernel of the next mix (localai.hc.pre)
// reads it again to normalise it and to write its int8 image, and the gate kernel reads it a third time. The link moves
// the second read into the update: the update has every value of a token in registers when it stores it, so it also
// computes the norm of the next mix and writes the int8 image and the row scales that localai.hc.pre needs. The next
// localai.hc.pre then starts at its matmuls.
//
// The linked form of an update node is the same node (the same id, the same sources, the same parameters) with the flag
// LOCALAI_EXT_POST_LINK, the norm weight of the next mix as one more source and the epsilon of that norm in eps. Its
// result is one buffer of the row type: the stream rows [n_embd, hc, T] first, then the image and the row scales
// (localai_ext_link_layout). The model sees the stream as a view at offset 0 (localai_ext_link_stream). The next
// localai.hc.pre takes the linked node itself as src[5] (flag LOCALAI_EXT_HC_PRE_LINKED): that is the edge of the graph
// that keeps the buffer alive until the image is read, and the only way the image reaches the node. Nothing outside the
// ggml allocator owns memory here.
//
// Exactness class: EXACT. The image and the scales are computed with the expressions of the quantise kernel of
// localai.hc.pre (the arithmetic of rms_norm_f32, the MUL and quantize_mmq_q8_1), in the same order, from the values the
// update stores (after the rounding to 16 bits when the rows are 16-bit). The test LOCALAI_HC_LINK_EXACT puts the linked
// pair and the plain pair in one graph and compares the bits of the stream and of the mix.

#pragma once

#include "ggml.h"

#include <cstddef>
#include <cstdint>
#include <cstdlib>

// flag of localai.hc.post and localai.ffn.post: the linked form (the last source is the norm weight of the next mix)
#define LOCALAI_EXT_POST_LINK 256
// flag of localai.hc.pre: src[5] is a linked update node; the node reads its image and its row scales
#define LOCALAI_EXT_HC_PRE_LINKED 4
// the inject step (LLAMA_LOCALAI_EXT_HC_LINK_INJECT, a numerics variant): the linked update also computes the inject rows
// of the next mix, mul_mat(w_inject, xn) for a Q8_0 w_inject of hc rows, in F32 from the normalised values before they
// are quantised (the weight as stored, its values times the block scale), and localai.hc.pre skips its inject matmul.
// The upstream matmul multiplies int8 weights by int8 activations, so the rows differ in the last bits: the flag on the
// update (its last source is then w_inject, after the norm weight) and on localai.hc.pre
#define LOCALAI_EXT_POST_LINK_INJECT   512
#define LOCALAI_EXT_HC_PRE_LINK_INJECT 8

// the q8_1 image of localai.hc.pre: blocks of 128 values with 4 scales (block_q8_1_mmq, 144 bytes; the CUDA side
// asserts both numbers), and the slack the matmul of the image may read past its end
#define LOCALAI_EXT_LINK_Q8_VALUES 128
#define LOCALAI_EXT_LINK_Q8_BYTES  144
#define LOCALAI_EXT_LINK_Q8_SLACK  65536

namespace localai_ext {
// The switch of the link: LLAMA_LOCALAI_EXT_HC_LINK, 0 the update and the mix as before, 1 on for every NVIDIA GPU where
// the update nodes run, unset Automatic (the rule auto_ext_hc_link of device_rules.h). The model option
// localai_ext_hc_link writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int hc_link_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HC_LINK");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
// The switch of the inject step: LLAMA_LOCALAI_EXT_HC_LINK_INJECT, 1 on where the link runs, 0 or unset off (it changes
// the output; the Maximum level writes 1 where it was measured). The model option localai_ext_hc_link_inject writes it.
static inline bool hc_link_inject_on() {
    static const bool on = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HC_LINK_INJECT");
        return v != nullptr && std::atoi(v) != 0;
    }();
    return on;
}
} // namespace localai_ext

// where the parts of the buffer of a linked update start, in bytes, and its size
struct localai_ext_link_layout {
    size_t image;  // the q8_1 image of the next mix: (hc*n_embd/128)*T blocks, block kb of token t at kb*T + t
    size_t scales; // the row scales of the next norm: [hc, T] F32
    size_t inject; // the inject step: the raw inject rows of the next mix, [hc, T] F32 (before the 1/hc of localai.hc.pre)
    size_t bytes;
};

static inline size_t localai_ext_link_align(const size_t n) {
    return (n + 255) & ~(size_t) 255;
}

static inline localai_ext_link_layout localai_ext_link_layout_of(const int64_t n_embd, const int64_t hc, const int64_t T, const size_t row_bytes) {
    localai_ext_link_layout l;
    l.image  = localai_ext_link_align((size_t) (n_embd*hc*T)*row_bytes);
    l.scales = localai_ext_link_align(l.image + (size_t) (hc*n_embd/LOCALAI_EXT_LINK_Q8_VALUES)*(size_t) T*LOCALAI_EXT_LINK_Q8_BYTES + LOCALAI_EXT_LINK_Q8_SLACK);
    l.inject = localai_ext_link_align(l.scales + (size_t) (hc*T)*sizeof(float));
    l.bytes  = l.inject + (size_t) (hc*T)*sizeof(float);
    return l;
}

// is this node the linked form of an update node, and is its id one the link knows
static inline bool localai_ext_is_linked_post(const ggml_tensor * t) {
    const char * id = localai_ext_op_id(t);
    if (id == nullptr || (strcmp(id, LOCALAI_EXT_OP_HC_POST) != 0 && strcmp(id, LOCALAI_EXT_OP_FFN_POST) != 0)) {
        return false;
    }
    return (localai_ext_get_params(t).flags & LOCALAI_EXT_POST_LINK) != 0;
}

// the number of sources of a node (the leading ones that are set)
static inline int localai_ext_n_src(const ggml_tensor * t) {
    int n = 0;
    while (n < GGML_MAX_SRC && t->src[n] != nullptr) {
        n++;
    }
    return n;
}

static inline bool localai_ext_link_has_inject(const ggml_tensor * t) {
    return (localai_ext_get_params(t).flags & LOCALAI_EXT_POST_LINK_INJECT) != 0;
}

// the norm weight of the next mix in a linked update node (its last source, or the one before w_inject)
static inline const ggml_tensor * localai_ext_link_norm(const ggml_tensor * t) {
    const int n = localai_ext_n_src(t) - (localai_ext_link_has_inject(t) ? 1 : 0);
    return n > 0 ? t->src[n - 1] : nullptr;
}

// the inject weight of the next mix in a linked update node with the inject step, or null
static inline const ggml_tensor * localai_ext_link_inject_w(const ggml_tensor * t) {
    const int n = localai_ext_n_src(t);
    return localai_ext_link_has_inject(t) && n > 1 ? t->src[n - 1] : nullptr;
}

// the linked form of an update node `post` (localai.hc.post or localai.ffn.post, as its constructor made it): the same
// sources plus w_norm, the next mix's [n_embd, hc] norm weight (and w_inject for the inject step, else null), and a
// result of the row type that holds the buffer
static inline ggml_tensor * localai_ext_link_post_new(ggml_context * ctx, const ggml_tensor * post, ggml_tensor * w_norm, const float eps,
        ggml_tensor * w_inject = nullptr) {
    const int64_t n_embd = post->ne[0];
    const int64_t hc     = post->ne[1];
    const int64_t T      = post->ne[2];
    const size_t  rb     = ggml_type_size(post->type);
    const localai_ext_link_layout l = localai_ext_link_layout_of(n_embd, hc, T, rb);

    ggml_tensor * args[GGML_MAX_SRC] = {};
    const int n = localai_ext_n_src(post);
    for (int i = 0; i < n; ++i) {
        args[i] = post->src[i];
    }
    args[n] = w_norm;
    args[n + 1] = w_inject;
    struct { ggml_custom_op_t fun; int n_tasks; void * userdata; } cp;
    memcpy(&cp, post->op_params, sizeof(cp));
    ggml_tensor * out = ggml_custom_4d(ctx, post->type, (int64_t) ((l.bytes + rb - 1)/rb), 1, 1, 1, args, n + (w_inject ? 2 : 1), nullptr, 1, cp.userdata);

    localai_ext_params p = localai_ext_get_params(post);
    p.flags |= LOCALAI_EXT_POST_LINK | (w_inject ? LOCALAI_EXT_POST_LINK_INJECT : 0);
    p.eps    = eps;
    localai_ext_set_params(out, p);
    return out;
}

// the stream rows [n_embd, hc, T] of a linked update node, the tensor the model reads in place of the plain node
static inline ggml_tensor * localai_ext_link_stream(ggml_context * ctx, ggml_tensor * linked, const int64_t n_embd, const int64_t hc, const int64_t T) {
    const size_t rb = ggml_type_size(linked->type);
    return ggml_view_3d(ctx, linked, n_embd, hc, T, n_embd*rb, n_embd*hc*rb, 0);
}

// the linked update node whose stream view is x, or null
static inline ggml_tensor * localai_ext_link_source(const ggml_tensor * x) {
    if (x == nullptr || x->op != GGML_OP_VIEW || x->view_offs != 0 || !localai_ext_is_linked_post(x->view_src)) {
        return nullptr;
    }
    return x->view_src;
}
