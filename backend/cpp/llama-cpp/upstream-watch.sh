#!/bin/bash
# SPDX-License-Identifier: MIT
#
# Checks a llama.cpp checkout for the upstream changes that make parts of
# patches/0002-paged-serving.patch or a Metal patch redundant (see "Upstream
# watch" and the rules of each patch in PATCHES.md). Prints one line per
# item; "LANDED" means: read PATCHES.md and re-benchmark before the bump
# merges. Exit status is 0 either way.
#
# usage: upstream-watch.sh [llama.cpp dir]   (default: ./llama.cpp)
set -u
D=${1:-llama.cpp}
if [ ! -f "$D/common/common.h" ]; then
    echo "no llama.cpp checkout at $D" >&2
    exit 1
fi

probe() { # name, then a grep -E pattern and the files to search
    local name=$1 pattern=$2
    shift 2
    if grep -qE "$pattern" "$@" 2>/dev/null; then
        echo "LANDED   $name"
    else
        echo "absent   $name"
    fi
}

probe "#30970 --slot-attach (shared prefix; H2, victim choice)" 'slot_attach' "$D/common/common.h"
probe "#32358 shared prefix across slots (H2, victim choice)" 'copy_prefix_to|shares_cells' "$D"/tools/server/*.cpp "$D"/tools/server/*.h
probe "#10718 chunked prefill (H4, prefill_budget)" 'n_chunk_pp|prefill_budget|max_prefill' "$D/common/arg.cpp"
probe "#32219 request priority (drop patches/0003)" 'int priority' "$D/tools/server/server-task.h"
probe "#32303 disk prompt cache (drop patches/0006, re-port 0007 onto it)" 'cache_disk_path' "$D/common/common.h"
probe "#32520 quantized-KV kv_rows on CUDA (docs, q8_0 arm)" 'kv_rows' "$D"/ggml/src/ggml-cuda/fattn-vec*
# Speed backports (patches 0009-0013). LANDED: confirm with
# `gh pr view N -R ggml-org/llama.cpp --json state,mergeCommit`, then drop the patch.
G=$D/ggml/src
probe "#33427 CUDA kv_rows f16 convert (drop patches/0009)" 'ggml_get_to_fp16_rows_cuda' "$G/ggml-cuda/convert.cuh"
probe "#32921 CUDA MMQ stream-k column order (drop patches/0010)" 'mmq_iter_order' "$G/ggml-cuda/mmq.cuh"
probe "#33351 CUDA MMQ MoE force_tiling (drop patches/0011)" 'GGML_CUDA_CC_IS_NVIDIA\(cc\) && args\.ids_dst != nullptr' "$G/ggml-cuda/mmq.cuh"
probe "#31641 CUDA FA MMA ncols2 head padding (drop patches/0012)" 'padded\(n\) < padded\(ncols2\)' "$G/ggml-cuda/fattn.cu"
probe "#31022 Vulkan mul_mat_vecq dequant hoist (drop patches/0013)" 'MMVQ_USE_HOIST' "$G/ggml-vulkan/vulkan-shaders/mul_mat_vecq.comp"
probe "#30047 Metal few-row MUL_MAT_ID kernels (drop patches/0070 if equivalent)" 'mul_mv_mma_id' "$D"/ggml/src/ggml-metal/kernels/*.metal
probe "#30728 Metal GQA vec decode (drop patches/0071 if equivalent)" 'FA_VEC_GQA|_gqa=' "$D"/ggml/src/ggml-metal/ggml-metal-ops.cpp "$D"/ggml/src/ggml-metal/ggml-metal-device.cpp
if grep -q "try to terminate only the largest active slot" "$D/tools/server/server-context.cpp" 2>/dev/null; then
    echo "absent   upstream preemption (H5, H6): the decode() TODO is still there"
else
    echo "LANDED   upstream preemption (H5, H6)? the decode() TODO is gone, check server-context.cpp"
fi
exit 0
