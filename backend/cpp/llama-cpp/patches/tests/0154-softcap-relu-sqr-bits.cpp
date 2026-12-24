// LocalAI 0154 bit test: the clamped squared ReLU as one graph (fused by the CUDA backend when the switch is on)
// against the same five operations run one per graph (never fused), on random, extreme and special values.
// Build: g++ -std=c++17 -Illama.cpp/ggml/include 0154-softcap-relu-sqr-bits.cpp -Lbin -lggml -lggml-base -lggml-cuda -o bits0154
// Run with LLAMA_LOCALAI_SOFTCAP_RELU_SQR_TRACE=1 to count the fused nodes. Exit code 0: every case is bit-equal.
#include "ggml.h"
#include "ggml-alloc.h"
#include "ggml-backend.h"
#include "ggml-cuda.h"

#include <cstdint>
#include <cstdio>
#include <cstring>
#include <random>
#include <vector>

static std::vector<float> run(ggml_backend_t be, const std::vector<float> & x, int64_t n0, int64_t n1, float cap, bool fused) {
    const size_t n = x.size();
    ggml_init_params ip = { 64 * ggml_tensor_overhead() + 8 * ggml_graph_overhead(), nullptr, true };
    ggml_context * ctx = ggml_init(ip);
    ggml_tensor * a = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n0, n1);
    std::vector<ggml_tensor *> in(5, nullptr), out(5, nullptr);
    if (fused) {
        ggml_tensor * t  = ggml_tanh(ctx, ggml_scale(ctx, a, 1.0f / cap));
        ggml_tensor * c  = ggml_scale(ctx, t, cap);
        out[4] = ggml_sqr(ctx, ggml_relu(ctx, c));
    } else {
        // one graph per node: the input of every stage is a leaf, so no two nodes can be fused
        for (int k = 0; k < 5; k++) {
            in[k] = ggml_new_tensor_2d(ctx, GGML_TYPE_F32, n0, n1);
            switch (k) {
                case 0: out[k] = ggml_scale(ctx, in[k], 1.0f / cap); break;
                case 1: out[k] = ggml_tanh(ctx, in[k]);              break;
                case 2: out[k] = ggml_scale(ctx, in[k], cap);        break;
                case 3: out[k] = ggml_relu(ctx, in[k]);              break;
                default: out[k] = ggml_sqr(ctx, in[k]);              break;
            }
        }
    }
    ggml_backend_buffer_t buf = ggml_backend_alloc_ctx_tensors(ctx, be);
    ggml_backend_tensor_set(a, x.data(), 0, n * sizeof(float));
    std::vector<float> res(n);
    if (fused) {
        ggml_cgraph * gf = ggml_new_graph(ctx);
        ggml_build_forward_expand(gf, out[4]);
        for (int rep = 0; rep < 2; rep++) {
            ggml_backend_graph_compute(be, gf);
        }
        ggml_backend_tensor_get(out[4], res.data(), 0, n * sizeof(float));
    } else {
        ggml_backend_tensor_copy(a, in[0]);
        for (int k = 0; k < 5; k++) {
            if (k > 0) {
                ggml_backend_tensor_copy(out[k - 1], in[k]);
            }
            ggml_cgraph * g = ggml_new_graph(ctx);
            ggml_build_forward_expand(g, out[k]);
            ggml_backend_graph_compute(be, g);
        }
        ggml_backend_tensor_get(out[4], res.data(), 0, n * sizeof(float));
    }
    ggml_backend_buffer_free(buf);
    ggml_free(ctx);
    return res;
}

int main() {
    ggml_backend_t be = ggml_backend_cuda_init(0);
    if (!be) { fprintf(stderr, "no CUDA device\n"); return 2; }
    struct shape { int64_t n0, n1; };
    const shape shapes[] = { {1, 1}, {10, 10}, {5005, 1}, {1856, 512}, {4096, 10}, {1856, 4096}, {257, 33} };
    const float caps[] = { 10.0f, 0.5f, 3.0f, 100.0f };
    std::mt19937 rng(7);
    int bad = 0, cases = 0;
    for (const auto & s : shapes) {
        for (float cap : caps) {
            for (int kind = 0; kind < 4; kind++) {
                std::vector<float> x((size_t) s.n0 * s.n1);
                std::uniform_real_distribution<float> d1(-3.0f, 3.0f), d2(-1000.0f, 1000.0f);
                std::normal_distribution<float> dn(0.0f, 20.0f);
                for (size_t i = 0; i < x.size(); i++) {
                    switch (kind) {
                        case 0: x[i] = d1(rng); break;
                        case 1: x[i] = d2(rng); break;
                        case 2: x[i] = dn(rng); break;
                        default: x[i] = (i % 7 == 0) ? -0.0f : (i % 7 == 1) ? 0.0f : (i % 7 == 2) ? 1e-30f : (i % 7 == 3) ? -1e-30f : (i % 7 == 4) ? 1e30f : (i % 7 == 5) ? -1e30f : d1(rng);
                    }
                }
                const auto f = run(be, x, s.n0, s.n1, cap, true);
                const auto u = run(be, x, s.n0, s.n1, cap, false);
                const bool same = memcmp(f.data(), u.data(), f.size() * sizeof(float)) == 0;
                cases++;
                if (!same) {
                    bad++;
                    size_t first = 0; while (f[first] == u[first]) first++;
                    printf("DIFF shape %lldx%lld cap %g kind %d: first at %zu fused %.9g unfused %.9g\n", (long long) s.n0, (long long) s.n1, cap, kind, first, f[first], u[first]);
                }
            }
        }
    }
    printf("bits0154: %d cases, %d differ\n", cases, bad);
    ggml_backend_free(be);
    return bad ? 1 : 0;
}
