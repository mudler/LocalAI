// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of localai.moe.sum and localai.ffn.post. localai-ext-test-cases.inc includes this file and calls
// localai_ext_register_ffn_post_tests from its registration; the perf cases are registered with the other perf cases.
//
//   LOCALAI_FFN_POST          the node against the CPU reference: both forms, F32 and 16-bit rows on each side
//   LOCALAI_FFN_POST_EXACT    the node and the upstream nodes it stands for in one graph, on the same backend: the
//                             weighted sum (MUL, VIEWs, ADDs), the shared-expert tail (SIGMOID, MUL, ADD) and
//                             localai.hc.post of the same row types. Every value must have the same bits.
//   LOCALAI_MOE_SUM           localai.moe.sum against the CPU reference
//   LOCALAI_MOE_SUM_EXACT     localai.moe.sum and the upstream weighted sum in one graph: the same bits
//   LOCALAI_FFN_POST_PERF, LOCALAI_FFN_POST_UPSTREAM   perf: the node, and the upstream nodes, for one layer

// mode 0 the node against the CPU reference, 1 the node and the upstream nodes (bits), 2 the upstream nodes alone (perf),
// 3 the node alone (perf)
struct test_localai_ffn_post : public test_case {
    const int64_t   n_embd;
    const int64_t   n_hc;
    const int64_t   k;        // experts per token; 0: the sum form (the sum is an input)
    const int64_t   n_tokens;
    const ggml_type type_in;
    const ggml_type type_out;
    const int       mode;
    const bool      escale;   // the products have an expert scale

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 1 ? "LOCALAI_FFN_POST_EXACT" : mode == 2 ? "LOCALAI_FFN_POST_UPSTREAM" : mode == 3 ? "LOCALAI_FFN_POST_PERF" : "LOCALAI_FFN_POST";
    }

    std::string vars() override {
        return VARS_TO_STR7(type_in, type_out, n_embd, n_hc, k, n_tokens, escale);
    }

    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 1e-6;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp, perf cases too

    size_t op_size(ggml_tensor * t) override {
        return mode >= 2 ? (size_t) 64 << 30 : test_case::op_size(t);
    }

    double err(const float * a, const float * b, size_t n) override {
        if (mode != 1) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        size_t bad = 0;
        for (size_t i = 0; i < half; i++) {
            bad += memcmp(&a[i], &a[half + i], sizeof(float)) != 0 && a[i] != a[half + i];
        }
        if (bad != 0) {
            printf("[LOCALAI_FFN_POST_EXACT] %zu of %zu values differ\n", bad, half);
        }
        return (double) bad / (double) half;
    }

    test_localai_ffn_post(int64_t n_embd, int64_t n_hc, int64_t k, int64_t n_tokens, ggml_type type_in, ggml_type type_out, int mode, bool escale = false)
        : n_embd(n_embd), n_hc(n_hc), k(k), n_tokens(n_tokens), type_in(type_in), type_out(type_out), mode(mode), escale(escale) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (name == "inject" || name == "g") {
                init_tensor_uniform(t, -4.0f, 4.0f);
            } else if (name == "weights") {
                init_tensor_uniform(t, 0.0f, 0.4f);
            } else if (name == "escale") {
                init_tensor_uniform(t, 0.5f, 1.5f);
            } else {
                init_tensor_uniform(t, -1.0f, 1.0f);
            }
        }
    }

    // the upstream nodes: the weighted sum of build_moe_ffn, the tail of build_layer_ffn, the update (localai.hc.post)
    ggml_tensor * upstream(ggml_context * ctx, ggml_tensor * base, ggml_tensor * weights, ggml_tensor * es, ggml_tensor * residual,
            ggml_tensor * inject, ggml_tensor * shexp, ggml_tensor * g) {
        ggml_tensor * moe = base;
        if (k > 0) {
            ggml_tensor * x = es ? ggml_mul(ctx, base, es) : base;
            ggml_tensor * w = ggml_mul(ctx, x, weights);
            for (int64_t i = 0; i < k; i++) {
                ggml_tensor * v = ggml_view_2d(ctx, w, n_embd, n_tokens, w->nb[2], i*w->nb[1]);
                moe = i == 0 ? v : ggml_add(ctx, moe, v);
            }
        }
        ggml_tensor * block = ggml_add(ctx, moe, ggml_mul(ctx, shexp, ggml_sigmoid(ctx, g)));
        return localai_ext_hc_post_new(ctx, block, residual, inject, 2.0f, type_out);
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * base = k > 0 ? ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_embd, k, n_tokens) : ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
        ggml_set_name(base, "base");
        ggml_tensor * weights = k > 0 ? ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, k, n_tokens) : nullptr;
        ggml_tensor * es      = k > 0 && escale ? ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, k, n_tokens) : nullptr;
        if (weights) {
            ggml_set_name(weights, "weights");
        }
        if (es) {
            ggml_set_name(es, "escale");
        }
        ggml_tensor * residual = ggml_new_tensor_3d(ctx, type_in, n_embd, n_hc, n_tokens);
        ggml_set_name(residual, "residual");
        ggml_tensor * inject = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_hc, n_tokens);
        ggml_set_name(inject, "inject");
        ggml_tensor * shexp = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
        ggml_set_name(shexp, "shexp");
        ggml_tensor * g = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 1, n_tokens);
        ggml_set_name(g, "g");

        const int variant = (type_in == LOCALAI_EXT_ROW16_TYPE || type_out == LOCALAI_EXT_ROW16_TYPE) ? 1 : 0;
        ggml_tensor * out = mode == 2 ? upstream(ctx, base, weights, es, residual, inject, shexp, g) :
            localai_ext_ffn_post_new(ctx, base, residual, inject, shexp, g, weights, es, 2.0f, variant, type_out);
        if (mode == 1) {
            ggml_tensor * up = upstream(ctx, base, weights, es, residual, inject, shexp, g);
            ggml_tensor * a = ggml_reshape_1d(ctx, type_out == GGML_TYPE_F32 ? out : ggml_cast(ctx, out, GGML_TYPE_F32), ggml_nelements(out));
            ggml_tensor * b = ggml_reshape_1d(ctx, type_out == GGML_TYPE_F32 ? up : ggml_cast(ctx, up, GGML_TYPE_F32), ggml_nelements(up));
            out = ggml_concat(ctx, a, b, 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

// localai.moe.sum: mode 0 against the CPU reference, mode 1 with the upstream weighted sum in one graph (bits)
struct test_localai_moe_sum : public test_case {
    const int64_t n_embd;
    const int64_t k;
    const int64_t n_tokens;
    const int     mode;
    const bool    escale;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 1 ? "LOCALAI_MOE_SUM_EXACT" : "LOCALAI_MOE_SUM";
    }

    std::string vars() override {
        return VARS_TO_STR5(n_embd, k, n_tokens, mode, escale);
    }

    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 1e-6;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; }

    double err(const float * a, const float * b, size_t n) override {
        if (mode != 1) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        size_t bad = 0;
        for (size_t i = 0; i < half; i++) {
            bad += memcmp(&a[i], &a[half + i], sizeof(float)) != 0 && a[i] != a[half + i];
        }
        if (bad != 0) {
            printf("[LOCALAI_MOE_SUM_EXACT] %zu of %zu values differ\n", bad, half);
        }
        return (double) bad / (double) half;
    }

    test_localai_moe_sum(int64_t n_embd, int64_t k, int64_t n_tokens, int mode, bool escale)
        : n_embd(n_embd), k(k), n_tokens(n_tokens), mode(mode), escale(escale) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            init_tensor_uniform(t, name == "weights" ? 0.0f : name == "escale" ? 0.5f : -1.0f, name == "weights" ? 0.4f : name == "escale" ? 1.5f : 1.0f);
        }
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * experts = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_embd, k, n_tokens);
        ggml_set_name(experts, "experts");
        ggml_tensor * weights = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, k, n_tokens);
        ggml_set_name(weights, "weights");
        ggml_tensor * es = escale ? ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, k, n_tokens) : nullptr;
        if (es) {
            ggml_set_name(es, "escale");
        }
        ggml_tensor * out = localai_ext_moe_sum_new(ctx, experts, weights, es);
        if (mode == 1) {
            ggml_tensor * x = es ? ggml_mul(ctx, experts, es) : experts;
            ggml_tensor * w = ggml_mul(ctx, x, weights);
            ggml_tensor * moe = nullptr;
            for (int64_t i = 0; i < k; i++) {
                ggml_tensor * v = ggml_view_2d(ctx, w, n_embd, n_tokens, w->nb[2], i*w->nb[1]);
                moe = i == 0 ? v : ggml_add(ctx, moe, v);
            }
            out = ggml_concat(ctx, ggml_reshape_1d(ctx, out, ggml_nelements(out)), ggml_reshape_1d(ctx, moe, ggml_nelements(moe)), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_ffn_post_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (int64_t k : { 0, 8 }) {
        for (int64_t n_tokens : { 32, 33, 257, 2048 }) {
            for (ggml_type type_in : { GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE }) {
                for (ggml_type type_out : { GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE }) {
                    test_cases.emplace_back(new test_localai_ffn_post(2048, 4, k, n_tokens, type_in, type_out, 0));
                    test_cases.emplace_back(new test_localai_ffn_post(2048, 4, k, n_tokens, type_in, type_out, 1));
                }
            }
        }
    }
    // other widths, streams, experts per token, the expert scale
    for (int mode : { 0, 1 }) {
        test_cases.emplace_back(new test_localai_ffn_post(512, 2, 4, 257, GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE, mode));
        test_cases.emplace_back(new test_localai_ffn_post(4096, 8, 2, 65, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, mode));
        test_cases.emplace_back(new test_localai_ffn_post(1024, 4, 15, 257, GGML_TYPE_F32, GGML_TYPE_F32, mode));
        test_cases.emplace_back(new test_localai_ffn_post(2048, 4, 8, 257, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, mode, true));
        for (bool escale : { false, true }) {
            for (int64_t k : { 2, 8, 15 }) {
                test_cases.emplace_back(new test_localai_moe_sum(2048, k, 257, mode, escale));
            }
            test_cases.emplace_back(new test_localai_moe_sum(2048, 8, 2048, mode, escale));
        }
    }
}

// one layer of Qwen4-35B-A3B for a batch of 2048 tokens, 16-bit rows: the upstream nodes and the node, both forms
static void localai_ext_register_ffn_post_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (int64_t k : { 8, 0 }) {
        for (int mode : { 2, 3 }) {
            test_cases.emplace_back(new test_localai_ffn_post(2048, 4, k, 2048, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, mode));
        }
    }
}
