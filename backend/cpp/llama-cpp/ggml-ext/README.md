# LocalAI ggml extension

Fused operations for the llama.cpp backend, as our own source files and not as patches.
The model graph builder emits each fused operation as one node. The backends run it. A short,
fixed list of hook lines in upstream files connects the two, and a script checks the list.

The older fusions (patches 0097, 0116, 0117, 0125 and the prefill framework 0134, 0135, 0139) find their nodes in the graph after the
fact. They keep working and are not changed by this directory.

## Layout

| Path | What it is |
|---|---|
| `core/localai-ext-ops.h` | The operation names, the parameter block and the node constructors. Includes `ggml.h` only. |
| `core/localai-ext-switches.h` | The switches and the development selector. Plain `getenv`, no POSIX-only call, so it builds with MinGW. |
| `include/localai-ext.h` | What the hook lines of a backend see: the table macros and the entry points. |
| `adapter/localai-ext-adapter.cuh` | The only file that includes ggml-cuda internals. `static_assert`s pin the layouts it relies on. |
| `cuda/` | CUDA kernels and the forward function of each operation. `localai-ext-rows16.cuh` is the 16-bit row format (see below). |
| `cpu/` | The CPU references, one file per group of operations, each with its list of table entries. `apply-hooks.sh` joins them in name order into one `.inc`; `localai-ext-cpu-table.cpp`, the last one, joins the lists. |
| `builder/` | The decision and the node creation of the model graph builder. |
| `core/localai-ext-ffn-post.h` | The names, the flags, the switch and the node constructors of `localai.ffn.post` and `localai.moe.sum`. Included at the end of `localai-ext-ops.h`. |
| `core/localai-ext-moe-layout.h` | The layout of the weight planes and of the job list of `localai.moe.fp4`. No ggml and no CUDA header: the kernels, the CPU reference and the host test share it. |
| `tests/` | `test-backend-ops` cases, copied in by `apply-hooks.sh --tests`, and `localai-ext-moe-layout-test.cpp`, a host test of the layout header that needs only a C++ compiler. |
| `hooks/` | `hooks.sh` (the table of hook lines), `apply-hooks.sh`, `check-hooks.sh`, `test-hooks.sh` (the negative test of the other two). |

An operation is a `GGML_OP_CUSTOM` node with no function and a string id (`localai.hc.pre`). Upstream
dispatches such nodes by id: the CPU table in `ops.cpp` and the table in `ggml-cuda/internal-ops.cu`.
Our parameters sit in the `op_params` slots from `GGML_INTERNAL_OP_PARAMS` on, so the three
words of upstream's own parameters are not touched.

## Operations

| Id | Model | What it replaces |
|---|---|---|
| `localai.hc.pre` | qwen4exp | The norm, the down and inject matmuls, the gate and the stream mix of a hyper-connection mix. Variant 1 reads the streams as 16-bit rows. |
| `localai.hc.post` | qwen4exp | The stream update after a block (`DSV4_HC_POST` with its sigmoid). Reads and writes F32 or 16-bit rows. |
| `localai.sm.read` | nemochonk | The weighted sum of the residual streams. Reads F32 or 16-bit rows. |
| `localai.sm.write` | nemochonk | The mix of the streams plus the output of the block. Reads and writes F32 or 16-bit rows. |
| `localai.ffn.post` | qwen4exp | The end of the feed-forward block: the weighted sum of the experts, the shared-expert tail and the stream update. Reads and writes F32 or 16-bit rows. |
| `localai.moe.sum` | qwen4exp | The weighted sum of the experts (`build_moe_ffn`), as the input of `localai.ffn.post`. |
| `localai.qsa.pick`, `localai.qsa.mask` | qwen4exp | The top-k of the block scores of a prompt batch and the two row-list nodes of the sparse attention (`build_qsa_mask`): the cell lists of the groups and the mask of each token over its group's list. |
| `localai.qsa.score` | the block scores of the sparse attention of a prompt batch (`build_qsa_mask`) | CUDA | `LLAMA_LOCALAI_EXT_QSA_SCORE` |
| `localai.qsa.score` | qwen4exp | The lightning indexer scores of the blocks for a prompt batch (`build_qsa_mask`). |
| `localai.moe.down` | nemochonk, any MoE block with a squared ReLU and no gate | The squared ReLU (soft-capped or not) of the routed experts and their down `MUL_MAT_ID` in a prompt batch (`build_moe_ffn`). The product is the upstream MMQ code; its quantiser applies the activation. |
| `localai.head.screen` | qwen4exp | The output head (`build_lora_mm(model.output, ...)`) of a decoding step whose logits only feed the device greedy pick: a screen over 5- or 6-bit planes of the Q8_0 head, then the upstream mat-vec arithmetic for the rows that can hold the largest value; the other rows are minus infinity. |

