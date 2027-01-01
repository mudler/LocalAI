// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
// Idea: a coarse pass over the output head that bounds every logit, and an exact pass only over the rows that can
// still be the largest, comes from Basalt (MIT), https://github.com/jesdga95/basalt, v0.11.0, its int8 head screen
// (an idea only, no code of it). The tensor-core screen of several rows follows the same idea (its i8p_screen_kernel). The bounds, the planes and the exact pass here are our own.
//
// LocalAI ggml extension: the output head of a greedy decoding step as one node, localai.head.screen. Included at the
// end of localai-ext-ops.h. Public ggml.h API only.
//
// A step of 1 to 8 rows that only needs the greedy token of each row (the device greedy pick of patches 0108 and 0220)
// reads the whole Q8_0 output head (248320 rows of 2048 values, 540 MB) to find one row per column. The node reads a
// smaller copy of the head instead, the top bits of each value (the screen planes, made once from the Q8_0 values of the
// file, no new rounding), and gets for every row a lower and an upper bound of its logit. A row whose upper bound is
// below the largest lower bound of its column can not be the largest logit. Only the other rows (a few tens in a
// decoding step) are read in full Q8_0 and get their exact logit, with the sums of the upstream mat-vec kernel; every
// other row gets minus infinity. A step of 2 to 8 rows and the verify rows of speculative decoding (2 to 8 drafted
// tokens of one sequence) take the node with localai_ext_head_screen_rows as well; the exact pass of such a step follows
// the upstream kernel of its width (the mat-vec or the few-row MMQ).
//
//   dst[r, j] = mul_mat(w, x)[r, j]   when row r can hold the largest logit of column j (or of another column)
//             = -inf                   otherwise
//
// The largest value of every column, and every row that ties with it, is exact, so the greedy pick (device or host)
// takes the same token as with the upstream node. The other values are not logits: the node is only built for a
// step whose consumer is the greedy pick (llm_graph_params::localai_greedy_head).
//
// The bounds: per block of 32 values, q = 2^s * h + l with h = q >> s (the screen value, 8 - s bits) and l in
// [0, 2^s - 1]. With the q8_1 activations a (d_x the scale, P and N the sums of the positive and of the negative a),
//   sum q*a = 2^s * sum h*a + sum l*a,   sum l*a in [(2^s - 1)*N, (2^s - 1)*P]
// and the block adds d_w*d_x times that range. A margin of 2^-12 * 127 * sum |d_w*d_x| * sum |a| per row covers the
// float rounding of both the bounds and the exact pass.
//
// Exactness class: EXACT for the greedy pick (the largest value of each column has the bits of the upstream mat-vec).
// The load check compares the exact pass with the upstream kernel over every row of the head before the node is used,
// and the node is refused for a step width where they differ. Behind LLAMA_LOCALAI_EXT_HEAD_SCREEN.
//
// The sketch (localai_ext_head_sketch, off unless set): a step of 1 row can bound the rows with a 2-bit sketch of the
// head instead (528 or 784 bytes per row for 2048 or 3072 values, against 1408 or 2112 bytes of the 5-bit planes). Its
// bound is probabilistic: it fails for some row of a step with a probability of about 2^-45 per token (a row that can
// be the largest is then left out and the token can differ). Exactness class: PROBABILISTIC BOUND, Maximum only. The
// rows it keeps are computed exactly as above.

#pragma once

#include "ggml.h"

#include <cstdlib>

#define LOCALAI_EXT_OP_HEAD_SCREEN "localai.head.screen"

// flags of localai.head.screen
#define LOCALAI_EXT_HEAD_SCREEN_FORCE 1 // a test: every NVIDIA GPU, any head size
#define LOCALAI_EXT_HEAD_SCREEN_ROWS  2 // a step of 2 to 8 rows or a verify step: also needs localai_ext_head_screen_rows
#define LOCALAI_EXT_HEAD_SCREEN_SKETCH 4 // a test: a step of 1 row takes the sketch of localai_ext_head_sketch

// the most columns (rows of a step) of the node: the range of the device greedy pick
#define LOCALAI_EXT_HEAD_SCREEN_MAX_COLS 8

// the screen value has 8 - s bits: 5 (s = 3) or 6 (s = 2)
#define LOCALAI_EXT_HEAD_SCREEN_BITS_DEFAULT 5

namespace localai_ext {
// LLAMA_LOCALAI_EXT_HEAD_SCREEN: 0 the upstream head, 1 on for every NVIDIA GPU that has the device greedy pick, unset
// Automatic: on for the devices of localai_dev::auto_ext_head_screen (device_rules.h). The model option
// localai_ext_head_screen writes the variable. Returns -1 for unset, 0 or 1. Read at each graph build and not cached, so a
// test can compare both states in one process with a new context for each; no step of the decode loop reads it.
static inline int head_screen_mode() {
    const char * v = std::getenv("LLAMA_LOCALAI_EXT_HEAD_SCREEN");
    if (v == nullptr || *v == '\0') {
        return -1;
    }
    return std::atoi(v) != 0 ? 1 : 0;
}

// LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS (model option localai_ext_head_screen_rows): the screen also for steps of 2 to 8 rows
// (several greedy sequences, or the verify rows of speculative decoding), with the tensor-core screen kernel and, where the
// upstream head of that width is the few-row MMQ, an exact pass with its sums. -1 unset (Automatic), 0 off, 1 on. Read at
// each graph build, like head_screen_mode().
static inline int head_screen_rows_mode() {
    const char * v = std::getenv("LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS");
    if (v == nullptr || *v == '\0') {
        return -1;
    }
    return std::atoi(v) != 0 ? 1 : 0;
}

// LLAMA_LOCALAI_EXT_HEAD_SCREEN_BITS: the bits of the screen value, 5 (default) or 6. For measurements.
// localai_ext_head_sketch (LLAMA_LOCALAI_EXT_HEAD_SKETCH): the screen of a 1-row step reads a 2-bit sketch of the head
// instead of the 5-bit planes. Its bounds hold with a probability (a probabilistic bound, see localai-ext-head-screen.cu),
// not always. Off when unset: the Maximum level of the replies row turns it on where it was measured.
static inline int head_sketch_mode() {
    const char * v = std::getenv("LLAMA_LOCALAI_EXT_HEAD_SKETCH");
    if (v == nullptr || *v == '\0') {
        return -1;
    }
    return std::atoi(v) != 0 ? 1 : 0;
}

static inline int head_screen_bits() {
    static const int bits = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HEAD_SCREEN_BITS");
        const int b = v != nullptr && *v != '\0' ? std::atoi(v) : LOCALAI_EXT_HEAD_SCREEN_BITS_DEFAULT;
        return b == 6 ? 6 : 5;
    }();
    return bits;
}
} // namespace localai_ext

// localai.head.screen: w [n_embd, n_vocab] Q8_0 (the output head), x [n_embd, T] F32 with T in 1..8; flags as above. Result
// [n_vocab, T] F32, as mul_mat(w, x).
static inline ggml_tensor * localai_ext_head_screen_new(ggml_context * ctx, ggml_tensor * w, ggml_tensor * x, int flags) {
    ggml_tensor * args[2] = { w, x };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F32, w->ne[1], x->ne[1], 1, 1, args, 2, nullptr, 1,
            (void *) LOCALAI_EXT_OP_HEAD_SCREEN);

    localai_ext_params p = {};
    p.version = LOCALAI_EXT_PARAMS_VERSION;
    p.variant = 0;
    p.flags   = flags;
    localai_ext_set_params(out, p);
    return out;
}
