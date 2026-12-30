// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of the hc link (localai-ext-hc-link.h). localai-ext-test-cases.inc includes this file and calls
// localai_ext_register_hc_link_tests from its registration.
//
//   LOCALAI_HC_LINK         an update node in its linked form and the localai.hc.pre node of the next mix that reads its
//                           image, against the CPU reference (the CPU writes the stream only and normalises it itself)
//   LOCALAI_HC_LINK_EXACT   the linked pair and the plain pair (the update node, then localai.hc.pre with its own norm
//                           kernel) in one graph, on the same backend: the stream and the mix must have the same bits.
//                           This is the gate of LLAMA_LOCALAI_EXT_HC_LINK.
//   LOCALAI_HC_LINK_INJECT  the inject step (LLAMA_LOCALAI_EXT_HC_LINK_INJECT): the update also computes the inject rows of
//                           the next mix in F32, against the CPU reference
//   LOCALAI_HC_LINK_PERF, LOCALAI_HC_LINK_PLAIN, LOCALAI_HC_LINK_INJECT_PERF   perf: the linked pair, the plain pair and the
//                           linked pair with the inject step, for one half layer
// form: 0 localai.hc.post, 1 localai.ffn.post (sum), 2 localai.ffn.post (reduce, 8 experts)

struct test_localai_hc_link : public test_case {
    const int64_t   n_embd;
    const int64_t   n_tokens;
    const ggml_type type_in;  // the residual
    const ggml_type type_out; // the new stream
    const int       form;
    const int       mode;     // 0 against the CPU, 1 linked and plain (bits), 2 linked alone (perf), 3 plain alone (perf),
                              // 4 the inject step against the CPU, 5 the inject step alone (perf)

