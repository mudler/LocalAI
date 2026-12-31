// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.moe.fp4: plain loops, expert by expert, with F64 sums. It defines what the op means (the test
// cases compare the CUDA kernels with it) and lets a graph that holds the node run on the CPU backend. The model builder
// never emits the node for a layer on the CPU.
//
// The reference quantises the two inputs of the matmuls as the CUDA op does (the scale of the column, then the E4M3
// scale of 16 values with the lowest squared error of 5 candidates, values to E2M1 with round to nearest even; the
// scale of a hidden column is a power of two, found piece by piece, see localai_ext_cpu_quantize_hidden), so the
// two differ by the order of the sums and by a rare other choice between two candidates of nearly the same error. It
// does not round the terms of a token to their quantum (see the CUDA file): that moves a term by less than 2^-22 of a
// bound of the sum. With the flag LOCALAI_EXT_MOE_FP4_EXACT it does not quantise the inputs at all: the value the op
// approximates, for the test that compares the error of the op with the error of the upstream nodes.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"
#include "localai-ext-moe-layout.h"
#include "localai-ext-switches.h"

#include <cmath>
#include <vector>

// float to the E4M3 code of a scale: round to nearest, ties to the even code, saturate at the largest finite value
static uint8_t localai_ext_cpu_e4m3_code(const float x) {
    if (!(x > 0.0f)) {
        return 0;
    }
    int lo = 0, hi = 0x7e;
    if (x >= localai_ext_moe_e4m3((uint8_t) hi)) {
        return (uint8_t) hi;
    }
    // the values grow with the code: the largest code whose value is <= x
    while (hi - lo > 1) {
        const int mid = (lo + hi)/2;
        if (localai_ext_moe_e4m3((uint8_t) mid) <= x) {
            lo = mid;
        } else {
            hi = mid;
        }
    }
    const float d_lo = x - localai_ext_moe_e4m3((uint8_t) lo);
    const float d_hi = localai_ext_moe_e4m3((uint8_t) hi) - x;
    if (d_lo < d_hi) {
        return (uint8_t) lo;
    }
    if (d_hi < d_lo) {
        return (uint8_t) hi;
    }
    return (uint8_t) ((lo & 1) == 0 ? lo : hi);
}

// float to E2M1: round to nearest, ties to the even code, saturate at 6
static int localai_ext_cpu_e2m1_code(const float x) {
    const float ax = fabsf(x);
    int best = 0;
    for (int c = 1; c < 8; c++) {
        const float d_best = fabsf(ax - localai_ext_moe_e2m1(best));
        const float d_c    = fabsf(ax - localai_ext_moe_e2m1(c));
        if (d_c < d_best || (d_c == d_best && (c & 1) == 0)) {
            best = c;
        }
    }
    return best | (x < 0.0f ? 8 : 0);
}

// 16 values of a column with scale col_scale, quantised as ext_moe_quantize_group (CUDA) and back to floats. shift
// (zero or less): the E4M3 scale is then moved by this many binades and the scale of the column by as many the other
// way, as ext_moe_finish_hidden (CUDA) does for a piece of a hidden column.
static void localai_ext_cpu_quantize_group(const float * vals, const float col_scale, float * out, const int shift = 0) {
    const float inv_col_scale = col_scale > 0.0f ? 1.0f/col_scale : 0.0f;
    float amax_sub = 0.0f;
    for (int k = 0; k < 16; k++) {
        amax_sub = fmaxf(amax_sub, fabsf(vals[k]*inv_col_scale));
    }
    static const int test_offsets[5] = { 0, -1, 1, -2, 2 };
    const int first = localai_ext_cpu_e4m3_code(amax_sub/6.0f);
    int   best_code = first;
    float best_err  = 0.0f;
    for (int i = 0; i < 5; i++) {
        const int code = first + test_offsets[i];
        if (i != 0 && (code < 0 || code > 0x7e)) {
            continue;
        }
        const float scale     = localai_ext_moe_e4m3((uint8_t) code); // the value of the scale (the CUDA code keeps half of it)
        const float inv_scale = scale > 0.0f ? 1.0f/scale : 0.0f;
        float err = 0.0f;
        for (int k = 0; k < 16; k++) {
            const float v = vals[k]*inv_col_scale;
            const float e = fabsf(v) - fabsf(localai_ext_moe_e2m1(localai_ext_cpu_e2m1_code(v*inv_scale)))*scale;
            err = fmaf(e, e, err);
        }
        if (i == 0 || err < best_err) {
            best_err  = err;
            best_code = code;
        }
    }
    const float scale     = localai_ext_moe_e4m3((uint8_t) best_code);
    const float inv_scale = scale > 0.0f ? 1.0f/scale : 0.0f;
    float out_scale = scale*col_scale;
    if (shift != 0) {
        out_scale = localai_ext_moe_e4m3(localai_ext_cpu_e4m3_code(ldexpf(scale, shift)))*ldexpf(col_scale, -shift);
    }
    for (int k = 0; k < 16; k++) {
        out[k] = localai_ext_moe_e2m1(localai_ext_cpu_e2m1_code(vals[k]*inv_col_scale*inv_scale))*out_scale;
    }
}

