// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of the persistent blocks over the expert tiles in use (localai-ext-moe-tiles.cuh), included by
// localai-ext-test-cases.inc.
//
//   LOCALAI_MOE_TILES  the MUL_MAT_ID products of a routed expert block for 9 to 32 tokens over NVFP4 experts, against the
//                      CPU: the fused gate and up product with its GLU, or one product (the down projection). The shapes
//                      are those the kernel takes: one tile slot per (token, expert) pair, rows in multiples of the tile,
//                      K in multiples of a step. Run it with LLAMA_LOCALAI_EXT_MOE_TILES=1 to test the kernel on a device
//                      where the automatic choice is off, and with 0 for the upstream launch: both must pass.
//
// The kernel has no node, so one graph cannot hold it and the upstream launch. That it gives the bits of the upstream
// launch is checked with the hashes of the logits of a model with the switch at 0 and at 1 (PATCHES.md).

struct test_localai_moe_tiles : public test_case {
    const int64_t n_embd;
    const int64_t n_ff;
    const int64_t n_expert;
    const int64_t top_k;
    const int64_t n_tokens;
    const bool    fused; // gate and up with the GLU; else one product from one activation row per (token, expert)
    const bool    skip;  // some ids are negative

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return "LOCALAI_MOE_TILES";
    }

    std::string vars() override {
        return VARS_TO_STR7(n_embd, n_ff, n_expert, top_k, n_tokens, fused, skip);
    }

    // against the CPU reference: the activations are quantised (q8_1, or FP4 where the GPU has the FP4 tensor-core form)
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 2e-2;
    }
    double max_nmse_err() override { return 2e-2; }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp

    test_localai_moe_tiles(int64_t n_embd, int64_t n_ff, int64_t n_expert, int64_t top_k, int64_t n_tokens, bool fused, bool skip = false)
        : n_embd(n_embd), n_ff(n_ff), n_expert(n_expert), top_k(top_k), n_tokens(n_tokens), fused(fused), skip(skip) {}

    void initialize_tensors(ggml_context * ctx) override {
        init_mul_mat_id_tensors(ctx, (int) n_expert, skip);
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        const ggml_type type = GGML_TYPE_NVFP4;
        ggml_tensor * ids = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, top_k, n_tokens);
        ggml_set_name(ids, "ids");
        auto product = [&](ggml_tensor * x, const int64_t n_in, const int64_t n_out, const char * name) {
            ggml_tensor * w = ggml_new_tensor_3d(ctx, type, n_in, n_out, n_expert);
            ggml_set_name(w, name);
            ggml_tensor * scale = ggml_needs_scale(type) ? ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert) : nullptr;
            return ggml_mul_mat_id_ext(ctx, w, x, ids, scale, nullptr);
        };
        if (fused) {
            // one activation row per token, broadcast over its experts, as build_moe_ffn does
            ggml_tensor * x = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_embd, 1, n_tokens);
            ggml_set_name(x, "x");
            return ggml_swiglu_split(ctx, product(x, n_embd, n_ff, "w_gate"), product(x, n_embd, n_ff, "w_up"));
        }
        ggml_tensor * h = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_ff, top_k, n_tokens);
        ggml_set_name(h, "h");
        return product(h, n_ff, n_embd, "w_down");
    }
};

static void localai_ext_register_moe_tiles_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // a routed expert block scaled down (2048 by 512 and top 8 of 256 experts in the model): the token counts of the
    // kernel and one on each side of them, with and without negative ids
    for (int64_t n_tokens : { 8, 9, 12, 16, 24, 31, 32, 33 }) {
        test_cases.emplace_back(new test_localai_moe_tiles(1024, 512, 256, 8, n_tokens, true));
        test_cases.emplace_back(new test_localai_moe_tiles(1024, 512, 256, 8, n_tokens, false));
    }
    for (int64_t n_tokens : { 9, 16, 32 }) {
        test_cases.emplace_back(new test_localai_moe_tiles(1024, 512, 256, 8, n_tokens, true, true));
        test_cases.emplace_back(new test_localai_moe_tiles(1024, 512, 256, 8, n_tokens, false, true));
    }
    // one and four row tiles per expert in the fused product, and the shapes of the model
    test_cases.emplace_back(new test_localai_moe_tiles(512, 128, 256, 8, 20, true));
    test_cases.emplace_back(new test_localai_moe_tiles(2048, 512, 256, 8, 16, true));
    test_cases.emplace_back(new test_localai_moe_tiles(2048, 512, 256, 8, 16, false));
}
