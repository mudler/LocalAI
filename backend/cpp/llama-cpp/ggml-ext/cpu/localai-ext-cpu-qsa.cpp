// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// CPU reference of localai.qsa.pick and localai.qsa.mask (localai-ext-qsa.h): per row the n_top-th largest ordered key
// by a sort, the keys above it and the first ties at it in column order, then the lists of the grouped
// ggml_internal_top_k_rows. It defines what the ops mean (the test cases compare the CUDA kernels with it); the model
// builder never emits them for a layer on the CPU.
//
// This file is not compiled on its own: prepare.sh puts the files of cpu/ together as localai-ext-cpu.inc, which
// ggml-cpu/ops.cpp includes in front of its table of internal ops.

#include "localai-ext-ops.h"

#include <algorithm>
#include <cmath>
#include <functional>
#include <vector>

// the order of top_k_float_to_ordered in ggml-cuda/top-k.cu
static uint32_t localai_ext_cpu_qsa_key(const float v) {
    uint32_t bits;
    memcpy(&bits, &v, sizeof(bits));
    const uint32_t mask = (uint32_t) (-(int32_t) (bits >> 31)) | 0x80000000U;
    return bits ^ mask;
}

static void localai_ext_cpu_qsa_pick(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * score  = dst->src[0];
    const ggml_tensor * blocks = dst->src[1];
    const ggml_tensor * extra  = dst->src[2];
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(dst);

    const int64_t n_pool  = score->ne[0];
    const int64_t T       = score->ne[1];
    const int64_t n_blk   = blocks->ne[0];
    const int64_t n_extra = extra->ne[0];
    const int64_t n_group = p.n_group;
    const int64_t n_res   = p.n_res;
    const int64_t n_grp   = localai_ext_qsa_n_grp(T, n_group);

    int32_t * out    = (int32_t *) dst->data;
    uint8_t * bytes  = (uint8_t *) (out + localai_ext_qsa_bytes_offset(n_res, n_grp));
    int32_t * kv_max = out + localai_ext_qsa_kv_max_offset(n_res, n_grp);

    auto cell = [&](int32_t c) { return c >= 0 && c < p.n_kv ? c : -1; };

    std::vector<uint8_t>  rows_of(n_pool);
    std::vector<uint32_t> keys(n_pool), sorted(n_pool);

    for (int64_t g = params->ith; g < n_grp; g += params->nth) {
        std::fill(rows_of.begin(), rows_of.end(), 0);
        for (int64_t j = 0; j < n_group && g*n_group + j < T; ++j) {
            const int64_t i1 = g*n_group + j;
            for (int64_t c = 0; c < n_pool; ++c) {
                const float v = *(const float *) ((const char *) score->data + c*score->nb[0] + i1*score->nb[1]);
                keys[c] = localai_ext_cpu_qsa_key(v);
            }
            const int64_t k = std::min<int64_t>(p.n_top, n_pool);
            sorted = keys;
            std::nth_element(sorted.begin(), sorted.begin() + (k - 1), sorted.end(), std::greater<uint32_t>());
            const uint32_t thr = sorted[k - 1];
            int64_t above = 0;
            for (int64_t c = 0; c < n_pool; ++c) {
                above += keys[c] > thr;
            }
            int64_t ties = k - above;
            for (int64_t c = 0; c < n_pool; ++c) {
                bool pick = keys[c] > thr;
                if (!pick && keys[c] == thr && ties > 0) {
                    pick = true;
                    ties--;
                }
                // a pick is kept when its score is > -inf (not -inf, not NaN)
                if (pick && keys[c] > 0x007fffffU && keys[c] <= 0xff800000U) {
                    rows_of[c] |= (uint8_t) (1u << j);
                }
            }
        }

        int32_t * list = out   + g*n_res;
        uint8_t * byte = bytes + g*n_res;
        int64_t e = 0;
        int64_t last[LOCALAI_EXT_QSA_MAX_GROUP];
        std::fill(last, last + LOCALAI_EXT_QSA_MAX_GROUP, -1);
        for (int64_t q = 0; q < n_pool; ++q) {
            if (rows_of[q] == 0) {
                continue;
            }
            for (int64_t i = 0; i < n_blk; ++i, ++e) {
                const int32_t c = cell(*(const int32_t *) ((const char *) blocks->data + i*blocks->nb[0] + q*blocks->nb[1]));
                list[e] = c;
                byte[e] = c >= 0 ? rows_of[q] : 0;
                for (int64_t j = 0; j < LOCALAI_EXT_QSA_MAX_GROUP; ++j) {
                    last[j] = byte[e] >> j & 1 ? e : last[j];
                }
            }
        }
        for (int64_t j = 0; j < n_group; ++j) {
            const int64_t i1 = g*n_group + j;
            for (int64_t i = 0; i < n_extra; ++i, ++e) {
                const int32_t c = i1 < T ? cell(*(const int32_t *) ((const char *) extra->data + i*extra->nb[0] + i1*extra->nb[1])) : -1;
                list[e] = c;
                byte[e] = c >= 0 ? (uint8_t) (1u << j) : 0;
                last[j] = c >= 0 ? e : last[j];
            }
        }
        for (; e < n_res; ++e) {
            list[e] = -1;
            byte[e] = 0;
        }
        for (int64_t j = 0; j < LOCALAI_EXT_QSA_MAX_GROUP; ++j) {
            kv_max[g*LOCALAI_EXT_QSA_MAX_GROUP + j] = last[j] >= 0 ? (int32_t) ((last[j]/LOCALAI_EXT_QSA_KV_TILE + 1)*LOCALAI_EXT_QSA_KV_TILE) : 0;
        }
    }
}

