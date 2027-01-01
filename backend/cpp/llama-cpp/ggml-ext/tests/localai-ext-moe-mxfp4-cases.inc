// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of the MXFP4 form of localai.moe.fp4 (localai_ext_moe_mxfp4_new: MXFP4 experts with no gate and
// the squared ReLU, soft-capped or not), included by localai-ext-test-cases.inc.
//
//   LOCALAI_MOE_MXFP4           the node against the CPU reference, which reads the weights exactly and quantises the
//                               activations as the node does (NMSE 5e-4, as for the NVFP4 form)
//   LOCALAI_MOE_MXFP4_SAME      the node twice in one graph: the same bits
//   LOCALAI_MOE_MXFP4_ERR       the node and the upstream nodes it stands for (up MUL_MAT_ID, build_relu_clamp, sqr, down
//                               MUL_MAT_ID, weighted sum) on the tested backend, both against the CPU reference without
//                               quantised activations. Fails when the error of the node is more than 1.25 times the error
//                               of the upstream nodes. It prints both.
//   LOCALAI_MOE_MXFP4_UPSTREAM  perf only: the upstream nodes alone, the baseline of the node
//   LOCALAI_MOE_MXFP4_UP        the node with up tile `up` (flags, LLAMA_LOCALAI_EXT_MOE_MXFP4_UP) and with tile 0 in one
//                               graph: the same bits.
//   LOCALAI_MOE_MXFP4_UPTIME    perf: the node with up tile `up` alone (mode 5; as a test, against the CPU reference)
// uniform: each token takes top_k distinct experts drawn at random from all of them, as a trained router spreads a batch
// (init_mul_mat_id_ids gives every token the experts 0 to top_k - 1, so a batch reads top_k experts only)

struct test_localai_moe_mxfp4 : public test_case {
    const int64_t n_embd;
    const int64_t n_ff;
    const int64_t n_expert;
    const int64_t top_k;
    const int64_t n_tokens;
    const int     mode;     // 0 against the CPU reference, 1 twice, 2 against the upstream nodes, 3 perf of the upstream nodes
    const bool    softcap;  // relu(16 tanh(x/16))^2, as NemoChonk Nano; otherwise relu(x)^2
    const bool    skip;     // some ids are negative
    const bool    ids_view; // the ids are the first rows of a larger tensor, as a top-k view
    const bool    uniform;  // routes drawn at random over all the experts (see above)
    const int     up;       // the up tile (modes 4 and 5): 0 to 9

