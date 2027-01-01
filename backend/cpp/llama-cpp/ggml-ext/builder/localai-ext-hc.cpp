// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.hc.pre: when the node is emitted, and the node itself. The decision is one function
// with the preconditions in a fixed order (see README.md): the switch, the batch, the weights, the device. The device
// answers through the backend (the proc address ggml_backend_localai_ext_allowed), the same function that tells the
// scheduler whether the node can run there, so the scheduler never moves the node to the CPU behind our back.

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>

typedef bool (*localai_ext_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

// the first reason a node was not emitted is logged once, so that "why did it not fire" has an answer in the log;
// with LLAMA_LOCALAI_EXT_TRACE=1 every layer says why (the reason of layer 12 is not the reason of layer 0)
static bool localai_ext_refuse(const char * why, int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.hc.pre not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.hc.pre not used in layer %d: %s\n", __func__, il, why);
    }
    return false;
}

// localai.hc.few: the same mix for a decode or verify step of 1 to 16 tokens, split layout only (the public NVFP4 file of
// Qwen4-35B-A3B). The same preconditions in the same order, with its own switch.
static bool localai_ext_few_refuse(const char * why, int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.hc.few not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.hc.few not used in layer %d: %s\n", __func__, il, why);
    }
    return false;
}

static bool localai_ext_build_hc_few(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject,
        float eps, int il, ggml_tensor ** mixed, ggml_tensor ** inject) {
    // 1. the switch: LLAMA_LOCALAI_EXT_HC_FEW (0 off, 1 on for every NVIDIA GPU, unset Automatic)
    const int mode = localai_ext::hc_few_mode();
    if (mode == 0 || il < 0) {
        return false;
    }

    // 2. the layout: split only (a merged hc_down_inject tensor keeps the upstream nodes)
    if (w_down_inject != nullptr || w_down == nullptr || w_up == nullptr || w_inject == nullptr || x == nullptr || w_norm == nullptr) {
        return false;
    }

    // 3. the batch: 1 to 16 tokens, F32 streams (the 16-bit rows of LLAMA_LOCALAI_EXT_ROWS16 are prompt batches only)
    if (x->ne[3] != 1 || x->ne[2] < 1 || x->ne[2] > LOCALAI_EXT_HC_FEW_MAX_TOKENS || x->type != GGML_TYPE_F32) {
        return false;
    }
    // exact verify (patch 0368): the node runs the matmul kernels of its width, so every step keeps the upstream nodes,
    // whose products the exact path gives the bits of a one-token step at every width
    if (llama_localai_exact_verify()) {
        return false;
    }
    if (!g.cparams.fused_dsv4_hc_pre) {
        return localai_ext_few_refuse("the fused hyper-connection op is off in this context", il);
    }

    // 4. plain weights
    if (g.hdmd != nullptr || (g.loras != nullptr && !g.loras->empty())) {
        return localai_ext_few_refuse("an adapter or a Hadamard fold is active", il);
    }
    for (ggml_tensor * w : { w_down, w_up, w_inject }) {
        if (g.get_weight_scale(w) != nullptr || g.get_input_scale(w) != nullptr || w->type == GGML_TYPE_NVFP4 ||
                g.prec_policy.prec_acc.count(w) != 0 || g.prec_policy.prec_src1.count(w) != 0) {
            return localai_ext_few_refuse("a weight has a scale or a precision hint", il);
        }
    }

    // 5. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return localai_ext_few_refuse("the layer runs on the CPU", il);
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_allowed_fn allowed = reg ? (localai_ext_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return localai_ext_few_refuse("the backend does not provide the op", il);
    }
    for (ggml_tensor * w : { w_down, w_up, w_inject, w_norm }) {
        if (w->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w->buffer))) {
            return localai_ext_few_refuse("a weight is not in a buffer of the device of the layer", il);
        }
    }

    const int flags = mode == 1 ? LOCALAI_EXT_HC_PRE_FORCE : 0;
    {
        ggml_init_params ip = {};
        ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return false;
        }
        ggml_tensor * proto = localai_ext_hc_few_new(sctx, x, w_norm, w_down, w_up, w_inject, eps, flags);
        const bool ok = allowed(dev, proto);
        ggml_free(sctx);
        if (!ok) {
            return localai_ext_few_refuse("the device does not take these shapes and types, or it is not one where the switch is on", il);
        }
    }

    ggml_tensor * out = localai_ext_hc_few_new(g.ctx0, x, w_norm, w_down, w_up, w_inject, eps, flags);
    g.cb(out, "norm", il); // the first op of the layer, as the upstream norm: the callback keeps it on the device of the layer
    *mixed  = localai_ext_hc_pre_mixed(g.ctx0, out, x);
    *inject = localai_ext_hc_pre_inject(g.ctx0, out, x);
    g.cb(*mixed,  "hc_mixed",  il);
    g.cb(*inject, "hc_inject", il);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.hc.few used (%d tokens in the first batch)\n", __func__, (int) x->ne[2]);
    }
    return true;
}

