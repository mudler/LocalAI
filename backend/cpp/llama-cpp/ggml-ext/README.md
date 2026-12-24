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
| `cuda/` | CUDA kernels and the forward function of each operation. |
| `cpu/` | The CPU reference of each operation, one file per operation. `apply-hooks.sh` joins them into one `.inc`. |
| `builder/` | The decision and the node creation of the model graph builder. |
| `tests/` | `test-backend-ops` cases, copied in by `apply-hooks.sh --tests`. |
| `hooks/` | `hooks.sh` (the table of hook lines), `apply-hooks.sh`, `check-hooks.sh`, `test-hooks.sh` (the negative test of the other two). |

An operation is a `GGML_OP_CUSTOM` node with no function and a string id (`localai.hc.pre`). Upstream
dispatches such nodes by id: the CPU table in `ops.cpp` and the table in `ggml-cuda/internal-ops.cu`.
Our parameters sit in the `op_params` slots from `GGML_INTERNAL_OP_PARAMS` on, so the three
words of upstream's own parameters are not touched.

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
(the bonsai build removes the `patches` directory): it has none of the hook sites, and the skip is logged.

Run `check-hooks.sh` and `test-hooks.sh TREE` (the negative test: it moves an anchor, removes a hook line and
changes an arithmetic line in a scratch copy and expects failures) next to `checkseries.sh` before any push
that bumps the pin or changes the series.

## Rules of an operation

1. The builder decides; the backend answers. The builder asks the backend of the layer, through the
   proc address `ggml_backend_localai_ext_allowed`, whether it takes this node. If not, the builder
   returns before it creates a node, and the graph is the upstream graph.
2. An operation computes with the arithmetic of the upstream nodes it replaces. A test puts both in one
   graph and compares the bits (`..._EXACT` cases).
3. The operation has a CPU reference, a switch in `pkg/enginesettings/llamacpp/patches.go`, a trace
   (`LLAMA_LOCALAI_EXT_TRACE=1`) and a row in `PATCHES.md`.
4. Every call that is not plain C++ goes through a file that has an `#if` for HIP and MUSA.
   Host code uses no POSIX-only call (`setenv`, `unistd.h`).

## Attribution

The idea of fusing the norm, the low-rank gate and the stream mix of a hyper-connection layer comes
from Basalt (MIT). No code of it is used. See `THIRD_PARTY_NOTICES.md`.
