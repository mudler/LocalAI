// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.gdp: when the node is emitted for a GDP layer of nemochonk (build_gdp), and the node
// itself. The preconditions come in a fixed order (see README.md): the switch, the context, the batch, the shapes, the
// weights, the device. Each one returns before a node of the graph is created, so on a refusal the graph is the upstream
// graph node for node. The device answers through the backend (the proc address ggml_backend_localai_ext_allowed).
//
// Two hook lines of build_gdp call it. localai_ext_build_gdp (the full form, the default) sits in front of the projections
// and builds them, the gates and the node; localai_ext_build_gdp_mixed (the forms of LLAMA_LOCALAI_EXT_GDP_FORM 1 and 2)
// sits after the convolution of the model graph. Both return the core output [V H, T S] that the upstream tail (the gate,
// the norm, the output projection) reads, or null.

#include "models.h"
#include "llama-impl.h"
#include "llama-memory-recurrent.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cmath>

typedef bool (*localai_ext_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

static ggml_tensor * localai_ext_gdp_refuse(const char * why, int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.gdp not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.gdp not used in layer %d: %s\n", __func__, il, why);
    }
    return nullptr;
}

// the checks shared by both hook lines, up to the device; returns the backend's answer function or null
static localai_ext_allowed_fn localai_ext_gdp_pre(const llm_graph_context & g, llm_graph_input_rs * inp, int form, int64_t h,
        int64_t d, int64_t v, int64_t r, int64_t d_conv, int il, ggml_backend_dev_t * dev_out) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the node reads F32 rows
        return nullptr;
    }
    // 1. the switch: LLAMA_LOCALAI_EXT_GDP (0 off, 1 on for every NVIDIA GPU with the kernels, unset Automatic); the form
    const int mode = localai_ext::gdp_mode();
    if (mode == 0 || il < 0 || localai_ext::gdp_form() != form) {
        return nullptr;
    }
    // 2. the context: a memory, no rollback of the recurrent rows (snapshots or replay take other graphs)
    if (inp == nullptr || inp->mctx == nullptr) {
        return nullptr;
    }
    if (g.cparams.n_rs_seq != 0 || g.cparams.rs_replay) {
        localai_ext_gdp_refuse("the context rolls back the recurrent states", il);
        return nullptr;
    }
    // 3. the batch: a prompt batch in the range of the node
    const int64_t n_seq_tokens = g.ubatch.n_seq_tokens;
    const int64_t n_seqs       = g.ubatch.n_seqs;
    if (n_seq_tokens < LOCALAI_EXT_GDP_MIN_TOKENS || n_seq_tokens > LOCALAI_EXT_GDP_MAX_TOKENS || n_seqs < 1 ||
            n_seqs > LOCALAI_EXT_GDP_MAX_SEQS || !g.ubatch.equal_seqs()) {
        return nullptr;
    }
    // 4. the shapes: heads of 128, 3 steps, 64 live value columns, a convolution of width 4
    if (d != LOCALAI_EXT_GDP_D || r != LOCALAI_EXT_GDP_STEPS || v != LOCALAI_EXT_GDP_V || d_conv != 4 || h < 1 || h > 256) {
        localai_ext_gdp_refuse("the layer does not have the shape of the kernels", il);
        return nullptr;
    }
    // 5. plain weights: no adapter
    if (g.loras != nullptr && !g.loras->empty()) {
        localai_ext_gdp_refuse("an adapter is active", il);
        return nullptr;
    }
    // 6. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        localai_ext_gdp_refuse("the layer runs on the CPU", il);
        return nullptr;
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_allowed_fn allowed = reg ? (localai_ext_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        localai_ext_gdp_refuse("the backend does not provide the op", il);
        return nullptr;
    }
    *dev_out = dev;
    return allowed;
}

static bool localai_ext_gdp_in_device(ggml_backend_dev_t dev, std::initializer_list<const ggml_tensor *> ts) {
    for (const ggml_tensor * t : ts) {
        if (t == nullptr || t->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(t->buffer))) {
            return false;
        }
    }
    return true;
}

// the gates of build_gdp (the same nodes): beta [R H, T S], g [H, T S]
static void localai_ext_gdp_gates(const llm_graph_context & g, ggml_tensor * x, ggml_tensor * w_beta, ggml_tensor * w_alpha,
        ggml_tensor * dt_b, ggml_tensor * a, float decay_min, ggml_tensor ** beta_out, ggml_tensor ** g_out) {
    ggml_context * ctx0 = g.ctx0;
    ggml_tensor * beta = ggml_sigmoid(ctx0, g.build_lora_mm(w_beta, x));
    ggml_tensor * gg   = ggml_softplus(ctx0, ggml_add(ctx0, g.build_lora_mm(w_alpha, x), dt_b));
    gg = ggml_mul(ctx0, gg, a);
    if (decay_min < 0.0f) {
        gg = ggml_clamp(ctx0, gg, decay_min, 0.0f);
    }
    *beta_out = beta;
    *g_out    = gg;
}