// a hidden column of k values, quantised as the gate kernel does it (emit_hidden_fp4 and ext_moe_finish_hidden, CUDA)
static void localai_ext_cpu_quantize_hidden(const float * x, const int64_t k, float * out) {
    const int64_t piece = LOCALAI_EXT_MOE_HIDDEN_PIECE, pieces = k/piece;
    const int none = -128;
    std::vector<int> ex((size_t) pieces, none);
    int e_col = none;
    for (int64_t i = 0; i < pieces; i++) {
        float amax = 0.0f;
        for (int64_t j = 0; j < piece; j++) {
            amax = fmaxf(amax, fabsf(x[i*piece + j]));
        }
        if (amax > 1e-30f && amax < 1e30f) {
            (void) frexpf(amax/(6.0f*448.0f), &ex[(size_t) i]);
            e_col = ex[(size_t) i] > e_col ? ex[(size_t) i] : e_col;
        }
    }
    for (int64_t i = 0; i < pieces; i++) {
        for (int64_t g = 0; g < piece/16; g++) {
            float * o = out + i*piece + g*16;
            if (ex[(size_t) i] == none) {
                for (int j = 0; j < 16; j++) {
                    o[j] = 0.0f;
                }
            } else {
                localai_ext_cpu_quantize_group(x + i*piece + g*16, ldexpf(1.0f, ex[(size_t) i]), o, ex[(size_t) i] - e_col);
            }
        }
    }
}

// a column of k values (a multiple of 16), quantised and back
static void localai_ext_cpu_quantize_column(const float * x, const int64_t k, float * out) {
    float amax = 0.0f;
    for (int64_t i = 0; i < k; i++) {
        amax = fmaxf(amax, fabsf(x[i]));
    }
    const float col_scale = amax/(6.0f*448.0f);
    for (int64_t g = 0; g < k/16; g++) {
        localai_ext_cpu_quantize_group(x + g*16, col_scale, out + g*16);
    }
}

static float localai_ext_cpu_moe_scale(const ggml_tensor * s, const int e) {
    if (s == nullptr) {
        return 1.0f;
    }
    return ((const float *) s->data)[ggml_nelements(s) == 1 ? 0 : e];
}

