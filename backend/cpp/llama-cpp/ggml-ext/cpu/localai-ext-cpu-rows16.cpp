// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU references of the ops that write and read 16-bit rows: localai.hc.post, localai.sm.read and localai.sm.write.
// Plain loops in F32. A row tensor is F32 or half precision; a value is converted as it is read, and a value written to
// 16-bit rows saturates at the largest half and is rounded to nearest. They define what the ops mean (the test cases
// compare the CUDA kernels with them). The model builder never emits the nodes for a layer on the CPU.
//
// This file is not compiled on its own (see localai-ext-cpu-hc.cpp, which comes first and defines localai_ext_cpu_row).

static inline void localai_ext_cpu_row_put(ggml_tensor * t, const int64_t i, const float v) {
    if (t->type == LOCALAI_EXT_ROW16_TYPE) {
        const float s = std::min(std::max(v, -LOCALAI_EXT_ROW16_MAX), LOCALAI_EXT_ROW16_MAX);
        ((ggml_fp16_t *) t->data)[i] = ggml_fp32_to_fp16(s);
    } else {
        ((float *) t->data)[i] = v;
    }
}

static void localai_ext_cpu_hc_post(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * x   = dst->src[0];
    const ggml_tensor * res = dst->src[1];
    const ggml_tensor * inj = dst->src[2];

    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION);
    GGML_ASSERT(x->type == GGML_TYPE_F32 && inj->type == GGML_TYPE_F32);
    GGML_ASSERT(ggml_is_contiguous(x) && ggml_is_contiguous(res) && ggml_is_contiguous(inj) && ggml_is_contiguous(dst));

    const int64_t n_embd = res->ne[0];
    const int64_t hc     = res->ne[1];
    const int64_t T      = res->ne[2];

    const int64_t t0 = T*params->ith/params->nth;
    const int64_t t1 = T*(params->ith + 1)/params->nth;

    for (int64_t t = t0; t < t1; t++) {
        const float * xs = (const float *) x->data + t*n_embd;
        for (int64_t h = 0; h < hc; h++) {
            const float g = p.scale*(1.0f/(1.0f + expf(-((const float *) inj->data)[t*hc + h])));
            const int64_t row = (t*hc + h)*n_embd;
            for (int64_t i = 0; i < n_embd; i++) {
                localai_ext_cpu_row_put(dst, row + i, xs[i]*g + localai_ext_cpu_row(res, row + i));
            }
        }
    }
}

static void localai_ext_cpu_sm_read(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * w = dst->src[0];
    const ggml_tensor * x = dst->src[1];
    GGML_ASSERT(w->type == GGML_TYPE_F32 && dst->type == GGML_TYPE_F32 && ggml_is_contiguous(x) && ggml_is_contiguous(dst));

    const int64_t ns = x->ne[0];
    const int64_t n  = x->ne[1];
    const float * ws = (const float *) w->data;

    const int64_t i0 = n*params->ith/params->nth;
    const int64_t i1 = n*(params->ith + 1)/params->nth;
    for (int64_t i = i0; i < i1; i++) {
        float sum = 0.0f;
        for (int64_t s = 0; s < ns; s++) {
            sum += ws[s]*localai_ext_cpu_row(x, i*ns + s);
        }
        ((float *) dst->data)[i] = sum;
    }
}

static void localai_ext_cpu_sm_write(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * mix = dst->src[0];
    const ggml_tensor * w   = dst->src[1];
    const ggml_tensor * x   = dst->src[2];
    const ggml_tensor * u   = dst->src[3];
    GGML_ASSERT(mix->type == GGML_TYPE_F32 && w->type == GGML_TYPE_F32 && u->type == GGML_TYPE_F32);
    GGML_ASSERT(ggml_is_contiguous(x) && ggml_is_contiguous(u) && ggml_is_contiguous(dst));

    const int64_t ns = x->ne[0];
    const int64_t n  = x->ne[1];
    GGML_ASSERT(ns <= LOCALAI_EXT_SM_MAX_STREAMS);
    const float * m  = (const float *) mix->data;
    const float * ws = (const float *) w->data;
    const float * us = (const float *) u->data;

    const int64_t i0 = n*params->ith/params->nth;
    const int64_t i1 = n*(params->ith + 1)/params->nth;
    for (int64_t i = i0; i < i1; i++) {
        float xs[LOCALAI_EXT_SM_MAX_STREAMS];
        for (int64_t s = 0; s < ns; s++) {
            xs[s] = localai_ext_cpu_row(x, i*ns + s);
        }
        for (int64_t d = 0; d < ns; d++) {
            float sum = 0.0f;
            for (int64_t s = 0; s < ns; s++) {
                sum += m[s + ns*d]*xs[s];
            }
            sum += ws[d]*us[i];
            localai_ext_cpu_row_put(dst, i*ns + d, sum);
        }
    }
}

// the entries of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_ROWS16 \
    { LOCALAI_EXT_OP_HC_POST,  localai_ext_cpu_hc_post  }, \
    { LOCALAI_EXT_OP_SM_READ,  localai_ext_cpu_sm_read  }, \
    { LOCALAI_EXT_OP_SM_WRITE, localai_ext_cpu_sm_write },
