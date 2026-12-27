// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the block selection of the sparse attention of Qwen4 (QSA, qwen4exp build_qsa_mask) for a
// prompt batch, as two nodes. Included at the end of localai-ext-ops.h. Public ggml.h API only.
//
// The upstream graph of a prompt batch (the grouped path, a list of cells per group of n_group tokens) is
//
//   top_k = ggml_top_k(score, n_top)                                        [n_top, T]   (radix select on CUDA)
//   rows  = ggml_internal_top_k_rows(top_k, score, blocks, extra) as I32   [n_res, n_grp]          the cell lists
//   sel   = ggml_internal_top_k_rows(top_k, score, blocks, extra) as F16   [n_res, n_grp*n_group]  the mask of each row
//
// localai.qsa.pick takes score, blocks and extra and writes, in one I32 buffer,
//
//   list   [n_res, n_grp]      the cell lists, the values of `rows` above (sel_rows is a view of it)
//   bytes  [n_res, n_grp] u8   for each list entry the rows of its group that see it (bit j: row j), 0 for -1 entries
//   kv_max [n_group, n_grp]    for each row, one past the last entry it sees, rounded up to 256 (the FA KV tile), 0
//                              when it sees none
//
// and localai.qsa.mask expands the bytes to the F16 mask `sel`. The selection is the one of the upstream radix select:
// every score whose ordered key is above the n_top-th largest one, then the ties at it in column order, lowest column
// first. The lists and the mask list the picks in ascending pick order, as the upstream kernels do, so they do not depend
// on the order of the top-k output (which upstream leaves unspecified).
//
// Exactness class: EXACT. The two nodes give the bits of the three upstream nodes (test LOCALAI_QSA_PICK_EXACT). Behind
// LLAMA_LOCALAI_EXT_QSA_PICK.

#pragma once

#include "ggml.h"

#include <cstdlib>
#include <cstring>

#define LOCALAI_EXT_OP_QSA_PICK "localai.qsa.pick"
#define LOCALAI_EXT_OP_QSA_MASK "localai.qsa.mask"

// the most rows of a group (the bytes of the list hold one bit per row)
#define LOCALAI_EXT_QSA_MAX_GROUP 8
// the KV tile of the flash attention kernels (FATTN_KQ_STRIDE), the unit of kv_max
#define LOCALAI_EXT_QSA_KV_TILE   256

// the parameters, in the 8 slots after GGML_INTERNAL_OP_PARAMS (not localai_ext_params: these ops have their own)
struct localai_ext_qsa_params {
    int32_t version; // 1
    int32_t n_kv;    // cells of the cache: a cell outside [0, n_kv) is -1 in the list
    int32_t n_group; // rows per list, 2 to LOCALAI_EXT_QSA_MAX_GROUP
    int32_t n_top;   // picks per row (the k of ggml_top_k)
    int32_t n_res;   // entries per list
    int32_t flags;   // LOCALAI_EXT_QSA_FORCE
    int32_t spare[2];
};
static_assert(sizeof(localai_ext_qsa_params) == 8*sizeof(int32_t), "localai_ext_qsa_params must fill the 8 slots of an internal op");

#define LOCALAI_EXT_QSA_FORCE 1 // the switch is 1: every NVIDIA GPU, not only the measured ones
// localai.qsa.mask only (LLAMA_LOCALAI_EXT_QSA_KV_MAX): past the kv_max of its group the mask is -inf without reading
// the list bytes, and flash attention takes kv_max from the pick buffer in place of scanning the mask (hook H15 in
// ggml-cuda/fattn-common.cuh)
#define LOCALAI_EXT_QSA_TRIM  2

