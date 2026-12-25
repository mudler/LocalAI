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
