// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: one q8_1 image of an activation for all the matmuls of a short step that read it
// (cuda/localai-ext-q8-few.cu). A decoding or verification step of Qwen4 reads the input of a block in several
// projections (a gated delta net layer in three, an attention layer in five, the shared expert in two), and every one of
// them quantises the same F32 rows again before its mat-vec (MMVQ) or its few-row MMQ. With the switch on, the first of
// them quantises into a buffer of the context and the next ones that read the same tensor take that image. The image
// is written by the quantiser the matmul itself runs, with the same arguments, so the output keeps its bits.
// Included at the end of localai-ext-ops.h.

#pragma once

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_Q8_FEW: 0 every matmul quantises its own input (upstream), 1 on for every NVIDIA GPU, unset
// Automatic: on for the devices of localai_dev::auto_ext_q8_few (device_rules.h). The model option localai_ext_q8_few
// writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int q8_few_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_Q8_FEW");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
