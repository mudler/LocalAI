// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the switch of the end of the mask of localai.qsa.mask (localai-ext-qsa.h, flag
// LOCALAI_EXT_QSA_TRIM). Past the last tile of 256 entries that a row of the group sees, the mask is -inf without a read
// of the list bytes, and flash attention over the row lists copies its KV_max from the pick buffer where it scanned the
// mask (hook H15 in ggml-cuda/fattn-common.cuh). The mask has the same values and the attention reads the same tiles,
// so the output is bit-identical. Included at the end of localai-ext-ops.h.

#pragma once

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_QSA_KV_MAX: 0 the whole mask and the scan, 1 on every NVIDIA GPU that runs localai.qsa.pick, unset
// Automatic: the rule auto_ext_qsa_kv_max of device_rules.h. The model option localai_ext_qsa_kv_max writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int qsa_kv_max_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_QSA_KV_MAX");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
