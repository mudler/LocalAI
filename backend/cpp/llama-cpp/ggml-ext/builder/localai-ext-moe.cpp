// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.moe.fp4: when the node is emitted, and the node itself. The decision is one function
// with the preconditions in a fixed order (see README.md): the switch, the layout, the batch, the weights, the device.
// The device answers through the backend (the proc address ggml_backend_localai_ext_allowed). On a device that takes
// the node the backend builds its copy of the expert weights of the layer during that answer, so a layer whose copy does
// not fit in the free memory keeps the upstream nodes.

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <algorithm>
#include <atomic>
#include <climits>
#include <cstdio>
#include <cstring>

typedef bool (*localai_ext_moe_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

// the first reason a node was not emitted is logged once; with LLAMA_LOCALAI_EXT_TRACE=1 every layer says why
static ggml_tensor * localai_ext_moe_refuse(const char * why, int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.moe.fp4 not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.moe.fp4 not used in layer %d: %s\n", __func__, il, why);
    }
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.fp4 not used in layer %d: %s\n", il, why); // tools that hide the log still show the trace
    }
    return nullptr;
}

// localai.moe.few (LLAMA_LOCALAI_EXT_MOE_FEW): a step of 1 to 8 tokens (LOCALAI_EXT_MOE_FEW_MAX_BUILD_TOKENS). The same
// order as above: the switch, the layout, the batch, the weights, the device. It refuses silently: most graphs of a
// prompt are larger than the node takes. It runs before the checks of localai.moe.fp4, whose switch it does not need.
static ggml_tensor * localai_ext_build_moe_few(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_gate, ggml_tensor * w_up, ggml_tensor * w_down, int64_t n_expert, int64_t n_expert_used, bool plain, int il) {
    if (localai_ext::moe_few_mode() == 0 || il < 0 || g.model.no_alloc() || !plain) {
        return nullptr;
    }
    if (x == nullptr || ids == nullptr || weights == nullptr || w_gate == nullptr || w_up == nullptr || w_down == nullptr) {
        return nullptr;
    }
    if (w_gate->type != GGML_TYPE_NVFP4 || w_up->type != GGML_TYPE_NVFP4 || w_down->type != GGML_TYPE_NVFP4 ||
            w_gate->ne[2] != n_expert || ids->ne[0] != n_expert_used) {
        return nullptr;
    }
    const int64_t n_tokens = ids->ne[1];
    if (n_tokens < 1 || n_tokens > LOCALAI_EXT_MOE_FEW_MAX_BUILD_TOKENS || n_expert_used > LOCALAI_EXT_MOE_FEW_MAX_K) {
        return nullptr;
    }
    // exact verify (patch 0368): every step keeps the upstream expert products, which the exact path runs one token
    // at a time, so a token of a batch gets the bits of a one-token step
    if (llama_localai_exact_verify()) {
        return nullptr;
    }
    if (x->type != GGML_TYPE_F32 || !ggml_is_contiguous(x) || !ggml_is_contiguous(weights)) {
        return nullptr;
    }
    // the node has the bits of the upstream Q8_1 mat-vec: no adapter, no Hadamard fold, no precision hint for the activations,
    // no rescale of the activations of the down product (the architectures of llm_arch_mmid_down_bf16)
    if (g.hdmd != nullptr || (g.loras != nullptr && !g.loras->empty()) || llm_arch_mmid_down_bf16(g.model.arch)) {
        return nullptr;
    }
    ggml_tensor * scales[3] = { nullptr, nullptr, nullptr };
    int n_scales = 0;
    {
        int i = 0;
        for (ggml_tensor * w : { w_gate, w_up, w_down }) {
            const auto src1 = g.prec_policy.prec_src1.find(w);
            if (src1 != g.prec_policy.prec_src1.end() && src1->second != GGML_PREC_UNDEFINED) {
                return nullptr;
            }
            scales[i] = g.get_weight_scale(w);
            n_scales += scales[i] != nullptr;
            i++;
        }
    }
    if (n_scales != 0 && n_scales != 3) {
        return nullptr;
    }
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return nullptr;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_moe_allowed_fn allowed = reg ? (localai_ext_moe_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return nullptr;
    }
    for (ggml_tensor * w : { w_gate, w_up, w_down, scales[0], scales[1], scales[2] }) {
        if (w != nullptr && (w->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w->buffer)))) {
            return nullptr;
        }
    }
    const int flags = localai_ext::moe_few_mode() == 1 ? LOCALAI_EXT_MOE_FEW_FORCE : 0;
    // a prototype node in a scratch context, no data: may the backend run it on this device
    {
        ggml_init_params ip = {};
        ip.mem_size   = 2*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        const bool ok = allowed(dev, localai_ext_moe_few_new(sctx, x, ids, weights, w_gate, w_up, w_down, scales[0], scales[1], scales[2], flags));
        ggml_free(sctx);
        if (!ok) {
            return nullptr;
        }
    }
    ggml_tensor * out = localai_ext_moe_few_new(g.ctx0, x, ids, weights, w_gate, w_up, w_down, scales[0], scales[1], scales[2], flags);
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.moe.few used (%d tokens in the first step, %d experts, top %d)\n", __func__, (int) n_tokens, (int) n_expert, (int) n_expert_used);
    }
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.few in layer %d, %d tokens\n", il, (int) n_tokens);
    }
    return out;
}