// The decision of localai.hc.pre for one mix: the flags of the node, or -1 when the upstream nodes stay. quiet: no log
// line (the linked update asks it about the next mix before that mix is built).
static int localai_ext_hc_pre_decide(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject,
        float eps, int il, bool quiet) {
    auto refuse = [&](const char * why) {
        if (!quiet) {
            localai_ext_refuse(why, il);
        }
        return -1;
    };

    // 1. the switch: LLAMA_LOCALAI_EXT_HC_PRE (0 off, 1 on for every device, unset Automatic) and the development
    // selector LLAMA_LOCALAI_EXT_IMPL=hc.pre:old|new
    const int mode = localai_ext::hc_pre_mode();
    static const int impl = localai_ext::impl_of("hc.pre");
    if (mode == 0 || impl == 0 || il < 0) {
        return -1;
    }

    // 2. the layout: both weights of the inject rows in one tensor (merged) or two (split). Merged files keep the path of
    // patches 0097, 0116 and 0117 until the selector asks for this node.
    const bool split = w_down_inject == nullptr;
    ggml_tensor * wd = split ? w_down : w_down_inject;
    if (wd == nullptr || w_up == nullptr || (split && w_inject == nullptr) || x == nullptr || w_norm == nullptr) {
        return -1;
    }
    if (!split && impl != 1) {
        return -1;
    }

    // 3. the batch: prompt processing (decode and verify graphs stay upstream)
    if (x->ne[3] != 1 || x->ne[2] < 32) {
        return -1;
    }

    // 3b. the generic path takes the fused sigmoid-gate op only when the context allows it (cparams.fused_dsv4_hc_pre), and
    // rounds differently when it does not: this node stands for the fused arithmetic, so it needs the same flag
    if (!g.cparams.fused_dsv4_hc_pre) {
        return refuse("the fused hyper-connection op is off in this context");
    }

    // 4. plain weights: the node reads them as stored. No adapter, no Hadamard fold, no scale, no precision hint.
    if (g.hdmd != nullptr || (g.loras != nullptr && !g.loras->empty())) {
        return refuse("an adapter or a Hadamard fold is active");
    }
    for (ggml_tensor * w : { wd, w_up, split ? w_inject : (ggml_tensor *) nullptr }) {
        if (w == nullptr) {
            continue;
        }
        if (g.get_weight_scale(w) != nullptr || g.get_input_scale(w) != nullptr || w->type == GGML_TYPE_NVFP4 ||
                g.prec_policy.prec_acc.count(w) != 0 || g.prec_policy.prec_src1.count(w) != 0) {
            return refuse("a weight has a scale or a precision hint");
        }
    }

    // 5. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return refuse("the layer runs on the CPU");
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_allowed_fn allowed = reg ? (localai_ext_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return refuse("the backend does not provide the op");
    }
    for (ggml_tensor * w : { wd, w_up, split ? w_inject : (ggml_tensor *) nullptr, w_norm }) {
        if (w != nullptr && (w->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w->buffer)))) {
            return refuse("a weight is not in a buffer of the device of the layer");
        }
    }

    const int flags = (mode == 1 || impl == 1) ? LOCALAI_EXT_HC_PRE_FORCE : 0;

    // a prototype node of the real shapes in a scratch context, no data: may the backend run it on this device
    {
        ggml_init_params ip = {};
        ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return -1;
        }
        ggml_tensor * proto = localai_ext_hc_pre_new(sctx, x, w_norm, wd, w_up, split ? w_inject : nullptr, eps, flags);
        const bool ok = allowed(dev, proto);
        ggml_free(sctx);
        if (!ok) {
            return refuse("the device does not take these shapes and types, or it is not one where the switch is on");
        }
    }
    return flags;
}