static void localai_ext_cpu_qsa_mask(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * pick = dst->src[0];
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(dst);
    const int64_t n_grp = localai_ext_qsa_n_grp(pick->src[0]->ne[1], p.n_group);
    const uint8_t * bytes = (const uint8_t *) ((const int32_t *) pick->data + localai_ext_qsa_bytes_offset(p.n_res, n_grp));
    const ggml_fp16_t zero = ggml_fp32_to_fp16(0.0f);
    const ggml_fp16_t ninf = ggml_fp32_to_fp16(-INFINITY);

    for (int64_t g = params->ith; g < n_grp; g += params->nth) {
        for (int64_t j = 0; j < p.n_group; ++j) {
            ggml_fp16_t * row = (ggml_fp16_t *) ((char *) dst->data + (g*p.n_group + j)*dst->nb[1]);
            for (int64_t e = 0; e < p.n_res; ++e) {
                row[e] = (bytes[g*p.n_res + e] >> j) & 1 ? zero : ninf;
            }
        }
    }
}

// localai.qsa.score: the expressions of the tile kernel of ggml_lightning_indexer, in their order
static void localai_ext_cpu_qsa_score(const ggml_compute_params * params, ggml_tensor * dst) {
    const ggml_tensor * q = dst->src[0];
    const ggml_tensor * k = dst->src[1];
    const ggml_tensor * w = dst->src[2];
    const ggml_tensor * m = dst->src[3];
    const int64_t D = q->ne[0], H = q->ne[1], T = q->ne[2], n_pool = k->ne[2];

    std::vector<float> kr(D);
    for (int64_t p = params->ith; p < n_pool; p += params->nth) {
        const char * krow = (const char *) k->data + p*k->nb[2];
        for (int64_t c = 0; c < D; ++c) {
            const float v = k->type == GGML_TYPE_F16 ? ggml_fp16_to_fp32(((const ggml_fp16_t *) krow)[c]) : ((const float *) krow)[c];
            kr[c] = ggml_fp16_to_fp32(ggml_fp32_to_fp16(v)); // the keys are rounded to half
        }
        for (int64_t t = 0; t < T; ++t) {
            const float mv = ggml_fp16_to_fp32(*(const ggml_fp16_t *) ((const char *) m->data + t*m->nb[1] + p*m->nb[0]));
            float * out = (float *) ((char *) dst->data + t*dst->nb[1] + p*dst->nb[0]);
            if (mv == -INFINITY) {
                *out = -INFINITY;
                continue;
            }
            float score = 0.0f;
            for (int64_t h = 0; h < H; ++h) {
                const float * qr = (const float *) ((const char *) q->data + h*q->nb[1] + t*q->nb[2]);
                float a = 0.0f;
                for (int64_t c = 0; c < D; ++c) {
                    a = std::fma(kr[c], qr[c], a);
                }
                const float wv = *(const float *) ((const char *) w->data + t*w->nb[1] + h*w->nb[0]);
                score = std::fma(std::max(a, 0.0f), wv, score);
            }
            *out = score + mv;
        }
    }
}

// the entries of this file in the table of internal ops of the CPU backend (localai-ext-cpu-table.cpp)
#define LOCALAI_EXT_CPU_OP_ENTRIES_QSA \
    { LOCALAI_EXT_OP_QSA_PICK, localai_ext_cpu_qsa_pick }, \
    { LOCALAI_EXT_OP_QSA_MASK, localai_ext_cpu_qsa_mask }, \
    { LOCALAI_EXT_OP_QSA_SCORE, localai_ext_cpu_qsa_score },
