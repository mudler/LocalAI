// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.head.screen (LLAMA_LOCALAI_EXT_HEAD_SCREEN): the output head of a decoding step
// whose logits only feed the greedy pick of the device (patches 0108, 0220 and 0367). llama_context sets
// llm_graph_params::localai_greedy_head for such a step (one ordered microbatch of 1 to 8 rows of greedy requests with no
// sampler that reads the logits: 1 for rows of independent sequences, 2 for the verify rows of speculative decoding, whose
// drafter reads the hidden states and not the logits), and the value is part of the reuse key of the graph, so a step that needs real logits
// never runs a graph with this node. The function returns null, before it makes a node of the graph, when one
// precondition fails: the flag, the switch, a plain Q8_0 head (no adapter, no Hadamard fold, no scale, no reduced draft
// head), the shapes, the device of the head (through the backend, the proc address ggml_backend_localai_ext_allowed,
// which also builds the screen planes and runs the load check).

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"

#include <atomic>

typedef bool (*localai_ext_head_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

ggml_tensor * localai_ext_build_head_screen(const llm_graph_context & g, ggml_tensor * w, ggml_tensor * cur) {
    if (!g.localai_greedy_head || localai_ext::head_screen_mode() == 0 || w == nullptr || cur == nullptr) {
        return nullptr;
    }
    if (w->type != GGML_TYPE_Q8_0 || g.hdmd != nullptr || g.vocab_subset != nullptr || (g.loras != nullptr && !g.loras->empty()) ||
            g.model.no_alloc() || g.get_weight_scale(w) != nullptr || g.get_input_scale(w) != nullptr) {
        return nullptr;
    }
    if (cur->type != GGML_TYPE_F32 || ggml_n_dims(cur) > 2 || cur->ne[0] != w->ne[0] || cur->ne[1] < 1 ||
            cur->ne[1] > LOCALAI_EXT_HEAD_SCREEN_MAX_COLS || !ggml_is_contiguous(cur)) {
        return nullptr;
    }
    // exact verify (patch 0368): every step keeps the upstream product, which the exact path runs per column
    if (llama_localai_exact_verify()) {
        return nullptr;
    }
    ggml_backend_dev_t dev = g.model.dev_output();
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return nullptr;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_head_allowed_fn allowed = reg ? (localai_ext_head_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return nullptr;
    }
    // a step of several rows, or the verify rows of speculative decoding (localai_greedy_head 2), also needs the rows switch
    const int flags = cur->ne[1] > 1 || g.localai_greedy_head == 2 ? LOCALAI_EXT_HEAD_SCREEN_ROWS : 0;
    if (flags != 0 && localai_ext::head_screen_rows_mode() == 0) {
        return nullptr;
    }
    ggml_tensor * node = localai_ext_head_screen_new(g.ctx0, w, cur, flags);
    if (!allowed(dev, node)) {
        return nullptr;
    }
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("localai ext: localai.head.screen used (the output head of greedy steps through the screen planes)\n");
    }
    return node;
}
