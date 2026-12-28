// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: half a warp per row in the MUL_MAT_ID mat-vec of 2 to 8 tokens, for matrices whose rows half
// a warp reads in one pass (cuda/localai-ext-moe-half.cuh, the kernel; cuda/localai-ext-moe-half.cu, the switch). The
// down projection of the routed experts of Qwen4 (K = 512, 8 NVFP4 blocks a row) left half of every warp adding zeros.
// Included at the end of localai-ext-ops.h.

#pragma once

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_MOE_HALF: 0 one warp per row (upstream), 1 on for every NVIDIA GPU, unset Automatic: on for the
// devices of localai_dev::auto_ext_moe_half (device_rules.h). The model option localai_ext_moe_half writes the
// variable. Returns -1 for unset, 0 or 1. Read once.
static inline int moe_half_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_HALF");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
