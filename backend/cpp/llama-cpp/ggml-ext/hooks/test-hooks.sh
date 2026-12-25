#!/bin/bash
# SPDX-License-Identifier: MIT
# Author: Ettore Di Giacinto <mudler@localai.io>
#
# test-hooks.sh TREE: the negative test of the hook scripts, for the landing gate. TREE is a prepared llama.cpp tree (the
# series applied, the extension applied). It copies the files with hooks to a scratch tree next to it and checks that
# check-hooks.sh fails when
#   - an anchor moved (a line is inserted between a hook and its anchor)
#   - a hook line is gone
#   - an upstream line the node relies on changed
# and that apply-hooks.sh fails on a tree whose anchor was edited. The scratch tree is removed at the end.

set -eu -o pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
TREE=${1:?usage: test-hooks.sh TREE}
SCRATCH=$(mktemp -d "${TREE%/}.hooktest.XXXXXX")
trap 'rm -rf "$SCRATCH"' EXIT

fails=0
expect_fail() { # name, command...
    local name=$1
    shift
    if "$@" > "$SCRATCH/out.log" 2>&1; then
        echo "test-hooks: FAIL $name: the command passed, it had to fail"
        fails=$((fails + 1))
    else
        echo "test-hooks: ok   $name"
    fi
}

bash "$HERE/check-hooks.sh" "$TREE" > "$SCRATCH/out.log" 2>&1 || { cat "$SCRATCH/out.log"; echo "test-hooks: the tree does not pass check-hooks.sh before the test"; exit 1; }

# a copy of the files the scripts look at
mk() {
    rm -rf "$SCRATCH/t"
    mkdir -p "$SCRATCH/t"
    (cd "$TREE" && tar -cf - ggml/src/ggml-cuda/*.cu ggml/src/ggml-cuda/*.cuh ggml/src/ggml-cpu/ops.cpp ggml/src/ggml-impl.h ggml/include/ggml.h ggml/src/ggml-cuda/CMakeLists.txt src/*.h src/llama-graph.cpp src/models/qwen4exp.cpp src/models/nemochonk.cpp) | (cd "$SCRATCH/t" && tar -xf -)
}

# 1. an anchor moved: a line between the hook and the anchor
mk
sed -i 's|^#include <vector>$|#include <vector>\n// moved|' "$SCRATCH/t/ggml/src/ggml-cuda/ggml-cuda.cu"
sed -i 's|^\(#include "../localai-ext/localai-ext.h" // LocalAI ext:\)$|// moved\n\1|' "$SCRATCH/t/ggml/src/ggml-cuda/ggml-cuda.cu"
expect_fail "moved anchor (include of ggml-cuda.cu)" bash "$HERE/check-hooks.sh" "$SCRATCH/t"

# 2. a hook line is gone
mk
sed -i '/LocalAI ext:/d' "$SCRATCH/t/src/models/qwen4exp.cpp"
expect_fail "missing hook line" bash "$HERE/check-hooks.sh" "$SCRATCH/t"

# 3. an upstream line of build_hc_mix changed
mk
sed -i 's|lo = ggml_silu(ctx0, lo);|lo = ggml_gelu(ctx0, lo);|' "$SCRATCH/t/src/models/qwen4exp.cpp"
expect_fail "changed arithmetic of build_hc_mix" bash "$HERE/check-hooks.sh" "$SCRATCH/t"

# 3b. an upstream line of the streams of nemochonk changed
mk
sed -i 's|streams = ggml_add(ctx0, build_lora_mm(mix, streams), build_lora_mm(w, u));|streams = ggml_sub(ctx0, build_lora_mm(mix, streams), build_lora_mm(w, u));|' "$SCRATCH/t/src/models/nemochonk.cpp"
expect_fail "changed arithmetic of the nemochonk streams" bash "$HERE/check-hooks.sh" "$SCRATCH/t"

# 4. an upstream symbol is gone
mk
sed -i 's|static const ggml_cuda_internal_op ggml_cuda_internal_ops\[\] = {|static const ggml_cuda_internal_op ggml_cuda_internal_ops_renamed[] = {|' "$SCRATCH/t/ggml/src/ggml-cuda/internal-ops.cu"
expect_fail "renamed internal op table" bash "$HERE/check-hooks.sh" "$SCRATCH/t"

# 5. apply-hooks.sh on a tree whose anchor was edited: it has to stop and name the anchor
mk
sed -i '/LocalAI ext:/d' "$SCRATCH/t/ggml/src/ggml-cuda/ggml-cuda.cu"
sed -i 's|^#include <vector>$|#include <vector> // edited|' "$SCRATCH/t/ggml/src/ggml-cuda/ggml-cuda.cu"
expect_fail "apply-hooks on an edited anchor" bash "$HERE/apply-hooks.sh" "$SCRATCH/t"

if [ "$fails" != 0 ]; then
    exit 1
fi
echo "test-hooks: OK"
