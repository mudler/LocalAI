// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of localai.gdp (localai-ext-gdp.h), included by localai-ext-test-cases.inc.
//
//   LOCALAI_GDP         the node against the CPU reference (NMSE): the new convolution window (full form), the live core
//                       output and the new state that the node writes into its cells
//   LOCALAI_GDP_EXACT   the node and the upstream nodes of build_gdp it stands for (CONCAT, the store, SSM_CONV, SILU, the
//                       views, RMS_NORM with SCALE, the PADs of q, g and v, GATED_DELTA_NET, the view and copy of the live
//                       columns of the last step) in one graph, on the same backend: every value of the results must have
//                       the same bits. Valid where the upstream graph runs the kernels of 0128 with 0320 (Thor, GB10).
//   form: 3 the full chain from the projections, 2 after the convolution (v read in place), 1 the same with the padded v
//
// The window of the upstream side is its own cell too (0322 writes the store into the rows it read).
//
// The node writes its cells in place, as in the model: the window of the node is its convolution cell and its state is
// its state cell. The upstream side has its own copies of both, with the same values (initialize_tensors fills a tensor
// from its name without the last character, so conv1 and conv2, state1 and state2 are equal).

struct test_localai_gdp : public test_case {
    const int64_t n_tokens;
    const int64_t n_seqs;
    const int64_t H;
    const int     form;
    const bool    exact;
    const bool    perf;  // the node alone (the perf cases repeat the last node of the graph); forms 1 and 2 read a leaf

