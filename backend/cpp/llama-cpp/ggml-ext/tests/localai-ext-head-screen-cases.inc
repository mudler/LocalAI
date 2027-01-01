// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of localai.head.screen (localai-ext-head-screen.h), included by localai-ext-test-cases.inc.
//
//   LOCALAI_HEAD_SCREEN_EXACT  the node and the upstream MUL_MAT of the same Q8_0 head in one graph, on the same backend.
//                              For every column: each value of the node that is not minus infinity has the bits of the
//                              upstream value, the largest value is the same, and every row that ties with the upstream
//                              largest value is exact. The greedy pick of the device or of the host then takes the same
//                              token. On the CPU backend every row is kept (the CPU reference), so the case checks the
//                              vec_dot of the CPU against its matmul there.
//
//   LOCALAI_HEAD_SKETCH_EXACT  the same check with the sketch of localai_ext_head_sketch for a step of 1 row (the flag
//                              LOCALAI_EXT_HEAD_SCREEN_SKETCH): its bound is probabilistic (about 2^-45 per token), so a
//                              failure here is a fault of the sketch, not bad luck.
//
//   LOCALAI_HEAD_SCREEN        perf cases: the node alone, or (LOCALAI_HEAD_SCREEN_REF) the upstream MUL_MAT alone, on
//                              the head of Qwen4-35B-A3B with an input that has one large logit, as a model step has,
//                              for 1 to 8 rows (the upstream head also for 16).
//
// The node is forced (LOCALAI_EXT_HEAD_SCREEN_FORCE), so it runs on every NVIDIA GPU of the build for any head size. The
// ties case copies row 0 of the head into row 1, so the largest value of a column whose maximum is in row 0 appears twice.
// The rows the screen drops are minus infinity; the graph clamps the node to +-HS_TEST_DROPPED, so the comparison of
// test-backend-ops (which fails on an infinity on one side only) sees finite values, and err() reads that value as a
// dropped row. Only the output of the backend under test is checked: the CPU backend may run its matmul on repacked
// weights, whose sums have other bits than its vec_dot.

static constexpr float HS_TEST_DROPPED = 1e30f;

