// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// The model builder side of localai.gdn: when the node is emitted for a gated delta net layer of qwen4exp, and the node
// itself. The preconditions come in a fixed order (see README.md): the switch, the context, the batch, the shapes, the
// weights, the device. Each one returns before a node of the graph is created, so on a refusal the graph is the upstream
// graph node for node. The device answers through the backend (the proc address ggml_backend_localai_ext_allowed).

#include "models.h"
#include "llama-impl.h"
#include "llama-memory-hybrid.h"
#include "llama-memory-recurrent.h"

#include "localai-ext-builder.h"
#include "../../ggml/src/localai-ext/localai-ext.h"
#include "../../ggml/src/localai-ext/localai-ext-switches.h"

#include <atomic>
#include <cmath>
#include <memory>

typedef bool (*localai_ext_allowed_fn)(ggml_backend_dev_t dev, const ggml_tensor * op);

static ggml_tensor * localai_ext_gdn_refuse(const char * why, int il) {
    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.gdn not used: %s (layer %d)\n", __func__, why, il);
    } else if (localai_ext::trace()) {
        LLAMA_LOG_INFO("%s: localai.gdn not used in layer %d: %s\n", __func__, il, why);
    }
    return nullptr;
}

// The recurrent memory context of a graph: the context itself, or the recurrent part of a hybrid one.
static const llama_memory_recurrent_context * localai_ext_gdn_recr(const llama_memory_context_i * mctx) {
    if (const auto * r = dynamic_cast<const llama_memory_recurrent_context *>(mctx)) {
        return r;
    }
    if (const auto * h = dynamic_cast<const llama_memory_hybrid_context *>(mctx)) {
        return h->get_recr();
    }
    return nullptr;
}

// LocalAI 0376: the node can read the qkv rows as BF16, which the int8 matmul of the CUDA backend writes from its epilogue (a
// cast of the matmul, fused there); the F32 rows are then not written. The values are rounded once more (to BF16) before the
// convolution: a change of the output. The backend decides (LLAMA_LOCALAI_GDN_QKV_BF16, read there): it accepts a prototype
// with BF16 rows only while the switch is on and its int8 path takes the weight.
// The matmul whose result x is (a reshape of it with all its values), or null.
static ggml_tensor * localai_ext_gdn_x_matmul(ggml_tensor * x) {
    ggml_tensor * t = x;
    while (t->op == GGML_OP_RESHAPE) {
        t = t->src[0];
    }
    return t->op == GGML_OP_MUL_MAT && t->type == GGML_TYPE_F32 && ggml_is_contiguous(t) && ggml_nelements(t) == ggml_nelements(x) ? t : nullptr;
}

// No sequence of the ubatch replays pending tokens (the last ubatch was not a check of drafts, or none was kept).
static bool localai_ext_gdn_no_replay(const llama_memory_recurrent_context * recr, int64_t n_seqs) {
    if (recr == nullptr) {
        return false;
    }
    for (int64_t s = 0; s < n_seqs; ++s) {
        if (recr->get_rs_rep((int) s) != 0) {
            return false;
        }
    }
    return true;
}

// A graph built with localai.gdn in a replay context has no node for the replay of pending tokens, so it can be used
// again only for a ubatch that replays none. This input sets nothing; it only refuses the reuse.
class localai_ext_gdn_replay_guard : public llm_graph_input_i {
public:
    void set_input(const llama_ubatch * ubatch) override {
        GGML_UNUSED(ubatch);
    }

    bool can_reuse(const llm_graph_params & params) override {
        return localai_ext_gdn_no_replay(localai_ext_gdn_recr(params.mctx), params.ubatch.n_seqs);
    }
};