    static constexpr int64_t D = LOCALAI_EXT_GDP_D;
    static constexpr int64_t R = LOCALAI_EXT_GDP_STEPS;
    static constexpr int64_t V = LOCALAI_EXT_GDP_V;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return exact ? "LOCALAI_GDP_EXACT" : "LOCALAI_GDP";
    }

    std::string vars() override {
        return perf ? VARS_TO_STR5(n_tokens, n_seqs, H, form, perf) : VARS_TO_STR4(n_tokens, n_seqs, H, form);
    }

    // the reference sums the norms in F64 and keeps q, k and v in F32; the kernels round them to BF16
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 5e-4;
    }

    bool run_whole_graph() override { return !perf; }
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

    test_localai_gdp(int64_t n_tokens = 512, int64_t n_seqs = 1, int64_t H = 24, int form = 3, bool exact = false, bool perf = false)
        : n_tokens(n_tokens), n_seqs(n_seqs), H(H), form(form), exact(exact), perf(perf) {
        GGML_ASSERT(!(exact && perf));
    }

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
        const int64_t C = H*(D*(1 + R) + R*V);
        const float eps = 1e-6f/(float) D;
        const float qk_scale = 1.0f/sqrtf((float) D);

        ggml_tensor * xq = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, H*D, T*S);     ggml_set_name(xq, "xqq");
        ggml_tensor * xk = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, H*D*R, T*S);   ggml_set_name(xk, "xkk");
        ggml_tensor * xv = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, H*V*R, T*S);   ggml_set_name(xv, "xvv");
        ggml_tensor * w    = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 4, C);       ggml_set_name(w, "ww");
        ggml_tensor * g    = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, H, T, S);    ggml_set_name(g, "gg");
        ggml_tensor * beta = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, R*H, T, S);  ggml_set_name(beta, "betaa");

        auto flat = [&](ggml_tensor * t) {
            return ggml_reshape_1d(ctx, ggml_is_contiguous(t) ? t : ggml_cont(ctx, t), ggml_nelements(t));
        };

        // the upstream side (build_conv_state and build_gdp); the forms after the convolution read its output
        ggml_tensor * conv2 = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 3*C, S); ggml_set_name(conv2, "conv2");
        ggml_tensor * x     = ggml_reshape_3d(ctx, ggml_concat(ctx, ggml_concat(ctx, xq, xk, 0), xv, 0), C, T, S);
        ggml_tensor * cat   = ggml_concat(ctx, ggml_reshape_3d(ctx, conv2, 3, C, S), ggml_transpose(ctx, x), 0);
        ggml_tensor * last  = ggml_view_3d(ctx, cat, 3, C, S, cat->nb[1], cat->nb[2], ggml_row_size(cat->type, T));
        ggml_tensor * stored = ggml_cpy(ctx, last, ggml_view_2d(ctx, conv2, 3*C, S, conv2->nb[1], 0));
        ggml_tensor * mixed = ggml_silu(ctx, ggml_ssm_conv(ctx, cat, w));
        // the store, then the convolution: CONCAT, CONCAT, RESHAPE, TRANSPOSE, CONCAT, VIEW, VIEW, CPY, SSM_CONV, SILU in a row,
        // the order of the CUDA graph_optimize, so the upstream side runs the in-place convolution of 0322 as the model does
        if (gf != nullptr && !perf && (exact || form != 3)) {
            ggml_build_forward_expand(gf, stored);
            ggml_build_forward_expand(gf, mixed);
        }

        const int64_t n = T*S;
        auto part = [&](int64_t offset, int64_t width, int64_t steps) {
            return ggml_view_4d(ctx, mixed, width, H, steps, n, width*mixed->nb[0], width*H*mixed->nb[0], mixed->nb[1], offset*mixed->nb[0]);
        };
        auto l2 = [&](ggml_tensor * t) { return ggml_scale(ctx, ggml_rms_norm(ctx, t, eps), qk_scale); };
        ggml_tensor * value = part(H*D*(1 + R), V, R);

        // the node
        ggml_tensor * conv1  = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 3*C, S);    ggml_set_name(conv1, "conv1");
        ggml_tensor * state1 = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, D, D, H, S); ggml_set_name(state1, "state1");
        ggml_tensor * scell1 = ggml_reshape_2d(ctx, state1, D*D*H, S);
        ggml_tensor * node;
        if (perf && form != 3) {
            mixed = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, C, T, S); ggml_set_name(mixed, "mixedd");
            value = part(H*D*(1 + R), V, R);
        }
        if (form == 3) {
            ggml_tensor * gb = ggml_concat(ctx, g, beta, 0); // as the model builder passes the gates
            node = localai_ext_gdp_conv_new(ctx, xq, xk, xv, conv1, conv1, w, gb, state1, scell1, eps, qk_scale, LOCALAI_EXT_GDP_FORCE);
        } else {
            ggml_tensor * vp = form == 1 ? ggml_pad(ctx, value, D - V, 0, 0, 0) : nullptr;
            node = localai_ext_gdp_mixed_new(ctx, mixed, g, beta, state1, scell1, vp, V, eps, qk_scale, LOCALAI_EXT_GDP_FORCE);
        }
        ggml_set_name(node, "localai_gdp");
        if (perf) {
            return node;
        }
        // the window (full form) or the store of the upstream convolution (the forms after it: the store comes first,
        // so the graph has CONCAT, VIEW, VIEW, CPY, SSM_CONV, SILU in a row, as the model graph has), the core output,
        // the state
        ggml_tensor * out = ggml_concat(ctx, flat(form == 3 ? conv1 : stored), ggml_concat(ctx, flat(node), flat(state1), 0), 0);

        if (exact) {
            ggml_tensor * state2 = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, D, D, H, S); ggml_set_name(state2, "state2");
            ggml_tensor * q  = ggml_pad_ext(ctx, l2(part(0, D, 1)), 0, 0, 0, 0, R - 1, 0, 0, 0);
            ggml_tensor * k  = l2(part(H*D, D, R));
            ggml_tensor * gp = ggml_pad(ctx, ggml_reshape_3d(ctx, g, H, 1, n), 0, R - 1, 0, 0);
            ggml_tensor * vp = ggml_pad(ctx, value, D - V, 0, 0, 0);
            ggml_tensor * r = ggml_gated_delta_net_ext(ctx,
                    ggml_reshape_4d(ctx, q, D, H, T*R, S), ggml_reshape_4d(ctx, k, D, H, T*R, S), ggml_reshape_4d(ctx, vp, D, H, T*R, S),
                    ggml_reshape_4d(ctx, gp, 1, H, T*R, S), ggml_reshape_4d(ctx, beta, 1, H, T*R, S), state2,
                    nullptr, nullptr, nullptr, nullptr, false);
            ggml_tensor * attn = ggml_view_4d(ctx, r, D, H, T*R, S, ggml_row_size(r->type, D), ggml_row_size(r->type, D*H),
                    ggml_row_size(r->type, D*H*T*R), 0);
            attn = ggml_reshape_3d(ctx, attn, D, H, T*R*S);
            attn = ggml_cont(ctx, ggml_view_3d(ctx, attn, V, H, n, attn->nb[1], R*attn->nb[2], (R - 1)*attn->nb[2]));
            ggml_tensor * news = ggml_view_1d(ctx, r, D*D*H*S, ggml_row_size(r->type, D*H*T*R*S));
            ggml_tensor * up = ggml_concat(ctx, flat(stored), ggml_concat(ctx, flat(attn), flat(news), 0), 0);
            out = ggml_concat(ctx, out, up, 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_gdp_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // the model: 24 heads, one to four sequences, token counts around a block of 16 and the batch sizes
    for (int form : { 3, 2, 1 }) {
        for (int64_t n_tokens : { 512, 517, 1000, 4096 }) {
            test_cases.emplace_back(new test_localai_gdp(n_tokens, 1, 24, form, true));
        }
        test_cases.emplace_back(new test_localai_gdp(512, 2, 24, form, true));
        test_cases.emplace_back(new test_localai_gdp(600, 4, 24, form, true));
        test_cases.emplace_back(new test_localai_gdp(333, 1, 4, form, true));
    }
    // against the CPU reference (short batches: the reference is a plain loop)
    for (int form : { 3, 2, 1 }) {
        test_cases.emplace_back(new test_localai_gdp(64, 1, 4, form, false));
        test_cases.emplace_back(new test_localai_gdp(77, 2, 4, form, false));
    }
    test_cases.emplace_back(new test_localai_gdp(96, 1, 24, 3, false));
}

static void localai_ext_register_gdp_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (int form : { 3, 2, 1 }) {
        test_cases.emplace_back(new test_localai_gdp(4096, 1, 24, form, false, true));
    }
}