struct test_localai_head_screen : public test_case {
    const int64_t n_embd;
    const int64_t n_vocab;
    const int64_t n_tokens;
    const bool    ties;
    const bool    peaked; // the input follows row 5 of the head, so one row stands out the way the logits of a model do
    const int     mode;   // 0 the exact check, 1 the node alone (perf), 2 the upstream MUL_MAT alone (perf)
    const bool    sketch; // the node takes the sketch (LOCALAI_EXT_HEAD_SCREEN_SKETCH)

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        if (sketch) {
            return mode == 0 ? "LOCALAI_HEAD_SKETCH_EXACT" : "LOCALAI_HEAD_SKETCH";
        }
        return mode == 0 ? "LOCALAI_HEAD_SCREEN_EXACT" : mode == 1 ? "LOCALAI_HEAD_SCREEN" : "LOCALAI_HEAD_SCREEN_REF";
    }

    std::string vars() override {
        return VARS_TO_STR3(n_embd, n_vocab, n_tokens) + ",ties=" + std::to_string(ties) + ",peaked=" + std::to_string(peaked) + ",mode=" + std::to_string(mode) +
            (sketch ? ",sketch=1" : "");
    }

    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return mode == 0 ? 0.0 : 1e30;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; }

    double err(const float * a, const float * b, size_t n) override {
        GGML_UNUSED(b);
        if (mode != 0) {
            return 0.0; // the perf cases are timed, not checked
        }
        const size_t half = n / 2;
        const float * node = a;
        const float * ref  = a + half;
        size_t bad_values = 0, bad_max = 0, bad_ties = 0, kept = 0;
        for (int64_t t = 0; t < n_tokens; t++) {
            const float * nd = node + t*n_vocab;
            const float * rf = ref  + t*n_vocab;
            float mx_n = -INFINITY, mx_r = -INFINITY;
            for (int64_t r = 0; r < n_vocab; r++) {
                mx_n = std::max(mx_n, nd[r]);
                mx_r = std::max(mx_r, rf[r]);
            }
            for (int64_t r = 0; r < n_vocab; r++) {
                const bool exact = memcmp(&nd[r], &rf[r], sizeof(float)) == 0;
                if (nd[r] != -HS_TEST_DROPPED) {
                    kept++;
                    bad_values += !exact;
                }
                bad_ties += rf[r] == mx_r && !exact;
            }
            bad_max += memcmp(&mx_n, &mx_r, sizeof(float)) != 0;
        }
        if (bad_values + bad_max + bad_ties != 0) {
            printf("[LOCALAI_HEAD_SCREEN_EXACT] %zu values, %zu largest values, %zu ties differ (%zu rows kept) ", bad_values, bad_max, bad_ties, kept);
        }
        return (double) (bad_values + bad_max + bad_ties);
    }

    test_localai_head_screen(int64_t n_embd, int64_t n_vocab, int64_t n_tokens, bool ties = false, bool peaked = true, int mode = 0,
            bool sketch = false)
        : n_embd(n_embd), n_vocab(n_vocab), n_tokens(n_tokens), ties(ties), peaked(peaked), mode(mode), sketch(sketch) {}

    void initialize_tensors(ggml_context * ctx) override {
        ggml_tensor * w = ggml_get_tensor(ctx, "w");
        ggml_tensor * x = ggml_get_tensor(ctx, "x");
        init_tensor_uniform(w, -1.0f, 1.0f);
        std::vector<uint8_t> wd(ggml_nbytes(w));
        ggml_backend_tensor_get(w, wd.data(), 0, wd.size());
        if (ties) {
            memcpy(wd.data() + w->nb[1], wd.data(), w->nb[1]);
            ggml_backend_tensor_set(w, wd.data(), 0, wd.size());
        }
        std::vector<float> xd((size_t) n_embd*n_tokens);
        std::vector<float> row((size_t) n_embd);
        ggml_get_type_traits(w->type)->to_float(wd.data() + (ties ? 0 : 5)*w->nb[1], row.data(), n_embd);
        std::mt19937 rng(1234);
        std::uniform_real_distribution<float> u(-1.0f, 1.0f);
        for (int64_t t = 0; t < n_tokens; t++) {
            for (int64_t i = 0; i < n_embd; i++) {
                xd[(size_t) t*n_embd + i] = peaked ? 0.25f*row[i] + 0.75f*u(rng) : u(rng);
            }
        }
        ggml_backend_tensor_set(x, xd.data(), 0, xd.size()*sizeof(float));
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * w = ggml_new_tensor_2d(ctx, GGML_TYPE_Q8_0, n_embd, n_vocab);
        ggml_set_name(w, "w");
        ggml_tensor * x = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_embd, n_tokens);
        ggml_set_name(x, "x");
        const int flags = LOCALAI_EXT_HEAD_SCREEN_FORCE | (sketch ? LOCALAI_EXT_HEAD_SCREEN_SKETCH : 0);
        if (mode != 0) {
            ggml_tensor * out = mode == 1 ? localai_ext_head_screen_new(ctx, w, x, flags) : ggml_mul_mat(ctx, w, x);
            ggml_set_name(out, "out");
            return out;
        }
        ggml_tensor * node = localai_ext_head_screen_new(ctx, w, x, flags);
        ggml_set_name(node, "localai_head_screen");
        ggml_tensor * ref = ggml_mul_mat(ctx, w, x);
        ggml_tensor * kept = ggml_clamp(ctx, node, -HS_TEST_DROPPED, HS_TEST_DROPPED);
        ggml_tensor * out  = ggml_concat(ctx, ggml_reshape_1d(ctx, kept, ggml_nelements(kept)), ggml_reshape_1d(ctx, ref, ggml_nelements(ref)), 0);
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_head_screen_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // the head of Qwen4-35B-A3B (2048 wide, 248320 rows) for the widths of the device greedy pick, and smaller heads
    for (int64_t n_tokens : { 1, 2, 3, 4, 5, 8 }) {
        test_cases.emplace_back(new test_localai_head_screen(2048, 248320, n_tokens));
    }
    // the head of NemoChonk Nano (3072 wide, 262144 rows): 12 units of 256 values, 6 per pair of warps of the few-row MMQ
    for (int64_t n_tokens : { 1, 4, 8 }) {
        test_cases.emplace_back(new test_localai_head_screen(3072, 262144, n_tokens));
    }
    for (int64_t n_tokens : { 1, 3, 5, 6, 7 }) {
        test_cases.emplace_back(new test_localai_head_screen(2048, 32768, n_tokens));
    }
    test_cases.emplace_back(new test_localai_head_screen(2048, 32768, 1, true));
    test_cases.emplace_back(new test_localai_head_screen(2048, 32768, 4, true));
    test_cases.emplace_back(new test_localai_head_screen(4096, 16384, 2));
    test_cases.emplace_back(new test_localai_head_screen(1024, 16384, 8, false, false)); // flat logits: many rows survive
    // the sketch (1 row): the heads of Qwen4-35B-A3B and NemoChonk Nano (H12 x H256), ties, flat logits, a small head
    test_cases.emplace_back(new test_localai_head_screen(2048, 248320, 1, false, true, 0, true));
    test_cases.emplace_back(new test_localai_head_screen(2048, 248320, 1, false, false, 0, true));
    test_cases.emplace_back(new test_localai_head_screen(3072, 262144, 1, false, true, 0, true));
    test_cases.emplace_back(new test_localai_head_screen(3072, 262144, 1, false, false, 0, true));
    test_cases.emplace_back(new test_localai_head_screen(2048, 32768, 1, true, true, 0, true));
    test_cases.emplace_back(new test_localai_head_screen(1024, 16384, 1, false, false, 0, true));
}

