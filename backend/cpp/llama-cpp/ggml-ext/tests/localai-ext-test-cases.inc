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
//   LOCALAI_HC_PRE_ROWS16  variant 1 of the op (the streams are 16-bit rows) against the CPU reference (NMSE)
//   LOCALAI_HC_POST        localai.hc.post against the CPU reference, F32 and 16-bit rows on each side
//   LOCALAI_HC_POST_EXACT  the F32 form of localai.hc.post and DSV4_HC_POST with its sigmoid in one graph: the same bits
//   LOCALAI_SM_READ, LOCALAI_SM_WRITE          the stream ops against the CPU reference, F32 and 16-bit rows
//   LOCALAI_SM_READ_UP, LOCALAI_SM_WRITE_UP    the stream ops with F32 rows and the upstream nodes they replace in one
//                          graph (NMSE between the two: the order of the sums is not the one of the matmul)
// The perf cases (test-backend-ops perf -o 'LOCALAI_.*') time one node each, with the shapes of a 2048 token batch.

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
    const bool      rows16; // the streams are 16-bit rows (variant 1)

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return exact ? "LOCALAI_HC_PRE_EXACT" : rows16 ? "LOCALAI_HC_PRE_ROWS16" : "LOCALAI_HC_PRE";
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
            bool split = false, bool exact = false, bool rows16 = false)
        : n_embd(n_embd), n_hc(n_hc), n_lo(n_lo), n_tokens(n_tokens), type_down(type_down), type_inject(type_inject),
          type_up(type_up), split(split), exact(exact), rows16(rows16) {}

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
        ggml_tensor * x = ggml_new_tensor_3d(ctx, rows16 ? LOCALAI_EXT_ROW16_TYPE : GGML_TYPE_F32, n_embd, n_hc, n_tokens);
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

// localai.hc.post: mode 0 the node against the CPU reference, mode 1 the F32 node and DSV4_HC_POST with its fused
// sigmoid in one graph (the same bits), mode 2 DSV4_HC_POST alone (a perf case, for the comparison)
struct test_localai_hc_post : public test_case {
    const int64_t   n_embd;
    const int64_t   n_hc;
    const int64_t   n_tokens;
    const ggml_type type_in;
    const ggml_type type_out;
    const int       mode;
    const float     range; // the values of block_out and of an F32 residual are in [-range, range]

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 1 ? "LOCALAI_HC_POST_EXACT" : mode == 2 ? "LOCALAI_HC_POST_UPSTREAM" : "LOCALAI_HC_POST";
    }

    std::string vars() override {
        return VARS_TO_STR5(type_in, type_out, n_embd, n_hc, n_tokens) + ",range=" + std::to_string((int) range);
    }

    // the CPU reference and the kernel may differ in the last bit of a sum, which is one step of a half after the rounding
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
        return (double) bad / (double) half;
    }

    test_localai_hc_post(int64_t n_embd = 2048, int64_t n_hc = 4, int64_t n_tokens = 64, ggml_type type_in = GGML_TYPE_F32,
            ggml_type type_out = LOCALAI_EXT_ROW16_TYPE, int mode = 0, float range = 1.0f)
        : n_embd(n_embd), n_hc(n_hc), n_tokens(n_tokens), type_in(type_in), type_out(type_out), mode(mode), range(range) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (name == "inject") {
                init_tensor_uniform(t, -4.0f, 4.0f);
            } else if (t->type == GGML_TYPE_F32) {
                init_tensor_uniform(t, -range, range);
            } else {
                init_tensor_uniform(t);
            }
        }
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * x = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
        ggml_set_name(x, "x");
        ggml_tensor * residual = ggml_new_tensor_3d(ctx, type_in, n_embd, n_hc, n_tokens);
        ggml_set_name(residual, "residual");
        ggml_tensor * inject = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_hc, n_tokens);
        ggml_set_name(inject, "inject");

        ggml_tensor * out = nullptr;
        if (mode == 2) {
            out = ggml_dsv4_hc_post(ctx, x, residual, inject, nullptr);
        } else {
            out = localai_ext_hc_post_new(ctx, x, residual, inject, 2.0f, type_out);
            ggml_set_name(out, "localai_hc_post");
        }
        if (mode == 1) {
            ggml_tensor * w  = ggml_scale(ctx, ggml_sigmoid(ctx, inject), 2.0f);
            ggml_tensor * up = ggml_dsv4_hc_post(ctx, x, residual, w, nullptr);
            out = ggml_concat(ctx, ggml_reshape_1d(ctx, out, ggml_nelements(out)), ggml_reshape_1d(ctx, up, ggml_nelements(up)), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

// localai.sm.read and localai.sm.write: mode 0 the node against the CPU reference, mode 1 the node with F32 rows and the
// upstream nodes in one graph (NMSE between the two)
struct test_localai_sm : public test_case {
    const bool      write;
    const int64_t   n_stream;
    const int64_t   n_embd;
    const int64_t   n_tokens;
    const ggml_type type_in;
    const ggml_type type_out; // write only
    const int       mode;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        const std::string name = write ? "LOCALAI_SM_WRITE" : "LOCALAI_SM_READ";
        return mode == 1 ? name + "_UP" : mode == 2 ? name + "_UPSTREAM" : name;
    }

    std::string vars() override {
        return VARS_TO_STR5(type_in, type_out, n_stream, n_embd, n_tokens);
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
        return nmse(a, a + n/2, n/2);
    }

    test_localai_sm(bool write, int64_t n_stream = 3, int64_t n_embd = 3072, int64_t n_tokens = 64,
            ggml_type type_in = GGML_TYPE_F32, ggml_type type_out = LOCALAI_EXT_ROW16_TYPE, int mode = 0)
        : write(write), n_stream(n_stream), n_embd(n_embd), n_tokens(n_tokens), type_in(type_in), type_out(type_out), mode(mode) {}

    ggml_tensor * build_graph(ggml_context * ctx) override {
        const int64_t n = n_embd*n_tokens;
        ggml_tensor * streams = ggml_new_tensor_2d(ctx, type_in, n_stream, n);
        ggml_set_name(streams, "streams");

        ggml_tensor * out = nullptr;
        ggml_tensor * up  = nullptr;
        if (!write) {
            ggml_tensor * w = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_stream, 1);
            ggml_set_name(w, "w");
            if (mode != 2) {
                out = localai_ext_sm_read_new(ctx, w, streams);
            }
            if (mode != 0) {
                up = ggml_mul_mat(ctx, w, streams);
            }
        } else {
            ggml_tensor * mix = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_stream, n_stream);
            ggml_set_name(mix, "mix");
            ggml_tensor * w = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_stream, 1);
            ggml_set_name(w, "w");
            ggml_tensor * update = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
            ggml_set_name(update, "update");
            if (mode != 2) {
                out = localai_ext_sm_write_new(ctx, mix, w, streams, update, mode == 1 ? GGML_TYPE_F32 : type_out);
            }
            if (mode != 0) {
                // the nodes of nemochonk build_trunk
                up = ggml_add(ctx, ggml_mul_mat(ctx, mix, streams),
                        ggml_mul_mat(ctx, ggml_reshape_2d(ctx, w, 1, n_stream), ggml_reshape_2d(ctx, update, 1, n)));
            }
        }
        if (mode == 1) {
            out = ggml_concat(ctx, ggml_reshape_1d(ctx, out, ggml_nelements(out)), ggml_reshape_1d(ctx, up, ggml_nelements(up)), 0);
        } else if (mode == 2) {
            out = up;
        }
        ggml_set_name(out, "out");
        return out;
    }
};