    static constexpr float limit = 16.0f;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 0 ? "LOCALAI_MOE_MXFP4" : mode == 1 ? "LOCALAI_MOE_MXFP4_SAME" : mode == 2 ? "LOCALAI_MOE_MXFP4_ERR" :
            mode == 4 ? "LOCALAI_MOE_MXFP4_UP" : mode == 5 ? "LOCALAI_MOE_MXFP4_UPTIME" : "LOCALAI_MOE_MXFP4_UPSTREAM";
    }

    std::string vars() override {
        return VARS_TO_STR5(n_embd, n_ff, n_expert, top_k, n_tokens) + ",softcap=" + std::to_string(softcap) +
            ",skip=" + std::to_string(skip) + ",ids_view=" + std::to_string(ids_view) + ",uniform=" + std::to_string(uniform) +
            ",up=" + std::to_string(up);
    }

    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return mode == 0 || mode == 5 ? 5e-4 : mode == 1 || mode == 4 ? 0.0 : mode == 2 ? 0.5 : 1e9;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp

    double err(const float * a, const float * b, size_t n) override {
        if (mode == 0 || mode == 3 || mode == 5) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        if (mode == 1 || mode == 4) {
            size_t bad = 0;
            for (size_t i = 0; i < half; i++) {
                bad += memcmp(&a[i], &a[half + i], sizeof(float)) != 0;
            }
            return (double) bad / (double) half;
        }
        const double e_node     = nmse(a, b, half);
        const double e_upstream = nmse(a + half, b, half);
        const double e_between  = nmse(a, a + half, half);
        printf("[LOCALAI_MOE_MXFP4_ERR T=%lld] NMSE against the unquantised value: node %.6g, upstream nodes %.6g (ratio %.4f); node against upstream %.6g ",
            (long long) n_tokens, e_node, e_upstream, e_upstream > 0.0 ? e_node/e_upstream : 0.0, e_between);
        return e_node > 1.25*e_upstream + 1e-7 ? 1.0 : 0.0;
    }

    test_localai_moe_mxfp4(int64_t n_embd = 768, int64_t n_ff = 1024, int64_t n_expert = 64, int64_t top_k = 10, int64_t n_tokens = 300,
            int mode = 0, bool softcap = true, bool skip = false, bool ids_view = false, bool uniform = false, int up = 0)
        : n_embd(n_embd), n_ff(n_ff), n_expert(n_expert), top_k(top_k), n_tokens(n_tokens), mode(mode), softcap(softcap), skip(skip),
          ids_view(ids_view), uniform(uniform), up(up) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            if (t->type == GGML_TYPE_I32) {
                continue;
            }
            const std::string name = ggml_get_name(t);
            if (name == "weights") {
                init_tensor_uniform(t, 0.05f, 0.25f);
            } else if (name == "w_up") {
                // up values of a few units, so that the soft cap of 16 acts on a tail
                init_tensor_uniform(t, -0.25f, 0.25f);
            } else if (name == "w_down") {
                init_tensor_uniform(t, -0.02f, 0.02f);
            } else {
                init_tensor_uniform(t);
            }
        }
        init_mul_mat_id_ids(ctx, (int) n_expert, skip);
        if (uniform) {
            std::default_random_engine rng(1234);
            for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
                if (t->type != GGML_TYPE_I32 || ggml_is_view_op(t->op)) {
                    continue;
                }
                std::vector<int32_t> all(n_expert);
                for (int64_t r = 0; r < ggml_nrows(t); r++) {
                    for (int64_t e = 0; e < n_expert; e++) {
                        all[e] = (int32_t) e;
                    }
                    std::vector<int32_t> data(t->ne[0]);
                    for (int64_t i = 0; i < t->ne[0]; i++) {
                        std::uniform_int_distribution<int64_t> pick(i, n_expert - 1); // a partial shuffle: distinct experts
                        std::swap(all[i], all[pick(rng)]);
                        data[i] = all[i % n_expert];
                    }
                    if (skip) {
                        mask_skipped_ids(data, r);
                    }
                    ggml_backend_tensor_set(t, data.data(), r*t->nb[1], t->ne[0]*sizeof(int32_t));
                }
            }
        }
    }

    // the nodes of build_moe_ffn for a block with no gate and LLM_FFN_RELU_SQR, from the expert input to the sum
    ggml_tensor * upstream(ggml_context * ctx, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights, ggml_tensor * w_up, ggml_tensor * w_down) {
        ggml_tensor * cur = ggml_reshape_3d(ctx, x, n_embd, 1, n_tokens);
        ggml_tensor * h = ggml_mul_mat_id(ctx, w_up, cur, ids);
        if (softcap) {
            h = ggml_scale(ctx, ggml_tanh(ctx, ggml_scale(ctx, h, 1.0f/limit)), limit);
        }
        h = ggml_sqr(ctx, ggml_relu(ctx, h));
        ggml_tensor * experts = ggml_mul_mat_id(ctx, w_down, h, ids);
        experts = ggml_mul(ctx, experts, weights);
        ggml_tensor * out = nullptr;
        for (int64_t i = 0; i < top_k; i++) {
            ggml_tensor * e = ggml_view_2d(ctx, experts, n_embd, n_tokens, experts->nb[2], i*experts->nb[1]);
            out = out == nullptr ? e : ggml_add(ctx, out, e);
        }
        return top_k == 1 ? ggml_cont(ctx, out) : out;
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * x = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
        ggml_set_name(x, "x");
        ggml_tensor * ids = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, ids_view ? top_k + 5 : top_k, n_tokens);
        ggml_set_name(ids, "ids");
        if (ids_view) {
            ids = ggml_view_2d(ctx, ids, top_k, n_tokens, ids->nb[1], 0);
        }
        ggml_tensor * weights = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, top_k, n_tokens);
        ggml_set_name(weights, "weights");
        ggml_tensor * w_up = ggml_new_tensor_3d(ctx, GGML_TYPE_MXFP4, n_embd, n_ff, n_expert);
        ggml_set_name(w_up, "w_up");
        ggml_tensor * w_down = ggml_new_tensor_3d(ctx, GGML_TYPE_MXFP4, n_ff, n_embd, n_expert);
        ggml_set_name(w_down, "w_down");

        if (mode == 3) {
            ggml_tensor * out = upstream(ctx, x, ids, weights, w_up, w_down);
            ggml_set_name(out, "out");
            return out;
        }
        const int flags = LOCALAI_EXT_MOE_FP4_FORCE | (mode == 2 ? LOCALAI_EXT_MOE_FP4_EXACT : 0) |
            (mode == 4 || mode == 5 ? (up + 1) << LOCALAI_EXT_MOE_FP4_UP_SHIFT : 0);
        const float scale = softcap ? 1.0f/limit : 1.0f;
        ggml_tensor * node = localai_ext_moe_mxfp4_new(ctx, x, ids, weights, w_up, w_down, softcap, scale, limit, flags, 0);
        ggml_set_name(node, "localai_moe_mxfp4");

        ggml_tensor * out = node;
        auto flat = [&](ggml_tensor * t) {
            return ggml_reshape_1d(ctx, ggml_cont(ctx, t), ggml_nelements(t));
        };
        if (mode == 1) {
            ggml_tensor * again = localai_ext_moe_mxfp4_new(ctx, x, ids, weights, w_up, w_down, softcap, scale, limit, flags, 0);
            out = ggml_concat(ctx, flat(node), flat(again), 0);
        } else if (mode == 4) {
            // tile 0 on the same inputs
            const int flags0 = LOCALAI_EXT_MOE_FP4_FORCE | (1 << LOCALAI_EXT_MOE_FP4_UP_SHIFT);
            ggml_tensor * ref = localai_ext_moe_mxfp4_new(ctx, x, ids, weights, w_up, w_down, softcap, scale, limit, flags0, 0);
            out = ggml_concat(ctx, flat(node), flat(ref), 0);
        } else if (mode == 2) {
            out = ggml_concat(ctx, flat(node), flat(upstream(ctx, x, ids, weights, w_up, w_down)), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_moe_mxfp4_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // NemoChonk Nano: 3072 wide blocks with a latent of 768 in front of the experts, 4096 rows per expert, 512 experts,
    // top 10; here with fewer experts, and once with all of them at a prompt batch
    for (int64_t n_tokens : { 1, 33, 300, 2048 }) {
        test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 64, 10, n_tokens, 0, true));
    }
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 512, 10, 600, 0, true));
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 64, 10, 300, 0, false));
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 64, 10, 300, 0, true, true));
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 64, 10, 300, 0, true, false, true));
    test_cases.emplace_back(new test_localai_moe_mxfp4(512, 256, 32, 4, 2500, 0, true));
    test_cases.emplace_back(new test_localai_moe_mxfp4(1024, 512, 32, 1, 257, 0, false));
    // the same bits in every run
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 64, 10, 600, 1, true));
    test_cases.emplace_back(new test_localai_moe_mxfp4(512, 256, 32, 4, 600, 1, true, true));
    // the error against the upstream nodes: MMQ of the tested backend (FP4 tiles on Blackwell 12.x, q8_1 elsewhere)
    for (int64_t n_tokens : { 300, 2048 }) {
        test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 64, 10, n_tokens, 2, true));
    }
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 64, 10, 512, 2, false));
    // every up tile gives the bits of tile 0: a short batch for each tile; for the tiles the rule picks (1 and 9) also
    // routes over all of 512 experts, a few experts with many routes each, and skipped ids
    for (int up = 1; up <= 9; up++) {
        test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 64, 10, 33, 4, false, false, true, true, up));
    }
    for (int up : { 1, 9 }) {
        test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 512, 10, 1024, 4, true, false, false, true, up));
        test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 32, 10, 1000, 4, true, false, false, true, up));
        test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 64, 10, 600, 4, true, true, false, false, up));
    }
    test_cases.emplace_back(new test_localai_moe_mxfp4(768, 1024, 512, 10, 1024, 0, true, false, false, true, 0));
}

static void localai_ext_register_moe_mxfp4_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // the up tiles at the widths of a prompt chunk, routes spread over the 512 experts as in the model
    for (int64_t n_tokens : { 512, 4096, 8192, 16384 }) {
        for (int up : { 0, 1, 9 }) {
            test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 512, 10, n_tokens, 5, true, false, false, true, up));
        }
    }
    // one layer of NemoChonk Nano from 1024 to 16384 tokens (the prompt chunk widths): the node, then the upstream nodes
    // it stands for. The expert weights of a layer are read once per call, so the time per token shows how far a call
    // is from its weight-read floor at each width.
    for (int64_t n_tokens : { 1024, 2048, 4096, 8192, 16384 }) {
        for (int mode : { 0, 3 }) {
            test_cases.emplace_back(new test_localai_moe_mxfp4(768, 4096, 512, 10, n_tokens, mode, true));
        }
    }
}