ggml_tensor * localai_ext_build_gdn(const llm_graph_context & g, llm_graph_input_rs * inp, ggml_tensor * conv_states_all,
        ggml_tensor * ssm_states_all, ggml_tensor * x, ggml_tensor * conv_w, ggml_tensor * gate, ggml_tensor * beta,
        int64_t n_k_heads, int64_t n_v_heads, int64_t head_dim, float eps_norm, int il) {
    if (!localai_ext_act_f32(g)) { // upstream BF16 activations (--act-type bf16): the extension ops read F32 streams
        return nullptr;
    }
    // 1. the switch: LLAMA_LOCALAI_EXT_GDN (0 off, 1 on for every NVIDIA GPU with the kernels, unset Automatic)
    const int mode = localai_ext::gdn_mode();
    if (mode == 0 || il < 0) {
        return nullptr;
    }

    // 2. the context: a memory, and no rollback snapshots of the recurrent rows (they take other graphs for the
    // convolution and the state). A context that rolls back by replay (rs_replay, the target of a drafter) takes the node
    // for a ubatch that replays no pending token and is too long to stay pending itself: the replay of nothing and the
    // plain chain are the same values, and only the layout of the conv history differs (built below).
    if (inp == nullptr || inp->mctx == nullptr || conv_states_all == nullptr || ssm_states_all == nullptr) {
        return nullptr;
    }
    const bool replay = g.cparams.rs_replay;
    if (g.cparams.n_rs_seq != 0 && !replay) {
        return localai_ext_gdn_refuse("the context snapshots the recurrent states", il);
    }
    // the conv history of a replay row: [channels, window + pending] (build_conv_state_replay)
    const int64_t n_hist = replay ? 3 + (int64_t) g.cparams.n_rs_seq + 1 : 3;
    if (replay) {
        if (!localai_ext::gdn_replay_on()) {
            return localai_ext_gdn_refuse("the context replays the recurrent states (localai_ext_gdn_replay off)", il);
        }
        if (!inp->has_rep || g.ubatch.n_seq_tokens <= (int64_t) g.cparams.n_rs_seq + 1) {
            return nullptr;
        }
        if (!localai_ext_gdn_no_replay(inp->mctx, g.ubatch.n_seqs)) {
            if (localai_ext::trace()) {
                LLAMA_LOG_INFO("%s: localai.gdn not used in layer %d: the ubatch replays pending tokens\n", __func__, il);
            }
            return nullptr;
        }
    }

    // 3. the batch: a prompt batch in the range of the convolution kernel
    const int64_t n_seq_tokens = g.ubatch.n_seq_tokens;
    const int64_t n_seqs       = g.ubatch.n_seqs;
    if (n_seq_tokens < LOCALAI_EXT_GDN_MIN_TOKENS || n_seq_tokens > LOCALAI_EXT_GDN_MAX_TOKENS || n_seqs < 1 ||
            n_seqs > LOCALAI_EXT_GDN_MAX_SEQS) {
        return nullptr;
    }

    // 4. the shapes: 16 q/k heads and 32 value heads of 128, a convolution of width 4 over all the channels, F32 rows
    const int64_t channels = 2*n_k_heads*head_dim + n_v_heads*head_dim;
    if (head_dim != 128 || n_k_heads != 16 || n_v_heads != 32 || conv_w->ne[0] != 4 || conv_w->ne[1] != channels ||
            x->type != GGML_TYPE_F32 || x->ne[0] != channels || x->ne[1] != n_seq_tokens || x->ne[2] != n_seqs ||
            conv_states_all->type != GGML_TYPE_F32 || ssm_states_all->type != GGML_TYPE_F32 ||
            conv_states_all->ne[0] != n_hist*channels || ssm_states_all->ne[0] != head_dim*head_dim*n_v_heads ||
            (int64_t) g.hparams.n_embd_s() != ssm_states_all->ne[0]) {
        return localai_ext_gdn_refuse("the layer does not have the shape of the kernels", il);
    }

    // 5. plain weights: no adapter
    if (g.loras != nullptr && !g.loras->empty()) {
        return localai_ext_gdn_refuse("an adapter is active", il);
    }

    // 6. the device of the layer, through the backend
    ggml_backend_dev_t dev = g.model.dev_layer(il);
    if (dev == nullptr || ggml_backend_dev_type(dev) == GGML_BACKEND_DEVICE_TYPE_CPU) {
        return localai_ext_gdn_refuse("the layer runs on the CPU", il);
    }
    ggml_backend_reg_t reg = ggml_backend_dev_backend_reg(dev);
    const localai_ext_allowed_fn allowed = reg ? (localai_ext_allowed_fn) ggml_backend_reg_get_proc_address(reg, "ggml_backend_localai_ext_allowed") : nullptr;
    if (allowed == nullptr) {
        return localai_ext_gdn_refuse("the backend does not provide the op", il);
    }
    for (ggml_tensor * t : { conv_w, conv_states_all, ssm_states_all }) {
        if (t->buffer == nullptr || !ggml_backend_dev_supports_buft(dev, ggml_backend_buffer_get_type(t->buffer))) {
            return localai_ext_gdn_refuse("a weight or a state is not in a buffer of the device of the layer", il);
        }
    }

    const float eps      = eps_norm/(float) head_dim; // as build_gdn_l2_norm passes it to the RMS norm
    const float qk_scale = 1.0f/sqrtf((float) head_dim);
    const int   flags    = mode == 1 ? LOCALAI_EXT_GDN_FORCE : 0;

    // a prototype node of the real shapes in a scratch context, no data: may the backend run it on this device. LocalAI 0376:
    // first with BF16 rows cast from the matmul of x; the backend takes them only while its switch is on and its int8 matmul
    // writes them (else the F32 rows would be written as well)
    ggml_tensor * x_mm = localai_ext_gdn_x_matmul(x);
    {
        ggml_init_params ip = {};
        ip.mem_size   = 16*ggml_tensor_overhead() + 1024;
        ip.no_alloc   = true;
        ggml_context * sctx = ggml_init(ip);
        if (sctx == nullptr) {
            return nullptr;
        }
        ggml_tensor * window = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, 3*channels, n_seqs);
        ggml_tensor * cell   = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, 3*channels, n_seqs);
        ggml_tensor * state  = ggml_new_tensor_4d(sctx, GGML_TYPE_F32, head_dim, head_dim, n_v_heads, n_seqs);
        ggml_tensor * scell  = ggml_new_tensor_2d(sctx, GGML_TYPE_F32, head_dim*head_dim*n_v_heads, n_seqs);
        if (x_mm != nullptr) {
            ggml_tensor * xb    = ggml_reshape_3d(sctx, ggml_cast(sctx, x_mm, GGML_TYPE_BF16), channels, n_seq_tokens, n_seqs);
            ggml_tensor * proto = localai_ext_gdn_new(sctx, xb, window, cell, conv_w, gate, beta, state, scell, eps, qk_scale, flags);
            if (!allowed(dev, proto)) {
                x_mm = nullptr;
            }
        }
        ggml_tensor * proto  = localai_ext_gdn_new(sctx, x, window, cell, conv_w, gate, beta, state, scell, eps, qk_scale, flags);
        const bool ok = x_mm != nullptr || allowed(dev, proto);
        ggml_free(sctx);
        if (!ok) {
            return localai_ext_gdn_refuse("the device does not take these shapes, or it is not one where the switch is on", il);
        }
    }

    // the state rows of the ubatch (the reads of the upstream graph: build_conv_state_at and build_rs), then the cells the
    // upstream graph copies the new states into
    ggml_context * ctx0 = g.ctx0;
    const auto     head = inp->mctx->get_head();
    if (x_mm != nullptr) { // LocalAI 0376: the BF16 rows; the matmul has no other reader
        x = ggml_reshape_3d(ctx0, ggml_cast(ctx0, x_mm, GGML_TYPE_BF16), channels, n_seq_tokens, n_seqs);
        g.cb(x, "linear_attn_qkv_bf16", il);
    }

    ggml_tensor * window = g.build_rs(inp, conv_states_all, (int32_t) conv_states_all->ne[0], (int32_t) n_seqs);
    g.cb(window, "conv_state_at", il);
    ggml_tensor * state = g.build_rs(inp, ssm_states_all, (int32_t) ssm_states_all->ne[0], (int32_t) n_seqs);
    state = ggml_reshape_4d(ctx0, state, head_dim, head_dim, n_v_heads, n_seqs);
    g.cb(state, "state_predelta", il);

    ggml_tensor * cell = nullptr;
    if (replay) {
        // the window is the first 3 columns of the history (no token is replayed), channels first: the node reads it
        // as entry j of channel c at 3*c + j, so it gets a transposed copy (3*channels floats a sequence)
        ggml_tensor * hist = ggml_reshape_3d(ctx0, window, channels, n_hist, n_seqs);
        ggml_tensor * wcol = ggml_view_3d(ctx0, hist, channels, 3, n_seqs, hist->nb[1], hist->nb[2], 0);
        window = ggml_reshape_2d(ctx0, ggml_cont(ctx0, ggml_permute(ctx0, wcol, 1, 0, 2, 3)), 3*channels, n_seqs);
        g.cb(window, "conv_state_at", il);
        ggml_build_forward_expand(g.gf, window); // read before the history is written below
        // the node writes its new window into a scratch copy; the history gets the last 3 columns of x, the values the
        // replay graph commits for a ubatch this long. Built from the window columns, so that the write into the history
        // comes after the read of it
        cell = ggml_cont(ctx0, window);
        ggml_tensor * x3   = ggml_view_3d(ctx0, x, channels, 3, n_seqs, x->nb[1], x->nb[2], (n_seq_tokens - 3)*x->nb[1]);
        if (x3->type != GGML_TYPE_F32) {
            x3 = ggml_cast(ctx0, x3, GGML_TYPE_F32); // LocalAI 0376: the history keeps F32 values (the BF16 ones, exact)
        }
        ggml_tensor * cols = ggml_concat(ctx0, wcol, x3, 1);
        ggml_tensor * tail = ggml_view_3d(ctx0, cols, channels, 3, n_seqs, cols->nb[1], cols->nb[2], 3*cols->nb[1]);
        ggml_tensor * hall = ggml_reshape_3d(ctx0, conv_states_all, channels, n_hist, conv_states_all->ne[1]);
        ggml_tensor * hdst = ggml_view_3d(ctx0, hall, channels, 3, n_seqs, hall->nb[1], hall->nb[2], head*hall->nb[2]);
        ggml_build_forward_expand(g.gf, ggml_cpy(ctx0, tail, hdst));
        g.res->add_input(std::make_unique<localai_ext_gdn_replay_guard>());
        // the replay inputs stay in the graph, so they are allocated and set_input_rep can write them, even when no
        // layer of the graph reads them
        ggml_build_forward_expand(g.gf, inp->rep_n);
        ggml_build_forward_expand(g.gf, inp->rep_cols);
    } else {
        cell = ggml_view_2d(ctx0, conv_states_all, conv_states_all->ne[0], n_seqs, conv_states_all->nb[1],
                head*conv_states_all->nb[1]);
    }
    ggml_tensor * scell = ggml_view_2d(ctx0, ssm_states_all, ssm_states_all->ne[0], n_seqs, ssm_states_all->nb[1],
            head*ssm_states_all->nb[1]);

    ggml_tensor * out = localai_ext_gdn_new(ctx0, x, window, cell, conv_w, gate, beta, state, scell, eps, qk_scale, flags);
    g.cb(out, "attn_output", il);
    // the node writes both cells, and nothing reads its result before the norm; keep it in the graph in any case
    ggml_build_forward_expand(g.gf, out);

    static std::atomic<bool> logged{false};
    if (!logged.exchange(true)) {
        LLAMA_LOG_INFO("%s: localai.gdn used (%d tokens, %d seqs in the first batch)\n", __func__, (int) n_seq_tokens, (int) n_seqs);
    }
    return out;
}