    static constexpr int64_t n_hc = 4;
    static constexpr int64_t n_lo = 256;
    static constexpr int64_t k    = 8;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        static const char * names[] = { "LOCALAI_HC_LINK", "LOCALAI_HC_LINK_EXACT", "LOCALAI_HC_LINK_PERF", "LOCALAI_HC_LINK_PLAIN",
            "LOCALAI_HC_LINK_INJECT", "LOCALAI_HC_LINK_INJECT_PERF" };
        return names[mode];
    }

    std::string vars() override {
        return VARS_TO_STR5(type_in, type_out, n_embd, n_tokens, form);
    }

    // the CPU reference does not quantise the activations of the matmuls
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 1e-3;
    }

    bool run_whole_graph() override { return true; }
    bool perf() const { return mode == 2 || mode == 3 || mode == 5; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp, perf cases too

    size_t op_size(ggml_tensor * t) override {
        return perf() ? (size_t) 64 << 30 : test_case::op_size(t);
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
            printf("[LOCALAI_HC_LINK_EXACT] %zu of %zu values differ\n", bad, half);
        }
        return (double) bad / (double) half;
    }

    test_localai_hc_link(int64_t n_embd, int64_t n_tokens, ggml_type type_in, ggml_type type_out, int form, int mode)
        : n_embd(n_embd), n_tokens(n_tokens), type_in(type_in), type_out(type_out), form(form), mode(mode) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (name == "inject" || name == "g") {
                init_tensor_uniform(t, -4.0f, 4.0f);
            } else if (name == "weights") {
                init_tensor_uniform(t, 0.0f, 0.4f);
            } else if (name == "w_norm") {
                init_tensor_uniform(t, 0.5f, 1.5f);
            } else if (name == "w_down" || name == "w_inject") {
                init_tensor_uniform(t, -0.08f, 0.08f);
            } else if (name == "w_up") {
                init_tensor_uniform(t, -0.15f, 0.15f);
            } else {
                init_tensor_uniform(t, -1.0f, 1.0f);
            }
        }
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * base = form == 2 ? ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_embd, k, n_tokens) : ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
        ggml_set_name(base, "base");
        ggml_tensor * weights = nullptr;
        if (form == 2) {
            weights = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, k, n_tokens);
            ggml_set_name(weights, "weights");
        }
        ggml_tensor * residual = ggml_new_tensor_3d(ctx, type_in, n_embd, n_hc, n_tokens);
        ggml_set_name(residual, "residual");
        ggml_tensor * inject = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_hc, n_tokens);
        ggml_set_name(inject, "inject");
        ggml_tensor * shexp = nullptr, * g = nullptr;
        if (form != 0) {
            shexp = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
            ggml_set_name(shexp, "shexp");
            g = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 1, n_tokens);
            ggml_set_name(g, "g");
        }
        // the next mix
        ggml_tensor * w_norm = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_hc);
        ggml_set_name(w_norm, "w_norm");
        ggml_tensor * w_down = ggml_new_tensor_2d(ctx, GGML_TYPE_Q8_0, n_embd*n_hc, n_lo);
        ggml_set_name(w_down, "w_down");
        ggml_tensor * w_inject = ggml_new_tensor_2d(ctx, GGML_TYPE_Q8_0, n_embd*n_hc, n_hc);
        ggml_set_name(w_inject, "w_inject");
        ggml_tensor * w_up = ggml_new_tensor_2d(ctx, GGML_TYPE_Q8_0, n_lo, n_embd*n_hc);
        ggml_set_name(w_up, "w_up");

        const int   variant = (type_in == LOCALAI_EXT_ROW16_TYPE || type_out == LOCALAI_EXT_ROW16_TYPE) ? 1 : 0;
        const float eps     = 1e-6f;
        auto post_new = [&]() {
            return form == 0 ? localai_ext_hc_post_new(ctx, base, residual, inject, 2.0f, type_out) :
                localai_ext_ffn_post_new(ctx, base, residual, inject, shexp, g, weights, nullptr, 2.0f, variant, type_out);
        };
        auto flat = [&](ggml_tensor * t) {
            ggml_tensor * c = t->type == GGML_TYPE_F32 ? ggml_cont(ctx, t) : ggml_cast(ctx, t, GGML_TYPE_F32);
            return ggml_reshape_1d(ctx, c, ggml_nelements(c));
        };
        // the plain pair: the update node, then the mix with its own norm kernel
        auto plain = [&]() {
            ggml_tensor * s = post_new();
            ggml_tensor * m = localai_ext_hc_pre_new(ctx, s, w_norm, w_down, w_up, w_inject, eps, LOCALAI_EXT_HC_PRE_FORCE);
            // perf: the mix alone (the update runs as its input), no cast of the stream in the timing
            return perf() ? m : ggml_concat(ctx, flat(s), m, 0);
        };
        // the linked pair: the update writes the image (and the inject rows), the mix reads it
        const bool inj = mode >= 4;
        auto linked = [&]() {
            ggml_tensor * l = localai_ext_link_post_new(ctx, post_new(), w_norm, eps, inj ? w_inject : nullptr);
            ggml_tensor * s = localai_ext_link_stream(ctx, l, n_embd, n_hc, n_tokens);
            ggml_tensor * m = localai_ext_hc_pre_new(ctx, s, w_norm, w_down, w_up, w_inject, eps,
                LOCALAI_EXT_HC_PRE_FORCE | LOCALAI_EXT_HC_PRE_LINKED | (inj ? LOCALAI_EXT_HC_PRE_LINK_INJECT : 0));
            m->src[5] = l;
            // perf: the mix alone (the update runs as its input), no cast of the stream in the timing
            return perf() ? m : ggml_concat(ctx, flat(s), m, 0);
        };
        ggml_tensor * out = mode == 3 ? plain() : linked();
        if (mode == 1) {
            out = ggml_concat(ctx, out, plain(), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_hc_link_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    const ggml_type F32 = GGML_TYPE_F32, F16 = LOCALAI_EXT_ROW16_TYPE;
    const std::pair<ggml_type, ggml_type> rows[] = { { F32, F16 }, { F16, F16 }, { F32, F32 }, { F16, F32 } };
    for (int form = 0; form < 3; ++form) {
        for (const auto & r : rows) {
            for (int64_t T : { 64, 517 }) {
                test_cases.emplace_back(new test_localai_hc_link(2048, T, r.first, r.second, form, 1));
            }
            test_cases.emplace_back(new test_localai_hc_link(2048, 96, r.first, r.second, form, 0));
        }
        test_cases.emplace_back(new test_localai_hc_link(2048, 96, F16, F16, form, 4));
        test_cases.emplace_back(new test_localai_hc_link(1024, 64, F32, F16, form, 4));
        // the other widths of the kernel, and a batch of the size of a prompt chunk
        test_cases.emplace_back(new test_localai_hc_link(1024, 300, F16, F16, form, 1));
        test_cases.emplace_back(new test_localai_hc_link(4096, 64, F16, F16, form, 1));
        test_cases.emplace_back(new test_localai_hc_link(2048, 2048, F16, F16, form, 1));
    }
}

static void localai_ext_register_hc_link_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (int form = 0; form < 3; ++form) {
        for (int64_t T : { 2048, 4096 }) {
            test_cases.emplace_back(new test_localai_hc_link(2048, T, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, form, 2));
            test_cases.emplace_back(new test_localai_hc_link(2048, T, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, form, 3));
            test_cases.emplace_back(new test_localai_hc_link(2048, T, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, form, 5));
        }
    }
}
