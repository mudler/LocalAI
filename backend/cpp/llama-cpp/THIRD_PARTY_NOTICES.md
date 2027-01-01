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
  BF16-state and normalising variants. LocalAI also added a chain kernel for the ggml extension
  operation `localai.gdn` (the convolution, the norm of q and k and the prepare packets in one
  kernel, our own code around the shared prepare part) and a BF16 value input of the recurrence,
  then (patch `0395-cuda-gdn-ninfer-gdp.patch`) a prepare kernel and a form of the recurrence for
  the GDP layers of the operation `localai.gdp`; the header lists these changes too.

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
- Also used by: the ggml extension operation `localai.gdn` (`LLAMA_LOCALAI_EXT_GDN`, `ggml-ext/`), as a
  source of the idea only (release v0.11.0, its prompt kernels for GDN layers): the convolution, the norm
  of q and k and the prepare packets of a gated delta net layer in one kernel, with no F32 rows between
  them. No Basalt code is copied.
- Also used by: the linked stream update of the ggml extension (`LLAMA_LOCALAI_EXT_HC_LINK`, `ggml-ext/`),
  as a source of the idea only (release v0.11.0): the input of the next hyper-connection mix written in
  the epilogue of the step that updates the streams. No Basalt code is copied.
- Also used by: the ggml extension operations `localai.qsa.pick` and `localai.qsa.mask` (`LLAMA_LOCALAI_EXT_QSA_PICK`,
  `ggml-ext/`), as a source of the idea only (release v0.11.0, its per-partition select and union kernels): each
  row of block scores read once and selected in shared memory, and the kept blocks emitted in block order through a
  mark per block. No Basalt code is copied.
- Also used by: the ggml extension operation `localai.qsa.score` (`LLAMA_LOCALAI_EXT_QSA_SCORE`, `ggml-ext/`), as a
  source of the idea only (release v0.11.0, its windowed block scores): the scores that the causal mask hides are not
  computed. No Basalt code is copied.
- Also used by: the ggml extension operation `localai.head.screen` (`LLAMA_LOCALAI_EXT_HEAD_SCREEN` and `LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS`, `ggml-ext/`), as a
  source of the idea only (release v0.11.0, its int8 head screen): a pass over a smaller copy of the output head bounds
  every logit, and only the rows that can hold the largest value are computed exactly. The planes, the bounds and the
  exact pass are our own. No Basalt code is copied.
- Also used by: patch `0392-cuda-int8-dense-tma.patch` (`LLAMA_LOCALAI_INT8_DENSE_TMA`), as a source of the
  design only (its int8 prefill GEMM, itself after NInfer, Apache-2.0): one producer warp loads the tiles with the
  Tensor Memory Accelerator into a ring of stages with mbarriers, and consumer warps run the int8 sums. The kernel
  is written for this patch. No Basalt or NInfer code is copied.

## gufo

- Project: gufo, https://github.com/gufo-org/gufo (read at commit 576680e)
- Licence: MIT.
- Used by: the sketch of the ggml extension operation `localai.head.screen` (`LLAMA_LOCALAI_EXT_HEAD_SKETCH`,
  `ggml-ext/cuda/localai-ext-head-screen.cu`), as a source of the idea only (its head sketch, a RaBitQ-style code of the
  output head after a random rotation): the head rows lose their mean, get a fixed random rotation and a code of a few
  bits per value, and a step bounds every logit from the code with a probabilistic bound before the exact pass. The
  rotation for 3072 values, the 2-bit level code, the layout, the bounds and the load check are our own. No gufo code
  is copied. The screen of the output head with the 5-bit planes (`LLAMA_LOCALAI_EXT_HEAD_SCREEN`) also credits the
  head screen of gufo for its idea.

## PrismML llama.cpp fork

