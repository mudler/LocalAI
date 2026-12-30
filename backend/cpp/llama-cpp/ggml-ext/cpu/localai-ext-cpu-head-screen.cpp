// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.head.screen: every row is kept, so the result is mul_mat(w, x) with the dot product of the
// CPU backend for the type (the input quantised to its vec_dot type, one vec_dot per value). A row the CUDA op screens
// out is minus infinity there and a logit here; both have the same largest value per column up to the rounding of the
// sums, which is what the op promises. The model builder never emits the node for a head on the CPU.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"

#include <vector>

static void localai_ext_cpu_head_screen(const ggml_compute_params * params, ggml_tensor * dst) {
    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION && p.variant == 0);
    const ggml_tensor * w = dst->src[0];
    const ggml_tensor * x = dst->src[1];
    GGML_ASSERT(w->type == GGML_TYPE_Q8_0 && x->type == GGML_TYPE_F32 && dst->type == GGML_TYPE_F32);
    const int64_t K = w->ne[0], V = w->ne[1], T = x->ne[1];

    const ggml_type_traits_cpu * tr = ggml_get_type_traits_cpu(w->type);
    const ggml_type vt = tr->vec_dot_type;
    const size_t    row_q = ggml_row_size(vt, K);
    std::vector<char> xq((size_t) T*row_q);
    for (int64_t t = 0; t < T; t++) {
        const float * xt = (const float *) ((const char *) x->data + t*x->nb[1]);
        if (vt == GGML_TYPE_F32) {
            memcpy(xq.data() + t*row_q, xt, row_q);
        } else {
            ggml_get_type_traits_cpu(vt)->from_float(xt, xq.data() + t*row_q, K);
        }
    }

    // the rows are split over the threads
    const int64_t per = (V + params->nth - 1)/params->nth;
    const int64_t r0  = per*params->ith;
    const int64_t r1  = std::min(V, r0 + per);
    for (int64_t t = 0; t < T; t++) {
        float * out = (float *) ((char *) dst->data + t*dst->nb[1]);
        for (int64_t r = r0; r < r1; r++) {
            float s = 0.0f;
            tr->vec_dot((int) K, &s, 0, (const char *) w->data + r*w->nb[1], 0, xq.data() + t*row_q, 0, 1);
            out[r] = s;
        }
    }
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_HEAD_SCREEN \
    { LOCALAI_EXT_OP_HEAD_SCREEN, localai_ext_cpu_head_screen },