ggml_tensor * localai_ext_build_moe_fp4(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_gate, ggml_tensor * w_up, ggml_tensor * w_down, int64_t n_expert, int64_t n_expert_used, bool plain, int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    // 1. the switch: LLAMA_LOCALAI_EXT_MOE_FP4 (unset or 0 off, 1 on where it was measured, 2 on for every device that
    //    has the kernel)
    if (ggml_tensor * few = localai_ext_build_moe_few(g, x, ids, weights, w_gate, w_up, w_down, n_expert, n_expert_used, plain, il)) {
        return few;
    }
    const int mode = localai_ext::moe_fp4_mode();
    if (mode == 0 || il < 0) {
        return nullptr;
    }
    // A model without data (the memory probe that fits the layers to the devices) keeps the upstream nodes: its weights
    // can not be read, and the upstream graph is the larger of the two, so the probe stays on the safe side.
    if (g.model.no_alloc()) {
        return nullptr;
    }

    // 2. the layout: three NVFP4 expert tensors and nothing else in the block
    if (x == nullptr || ids == nullptr || weights == nullptr || w_gate == nullptr || w_up == nullptr || w_down == nullptr) {
        return nullptr;
    }
    if (w_gate->type != GGML_TYPE_NVFP4 || w_up->type != GGML_TYPE_NVFP4 || w_down->type != GGML_TYPE_NVFP4) {
        return nullptr;
    }
    if (!plain) {
        return localai_ext_moe_refuse("the block has a part the node does not compute (bias, merged gate_up, clamp, norm, cache)", il);
    }
    if (w_gate->ne[2] != n_expert || ids->ne[0] != n_expert_used) {
        return nullptr;
    }

    // 3. the batch: prompt processing (decode and short batches stay upstream)
    const int64_t n_tokens = ids->ne[1];
    if (n_tokens < localai_ext::moe_fp4_min_tokens()) {
        return nullptr;
    }
    if (!ggml_is_contiguous(x) || !ggml_is_contiguous(weights)) {
        return localai_ext_moe_refuse("the expert input or the router weights are not contiguous", il);
    }

    // 4. plain weights: no adapter, no Hadamard fold, no precision hint that asks for more than NVFP4 activations
    if (g.hdmd != nullptr || (g.loras != nullptr && !g.loras->empty())) {
        return localai_ext_moe_refuse("an adapter or a Hadamard fold is active", il);
    }
    ggml_tensor * scales[3] = { nullptr, nullptr, nullptr };
    int n_scales = 0;
    {
        int i = 0;
        for (ggml_tensor * w : { w_gate, w_up, w_down }) {
            const auto src1 = g.prec_policy.prec_src1.find(w);
            if (src1 != g.prec_policy.prec_src1.end() && src1->second != GGML_PREC_Q4 && src1->second != GGML_PREC_UNDEFINED) {
                return localai_ext_moe_refuse("a weight asks for activations of a higher precision than NVFP4", il);
            }
            const auto acc = g.prec_policy.prec_acc.find(w);
            if (acc != g.prec_policy.prec_acc.end() && acc->second != GGML_PREC_BF16 && acc->second != GGML_PREC_F16 && acc->second != GGML_PREC_F32 &&
                    acc->second != GGML_PREC_UNDEFINED) {
                return localai_ext_moe_refuse("a weight has an accumulation hint the node does not know", il);
            }
            // An input scale of a weight (the `input_scale` tensor of the file) is a hint for the quantiser of the
            // activations. No kernel of the backends reads it from MUL_MAT_ID at this pin, so the node does not read
            // it either; check-hooks.sh fails when a CUDA matmul file starts to.
            scales[i] = g.get_weight_scale(w);
            n_scales += scales[i] != nullptr;
            i++;
        }
    }
    if (n_scales != 0 && n_scales != 3) {
        return localai_ext_moe_refuse("only some of the expert weights have a scale", il);
    }

    // 5. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return localai_ext_moe_refuse("the layer runs on the CPU", il);
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_moe_allowed_fn allowed = reg ? (localai_ext_moe_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return localai_ext_moe_refuse("the backend does not provide the op", il);
    }
    for (ggml_tensor * w : { w_gate, w_up, w_down, scales[0], scales[1], scales[2] }) {
        if (w != nullptr && (w->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w->buffer)))) {
            return localai_ext_moe_refuse("a weight is not in a buffer of the device of the layer", il);
        }
    }

    const int flags = mode == 2 ? LOCALAI_EXT_MOE_FP4_FORCE : 0;

    // A prototype node of the real shapes in a scratch context, no data: may the backend run it on this device. The
    // first question is answered from the planes that exist (every graph of a prompt asks it). Only a layer without
    // planes pays for the second one, with the free memory of the device, in which the backend builds them.
    const int n_layers = (int) g.n_layer;
    int  free_mib = -1;
    bool ok       = false;
    for (int pass = 0; pass < 2 && !ok; pass++) {
        if (pass == 1) {
            size_t mem_free = 0, mem_total = 0;
            ggml_backend_dev_memory(dev, &mem_free, &mem_total);
            free_mib = (int) std::max<size_t>(1, std::min<size_t>(mem_free/(1024*1024), (size_t) INT32_MAX));
        }
        ggml_init_params ip = {};
        ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        ggml_tensor * proto = localai_ext_moe_fp4_new(sctx, x, ids, weights, w_gate, w_up, w_down, scales[0], scales[1], scales[2], flags, free_mib, n_layers);
        ok = allowed(dev, proto);
        ggml_free(sctx);
    }
    if (!ok) {
        return localai_ext_moe_refuse("the device does not take these shapes and types, it is not one where the switch is on, or the copy of the expert weights does not fit", il);
    }

    ggml_tensor * out = localai_ext_moe_fp4_new(g.ctx0, x, ids, weights, w_gate, w_up, w_down, scales[0], scales[1], scales[2], flags, free_mib, n_layers);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.moe.fp4 used (%d tokens in the first batch, %d experts, top %d)\n", __func__, (int) n_tokens, (int) n_expert, (int) n_expert_used);
    }
    return out;
}

