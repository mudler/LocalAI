// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the switch of the pair of localai.hc.few (localai-ext-hc-few.h). Where the down and inject
// matmuls of the node take few-row MMQ (a step of 3 or 4 tokens and more), the pair runs both in one launch on the
// one q8_1 image of the normalised streams (ggml_cuda_mul_mat_q_few_pair, patch 0341): the blocks past the 256 down
// rows read the 4 inject rows. Each row keeps the arithmetic of its own launch, so the output is bit-identical.
// Included at the end of localai-ext-ops.h.

#pragma once

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_HC_FEW_PAIR: 0 one launch each, 1 the pair on every NVIDIA GPU that runs localai.hc.few, unset
// Automatic: the pair on NVIDIA GPUs with shared memory, 11.0 or newer (localai_ext_hc_few_pair_on in
// localai-ext-hc-few.cu, the rule in device_rules.h). The
// model option localai_ext_hc_few_pair writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int hc_few_pair_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HC_FEW_PAIR");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