static void localai_ext_gdp_used(int form, int64_t n_seq_tokens, int64_t n_seqs) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.gdp used (form %d, %d tokens, %d seqs in the first batch)\n", __func__, form, (int) n_seq_tokens,
                (int) n_seqs);
    }
}

ggml_tensor * localai_ext_build_gdp(const llm_graph_context & g, llm_graph_input_rs * inp, ggml_tensor * x, ggml_tensor * wq,
        ggml_tensor * wk, ggml_tensor * wv, ggml_tensor * conv_w, ggml_tensor * w_beta, ggml_tensor * w_alpha, ggml_tensor * dt_b,
        ggml_tensor * a, float decay_min, int64_t h, int64_t d, int64_t v, int64_t r, int il) {
    ggml_backend_dev_t dev = nullptr;
    const localai_ext_allowed_fn allowed = localai_ext_gdp_pre(g, inp, 3, h, d, v, r, conv_w->ne[0], il, &dev);
    if (allowed == nullptr) {
        return nullptr;
    }
    const int64_t T = g.ubatch.n_seq_tokens, S = g.ubatch.n_seqs;
    const int64_t channels = h*(d + r*(d + v));
    ggml_tensor * conv_states_all = inp->mctx->get_r_l(il);
    ggml_tensor * ssm_states_all  = inp->mctx->get_s_l(il);
    if (conv_states_all == nullptr || ssm_states_all == nullptr || conv_states_all->type != GGML_TYPE_F32 ||
            ssm_states_all->type != GGML_TYPE_F32 || conv_states_all->ne[0] != 3*channels || ssm_states_all->ne[0] != d*d*h ||
            (int64_t) g.hparams.n_embd_r() != conv_states_all->ne[0] || (int64_t) g.hparams.n_embd_s() != ssm_states_all->ne[0] ||
            conv_w->ne[1] != channels || wq->ne[1] != h*d || wk->ne[1] != h*d*r || wv->ne[1] != h*v*r) {
        return localai_ext_gdp_refuse("the layer does not have the shape of the kernels", il);
    }
    if (!localai_ext_gdp_in_device(dev, { conv_w, conv_states_all, ssm_states_all })) {
        return localai_ext_gdp_refuse("a weight or a state is not in a buffer of the device of the layer", il);
    }

    const float eps      = 1e-6f/(float) d; // as build_gdn_l2_norm passes the eps of build_gdp to the RMS norm
    const float qk_scale = 1.0f/sqrtf((float) d);
    const int   flags    = localai_ext::gdp_mode() == 1 ? LOCALAI_EXT_GDP_FORCE : 0;

    // a prototype node of the real shapes in a scratch context, no data: may the backend run it on this device
    {
        ggml_init_params ip = {};
        ip.mem_size   = 16*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        ggml_tensor * xq     = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, h*d, T*S);
        ggml_tensor * xk     = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, h*d*r, T*S);
        ggml_tensor * xv     = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, h*v*r, T*S);
        ggml_tensor * window = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, 3*channels, S);
        ggml_tensor * cell   = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, 3*channels, S);
        ggml_tensor * gb     = ggml_new_tensor_3d(sctx, GGML_TYPE_F32, (1 + r)*h, T, S);
        ggml_tensor * state  = ggml_new_tensor_4d(sctx, GGML_TYPE_F32, d, d, h, S);
        ggml_tensor * scell  = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, d*d*h, S);
        ggml_tensor * proto  = localai_ext_gdp_conv_new(sctx, xq, xk, xv, window, cell, conv_w, gb, state, scell, eps, qk_scale, flags);
        const bool ok = allowed(dev, proto);
        ggml_free(sctx);
        if (!ok) {
            return localai_ext_gdp_refuse("the device does not take these shapes, or it is not one where the switch is on", il);
        }
    }

    ggml_context * ctx0 = g.ctx0;
    ggml_tensor * xq = g.build_lora_mm(wq, x);
    ggml_tensor * xk = g.build_lora_mm(wk, x);
    ggml_tensor * xv = g.build_lora_mm(wv, x);
    ggml_tensor * beta = nullptr, * gg = nullptr;
    localai_ext_gdp_gates(g, x, w_beta, w_alpha, dt_b, a, decay_min, &beta, &gg);

    // the state rows of the ubatch (the reads of the upstream graph: build_conv_state and build_rs), then the cells the
    // upstream graph copies the new states into
    const auto    head   = inp->mctx->get_head();
    ggml_tensor * window = g.build_rs(inp, conv_states_all, (int32_t) conv_states_all->ne[0], (int32_t) S);
    g.cb(window, "conv_states", il);
    ggml_tensor * state = g.build_rs(inp, ssm_states_all, (int32_t) ssm_states_all->ne[0], (int32_t) S);
    state = ggml_reshape_4d(ctx0, state, d, d, h, S);
    ggml_tensor * cell  = ggml_view_2d(ctx0, conv_states_all, conv_states_all->ne[0], S, conv_states_all->nb[1],
            head*conv_states_all->nb[1]);
    ggml_tensor * scell = ggml_view_2d(ctx0, ssm_states_all, ssm_states_all->ne[0], S, ssm_states_all->nb[1],
            head*ssm_states_all->nb[1]);

    // the gates in one tensor, g then beta (the node has one source for both)
    ggml_tensor * gb = ggml_reshape_3d(ctx0, ggml_concat(ctx0, gg, beta, 0), (1 + r)*h, T, S);
    ggml_tensor * out = localai_ext_gdp_conv_new(ctx0, xq, xk, xv, window, cell, conv_w, gb, state, scell, eps, qk_scale, flags);
    g.cb(out, "attn_output", il);
    // the node writes both cells; keep it in the graph in any case
    ggml_build_forward_expand(g.gf, out);
    localai_ext_gdp_used(3, T, S);
    return ggml_reshape_2d(ctx0, out, v*h, T*S);
}

