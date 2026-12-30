// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.hc.post (LLAMA_LOCALAI_EXT_HC_POST) and of the 16-bit rows
// (LLAMA_LOCALAI_EXT_ROWS16): the residual streams of a prompt batch stay in half precision between the extension ops
// that write and read them. Each function decides for one node, with the
// preconditions in a fixed order: the switch, the model and the layer, the batch, the weights, the device. The device
// answers through the backend (the proc address ggml_backend_localai_ext_allowed). A consumer that does not read 16-bit
// rows gets a cast (localai_ext_rows_f32), so a node that is refused never leaves a 16-bit tensor in front of an upstream
// op. The format and the ops are not tied to a model; only the functions below know qwen4exp and nemochonk.

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstdio>

typedef bool (*localai_ext_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

// the type of the rows a writer emits: half precision, or F32 with the development selector
static ggml_type localai_ext_rows_type() {
    return localai_ext::rows16_keep_f32() ? GGML_TYPE_F32 : LOCALAI_EXT_ROW16_TYPE;
}

static void localai_ext_rows_log_once(std::atomic<bool> & logged, const char * what) {
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("localai ext: %s used, rows written as %s\n", what, ggml_type_name(localai_ext_rows_type()));
    }
}

// the question to the backend of a layer, or null when the layer is not on a GPU backend that has the extension
static localai_ext_allowed_fn localai_ext_rows_backend(const llm_graph_context & g, const int il, ggml_backend_dev_t * dev) {
    *dev = g.model.dev_layer(il);
    if (*dev == nullptr || ggml_backend_dev_type(*dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return nullptr;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(*dev);
    return reg ? (localai_ext_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
}

// a layer of the trunk, no adapter and no Hadamard fold
static bool localai_ext_rows_layer_ok(const llm_graph_context & g, const int il) {
    if (il < 0 || il >= g.n_layer) {
        return false;
    }
    return g.hdmd == nullptr && (g.loras == nullptr || g.loras->empty());
}

// the switch of the 16-bit rows and a layer that can have them
static bool localai_ext_rows_wanted(const llm_graph_context & g, const int il) {
    return localai_ext::rows16_mode() != 0 && localai_ext_rows_layer_ok(g, il);
}

// the answer of the backend for a localai.hc.post node of these shapes, with a prototype in a scratch context
static bool localai_ext_hc_post_ask(const localai_ext_allowed_fn allowed, ggml_backend_dev_t dev, ggml_tensor * block_out,
        ggml_tensor * residual, ggml_tensor * inject, const ggml_type type_in, const ggml_type type_out) {
    ggml_init_params ip = {};
    ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
    ip.no_alloc   = true;
    ggml_context * sctx = ggml_init(ip);
    if (sctx == nullptr) {
        return false;
    }
    // the residual of the node may be a cast that does not exist yet: a prototype of the same shape stands for it
    ggml_tensor * res = residual->type == type_in ? residual : ggml_new_tensor_3d(sctx, type_in, residual->ne[0], residual->ne[1], residual->ne[2]);
    const bool ok = allowed(dev, localai_ext_hc_post_new(sctx, block_out, res, inject, 2.0f, type_out));
    ggml_free(sctx);
    return ok;
}

// a small F32 weight that the node reads as stored, in a buffer of the device of the layer
static bool localai_ext_rows_weight_ok(const llm_graph_context & g, ggml_backend_dev_t dev, const ggml_tensor * w) {
    return w != nullptr && w->type == GGML_TYPE_F32 && g.get_weight_scale(w) == nullptr && g.get_input_scale(w) == nullptr &&
        g.prec_policy.prec_acc.count(w) == 0 && g.prec_policy.prec_src1.count(w) == 0 &&
        w->buffer != nullptr && ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(w->buffer));
}

ggml_tensor * localai_ext_rows_f32(const llm_graph_context & g, ggml_tensor * x) {
    if (x == nullptr || x->type != LOCALAI_EXT_ROW16_TYPE || !localai_ext_act_f32(g)) {
        return x;
    }
    return ggml_cast(g.ctx0, x, GGML_TYPE_F32);
}

ggml_tensor * localai_ext_rows_for_cvec(const llm_graph_context & g, ggml_tensor * x, const int il) {
    if (g.cvec != nullptr && g.cvec->tensor_for(il) != nullptr) {
        return localai_ext_rows_f32(g, x);
    }
    return x;
}

bool localai_ext_build_hc_post(const llm_graph_context & g, ggml_tensor * residual, ggml_tensor * block_out,
        ggml_tensor * inject, const int il, ggml_tensor ** out) {
    if (!localai_ext_build_hc_post_node(g, residual, block_out, inject, il, out)) {
        return false;
    }
    *out = localai_ext_build_hc_link(g, *out, inject, il); // the linked form when the next mix reads it (localai-ext-hc-link.cpp)
    return true;
}

bool localai_ext_build_hc_post_node(const llm_graph_context & g, ggml_tensor * residual, ggml_tensor * block_out,
        ggml_tensor * inject, const int il, ggml_tensor ** out) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return false;
    }
    // 1. the switch, the model (other models reuse build_hc_combine and read the residual with ops of their own), the layer
    if (localai_ext::hc_post_mode() == 0 || !localai_ext_rows_layer_ok(g, il) || g.model.arch != LLM_ARCH_QWEN4EXP) {
        return false;
    }
    // 2. the context uses the fused update (DSV4_HC_POST), the op this node stands for
    if (!g.cparams.fused_dsv4_hc_post || residual == nullptr || block_out == nullptr || inject == nullptr) {
        return false;
    }
    // 3. the mix of this half layer was a localai.hc.pre node: then the next mix is one too, and it can read 16-bit rows.
    // A model or a batch that keeps the upstream mix keeps the upstream update, with the fusions of the older patches.
    const char * id = localai_ext_op_id(inject->view_src);
    if (id == nullptr || strcmp(id, LOCALAI_EXT_OP_HC_PRE) != 0) {
        return false;
    }
    // 4. the batch: prompt processing
    if (residual->ne[3] != 1 || residual->ne[2] < 32) {
        return false;
    }
    // 5. the device of the layer, through the backend. With the switch of the rows the node writes 16-bit rows; where the
    // device does not take them (or the switch is off) it is the node with F32 rows, which has the bits of the upstream op.
    ggml_backend_dev_t dev = nullptr;
    const localai_ext_allowed_fn allowed = localai_ext_rows_backend(g, il, &dev);
    if (allowed == nullptr) {
        return false;
    }
    ggml_type type_out = localai_ext::rows16_mode() != 0 ? localai_ext_rows_type() : GGML_TYPE_F32;
    if (type_out != GGML_TYPE_F32 && !localai_ext_hc_post_ask(allowed, dev, block_out, residual, inject, residual->type, type_out)) {
        type_out = GGML_TYPE_F32;
    }
    if (type_out == GGML_TYPE_F32) {
        if (!localai_ext_hc_post_ask(allowed, dev, block_out, residual, inject, GGML_TYPE_F32, GGML_TYPE_F32)) {
            return false;
        }
        residual = localai_ext_rows_f32(g, residual);
    }

    // 2*sigmoid(inject), as the SIGMOID and SCALE nodes of build_hc_combine
    *out = localai_ext_hc_post_new(g.ctx0, block_out, residual, inject, 2.0f, type_out);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("localai ext: localai.hc.post used, rows written as %s\n", ggml_type_name(type_out));
    }
    return true;
}

