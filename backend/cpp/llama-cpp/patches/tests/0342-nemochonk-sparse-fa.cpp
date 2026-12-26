// SPDX-License-Identifier: MIT
#include "llama-graph.h"

int main() {
    ggml_tensor indices{}, rows{};
    indices.ne[0] = 2048;
    indices.ne[1] = 512;

    const auto arch = LLM_ARCH_NEMOCHONK;
    if (llama_nemochonk_kv_bound(arch, true, false, nullptr, &indices) != 2048 ||
        llama_nemochonk_kv_bound(arch, true, false, &rows, &indices) != 0 ||
        llama_nemochonk_kv_bound(arch, true, false, nullptr, nullptr) != 0 ||
        llama_nemochonk_kv_bound(arch, false, false, nullptr, &indices) != 0 ||
        llama_nemochonk_kv_bound(arch, true, true, nullptr, &indices) != 0 ||
        llama_nemochonk_kv_bound(LLM_ARCH_LLAMA, true, false, nullptr, &indices) != 0) {
        return 1;
    }

    indices.ne[1] = 1;
    if (llama_nemochonk_kv_bound(arch, true, false, nullptr, &indices) != 2048) {
        return 1;
    }
    for (int k : {1024, 4096}) {
        indices.ne[0] = k;
        if (llama_nemochonk_kv_bound(arch, true, false, nullptr, &indices) != 0) {
            return 1;
        }
    }
}
