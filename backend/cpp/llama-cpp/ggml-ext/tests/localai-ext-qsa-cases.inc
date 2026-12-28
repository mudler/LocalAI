// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops cases of localai.qsa.pick and localai.qsa.mask. localai-ext-test-cases.inc includes this file and
// calls localai_ext_register_qsa_tests from its registration.
//
//   LOCALAI_QSA_PICK_EXACT  the two nodes and the upstream nodes they replace (ggml_top_k and the two grouped
//                           ggml_internal_top_k_rows nodes) in one graph, on the same backend: the cell lists and the masks
//                           must have the same bits. The output of the nodes must also be the one of the CPU reference.
//                           The scores are coarse, so that a row has many ties at its threshold (at 0 and elsewhere), and
//                           each row sees only the blocks before its position, so that the first rows have fewer live
//                           blocks than picks.
//   LOCALAI_QSA_SCORE_EXACT localai.qsa.score and ggml_lightning_indexer (4 heads of 128, its tile kernel) in one graph:
//                           the same bits, and the node of the backend gives the scores of the CPU reference. The mask is
//                           causal over the blocks, so whole tiles are hidden.
//   LOCALAI_QSA_SCORE, LOCALAI_QSA_SCORE_UP  perf cases of the node and of the upstream node, the shapes of a 16K prompt.
//   LOCALAI_QSA_KV_MAX_EXACT  the attention of qwen4exp over the row lists (ggml_flash_attn_ext_rows, head size 256,
//                           16 query heads over 2 KV heads) on the trimmed mask of localai.qsa.mask, whose kv_max flash
//                           attention takes (hook H15), and on the upstream mask, in one graph: the same bits.
//   LOCALAI_QSA_PICK, LOCALAI_QSA_PICK_UP  perf cases (test-backend-ops perf -o LOCALAI_QSA_PICK): the two nodes, and the
//                           upstream nodes, for the shapes of a 16K prompt in batches of 2048, 4096 and 8192 tokens.

#include <cmath>