`localai.hc.post` and `localai.ffn.post` have a linked form (the hc link, `core/localai-ext-hc-link.h`): the update also
writes the q8_1 image and the row scales of the norm of the next mix, and that `localai.hc.pre` node starts at its matmuls.

## Nodes that pass a buffer to a later node

The hc link is the first case of a node whose result another node of a later layer half reads in a format of the
extension. The rules:

- The buffer is the result tensor of the writer, so the ggml allocator owns it like any other tensor (no side
  allocation, nothing that outlives the graph). The writer's result is a 1-D tensor of the row type, large enough for
  the packed parts; the model sees a view of its first part with the shape of the plain result.
- The reader names the writer as a source (`src[5]` of `localai.hc.pre`), so the allocator keeps the buffer alive until
  the reader ran, and the scheduler puts both on the same backend. The reader checks that its input is the view of the
  writer and that the writer used the same weights and parameters; otherwise it refuses, and the builder does not link.
- The builder of the writer predicts the reader. A wrong prediction costs the unused part of the buffer, never a wrong
  value: the reader takes the link only when it matches.

## 16-bit rows

A tensor of rows that one operation of the extension writes and another reads (a residual stream) can be
half precision (`LOCALAI_EXT_ROW16_TYPE`, IEEE FP16) in place of F32, so both sides move half the bytes.
`LLAMA_LOCALAI_EXT_ROWS16` turns it on (`0` is off; it changes the numerical output; at `1` it acts on
the devices of `localai_ext_rows16_auto_device` only, and unset is the same as `1`). `localai.hc.post` with F32 rows keeps the bits of the
upstream node and has its own switch, `LLAMA_LOCALAI_EXT_HC_POST` (automatic on the devices of `localai_ext_hc_post_auto_device`).

- The format is not tied to a model. `cuda/localai-ext-rows16.cuh` has the loads (`get`, `get4`) and the
  epilogue of a producer (`put`, `put4`: round to nearest, saturate at 65504). A kernel is a template on the
  element type of its rows, so the F32 instance keeps the bits it had.
- Only the wiring is per architecture (`builder/localai-ext-rows16.cpp` and the hook lines of the model
  file): which node writes the rows, which nodes read them.
- A reader that is not an operation of the extension gets a cast (`localai_ext_rows_f32`). Put that hook
  line in front of every upstream reader of the tensor; a node that the builder refuses also takes this
  path, so a 16-bit tensor never reaches an upstream op.
- `LLAMA_LOCALAI_EXT_ROWS16_F32=1` is a development selector: the same nodes with F32 rows. It separates
  the gain of the bytes from the gain of the fused node.

## Hook lines

`hooks/hooks.sh` lists every hook line with the upstream line it sits next to. `prepare.sh` runs
`apply-hooks.sh` after the patch series, then `check-hooks.sh`. Both fail with the file and the
anchor when an upstream line is missing or not unique, so a pin bump that moves a hook stops the build
at the cause. `check-hooks.sh` checks that every hook line exists once and sits next to its anchor,
that the upstream symbols we rely on are still there, that the lines of `build_hc_mix` whose arithmetic the node
reproduces are unchanged, and that no file of the extension includes an upstream header except through the
adapter. It is plain bash (no bash 4 features: the macOS build runs it with bash 3.2) and stops on its first
unexpected error.

`prepare.sh` applies the extension when the build has a patch series (a `patches` directory with
patches) and stops, loudly, when a hook site is missing. A build without the series is a fork tree
without the `patches` directory: it has none of the hook sites, and the skip is logged.

Run `check-hooks.sh` and `test-hooks.sh TREE` (the negative test: it moves an anchor, removes a hook line and
changes an arithmetic line in a scratch copy and expects failures) next to `checkseries.sh` before any push
that bumps the pin or changes the series.

## Rules of an operation

1. The builder decides; the backend answers. The builder asks the backend of the layer, through the
   proc address `ggml_backend_localai_ext_allowed`, whether it takes this node. If not, the builder
   returns before it creates a node, and the graph is the upstream graph.
2. An operation computes with the arithmetic of the upstream nodes it replaces. A test puts both in one
   graph and compares the bits (`..._EXACT` cases). A variant that changes the numerics (16-bit rows) has
   its own switch, off by default, and its own test against the CPU reference.
   An operation that can not keep the bits at all is a numerics variant: it says so in the header of its
   files and in its `PATCHES.md` section, it has its own switch, and a test puts it and the upstream
   nodes in one graph and compares the error of both against the unquantised value
   (`LOCALAI_MOE_FP4_ERR`). `localai.moe.fp4` is one.
