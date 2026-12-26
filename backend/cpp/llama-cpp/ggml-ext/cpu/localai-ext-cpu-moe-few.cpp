// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.moe.few: plain loops with F64 sums. It defines what the op means (the test cases compare
// the CUDA kernels with it) and lets a graph that holds the node run on the CPU backend. The model builder never emits
// the node for a layer on the CPU.
//
// Both matmuls read their input as Q8_1, as the CUDA op and the upstream mat-vec do: per block of 32 values the scale
// d = amax/127 (stored as half precision), the values round(x/d). The CUDA op adds the same products in another order
// (F32 sums), so the two differ by the rounding of the sums, and in rare cases a hidden value next to a rounding edge of
// Q8_1 takes the other quantum.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"
#include "localai-ext-moe-layout.h"

#include <algorithm>
#include <cmath>
#include <vector>

// the values of a row as Q8_1 and back
static void localai_ext_cpu_moe_few_q8_1(const float * x, const int64_t n, float * out) {
    for (int64_t b = 0; b < n; b += 32) {
        float amax = 0.0f;
        for (int64_t i = b; i < b + 32; i++) {
            amax = std::fmax(amax, std::fabs(x[i]));
        }
        const float d  = amax / 127.0f;
        const float dh = ggml_fp16_to_fp32(ggml_fp32_to_fp16(d));
        for (int64_t i = b; i < b + 32; i++) {
            const float q = amax == 0.0f ? 0.0f : std::round(x[i] / d);
            out[i] = q * dh;
        }
    }
}

static void localai_ext_cpu_moe_few(const ggml_compute_params * params, ggml_tensor * dst) {
    if (params->ith != 0) {
        return;
    }
    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION && p.variant == 0 && p.n_lo == LOCALAI_EXT_MOE_FEW_ACT_SWIGLU);
    const ggml_tensor * x = dst->src[0], * ids = dst->src[1], * weights = dst->src[2];
    const ggml_tensor * gate = dst->src[3], * up = dst->src[4], * down = dst->src[5];
    const bool has_scales = (p.flags & LOCALAI_EXT_MOE_FEW_SCALES) != 0;
    const float * s_gate = has_scales ? (const float *) dst->src[6]->data : nullptr;
    const float * s_up   = has_scales ? (const float *) dst->src[7]->data : nullptr;
    const float * s_down = has_scales ? (const float *) dst->src[8]->data : nullptr;

    GGML_ASSERT(gate->type == GGML_TYPE_NVFP4 && up->type == GGML_TYPE_NVFP4 && down->type == GGML_TYPE_NVFP4);
    GGML_ASSERT(x->type == GGML_TYPE_F32 && weights->type == GGML_TYPE_F32 && ids->type == GGML_TYPE_I32 && dst->type == GGML_TYPE_F32);
    GGML_ASSERT(ggml_is_contiguous(x) && ggml_is_contiguous(weights));

    const int64_t n_embd = gate->ne[0], n_ff = gate->ne[1];
    const int     k = (int) ids->ne[0];
    const int     T = (int) ids->ne[1];
    const int64_t ids_stride = ids->nb[1] / sizeof(int32_t);
    GGML_ASSERT(n_embd % 64 == 0 && n_ff % 64 == 0 && down->ne[0] == n_ff && down->ne[1] == n_embd);

    const float * xd = (const float *) x->data;
    const float * wt = (const float *) weights->data;
    float * out = (float *) dst->data;

    std::vector<float> xq(n_embd), h(n_ff), hq(n_ff), row(std::max(n_embd, n_ff));
    for (int t = 0; t < T; t++) {
        localai_ext_cpu_moe_few_q8_1(xd + (size_t) t*n_embd, n_embd, xq.data());
        std::vector<double> acc(n_embd, 0.0);
        for (int j = 0; j < k; j++) {
            const int e = ((const int32_t *) ids->data)[t*ids_stride + j];
            if (e < 0) {
                continue;
            }
            for (int64_t i = 0; i < n_ff; i++) {
                const uint8_t * src_g = (const uint8_t *) gate->data + e*gate->nb[2] + i*gate->nb[1];
                const uint8_t * src_u = (const uint8_t *) up->data   + e*up->nb[2]   + i*up->nb[1];
                double sg = 0.0, su = 0.0;
                for (int64_t c = 0; c < n_embd; c++) {
                    sg += (double) localai_ext_moe_gguf_value(src_g, c)*(double) xq[c];
                    su += (double) localai_ext_moe_gguf_value(src_u, c)*(double) xq[c];
                }
                const float gv = (float) sg*(s_gate ? s_gate[e] : 1.0f);
                const float uv = (float) su*(s_up ? s_up[e] : 1.0f);
                h[i] = uv*(gv/(1.0f + expf(-gv)));
            }
            localai_ext_cpu_moe_few_q8_1(h.data(), n_ff, hq.data());
            const float sd = s_down ? s_down[e] : 1.0f;
            for (int64_t i = 0; i < n_embd; i++) {
                const uint8_t * src_d = (const uint8_t *) down->data + e*down->nb[2] + i*down->nb[1];
                double sum = 0.0;
                for (int64_t c = 0; c < n_ff; c++) {
                    sum += (double) localai_ext_moe_gguf_value(src_d, c)*(double) hq[c];
                }
                acc[i] += (double) ((float) sum*sd)*(double) wt[(size_t) t*k + j];
            }
        }
        for (int64_t i = 0; i < n_embd; i++) {
            out[(size_t) t*n_embd + i] = (float) acc[i];
        }
    }
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_MOE_FEW \
    { LOCALAI_EXT_OP_MOE_FEW, localai_ext_cpu_moe_few },