struct test_localai_qsa_pick : public test_case {
    const int64_t n_pool;
    const int64_t n_tokens;
    const int64_t n_top;
    const int64_t n_group;
    const int     mode; // 0 exact (nodes and upstream nodes), 1 the nodes, 2 the upstream nodes
    const int64_t n_blk   = 4;
    const int64_t n_extra = 3;

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 0 ? "LOCALAI_QSA_PICK_EXACT" : mode == 1 ? "LOCALAI_QSA_PICK" : "LOCALAI_QSA_PICK_UP";
    }

    std::string vars() override {
        return VARS_TO_STR4(n_pool, n_tokens, n_top, n_group);
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp

    // the output holds the nodes first, then the upstream nodes: a value whose bits differ fails, in the halves of
    // the backend and between the nodes of the backend and of the CPU reference
    double err(const float * a, const float * b, size_t n) override {
        if (mode != 0) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        size_t bad = 0;
        size_t first = half;
        for (size_t i = 0; i < half; i++) {
            const bool d = memcmp(&a[i], &a[half + i], sizeof(float)) != 0 || memcmp(&a[i], &b[i], sizeof(float)) != 0;
            bad += d;
            first = d && first == half ? i : first;
        }
        if (first < half) {
            printf("[first difference at %zu of %zu: node %g, upstream %g, CPU node %g] ", first, half, a[first], a[half + first], b[first]);
        }
        return (double) bad / (double) half;
    }

    test_localai_qsa_pick(int64_t n_pool, int64_t n_tokens, int64_t n_top, int64_t n_group = 8, int mode = 0)
        : n_pool(n_pool), n_tokens(n_tokens), n_top(n_top), n_group(n_group), mode(mode) {}

    int64_t n_kv() const { return n_pool*n_blk - 2; } // the last block is short: its last two cells are padding
    int64_t n_res() const {
        const int64_t need = std::min(n_pool, n_group*n_top)*n_blk + n_group*n_extra;
        return (need + 255)/256*256;
    }

    void initialize_tensors(ggml_context * ctx) override {
        std::mt19937 rng(1234);
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (name == "score") {
                // a ReLU-like sum: a third of the scores are 0, the others on a grid of 1/16, so ties are common; the row
                // of token i sees the blocks up to (i + 1)*n_pool/n_tokens, the others are -inf
                std::uniform_int_distribution<int> d(-24, 48);
                std::vector<float> v(n_pool*n_tokens);
                for (int64_t i1 = 0; i1 < n_tokens; ++i1) {
                    // perf: the last batch of a prompt of n_pool*4 tokens, token i1 sees the blocks up to its position
                    const int64_t seen = mode == 0 ? (i1 + 1)*n_pool/n_tokens : (n_pool*n_blk - n_tokens + i1)/n_blk;
                    for (int64_t p = 0; p < n_pool; ++p) {
                        const int q = d(rng);
                        v[i1*n_pool + p] = p <= seen ? (q < 0 ? 0.0f : (float) q/16.0f) : -INFINITY;
                    }
                }
                ggml_backend_tensor_set(t, v.data(), 0, v.size()*sizeof(float));
            } else if (name == "blocks") {
                std::vector<int32_t> v(n_blk*n_pool);
                for (int64_t p = 0; p < n_pool; ++p) {
                    for (int64_t i = 0; i < n_blk; ++i) {
                        const int64_t c = p*n_blk + i;
                        v[p*n_blk + i] = (int32_t) (c < n_kv() ? c : n_kv());
                    }
                }
                ggml_backend_tensor_set(t, v.data(), 0, v.size()*sizeof(int32_t));
            } else if (name == "extra") {
                // the own cells of a row: in range, -1, or past the cache
                std::uniform_int_distribution<int> d(0, (int) n_kv() - 1);
                std::vector<int32_t> v(n_extra*n_tokens);
                for (int64_t i1 = 0; i1 < n_tokens; ++i1) {
                    for (int64_t i = 0; i < n_extra; ++i) {
                        const int r = d(rng);
                        v[i1*n_extra + i] = r % 7 == 0 ? -1 : r % 11 == 0 ? (int32_t) (n_kv() + 5) : r;
                    }
                }
                ggml_backend_tensor_set(t, v.data(), 0, v.size()*sizeof(int32_t));
            } else {
                init_tensor_uniform(t);
            }
        }
    }

    // the upstream ggml_internal_top_k_rows node, as qwen4exp qsa_top_k_rows makes it
    ggml_tensor * top_k_rows(ggml_context * ctx, ggml_tensor * top_k, ggml_tensor * score, ggml_tensor * blocks,
            ggml_tensor * extra, ggml_type type) {
        const int64_t n_grp1 = (n_tokens + n_group - 1)/n_group;
        ggml_tensor * args[] = { top_k, score, blocks, extra };
        ggml_tensor * res = ggml_custom_4d(ctx, type, n_res(), type == GGML_TYPE_I32 ? n_grp1 : n_grp1*n_group, 1, 1,
                args, 4, nullptr, GGML_N_TASKS_MAX, const_cast<char *>("ggml_internal_top_k_rows"));
        const int32_t params[2] = { (int32_t) n_kv(), (int32_t) n_group };
        memcpy(&res->op_params[GGML_INTERNAL_OP_PARAMS], params, sizeof(params));
        return res;
    }

    // the values as F32; -inf becomes -1, since the check of the harness compares the infinities of the backend with the
    // CPU, whose upstream top-k breaks ties in another order (the halves of the upstream nodes differ there)
    static ggml_tensor * flat_f32(ggml_context * ctx, ggml_tensor * t) {
        ggml_tensor * f = ggml_clamp(ctx, ggml_cast(ctx, ggml_cont(ctx, t), GGML_TYPE_F32), -1.0f, INFINITY);
        return ggml_reshape_1d(ctx, f, ggml_nelements(f));
    }

    // one run of the whole graph per timing: the output of the perf cases is a small node over the selection
    size_t op_size(ggml_tensor * t) override {
        return mode == 0 ? test_case::op_size(t) : (size_t) 64 << 30;
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * score = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_pool, n_tokens);
        ggml_set_name(score, "score");
        ggml_tensor * blocks = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, n_blk, n_pool);
        ggml_set_name(blocks, "blocks");
        ggml_tensor * extra = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, n_extra, n_tokens);
        ggml_set_name(extra, "extra");

        if (mode != 0) {
            // the two outputs of the selection, as flash attention reads them
            ggml_tensor * rows;
            ggml_tensor * mask;
            if (mode == 1) {
                ggml_tensor * pick = localai_ext_qsa_pick_new(ctx, score, blocks, extra, n_top, n_kv(), n_res(), n_group, LOCALAI_EXT_QSA_FORCE);
                rows = localai_ext_qsa_pick_rows(ctx, pick);
                mask = localai_ext_qsa_mask_new(ctx, pick);
            } else {
                ggml_tensor * top_k = ggml_top_k(ctx, score, (int) n_top);
                rows = top_k_rows(ctx, top_k, score, blocks, extra, GGML_TYPE_I32);
                mask = top_k_rows(ctx, top_k, score, blocks, extra, GGML_TYPE_F16);
            }
            ggml_tensor * out = ggml_add(ctx, ggml_cast(ctx, ggml_view_1d(ctx, mask, 1, 0), GGML_TYPE_F32),
                    ggml_cast(ctx, ggml_view_1d(ctx, rows, 1, 0), GGML_TYPE_F32));
            ggml_set_name(out, "out");
            return out;
        }

        ggml_tensor * pick = localai_ext_qsa_pick_new(ctx, score, blocks, extra, n_top, n_kv(), n_res(), n_group, LOCALAI_EXT_QSA_FORCE);
        ggml_tensor * rows = localai_ext_qsa_pick_rows(ctx, pick);
        ggml_tensor * mask = localai_ext_qsa_mask_new(ctx, pick);

        ggml_tensor * top_k   = ggml_top_k(ctx, score, (int) n_top);
        ggml_tensor * up_rows = top_k_rows(ctx, top_k, score, blocks, extra, GGML_TYPE_I32);
        ggml_tensor * up_mask = top_k_rows(ctx, top_k, score, blocks, extra, GGML_TYPE_F16);

        ggml_tensor * a = ggml_concat(ctx, flat_f32(ctx, rows), flat_f32(ctx, mask), 0);
        ggml_tensor * b = ggml_concat(ctx, flat_f32(ctx, up_rows), flat_f32(ctx, up_mask), 0);
        ggml_tensor * out = ggml_concat(ctx, a, b, 0);
        ggml_set_name(out, "out");
        return out;
    }
};