// the perf cases: one node each, the shapes of a batch of 2048 tokens of the two models
static void localai_ext_register_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (bool rows16 : { false, true }) {
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 2048, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, false, rows16));
    }
    test_cases.emplace_back(new test_localai_hc_post(2048, 4, 2048, GGML_TYPE_F32, GGML_TYPE_F32, 2));
    test_cases.emplace_back(new test_localai_hc_post(2048, 4, 2048, GGML_TYPE_F32, GGML_TYPE_F32, 0));
    test_cases.emplace_back(new test_localai_hc_post(2048, 4, 2048, GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE, 0));
    test_cases.emplace_back(new test_localai_hc_post(2048, 4, 2048, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, 0));
    for (bool write : { false, true }) {
        test_cases.emplace_back(new test_localai_sm(write, 3, 3072, 2048, GGML_TYPE_F32, GGML_TYPE_F32, 0));
        test_cases.emplace_back(new test_localai_sm(write, 3, 3072, 2048, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, 0));
    }
}

static void localai_ext_register_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // 16-bit rows: the stream update of qwen4exp, every pair of row types, token counts around a block of the kernel
    for (int64_t n_tokens : { 32, 33, 257, 2048 }) {
        for (ggml_type type_in : { GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE }) {
            for (ggml_type type_out : { GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE }) {
                test_cases.emplace_back(new test_localai_hc_post(2048, 4, n_tokens, type_in, type_out, 0));
            }
        }
        test_cases.emplace_back(new test_localai_hc_post(2048, 4, n_tokens, GGML_TYPE_F32, GGML_TYPE_F32, 1));
    }
    test_cases.emplace_back(new test_localai_hc_post(512, 2, 257, GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE, 0));
    test_cases.emplace_back(new test_localai_hc_post(4096, 8, 65, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, 0));
    test_cases.emplace_back(new test_localai_hc_post(1024, 4, 257, GGML_TYPE_F32, GGML_TYPE_F32, 1));
    // values past the largest half: the writer saturates, as the CPU reference does
    test_cases.emplace_back(new test_localai_hc_post(2048, 4, 64, GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE, 0, 200000.0f));
    // variant 1 of the mix: the streams are 16-bit rows; both gate paths (the integer kernel and the upstream matmul)
    for (bool split : { false, true }) {
        for (int64_t n_tokens : { 32, 257, 1024, 2048 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, false, true));
        }
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q5_K, split, false, true));
        test_cases.emplace_back(new test_localai_hc_pre(1024, 4, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, false, true));
    }
    // the streams of nemochonk: 2 to 4 streams, both row types, against the CPU reference and against the upstream nodes
    for (bool write : { false, true }) {
        for (int64_t n_stream : { 2, 3, 4 }) {
            for (ggml_type type_in : { GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE }) {
                for (ggml_type type_out : { GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE }) {
                    if (!write && type_out != GGML_TYPE_F32) {
                        continue;
                    }
                    test_cases.emplace_back(new test_localai_sm(write, n_stream, 3072, 65, type_in, type_out, 0));
                }
            }
            test_cases.emplace_back(new test_localai_sm(write, n_stream, 3072, 65, GGML_TYPE_F32, GGML_TYPE_F32, 1));
        }
        test_cases.emplace_back(new test_localai_sm(write, 3, 3072, 32, GGML_TYPE_F32, LOCALAI_EXT_ROW16_TYPE, 0));
        test_cases.emplace_back(new test_localai_sm(write, 3, 3072, 2048, LOCALAI_EXT_ROW16_TYPE, LOCALAI_EXT_ROW16_TYPE, 0));
        test_cases.emplace_back(new test_localai_sm(write, 3, 1024, 257, GGML_TYPE_F32, GGML_TYPE_F32, 1));
    }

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
