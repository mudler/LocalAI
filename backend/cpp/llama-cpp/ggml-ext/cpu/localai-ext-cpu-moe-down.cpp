// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.moe.down: plain loops with F64 sums over the dequantised weights and the activated values,
// which are not quantised. It defines what the op means (the test cases compare the CUDA op with it) and lets a graph
// that holds the node run on the CPU backend. The model builder never emits the node for a layer on the CPU.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"

#include <cmath>
#include <vector>

static void localai_ext_cpu_moe_down(const ggml_compute_params * params, ggml_tensor * dst) {
    if (params->ith != 0) {
        return;
    }
    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION && p.variant == 0);
    GGML_ASSERT(p.n_lo == LOCALAI_EXT_MOE_DOWN_ACT_RELU2 || p.n_lo == LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP);
    const ggml_tensor * x = dst->src[0], * w = dst->src[1], * ids = dst->src[2];
    GGML_ASSERT(x->type == GGML_TYPE_F32 && ggml_is_contiguous(x) && ids->type == GGML_TYPE_I32 && dst->type == GGML_TYPE_F32);

    const int64_t n_ff = w->ne[0], n_embd = w->ne[1], n_expert = w->ne[2];
    const int64_t k = ids->ne[0], T = ids->ne[1];
    const ggml_type_traits * traits = ggml_get_type_traits(w->type);
    GGML_ASSERT(traits->to_float != nullptr && n_ff % ggml_blck_size(w->type) == 0);

    std::vector<float> h(n_ff), row(n_ff);
    for (int64_t t = 0; t < T; t++) {
        for (int64_t j = 0; j < k; j++) {
            const int32_t e = *(const int32_t *) ((const char *) ids->data + t*ids->nb[1] + j*ids->nb[0]);
            float * out = (float *) ((char *) dst->data + t*dst->nb[2] + j*dst->nb[1]);
            if (e < 0 || e >= n_expert) {
                for (int64_t i = 0; i < n_embd; i++) {
                    out[i] = 0.0f;
                }
                continue;
            }
            const float * xr = (const float *) ((const char *) x->data + t*x->nb[2] + j*x->nb[1]);
            for (int64_t c = 0; c < n_ff; c++) {
                float v = xr[c];
                if (p.n_lo == LOCALAI_EXT_MOE_DOWN_ACT_SOFTCAP) {
                    v = std::tanh(v*p.scale)*p.eps;
                }
                const float r = v > 0.0f ? v : 0.0f;
                h[c] = r*r;
            }
            for (int64_t i = 0; i < n_embd; i++) {
                traits->to_float((const char *) w->data + e*w->nb[2] + i*w->nb[1], row.data(), n_ff);
                double sum = 0.0;
                for (int64_t c = 0; c < n_ff; c++) {
                    sum += (double) row[c]*(double) h[c];
                }
                out[i] = (float) sum;
            }
        }
    }
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_MOE_DOWN \
    { LOCALAI_EXT_OP_MOE_DOWN, localai_ext_cpu_moe_down },
