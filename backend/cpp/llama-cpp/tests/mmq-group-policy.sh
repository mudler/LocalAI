#!/bin/bash
# SPDX-License-Identifier: MIT
# Run from the LocalAI backend after prepare.sh. No CUDA toolchain is needed.
set -euo pipefail

src=llama.cpp/ggml/src/ggml-cuda/localai-mmq-group-policy.cuh
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
cp "$src" "$build/"
cat >"$build/common.cuh" <<'CPP'
#include <cstdint>
enum { GGML_BACKEND_DEVICE_TYPE_GPU, GGML_BACKEND_DEVICE_TYPE_IGPU };
enum ggml_type { GGML_TYPE_IQ2_XXS, GGML_TYPE_IQ2_S, GGML_TYPE_Q3_K, GGML_TYPE_Q4_K };
struct device { int cc; int type; };
struct cuda_info { device devices[1]; };
static cuda_info info;
static const cuda_info & ggml_cuda_info() { return info; }
static bool ampere_mma_available(int cc) { return cc >= 800; }
#define GGML_CUDA_CC_AMPERE 800
#define GGML_CUDA_CC_IS_NVIDIA(cc) ((cc) < 2000)
CPP
cat >"$build/check.cpp" <<'CPP'
#include "localai-mmq-group-policy.cuh"
#include <cassert>
#include <initializer_list>

int main(int argc, char ** argv) {
    assert(argc == 2);
    const int mode = std::atoi(argv[1]);
    assert(localai_mmq_group_mode() == mode);

    for (int cc : { 750, 800, 860, 870, 1000, 1100, 1200, 1210, 10000 }) {
        for (bool integrated : { false, true }) {
            info.devices[0] = { cc, integrated ? GGML_BACKEND_DEVICE_TYPE_IGPU : GGML_BACKEND_DEVICE_TYPE_GPU };
            const bool supported = cc >= 800 && cc < 2000;
            const bool automatic = cc == 800 || (integrated && cc >= 1100);
            assert(localai_mmq_group_enabled(0) == (supported && (mode == 1 || (mode == -1 && automatic))));
        }
    }

    for (int n : { 1788, 1792, 2044, 2048 }) {
        for (auto type : { GGML_TYPE_IQ2_XXS, GGML_TYPE_IQ2_S, GGML_TYPE_Q3_K }) {
            assert(localai_mmq_group_shape(type, 512, 2048, 256, 8, n));
            assert(localai_mmq_group_shape(type, 2048, 512, 256, 8, n));
        }
    }
    const bool forced = mode == 1;
    assert(localai_mmq_group_shape(GGML_TYPE_Q3_K, 512, 2048, 256, 8, 128)  == forced);
    assert(localai_mmq_group_shape(GGML_TYPE_Q3_K, 512, 2048, 256, 4, 2048) == forced);
    assert(localai_mmq_group_shape(GGML_TYPE_Q3_K, 512, 2048, 128, 8, 2048) == forced);
    assert(localai_mmq_group_shape(GGML_TYPE_Q3_K, 512, 4096, 256, 8, 2048) == forced);
    assert(localai_mmq_group_shape(GGML_TYPE_Q4_K, 512, 2048, 256, 8, 2048) == forced);
}
CPP
"${CXX:-c++}" -std=c++17 -Wall -Wextra -Werror "$build/check.cpp" -o "$build/test"
# The selector caches the first environment read. Start a new process per case.
unset LLAMA_LOCALAI_MMQ_GROUP
"$build/test" -1
LLAMA_LOCALAI_MMQ_GROUP=auto "$build/test" -1
for value in 1 on force; do LLAMA_LOCALAI_MMQ_GROUP=$value "$build/test" 1; done
for value in 0 off invalid; do LLAMA_LOCALAI_MMQ_GROUP=$value "$build/test" 0; done
echo 'MMQ group policy checks passed'