ggml_tensor * localai_ext_build_gdp_mixed(const llm_graph_context & g, llm_graph_input_rs * inp, ggml_tensor * mixed,
        ggml_tensor * value, ggml_tensor * gg, ggml_tensor * beta, int64_t h, int64_t d, int64_t v, int64_t r, int il) {
    const int form = localai_ext::gdp_form();
    if (form != 1 && form != 2) {
        return nullptr;
    }
    ggml_backend_dev_t dev = nullptr;
    const localai_ext_allowed_fn allowed = localai_ext_gdp_pre(g, inp, form, h, d, v, r, 4, il, &dev);
    if (allowed == nullptr) {
        return nullptr;
    }
    const int64_t T = g.ubatch.n_seq_tokens, S = g.ubatch.n_seqs;
    const int64_t channels = h*(d + r*(d + v));
    ggml_tensor * ssm_states_all = inp->mctx->get_s_l(il);
    if (ssm_states_all == nullptr || ssm_states_all->type != GGML_TYPE_F32 || ssm_states_all->ne[0] != d*d*h ||
            (int64_t) g.hparams.n_embd_s() != ssm_states_all->ne[0] || mixed->type != GGML_TYPE_F32 || !ggml_is_contiguous(mixed) ||
            ggml_nelements(mixed) != channels*T*S || gg->type != GGML_TYPE_F32 || ggml_nelements(gg) != h*T*S ||
            beta->type != GGML_TYPE_F32 || ggml_nelements(beta) != r*h*T*S) {
        return localai_ext_gdp_refuse("the layer does not have the shape of the kernels", il);
    }
    if (!localai_ext_gdp_in_device(dev, { ssm_states_all })) {
        return localai_ext_gdp_refuse("a state is not in a buffer of the device of the layer", il);
    }
    const float eps      = 1e-6f/(float) d;
    const float qk_scale = 1.0f/sqrtf((float) d);
    const int   flags    = localai_ext::gdp_mode() == 1 ? LOCALAI_EXT_GDP_FORCE : 0;
    {
        ggml_init_params ip = {};
        ip.mem_size   = 16*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        ggml_tensor * m     = ggml_new_tensor_3d(sctx, GGML_TYPE_F32, channels, T, S);
        ggml_tensor * g3    = ggml_new_tensor_3d(sctx, GGML_TYPE_F32, h, T, S);
        ggml_tensor * b3    = ggml_new_tensor_3d(sctx, GGML_TYPE_F32, r*h, T, S);
        ggml_tensor * state = ggml_new_tensor_4d(sctx, GGML_TYPE_F32, d, d, h, S);
        ggml_tensor * scell = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, d*d*h, S);
        ggml_tensor * vp    = form == 1 ? ggml_new_tensor_4d(sctx, GGML_TYPE_F32, d, h, r, T*S) : nullptr;
        ggml_tensor * proto = localai_ext_gdp_mixed_new(sctx, m, g3, b3, state, scell, vp, v, eps, qk_scale, flags);
        const bool ok = allowed(dev, proto);
        ggml_free(sctx);
        if (!ok) {
            return localai_ext_gdp_refuse("the device does not take these shapes, or it is not one where the switch is on", il);
        }
    }
    ggml_context * ctx0 = g.ctx0;
    ggml_tensor * vp = form == 1 ? ggml_pad(ctx0, value, d - v, 0, 0, 0) : nullptr; // the PAD of build_gdp
    const auto    head  = inp->mctx->get_head();
    ggml_tensor * state = ggml_reshape_4d(ctx0, g.build_rs(inp, ssm_states_all, (int32_t) ssm_states_all->ne[0], (int32_t) S), d, d, h, S);
    ggml_tensor * scell = ggml_view_2d(ctx0, ssm_states_all, ssm_states_all->ne[0], S, ssm_states_all->nb[1],
            head*ssm_states_all->nb[1]);
    ggml_tensor * out = localai_ext_gdp_mixed_new(ctx0, ggml_reshape_3d(ctx0, mixed, channels, T, S), ggml_reshape_3d(ctx0, gg, h, T, S),
            ggml_reshape_3d(ctx0, beta, r*h, T, S), state, scell, vp, v, eps, qk_scale, flags);
    g.cb(out, "attn_output", il);
    ggml_build_forward_expand(g.gf, out);
    localai_ext_gdp_used(form, T, S);
    return ggml_reshape_2d(ctx0, out, v*h, T*S);
}