- Project: PrismML fork of llama.cpp, https://github.com/PrismML-Eng/llama.cpp
- Commit: `d9963a723f05424ff5608f6484d07d3b9f70c1c1`
- Licence: MIT. The text is below.
- Used by: patches `0332-cpu-pq2_0-q1_0-repack.patch`, `0334-cuda-ptq1_0-one-column.patch`,
  `0335-metal-ternary-mv.patch`, `0336-cuda-ptq1_0-prefill.patch`, `0337-cuda-hadamard-q8.patch` and
  `0338-cuda-gb10-async-y.patch`. Patch `0339-cuda-glu-q8.patch` has the idea of its fusion from the fork; its code is our own. Patch `0331-ternary-load.patch` reads the block layout of the type PQ2_0 (type id 142) that the fork defines; its code is our own.
- Derived file: `ggml/src/ggml-cpu/localai-lowbit.cpp`. The NEON kernels of the repacked PQ2_0 rows and
  the vec_dot of PQ2_0 are adapted from the CPU backend of the fork. The AVX2 and AVX-512 kernels of
  the repacked rows are our own code.
- Derived file: `ggml/src/ggml-cuda/localai-ptq1_0-col.cuh`. The order of the loads and the digit decode of
  PTQ1_0 follow the CUDA backend of the fork. The version for Q1_0 is our own code.
- Derived files: `ggml/src/ggml-metal/kernels/localai_ternary_mv.metal`, and `dequantize_ptq1_0` in
  `ggml/src/ggml-metal/kernels/dequantize.h`. The kernels are adapted from the Metal backend of the fork.
- Derived file: `ggml/src/ggml-cuda/localai-ptq1-j128.cuh`, from `ggml/src/ggml-cuda/mmq-pq2-j128.cuh` of the fork. The
  fork adapted it from the cudafast engine, see the next section. The host code is our own.
- Derived file: `ggml/src/ggml-cuda/localai-pf-fam-hadamard_q8.cu`. The fusion and the layout of the kernel follow
  `ggml/src/ggml-cuda/fwht.cu` of the fork.
- Derived file: `ggml/src/ggml-cuda/localai-mmq-async-y.cuh`, and the loop that uses it in `ggml/src/ggml-cuda/mmq.cuh`.

```
MIT License

Copyright (c) 2023-2026 The ggml authors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## cudafast engine for Bonsai 2

- Project: https://github.com/Layr-Labs/cudafast-bonsai2-9b-engine
- Commit: `2c62b6cdd3ddabb4a418672e259c6be2baff20eb`
- Licence: MIT. The text is below.
- Used by: patch `0336-cuda-ptq1_0-prefill.patch`, through the PrismML fork above.
- Derived file: `ggml/src/ggml-cuda/localai-ptq1-j128.cuh`.

```
MIT License

Copyright (c) 2026 GumbiiDigital

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## ds4

- Project: ds4, https://github.com/antirez/ds4
- Commit: `d8d7f5e12b2577042f584db5a46c390a43c2b366`
- Licence: MIT. The text is below.
- Used by: patch `0348-ds4-gguf.patch`.
- Derived files: `ds4_engram_row_test.cpp`, whose reference functions follow `e4m3()` and `init_engram_bf16()` of
  `ds4_engram.c`. `ds4_engram_row.h` and `ds4_gguf.h` read the same file format; their code is our own.

```
MIT License

Copyright (c) 2026 The ds4.c authors
Copyright (c) 2023-2026 The ggml authors
Copyright (c) 2023 DeepSeek

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## DeepSeek V4.1 Flash chat template

- Project: https://huggingface.co/deepseek-ai/DeepSeek-V4.1-Flash-1214
- Revision: `8108c1f477ea07125394e8be834696f6f9b13cfe`
- Licence: MIT. The text is below.
- Used by: patch `0348-ds4-gguf.patch`.
- Copied file: `ds4_chat_template.h` holds `chat_template.jinja` without changes.

```
MIT License

Copyright (c) 2023 DeepSeek

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
