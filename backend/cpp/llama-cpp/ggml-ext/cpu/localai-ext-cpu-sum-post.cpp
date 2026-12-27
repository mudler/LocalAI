// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU references of localai.moe.sum and localai.ffn.post (localai-ext-ffn-post.h): plain loops in F32, in the order of
// the upstream nodes they stand for. The test cases compare the CUDA kernels with them; the model builder never emits
// the nodes for a layer on the CPU.
//
// This file is not compiled on its own. Its name sorts after localai-ext-cpu-rows16.cpp, whose row helpers
// (localai_ext_cpu_row, localai_ext_cpu_row_put) it uses, and before localai-ext-cpu-table.cpp.

static void localai_ext_cpu_moe_sum(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * experts = dst->src[0];
    const ggml_tensor * weights = dst->src[1];
    const ggml_tensor * scale   = dst->src[2];
    GGML_ASSERT(experts->type == GGML_TYPE_F32 && weights->type == GGML_TYPE_F32 && dst->type == GGML_TYPE_F32);
    GGML_ASSERT(ggml_is_contiguous(experts) && ggml_is_contiguous(weights) && ggml_is_contiguous(dst));

    const int64_t n_embd = experts->ne[0];
    const int64_t k      = experts->ne[1];
    const int64_t T      = experts->ne[2];
    const float * xs = (const float *) experts->data;
    const float * ws = (const float *) weights->data;
    const float * ss = scale ? (const float *) scale->data : nullptr;

    const int64_t t0 = T*params->ith/params->nth;
    const int64_t t1 = T*(params->ith + 1)/params->nth;
    for (int64_t t = t0; t < t1; t++) {
        for (int64_t i = 0; i < n_embd; i++) {
            float sum = 0.0f;
            for (int64_t e = 0; e < k; e++) {
                const int64_t row = t*k + e;
                const float v = (xs[row*n_embd + i]*(ss ? ss[row] : 1.0f))*ws[row];
                sum = e == 0 ? v : sum + v;
            }
            ((float *) dst->data)[t*n_embd + i] = sum;
        }
    }
}

static void localai_ext_cpu_ffn_post(const ggml_compute_params * params, ggml_tensor * dst) {
    const localai_ext_params p = localai_ext_get_params(dst);
    GGML_ASSERT(p.version == LOCALAI_EXT_PARAMS_VERSION);
    const bool reduce = (p.flags & LOCALAI_EXT_FFN_POST_REDUCE) != 0;
    const ggml_tensor * base  = dst->src[0];
    const ggml_tensor * res   = dst->src[1];
    const ggml_tensor * inj   = dst->src[2];
    const ggml_tensor * shexp = dst->src[3];
    const ggml_tensor * g     = dst->src[4];
    const ggml_tensor * ws_t  = reduce ? dst->src[5] : nullptr;
    const ggml_tensor * ss_t  = reduce && (p.flags & LOCALAI_EXT_FFN_POST_ESCALE) ? dst->src[6] : nullptr; // a linked node has the next norm weight after the sources
    GGML_ASSERT(ggml_is_contiguous(base) && ggml_is_contiguous(res) && ggml_is_contiguous(inj) && ggml_is_contiguous(shexp) &&
        ggml_is_contiguous(g) && ggml_is_contiguous(dst));

    const int64_t n_embd = res->ne[0];
    const int64_t hc     = res->ne[1];
    const int64_t T      = res->ne[2];
    const int64_t k      = reduce ? base->ne[1] : 1;
    const float * xs = (const float *) base->data;
    const float * bs = (const float *) shexp->data;
    const float * gs = (const float *) g->data;
    const float * is = (const float *) inj->data;
    const float * ws = ws_t ? (const float *) ws_t->data : nullptr;
    const float * ss = ss_t ? (const float *) ss_t->data : nullptr;

    const int64_t t0 = T*params->ith/params->nth;
    const int64_t t1 = T*(params->ith + 1)/params->nth;
    std::vector<float> block(n_embd);
    for (int64_t t = t0; t < t1; t++) {
        const float sg = 1.0f/(1.0f + expf(-gs[t]));
        for (int64_t i = 0; i < n_embd; i++) {
            float m = 0.0f;
            if (reduce) {
                for (int64_t e = 0; e < k; e++) {
                    const int64_t row = t*k + e;
                    const float v = (xs[row*n_embd + i]*(ss ? ss[row] : 1.0f))*ws[row];
                    m = e == 0 ? v : m + v;
                }
            } else {
                m = xs[t*n_embd + i];
            }
            block[i] = m + bs[t*n_embd + i]*sg;
        }
        for (int64_t h = 0; h < hc; h++) {
            const float pw = p.scale*(1.0f/(1.0f + expf(-is[t*hc + h])));
            const int64_t row = (t*hc + h)*n_embd;
            for (int64_t i = 0; i < n_embd; i++) {
                localai_ext_cpu_row_put(dst, row + i, block[i]*pw + localai_ext_cpu_row(res, row + i));
            }
        }
    }
}

// the entries of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_SUM_POST \
    { LOCALAI_EXT_OP_MOE_SUM,  localai_ext_cpu_moe_sum  }, \
    { LOCALAI_EXT_OP_FFN_POST, localai_ext_cpu_ffn_post },
