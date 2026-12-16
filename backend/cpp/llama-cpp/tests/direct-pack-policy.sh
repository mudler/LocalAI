#!/bin/bash
# SPDX-License-Identifier: MIT
# Run after prepare.sh in the llama.cpp backend. Only a C++17 compiler is required.
set -euo pipefail

build=$(mktemp -d)
trap 'rm -r -- "$build"' EXIT
cp llama.cpp/ggml/src/ggml-cuda/localai-direct-pack.cuh "$build/"
cat >"$build/common.cuh" <<'CPP'
#pragma once
#define GGML_CUDA_CC_BLACKWELL 1200
#define GGML_CUDA_CC_GB10 1210
#define GGML_UNUSED(x) (void) (x)
enum { GGML_BACKEND_DEVICE_TYPE_GPU, GGML_BACKEND_DEVICE_TYPE_IGPU };
struct device { int cc, nsm, type; };
struct cuda_info { int device_count, physical_device_count; device devices[1]; };
static cuda_info info;
static bool native_fp4;
[[maybe_unused]] static const cuda_info & ggml_cuda_info() { return info; }
[[maybe_unused]] static bool blackwell_mma_available(int) { return native_fp4; }
CPP
cat >"$build/check.cpp" <<'CPP'
#include "localai-direct-pack.cuh"
#include <cassert>
#include <initializer_list>

int main(int argc, char ** argv) {
    assert(argc == 3);
    const bool allow = std::atoi(argv[1]);
    const bool discrete = std::atoi(argv[2]);
    auto check = [allow](device gpu, bool eligible, int logical = 1, int physical = 1, bool native = true) {
        info = { logical, physical, { gpu } };
        native_fp4 = native;
        assert(localai_direct_pack::supported(0) == (eligible && TEST_SUPPORTED));
        assert(localai_direct_pack::enabled(0) == (eligible && TEST_SUPPORTED && allow));
    };

    const device gb10 = { 1210, 48, GGML_BACKEND_DEVICE_TYPE_IGPU };
    const device rtx5090 = { 1200, 170, GGML_BACKEND_DEVICE_TYPE_GPU };
    const device pro6000 = { 1200, 188, GGML_BACKEND_DEVICE_TYPE_GPU };
    check(gb10, true);
    check(rtx5090, discrete);
    check(pro6000, discrete);
    for (device gpu : { gb10, rtx5090, pro6000 }) {
        check(gpu, false, 2, 1);
        check(gpu, false, 1, 2);
        check(gpu, false, 1, 1, false);
    }
    for (int nsm : { 170, 188 }) {
        check({ 1200, nsm, GGML_BACKEND_DEVICE_TYPE_IGPU }, false);
        for (int cc : { 800, 890, 900, 1000, 1100, 1210, 1300 }) {
            check({ cc, nsm, GGML_BACKEND_DEVICE_TYPE_GPU }, false);
        }
    }
    for (int nsm : { 48, 169, 171, 187, 189 }) {
        check({ 1200, nsm, GGML_BACKEND_DEVICE_TYPE_GPU }, false);
    }
}
CPP

# Each process reads the switch once. Even an explicit 0 for unified memory
# excludes the discrete path. GB10 keeps its original policy.
check_build() {
    "${CXX:-c++}" -std=c++17 -Wall -Wextra -Werror "$@" "$build/check.cpp" -o "$build/test"
    unset LLAMA_LOCALAI_DIRECT_PACK GGML_CUDA_ENABLE_UNIFIED_MEMORY
    "$build/test" 1 1
    for value in 1 on auto; do LLAMA_LOCALAI_DIRECT_PACK=$value "$build/test" 1 1; done
    for value in 0 off invalid; do LLAMA_LOCALAI_DIRECT_PACK=$value "$build/test" 0 1; done
    for value in 0 1 ""; do
        GGML_CUDA_ENABLE_UNIFIED_MEMORY=$value LLAMA_LOCALAI_DIRECT_PACK=1 "$build/test" 1 0
    done
}
check_build -DTEST_SUPPORTED=1 -DCUDART_VERSION=12080
check_build -DTEST_SUPPORTED=1 -DCUDART_VERSION=13000
check_build -DTEST_SUPPORTED=0 -DCUDART_VERSION=12070
check_build -DTEST_SUPPORTED=0 -DCUDART_VERSION=13000 -DGGML_USE_HIP
check_build -DTEST_SUPPORTED=0 -DCUDART_VERSION=13000 -DGGML_USE_MUSA
echo 'Direct packing policy checks passed'