struct test_localai_qsa_kv_max : public test_localai_qsa_pick {
    test_localai_qsa_kv_max(int64_t n_pool, int64_t n_tokens) : test_localai_qsa_pick(n_pool, n_tokens, 512, 8, 0) {}

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return "LOCALAI_QSA_KV_MAX_EXACT";
    }

    // the CPU attention has other sums: the two halves of the backend only
    double err(const float * a, const float * b, size_t n) override {
        GGML_UNUSED(b);
        const size_t half = n / 2;
        size_t bad = 0;
        size_t first = half;
        for (size_t i = 0; i < half; i++) {
            const bool d = memcmp(&a[i], &a[half + i], sizeof(float)) != 0;
            bad += d;
            first = d && first == half ? i : first;
        }
        if (first < half) {
            printf("[first difference at %zu of %zu: trimmed %g, upstream %g] ", first, half, a[first], a[half + first]);
        }
        return (double) bad / (double) half;
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * score = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n_pool, n_tokens);
        ggml_set_name(score, "score");
        ggml_tensor * blocks = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, n_blk, n_pool);
        ggml_set_name(blocks, "blocks");
        ggml_tensor * extra = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, n_extra, n_tokens);
        ggml_set_name(extra, "extra");

        const int64_t n_grp = (n_tokens + n_group - 1)/n_group;
        ggml_tensor * q = ggml_new_tensor_4d(ctx, GGML_TYPE_F32, 256, n_group, 16, n_grp);
        ggml_set_name(q, "q");
        ggml_tensor * k = ggml_new_tensor_3d(ctx, GGML_TYPE_F16, 256, n_kv(), 2);
        ggml_set_name(k, "k");
        ggml_tensor * v = ggml_new_tensor_3d(ctx, GGML_TYPE_F16, 256, n_kv(), 2);
        ggml_set_name(v, "v");

        ggml_tensor * pick = localai_ext_qsa_pick_new(ctx, score, blocks, extra, n_top, n_kv(), n_res(), n_group, LOCALAI_EXT_QSA_FORCE);
        ggml_tensor * rows = localai_ext_qsa_pick_rows(ctx, pick);
        ggml_tensor * mask = localai_ext_qsa_mask_new(ctx, pick, true);

        ggml_tensor * top_k   = ggml_top_k(ctx, score, (int) n_top);
        ggml_tensor * up_rows = top_k_rows(ctx, top_k, score, blocks, extra, GGML_TYPE_I32);
        ggml_tensor * up_mask = top_k_rows(ctx, top_k, score, blocks, extra, GGML_TYPE_F16);

        const float scale = 1.0f/16.0f;
        ggml_tensor * a = ggml_flash_attn_ext_rows(ctx, q, k, v, ggml_reshape_4d(ctx, mask, n_res(), n_group, 1, n_grp), rows, scale, 0.0f, 0.0f);
        ggml_tensor * b = ggml_flash_attn_ext_rows(ctx, q, k, v, ggml_reshape_4d(ctx, up_mask, n_res(), n_group, 1, n_grp), up_rows, scale, 0.0f, 0.0f);
        ggml_tensor * out = ggml_concat(ctx, ggml_reshape_1d(ctx, a, ggml_nelements(a)), ggml_reshape_1d(ctx, b, ggml_nelements(b)), 0);
        ggml_set_name(out, "out");
        return out;
    }
};

