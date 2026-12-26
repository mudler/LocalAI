// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.hc.pre and localai.hc.few (the same mix): plain loops over the tokens, in F32 with F64 sums. The streams x are F32, or 16-bit
// rows for variant 1 (each value is converted to F32 as it is read). It defines what the op means (the
// test cases compare the CUDA kernels with it) and lets a graph that holds the node run on the CPU backend. The
// model builder never emits the node for a layer on the CPU, where the upstream nodes are faster.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"

#include <algorithm>
#include <cmath>
#include <vector>

// out[t*out_stride + r] = sum_k w[r,k] * in[t*w->ne[0] + k] for the n_t tokens of in, rows of any type of the weight
static void localai_ext_cpu_mul_mat(const ggml_tensor * w, const float * in, const int64_t n_t, float * out, const int64_t out_stride) {
    const int64_t k = w->ne[0];
    std::vector<float> row(k);
    const ggml_type_traits * tr = ggml_get_type_traits(w->type);
    for (int64_t r = 0; r < w->ne[1]; r++) {
        const char * src = (const char *) w->data + r*w->nb[1];
        if (w->type == GGML_TYPE_F32) {
            memcpy(row.data(), src, k*sizeof(float));
        } else {
            GGML_ASSERT(tr->to_float != nullptr);
            tr->to_float(src, row.data(), k);
        }
        for (int64_t t = 0; t < n_t; t++) {
            const float * a = in + t*k;
            double sum = 0.0;
            for (int64_t i = 0; i < k; i++) {
                sum += (double) row[i] * (double) a[i];
            }
            out[t*out_stride + r] = (float) sum;
        }
    }
}

// value i of a tensor of rows, F32 or 16-bit
static inline float localai_ext_cpu_row(const ggml_tensor * t, const int64_t i) {
    return t->type == LOCALAI_EXT_ROW16_TYPE ? ggml_fp16_to_fp32(((const ggml_fp16_t *) t->data)[i]) : ((const float *) t->data)[i];
}

static void localai_ext_cpu_hc_pre(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * x  = dst->src[0];
    const ggml_tensor * wn = dst->src[1];
    const ggml_tensor * wd = dst->src[2];
    const ggml_tensor * wu = dst->src[3];
    const ggml_tensor * wi = dst->src[4];

    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION && p.variant == (localai_ext_is_row16(x) ? 1 : 0));
    const bool split = (p.flags & LOCALAI_EXT_HC_PRE_SPLIT) != 0;
    GGML_ASSERT(split == (wi != nullptr));
    GGML_ASSERT((x->type == GGML_TYPE_F32 || localai_ext_is_row16(x)) && wn->type == GGML_TYPE_F32 && dst->type == GGML_TYPE_F32);
    GGML_ASSERT(ggml_is_contiguous(x) && ggml_is_contiguous(wn));

    const int64_t n_embd = x->ne[0];
    const int64_t hc     = x->ne[1];
    const int64_t T      = x->ne[2];
    const int64_t n_lo   = p.n_lo;
    const int64_t n_rows = split ? n_lo : n_lo + hc;
    const int64_t dim    = hc*n_embd;

    float * mixed  = (float *) dst->data;
    float * inject = mixed + n_embd*T;

    const int64_t t0 = T*params->ith/params->nth;
    const int64_t t1 = T*(params->ith + 1)/params->nth;
    const int64_t chunk = 16;

    std::vector<float> xn(chunk*dim);
    std::vector<float> raw(chunk*n_rows);
    std::vector<float> lo(chunk*n_lo);
    std::vector<float> gate(chunk*dim);
    std::vector<float> xrow(n_embd);

    for (int64_t c0 = t0; c0 < t1; c0 += chunk) {
        const int64_t n_t = std::min(chunk, t1 - c0);

        // xn = rms_norm(x) * w_norm, per stream
        for (int64_t t = 0; t < n_t; t++) {
            for (int64_t h = 0; h < hc; h++) {
                float * xs = xrow.data();
                for (int64_t i = 0; i < n_embd; i++) {
                    xs[i] = localai_ext_cpu_row(x, ((c0 + t)*hc + h)*n_embd + i);
                }
                double ss = 0.0;
                for (int64_t i = 0; i < n_embd; i++) {
                    ss += (double) xs[i]*(double) xs[i];
                }
                const float s = 1.0f/sqrtf((float) (ss/(double) n_embd) + p.eps);
                const float * w = (const float *) wn->data + h*n_embd;
                for (int64_t i = 0; i < n_embd; i++) {
                    xn[t*dim + h*n_embd + i] = s*xs[i]*w[i];
                }
            }
        }

        // the low-rank rows and the inject rows
        localai_ext_cpu_mul_mat(wd, xn.data(), n_t, raw.data(), n_rows);
        for (int64_t t = 0; t < n_t; t++) {
            for (int64_t r = 0; r < n_lo; r++) {
                const float v = p.scale*raw[t*n_rows + r];
                lo[t*n_lo + r] = v/(1.0f + expf(-v));
            }
            if (!split) {
                for (int64_t j = 0; j < hc; j++) {
                    inject[(c0 + t)*hc + j] = p.scale*raw[t*n_rows + n_lo + j];
                }
            }
        }
        if (split) {
            std::vector<float> inj(chunk*hc);
            localai_ext_cpu_mul_mat(wi, xn.data(), n_t, inj.data(), hc);
            for (int64_t t = 0; t < n_t; t++) {
                for (int64_t j = 0; j < hc; j++) {
                    inject[(c0 + t)*hc + j] = p.scale*inj[t*hc + j];
                }
            }
        }

        // the gate, then the mean over the streams of xn * sigmoid(gate)
        localai_ext_cpu_mul_mat(wu, lo.data(), n_t, gate.data(), dim);
        for (int64_t t = 0; t < n_t; t++) {
            for (int64_t i = 0; i < n_embd; i++) {
                float sum = 0.0f;
                for (int64_t h = 0; h < hc; h++) {
                    const float g = gate[t*dim + h*n_embd + i];
                    sum += xn[t*dim + h*n_embd + i]*(1.0f/(1.0f + expf(-g)));
                }
                mixed[(c0 + t)*n_embd + i] = p.scale*sum;
            }
        }
    }
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_HC \
    { LOCALAI_EXT_OP_HC_PRE, localai_ext_cpu_hc_pre }, \
    { LOCALAI_EXT_OP_HC_FEW, localai_ext_cpu_hc_pre },
