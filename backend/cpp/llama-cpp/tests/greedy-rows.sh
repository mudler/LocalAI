#!/usr/bin/env bash
# Test the production reductions against 0021 without loading a model.
# Usage: bash tests/greedy-rows.sh /path/to/prepared/llama.cpp [sm_120]
set -euo pipefail

src=${1:?pass the path to llama.cpp after prepare.sh}
tests=$(cd "$(dirname "$0")" && pwd)
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT

# Keep one implementation of each reduction. Exclude the backend and model glue.
echo 'namespace localai_greedy {' > "$build/reduce.cuh"
sed -n '/^struct maximum {/,/^static bool pick(/{ /^static bool pick(/!p; }' \
    "$src/ggml/src/ggml-cuda/ggml-cuda.cu" >> "$build/reduce.cuh"
echo '}' >> "$build/reduce.cuh"
sed -n '/^static inline int32_t localai_fast_sample_row_argmax(/,/^}/p' \
    "$src/common/localai-fast-sample.h" > "$build/reference.h"
nvcc -std=c++17 -O3 --use_fast_math -arch="${2:-sm_120}" -I"$build" \
    "$tests/greedy-rows.cu" -o "$build/test"
"$build/test"
