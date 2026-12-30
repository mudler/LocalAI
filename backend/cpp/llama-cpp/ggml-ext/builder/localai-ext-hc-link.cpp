// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of the hc link (LLAMA_LOCALAI_EXT_HC_LINK, localai-ext-hc-link.h), qwen4exp only. An update node
// of the streams (localai.hc.post after the attention or GDN block, localai.ffn.post after the feed-forward block) takes
// its linked form when the next mix of the model reads its result directly and will be a localai.hc.pre node: the
// feed-forward mix of the same layer after the first half, the attention mix of the next layer after the second half.
// The checks come in a fixed order: the switch, the update node, the next mix (its weights, and nothing between the
// update and the mix that reads the streams with an upstream op: a per-layer embedding module, a layer input tap, a
// control vector), the answer of localai.hc.pre for the next mix, the device. On any failure the plain node stays.
// localai.hc.pre then takes the link only when its input is the stream view of the linked node and its norm weight is the
// one the update used, so a wrong guess here costs one unused image, never a wrong value.

#include "models.h"
#include "llama-impl.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cstring>

typedef bool (*localai_ext_link_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

ggml_tensor * localai_ext_build_hc_link(const llm_graph_context & g, ggml_tensor * post, ggml_tensor * inject, const int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    // 1. the switch, the model, a layer of the trunk
    if (localai_ext::hc_link_mode() == 0 || post == nullptr || inject == nullptr || g.model.arch != LLM_ARCH_QWEN4EXP ||
            il < 0 || il >= g.n_layer) {
        return post;
    }
    // 2. a plain update node of the extension
    const char * id = localai_ext_op_id(post);
    if (id == nullptr || (strcmp(id, LOCALAI_EXT_OP_HC_POST) != 0 && strcmp(id, LOCALAI_EXT_OP_FFN_POST) != 0) ||
            (localai_ext_get_params(post).flags & LOCALAI_EXT_POST_LINK) || post->ne[3] != 1) {
        return post;
    }
    // 3. the mix of this half: a localai.hc.pre node, whose norm weight says which half this is
    const ggml_tensor * mix = inject->view_src;
    const char * mix_id = localai_ext_op_id(mix);
    if (mix_id == nullptr || strcmp(mix_id, LOCALAI_EXT_OP_HC_PRE) != 0) {
        return post;
    }
    const auto & layers = g.model.layers;
    const ggml_tensor * w_this = mix->src[1];
    int il_next = -1;
    ggml_tensor * wn = nullptr, * wd = nullptr, * wu = nullptr, * wi = nullptr, * wdi = nullptr;
    if (w_this == layers[il].hc_attn_norm) {
        // the first half: the feed-forward mix of the same layer follows the update directly
        il_next = il;
        wn = layers[il].hc_ffn_norm; wd = layers[il].hc_ffn_down; wu = layers[il].hc_ffn_up; wi = layers[il].hc_ffn_inject; wdi = layers[il].hc_ffn_down_inject;
    } else if (w_this == layers[il].hc_ffn_norm && il + 1 < g.n_layer) {
        // the second half: the attention mix of the next layer, unless something reads the streams in between
        il_next = il + 1;
        const bool tap = (size_t) il_next < g.cparams.embeddings_layer_inp.size() && g.cparams.embeddings_layer_inp[il_next];
        if (g.hparams.is_ple(il_next) || tap || (g.cvec != nullptr && g.cvec->tensor_for(il) != nullptr)) {
            return post;
        }
        wn = layers[il_next].hc_attn_norm; wd = layers[il_next].hc_attn_down; wu = layers[il_next].hc_attn_up; wi = layers[il_next].hc_attn_inject; wdi = layers[il_next].hc_attn_down_inject;
    } else {
        return post;
    }
    // 4. the next mix is a localai.hc.pre node of the split layout: ask its decision with a stream of the type of this update
    if (wdi != nullptr || wn == nullptr || wd == nullptr || wu == nullptr || wi == nullptr) {
        return post;
    }
    const float eps = g.hparams.f_norm_rms_eps;
    {
        ggml_init_params ip = {};
        ip.mem_size   = 4*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return post;
        }
        ggml_tensor * x = ggml_new_tensor_3d(sctx, post->type, post->ne[0], post->ne[1], post->ne[2]);
        const bool ok = localai_ext_hc_pre_would_build(g, x, wn, wd, wu, wi, nullptr, eps, il_next);
        ggml_free(sctx);
        if (!ok) {
            return post;
        }
    }
    // 5. the device of the layer, through the backend: the linked node, its switch and the shapes its kernel takes
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU || wn->buffer == nullptr ||
            !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(wn->buffer))) {
        return post;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_link_allowed_fn allowed = reg ? (localai_ext_link_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return post;
    }
    // the inject step (LLAMA_LOCALAI_EXT_HC_LINK_INJECT, a numerics variant) for Q8_0 inject rows; when the backend does
    // not take it, the exact link
    ggml_tensor * linked = nullptr;
    if (localai_ext::hc_link_inject_on() && wi->type == GGML_TYPE_Q8_0) {
        linked = localai_ext_link_post_new(g.ctx0, post, wn, eps, wi);
        if (!allowed(dev, linked)) {
            linked = nullptr;
        }
    }
    if (linked == nullptr) {
        linked = localai_ext_link_post_new(g.ctx0, post, wn, eps);
        if (!allowed(dev, linked)) {
            return post;
        }
    }

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("localai ext: the hc link is used (%s writes the image of the next mix%s)\n", id,
            localai_ext_link_has_inject(linked) ? " and its inject rows" : "");
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("localai ext: hc link in layer %d (%s)\n", il, id);
    }
    return localai_ext_link_stream(g.ctx0, linked, post->ne[0], post->ne[1], post->ne[2]);
}
