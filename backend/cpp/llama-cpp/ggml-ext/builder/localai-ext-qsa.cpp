// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.qsa.pick and localai.qsa.mask (LLAMA_LOCALAI_EXT_QSA_PICK), qwen4exp only: in
// build_qsa_mask, on the grouped path of a prompt batch (row lists for flash attention), the two nodes stand for
// ggml_top_k and the two ggml_internal_top_k_rows nodes (hook H13). The top-k node is then not in the graph.
// The function returns null before it makes a node of the graph when one precondition fails, in a fixed order: the
// switch, the model and the layer, the shapes, the device (through the backend, the proc address
// ggml_backend_localai_ext_allowed).

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>

typedef bool (*localai_ext_qsa_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

static ggml_tensor * localai_ext_qsa_refuse(const char * why, const int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.qsa.pick not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.qsa.pick not used in layer %d: %s\n", __func__, il, why);
    }
    return nullptr;
}

ggml_tensor * localai_ext_build_qsa_pick(const llm_graph_context & g, ggml_tensor * score, ggml_tensor * blocks,
        ggml_tensor * extra, const int64_t n_top, const int64_t n_kv, const int64_t n_res, const int64_t n_group,
        const ggml_type type_mask, ggml_tensor ** sel_rows, const int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    // 1. the switch: LLAMA_LOCALAI_EXT_QSA_PICK (0 off, 1 on for every NVIDIA GPU, unset Automatic)
    const int mode = localai_ext::qsa_pick_mode();
    if (mode == 0 || sel_rows == nullptr) {
        return nullptr;
    }

    // 2. the model and the layer
    if (g.model.arch != LLM_ARCH_QWEN4EXP || il < 0 || il >= g.n_layer || g.model.no_alloc()) {
        return nullptr;
    }

    // 3. the shapes: the F16 mask of flash attention, groups of at most 8 rows
    if (type_mask != GGML_TYPE_F16 || n_group < 2 || n_group > LOCALAI_EXT_QSA_MAX_GROUP || score == nullptr ||
            blocks == nullptr || extra == nullptr || score->type != GGML_TYPE_F32 || score->ne[2] != 1 || score->ne[3] != 1) {
        return localai_ext_qsa_refuse("the selection is not the grouped F16 one of a prompt batch", il);
    }

    // 4. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return localai_ext_qsa_refuse("the layer runs on the CPU", il);
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_qsa_allowed_fn allowed = reg ? (localai_ext_qsa_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return localai_ext_qsa_refuse("the backend does not provide the op", il);
    }

    const int flags = mode == 1 ? LOCALAI_EXT_QSA_FORCE : 0;
    {
        ggml_init_params ip = {};
        ip.mem_size   = 4*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        ggml_tensor * proto = localai_ext_qsa_pick_new(sctx, score, blocks, extra, n_top, n_kv, n_res, n_group, flags);
        const bool ok = allowed(dev, proto);
        ggml_free(sctx);
        if (!ok) {
            return localai_ext_qsa_refuse("the device does not take these shapes, or it is not one where the switch is on", il);
        }
    }

    // the kv_max handoff (LLAMA_LOCALAI_EXT_QSA_KV_MAX): flash attention reads kv_max in place of scanning the mask
    bool trim = false;
    if (localai_ext::qsa_kv_max_mode() != 0) {
        ggml_init_params ip = {};
        ip.mem_size   = 4*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx != nullptr) {
            ggml_tensor * proto = localai_ext_qsa_pick_new(sctx, score, blocks, extra, n_top, n_kv, n_res, n_group, flags);
            trim = allowed(dev, localai_ext_qsa_mask_new(sctx, proto, true));
            ggml_free(sctx);
        }
    }

    ggml_tensor * pick = localai_ext_qsa_pick_new(g.ctx0, score, blocks, extra, n_top, n_kv, n_res, n_group, flags);
    g.cb(pick, "indexer_pick", il);
    *sel_rows = localai_ext_qsa_pick_rows(g.ctx0, pick);
    g.cb(*sel_rows, "indexer_sel_rows", il);
    ggml_tensor * sel = localai_ext_qsa_mask_new(g.ctx0, pick, trim);
    g.cb(sel, "indexer_sel", il);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.qsa.pick used (%lld blocks, %lld tokens in the first batch, kv_max to flash attention: %s)\n", __func__,
                (long long) score->ne[0], (long long) score->ne[1], trim ? "yes" : "no");
    }
    return sel;
}

static ggml_tensor * localai_ext_qsa_score_refuse(const char * why, const int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.qsa.score not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.qsa.score not used in layer %d: %s\n", __func__, il, why);
    }
    return nullptr;
}

ggml_tensor * localai_ext_build_qsa_score(const llm_graph_context & g, ggml_tensor * score, const int64_t n_group, const int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    // 1. the switch: LLAMA_LOCALAI_EXT_QSA_SCORE (0 off, 1 on for every NVIDIA GPU, unset Automatic)
    const int mode = localai_ext::qsa_score_mode();
    if (mode == 0 || score == nullptr || score->op != GGML_OP_LIGHTNING_INDEXER) {
        return nullptr;
    }

    // 2. the model and the layer, a prompt batch (the grouped selection: row lists of 2 or more tokens)
    if (g.model.arch != LLM_ARCH_QWEN4EXP || il < 0 || il >= g.n_layer || g.model.no_alloc() || n_group < 2) {
        return nullptr;
    }

    // 3. the device of the layer, through the backend; the shapes are checked there
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return localai_ext_qsa_score_refuse("the layer runs on the CPU", il);
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_qsa_allowed_fn allowed = reg ? (localai_ext_qsa_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return localai_ext_qsa_score_refuse("the backend does not provide the op", il);
    }

    ggml_tensor * q = score->src[0];
    ggml_tensor * k = score->src[1];
    ggml_tensor * w = score->src[2];
    ggml_tensor * m = score->src[3];
    if (q == nullptr || k == nullptr || w == nullptr || m == nullptr) {
        return nullptr;
    }
    const int flags = mode == 1 ? LOCALAI_EXT_QSA_FORCE : 0;
    {
        ggml_init_params ip = {};
        ip.mem_size   = 2*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        const bool ok = allowed(dev, localai_ext_qsa_score_new(sctx, q, k, w, m, flags));
        ggml_free(sctx);
        if (!ok) {
            return localai_ext_qsa_score_refuse("the device does not take these shapes, or it is not one where the switch is on", il);
        }
    }

    ggml_tensor * out = localai_ext_qsa_score_new(g.ctx0, q, k, w, m, flags);
    g.cb(out, "indexer_score", il);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.qsa.score used (%lld blocks, %lld tokens in the first batch)\n", __func__,
                (long long) k->ne[2], (long long) q->ne[2]);
    }
    return out;
}
