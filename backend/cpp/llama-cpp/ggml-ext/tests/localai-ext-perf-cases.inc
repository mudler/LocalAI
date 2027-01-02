// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// test-backend-ops perf cases of the LocalAI ggml extension. apply-hooks.sh --tests copies this file next to
// tests/test-backend-ops/fusion.cpp, which includes it at file scope and calls the registration at the start of its perf cases.
//
//   LOCALAI_MOE_FP4_PERF       `copies` nodes localai.moe.fp4 on the same inputs, summed
//   LOCALAI_MOE_FP4_UPSTREAM   `copies` times the upstream nodes the node stands for (with the fusions of the backend), summed
//   LOCALAI_MOE_FP4_GATETIME   the node with gate tile `tile` (0 to 6, flags; LLAMA_LOCALAI_EXT_MOE_FP4_GATE_TILE decides
//                              for the others). For the time of the gate+up product, run it with LLAMA_LOCALAI_EXT_TRACE=2
//                              and take the median of the gate= field of the "moe.fp4 times" lines.
// The routes of every case are drawn over all the experts (the ids of init_mul_mat_id_ids name the first top_k experts only).
//
// The perf mode of test-backend-ops repeats only the last node of a graph, so each case holds its copies itself and
// reports a size that makes the harness run the graph once per measurement: the time it prints is the time of one graph,
// that is `copies` times the routed experts of one layer for one batch (plus copies - 1 adds of the outputs).

#include "../../ggml/src/localai-ext/localai-ext-ops.h"
#include <algorithm>
#include <random>
#include <vector>

struct test_localai_moe_fp4_perf : public test_case {
    const int64_t n_embd;
    const int64_t n_ff;
    const int64_t n_expert;
    const int64_t top_k;
    const int64_t n_tokens;
    const int     copies;
    const bool    upstream;
    const int     rows; // 0: the node with the first tile of the down kernel (the default is the second one)
    const int     tile; // -1: the switch decides; 0 to 6: the gate tile

    std::string op_desc(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return upstream ? "LOCALAI_MOE_FP4_UPSTREAM" : tile >= 0 ? "LOCALAI_MOE_FP4_GATETIME" : "LOCALAI_MOE_FP4_PERF";
    }

    std::string vars() override {
        return VARS_TO_STR7(n_embd, n_ff, n_expert, top_k, n_tokens, copies, rows) + ",tile=" + std::to_string(tile);
    }

    bool run_whole_graph() override { return true; }
    test_group group(ggml_tensor *) override { return TEST_GROUP_FUSION; } // registered from fusion.cpp

    // one run of the graph per measurement
    size_t op_size(ggml_tensor * t) override {
        GGML_UNUSED(t);
        return (size_t) 64 << 30;
    }

    test_localai_moe_fp4_perf(int64_t n_embd, int64_t n_ff, int64_t n_expert, int64_t top_k, int64_t n_tokens, int copies, bool upstream, int rows = 1, int tile = -1)
        : n_embd(n_embd), n_ff(n_ff), n_expert(n_expert), top_k(top_k), n_tokens(n_tokens), copies(copies), upstream(upstream), rows(rows), tile(tile) {}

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
        // The ids of init_mul_mat_id_ids name the first top_k experts only. A model sends the tokens of a batch to nearly
        // every expert, and the expert weights that a batch reads set its time: take top_k of all the experts per token.
        std::mt19937 rng(4321);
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
                for (int64_t i = 0; i < t->ne[0]; i++) {
                    std::uniform_int_distribution<int64_t> pick(i, n_expert - 1);
                    std::swap(all[i], all[pick(rng)]);
                    data[tok*t->ne[0] + i] = all[i];
                }
            }
            ggml_backend_tensor_set(t, data.data(), 0, ggml_nbytes(t));
        }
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
        ggml_tensor * s_gate = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
        ggml_set_name(s_gate, "s_gate");
        ggml_tensor * s_up = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
        ggml_set_name(s_up, "s_up");
        ggml_tensor * s_down = ggml_new_tensor_1d(ctx, GGML_TYPE_F32, n_expert);
        ggml_set_name(s_down, "s_down");

        ggml_tensor * out = nullptr;
        for (int c = 0; c < copies; c++) {
            ggml_tensor * cur = nullptr;
            if (!upstream) {
                cur = localai_ext_moe_fp4_new(ctx, x, ids, weights, w_gate, w_up, w_down, s_gate, s_up, s_down, LOCALAI_EXT_MOE_FP4_FORCE | (rows ? 0 : LOCALAI_EXT_MOE_FP4_JOBS) |
                    (tile >= 0 ? (tile + 1) << LOCALAI_EXT_MOE_FP4_UP_SHIFT : 0), 0);
            } else {
                // the nodes of build_moe_ffn from the expert input to the sum
                ggml_tensor * in = ggml_reshape_3d(ctx, x, n_embd, 1, n_tokens);
                ggml_tensor * up = ggml_mul_mat_id_ext(ctx, w_up, in, ids, s_up, nullptr);
                ggml_prec_set_acc(up, GGML_PREC_BF16);
                ggml_tensor * gate = ggml_mul_mat_id_ext(ctx, w_gate, in, ids, s_gate, nullptr);
                ggml_prec_set_acc(gate, GGML_PREC_BF16);
                ggml_tensor * h = ggml_swiglu_split(ctx, gate, up);
                ggml_tensor * experts = ggml_mul_mat_id_ext(ctx, w_down, h, ids, s_down, nullptr);
                ggml_prec_set_acc(experts, GGML_PREC_BF16);
                experts = ggml_mul(ctx, experts, weights);
                for (int64_t i = 0; i < top_k; i++) {
                    ggml_tensor * e = ggml_view_2d(ctx, experts, n_embd, n_tokens, experts->nb[2], i*experts->nb[1]);
                    cur = cur == nullptr ? e : ggml_add(ctx, cur, e);
                }
            }
            out = out == nullptr ? cur : ggml_add(ctx, out, cur);
        }
        if (copies == 1 && upstream && top_k == 1) {
            out = ggml_cont(ctx, out);
        }
        ggml_set_name(out, "out");
        return out;
    }
};

static void localai_ext_register_perf_tests(std::vector<std::unique_ptr<test_case>> & test_cases) {
    // the routed experts of one layer of Qwen4-35B-A3B (2048 wide, 512 rows per expert, 256 experts, top 8)
    for (int64_t n_tokens : { 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384 }) {
        const int copies = n_tokens > 2048 ? 2 : 4;
        for (bool upstream : { false, true }) {
            test_cases.emplace_back(new test_localai_moe_fp4_perf(2048, 512, 256, 8, n_tokens, copies, upstream));
        }
        if (n_tokens >= 1024) {
            test_cases.emplace_back(new test_localai_moe_fp4_perf(2048, 512, 256, 8, n_tokens, copies, false, 0));
        }
    }
    // the gate tiles at the widths of a prompt chunk, one node a graph
    for (int64_t n_tokens : { 512, 1024, 2048, 4096, 8192, 16384 }) {
        for (int tile = 0; tile <= 6; tile++) {
            test_cases.emplace_back(new test_localai_moe_fp4_perf(2048, 512, 256, 8, n_tokens, 1, false, 1, tile));
        }
    }
}