// localai.moe.fp4 for MXFP4 experts with no gate (LLAMA_LOCALAI_EXT_MOE_MXFP4). The same order as above: the switch, the
// layout, the batch, the weights, the device. A layer refuses once in the log (every layer with the trace).
ggml_tensor * localai_ext_build_moe_mxfp4(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights,
        ggml_tensor * w_up, ggml_tensor * w_down, int64_t n_expert, int64_t n_expert_used, float relu_clamp, bool plain, int il) {
    if (!localai_ext_act_f32(g)) {
        return nullptr;
    }
    // 1. the switch: 0 off; unset (Automatic, the device decides) or on
    if (localai_ext::moe_mxfp4_mode() == 0 || il < 0 || g.model.no_alloc()) {
        return nullptr;
    }
    // 2. the layout: two MXFP4 expert tensors, the squared ReLU and nothing else in the block
    if (x == nullptr || ids == nullptr || weights == nullptr || w_up == nullptr || w_down == nullptr ||
            w_up->type != GGML_TYPE_MXFP4 || w_down->type != GGML_TYPE_MXFP4) {
        return nullptr;
    }
    if (!plain) {
        return localai_ext_moe_refuse("the block has a part the MXFP4 node does not compute (gate, bias, norm, cache, another activation)", il);
    }
    if (w_up->ne[2] != n_expert || ids->ne[0] != n_expert_used) {
        return nullptr;
    }
    // 3. the batch: prompt processing (decode and short batches stay upstream)
    if (ids->ne[1] < localai_ext::moe_fp4_min_tokens()) {
        return nullptr;
    }
    if (!ggml_is_contiguous(x) || !ggml_is_contiguous(weights)) {
        return localai_ext_moe_refuse("the expert input or the router weights are not contiguous", il);
    }
    // 4. plain weights: no adapter, no Hadamard fold, no weight scale, no precision hint for the activations
    if (g.hdmd != nullptr || (g.loras != nullptr && !g.loras->empty())) {
        return localai_ext_moe_refuse("an adapter or a Hadamard fold is active", il);
    }
    for (ggml_tensor * w : { w_up, w_down }) {
        const auto src1 = g.prec_policy.prec_src1.find(w);
        if (src1 != g.prec_policy.prec_src1.end() && src1->second != GGML_PREC_UNDEFINED) {
            return localai_ext_moe_refuse("a weight has a precision hint for its activations", il);
        }
        if (g.get_weight_scale(w) != nullptr) {
            return localai_ext_moe_refuse("an MXFP4 expert weight has a scale tensor", il);
        }
    }
    // 5. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return localai_ext_moe_refuse("the layer runs on the CPU", il);
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_moe_allowed_fn allowed = reg ? (localai_ext_moe_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return localai_ext_moe_refuse("the backend does not provide the op", il);
    }
    for (ggml_tensor * w : { w_up, w_down }) {
        if (w->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w->buffer))) {
            return localai_ext_moe_refuse("a weight is not in a buffer of the device of the layer", il);
        }
    }
    // the layers that will ask: the copy of the first layer is taken only when the copies of all of them fit
    int n_layers = 0;
    for (const auto & layer : g.model.layers) {
        n_layers += layer.ffn_up_exps != nullptr && layer.ffn_up_exps->type == GGML_TYPE_MXFP4 && layer.ffn_gate_exps == nullptr;
    }
    const bool  softcap = relu_clamp > 0.0f;
    const float scale = softcap ? 1.0f/relu_clamp : 1.0f; // build_relu_clamp: scale(tanh(scale(x, 1/limit)), limit)
    const int   flags = LOCALAI_EXT_MOE_FP4_FIT;
    int  free_mib = -1;
    bool ok       = false;
    for (int pass = 0; pass < 2 && !ok; pass++) {
        if (pass == 1) {
            size_t mem_free = 0, mem_total = 0;
            ggml_backend_dev_memory(dev, &mem_free, &mem_total);
            free_mib = (int) std::max<size_t>(1, std::min<size_t>(mem_free/(1024*1024), (size_t) INT32_MAX));
        }
        ggml_init_params ip = {};
        ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        ggml_tensor * proto = localai_ext_moe_mxfp4_new(sctx, x, ids, weights, w_up, w_down, softcap, scale, relu_clamp, flags, free_mib, std::max(1, n_layers));
        ok = allowed(dev, proto);
        ggml_free(sctx);
    }
    if (!ok) {
        return localai_ext_moe_refuse("the device does not take these shapes and types (MXFP4), or the copy of the expert weights does not fit", il);
    }
    ggml_tensor * out = localai_ext_moe_mxfp4_new(g.ctx0, x, ids, weights, w_up, w_down, softcap, scale, relu_clamp, flags, free_mib, std::max(1, n_layers));
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.moe.fp4 used for MXFP4 experts (%d tokens in the first batch, %d experts, top %d, %s)\n", __func__, (int) ids->ne[1],
            (int) n_expert, (int) n_expert_used, softcap ? "soft-capped squared ReLU" : "squared ReLU");
    }
    return out;
}