struct test_localai_qsa_score : public test_case {
    const int64_t   n_pool;
    const int64_t   n_tokens;
    const ggml_type type_k;
    const int       mode; // 0 exact, 1 the node, 2 the upstream node

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 0 ? "LOCALAI_QSA_SCORE_EXACT" : mode == 1 ? "LOCALAI_QSA_SCORE" : "LOCALAI_QSA_SCORE_UP";
    }

    std::string vars() override {
        return VARS_TO_STR3(n_pool, n_tokens, type_k);
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; }

    double err(const float * a, const float * b, size_t n) override {
        if (mode != 0) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        size_t bad = 0;
        size_t first = half;
        for (size_t i = 0; i < half; i++) {
            const bool d = memcmp(&a[i], &a[half + i], sizeof(float)) != 0 || memcmp(&a[i], &b[i], sizeof(float)) != 0;
            bad += d;
            first = d && first == half ? i : first;
        }
        if (first < half) {
            printf("[first difference at %zu of %zu: node %g, upstream %g, CPU node %g] ", first, half, a[first], a[half + first], b[first]);
        }
        return (double) bad / (double) half;
    }

    test_localai_qsa_score(int64_t n_pool, int64_t n_tokens, ggml_type type_k = GGML_TYPE_F32, int mode = 0)
        : n_pool(n_pool), n_tokens(n_tokens), type_k(type_k), mode(mode) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (name == "mask") {
                // token i sees the blocks up to (i + 1)*n_pool/n_tokens, the others are -inf
                std::vector<ggml_fp16_t> v(n_pool*n_tokens);
                for (int64_t i1 = 0; i1 < n_tokens; ++i1) {
                    // perf: the last batch of a prompt of n_pool*4 tokens, token i1 sees the blocks up to its position
                    const int64_t seen = mode == 0 ? (i1 + 1)*n_pool/n_tokens : (n_pool*4 - n_tokens + i1)/4;
                    for (int64_t p = 0; p < n_pool; ++p) {
                        v[i1*n_pool + p] = ggml_fp32_to_fp16(p <= seen ? 0.0f : -INFINITY);
                    }
                }
                ggml_backend_tensor_set(t, v.data(), 0, v.size()*sizeof(ggml_fp16_t));
            } else if (name == "w") {
                init_tensor_uniform(t, 0.05f, 0.1f);
            } else {
                init_tensor_uniform(t);
            }
        }
    }

    ggml_tensor * build_graph(ggml_context * ctx) override {
        ggml_tensor * q = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 128, 4, n_tokens);
        ggml_set_name(q, "q");
        ggml_tensor * k = ggml_new_tensor_3d(ctx, type_k, 128, 1, n_pool);
        ggml_set_name(k, "k");
        ggml_tensor * w = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, 4, n_tokens);
        ggml_set_name(w, "w");
        ggml_tensor * mask = ggml_new_tensor_2d(ctx, GGML_TYPE_F16, n_pool, n_tokens);
        ggml_set_name(mask, "mask");

        ggml_tensor * out;
        if (mode == 1) {
            out = localai_ext_qsa_score_new(ctx, q, k, w, mask, LOCALAI_EXT_QSA_FORCE);
        } else if (mode == 2) {
            out = ggml_lightning_indexer(ctx, q, k, w, mask);
        } else {
            ggml_tensor * a = localai_ext_qsa_score_new(ctx, q, k, w, mask, LOCALAI_EXT_QSA_FORCE);
            ggml_tensor * b = ggml_lightning_indexer(ctx, q, k, w, mask);
            out = ggml_concat(ctx, ggml_reshape_1d(ctx, a, ggml_nelements(a)), ggml_reshape_1d(ctx, b, ggml_nelements(b)), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

// the shapes of a 16K prompt at its last batch: 4096 blocks of 4 cells, 512 picks, batches of 2048, 4096 and 8192 tokens
static void localai_ext_register_qsa_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    for (int64_t n_tokens : { 2048, 4096, 8192 }) {
        for (int mode : { 1, 2 }) {
            test_cases.emplace_back(new test_localai_qsa_pick(4096, n_tokens, 512, 8, mode));
            test_cases.emplace_back(new test_localai_qsa_score(4096, n_tokens, GGML_TYPE_F32, mode));
        }
    }
}

static void localai_ext_register_qsa_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // every block a pick (a short cache), the shapes of the radix select around 1024 blocks, the model's 512 picks of up
    // to 16384 blocks, a last group that is not full, groups of 4
    for (int64_t n_tokens : { 64, 77, 1024 }) {
        test_cases.emplace_back(new test_localai_qsa_pick(300, n_tokens, 300));
        for (int64_t n_pool : { 600, 1025, 1500, 4096 }) {
            test_cases.emplace_back(new test_localai_qsa_pick(n_pool, n_tokens, 512));
        }
    }
    test_cases.emplace_back(new test_localai_qsa_pick(16384, 128, 512));
    // dynamic shared memory just under 48 KiB: with the static arrays the block needs the raised limit
    test_cases.emplace_back(new test_localai_qsa_pick(9728, 128, 512));
    test_cases.emplace_back(new test_localai_qsa_pick(2000, 333, 64));
    test_cases.emplace_back(new test_localai_qsa_pick(2000, 333, 512, 4));

    // the attention on the trimmed mask: short and long caches, a last group that is not full
    for (int64_t n_pool : { 600, 1500, 4096 }) {
        for (int64_t n_tokens : { 64, 77, 512 }) {
            test_cases.emplace_back(new test_localai_qsa_kv_max(n_pool, n_tokens));
        }
    }

    // the score: from the 8 tokens of the upstream tile kernel up, tiles that are not full, F32 and F16 keys
    for (ggml_type type_k : { GGML_TYPE_F32, GGML_TYPE_F16 }) {
        for (int64_t n_tokens : { 8, 9, 33, 100, 512 }) {
            for (int64_t n_pool : { 1, 77, 128, 300, 1031 }) {
                test_cases.emplace_back(new test_localai_qsa_score(n_pool, n_tokens, type_k));
            }
        }
    }
    test_cases.emplace_back(new test_localai_qsa_score(4096, 256));
}
