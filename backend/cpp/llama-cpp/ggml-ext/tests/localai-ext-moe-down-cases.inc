// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of localai.moe.down (localai-ext-moe-down.h), included by localai-ext-test-cases.inc.
//
//   LOCALAI_MOE_DOWN        the node against the CPU reference (NMSE; the reference does not quantise the activated values)
//   LOCALAI_MOE_DOWN_EXACT  the node and the upstream nodes it stands for (the squared ReLU, soft-capped or not, and the
//                           down MUL_MAT_ID) in one graph, on the same backend: every value must have the same bits. The
//                           node runs only where the upstream MUL_MAT_ID takes MMQ, so a backend or a batch where it does
//                           not reports the case as not supported.

struct test_localai_moe_down : public test_case {
    const ggml_type type;
    const int64_t   n_ff;
    const int64_t   n_embd;
    const int64_t   n_expert;
    const int64_t   top_k;
    const int64_t   n_tokens;
    const int       act;
    const bool      exact;
    const bool      ids_view;
    const bool      upstream; // perf only: the upstream nodes alone, the baseline of the node

    static constexpr float limit = 16.0f; // the soft cap of NemoChonk Nano: relu(16 tanh(x/16))^2

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return upstream ? "LOCALAI_MOE_DOWN_UPSTREAM" : exact ? "LOCALAI_MOE_DOWN_EXACT" : "LOCALAI_MOE_DOWN";
    }

    std::string vars() override {
        return std::string("type=") + ggml_type_name(type) + "," + VARS_TO_STR5(n_ff, n_embd, n_expert, top_k, n_tokens) +
            ",act=" + std::to_string(act) + ",ids_view=" + std::to_string(ids_view);
    }

    // against the CPU reference: the quantised activations (q8_1, or FP4 with one scale per 32 values) and the weights
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return exact ? 0.0 : 2e-2;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp

    double err(const float * a, const float * b, size_t n) override {
        if (!exact) {
            return test_case::err(a, b, n);
        }
        GGML_UNUSED(b);
        const size_t half = n / 2;
        size_t bad = 0;
        for (size_t i = 0; i < half; i++) {
            bad += memcmp(&a[i], &a[half + i], sizeof(float)) != 0;
        }
        return (double) bad / (double) half;
    }

    test_localai_moe_down(ggml_type type = GGML_TYPE_MXFP4, int64_t n_ff = 1024, int64_t n_embd = 256, int64_t n_expert = 32,
            int64_t top_k = 10, int64_t n_tokens = 128, int act = LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP, bool exact = true, bool ids_view = false,
            bool upstream = false)
        : type(type), n_ff(n_ff), n_embd(n_embd), n_expert(n_expert), top_k(top_k), n_tokens(n_tokens), act(act), exact(exact),
          ids_view(ids_view), upstream(upstream) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            if (t->type == GGML_TYPE_I32) {
                continue;
            }
            const std::string name = ggml_get_name(t);
            if (name == "x") {
                // the up product: most values below the soft cap, a tail above it, half of them negative
                init_tensor_uniform(t, -24.0f, 24.0f);
            } else {
                init_tensor_uniform(t, -0.05f, 0.05f);
            }
        }
        init_mul_mat_id_ids(ctx, (int) n_expert, false);
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * w = ggml_new_tensor_3d(ctx, type, n_ff, n_embd, n_expert);
        ggml_set_name(w, "w_down");
        ggml_tensor * ids = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, ids_view ? top_k + 3 : top_k, n_tokens);
        ggml_set_name(ids, "ids");
        if (ids_view) {
            ids = ggml_view_2d(ctx, ids, top_k, n_tokens, ids->nb[1], 0);
        }
        ggml_tensor * x = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_ff, top_k, n_tokens);
        ggml_set_name(x, "x");

        ggml_tensor * node = upstream ? nullptr : localai_ext_moe_down_new(ctx, x, w, ids, act, 1.0f/limit, limit, GGML_PREC_UNDEFINED, GGML_PREC_UNDEFINED,
                LOCALAI_EXT_MOE_DOWN_FORCE);
        if (node != nullptr) {
            ggml_set_name(node, "localai_moe_down");
        }
        if (!exact && !upstream) {
            return node;
        }
        // the upstream nodes: build_relu_clamp, ggml_sqr and the down MUL_MAT_ID of build_moe_ffn
        ggml_tensor * h = x;
        if (act == LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP) {
            h = ggml_scale(ctx, ggml_tanh(ctx, ggml_scale(ctx, h, 1.0f/limit)), limit);
        }
        h = ggml_sqr(ctx, ggml_relu(ctx, h));
        ggml_tensor * mm = ggml_mul_mat_id(ctx, w, h, ids);
        if (upstream) {
            return mm;
        }
        ggml_tensor * out = ggml_concat(ctx, ggml_reshape_1d(ctx, node, ggml_nelements(node)), ggml_reshape_1d(ctx, mm, ggml_nelements(mm)), 0);
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_moe_down_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // NemoChonk Nano shapes scaled down (n_ff 4096 and top 10 of 512 experts in the model), MXFP4 (native FP4 tiles on
    // Blackwell 12.x, q8_1 tiles elsewhere), the two activations, token counts around the MMQ tiles, a top-k view
    for (int act : { LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP, LOCALAI_EXT_MOE_DOWN_ACT_RELU2 }) {
        for (int64_t n_tokens : { 9, 64, 129, 512 }) {
            test_cases.emplace_back(new test_localai_moe_down(GGML_TYPE_MXFP4, 1024, 256, 32, 10, n_tokens, act, true));
        }
    }
    test_cases.emplace_back(new test_localai_moe_down(GGML_TYPE_MXFP4, 4096, 768, 64, 10, 256, LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP, true));
    test_cases.emplace_back(new test_localai_moe_down(GGML_TYPE_MXFP4, 1024, 256, 32, 10, 130, LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP, true, true));
    // other weight types: the three q8_1 layouts of MMQ (D4: Q4_0, DS4: Q4_K, D2S6: Q2_K on a GPU with MMA). NVFP4 needs a
    // weight scale (ggml_mul_mat_id_ext), which the node refuses.
    for (ggml_type type : { GGML_TYPE_Q4_0, GGML_TYPE_Q8_0, GGML_TYPE_Q4_K, GGML_TYPE_Q2_K }) {
        test_cases.emplace_back(new test_localai_moe_down(type, 1024, 256, 32, 8, 200, LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP, true));
    }
    // against the CPU reference; more than 64 tokens, as below that a GPU with the few-row MMQ path keeps the upstream nodes
    test_cases.emplace_back(new test_localai_moe_down(GGML_TYPE_MXFP4, 512, 128, 16, 4, 129, LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP, false));
    test_cases.emplace_back(new test_localai_moe_down(GGML_TYPE_Q8_0, 512, 128, 16, 4, 129, LOCALAI_EXT_MOE_DOWN_ACT_RELU2, false));
}

static void localai_ext_register_moe_down_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // one layer of NemoChonk Nano at 2048, 4096 and 8192 tokens: the node, then the upstream nodes it stands for
    for (int64_t n_tokens : { 2048, 4096, 8192 }) {
        for (bool upstream : { false, true }) {
            test_cases.emplace_back(new test_localai_moe_down(GGML_TYPE_MXFP4, 4096, 768, 512, 10, n_tokens, LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP,
                false, false, upstream));
        }
    }
}