// localai.moe.down (LLAMA_LOCALAI_EXT_MOE_DOWN): the down MUL_MAT_ID of a block without a gate, with its squared ReLU. The
// same order as above: the switch, the layout, the batch, the weights, the device. It refuses silently: a decoding step,
// a gated block or a layer on the CPU keeps the upstream nodes.
ggml_tensor * localai_ext_build_moe_down(const llm_graph_context & g, ggml_tensor * experts, ggml_tensor * h, ggml_tensor * w_down,
        ggml_tensor * ids, bool plain, int il) {
    // 1. the switch: unset is Automatic (the backend answers by its rule), 0 the upstream nodes
    if (localai_ext::moe_down_mode() == 0 || il < 0 || g.model.no_alloc() || !plain) {
        return nullptr;
    }
    // 2. the layout: experts is MUL_MAT_ID(w_down, h, ids) with no weight or input scale, and h = sqr(relu(x)) or
    //    sqr(relu(scale(tanh(scale(x))))) with the bias of both scales zero (build_relu_clamp)
    if (experts == nullptr || h == nullptr || w_down == nullptr || ids == nullptr || experts->op != GGML_OP_MUL_MAT_ID ||
            experts->src[0] != w_down || experts->src[1] != h || experts->src[2] != ids) {
        return nullptr;
    }
    for (int i = 3; i < GGML_MAX_SRC; i++) {
        if (experts->src[i] != nullptr) {
            return nullptr;
        }
    }
    if (h->op != GGML_OP_SQR || h->src[0] == nullptr || h->src[0]->op != GGML_OP_UNARY || ggml_get_unary_op(h->src[0]) != GGML_UNARY_OP_RELU) {
        return nullptr;
    }
    auto scale_of = [](const ggml_tensor * t, float & s) {
        float b = 0.0f;
        memcpy(&s, (const float *) t->op_params + 0, sizeof(float));
        memcpy(&b, (const float *) t->op_params + 1, sizeof(float));
        return t->op == GGML_OP_SCALE && b == 0.0f;
    };
    ggml_tensor * x = h->src[0]->src[0];
    int   act   = LOCALAI_EXT_MOE_DOWN_ACT_RELU2;
    float scale = 1.0f, cap = 1.0f;
    if (x != nullptr && x->op == GGML_OP_SCALE) {
        ggml_tensor * t  = x->src[0];
        ggml_tensor * s0 = t != nullptr && t->op == GGML_OP_UNARY && ggml_get_unary_op(t) == GGML_UNARY_OP_TANH ? t->src[0] : nullptr;
        if (s0 == nullptr || !scale_of(x, cap) || !scale_of(s0, scale)) {
            return nullptr;
        }
        act = LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP;
        x   = s0->src[0];
    }
    if (x == nullptr || x->type != GGML_TYPE_F32 || !ggml_is_contiguous(x) || !ggml_are_same_shape(x, h)) {
        return nullptr;
    }
    // 3. the batch: prompt processing; a step of up to 8 tokens runs the mat-vec kernels upstream
    if (ids->ne[1] <= 8) {
        return nullptr;
    }
    // 4. plain weights: no adapter, no Hadamard fold
    if (g.hdmd != nullptr || (g.loras != nullptr && !g.loras->empty())) {
        return nullptr;
    }
    // 5. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return nullptr;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_moe_allowed_fn allowed = reg ? (localai_ext_moe_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr || w_down->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w_down->buffer))) {
        return nullptr;
    }
    const int prec_src1 = (int) ggml_prec_get_src(experts, 1);
    const int prec_acc  = (int) ggml_prec_get_acc(experts);
    const int flags = localai_ext::moe_down_mode() == 1 ? LOCALAI_EXT_MOE_DOWN_FORCE : 0;
    {
        ggml_init_params ip = {};
        ip.mem_size   = 2*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        const bool ok = allowed(dev, localai_ext_moe_down_new(sctx, x, w_down, ids, act, scale, cap, prec_src1, prec_acc, flags));
        ggml_free(sctx);
        if (!ok) {
            return nullptr;
        }
    }
    ggml_tensor * out = localai_ext_moe_down_new(g.ctx0, x, w_down, ids, act, scale, cap, prec_src1, prec_acc, flags);
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.moe.down used (%d tokens in the first batch, %s experts, top %d, %s)\n", __func__, (int) ids->ne[1],
            ggml_type_name(w_down->type), (int) ids->ne[0], act == LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP ? "soft-capped squared ReLU" : "squared ReLU");
    }
    if (localai_ext::trace()) {
        fprintf(stderr, "localai-ext: moe.down in layer %d, %d tokens\n", il, (int) ids->ne[1]);
    }
    return out;
}
