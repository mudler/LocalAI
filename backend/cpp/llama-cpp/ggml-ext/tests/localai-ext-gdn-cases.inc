// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of localai.gdn (localai-ext-gdn.h), included by localai-ext-test-cases.inc.
//
//   LOCALAI_GDN         the node against the CPU reference (NMSE): the new convolution window, the core output and the
//                       new state that the node writes into its cells
//   LOCALAI_GDN_EXACT   the node and the upstream nodes of build_layer_attn_linear it stands for (CONCAT, the store,
//                       SSM_CONV, SILU, the views, RMS_NORM with SCALE, GATED_DELTA_NET) in one graph, on the same backend:
//                       every value of the three results must have the same bits. Valid where the upstream graph runs
//                       the kernels of 0109 and 0128 (Thor, GB10, the RTX 5090 with the automatic choice).
//   LOCALAI_GDN with bf16=1: the qkv rows as BF16 (0376, LLAMA_LOCALAI_GDN_QKV_BF16=1; the backend skips the case while
//                       the switch is off) against the CPU reference of the same BF16 rows
//
// The node writes its cells in place, as in the model: the window of the node is its convolution cell and its state is
// its state cell. The upstream side has its own copies of both, with the same values (initialize_tensors fills a tensor
// from its name without the last character, so conv1 and conv2, state1 and state2 are equal).

struct test_localai_gdn : public test_case {
    const int64_t n_tokens;
    const int64_t n_seqs;
    const bool    wide;  // x is the qkv part of the wider qkvz rows (12288 floats per token), as in the model
    const bool    exact;
    const bool    bf16;  // x is BF16 (a cast of the F32 rows), 0376