namespace localai_ext {
// LLAMA_LOCALAI_EXT_QSA_PICK: 0 the upstream nodes, 1 the nodes on every NVIDIA GPU, unset Automatic: the rule
// auto_ext_qsa_pick of device_rules.h. The model option localai_ext_qsa_pick writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int qsa_pick_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_QSA_PICK");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext

static inline localai_ext_qsa_params localai_ext_qsa_get_params(const ggml_tensor * op) {
    localai_ext_qsa_params p;
    memcpy(&p, op->op_params + GGML_INTERNAL_OP_PARAMS, sizeof(p));
    return p;
}

// the layout of the I32 buffer of localai.qsa.pick, in int32 words
static inline int64_t localai_ext_qsa_n_grp(int64_t n_tokens, int64_t n_group) {
    return (n_tokens + n_group - 1)/n_group;
}
static inline int64_t localai_ext_qsa_bytes_offset(int64_t n_res, int64_t n_grp) {
    return n_res*n_grp;
}
static inline int64_t localai_ext_qsa_kv_max_offset(int64_t n_res, int64_t n_grp) {
    return n_res*n_grp + (n_res*n_grp + 3)/4;
}
static inline int64_t localai_ext_qsa_size(int64_t n_res, int64_t n_grp) {
    return localai_ext_qsa_kv_max_offset(n_res, n_grp) + n_grp*LOCALAI_EXT_QSA_MAX_GROUP;
}

// localai.qsa.pick: score F32 [n_pool, T], blocks I32 [n_blk, n_pool] (the cells of each block, n_kv for a padded
// one), extra I32 [n_extra, T] (the own cells of each row). Returns the I32 buffer described above.
static inline ggml_tensor * localai_ext_qsa_pick_new(ggml_context * ctx, ggml_tensor * score, ggml_tensor * blocks,
        ggml_tensor * extra, int64_t n_top, int64_t n_kv, int64_t n_res, int64_t n_group, int flags) {
    const int64_t n_grp = localai_ext_qsa_n_grp(score->ne[1], n_group);

    ggml_tensor * args[3] = { score, blocks, extra };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_I32, localai_ext_qsa_size(n_res, n_grp), 1, 1, 1, args, 3,
            nullptr, GGML_N_TASKS_MAX, const_cast<char *>(LOCALAI_EXT_OP_QSA_PICK));

    localai_ext_qsa_params p = {};
    p.version = 1;
    p.n_kv    = (int32_t) n_kv;
    p.n_group = (int32_t) n_group;
    p.n_top   = (int32_t) n_top;
    p.n_res   = (int32_t) n_res;
    p.flags   = flags;
    memcpy(out->op_params + GGML_INTERNAL_OP_PARAMS, &p, sizeof(p));
    return out;
}

// the cell lists of a localai.qsa.pick buffer: [n_res, n_grp], contiguous (what flash attention takes as kv_rows)
static inline ggml_tensor * localai_ext_qsa_pick_rows(ggml_context * ctx, ggml_tensor * pick) {
    const localai_ext_qsa_params p = localai_ext_qsa_get_params(pick);
    const int64_t n_grp = localai_ext_qsa_n_grp(pick->src[0]->ne[1], p.n_group);
    return ggml_view_2d(ctx, pick, p.n_res, n_grp, (size_t) p.n_res*sizeof(int32_t), 0);
}

// localai.qsa.mask: the F16 mask [n_res, n_grp*n_group] of the rows over their group's list, from the bytes of `pick`
static inline ggml_tensor * localai_ext_qsa_mask_new(ggml_context * ctx, ggml_tensor * pick, bool trim = false) {
    localai_ext_qsa_params p = localai_ext_qsa_get_params(pick);
    p.flags = trim ? (p.flags | LOCALAI_EXT_QSA_TRIM) : (p.flags & ~LOCALAI_EXT_QSA_TRIM);
    const int64_t n_grp = localai_ext_qsa_n_grp(pick->src[0]->ne[1], p.n_group);

    ggml_tensor * args[1] = { pick };
    ggml_tensor * out = ggml_custom_4d(ctx, GGML_TYPE_F16, p.n_res, n_grp*p.n_group, 1, 1, args, 1,
            nullptr, GGML_N_TASKS_MAX, const_cast<char *>(LOCALAI_EXT_OP_QSA_MASK));
    memcpy(out->op_params + GGML_INTERNAL_OP_PARAMS, &p, sizeof(p));
    return out;
}
