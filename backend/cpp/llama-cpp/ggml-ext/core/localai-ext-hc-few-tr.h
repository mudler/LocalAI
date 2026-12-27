// SPDX-License-Identifier: MIT
// Author: Ettore Di Giacinto <mudler@localai.io>
//
// LocalAI ggml extension: the gate kernel of localai.hc.few (localai-ext-hc-few.h) with its warp sums reduced together.
// A warp of the gate kernel has 4 streams x T tokens dot products to add over its 32 lanes, and the kernel added them
// one after the other, 5 shuffles each (warp_reduce_sum). This variant adds all of them at once: at each of the 5
// steps a lane sends half of its values to its partner and keeps the other half, so a step of 4 tokens takes 16
// shuffles in place of 80. Each value is still the sum of the same two lanes at each step, in the order of
// warp_reduce_sum, so the output is bit-identical. Included at the end of localai-ext-ops.h.

#pragma once

#include <cstdlib>

namespace localai_ext {
// LLAMA_LOCALAI_EXT_HC_FEW_TR: 0 the sums one after the other, 1 together on every NVIDIA GPU that runs the gate kernel
// of localai.hc.few, unset Automatic: on for the devices of localai_dev::auto_ext_hc_few_tr (device_rules.h). The model
// option localai_ext_hc_few_tr writes the variable. Returns -1 for unset, 0 or 1. Read once.
static inline int hc_few_tr_mode() {
    static const int mode = [] {
        const char * v = std::getenv("LLAMA_LOCALAI_EXT_HC_FEW_TR");
        if (v == nullptr || *v == '\0') {
            return -1;
        }
        return std::atoi(v) != 0 ? 1 : 0;
    }();
    return mode;
}
} // namespace localai_ext
