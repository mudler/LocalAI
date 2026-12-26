# Third-party notices for the llama.cpp backend patches

Some patches in `patches/` contain code adapted from other projects. This file names each
source, the commit it was taken from, its licence and the files that carry the code. Where a
patch only takes an idea from a project and the code is our own, the PATCHES.md section of the
patch credits the idea and this file has no entry.

## NInfer

- Project: NInfer, https://github.com/Neroued/ninfer
- Commit: `10fed7e83b7c219f5c94af41de441cf2ad24c608`
- Licence: Apache License 2.0. The full text is in `patches/0128-LICENSE` and, inside the
  patched llama.cpp tree, in `ggml/src/ggml-cuda/localai-gdn-ninfer.LICENSE`. The NInfer
  repository has no NOTICE file, and its source files carry no copyright line and name no
  holder.
- Used by: patch `0128-cuda-gdn-ninfer.patch`.
- Derived files: `ggml/src/ggml-cuda/localai-gdn-ninfer.cu` and
  `ggml/src/ggml-cuda/localai-gdn-ninfer.cuh`. They adapt the register-direct chunked gated
  delta net kernels (`src/ops/linear_attention/gated_delta_net/recurrence/chunked/chunk_prepare.cuh`,
  `chunk_recurrence.cuh`, `workspace.h`, `recurrence/dgx_spark/plan.cpp`) and small helpers from
  `src/ops/common`. The header of the `.cu` file lists every change: one merged file, FP32
  inputs and outputs with ggml strides, the head order remap, a sequence index in the grid,
  a producer that converts the value tile from FP32 to BF16, and the removal of the ragged,
  BF16-state and normalising variants.

A second set of files is derived from a later commit of the same project:

- Commit: `06013e643f84b02ed73b3b01a21ff26dfb3aa224`
- Licence: Apache License 2.0. The full text is in `ggml-ext/cuda/localai-ext-moe-fp4.LICENSE` and,
  inside the patched llama.cpp tree, in `ggml/src/ggml-cuda/localai-ext-moe-fp4.LICENSE`.
- Used by: the ggml extension operation `localai.moe.fp4` (`ggml-ext/`).
- Derived files: `ggml-ext/cuda/localai-ext-moe-fp4-tma.cuh` and
  `ggml-ext/core/localai-ext-moe-layout.h`. They adapt the NVFP4 expert kernel with a pipeline of
  TMA loads (`src/ops/moe/kernels/cuda/block_scaled/nvfp4/tma.cuh`), the grouping of the routes by
  expert (`src/ops/moe/kernels/cuda/block_scaled/grouping.cuh`), the launch
  (`src/ops/moe/kernels/cuda/block_scaled/clamped/launch.h`), the layout of the block scales
  (`src/ops/common/quant/nvfp4.h`) and small helpers from `src/ops/common/cuda`. The header of each
  file lists the changes: C++17, shapes as kernel arguments, an FP32 hidden column in place of the
  fused product quantiser, the exact SiLU, a scale per expert and branch, router ids with a row
  stride and unused slots, and a sum of the expert outputs that does not depend on the order of
  the atomic adds. The quantiser of the activations and the repack of the GGUF weights
  (`ggml-ext/cuda/localai-ext-moe-fp4.cu`) are our own code and not derived from NInfer.

## Basalt

- Project: Basalt, https://github.com/jesdga95/basalt, release v0.8.0
- Licence: MIT.
- Used by: patch `0128-cuda-gdn-ninfer.patch`, as a source of ideas only. Basalt's GDN prompt
  kernels (commits `1d0cc4655`, `37e5d720a`, `0a68123e6`) are themselves adapted from NInfer.
  No Basalt code is copied. The idea of folding the convolution into the kernels that read
  the qkv rows is not implemented in 0128.
- Also used by: the ggml extension operation `localai.hc.pre` (`ggml-ext/`), as a source of the
  idea only: one kernel that computes the norm of a hyper-connection mix, the low-rank gate
  and the stream mix. No Basalt code is copied.
- Also used by: the 16-bit rows of the ggml extension (`LLAMA_LOCALAI_EXT_ROWS16`, `ggml-ext/`), as a
  source of the idea only: the residual stream of a prompt kept in 16 bits between the kernels
  that write and read it. No Basalt code is copied.
- Also used by: the ggml extension operation `localai.ffn.post` (`LLAMA_LOCALAI_EXT_FFN_POST`, `ggml-ext/`),
  as a source of the idea only: the weighted sum of the routed experts folded into the next read of
  the residual streams. No Basalt code is copied.
- Also used by: the ggml extension operation `localai.moe.few` (`LLAMA_LOCALAI_EXT_MOE_FEW`, `ggml-ext/`),
  as a source of the idea only (release v0.11.0, its few-token expert path): one kernel that reads the
  rows of an expert once for all the tokens of a short step that use it, with the conversion of the
  activations in it. No Basalt code is copied.
- Also used by: the ggml extension operation `localai.hc.few` (`LLAMA_LOCALAI_EXT_HC_FEW`, `ggml-ext/`),
  as a source of the idea only (release v0.11.0, its fused hyper-connection path): one quantised image
  of the input for every projection that reads it, and the gate and the stream mix in the epilogue of
  the gate product. No Basalt code is copied.