    static constexpr int64_t D   = 128;
    static constexpr int64_t H_k = 16;
    static constexpr int64_t H   = 32;
    static constexpr int64_t C   = 2*H_k*D + H*D;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return exact ? "LOCALAI_GDN_EXACT" : "LOCALAI_GDN";
    }

    std::string vars() override {
        return bf16 ? VARS_TO_STR4(n_tokens, n_seqs, wide, bf16) : VARS_TO_STR3(n_tokens, n_seqs, wide);
    }

    // the reference sums the norms in F64 and keeps q, k and v in F32; the kernels round them to BF16
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 5e-4;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; }

    double err(const float * a, const float * b, size_t n) override {
        if (!exact) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        size_t bad = 0;
        for (size_t i = 0; i < half; i++) {
            bad += memcmp(&a[i], &a[half + i], sizeof(float)) != 0 && a[i] != a[half + i];
        }
        return (double) bad / (double) half;
    }

    test_localai_gdn(int64_t n_tokens = 512, int64_t n_seqs = 1, bool wide = true, bool exact = false, bool bf16 = false)
        : n_tokens(n_tokens), n_seqs(n_seqs), wide(wide), exact(exact), bf16(bf16) {
        GGML_ASSERT(!(exact && bf16));
    }

    // equal values for the tensors of the two sides: the seed is the name without its last character
    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            if (t->view_src != nullptr || t->op != GGML_OP_NONE) {
                continue;
            }
            const std::string name = ggml_get_name(t);
            const std::string base = name.empty() ? name : name.substr(0, name.size() - 1);
            float lo = -1.0f, hi = 1.0f;
            if (base == "w") {
                lo = -0.5f; hi = 0.5f;
            } else if (base == "g") {
                lo = -1.5f; hi = -0.01f; // log decays
            } else if (base == "beta") {
                lo = 0.05f; hi = 0.95f;
            } else if (base == "state") {
                lo = -0.1f; hi = 0.1f;
            }
            std::mt19937 rng((uint32_t) std::hash<std::string>{}(base));
            std::uniform_real_distribution<float> dist(lo, hi);
            std::vector<float> data(ggml_nelements(t));
            for (float & v : data) {
                v = dist(rng);
            }
            ggml_backend_tensor_set(t, data.data(), 0, data.size()*sizeof(float));
        }
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        const int64_t T = n_tokens, S = n_seqs;
        const int64_t row = wide ? 12288 : C;
        ggml_tensor * x;
        {
            ggml_tensor * xr = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, row, T, S);
            ggml_set_name(xr, "xx");
            x = wide ? ggml_view_3d(ctx, xr, C, T, S, xr->nb[1], xr->nb[2], 0) : xr;
            if (bf16) {
                x = ggml_cast(ctx, x, GGML_TYPE_BF16);
            }
        }
        ggml_tensor * w    = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 4, C);      ggml_set_name(w, "ww");
        ggml_tensor * g    = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, 1, H, T, S); ggml_set_name(g, "gg");
        ggml_tensor * beta = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, 1, H, T, S); ggml_set_name(beta, "betaa");

        // the node: its window is its convolution cell, its state is its state cell (in place, as in the model)
        ggml_tensor * conv1  = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 3*C, S);            ggml_set_name(conv1, "conv1");
        ggml_tensor * state1 = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, D, D, H, S);         ggml_set_name(state1, "state1");
        ggml_tensor * scell1 = ggml_reshape_2d(ctx, state1, D*D*H, S);

        const float eps = 1e-6f/(float) D;
        ggml_tensor * node = localai_ext_gdn_new(ctx, x, conv1, conv1, w, g, beta, state1, scell1, eps, 1.0f/sqrtf((float) D),
                LOCALAI_EXT_GDN_FORCE);
        ggml_set_name(node, "localai_gdn");

        auto flat = [&](ggml_tensor * t) {
            return ggml_reshape_1d(ctx, ggml_is_contiguous(t) ? t : ggml_cont(ctx, t), ggml_nelements(t));
        };
        // the window, the core output, the state; the cells are read by the last concat, after the node has run
        ggml_tensor * out = ggml_concat(ctx, flat(conv1), ggml_concat(ctx, flat(node), flat(state1), 0), 0);

        if (exact) {
            ggml_tensor * conv2  = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 3*C, S);    ggml_set_name(conv2, "conv2");
            ggml_tensor * state2 = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, D, D, H, S); ggml_set_name(state2, "state2");

            // build_conv_state_at and build_conv_state_store
            ggml_tensor * window = ggml_reshape_3d(ctx, conv2, 3, C, S);
            ggml_tensor * cat    = ggml_concat(ctx, window, ggml_transpose(ctx, x), 0);
            ggml_tensor * last   = ggml_view_3d(ctx, cat, 3, C, S, cat->nb[1], cat->nb[2], ggml_row_size(cat->type, T));
            ggml_tensor * cell   = ggml_view_2d(ctx, conv2, 3*C, S, conv2->nb[1], 0);
            ggml_tensor * stored = ggml_cpy(ctx, last, cell);

            ggml_tensor * conv = ggml_silu(ctx, ggml_ssm_conv(ctx, cat, w));
            const size_t nb1 = ggml_row_size(conv->type, C);
            ggml_tensor * q = ggml_view_4d(ctx, conv, D, H_k, T, S, ggml_row_size(conv->type, D), nb1, nb1*T, 0);
            ggml_tensor * k = ggml_view_4d(ctx, conv, D, H_k, T, S, ggml_row_size(conv->type, D), nb1, nb1*T,
                    ggml_row_size(conv->type, H_k*D));
            ggml_tensor * v = ggml_view_4d(ctx, conv, D, H, T, S, ggml_row_size(conv->type, D), nb1, nb1*T,
                    ggml_row_size(conv->type, 2*H_k*D));
            q = ggml_scale(ctx, ggml_rms_norm(ctx, q, eps), 1.0f/sqrtf((float) D));
            k = ggml_scale(ctx, ggml_rms_norm(ctx, k, eps), 1.0f/sqrtf((float) D));

            ggml_tensor * r = ggml_gated_delta_net_ext(ctx, q, k, v, g, beta, state2, nullptr, nullptr, nullptr, nullptr, false);
            ggml_tensor * attn = ggml_view_1d(ctx, r, D*H*T*S, 0);
            ggml_tensor * news = ggml_view_1d(ctx, r, D*D*H*S, ggml_row_size(r->type, D*H*T*S));

            // the store first: the graph then has CONCAT, VIEW, VIEW, CPY, SSM_CONV, SILU in a row, as the model graph
            // has, and the convolution of 0109 takes it
            ggml_tensor * up = ggml_concat(ctx, flat(stored), ggml_concat(ctx, flat(attn), flat(news), 0), 0);
            out = ggml_concat(ctx, out, up, 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_gdn_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // the model: the qkv part of the qkvz rows, one to four sequences, token counts around a chunk of 16 and the batch sizes
    for (int64_t n_tokens : { 512, 517, 1000, 2048, 4096 }) {
        test_cases.emplace_back(new test_localai_gdn(n_tokens, 1, true, true));
    }
    for (int64_t n_seqs : { 2, 4 }) {
        test_cases.emplace_back(new test_localai_gdn(512, n_seqs, true, true));
        test_cases.emplace_back(new test_localai_gdn(600, n_seqs, false, true));
    }
    test_cases.emplace_back(new test_localai_gdn(512, 1, false, true));
    // against the CPU reference (short batches: the reference is a plain loop)
    test_cases.emplace_back(new test_localai_gdn(64, 1, true, false));
    test_cases.emplace_back(new test_localai_gdn(77, 2, false, false));
    test_cases.emplace_back(new test_localai_gdn(512, 1, true, false));
    // 0376: BF16 qkv rows
    test_cases.emplace_back(new test_localai_gdn(512, 1, false, false, true));
    test_cases.emplace_back(new test_localai_gdn(77, 2, false, false, true));
}

static void localai_ext_register_gdn_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    test_cases.emplace_back(new test_localai_gdn(4096, 1, true, false));
    test_cases.emplace_back(new test_localai_gdn(2048, 1, true, false));
}
