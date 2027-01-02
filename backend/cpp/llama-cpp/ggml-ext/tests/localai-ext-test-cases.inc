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
//   LOCALAI_HC_FEW, LOCALAI_HC_FEW_EXACT  localai.hc.few, the same mix for 1 to 16 tokens: the same two checks. The
//                          EXACT case is the gate of the switch: 0 values may differ, at every width.
//   LOCALAI_HC_PRE_ROWS16  variant 1 of the op (the streams are 16-bit rows) against the CPU reference (NMSE)
//   LOCALAI_HC_POST        localai.hc.post against the CPU reference, F32 and 16-bit rows on each side
//   LOCALAI_HC_POST_EXACT  the F32 form of localai.hc.post and DSV4_HC_POST with its sigmoid in one graph: the same bits
//   LOCALAI_SM_READ, LOCALAI_SM_WRITE          the stream ops against the CPU reference, F32 and 16-bit rows
//   LOCALAI_SM_READ_UP, LOCALAI_SM_WRITE_UP    the stream ops with F32 rows and the upstream nodes they replace in one
//                          graph (NMSE between the two: the order of the sums is not the one of the matmul)
//   LOCALAI_MOE_FP4*       see test_localai_moe_fp4 below
//   LOCALAI_MOE_MXFP4*     see localai-ext-moe-mxfp4-cases.inc
//   LOCALAI_FFN_POST*, LOCALAI_MOE_SUM*        see localai-ext-ffn-post-cases.inc
//   LOCALAI_GDN, LOCALAI_GDN_EXACT             see localai-ext-gdn-cases.inc
//   LOCALAI_GDP, LOCALAI_GDP_EXACT             see localai-ext-gdp-cases.inc
//   LOCALAI_HC_LINK, LOCALAI_HC_LINK_EXACT     see localai-ext-hc-link-cases.inc
//   LOCALAI_QSA_PICK_EXACT                     see localai-ext-qsa-cases.inc
//   LOCALAI_MOE_TILES                          see localai-ext-moe-tiles-cases.inc
// The perf cases (test-backend-ops perf -o 'LOCALAI_.*') time one node each, with the shapes of a 2048 token batch.

