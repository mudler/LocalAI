// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.gdp (localai-ext-gdp.h): the convolution with its window (full form), the SiLU, the l2 norm of
// q and k and the gated delta rule of GGML_OP_GATED_DELTA_NET over the R steps of each token, as plain loops in F32 (the
// norm sums in F64). It defines what the op means (the test cases compare the CUDA kernels with it). The model builder
// never emits the node for a layer on the CPU.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"

#include <cmath>
#include <vector>

static void localai_ext_cpu_gdp(const ggml_compute_params * params, ggml_tensor * dst) {
    const localai_ext_params p = localai_ext_get_params(dst);
    const bool conv = (p.flags & LOCALAI_EXT_GDP_CONV) != 0;
    const bool vpad = (p.flags & LOCALAI_EXT_GDP_VPAD) != 0;
    // the full form has the gates in one tensor [(1 + R) H, T, S]: g, then beta from column H
    const ggml_tensor * g     = dst->src[conv ? 6 : 1];
    const ggml_tensor * beta  = dst->src[conv ? 6 : 2];
    const ggml_tensor * state = dst->src[conv ? 7 : 3];
    ggml_tensor *       scell = dst->src[conv ? 8 : 4];
    GGML_ASSERT(ggml_is_contiguous(state) && ggml_is_contiguous(dst));

    const int64_t D = LOCALAI_EXT_GDP_D, R = LOCALAI_EXT_GDP_STEPS, V = dst->ne[0];
    const int64_t H = dst->ne[1], T = dst->ne[2], S = dst->ne[3];
    const int64_t b_off = conv ? H : 0;
    const int64_t C = H*(D*(1 + R) + R*V);
    const int64_t c_k = H*D, c_v = H*D*(1 + R);

    // the input of the convolution (full form) at token t (t < 0: the window) of channel c
    const auto xin = [&](int64_t s, int64_t t, int64_t c) -> float {
        if (t >= 0) {
            const int pc = c >= c_v ? 2 : c >= c_k ? 1 : 0;
            const int64_t c0 = pc == 2 ? c_v : pc == 1 ? c_k : 0;
            const ggml_tensor * x = dst->src[pc];
            return *(const float *) ((const char *) x->data + (s*T + t)*x->nb[1] + (c - c0)*sizeof(float));
        }
        const ggml_tensor * window = dst->src[3];
        return *(const float *) ((const char *) window->data + s*window->nb[1] + (3*c + t + 3)*sizeof(float));
    };
    // the output of the convolution after its SiLU
    const auto mix = [&](int64_t s, int64_t t, int64_t c) -> float {
        if (!conv) {
            const ggml_tensor * m = dst->src[0];
            return *(const float *) ((const char *) m->data + s*m->nb[2] + t*m->nb[1] + c*sizeof(float));
        }
        const float * ws = (const float *) dst->src[5]->data;
        float sum = 0.0f;
        for (int64_t j = 0; j < 4; j++) {
            sum += xin(s, t - 3 + j, c)*ws[4*c + j];
        }
        return sum/(1.0f + expf(-sum));
    };

    const float scale = 1.0f/sqrtf((float) D);
    std::vector<float> st(D*D), q(D), k(D), v(D), delta(D);

    // one (seq, head) per task; the state rows of a head are read before its cell is written, by the same thread
    for (int64_t ir = params->ith; ir < S*H; ir += params->nth) {
        const int64_t s = ir / H;
        const int64_t h = ir % H;
        const float * s_in = (const float *) state->data + (s*H + h)*D*D;
        memcpy(st.data(), s_in, D*D*sizeof(float));

        for (int64_t t = 0; t < T; t++) {
            double sq = 0.0;
            for (int64_t i = 0; i < D; i++) {
                q[i] = mix(s, t, h*D + i);
                sq += (double) q[i]*q[i];
            }
            const float nq = 1.0f/sqrtf((float) (sq/D) + p.eps);
            for (int64_t i = 0; i < D; i++) {
                q[i] = q[i]*nq*p.scale;
            }
            for (int64_t j = 0; j < R; j++) {
                double sk = 0.0;
                for (int64_t i = 0; i < D; i++) {
                    k[i] = mix(s, t, c_k + j*H*D + h*D + i);
                    sk += (double) k[i]*k[i];
                }
                const float nk = 1.0f/sqrtf((float) (sk/D) + p.eps);
                for (int64_t i = 0; i < D; i++) {
                    k[i] = k[i]*nk*p.scale;
                }
                for (int64_t i = 0; i < D; i++) {
                    if (vpad) {
                        const ggml_tensor * vp = dst->src[5];
                        v[i] = ((const float *) vp->data)[(((s*T + t)*R + j)*H + h)*D + i];
                    } else {
                        v[i] = i < V ? mix(s, t, c_v + j*H*V + h*V + i) : 0.0f;
                    }
                }

                // the gated delta rule of GGML_OP_GATED_DELTA_NET: st[c*D + i] is S[i][c] (key i, value c); the gate of
                // the token at step 0 only
                const float decay = j == 0 ? expf(*(const float *) ((const char *) g->data + s*g->nb[2] + t*g->nb[1] + h*g->nb[0])) : 1.0f;
                const float bb    = *(const float *) ((const char *) beta->data + s*beta->nb[2] + t*beta->nb[1] + (b_off + j*H + h)*beta->nb[0]);
                for (int64_t i = 0; i < D*D; i++) {
                    st[i] *= decay;
                }
                for (int64_t c = 0; c < D; c++) {
                    float sum = 0.0f;
                    for (int64_t i = 0; i < D; i++) {
                        sum += st[c*D + i]*k[i];
                    }
                    delta[c] = (v[c] - sum)*bb;
                }
                for (int64_t c = 0; c < D; c++) {
                    for (int64_t i = 0; i < D; i++) {
                        st[c*D + i] += k[i]*delta[c];
                    }
                }
            }
            // q is read at the last step only
            float * out = (float *) dst->data + ((s*T + t)*H + h)*V;
            for (int64_t c = 0; c < V; c++) {
                float sum = 0.0f;
                for (int64_t i = 0; i < D; i++) {
                    sum += st[c*D + i]*q[i];
                }
                out[c] = sum*scale;
            }
        }
        memcpy((float *) ((char *) scell->data + s*scell->nb[1]) + h*D*D, st.data(), D*D*sizeof(float));
    }

    // the store of the new window, after every task has read the old one (the cell may be the window itself)
    if (conv) {
        ggml_barrier(params->threadpool);
        if (params->ith == 0) {
            ggml_tensor * cell = dst->src[4];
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
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_GDP \
    { LOCALAI_EXT_OP_GDP, localai_ext_cpu_gdp },