// the layer of a weight of the model, from its name ("blk.<il>.<name>"), or -1
static int localai_ext_rows_layer_of(const ggml_tensor * w) {
    int il = -1;
    if (w == nullptr || sscanf(ggml_get_name(w), "blk.%d.", &il) != 1) {
        return -1;
    }
    return il;
}

// the preconditions the two stream ops share; on true, *dev and *allowed are the device of the layer and its answer
static bool localai_ext_sm_wanted(const llm_graph_context & g, const ggml_tensor * streams, const int il,
        ggml_backend_dev_t * dev, localai_ext_allowed_fn * allowed) {
    if (!localai_ext_rows_wanted(g, il) || g.model.arch != LLM_ARCH_NEMOCHONK || streams == nullptr) {
        return false;
    }
    // the batch: prompt processing. The streams hold n_embd values per token.
    if (streams->ne[2] != 1 || streams->ne[3] != 1 || streams->ne[1] < 32*g.n_embd) {
        return false;
    }
    *allowed = localai_ext_rows_backend(g, il, dev);
    return *allowed != nullptr;
}

ggml_tensor * localai_ext_build_sm_read(const llm_graph_context & g, ggml_tensor * w, ggml_tensor * streams, const int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    ggml_backend_dev_t     dev     = nullptr;
    localai_ext_allowed_fn allowed = nullptr;
    if (!localai_ext_sm_wanted(g, streams, il, &dev, &allowed) || !localai_ext_rows_weight_ok(g, dev, w)) {
        return nullptr;
    }
    {
        ggml_init_params ip = {};
        ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        const bool ok = allowed(dev, localai_ext_sm_read_new(sctx, w, streams));
        ggml_free(sctx);
        if (!ok) {
            return nullptr;
        }
    }
    ggml_tensor * out = localai_ext_sm_read_new(g.ctx0, w, streams);

    static std::atomic<bool> logged{false};
    localai_ext_rows_log_once(logged, "localai.sm.read");
    return out;
}

ggml_tensor * localai_ext_build_sm_write(const llm_graph_context & g, ggml_tensor * mix, ggml_tensor * w,
        ggml_tensor * streams, ggml_tensor * update) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    ggml_backend_dev_t     dev     = nullptr;
    localai_ext_allowed_fn allowed = nullptr;
    const int il = localai_ext_rows_layer_of(mix);
    if (!localai_ext_sm_wanted(g, streams, il, &dev, &allowed) || update == nullptr ||
            !localai_ext_rows_weight_ok(g, dev, mix) || !localai_ext_rows_weight_ok(g, dev, w)) {
        return nullptr;
    }
    const ggml_type row_type = localai_ext_rows_type();
    {
        ggml_init_params ip = {};
        ip.mem_size   = 8*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        const bool ok = allowed(dev, localai_ext_sm_write_new(sctx, mix, w, streams, update, row_type));
        ggml_free(sctx);
        if (!ok) {
            return nullptr;
        }
    }
    ggml_tensor * out = localai_ext_sm_write_new(g.ctx0, mix, w, streams, update, row_type);

    static std::atomic<bool> logged{false};
    localai_ext_rows_log_once(logged, "localai.sm.write");
    return out;
}