#include "../../ggml/src/localai-ext/localai-ext-ops.h"
#include <algorithm>
#include <random>
#include <string>
#include <vector>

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
    const bool      few;    // localai.hc.few, the node of a decode or verify step

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        if (few) {
            return exact ? "LOCALAI_HC_FEW_EXACT" : "LOCALAI_HC_FEW";
        }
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
    // LLAMA_LOCALAI_EXT_TEST_HASH=1: the inputs come from a fixed seed (the same in every run) and each case prints a hash of
    // the bits of the output of the backend, so that two runs (for example two schedules of a kernel, selected by a
    // variable) can be compared bit for bit. The CPU comparison of the case is still made.
    static bool test_hash() {
        static const bool on = [] { const char * e = getenv("LLAMA_LOCALAI_EXT_TEST_HASH"); return e != nullptr && atoi(e) != 0; }();
        return on;
    }

    double err(const float * a, const float * b, size_t n) override {
        if (test_hash()) {
            uint64_t h = 1469598103934665603ull; // FNV-1a over the bytes
            const unsigned char * p = (const unsigned char *) a;
            for (size_t i = 0; i < n*sizeof(float); i++) {
                h = (h ^ p[i]) * 1099511628211ull;
            }
            printf("    hc.pre hash %s %s: %016llx\n", op_desc(nullptr).c_str(), vars().c_str(), (unsigned long long) h);
        }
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
            bool split = false, bool exact = false, bool rows16 = false, bool few = false)
        : n_embd(n_embd), n_hc(n_hc), n_lo(n_lo), n_tokens(n_tokens), type_down(type_down), type_inject(type_inject),
          type_up(type_up), split(split), exact(exact), rows16(rows16), few(few) {}

    // weights that keep the gate in the range of the sigmoid, so that an error in it shows in the output
    void initialize_tensors(ggml_context * ctx) override {
        uint32_t seed = 12345;
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            float lo = -1.0f, hi = 1.0f;
            if (name == "w_norm") {
                lo = 0.5f; hi = 1.5f;
            } else if (name == "w_down" || name == "w_inject") {
                lo = -0.08f; hi = 0.08f;
            } else if (name == "w_up") {
                lo = -0.15f; hi = 0.15f;
            }
            if (!test_hash()) {
                init_tensor_uniform(t, lo, hi);
                continue;
            }
            // the fixed seed of LLAMA_LOCALAI_EXT_TEST_HASH (one stream per tensor, in the order of the graph)
            std::mt19937 gen(seed++);
            std::uniform_real_distribution<float> dist(lo, hi);
            std::vector<float> v(ggml_nelements(t));
            for (float & f : v) {
                f = dist(gen);
            }
            if (t->type == GGML_TYPE_F32) {
                ggml_backend_tensor_set(t, v.data(), 0, v.size()*sizeof(float));
            } else {
                std::vector<uint8_t> q(ggml_nbytes(t));
                ggml_quantize_chunk(t->type, v.data(), q.data(), 0, ggml_nrows(t), t->ne[0], nullptr);
                ggml_backend_tensor_set(t, q.data(), 0, q.size());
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

        ggml_tensor * node = few ? localai_ext_hc_few_new(ctx, x, w_norm, w_down, w_up, w_inject, 1e-6f, LOCALAI_EXT_HC_PRE_FORCE)
                                 : localai_ext_hc_pre_new(ctx, x, w_norm, w_down, w_up, w_inject, 1e-6f, LOCALAI_EXT_HC_PRE_FORCE);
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

//   LOCALAI_MOE_FP4        the routed experts as one node against the CPU reference, which quantises the inputs of the
//                          matmuls as the node does (NMSE)
//   LOCALAI_MOE_FP4_SAME   the node twice in one graph, on the same backend: every value must have the same bits (the
//                          sum of the terms of a token does not depend on the order of the atomic adds)
//   LOCALAI_MOE_FP4_ERR    the node and the upstream nodes it stands for in one graph. The CPU side of the node does
//                          not quantise the inputs (the value both approximate). The test prints the error of the node
//                          and of the upstream nodes against it and fails when the node is more than 10% worse.
//   LOCALAI_MOE_FP4_GATE   the node with gate tile `tile` (flags, LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE) and with tile 0 in
//                          one graph: the same bits. With `uniform` each token takes top_k distinct experts drawn at random
//                          from all of them, as a trained router spreads a batch (init_mul_mat_id_ids gives every token
//                          the experts 0 to top_k - 1).
struct test_localai_moe_fp4 : public test_case {
    const int64_t n_embd;
    const int64_t n_ff;
    const int64_t n_expert;
    const int64_t top_k;
    const int64_t n_tokens;
    const int     mode;     // 0 against the CPU reference, 1 twice, 2 against the upstream nodes
    const bool    skip;     // some ids are negative
    const bool    scales;   // the weights have a scale per expert
    const bool    ids_view; // the ids are the first rows of a larger tensor, as a top-k view
    const bool    skewed;   // a few experts take most of the tokens and the input has a heavy tail, as in a model
    const int     tile;     // the gate tile (mode 4): 0 to 6
    const bool    uniform;  // routes drawn at random over all the experts

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 0 ? "LOCALAI_MOE_FP4" : mode == 1 ? "LOCALAI_MOE_FP4_SAME" : mode == 2 ? "LOCALAI_MOE_FP4_ERR" :
            mode == 4 ? "LOCALAI_MOE_FP4_GATE" : "LOCALAI_MOE_FP4_ROWS";
    }

    std::string vars() override {
        return VARS_TO_STR5(n_embd, n_ff, n_expert, top_k, n_tokens) + ",skip=" + std::to_string(skip) +
            ",scales=" + std::to_string(scales) + ",ids_view=" + std::to_string(ids_view) + ",skewed=" + std::to_string(skewed) +
            ",tile=" + std::to_string(tile) + ",uniform=" + std::to_string(uniform);
    }

    // the CPU reference makes the same quantised values; a rare other choice between two scale candidates of nearly the
    // same error stays below this
    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return mode == 0 ? 5e-4 : mode == 1 || mode == 4 ? 0.0 : mode == 2 ? 0.5 : 1e-6;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; } // registered from other.cpp

    double err(const float * a, const float * b, size_t n) override {
        if (mode == 0) {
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
        if (mode == 3) {
            // a: the node with the tile the down kernel takes by default (the second one where the feed-forward size
            // allows it), then with its first tile. The two add the same products in another grouping, so the values
            // agree closely. A failure prints where they differ.
            const double e = nmse(a + half, a, half);
            if (e > 1e-6) {
                double sum = 0.0;
                for (size_t i = 0; i < half; i++) {
                    sum += (double) a[i]*a[i];
                }
                const double limit = 1e-2*std::sqrt(sum/(double) half);
                size_t bad = 0, by_row[8] = {}, by_tile[8] = {}, by_tok[8] = {}, shown = 0;
                for (size_t i = 0; i < half; i++) {
                    if (std::fabs((double) a[i] - (double) a[half + i]) <= limit) {
                        continue;
                    }
                    const size_t tok = i / (size_t) n_embd, row = i % (size_t) n_embd;
                    bad++;
                    by_row[(row % 64)/8]++;
                    by_tile[(row/64) % 8]++;
                    by_tok[tok*8/(size_t) n_tokens]++;
                    if (shown++ < 6) {
                        printf("[LOCALAI_MOE_FP4_ROWS] token %zu row %zu: %g against %g\n", tok, row, (double) a[half + i], (double) a[i]);
                    }
                }
                printf("[LOCALAI_MOE_FP4_ROWS T=%lld] NMSE %.6g, %zu of %zu values differ; by row %% 64 in eighths:", (long long) n_tokens, e, bad, half);
                for (size_t v : by_row)  { printf(" %zu", v); }
                printf("; by tile of 64 rows mod 8:");
                for (size_t v : by_tile) { printf(" %zu", v); }
                printf("; by eighth of the tokens:");
                for (size_t v : by_tok)  { printf(" %zu", v); }
                printf(" ");
            }
            return e;
        }
        // a: the node, then the upstream nodes, on the tested backend. b: the same on the CPU, where the node is exact.
        const double e_node     = nmse(a, b, half);
        const double e_upstream = nmse(a + half, b, half);
        const double e_between  = nmse(a, a + half, half);
        const double e_cpu      = nmse(b + half, b, half);
        printf("[LOCALAI_MOE_FP4_ERR T=%lld] NMSE against the unquantised value: node %.6g, upstream nodes %.6g (ratio %.4f); node against upstream %.6g; CPU upstream %.3g ",
            (long long) n_tokens, e_node, e_upstream, e_upstream > 0.0 ? e_node/e_upstream : 0.0, e_between, e_cpu);
        return e_node > 1.10*e_upstream + 1e-7 ? 1.0 : 0.0;
    }

    test_localai_moe_fp4(int64_t n_embd = 2048, int64_t n_ff = 512, int64_t n_expert = 256, int64_t top_k = 8, int64_t n_tokens = 130,
            int mode = 0, bool skip = false, bool scales = true, bool ids_view = false, bool skewed = false, int tile = 0, bool uniform = false)
        : n_embd(n_embd), n_ff(n_ff), n_expert(n_expert), top_k(top_k), n_tokens(n_tokens), mode(mode), skip(skip), scales(scales),
          ids_view(ids_view), skewed(skewed), tile(tile), uniform(uniform) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (t->type == GGML_TYPE_I32) {
                continue;
            }
            if (name == "s_gate" || name == "s_up" || name == "s_down") {
                init_tensor_uniform(t, 0.5f, 1.5f);
            } else if (name == "weights") {
                init_tensor_uniform(t, 0.05f, 0.25f);
            } else if (name == "w_gate" || name == "w_up") {
                // a gate around the knee of the SiLU
                init_tensor_uniform(t, -0.06f, 0.06f);
            } else {
                init_tensor_uniform(t);
            }
        }
        init_mul_mat_id_ids(ctx, (int) n_expert, skip);
        if (uniform) {
            std::default_random_engine urng(1234);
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
                        std::swap(all[i], all[pick(urng)]);
                        data[i] = all[i % n_expert];
                    }
                    if (skip) {
                        mask_skipped_ids(data, r);
                    }
                    ggml_backend_tensor_set(t, data.data(), r*t->nb[1], t->ne[0]*sizeof(int32_t));
                }
            }
        }
        if (!skewed) {
            return;
        }
        std::mt19937 rng(1234);
        std::uniform_real_distribution<float> uni(0.0f, 1.0f);
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            if (t->view_src != nullptr) {
                continue;
            }
            if (t->type == GGML_TYPE_I32) {
                // expert n_expert * u^3: an eighth of the experts takes half of the tokens. No expert twice in a token.
                std::vector<int32_t> data(ggml_nelements(t));
                const int64_t width = t->ne[0];
                for (int64_t tok = 0; tok < t->ne[1]; tok++) {
                    for (int64_t i = 0; i < width; i++) {
                        int32_t e = 0;
                        bool    taken = true;
                        while (taken) {
                            const float u = uni(rng);
                            e = std::min((int32_t) n_expert - 1, (int32_t) ((float) n_expert*u*u*u));
                            taken = false;
                            for (int64_t j = 0; j < i; j++) {
                                taken = taken || data[tok*width + j] == e;
                            }
                        }
                        data[tok*width + i] = e;
                    }
                }
                ggml_backend_tensor_set(t, data.data(), 0, ggml_nbytes(t));
            } else if (std::string(ggml_get_name(t)) == "x") {
                // v^5 keeps the sign: most values are small next to the largest of their column
                std::vector<float> data(ggml_nelements(t));
                for (float & v : data) {
                    const float u = 2.0f*uni(rng) - 1.0f;
                    v = 4.0f*u*u*u*u*u;
                }
                ggml_backend_tensor_set(t, data.data(), 0, ggml_nbytes(t));
            }
        }
    }

    // the nodes of build_moe_ffn from the expert input to the sum
    ggml_tensor * upstream(ggml_context * ctx, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights, ggml_tensor * w_gate,
            ggml_tensor * w_up, ggml_tensor * w_down, ggml_tensor * s_gate, ggml_tensor * s_up, ggml_tensor * s_down) {
        ggml_tensor * cur = ggml_reshape_3d(ctx, x, n_embd, 1, n_tokens);
        ggml_tensor * up = ggml_mul_mat_id_ext(ctx, w_up, cur, ids, s_up, nullptr);
        ggml_prec_set_acc(up, GGML_PREC_BF16);
        ggml_tensor * gate = ggml_mul_mat_id_ext(ctx, w_gate, cur, ids, s_gate, nullptr);
        ggml_prec_set_acc(gate, GGML_PREC_BF16);
        ggml_tensor * h = ggml_swiglu_split(ctx, gate, up);
        ggml_tensor * experts = ggml_mul_mat_id_ext(ctx, w_down, h, ids, s_down, nullptr);
        ggml_prec_set_acc(experts, GGML_PREC_BF16);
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
        ggml_tensor * w_gate = ggml_new_tensor_3d(ctx, GGML_TYPE_NVFP4, n_embd, n_ff, n_expert);
        ggml_set_name(w_gate, "w_gate");
        ggml_tensor * w_up = ggml_new_tensor_3d(ctx, GGML_TYPE_NVFP4, n_embd, n_ff, n_expert);
        ggml_set_name(w_up, "w_up");
        ggml_tensor * w_down = ggml_new_tensor_3d(ctx, GGML_TYPE_NVFP4, n_ff, n_embd, n_expert);
        ggml_set_name(w_down, "w_down");
        ggml_tensor * s_gate = nullptr, * s_up = nullptr, * s_down = nullptr;
        if (scales || mode == 2) {
            s_gate = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
            ggml_set_name(s_gate, "s_gate");
            s_up = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
            ggml_set_name(s_up, "s_up");
            s_down = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
            ggml_set_name(s_down, "s_down");
        }

        const int flags = LOCALAI_EXT_MOE_FP4_FORCE | (mode == 2 ? LOCALAI_EXT_MOE_FP4_EXACT : 0) |
            (mode == 4 ? (tile + 1) << LOCALAI_EXT_MOE_FP4_UP_SHIFT : 0);
        ggml_tensor * node = localai_ext_moe_fp4_new(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down, flags, 0);
        ggml_set_name(node, "localai_moe_fp4");

        ggml_tensor * out = node;
        auto flat = [&](ggml_tensor * t) {
            return ggml_reshape_1d(ctx, ggml_cont(ctx, t), ggml_nelements(t));
        };
        if (mode == 1 || mode == 3) {
            ggml_tensor * again = localai_ext_moe_fp4_new(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down,
                flags | (mode == 3 ? LOCALAI_EXT_MOE_FP4_JOBS : 0), 0);
            out = ggml_concat(ctx, flat(node), flat(again), 0);
        } else if (mode == 4) {
            // tile 0 on the same inputs
            const int flags0 = LOCALAI_EXT_MOE_FP4_FORCE | (1 << LOCALAI_EXT_MOE_FP4_UP_SHIFT);
            ggml_tensor * ref = localai_ext_moe_fp4_new(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down, flags0, 0);
            out = ggml_concat(ctx, flat(node), flat(ref), 0);
        } else if (mode == 2) {
            out = ggml_concat(ctx, flat(node), flat(upstream(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down)), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

// localai.moe.few: mode 0 against the CPU reference, mode 1 with the upstream nodes in one graph (the bits,
// LOCALAI_MOE_FEW_EXACT), mode 2 a step of T tokens against T steps of one token in one graph (the bits of a token do
// not depend on the step, LOCALAI_MOE_FEW_ROWS)
struct test_localai_moe_few : public test_case {
    const int64_t n_embd;
    const int64_t n_ff;
    const int64_t n_expert;
    const int64_t top_k;
    const int64_t n_tokens;
    const int     mode;
    const bool    skip;     // some ids are negative
    const bool    scales;   // the weights have a scale per expert
    const bool    spread;   // each token takes top_k random experts of all of them (otherwise the first top_k, shuffled)

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return mode == 0 ? "LOCALAI_MOE_FEW" : mode == 1 ? "LOCALAI_MOE_FEW_EXACT" : "LOCALAI_MOE_FEW_ROWS";
    }

    std::string vars() override {
        return VARS_TO_STR5(n_embd, n_ff, n_expert, top_k, n_tokens) + ",skip=" + std::to_string(skip) +
            ",scales=" + std::to_string(scales) + ",spread=" + std::to_string(spread);
    }

    double max_nmse_err(ggml_backend_t backend) override {
        GGML_UNUSED(backend);
        return mode == 0 ? 1e-4 : 0.0;
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_OTHER; }

    double err(const float * a, const float * b, size_t n) override {
        if (mode == 0) {
            return test_case::err(a, b, n);
        }
        const size_t half = n / 2;
        size_t bad = 0, shown = 0;
        for (size_t i = 0; i < half; i++) {
            if (memcmp(&a[i], &a[half + i], sizeof(float)) != 0 && a[i] != a[half + i]) {
                if (shown++ < 4) {
                    printf("[%s] value %zu (token %zu): %.9g against %.9g\n", mode == 1 ? "LOCALAI_MOE_FEW_EXACT" : "LOCALAI_MOE_FEW_ROWS",
                        i, i / (size_t) n_embd, (double) a[i], (double) a[half + i]);
                }
                bad++;
            }
        }
        if (bad != 0) {
            printf("[%s T=%lld] %zu of %zu values differ ", mode == 1 ? "LOCALAI_MOE_FEW_EXACT" : "LOCALAI_MOE_FEW_ROWS", (long long) n_tokens, bad, half);
        }
        return (double) bad / (double) half;
    }

    test_localai_moe_few(int64_t n_embd, int64_t n_ff, int64_t n_expert, int64_t top_k, int64_t n_tokens, int mode,
            bool skip = false, bool scales = true, bool spread = true)
        : n_embd(n_embd), n_ff(n_ff), n_expert(n_expert), top_k(top_k), n_tokens(n_tokens), mode(mode), skip(skip), scales(scales),
          spread(spread) {}

    void initialize_tensors(ggml_context * ctx) override {
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            const std::string name = ggml_get_name(t);
            if (t->type == GGML_TYPE_I32) {
                continue;
            }
            if (name == "s_gate" || name == "s_up" || name == "s_down") {
                init_tensor_uniform(t, 0.5f, 1.5f);
            } else if (name == "weights") {
                init_tensor_uniform(t, 0.05f, 0.25f);
            } else if (name == "w_gate" || name == "w_up") {
                init_tensor_uniform(t, -0.06f, 0.06f);
            } else {
                init_tensor_uniform(t);
            }
        }
        init_mul_mat_id_ids(ctx, (int) n_expert, skip);
        if (!spread) {
            return;
        }
        std::mt19937 rng(1234);
        for (ggml_tensor * t = ggml_get_first_tensor(ctx); t != nullptr; t = ggml_get_next_tensor(ctx, t)) {
            if (t->type != GGML_TYPE_I32 || t->view_src != nullptr) {
                continue;
            }
            std::vector<int32_t> data(ggml_nelements(t));
            std::vector<int32_t> all(n_expert);
            for (int64_t tok = 0; tok < t->ne[1]; tok++) {
                for (int64_t e = 0; e < n_expert; e++) {
                    all[e] = (int32_t) e;
                }
                std::shuffle(all.begin(), all.end(), rng);
                for (int64_t i = 0; i < t->ne[0]; i++) {
                    // a few slots of a few tokens skip their expert
                    data[tok*t->ne[0] + i] = skip && (tok + i) % 5 == 3 ? -1 : all[i];
                }
            }
            ggml_backend_tensor_set(t, data.data(), 0, ggml_nbytes(t));
        }
    }

    // the nodes of build_moe_ffn from the expert input to the sum
    ggml_tensor * upstream(ggml_context * ctx, ggml_tensor * x, ggml_tensor * ids, ggml_tensor * weights, ggml_tensor * w_gate,
            ggml_tensor * w_up, ggml_tensor * w_down, ggml_tensor * s_gate, ggml_tensor * s_up, ggml_tensor * s_down) {
        ggml_tensor * cur = ggml_reshape_3d(ctx, x, n_embd, 1, n_tokens);
        ggml_tensor * up = ggml_mul_mat_id_ext(ctx, w_up, cur, ids, s_up, nullptr);
        ggml_prec_set_acc(up, GGML_PREC_BF16);
        ggml_tensor * gate = ggml_mul_mat_id_ext(ctx, w_gate, cur, ids, s_gate, nullptr);
        ggml_prec_set_acc(gate, GGML_PREC_BF16);
        ggml_tensor * h = ggml_swiglu_split(ctx, gate, up);
        ggml_tensor * experts = ggml_mul_mat_id_ext(ctx, w_down, h, ids, s_down, nullptr);
        ggml_prec_set_acc(experts, GGML_PREC_BF16);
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
        ggml_tensor * ids = ggml_new_tensor_2d(ctx, GGML_TYPE_I32, top_k, n_tokens);
        ggml_set_name(ids, "ids");
        ggml_tensor * weights = ggml_new_tensor_3d(ctx, GGML_TYPE_F32, 1, top_k, n_tokens);
        ggml_set_name(weights, "weights");
        ggml_tensor * w_gate = ggml_new_tensor_3d(ctx, GGML_TYPE_NVFP4, n_embd, n_ff, n_expert);
        ggml_set_name(w_gate, "w_gate");
        ggml_tensor * w_up = ggml_new_tensor_3d(ctx, GGML_TYPE_NVFP4, n_embd, n_ff, n_expert);
        ggml_set_name(w_up, "w_up");
        ggml_tensor * w_down = ggml_new_tensor_3d(ctx, GGML_TYPE_NVFP4, n_ff, n_embd, n_expert);
        ggml_set_name(w_down, "w_down");
        ggml_tensor * s_gate = nullptr, * s_up = nullptr, * s_down = nullptr;
        if (scales) {
            s_gate = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
            ggml_set_name(s_gate, "s_gate");
            s_up = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
            ggml_set_name(s_up, "s_up");
            s_down = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
            ggml_set_name(s_down, "s_down");
        }

        ggml_tensor * node = localai_ext_moe_few_new(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down, LOCALAI_EXT_MOE_FEW_FORCE);
        ggml_set_name(node, "localai_moe_few");

        auto flat = [&](ggml_tensor * t) {
            return ggml_reshape_1d(ctx, ggml_cont(ctx, t), ggml_nelements(t));
        };
        ggml_tensor * out = node;
        if (mode == 1) {
            out = ggml_concat(ctx, flat(node), flat(upstream(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down)), 0);
        } else if (mode == 2) {
            ggml_tensor * rows = nullptr;
            for (int64_t t = 0; t < n_tokens; t++) {
                ggml_tensor * xt = ggml_view_2d(ctx, x, n_embd, 1, x->nb[1], t*x->nb[1]);
                ggml_tensor * it = ggml_view_2d(ctx, ids, top_k, 1, ids->nb[1], t*ids->nb[1]);
                ggml_tensor * wt = ggml_view_3d(ctx, weights, 1, top_k, 1, weights->nb[1], weights->nb[2], t*weights->nb[2]);
                ggml_tensor * one = localai_ext_moe_few_new(ctx, xt, it, wt, w_gate, w_up, w_down, s_gate, s_up, s_down, LOCALAI_EXT_MOE_FEW_FORCE);
                rows = rows == nullptr ? one : ggml_concat(ctx, rows, one, 1); // [n_embd, t + 1]: few tensors, the test context holds 128
            }
            out = ggml_concat(ctx, flat(node), flat(rows), 0);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_moe_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // localai.moe.few: the shapes of Qwen4-35B-A3B (2048 wide, 512 rows per expert, 256 experts, top 8) for the steps of
    // decoding and of a verification, shared experts (spread=0: every token takes the experts 0 to 7), skipped slots,
    // no scales, other shapes (a down row longer than 8 blocks: a warp per row)
    for (int64_t n_tokens : { 1, 2, 3, 4, 8, 13, 16 }) {
        test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, n_tokens, 0));
        test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, n_tokens, 2));
    }
    for (int64_t n_tokens : { 1, 2, 4, 8 }) {
        test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, n_tokens, 1));
        test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, n_tokens, 1, false, true, false));
    }
    test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, 1, 1, true));
    test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, 4, 1, true));
    test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, 3, 0, false, false)); // no scales: upstream NVFP4 needs them, so only the CPU reference compares
    test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, 16, 2, false, true, false));
    test_cases.emplace_back(new test_localai_moe_few(2048, 512, 256, 8, 16, 2, true));
    test_cases.emplace_back(new test_localai_moe_few(1024, 1536, 64, 4, 1, 1));
    test_cases.emplace_back(new test_localai_moe_few(1024, 1536, 64, 4, 6, 0));
    test_cases.emplace_back(new test_localai_moe_few(512, 256, 32, 2, 5, 2));
    test_cases.emplace_back(new test_localai_moe_few(512, 256, 32, 2, 1, 1));

    // the shapes of Qwen4-35B-A3B: 2048 wide, 512 rows per expert, 256 experts, top 8
    for (int64_t n_tokens : { 1, 33, 130, 300 }) {
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, n_tokens, 0));
    }
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 130, 0, true));
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 130, 0, false, true, true));
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 64, 0, false, false));
    // a full prompt batch, and one with the routing and the input of a model
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 2048, 0));
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 1024, 0, false, true, true, true));
    // other shapes: few experts (long jobs), a feed-forward size that is not a multiple of 512 (the other down tile at
    // 2048 tokens), wide layers, top 1, more ids than experts in a job
    for (int64_t n_tokens : { 7, 257, 2048, 2500 }) {
        test_cases.emplace_back(new test_localai_moe_fp4(512, 256, 32, 4, n_tokens, 0));
    }
    test_cases.emplace_back(new test_localai_moe_fp4(256, 256, 64, 8, 600, 0, true));
    test_cases.emplace_back(new test_localai_moe_fp4(1024, 768, 64, 2, 2048, 0));
    test_cases.emplace_back(new test_localai_moe_fp4(4096, 1024, 32, 6, 100, 0));
    test_cases.emplace_back(new test_localai_moe_fp4(768, 512, 96, 1, 500, 0));

    // the same bits in every run
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 600, 1));
    test_cases.emplace_back(new test_localai_moe_fp4(512, 256, 32, 4, 2048, 1));
    test_cases.emplace_back(new test_localai_moe_fp4(512, 256, 32, 4, 300, 1, true));
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 2048, 1, false, true, true, true));

    // the row-major tile of the down kernel against the default tile
    for (int64_t n_tokens : { 130, 1024, 2048, 4096 }) {
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, n_tokens, 3));
    }
    test_cases.emplace_back(new test_localai_moe_fp4(1024, 1024, 32, 4, 2048, 3));
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 2048, 3, false, true, false, true));

    // the error against the upstream nodes
    for (int64_t n_tokens : { 300, 1024 }) {
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, n_tokens, 2));
    }
    test_cases.emplace_back(new test_localai_moe_fp4(512, 256, 32, 4, 2048, 2));
    test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 2048, 2, false, true, false, true));

    // every gate tile gives the bits of tile 0, on the planes path: routes over all 256 experts of the Qwen4 shape (a batch, and
    // a short batch through an ids view), a few experts with many routes each (more than one job an expert), skipped ids,
    // a skewed batch, and two small shapes (a feed-forward size of 768 rows, 512 wide). The CPU backend computes a reference
    // for every case, so the batches are kept small.
    for (int tile = 1; tile <= 6; tile++) {
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 200, 4, false, true, false, false, tile, true));
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 33, 4, false, true, true, false, tile, true));
        test_cases.emplace_back(new test_localai_moe_fp4(1024, 512, 32, 8, 700, 4, false, true, false, false, tile, true));
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 64, 8, 150, 4, true, true, false, false, tile, true));
        test_cases.emplace_back(new test_localai_moe_fp4(2048, 512, 256, 8, 150, 4, false, true, false, true, tile, false));
        test_cases.emplace_back(new test_localai_moe_fp4(1024, 768, 64, 2, 400, 4, false, true, false, false, tile, true));
        test_cases.emplace_back(new test_localai_moe_fp4(512, 256, 64, 8, 600, 4, false, true, false, false, tile, true));
    }
}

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

