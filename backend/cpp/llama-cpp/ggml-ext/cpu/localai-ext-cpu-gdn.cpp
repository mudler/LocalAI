// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.gdn (localai-ext-gdn.h): the convolution with its window, the SiLU, the l2 norm of q and k and
// the gated delta rule of GGML_OP_GATED_DELTA_NET, as plain loops in F32 (the norm sums in F64). It defines what the op
// means (the test cases compare the CUDA kernels with it). The model builder never emits the node for a layer on the CPU.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"

#include <cmath>
#include <vector>

static void localai_ext_cpu_gdn(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * x      = dst->src[0];
    const ggml_tensor * window = dst->src[1];
    ggml_tensor *       cell   = dst->src[2];
    const ggml_tensor * w      = dst->src[3];
    const ggml_tensor * g      = dst->src[4];
    const ggml_tensor * beta   = dst->src[5];
    const ggml_tensor * state  = dst->src[6];
    ggml_tensor *       scell  = dst->src[7];
    GGML_ASSERT(x->type == GGML_TYPE_F32 || x->type == GGML_TYPE_BF16); // BF16 rows: LLAMA_LOCALAI_GDN_QKV_BF16
    for (int i = 1; i < 8; i++) {
        GGML_ASSERT(dst->src[i]->type == GGML_TYPE_F32);
    }
    GGML_ASSERT(ggml_is_contiguous(w) && ggml_is_contiguous(state) && ggml_is_contiguous(dst));

    const localai_ext_params p = localai_ext_get_params(dst);
    const int64_t D   = 128;
    const int64_t C   = x->ne[0];
    const int64_t T   = x->ne[1];
    const int64_t S   = x->ne[2];
    const int64_t H   = g->ne[1];
    const int64_t H_k = (C - H*D)/(2*D);
    GGML_ASSERT(H_k > 0 && H % H_k == 0 && C == 2*H_k*D + H*D);

    const float * ws = (const float *) w->data;
    // the input of the convolution at token t (t < 0: the window) of channel c
    const auto xin = [&](int64_t s, int64_t t, int64_t c) -> float {
        if (t >= 0) {
            const char * p = (const char *) x->data + s*x->nb[2] + t*x->nb[1] + c*x->nb[0];
            return x->type == GGML_TYPE_BF16 ? ggml_bf16_to_fp32(*(const ggml_bf16_t *) p) : *(const float *) p;
        }
        return *(const float *) ((const char *) window->data + s*window->nb[1] + (3*c + t + 3)*sizeof(float));
    };
    const auto conv = [&](int64_t s, int64_t t, int64_t c) -> float {
        float sum = 0.0f;
        for (int64_t j = 0; j < 4; j++) {
            sum += xin(s, t - 3 + j, c)*ws[4*c + j];
        }
        return sum/(1.0f + expf(-sum));
    };
    const auto at = [](const ggml_tensor * t, int64_t i1, int64_t i2, int64_t i3) -> float {
        return *(const float *) ((const char *) t->data + i1*t->nb[1] + i2*t->nb[2] + i3*t->nb[3]);
    };

    const float scale = 1.0f/sqrtf((float) D);
    std::vector<float> st(D*D), q(D), k(D), v(D), delta(D);

    // one (seq, value head) per task; the state rows of a head are read before its cell is written, by the same thread
    for (int64_t ir = params->ith; ir < S*H; ir += params->nth) {
        const int64_t s  = ir / H;
        const int64_t h  = ir % H;
        const int64_t qh = h % H_k;
        const float * s_in = (const float *) state->data + (s*H + h)*D*D;
        memcpy(st.data(), s_in, D*D*sizeof(float));

        for (int64_t t = 0; t < T; t++) {
            double sq = 0.0, sk = 0.0;
            for (int64_t i = 0; i < D; i++) {
                q[i] = conv(s, t, qh*D + i);
                k[i] = conv(s, t, H_k*D + qh*D + i);
                v[i] = conv(s, t, 2*H_k*D + h*D + i);
                sq += (double) q[i]*q[i];
                sk += (double) k[i]*k[i];
            }
            const float nq = 1.0f/sqrtf((float) (sq/D) + p.eps);
            const float nk = 1.0f/sqrtf((float) (sk/D) + p.eps);
            for (int64_t i = 0; i < D; i++) {
                q[i] = q[i]*nq*p.scale;
                k[i] = k[i]*nk*p.scale;
            }

            // the gated delta rule of GGML_OP_GATED_DELTA_NET: st[j*D + i] is S[i][j] (key i, value j)
            const float decay = expf(at(g, h, t, s));
            const float b     = at(beta, h, t, s);
            for (int64_t i = 0; i < D*D; i++) {
                st[i] *= decay;
            }
            for (int64_t j = 0; j < D; j++) {
                float sum = 0.0f;
                for (int64_t i = 0; i < D; i++) {
                    sum += st[j*D + i]*k[i];
                }
                delta[j] = (v[j] - sum)*b;
            }
            for (int64_t j = 0; j < D; j++) {
                for (int64_t i = 0; i < D; i++) {
                    st[j*D + i] += k[i]*delta[j];
                }
            }
            float * out = (float *) dst->data + ((s*T + t)*H + h)*D;
            for (int64_t j = 0; j < D; j++) {
                float sum = 0.0f;
                for (int64_t i = 0; i < D; i++) {
                    sum += st[j*D + i]*q[i];
                }
                out[j] = sum*scale;
            }
        }
        memcpy((float *) ((char *) scell->data + s*scell->nb[1]) + h*D*D, st.data(), D*D*sizeof(float));
    }

    // the store of the new window, after every task has read the old one (the cell may be the window itself)
    ggml_barrier(params->threadpool);
    if (params->ith == 0) {
        for (int64_t s = 0; s < S; s++) {
            float * out = (float *) ((char *) cell->data + s*cell->nb[1]);
            for (int64_t c = 0; c < C; c++) {
                for (int64_t j = 0; j < 3; j++) {
                    out[3*c + j] = xin(s, T - 3 + j, c);
                }
            }
        }
    }
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_GDN \
    { LOCALAI_EXT_OP_GDN, localai_ext_cpu_gdn },