3. The operation has a CPU reference, a switch in `pkg/enginesettings/llamacpp/patches.go`, a trace
   (`LLAMA_LOCALAI_EXT_TRACE=1`) and a row in `PATCHES.md`.
4. Every call that is not plain C++ goes through a file that has an `#if` for HIP and MUSA.
   Host code uses no POSIX-only call (`setenv`, `unistd.h`).

## Operations

| Id | Stands for | Devices | Switch |
|---|---|---|---|
| `localai.hc.pre` | norm, low-rank gate and stream mix of a hyper-connection layer (`build_hc_mix`) | CUDA | `LLAMA_LOCALAI_EXT_HC_PRE`, `LLAMA_LOCALAI_EXT_HC_GATE_MMA` |
| `localai.moe.fp4` | the routed experts of a MoE block with NVFP4 expert weights (`build_moe_ffn`), prompt batches | CUDA sm_120a, sm_121a | `LLAMA_LOCALAI_EXT_MOE_FP4` |
| `localai.moe.fp4`, MXFP4 form | the routed experts of a MoE block with MXFP4 expert weights, no gate and a squared ReLU, soft-capped or not (`build_moe_ffn`, nemochonk), prompt batches | CUDA sm_120a, sm_121a | `LLAMA_LOCALAI_EXT_MOE_MXFP4` |
| `localai.ffn.post`, `localai.moe.sum` | the weighted sum of the experts, the shared-expert tail and `localai.hc.post` of the feed-forward block (`build_moe_ffn`, `build_layer_ffn`, `build_hc_combine`), prompt batches | CUDA | `LLAMA_LOCALAI_EXT_FFN_POST` |
| linked `localai.hc.post`, `localai.ffn.post` | the update and the norm and int8 image of the next `localai.hc.pre` (the hc link), prompt batches | CUDA | `LLAMA_LOCALAI_EXT_HC_LINK`, `LLAMA_LOCALAI_EXT_HC_LINK_INJECT` |
| `localai.qsa.pick`, `localai.qsa.mask` | the block selection of the sparse attention of a prompt batch (`build_qsa_mask`) | CUDA | `LLAMA_LOCALAI_EXT_QSA_PICK`, `LLAMA_LOCALAI_EXT_QSA_KV_MAX` |
| `localai.head.screen` | the output head of a greedy decoding step of 1 row (1 to 8 when forced) (`build_lora_mm(model.output, ...)`) | CUDA (Ampere and newer) | `LLAMA_LOCALAI_EXT_HEAD_SCREEN` |

`localai.moe.fp4` takes any layer with three NVFP4 expert tensors whose sizes fit the tiles of the
kernel: width and feed-forward size multiples of 256, 32 to 1024 experts in multiples of 32, top-k up
to 64, split SwiGLU, no bias. Every other layer, type or batch keeps the upstream nodes. The kernel
reads the weights from planes that it builds once per layer on the device (a second copy of the
expert weights of that layer); the builder passes the free memory of the device and the number of
layers, and the first layer is taken only when the copies of all the layers fit, so a model gets
the node in every layer or in none.

The MXFP4 form (`localai_ext_moe_mxfp4_new`) is the same node with one product in front of the
activation: the gate kernel reads only the up rows and applies the squared ReLU in its epilogue. Its
planes hold the MXFP4 blocks exactly: a block of 32 values with the E8M0 scale e takes the E4M3 scale
2^(e - top + 8) for its two groups of 16, top being the largest e of the matrix of the expert, and the
matrix takes the factor 2^(top - 135). A block more than 17 binades below the largest block of its
matrix gets the scale 0; the trace prints how many there are. The copy is taken layer by layer, each
while 8 GiB of the device memory stays free, so a model whose copies do not all fit gets the node in
its first layers and the upstream nodes in the others (the switch is off by default).

## Attribution

The idea of fusing the norm, the low-rank gate and the stream mix of a hyper-connection layer comes
from Basalt (MIT), and so does the idea of a residual stream kept in 16 bits between the kernels of a
prompt, and the idea of folding the weighted sum of the experts into the next read of the streams
(`localai.ffn.post`), and the idea of reading the streams for the next mix in the pass that writes them (the hc link).
No code of it is used. The tensor-core kernel of `localai.moe.fp4` and the sort of its routes
are a port of NInfer (Apache-2.0); the two derived files keep the licence header and say what was
changed. See `THIRD_PARTY_NOTICES.md`.