#include "localai-ext-ffn-post-cases.inc" // localai.moe.sum and localai.ffn.post
#include "localai-ext-gdn-cases.inc"      // localai.gdn
#include "localai-ext-gdp-cases.inc"      // localai.gdp
#include "localai-ext-moe-down-cases.inc" // localai.moe.down
#include "localai-ext-moe-mxfp4-cases.inc" // the MXFP4 form of localai.moe.fp4
#include "localai-ext-moe-tiles-cases.inc" // the expert tiles in use
#include "localai-ext-hc-link-cases.inc"  // the hc link
#include "localai-ext-qsa-cases.inc"      // localai.qsa.pick and localai.qsa.mask
#include "localai-ext-head-screen-cases.inc" // localai.head.screen

// the perf cases: one node each, the shapes of a batch of 2048 tokens of the two models
static void localai_ext_register_perf(std::vector<std::unique_ptr<test_case>> & test_cases) {
    localai_ext_register_ffn_post_perf(test_cases);
    localai_ext_register_gdn_perf(test_cases);
    localai_ext_register_gdp_perf(test_cases);
    localai_ext_register_moe_down_perf(test_cases);
    localai_ext_register_moe_mxfp4_perf(test_cases);
    localai_ext_register_hc_link_perf(test_cases);
    localai_ext_register_qsa_perf(test_cases);
    localai_ext_register_head_screen_perf(test_cases);
    for (bool rows16 : { false, true }) {
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 2048, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, false, rows16));
    }
    // the gate tile kernel at the batches of a long prompt (16-bit streams, the Maximum level)
    for (int64_t n_tokens : { 4096, 16384 }) {
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, false, true));
    }
    for (int64_t n_tokens : { 1, 4, 8, 16 }) {
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, false, false, true));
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
        // the gate tile kernel (from 256 tokens): a segment and a half, whole segments, a long prompt
        for (int64_t n_tokens : { 256, 384, 4096, 16384 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, false, true));
        }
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

    // localai.hc.few: every width of a decode or verify step (the mat-vec and few-row MMQ paths of each matmul, the gate
    // kernel up to 8 tokens and the upstream matmul of hc_up above), then other shapes and types (the upstream gate path)
    for (int64_t n_tokens = 1; n_tokens <= 16; n_tokens++) {
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, true, false, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, false, false, true));
    }
    for (int64_t n_tokens : { 1, 4, 9 }) {
        for (int64_t n_embd : { 512, 1024, 4096 }) {
            test_cases.emplace_back(new test_localai_hc_pre(n_embd, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, true, false, true));
        }
        test_cases.emplace_back(new test_localai_hc_pre(2048, 2, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, true, false, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 512, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, true, true, false, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q5_K, true, true, false, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q6_K, true, true, false, true));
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
        for (int64_t n_tokens : { 63, 64, 65, 255, 256, 287, 288, 289, 511, 512, 513, 1023, 1024, 1025, 2047, 8192, 16384 }) {
            test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, n_tokens, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        }
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 512, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 2, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, true));
        test_cases.emplace_back(new test_localai_hc_pre(2048, 4, 256, 257, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, GGML_TYPE_Q8_0, split, false));
    }

    localai_ext_register_moe_tests(test_cases);
    localai_ext_register_ffn_post_tests(test_cases);
    localai_ext_register_gdn_tests(test_cases);
    localai_ext_register_gdp_tests(test_cases);
    localai_ext_register_moe_down_tests(test_cases);
    localai_ext_register_moe_mxfp4_tests(test_cases);
    localai_ext_register_moe_tiles_tests(test_cases);
    localai_ext_register_head_screen_tests(test_cases);
    localai_ext_register_hc_link_tests(test_cases);
    localai_ext_register_qsa_tests(test_cases);
}
