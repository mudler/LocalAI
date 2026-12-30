// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the MUL_MAT_ID matmul of a step of 9 to 32 tokens over NVFP4 experts with persistent blocks
// that take only the tiles of the experts in use (cuda/localai-ext-moe-tiles.cuh, the kernel and its launcher;
// cuda/localai-ext-moe-tiles.cu, the switch). The upstream launch has one block per possible tile, and with few tokens
// most of them have no expert. Included at the end of localai-ext-ops.h.

#pragma once

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_MOE_TILES: 0 the upstream launch, 1 on for every NVIDIA GPU, unset Automatic: on for the devices
// of localai_dev::auto_ext_moe_tiles (device_rules.h). The model option localai_ext_moe_tiles writes the variable.
// Returns -1 for unset, 0 or 1. Read once.
static inline int moe_tiles_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_MOE_TILES");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