static void localai_ext_cpu_moe_fp4(const ggml_compute_params * params, ggml_tensor * dst) {
    if (params->ith != 0) {
        return;
    }
    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION && p.variant == LOCALAI_EXT_MOE_FP4_VARIANT);
    const ggml_tensor * x = dst->src[0], * ids = dst->src[1], * weights = dst->src[2];
    const ggml_tensor * gate = dst->src[3], * up = dst->src[4], * down = dst->src[5];
    const bool has_scales = (p.flags & LOCALAI_EXT_MOE_FP4_SCALES) != 0;
    const bool exact      = (p.flags & LOCALAI_EXT_MOE_FP4_EXACT) != 0;
    const ggml_tensor * s_gate = has_scales ? dst->src[6] : nullptr;
    const ggml_tensor * s_up   = has_scales ? dst->src[7] : nullptr;
    const ggml_tensor * s_down = has_scales ? dst->src[8] : nullptr;

    // MXFP4 with no gate (localai_ext_moe_mxfp4_new): src[3] is src[4], the up weights; the activation is the squared ReLU
    const bool nogate  = (p.flags & LOCALAI_EXT_MOE_FP4_NOGATE) != 0;
    const bool softcap = (p.flags & LOCALAI_EXT_MOE_FP4_SOFTCAP) != 0;
    const ggml_type wtype = nogate ? GGML_TYPE_MXFP4 : GGML_TYPE_NVFP4;
    GGML_ASSERT(gate->type == wtype && up->type == wtype && down->type == wtype && (!nogate || (gate == up && !has_scales)));
    const auto value = [nogate](const uint8_t * row, const int64_t j) {
        return nogate ? localai_ext_moe_mxfp4_value(row, j) : localai_ext_moe_gguf_value(row, j);
    };
    GGML_ASSERT(x->type == GGML_TYPE_F32 && weights->type == GGML_TYPE_F32 && ids->type == GGML_TYPE_I32 && dst->type == GGML_TYPE_F32);
    GGML_ASSERT(ggml_is_contiguous(x) && ggml_is_contiguous(weights));

    const int64_t n_embd = gate->ne[0], n_ff = gate->ne[1];
    const int     n_expert = (int) gate->ne[2];
    const int     top_k = (int) ids->ne[0];
    const int     T     = (int) ids->ne[1];
    GGML_ASSERT(n_embd % 64 == 0 && n_ff % 64 == 0 && down->ne[0] == n_ff && down->ne[1] == n_embd);

    const float * xd = (const float *) x->data;
    const float * wd = (const float *) weights->data;
    float * out = (float *) dst->data;
    std::vector<double> acc((size_t) n_embd*T, 0.0);

    // the input, quantised and back, by token
    std::vector<float> xq((size_t) n_embd*T);
    for (int t = 0; t < T; t++) {
        if (exact) {
            memcpy(&xq[(size_t) t*n_embd], xd + (size_t) t*n_embd, n_embd*sizeof(float));
        } else {
            localai_ext_cpu_quantize_column(xd + (size_t) t*n_embd, n_embd, &xq[(size_t) t*n_embd]);
        }
    }

    const localai_ext_moe_route r = localai_ext_moe_route_ref((const int *) ids->data, (int64_t) (ids->nb[1]/sizeof(int32_t)), T, top_k, n_expert, 128);

    std::vector<float> row_g(n_embd), row_u(n_embd), row_d(n_ff);
    std::vector<float> g, u, h, hq;
    for (int e = 0; e < n_expert; e++) {
        const int n = r.counts[e];
        if (n == 0) {
            continue;
        }
        const int * asg = &r.assignments[r.offsets[e]];
        g.assign((size_t) n*n_ff, 0.0f);
        u.assign((size_t) n*n_ff, 0.0f);
        h.assign((size_t) n*n_ff, 0.0f);
        hq.assign((size_t) n*n_ff, 0.0f);
        const float sg = localai_ext_cpu_moe_scale(s_gate, e);
        const float su = localai_ext_cpu_moe_scale(s_up, e);
        const float sd = localai_ext_cpu_moe_scale(s_down, e);

        for (int64_t i = 0; i < n_ff; i++) {
            const uint8_t * src_g = (const uint8_t *) gate->data + e*gate->nb[2] + i*gate->nb[1];
            const uint8_t * src_u = (const uint8_t *) up->data   + e*up->nb[2]   + i*up->nb[1];
            for (int64_t j = 0; j < n_embd; j++) {
                row_g[j] = value(src_g, j);
                row_u[j] = value(src_u, j);
            }
            for (int c = 0; c < n; c++) {
                const float * a = &xq[(size_t) (asg[c]/top_k)*n_embd];
                double sum_g = 0.0, sum_u = 0.0;
                for (int64_t j = 0; j < n_embd; j++) {
                    sum_g += (double) row_g[j]*(double) a[j];
                    sum_u += (double) row_u[j]*(double) a[j];
                }
                g[(size_t) c*n_ff + i] = (float) sum_g*sg;
                u[(size_t) c*n_ff + i] = (float) sum_u*su;
            }
        }
        for (int c = 0; c < n; c++) {
            for (int64_t i = 0; i < n_ff; i++) {
                const float gv = g[(size_t) c*n_ff + i];
                const float uv = u[(size_t) c*n_ff + i];
                if (nogate) {
                    // the expressions of the upstream nodes: scale, tanh, scale, relu, sqr (localai.moe.down has the same)
                    const float r = fmaxf(softcap ? tanhf(uv*p.eps)*p.scale : uv, 0.0f);
                    h[(size_t) c*n_ff + i] = r*r;
                } else {
                    h[(size_t) c*n_ff + i] = gv/(1.0f + expf(-gv))*uv;
                }
            }
            if (exact) {
                memcpy(&hq[(size_t) c*n_ff], &h[(size_t) c*n_ff], n_ff*sizeof(float));
            } else {
                if (localai_ext::moe_fp4_fuse() != 0) {
                    localai_ext_cpu_quantize_hidden(&h[(size_t) c*n_ff], n_ff, &hq[(size_t) c*n_ff]);
                } else {
                    localai_ext_cpu_quantize_column(&h[(size_t) c*n_ff], n_ff, &hq[(size_t) c*n_ff]);
                }
            }
        }
        for (int64_t i = 0; i < n_embd; i++) {
            const uint8_t * src_d = (const uint8_t *) down->data + e*down->nb[2] + i*down->nb[1];
            for (int64_t j = 0; j < n_ff; j++) {
                row_d[j] = value(src_d, j);
            }
            for (int c = 0; c < n; c++) {
                const float * a = &hq[(size_t) c*n_ff];
                double sum = 0.0;
                for (int64_t j = 0; j < n_ff; j++) {
                    sum += (double) row_d[j]*(double) a[j];
                }
                acc[(size_t) (asg[c]/top_k)*n_embd + i] += sum*(double) sd*(double) wd[asg[c]];
            }
        }
    }
    for (size_t i = 0; i < acc.size(); i++) {
        out[i] = (float) acc[i];
    }
}

// the entry of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_MOE \
    { LOCALAI_EXT_OP_MOE_FP4, localai_ext_cpu_moe_fp4 },