bool localai_ext_act_f32(const llm_graph_context & g) {
    return g.cparams.act_type == GGML_TYPE_F32;
}

bool localai_ext_hc_pre_would_build(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject, float eps, int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return false;
    }
    return localai_ext_hc_pre_decide(g, x, w_norm, w_down, w_up, w_inject, w_down_inject, eps, il, true) >= 0;
}

bool localai_ext_build_hc_pre(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_norm,
        ggml_tensor * w_down, ggml_tensor * w_up, ggml_tensor * w_inject, ggml_tensor * w_down_inject,
        float eps, int il, ggml_tensor ** mixed, ggml_tensor ** inject) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return false;
    }
    // 0. a decode or verify step: the few-row node of the same mix (localai.hc.few)
    if (x != nullptr && x->ne[3] == 1 && x->ne[2] < 32) {
        return localai_ext_build_hc_few(g, x, w_norm, w_down, w_up, w_inject, w_down_inject, eps, il, mixed, inject);
    }

    const int flags = localai_ext_hc_pre_decide(g, x, w_norm, w_down, w_up, w_inject, w_down_inject, eps, il, false);
    if (flags < 0) {
        return false;
    }
    const bool split = w_down_inject == nullptr;
    ggml_tensor * wd = split ? w_down : w_down_inject;

    // the update before this mix may have written the image and the row scales of this norm (localai-ext-hc-link.h): then
    // the node takes that update as src[5] and starts at its matmuls
    ggml_tensor * link = split ? localai_ext_link_source(x) : nullptr;
    if (link != nullptr && (localai_ext_link_norm(link) != w_norm || localai_ext_get_params(link).eps != eps || link->type != x->type ||
            (localai_ext_link_has_inject(link) && localai_ext_link_inject_w(link) != w_inject))) {
        link = nullptr;
    }
    // the inject step of the link: the update also wrote the inject rows, this node skips its inject matmul
    const int link_flags = link == nullptr ? 0 :
        LOCALAI_EXT_HC_PRE_LINKED | (localai_ext_link_has_inject(link) ? LOCALAI_EXT_HC_PRE_LINK_INJECT : 0);

    ggml_tensor * out = localai_ext_hc_pre_new(g.ctx0, x, w_norm, wd, w_up, split ? w_inject : nullptr, eps, flags | link_flags);
    if (link != nullptr) {
        out->src[5] = link;
    }
    g.cb(out, "norm", il); // the first op of the layer, as the upstream norm: the callback keeps it on the device of the layer
    *mixed  = localai_ext_hc_pre_mixed(g.ctx0, out, x);
    *inject = localai_ext_hc_pre_inject(g.ctx0, out, x);
    g.cb(*mixed,  "hc_mixed",  il);
    g.cb(*inject, "hc_inject", il);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.hc.pre used (%s layout, %d tokens in the first batch)\n", __func__, split ? "split" : "merged", (int) x->ne[2]);
    }
    if (link != nullptr) {
        static std::atomic<bool> logged_link{false};
        if (!logged_link.exchange(true)) {
            LLAMA_LOG_INFO("%s: localai.hc.pre reads the image of the update before it (the hc link)\n", __func__);
        }
    }
    return true;
}