static void localai_ext_register_head_screen_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (int64_t n_tokens : { 1, 2, 3, 4, 8 }) {
        for (int mode : { 1, 2 }) {
            test_cases.emplace_back(new test_localai_head_screen(2048, 248320, n_tokens, false, true, mode));
        }
    }
    // the upstream head of a step of 16 rows (two column groups): the node takes at most 8
    test_cases.emplace_back(new test_localai_head_screen(2048, 248320, 16, false, true, 2));
    // the sketch of localai_ext_head_sketch, 1 row
    test_cases.emplace_back(new test_localai_head_screen(2048, 248320, 1, false, true, 1, true));
    test_cases.emplace_back(new test_localai_head_screen(3072, 262144, 1, false, true, 1, true));
    // the head of NemoChonk Nano
    for (int64_t n_tokens : { 1, 2, 4, 8 }) {
        for (int mode : { 1, 2 }) {
            test_cases.emplace_back(new test_localai_head_screen(3072, 262144, n_tokens, false, true, mode));
        }
    }
    // the upstream matmul of the dense Q8_0 projections of a Qwen4-35B-A3B layer (QKV, gate, attention and SSM output),
    // for the growth of their time with the rows of a step
    // the last two shapes (134 MB) do not fit in the L2 cache: the time of a weight read from memory, as in a model step
    for (const auto & km : std::vector<std::pair<int64_t, int64_t>>{ { 2048, 8192 }, { 2048, 4096 }, { 4096, 2048 }, { 2048, 65536 }, { 4096, 32768 } }) {
        for (int64_t n_tokens : { 1, 2, 3, 4, 8, 16 }) {
            test_cases.emplace_back(new test_localai_head_screen(km.first, km.second, n_tokens, false, false, 2));
        }
    }
}
