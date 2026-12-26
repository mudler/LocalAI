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
