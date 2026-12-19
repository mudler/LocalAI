# llama.cpp bump to d01252fb5 (task LAI-1)

State 2026-12-19: one bump commit on top of current mudler/LocalAI master (`76522a5976c68f30c218b30e07a04e76e1835845`).

- `Makefile`: `LLAMA_VERSION` = `d01252fb5e5a67f1536cf58ee79f45c1c01a7a66` (ggml-org/llama.cpp master tip at the time, "mtmd : use BF16 accumulation in the muse-glimmer graph (#35195)").
- Patches: all 75 apply in order (`0001` to `0140`), 0 rejected, none dropped. Re-ported against the new pin:
  - `0003`, `0004`: upstream replaced `server_queue::pop_deferred_task` with `pop_deferred_tasks` (all deferred tasks move to the front, the ones that cannot start are deferred again). The priority order (0003) and the paged admission order (0004) are now a stable sort of the deferred queue before that move.
  - `0015`, `0121`: hunk context of `ggml_cuda_should_use_mmq_few` changed (upstream `max_ncols` for MXFP4); 0121 wraps the existing `max_ncols` for `MUL_MAT_ID`.
  - `0080`: re-ported earlier (`moe_cache_fit`); one hunk moved before two others because upstream reordered `llama-moe-cache.cpp`.
  - New `0141-moshi-kv-cache-include.patch`: `src/models/moshi.cpp` (new upstream model) does `new llama_kv_cache` without including `llama-kv-cache.h`, so libllama does not compile at the pin; the patch adds the include.
  - `0024`, `0025`: keep only the switch headers; the kernel changes are upstream (ggml-org/llama.cpp#33019).
- `grpc-server.cpp`: `server_prompt_cache_disk_compat` takes `(params, id_tgt, id_dft)`; the disk cache `manifest.json` is written after `load_model()`.
- `PATCHES.md`: pin, patch count (76, through `0141`), row for 0141.

## CUDA build check

- Device: `thor:gpu0` (NVIDIA Thor, arm64), tree extracted to `/tmp`, ccache on `/workspace/ccache`, built from exactly this commit's `backend/cpp` tree.
- CUDA 13.0, nvcc 13.0.88 (Ubuntu 24.04 sbsa repo); gRPC v1.65.0 as in `.docker/install-base-deps.sh` in `/opt/grpc`.
- `make grpc-server BUILD_TYPE=cublas NATIVE=false` with `-DGGML_CUDA=ON`, `-DCMAKE_CUDA_ARCHITECTURES=110`, `-DCMAKE_CXX_STANDARD_INCLUDE_DIRECTORIES=/opt/grpc/include`: `BUILD_CLEAN_OK`, `grpc-server` linked (164 MB, 157 MiB), `git rev-parse HEAD` of the checkout = the pin. Only warnings (const-cast in `localai-ext-ops.h`, protobuf `-Wmissing-declarations`).
- `prepare.sh` applied all 76 patches in order, no reject, then the ggml extension hooks (`check-hooks: OK`).

## NOT tested

- HIP/ROCm and Metal (never compiled), Vulkan, SYCL, CPU-only.
- Other CUDA architectures than sm_110 and other CUDA versions (12.x); x86_64.
- Any runtime test: grpc-server is linked but not started, no model loaded, no ctest.

Previous branch head: `e486dee55`.
