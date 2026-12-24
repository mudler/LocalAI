// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of the LocalAI ggml extension. apply-hooks.sh --tests copies this file next to tests/test-backend-ops/other.cpp, which
// includes it at file scope (the classes and localai_ext_register_tests) and calls the registration at the start of its eval cases.
//
//   LOCALAI_HC_PRE         the op against the CPU reference (NMSE)
//   LOCALAI_HC_PRE_EXACT   the op and the upstream nodes it replaces in one graph, on the same backend: every value must
//                          have the same bits. The upstream copy has a second reader of the norm output, so that the older
//                          fusion patches (0097, 0116, 0117) leave it alone.
//                          Run it with LLAMA_LOCALAI_EXT_HC_GATE_MMA=0 and =1: the two integer gate kernels must both
//                          give the bits of the upstream nodes.

#include "../../ggml/src/localai-ext/localai-ext-ops.h"

struct test_localai_hc_pre : public test_case {
    const int64_t   n_embd;
    const int64_t   n_hc;
    const int64_t   n_lo;
    const int64_t   n_tokens;
    const ggml_type type_down;
    const ggml_type type_inject; // split layout only
    const ggml_type type_up;
    const bool      split;
    const bool      exact;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return exact ? "LOCALAI_HC_PRE_EXACT" : "LOCALAI_HC_PRE";
    }

    std::string vars() override {
        return VARS_TO_STR6(type_down, type_up, n_embd, n_hc, n_lo, n_tokens) + ",split=" + std::to_string(split) +
            ",type_inject=" + ggml_type_name(type_inject);
    }

    // the CPU reference does not quantise the activations that the matmuls quantise
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return 1e-3;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp

    // exact: the output holds the node first, then the upstream nodes. The test fails when one value differs in its bits.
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

    test_localai_hc_pre(int64_t n_embd = 2048, int64_t n_hc = 4, int64_t n_lo = 256, int64_t n_tokens = 64,
            ggml_type type_down = GGML_TYPE_Q8_0, ggml_type type_inject = GGML_TYPE_Q8_0, ggml_type type_up = GGML_TYPE_Q8_0,
            bool split = false, bool exact = false)
        : n_embd(n_embd), n_hc(n_hc), n_lo(n_lo), n_tokens(n_tokens), type_down(type_down), type_inject(type_inject),
          type_up(type_up), split(split), exact(exact) {}

    // weights that keep the gate in the range of the sigmoid, so that an error in it shows in the output
    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (name == "w_norm") {
                init_tensor_uniform(t, 0.5f, 1.5f);
            } else if (name == "w_down" || name == "w_inject") {
                init_tensor_uniform(t, -0.08f, 0.08f);
            } else if (name == "w_up") {
                init_tensor_uniform(t, -0.15f, 0.15f);
            } else {
                init_tensor_uniform(t);
            }
        }
    }

    // the nodes of qwen4exp build_hc_mix; with spy the norm output has a second reader (its sum, scaled to 0)
    void upstream(ggml_context * ctx, ggml_tensor * x, ggml_tensor * w_norm, ggml_tensor * w_down, ggml_tensor * w_up,
            ggml_tensor * w_inject, bool spy, ggml_tensor *& mixed, ggml_tensor *& inject) {
        const float s = 1.0f/(float) n_hc;

        ggml_tensor * xn3 = ggml_mul(ctx, ggml_rms_norm(ctx, x, 1e-6f), w_norm);
        ggml_tensor * xn  = ggml_reshape_2d(ctx, xn3, n_embd*n_hc, n_tokens);

        ggml_tensor * lo;
        if (!split) {
            ggml_tensor * lo_inject = ggml_scale(ctx, ggml_mul_mat(ctx, w_down, xn), s);
            lo     = ggml_view_2d(ctx, lo_inject, n_lo, n_tokens, lo_inject->nb[1], 0);
            inject = ggml_view_2d(ctx, lo_inject, n_hc, n_tokens, lo_inject->nb[1], ggml_row_size(lo_inject->type, n_lo));
        } else {
            lo = ggml_scale(ctx, ggml_mul_mat(ctx, w_down, xn), s);
        }
        lo = ggml_silu(ctx, lo);
        ggml_tensor * gate = ggml_mul_mat(ctx, w_up, lo);

        mixed = ggml_dsv4_hc_pre_gated(ctx,
                ggml_reshape_3d(ctx, xn,   n_embd, n_hc, n_tokens),
                ggml_reshape_3d(ctx, gate, n_embd, n_hc, n_tokens), s);
        if (split) {
            inject = ggml_scale(ctx, ggml_mul_mat(ctx, w_inject, xn), s);
        }
        if (spy) {
            ggml_tensor * zero = ggml_scale(ctx, ggml_sum(ctx, xn3), 0.0f);
            mixed = ggml_add(ctx, mixed, zero);
        }
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * x = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, n_embd, n_hc, n_tokens);
        ggml_set_name(x, "x");
        ggml_tensor * w_norm = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_hc);
        ggml_set_name(w_norm, "w_norm");
        ggml_tensor * w_down = ggml_new_tensor_2d(ctx, type_down, n_embd*n_hc, split ? n_lo : n_lo + n_hc);
        ggml_set_name(w_down, "w_down");
        ggml_tensor * w_inject = nullptr;
        if (split) {
            w_inject = ggml_new_tensor_2d(ctx, type_inject, n_embd*n_hc, n_hc);
            ggml_set_name(w_inject, "w_inject");
        }
        ggml_tensor * w_up = ggml_new_tensor_2d(ctx, type_up, n_lo, n_embd*n_hc);
        ggml_set_name(w_up, "w_up");

        ggml_tensor * node = localai_ext_hc_pre_new(ctx, x, w_norm, w_down, w_up, w_inject, 1e-6f, LOCALAI_EXT_HC_PRE_FORCE);
        ggml_set_name(node, "localai_hc_pre");

        ggml_tensor * out = node;
        if (exact) {
            ggml_tensor * mixed, * inject;
            upstream(ctx, x, w_norm, w_down, w_up, w_inject, true, mixed, inject);
            auto flat = [&](ggml_tensor * t) {
                return ggml_reshape_1d(ctx, ggml_cont(ctx, t), ggml_nelements(t));
            };
            out = ggml_concat(ctx, node, ggml_concat(ctx, flat(mixed), flat(inject), 0), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // the model: 2048 wide, 4 streams, 256 low-rank rows, Q8_0 weights; merged and split layouts
    for (bool split : { false, true }) {
        for (int64_t n_tokens : { 32, 257, 2048 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, false));
        }
        for (int64_t n_tokens : { 32, 33, 257, 1000, 2048, 4096 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        }
        // other weight types: the gate through the upstream matmul, other layouts of the image
        for (ggml_type type_up : { GGML_TYPE_Q5_K, GGML_TYPE_Q4_K, GGML_TYPE_Q6_K, GGML_TYPE_Q5_0 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, type_up, split, true));
        }
        for (ggml_type type_down : { GGML_TYPE_Q5_0, GGML_TYPE_Q6_K, GGML_TYPE_IQ4_NL }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 257, type_down, GGML_TYPE_Q5_0, GGML_TYPE_Q8_0, split, true));
        }
        // other widths, other numbers of rows and of streams
        for (int64_t n_embd : { 512, 1024, 4096, 8192 }) {
            test_cases.emplace_back(new test_localai_hc_pre(n_embd, 4, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        }
        // the integer gate kernels (dp4a and tensor cores, LLAMA_LOCALAI_EXT_HC_GATE_MMA): token counts around the step of 32
        // tokens and the block of 256 tokens of the tensor-core kernel, the two sides of the automatic limit of 1024 tokens,
        // and a ubatch of 8192
        for (int64_t n_tokens : { 63, 64, 65, 255, 256, 287, 288, 289, 511, 513, 1023, 1024, 1025, 2047, 8192 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        }
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 512, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 2, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, false));
    }
}
