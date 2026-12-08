# llama.cpp patches

The llama-cpp backend builds the llama.cpp commit pinned in `Makefile`
(`LLAMA_VERSION`). `prepare.sh` applies every `patches/*.patch` file to that
checkout, in name order, before the build. A patch that does not apply stops
the build, so a llama.cpp bump fails loudly on the bump pull request.

This file is for the maintainer who bumps llama.cpp and has to keep the
patches alive. Other files in `patches/` are not applied.

## Patch headers

Every patch file starts with an author block, then a blank line, then the
description. `patch` ignores all of it.

- A patch we wrote: `Author: Ettore Di Giacinto <mudler@localai.io>`.
- A backport of an upstream pull request: `Upstream-Author:` (every commit
  author of the pull request, with the GitHub login), `Upstream-PR:` (the
  URL) and, because we rebased, trimmed or changed it, `Adapted-by:` with our
  name and what we changed. The original author is always listed, and so are
  we when we reworked it.

## The patches

| Patch | What it does |
|---|---|
| `0001-add-server-task-type-score.patch` | The `SERVER_TASK_TYPE_SCORE` task (log-probabilities of candidate continuations), used by the `Score` RPC. |
| `0002-paged-serving.patch` | Hooks of the paged serving mode: admission, preemption, resume by recompute, the decode-first prefill budget, prefix sharing between live slots, and load-adaptive drafting. |
| `0003-server-request-priority.patch` | Backport of ggml-org/llama.cpp#32219: `server_task::priority` and the deferred-queue pick by priority. Drop it when the pin contains #32219. |
| `0004-paged-admission-order.patch` | Order of waiting requests (class with aging, uncached tokens, arrival) at the deferred queue, the admission wait and the prompt fill; the per-request prefill cap; idle-slot eviction least recently used first with save and tail trim; lazy idle-slot save. |
| `0005-grammar-repetition-limit.patch` | The limit of the GBNF repetition check in `src/llama-grammar.cpp` comes from `LLAMA_GRAMMAR_MAX_REPETITION` when it is set to a positive number (upstream: a fixed 2000). `grpc-server.cpp` sets it from the `grammar_max_repetition` option, 100000 by default (`grammar_engine.h`). Drop it when the pin can configure the limit (ggml-org/llama.cpp#20867 and the PRs linked there). |
| `0006-server-prompt-cache-disk.patch` | Backport of ggml-org/llama.cpp#32303 (open): a disk tier under the RAM prompt cache, `cache_disk_path` and `cache_disk_max_size_mib`. Rebased on the pin (`server_prompt::lora` instead of `lora_changed`; the startup lora config is `server_prompt_cache::lora_disk`). Tests, README and the Python test of the pull request are left out. Drop it when the pin contains #32303. |
| `0007-prompt-cache-disk-localai.patch` | LocalAI hooks on 0006: cache namespaces (a salt in the prefix hash chain), zero-retention prompts kept off disk, the writer thread, the bounded save on unload, retention (ttl, namespace quota), free-space watermarks, the read-or-recompute gate and fewer checkpoints per file. See "Disk prompt cache" below. |
| `0008-llguidance-template-grammars.patch` | The grammars llama.cpp generates (chat-template tool calls, a response format next to tools) run on llguidance when `common_params_sampling::grammar_llguidance` is set: the GBNF is translated to llguidance Lark at sampler creation, the lazy triggers are kept, and the request falls back to GBNF when translation, compilation or llguidance fails, or when llguidance rejects a sampled token that GBNF accepts. `grpc-server.cpp` sets the field when `grammar_engine` is `llguidance` (`template_grammars_on_llguidance`, `grammar_engine.h`). Rules below. |
| `0010-cuda-mmq-stream-k-column-order.patch` | Backport of ggml-org/llama.cpp#32921 (open): MMQ stream-k walks the column tiles outermost when a block gets several tiles (NVIDIA, dense, J == 128), so blocks that read the same rows of x share them in L2. Test cases left out. Drop it when the pin contains #32921. On by default only on GB10 (DGX Spark); `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER=0`, or the model option `localai_mmq_stream_k_order:false`, runs the upstream code everywhere, and `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER=1`, or `localai_mmq_stream_k_order:true`, runs it on every NVIDIA GPU. Rules below. |
| `0011-gemma4-thinking-off-after-tool.patch` | Gemma 4 with thinking off: after a tool result the template adds no generation prompt, so nothing closes the thought channel and the answer was parsed as reasoning (LocalAI #13613). `common/parsers/gemma4.cpp` appends the empty closed channel (`<\|channel>thought\n<channel\|>`) there, as the template does for a new model turn. Thinking on is unchanged. `gemma4_thinking_check.cpp` checks it against the template of the tree (ctest and `llg-template-check.sh`). Drop it when the pin does the same. |
| `0012-cuda-fa-mma-ncols2-head-padding.patch` | Backport of ggml-org/llama.cpp#31641 (open): from 32 tokens up, the MMA flash attention kernel picks the `ncols2` that pads the GQA ratio least (ratios 5, 6, 9, 12). Test cases left out. Drop it when the pin contains #31641. On by default only on GB10 (DGX Spark); `LLAMA_LOCALAI_FA_NCOLS2=0`, or the model option `localai_fa_ncols2:false`, runs the upstream code everywhere, and `LLAMA_LOCALAI_FA_NCOLS2=1`, or `localai_fa_ncols2:true`, runs it on every NVIDIA GPU. Rules below. |
| `0014-cuda-mmvq-pdl-weight-staging.patch` | CUDA, Hopper and newer: the quantized mat-vec kernel (MMVQ) prefetches its weight rows into L2 before it waits for the previous kernel (PDL), and lets the next kernel launch once it has read its inputs. Weights only, bit-identical results. New header plus small hooks; `LLAMA_LOCALAI_PDL_STAGE=0`, or the model option `localai_pdl_stage:false`, runs the upstream code. Rules below. |
| `0015-cuda-mmq-few-start.patch` | CUDA: the number of src1 columns (2 to 8 decoding sequences, a speculative verify window) where few-row MMQ takes over from the mat-vec kernel, per GPU, where it measured faster. NVIDIA Thor: `MUL_MAT` Q4_K from 2 columns and Q8_0 from 4, `MUL_MAT_ID` Q8_0 from 6 tokens (earlier than upstream). GB10: `MUL_MAT` from 3 columns (upstream 2). Other GPUs keep the upstream start. New header plus one hook in `mmq-few.cu`; `LLAMA_LOCALAI_MMQ_FEW_START=0`, or the model option `localai_mmq_few_start:false`, runs the upstream start. Rules below. |
| `0016-cuda-mmvq-moe-group-small.patch` | CUDA: `MUL_MAT_ID` with 2 to 8 tokens on the MMVQ path reads each expert once for all tokens routed to it. On by default only for MXFP4 and Q5_0 experts on GB10 (DGX Spark), where it measured faster; `LLAMA_LOCALAI_MOE_GROUP_SMALL=0`, or the model option `localai_moe_group_small:false`, runs the upstream code everywhere, and `LLAMA_LOCALAI_MOE_GROUP_SMALL=1`, or `localai_moe_group_small:true`, runs it for every supported type. Rules below. |
| `0017-spec-adaptive-draft.patch` | Speculative drafting decided while serving (`draft_policy.h`). `common_params::spec_auto` (`--spec-auto`): per number of decoding streams, plain decoding, drafts of the limit or drafts of half the limit, whichever measured fastest. `common_params::spec_adaptive` (`--spec-adaptive`): always draft, a length per slot from the measured acceptance and step time. Both off in `common.h`; LocalAI picks with the model option `spec_mode` (default `auto`). Rules below. |
| `0018-spec-draft-vocab-list.patch` | Backport of ggml-org/llama.cpp#31031 (open): `--spec-draft-vocab FNAME` makes the draft context score only the token ids of a list (and the end-of-generation ids) with a copy of those rows of the LM head; the target still verifies every token over the full vocabulary. `scripts/build-draft-vocab.py` builds a list from a corpus. Test, documentation page and README lines of the pull request left out. Drop it when the pin contains #31031. |
| `0019-spec-draft-vocab-auto.patch` | Draft vocabulary trim without a list file: `common_params_speculative_draft::vocab_trim` (a shortlist of the control and end-of-generation tokens plus the lowest ids) and `vocab_auto` (the size from the vocabulary, and a run-time choice between the shortlist and the full head from the measured tokens per second). Model option `spec_vocab_trim` (`auto`, `off`, a size or a list file), `--spec-draft-vocab` also takes `auto` and a number. Rules below. |
| `0020-drop-page-cache-after-load.patch` | Linux, GPU that shares memory with the CPU (CUDA or Vulkan integrated GPU: GB10, Thor, Orin): the loader reads the weights with `read()` and the kernel keeps the whole file in the page cache next to the device copy. `load_all_data()` now drops each tensor's cached pages right after the copy, and the whole file once at the end (`posix_fadvise` with `POSIX_FADV_DONTNEED`). New header plus three hooks; `LLAMA_LOCALAI_DROP_PAGE_CACHE=0`, or the model option `localai_drop_page_cache:false`, runs the upstream loader. Related: ggml-org/llama.cpp#32992 (open). Rules below. |
| `0021-fast-sample-top-k.patch` | Sampling without the full candidate array: a greedy sampler chain takes the argmax of the logits row, and a chain whose first effective sampler is top-k (the default server chain, the drafters' samplers) gets the k largest logits straight from the row. The sampled tokens are the upstream ones (ties and NaN fall back). New header plus small hooks in `common/sampling.cpp`; `LLAMA_LOCALAI_FAST_SAMPLE=0`, or the model option `localai_fast_sample:false`, runs the upstream code. Rules below. |
| `0022-graph-arenas-per-topology.patch` | Backport of ggml-org/llama.cpp#31156 (open): the context keeps the graphs of up to 16 to 64 ubatch shapes instead of two, and a decode or speculative verify ubatch smaller than `n_ubatch` gets a scheduler of its own that shares the compute buffers of the main one, so its graph, splits and CUDA graph are reused when the number of streams or drafted tokens changes. Test cases of the pull request left out. `LLAMA_LOCALAI_GRAPH_ARENAS=0`, or the model option `localai_graph_arenas:false`, keeps two graphs on the main scheduler. Drop it when the pin contains #31156. Rules below. |
| `0023-cuda-mmvq-small-k-row-bounds.patch` | The row-bounds fix of ggml-org/llama.cpp#33019 (open), without its speed change: the single-token quantized mat-vec kernel guards a partial last row block with the row count, not with the output column stride, so `MUL_MAT_ID` no longer writes into the next expert's output or past the buffer. No switch. Drop it when the pin contains a fix. Rules below. |
| `0024-cuda-mmvq-split-gate-weights.patch` | The gate/up read split of ggml-org/llama.cpp#33019 (open): with short rows (`small_k`) the fused mat-vec kernel reads the gate weights in a loop of their own. Bit-identical. Runs by default on NVIDIA Thor only (compute capability 11.0, shared memory); `LLAMA_LOCALAI_SPLIT_GATE=0` or the model option `localai_split_gate:false` turns it off, `LLAMA_LOCALAI_SPLIT_GATE=1` or `localai_split_gate:true` turns it on for every GPU that has the kernel. Thor decode 3% to 4% faster, no change on GB10; the discrete-GPU numbers are the pull request's, not measured by LocalAI. | Drop when the pin contains #33019. |
| `0025-cuda-mmvq-small-k-inclusive.patch` | The `<=` cutoff of the first revision of #33019: rows exactly at the short-row limit also take the `small_k` mat-vec kernel. Bit-identical. Needs 0023. Runs by default on NVIDIA Thor only; `LLAMA_LOCALAI_SMALL_K_INCLUSIVE=0` or the model option `localai_small_k_inclusive:false` turns it off, `LLAMA_LOCALAI_SMALL_K_INCLUSIVE=1` or `localai_small_k_inclusive:true` turns it on for every GPU that has the kernel. Thor decode up to 18% faster, 1% to 3% slower on GB10. | Drop when upstream takes the same cutoff, or the pin retunes it for Thor. |
| `0040-hip-rdna35-q6k-mmq.patch` | HIP on RDNA3.5 (gfx115x): Q6_K matrix multiplications with 257 to 512 columns run on MMQ instead of dequantize + hipBLAS. `LLAMA_LOCALAI_RDNA35_Q6K_MMQ=0`, or the model option `localai_rdna35_q6k_mmq:false`, runs the upstream code. Rules below. |
| `0041-hip-rdna35-fa-wmma-nogqa.patch` | HIP on RDNA3.5: prompt flash attention for models without GQA runs on the WMMA kernel instead of the tile kernel. `LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA=0`, or the model option `localai_rdna35_fa_wmma_nogqa:false`, runs the upstream code. Rules below. |
| `0060-fit-report.patch` | A record of what the memory fit (`--fit`, `common/fit.cpp`) decided: status, the reason when it gave up, `n_gpu_layers` and the context before and after, in `common_params::localai_fit`. `grpc-server.cpp` returns it with the load result (`fit_report.h`). Changes no decision. Rules below. |
| `0061-fit-auto.patch` | fit_stream, the host-memory part of the memory fit: sizes the MoE cache from the GPU memory the fit left free, and when the host weights do not fit in the available RAM, loads them from the mapped file (mmap, no repack, no pinned host buffer) with random access advice and expert-keyed read-ahead instead of running out of memory. Model option `fit_stream` (auto by default), `LLAMA_LOCALAI_FIT_STREAM`. Rules below. |
| `0070-metal-moe-fewrow.patch` | Metal: below 32 tokens, the tokens routed to the same expert share one read of its Q8_0 weights in `MUL_MAT_ID` (speculative verify windows, several decoding sequences). New kernel and dispatch files plus small hooks; `LLAMA_LOCALAI_METAL_MOE_FEWROW=0`, or the model option `localai_metal_moe_fewrow:false`, runs the upstream code. Rules below. |
| `0071-metal-fa-gqa-rows.patch` | Metal: single-token decode flash attention over a long KV reads and dequantizes each K/V element once for several query heads of a GQA group (Q8_0 K/V, or F16 with head size 64 and 8 or more heads per KV head). New kernel and dispatch files plus small hooks; `LLAMA_LOCALAI_METAL_FA_GQA=0`, or the model option `localai_metal_fa_gqa:false`, runs the upstream code. Rules below. |
| `0080-moe-cache-disk-host.patch` | Backport of ggml-org/llama.cpp#33248 (open, draft), rebased on the pin: a RAM tier under the MoE expert cache. With `--moe-cache-host-mib N` (and `--moe-cache-mib`), the routed expert tensors are not loaded; the cache reads them from the GGUF files with `pread` into pinned host memory and uploads them to the device cache from there. Off (0) by default. Drop it when the pin contains #33248. See "MoE streaming backports" below. |
| `0081-mmap-readahead.patch` | Backport of ggml-org/llama.cpp#32515 (open), unmodified: on Linux the loader reads ahead each tensor it copies out of a lazily populated mapping, in 128 KiB `MADV_WILLNEED` steps. No switch. Drop it when the pin contains #32515. See "MoE streaming backports" below. |
| `0082-moe-stream-prefill.patch` | MoE streaming engine, prompt path: with the host tier of the MoE cache (0080) on, ubatches above 32 tokens no longer fault the experts in from the lazy mapping on one thread. `src/localai-moe-stream.cpp` takes their uploads from the scheduler copy callback (two hooks), reads the ranges with a pool of threads (`pread`, or direct I/O when the page cache cannot hold the experts) into two pinned staging buffers and uploads from there. Same bytes, same result. `LLAMA_LOCALAI_MOE_STREAM=0`, or the model option `localai_moe_stream:false`, runs the upstream upload and turns off 0083. Rules below. |
| `0083-moe-stream-fit-tiers.patch` | MoE streaming engine, fit: when fit_stream (0061) streams a MoE model with a GPU and a MoE cache, `common/localai-moe-stream-fit.cpp` turns on the host tier of the MoE cache instead of the plain mapping, sizes the host and device tiers from the measured memory, and raises the prompt ubatch to 4096. The decisions are in `moe_stream_policy.h`, unit tested here. Same switch as 0082. Rules below. |
| `0084-moe-stream-prompt-prefetch.patch` | MoE streaming engine, read-ahead: while a layer computes a prompt ubatch, `src/localai-moe-stream.cpp` reads experts of the next layer into one slot per expert tensor kind (the ones that layer read most, as many as the disk reads in the measured compute time, 384 MiB in all); the copy callback of the next layer copies the experts the slot holds and reads the others. fit_stream (0083) takes the slots out of the device tier. Same bytes, same result. Auto by default: on when the timing pays and the tier has room. `LLAMA_LOCALAI_MOE_PREFETCH=0`, or the model option `localai_moe_prefetch:false`, reads on demand as before; `LLAMA_LOCALAI_MOE_PREFETCH=1` (`localai_moe_prefetch:true`) reads ahead without the timing rule. Rules below. |
| `0085-warmup-prompt-batch.patch` | After the two-token warmup of `common_init_from_params`, one decode of up to 128 tokens, so the first prompt does not pay the one-time setup of a prompt batch. Skipped with an encoder, a MoE cache, streamed weights or no GPU offload. No switch of its own: the model option `warmup:false` turns the whole warmup off. Costs load time, see "Rules for 0085" below. |
| `0086-engram-fit.patch` | Compare the requested per-layer embedding placement with the upstream lazy CPU mapping before the general fit. Uses the 0061 host budget and `common_fit_measure`. Skipped when memory fitting is off; the no-allocation loader reports marked tensors. |
| `0087-moe-stream-direct-auto.patch` | MoE streaming engine, read mode: in `auto`, the prompt reader of 0082 reads a streamed model through the page cache when the free memory holds it, and uses direct I/O only when it does not. At the first read of each model file it takes MemAvailable (capped by the room under a cgroup v2 memory limit) and reads through the page cache when that is at least the file, plus the files it already reads that way, plus 4 GiB. Otherwise, or when the free memory is not known (macOS), it uses direct I/O as before. The memory budget of the fit does not change. A warning line gives the choice and the reason. `LLAMA_LOCALAI_MOE_STREAM_DIRECT=on` or `off` forces it. Same bytes, same result. Rules below. |
| `0088-igpu-own-memory.patch` | fit_stream (0061, 0083): an integrated GPU counts as unified memory (its weights charged to the RAM, the device tier capped by the RAM) only when it shares the system RAM, decided by `igpu_shares_system_ram()` in `moe_stream_policy.h` (the device's reported memory against `MemTotal`). An integrated GPU with a large BIOS carve-out is handled like a discrete GPU: a model that fits the device is not streamed, `fit_stream: off` does not refuse it. The devices of the fit are built as `llama_model_load` does (an integrated GPU only when no discrete GPU exists). No switch. Rules below. |
| `0089-moe-stream-ubatch-first.patch` | MoE streaming fit, prompt ubatch: when the device tier and the compute buffer of the 4096-token prompt ubatch do not fit, `fit_stream` lets the device tier give up to 1 GiB of the tier the fit reserved (never less than one token's experts per layer) before it halves the ubatch. `auto` (default) turns it on for Metal on Apple silicon only. `LLAMA_LOCALAI_MOE_STREAM_UBATCH_FIRST=on` or `off` forces it. The fit line says when it is on and gives the floor. Rule in `moe_stream_policy.h` (`ubatch_first_on`, `ubatch_tier_floor`, `shrink_for_over`), unit tested. Rules below. |
| `0090-localai-patch-report.patch` | ggml-cuda's backend registry hands out `ggml_backend_localai_patch_report`: per CUDA or HIP device its name, architecture, whether it is integrated, and for each switch of 0014, 0015, 0016, 0040 and 0041 whether the patch runs there, answered by the patch's own switch reader and GPU test. `grpc-server.cpp` returns it as `engine_defaults` with the load result (`patch_report.h`). Changes no decision, no switch. Rules below. |
| `0091-moe-cache-preload.patch` | MoE cache, fill at load: at the end of the warmup of `common_init_from_params`, with a MoE cache on, one batch of 512 tokens runs with usage counting on. The copy callback counts the experts each layer selects and, once a layer's experts are on the device for the batch, copies the most used ones (the slots of the group divided by its layers) into the cache, device to device. The fill reads nothing more from the model file. Same output. On by default when a MoE cache is on; no effect without one. `LLAMA_LOCALAI_MOE_CACHE_PRELOAD=0`, or the model option `localai_moe_cache_preload:false`, leaves the cache empty at load as before. Rules below. |
| `0092-cuda-mmq-fused-gate-up-iq.patch` | CUDA, MoE with IQ2 or IQ3 experts: the gate and up matmuls and the GLU of a layer run as one fused MMQ kernel for IQ2_XXS, IQ2_XS, IQ2_S, IQ3_XXS and IQ3_S, as upstream does for Q4_K, Q5_K, Q6_K, Q8_0, IQ4_XS and NVFP4. The five tile loaders take their rows through `ggml_cuda_mmq_x_row`, and `ggml_cuda_mmq_fusion_supported` lists the types. One expert sort and one activation quantization instead of two, and no GLU kernel. On GB10, Qwen3.8 Flash-Next IQ3_XXS read 3.9K and 5.8K token prompts 2.5% to 2.8% faster at ubatch 2048 and 4.0% to 4.8% at 4096; decode and streamed prompts did not change. The sum of each output is made in one block, so the last digits can differ from the unfused path. On by default on NVIDIA CUDA; `LLAMA_LOCALAI_MMQ_FUSED_IQ=0`, or the model option `localai_mmq_fused_iq:false`, runs the upstream path. Drop it when the pin fuses these types. Rules below. |

## Runtime switches

A patch that can be turned off at run time reads one `LLAMA_LOCALAI_*`
variable, once per process. Each switch can also be set per model with its
model option: `grpc-server.cpp` sets the variable from the option before it
loads the model, and keeps a variable that is already set in the environment.
The option names and variables are in `patch_switches.h` and in
`PatchSwitches` (`pkg/enginesettings/llamacpp/patches.go`), which the model
editor draws and a test keeps equal to the header. A new switch needs an entry
in both tables, its option and variable in the row of the patch above (the test
checks the row), the hint translations of the model editor and a row in the
switches table of `docs/content/models/engine-settings.md`.

An option is a bool: `true` writes `1` and `false` writes `0`. Most switches
are on when unset, so `false` is the only useful value. 0010, 0012, 0016, 0024 and 0025
are `auto` when unset (on only where they measured faster), so `true` forces
them on and `false` off. 0014 also reads `2` from the environment, which the option never writes.

After a load the backend reports what each switch does on the model's
devices (`engine_defaults`, `patch_report.h`, "Rules for 0090" below): on, off
or not used on this hardware, and who set it. A new switch needs a rule in
`report_rule_of` too (`patch_report_test` fails without one), and a CUDA or HIP
switch a line in `localai-patch-report.cu` of 0090 that asks the patch's own
code.

The model editor has a Profile choice over all the switches (`patchProfiles`
in `patches.go`): Recommended leaves every switch unset, Upstream llama.cpp
sets every switch to `false`, and any other mix reads as Custom. Both profiles
are built from the table, so a new switch is part of them.

## Upstream speed backports (0010, 0012)

These patches carry open upstream pull requests that make CUDA inference
faster, so LocalAI users get the speed before upstream merges them. They
change only ggml kernel code: no API or file format. 0010 and 0012 each have a switch (see their rules below). Each patch is
the source part of the pull request at the head commit named in its header,
regenerated against the pin; the `tests/test-backend-ops.cpp` cases of the
pull requests are left out, because LocalAI does not build that test and the
file changes on almost every bump.

LocalAI measured each one against the same tree without it (CUDA on GB10
sm_121 and Thor sm_110; `test-backend-ops` passes for MUL_MAT, MUL_MAT_ID,
FLASH_ATTN_EXT and GET_ROWS on both). Medians of at least 3 alternated runs;
decode (tg128) does not change on either device.

0009 (ggml-org/llama.cpp#33427, CUDA `kv_rows` f16 convert) is gone: the pull
request is merged and the pin contains it. Its number stays free.

| Patch | Pull request | Author's claim | LocalAI measurement |
|---|---|---|---|
| 0010 | #32921 | Up to +26% prompt processing at micro-batch 256 and 512 on GB10 (27B Q8_0). Not bit-exact with the old order. | GB10, micro-batch 256 / 512: gemma-3-27B Q4_K_M +6.5% / +13.1%, Llama-3.1-8B +4.2% / +8.8%, Qwen3-8B +2.3% / +6.7%. Thor: within noise. |
| 0012 | #31641 | 1.24x to 1.42x flash attention for GQA ratios 5 and 6 at batches of 32 to 2048. | GB10, Qwen3-14B (GQA ratio 5), `-fa 1 -ub 512`: pp512 +11.4%, pp2048 +13.4%. |

### Rules for 0010 and 0012 (GB10 only by default)

Published runs show that both changes lose in some cases on discrete NVIDIA
cards, and LocalAI has no discrete card to check. So each has a runtime switch,
read once: unset = on for GB10 only, `0` = upstream everywhere, `1` = on for
every NVIDIA GPU.

| Patch | Variable | Model option | New file |
|---|---|---|---|
| 0010 | `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER` | `localai_mmq_stream_k_order` | `ggml/src/ggml-cuda/localai-mmq-stream-k-order.cuh` |
| 0012 | `LLAMA_LOCALAI_FA_NCOLS2` | `localai_fa_ncols2` | `ggml/src/ggml-cuda/localai-fa-ncols2.cuh` |

Other unified-memory NVIDIA GPUs stay off: on Thor 0010 was within noise and
LocalAI has no gain measured there for 0012.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| O1 | `localai_mmq_stream_k_order_enabled(cc)` in the `iter_order` condition of `launch_mul_mat_q` (`mmq.cuh`) | Off: `iter_order` is `IWZJ`, the upstream order. The host picks the kernel at launch; the order stays a template parameter, so the tile decode has no new runtime branch (the pull request reports that one slowed a kernel by up to 8%). |
| O2 | `#include "localai-mmq-stream-k-order.cuh"` in `mmq.cuh` | The switch. |
| N1 | `localai_fa_ncols2_enabled(cc)` in `ggml_cuda_flash_attn_ext_mma_f16_get_ncols2` (`fattn.cu`) | Off: the added rule is skipped and `ncols2` is the upstream one. |
| N2 | `#include "localai-fa-ncols2.cuh"` above that function | The switch. |

With the switch off, 0010 walks the tiles in the upstream order with the same
arithmetic, but the kernel source is the pull request's: the tile index decode
is a template function, the kernels take one more argument, and the stream-k
fixup kernel picks the order with a runtime branch outside the tile loop.

Upstream invariants they rely on: `iter_order` of the pull request is the only
thing that selects the new tile order, and `ncols2` is chosen on the host by
that one function.

Published reports for discrete cards (upstream authors and reviewers; **not
measured by LocalAI**):

- 0010, [#32921 comment of 2026-11-27](https://github.com/ggml-org/llama.cpp/pull/32921#issuecomment-7222396675),
  head 5bc67fe5d (the code carried here) against b12680, LLaMA 3 8B, pp8192,
  micro-batch 128 to 2048. RTX 4090 at micro-batch 128: Q4_0 0.65x, IQ3_S mix
  0.84x, IQ3_S and Q5_1 0.85x. RTX 5090 at micro-batch 128: Q4_0 0.89x, Q4_1
  0.92x. Some cells gain (RTX 5090 IQ4_XS 1.26x, RTX 4090 Q5_0 1.12x, both at
  micro-batch 128) and most are within a few percent. The reviewer calls the
  changes small and inconsistent. An earlier table in the thread was withdrawn
  by its author and is not used here. The pull request author then
  [suggested enabling it only for GB10](https://github.com/ggml-org/llama.cpp/pull/32921#issuecomment-7282492472).
- 0012, [#31641 comment of 2026-11-28](https://github.com/ggml-org/llama.cpp/pull/31641#issuecomment-7238649073),
  by the author, head 1d54320b0 (the code carried here): `test-backend-ops -o
  FLASH_ATTN_EXT` passes on an RTX 3070 Ti, but some cases are slower than
  master, down to about half the speed on split streams with masked tails at
  batch 40 and 48; a causal mask at batch 2040 and ratios 5 and 6 at batch 33
  and 40 lose too. The comment does not say how GB10 behaves in those cases,
  and LocalAI has not measured them on GB10 either.

Measured and not carried (do not add them back without new numbers):

- ggml-org/llama.cpp#33351 (MMQ MoE force_tiling): on Thor, gpt-oss-20b
  MXFP4 prompt processing is 3.6% to 4.3% slower (an MoE Q8_0 model gains
  1% to 2%). GB10 (the baseline, rechecked 2026-12-02, `llama-bench -p 512,2048`
  and `llama-batched-bench`, switch off against on, 4 alternated rounds, medians,
  spread 0.5% to 3%): gpt-oss-20b MXFP4 -0.7% (pp512 and pp2048), OLMoE Q4_K_M
  +1.2% and -1.3%, OLMoE Q8_0 +0.5% and +0.4%; the dense Qwen3-8B Q4_K_M, which
  the change does not touch, moves by +1.6% and -0.2%, so the noise floor is
  about 1.5%. No gain on either device, so it stays out.
- ggml-org/llama.cpp#31022 (Vulkan `mul_mat_vecq` dequant hoist): on Strix
  Halo (RADV gfx1151), Qwen3-8B Q4_K_M decode with 8 sequences is 6% to 8%
  slower; single-stream decode is unchanged.
- Segmented CUDA graph capture: already upstream (ggml-org/llama.cpp#30804,
  `GGML_CUDA_GRAPH_CHUNK_SIZE`, 512 nodes by default), so there is nothing to
  backport. Other chunk sizes on GB10, Ornith-1.5-35B-A3B with `draft-mtp`,
  1 stream, 2 alternated rounds against 512: no chunking (`0`) +1.4%, 1024
  +1.5%, outputs identical. Within noise, so the default stays. (A run with
  256 measured 43.7 tok/s for the 512 arm against about 50 in every other run,
  so it is not used.)
- ggml-org/llama.cpp#33426 (CUDA: quantize the RMSNorm + MUL and SwiGLU
  outputs into scheduler scratch, an open draft that needs #31898, which the pin
  has; the pull request has no speed numbers). It applies to the pin; the hunks
  that touch `mmvq.cu` need a hand re-port once 0014 and 0016 are in. LocalAI
  built the whole pull request at head c5a039e1 and each of its parts behind a
  temporary switch (RMSNorm to MMVQ, RMSNorm to MMQ, SwiGLU to MMQ; the NVFP4
  SwiGLU part has no model to run on Thor or GB10 here) and measured them against
  the same tree without it on Thor (sm_110a, `llama-bench -p 512,2048 -n 128` and
  `llama-batched-bench` with 1, 2, 4 and 8 sequences, medians of 3 alternated
  runs). Everything is inside the run-to-run noise (about 1%): Qwen3-8B Q4_K_M
  pp512 +0.1%, pp2048 -0.9%, tg128 -0.2%, 8-sequence decode +0.9%; gpt-oss-20b
  MXFP4 pp512 +0.4%, pp2048 -1.6%, tg128 -0.6%; Ornith-1.5-35B-A3B Q8_0 pp512
  -0.1%, pp2048 -0.8%, tg128 +0.3%. Each part alone on Qwen3-8B is within +-1%
  as well. On GB10 (sm_121a, same runs) it is flat to slightly slower: Qwen3-8B
  pp512 -0.5%, pp2048 -2.5%, tg128 -0.2%; gpt-oss-20b pp512 +1.6%, pp2048 -4.5%,
  tg128 -0.2%; Ornith pp512 -0.3%, pp2048 -1.2%, tg128 +1.0%. It is exact:
  `test-backend-ops` passes on GB10 for MUL_MAT (2815), MUL_MAT_ID (1097),
  RMS_NORM (121) and the pull request's own scheduler-prequantize cases (17), and
  greedy output is byte-identical to the tree without it for all three models
  with the whole pull request and with each part. The saved F32 write and quantize launch are small next to the weight
  traffic on a 273 GB/s part. #30489 (the SwiGLU to MMQ part alone, +1.0% to
  +1.8% pp2048 on an RTX 4090, decode unchanged) is the same path as the SwiGLU
  part measured here, so it is not carried either. Probe: look for
  `add_scratch` users in `ggml/src/ggml-cuda/ggml-cuda.cu` once the pull
  request is split and merged; re-measure on a discrete GPU first.

- Lean MTP prefill (the `qwen35` and `qwen35moe` MTP draft graphs keep only
  the output rows after the MTP attention; 12 lines in each of
  `src/models/qwen35.cpp` and `qwen35moe.cpp`, the same crop the
  `nemotron_h_moe`, `qwen3next` and `glm5-next` MTP graphs already do): it is
  exact (identical greedy text, draft counts and acceptance with and without
  it), but it is not measurably faster. On Thor, Ornith-1.5-35B-A3B Q8_0 with
  `draft-mtp`, time to first token for 2K, 8K and 32K prompts is 1.0%, 0.3% and
  0.3% lower, inside the 1.5% spread between server launches (6 runs each,
  two launches per setting). MTP adds about 8% to the time to first token
  there; the FFN of the MTP layer is only a small part of that. Qwen3-8B
  (no MTP graph) is unchanged. GB10 (the baseline, 2026-12-02, same model,
  10 runs per setting over two launches each, alternated): time to first token
  is 1.8%, 1.7% and 1.9% lower at 2K, 8K and 32K prompts (1183 vs 1204 ms,
  4637 vs 4717 ms, 19.70 vs 20.08 s; the launches of a setting differ by under
  0.6%), with identical greedy text and draft counts. MTP adds 6% to the time
  to first token there. Under the 2% bar for carrying it.
- Merged projection weights for Inkling 2 (q, k, v, gate, relative bias and
  sink weights of a layer share one input, so one matmul could do the work of
  up to six): with a prototype that copies the weights into one tensor per
  group (+635 MiB), Thor decode is +2.8% (`-n 128`) and +1.6% at 4 and 8
  sequences, prompt processing +0.3%; Strix (Vulkan) is within noise. Prompt
  batches are not bit-exact (the greedy text differs from the first token on
  with the default micro-batch; decode one token at a time is identical).
  A version without the copy needs the loader to allocate the weights of a
  group as one tensor and the originals as views: on CUDA, quantized tensors
  are padded at the end to 512 columns, so separately allocated weights are
  never adjacent, and a loader change (a group allocation, mmap and the
  repacked and split buffer types left out) is well over the size a LocalAI
  patch should have. Not worth it for the gain.
- A multi-column quantized mat-vec kernel for 2 to 8 src1 columns (one warp
  owns 1, 2 or 4 whole rows, decodes each Q4_K, Q6_K, Q8_0 or MXFP4 weight
  block once for all columns, and reads the q8_1 activations from a second,
  interleaved copy or from the upstream layout). It passes
  `test-backend-ops -o MUL_MAT` on GB10 and Thor, and with 4 rows per warp it
  is 15% to 35% faster than upstream MMVQ in isolation for Q4_K, Q8_0 and
  MXFP4 at 2 to 8 columns. But few-row MMQ is faster still wherever it runs
  (Q4_K and Q8_0 rows with a multiple of 256 values), Q6_K is slower, and
  output heads at 2 and 3 columns are slower. End to end it lost: gpt-oss-20b
  (Q8_0 K=2880, which few-row MMQ cannot take) decoded 1.0% to 4.7% slower at
  2 to 8 streams on GB10, and 1.6% to 2.3% slower at 2 to 4 streams on Thor
  (0.5% to 1.7% faster at 6 and 8). Not carried; the Thor part of the idea
  is 0015 (few-row MMQ from 2 columns).
- Speculative-decoding extras from the engine surveys, checked against the
  pin and not carried (2026-12):
  - Verify rows shared across slots by draft confidence (Basalt: 2,035 to
    2,621 tokens per second at 64 slots). 0017 already does this: it picks
    the draft length of every slot jointly, by greedy marginal gain of
    expected accepted tokens per unit of step time, from the acceptance of
    each draft position of each slot and the calibrated probabilities of the
    drafter, so the rows of the verify window go to the slots whose drafts
    are most likely accepted. There is no second allocator to add.
  - Position-keyed random numbers and coupled draft sampling (so sampled
    output does not depend on whether drafting is on). At the pin,
    `common_sampler_sample_and_accept_n` draws once per emitted token from
    the slot's own stream, as plain decoding does, and the rejection
    sampler (`common_sampler_sample_and_accept_n_rejection`, used with
    probabilistic drafts) takes its extra draws from the sampler's own
    stream too ("so they stay independent of what was drafted"). It is exact
    in distribution; making each emitted token use the same random number
    with and without drafting needs the drafter to sample with the same
    numbers and a change of both samplers, which is not a small hook. It is
    a quality-of-service property with no speed gain.
  - Replay-based rollback of the recurrent layers instead of one state
    snapshot per draft token. The pin has it: `rs_replay` in
    `src/llama-context.cpp` is on for the Qwen3.5 and Qwen3.6 families
    (Gated DeltaNet), Kimi and GLM-5-Next: one state plus the inputs of the
    last micro-batch (`llama_memory_recurrent` with `rs_replay`), and the
    GDN op replays the kept tokens. Nothing to carry.
  - Prompt cache retention by decayed hit frequency (the buun fork's "DF2":
    evict by decayed frequency instead of least recently used, reuse credit
    only for 256 or more shared tokens). Not built; the design, for whoever
    picks it up. The RAM tier (`server_prompt_cache`, `pop_oldest()` in
    `server-slot-sched.cpp`) is a list in least-recently-used order, and a
    restore (`load()`) erases the entry from the list: the prompt moves to the
    slot and is saved again, as a new entry, when the slot is evicted. So an
    entry has no hit history to decay. A frequency policy therefore needs
    (1) a counter and a time stamp carried in `server_prompt` through restore
    and save, increased in `load()` only when `lcp` is at least
    `paged_min_attach` (256) tokens, (2) a victim choice in `pop_oldest()` and
    `alloc()` by the lowest `hits * 2^(-age / half_life)` per MiB, ties to the
    oldest, (3) the same score for the disk tier's quota order
    (`quota_evictions` in `prompt_cache_policy.h`, which is the part with unit
    tests: it takes sizes in eviction order, so the change is the order the
    caller passes). It only beats LRU when the workload has a hot set (a long
    system prompt or a few conversations that return) next to a stream of
    one-shot prompts larger than the cache; LRU already keeps the hot set when
    it returns more often than the cache turns over. The measurement needs a
    replayed multi-conversation trace with a cache a fraction of the trace;
    none exists yet, so there is no number and no patch.

- Expert weighted sum fused into the MoE down projection (Basalt, claim 2% to 4%):
  the pin already fuses the router-weight multiply and the sum over the experts
  into one kernel (`moe-weighted-reduction.cu`, fixed expert order, exact). On
  Thor, gpt-oss-20b MXFP4 decode with that kernel disabled (all three pairs,
  `-n 128`) is 56.7, 57.3, 57.2 t/s against 57.3, 57.4, 57.2 with it: the whole
  fusion is worth 0% to 0.9%, so folding what is left into the down kernel cannot
  reach 2%. It would also need a sum across the blocks of the down kernel (atomics,
  a different summation order, so not exact). Not carried.
- Wide prefill chunks when the server is idle (TensorFold, claim +15% to +23%):
  the physical batch (`n_ubatch`) is fixed when the context is created, so a
  server hook cannot widen it later; the idle case is the default batch. The
  gain is real on Thor and is carried as a default of LocalAI's hardware
  defaults (`core/config/hardware_defaults.go`, Thor now gets 2048 like GB10;
  since 2026-12-02 only GPUs that share the system memory get it),
  not as a llama.cpp patch. `llama-bench -fa 1 -p 4096`, 4 repeats, ub = b:
  gpt-oss-20b MXFP4 1714 (512), 1994 (1024), 2118 (2048), 2038 (4096) t/s;
  Qwen3-8B Q4_K_M 1230, 1290, 1261, 1207 t/s. So 2048 is +23.6% and +2.5%, and
  4096 is slower than 2048 for both.

- Prompt checkpoints kept in device memory on integrated GPUs (TensorFold, claim
  +1.6% to +2.1% on prompt-cache-heavy work): the server's checkpoint holds only
  the partial state (`LLAMA_STATE_SEQ_FLAGS_PARTIAL_ONLY`), 62.8 MiB for
  Ornith-1.5-35B-A3B Q8_0, copied to a host vector. With timing around
  `update_tgt`/`update_dft` in `create_checkpoint()`, the two checkpoints of a
  request (near the end of the prompt) took 0.4 to 0.5 s on Thor against a prompt
  time of 5.5 s (7K tokens), 11.4 s (14K) and 16.6 s (20K), that is 7%, 3.7% and
  2.8%; on GB10 0.26 to 0.30 s against 3.4 to 3.8 s, 7.0 s and 10.1 s (7.5%, 4.0%
  and 2.6%). Almost all of it is the wait for the GPU work of the ubatch before it
  (the state read synchronizes the stream), which a device-side copy would also
  wait for; the copy of 63 MiB itself is a few milliseconds (under 0.1% of the
  prompt time). A device-resident store would need a new state API in the KV and
  recurrent memory code and a second path in the disk tier (0006, 0007) for under
  0.1%. Not carried.
- ggml-org/llama.cpp#31802 (open draft, head b2b08877), fused quantized-KV
  flash attention: measured, not carried. On GB10 with a unified KV cache and
  q8_0 K and V, prompt processing at one stream was 5% to 19% slower from 32K
  to 128K context, and decode was unchanged. f16 was unaffected in prompt
  processing. Gains appeared only in single cells with q4_0 (prompt +7% at 4
  streams) and q8_0 without a unified cache (decode +5% at 4 streams). The
  `FLASH_ATTN_EXT` tests passed and sequential output was identical. Measure
  again if the pull request changes substantially.

Rules for each bump:

1. Check each pull request: `gh pr view N -R ggml-org/llama.cpp --json
   state,mergeCommit`. When it is merged, check that the pin contains the
   merge commit (`git merge-base --is-ancestor <mergeCommit> <pin>` in a
   llama.cpp clone) and delete the patch in the bump pull request.
   `upstream-watch.sh` probes for each one too (run it on the unpatched
   pin); a probe can miss a pull request that changed before it merged, so
   `gh` is the check that counts.
2. When the pull request is closed without a merge, delete the patch.
3. When a patch stops applying, rebase it on the pin from the pull request's
   current head (`gh pr diff N`) and regenerate it with `git diff` from a
   checkout of the pin with 0001 to the previous patch applied. If the
   rebase is not simple, delete the patch: it is an optimisation, and the
   bump must not wait for it.
4. Keep the header of the patch: the pull request number, the head commit
   it was taken from, and the drop condition.

0010 and 0012 touch only `ggml/src/ggml-cuda/`. `prepare.sh` still
applies every patch for every build, so a patch that stops applying fails
all builds of the bump, CPU included: drop or rebase it rather than hold the
bump.

### Test cases of the Metal patches

The `test-backend-ops` cases of 0070 and 0071 live in `patches/tests/`, not
in the applied patches: `tests/test-backend-ops.cpp` changes on almost every
llama.cpp bump, and LocalAI does not build it, so a stale test hunk would
fail the bump for nothing. To check a patch on a Mac after a bump, apply the
patches as `prepare.sh` does, then `patch -p1 < patches/tests/<file>.diff`,
build `test-backend-ops` with Metal and run `-o MUL_MAT_ID` and
`-o FLASH_ATTN_EXT`. 0071 depends on the layout of the vec reduce buffer and
the pad buffer order: a change there builds fine but gives wrong results, so
run these tests after every bump that touches `ggml-metal-ops.cpp`.

## MoE streaming backports (0080, 0081)

These two patches are the base of the MoE expert streaming work: running an
MoE model whose experts do not fit in RAM and VRAM by reading the experts
from the SSD as the router selects them. Both are the diffs of open upstream
pull requests, so a bump refreshes them mechanically. They are
larger than the 30-line rule for LocalAI patches because they are not
LocalAI code: do not edit them beyond what a rebase needs. An adaptation that cannot be avoided goes in a
separate small fix-up patch after them.

| Patch | Pull request | Head commit | Files (lines added / removed) |
|---|---|---|---|
| 0080 | #33248 `llama_moe_cache: add disk-backed host cache` | `f2c2b94e6e` | `src/llama-moe-cache.cpp` 299/17, `src/llama-mmap.cpp` 128/0, `src/llama-model.cpp` 44/0, `src/llama-model.h` 11/0, `common/arg.cpp` 13/0, `src/llama-model-loader.{h,cpp}` 7/6, small lines in `common/common.{h,cpp}`, `common/speculative.cpp`, `include/llama.h`, `docs/moe-cache.md`; tests `test-arg-parser.cpp`, `test-llama-archs.cpp`, `test-llama-mmap.cpp` 93/7 |
| 0081 | #32515 `llama : read ahead offloaded tensors when the mapping is not populated` | `540ab0953d` | `src/llama-mmap.cpp` 12/4, `src/llama-model-loader.cpp` 6/0 |

0080 is rebased, not byte-identical to the pull request: the pin added a
`pos_invariant` argument to `get_model` in `tests/test-llama-archs.cpp`, so
the new argument of the pull request now follows it.

What 0080 does when `moe_cache_host_size` is above 0:

- Every routed expert tensor of a layer that the MoE cache serves becomes a
  forced-lazy tensor: it is never read at load. The model keeps the GGUF
  files open and records each expert tensor's file, offset and stride
  (`llama_model::moe_cache_source`).
- On a device-cache miss, inside the scheduler copy callback, a second
  ClassLRU plans the host tier, a pool of 6 threads reads the missing experts
  with `pread`, and the host slots are uploaded to the device slots. The
  callback waits for the reads.
- Only ubatches of 32 tokens or fewer use the slot path. Larger ubatches
  (prompt processing) upload uncached experts from the lazy mapping.
- The MoE cache needs a GPU backend; CPU-only builds compile the code and
  never use it.

With the option at 0 (the default), no tensor changes its load mode and the
upstream path runs. The model option `moe_cache_host_mib` sets it; fit_stream
sets it by itself when it streams a MoE model (0083).

0081 has no switch. It changes when the pages of a lazily loaded tensor are
read (ahead of the copy instead of fault by fault), not which bytes are
loaded. It applies to models that have lazy tensors and load with mmap, for
example models with a per-layer embedding table.

The parity benchmark for this work is in `bench/moe-stream/` (see its
README).

Each patch starts with an author block, then a blank line, then the
description (`patch` skips both): `Upstream-Author:` (name and GitHub
handle), `Upstream-PR:` (the pull request URL) and `Adapted-by:` (who
carries it and what was changed, or "carried as the pull request has it").
A fix-up patch of LocalAI's own starts with `Author:` instead.

Rules for each bump:

1. Check each pull request with `gh pr view N -R ggml-org/llama.cpp --json
   state,mergeCommit,headRefOid`. When it is merged and the pin contains the
   merge commit, delete the patch.
2. When the head commit has moved, take `gh pr diff N -R ggml-org/llama.cpp`,
   put the header back (pull request, head commit, drop condition) and check
   that the whole stack applies with `patch -p1` and no fuzz.
3. When it stops applying and the pull request has not moved, rebase it on
   the pin from the pull request's head, regenerate it with `git diff` from a
   checkout of the pin with the earlier patches applied, and say "rebased" in
   the header.
4. When a pull request is closed without a merge, delete its patch and the
   streaming patches that build on it, or carry a LocalAI port with a new
   header.

Upstream invariants 0080 relies on, which a bump can break even when the
diff still applies: `llama_moe_cache` keeps its ClassLRU planner and the
scheduler copy callback (`sched_copy_experts`); `llama_file` can be opened
twice on one path; the model loader keeps `TENSOR_READ_LAZY` for tensors
read on demand.

Since the bump to `aa16847d7c` the upstream MoE cache has its own reader
(`moe_cache_reader`, ggml-org/llama.cpp#33698: 8 threads, direct I/O into a
ring of pinned slots, used for the unpinned mmap'd experts when they are more
than 1.2 times the available memory) and its own pinning of the host experts
in place with `-lm auto` (#33612, #33966). Both work on the same uploads as
the host tier and the streaming engine, so three rules hold:

- `sched_copy_experts` asks the streaming engine first (`localai_moe_stream_defer`,
  0082), then the upstream reader (`upload_experts`); both are flushed at the end
  of the copy. The engine takes only the experts that are file-backed (host tier
  on); every other upload goes to the upstream reader as before.
- `moe_cache_pins::pin` returns 0 when the host tier is on (0082): pinning
  would load every expert of the lazy mapping, which the tier avoids.
- 0080 no longer adds `no_host()`: upstream has it. It keeps its own
  `moe_cache_host_size()` and `moe_cache_source()`.

The direct I/O rule of the upstream reader (more than 1.2 times the available
memory) and the page-cache rule of 0087 are separate: the first applies to
uploads the upstream reader takes, the second to the reads of the engine.

## Rules for 0082 and 0083 (MoE streaming engine)

The engine runs a MoE model whose experts do not fit in RAM and VRAM by
reading the experts from the model file as the router selects them, through
the tiers of the MoE cache (0080): SSD, host tier (pinned RAM), device tier
(VRAM), `MUL_MAT_ID`. It is never the default for a model that fits: it runs
only when fit_stream (0061) decides to stream, or when the model sets
`moe_cache_host_mib`. It only reads the model file and never writes to disk.

### What runs where

| Piece | File | What it does |
|---|---|---|
| Read planning | `moe_stream_io.h` (here, copied to `llama.cpp/src/` by `prepare.sh`) | Sorts and merges the reads, cuts them into pieces that fit the staging buffers, aligns direct I/O, parses `auto`/`on`/`off` and chooses direct I/O or the page cache (0087). Unit test `moe_stream_io_test.cpp`. |
| Prompt reader (0082) | `src/localai-moe-stream.{h,cpp}` | Takes the uploads of file-backed experts from `sched_copy_experts`, reads them with N threads into two pinned staging buffers per device, uploads with `ggml_backend_tensor_set_async`. Host-memory destinations are read directly. |
| Fit policy | `moe_stream_policy.h` (here, copied to `llama.cpp/common/`) | Whether the host tier goes on, the host and device tier sizes, the prompt batch and how much of the device tier it may take (0089). Unit test `moe_stream_policy_test.cpp`. |
| Fit (0083) | `common/localai-moe-stream-fit.{h,cpp}` | Reads the expert facts from the GGUF files, measures the memory with the host tier on (`common_fit_measure`), applies the policy, records `moe_cache_host_mib` and `n_ubatch` in the fit report. |

### Hooks

| # | File and function | Hook |
|---|---|---|
| E1 | `src/CMakeLists.txt` | `localai-moe-stream.cpp` in the `llama` sources. |
| E2 | `src/llama-context.cpp`, `sched_copy_experts` | The two upstream `ggml_backend_tensor_set_async(... src->data ...)` calls run only when `localai_moe_stream_defer()` does not take the range; `localai_moe_stream_flush()` before the final `return true`. |
| E3 | `common/CMakeLists.txt` | `localai-moe-stream-fit.cpp` in the `common` sources. |
| E4 | `common/localai-fit-auto.cpp`, streaming branch | `localai_moe_stream_fit()` before the plain-mapping settings; `localai_fit_stream_plain_mmap_path()` returns false when the host tier is on (0083 sets the mapped-weight settings itself). `localai_moe_stream_fit_reset()` at the start of each fit. The early return for a model with every layer on the GPU also asks `localai_moe_stream_check_igpu()`, so a GPU that shares the RAM still gets the RAM check. `localai_ram_available()` asks `localai_moe_stream_ram_available_os()` when `/proc/meminfo` is missing (macOS). |
| E5 | `common/localai-fit-report.h` | Fields `moe_cache_host_mib` and `n_ubatch`. |
| E6 | `src/llama-moe-cache.cpp`, cache constructor | The host tier buffer type stays pinned (`ggml_backend_dev_host_buffer_type`) with `no_host` set when `localai_moe_stream_pinned_host_tier()` is true (unified memory only); one include. |

### Decisions of the fit

- The host tier goes on only with a GPU backend, routed experts, a MoE cache
  in device memory (fit_stream reserves one), no RPC device and no draft model
  or MTP context. Otherwise fit_stream streams the plain mapping as before.
- An integrated GPU reports the free system memory as its own, and does not
  see a cgroup limit, so the fit can put a MoE model that does not fit in RAM
  entirely on the GPU. With the engine on, a MoE model and a GPU that shares
  the RAM (an integrated GPU, Apple silicon), fit_stream checks the RAM in
  that case too.
- macOS has no `/proc/meminfo`, so fit_stream knew no RAM figure there and
  never streamed, and `fit_stream: off` never refused a load.
  `localai_moe_stream_ram_available_os()` gives it the free, inactive,
  purgeable and speculative pages. This applies to every model on macOS,
  not only MoE models.
- When no MoE cache is reserved yet (the experts are on the GPU) and the fit
  placed the layers itself, the engine turns the host tier on, which moves the
  experts out of the device buffers, and fits again with the smallest device
  tier reserved. Layers placed by hand are left alone.
- Unified memory (an integrated GPU, Apple silicon): one pool feeds both
  tiers, and the host tier holds a second copy of what the device tier holds.
  So the host tier is the smallest that one 32-token ubatch needs, and the
  device tier gets the RAM left.
- Discrete GPU: the host tier gets the RAM left (up to all experts), the
  device tier the VRAM left.
- The prompt ubatch goes up to 4096 tokens (capped by the context, never
  lowered): each ubatch above 32 tokens reads every expert it uses once, so a
  4K prompt reads them once instead of eight times. The larger compute buffer
  comes out of the device tier; when the tier would drop below one token's
  experts, the ubatch is halved.
- On unified memory, the host weights that are not experts (token embeddings
  and other input tables) stay in the mapped file, as on the plain streaming
  path: the fit sets `no_host` and turns off repacking, and only the host
  tier of the MoE cache is pinned (hook E6). Without this the loader copies
  them into a pinned host buffer, and a model with a large input table needs
  that full size in RAM. The RAM check counts the mapped weights as page
  cache: it keeps 1 GiB for them and leaves the rest out.
- On a discrete GPU the host weights load as before (host buffer, repack) and
  the RAM check counts them (`keep_host_weights_mapped()` in
  `moe_stream_policy.h`). With some layers on the CPU, their weights can be
  many GiB. If they stayed mapped and out of the count, the host tier (pinned,
  up to the RAM left) could take the RAM their pages need, and they would be
  read from the disk again for every token. Not measured on a discrete GPU;
  found by reading the code.
- fit_stream `off` still refuses a model that does not fit, and a model that
  fits is not touched.

### Invariants

- `sched_copy_experts` keeps the two upload calls from `src->data` for
  ubatches above the slot path, and the scheduler synchronizes the split
  backend before the callback. The engine also synchronizes before it reuses
  a staging buffer.
- `llama_model::moe_cache_source()` returns the file, offset and stride of an
  expert tensor, with the stride equal to `nb[2]`; the engine checks this and
  falls back to the upstream upload otherwise.
- The staging buffers come from `ggml_backend_dev_host_buffer_type()` (pinned)
  or the CPU buffer type, and live for the process.

### Variables

`LLAMA_LOCALAI_MOE_STREAM` is the switch. The others are read once, for tuning
and A/B tests, and are in `notSwitches`: `_DIRECT` (`auto`: direct I/O when
the file is more than half the RAM, or when fit_stream streams and the free
memory does not hold the file, see 0087), `_IO_THREADS` (6),
`_STAGING_MIB` (64, two buffers), `_PIECE_KIB` (4096), `_LOG` (one line per
upload), `_UBATCH` (4096, 0 keeps the configured ubatch),
`_UBATCH_FIRST` (`auto`: on for Metal on Apple silicon, see 0089).

### Measurements

Harness `bench/moe-stream`: greedy, context 8192, one slot, prompt tokens per
second as medians with the range. `doc6k` is a 6K-token document with 200
tokens of decode, `prefill4k` a 4K-token prompt. The model is a 47 GB IQ3_XXS
MoE GGUF on GB10 and Thor (page cache warm, no memory limit) and a 66 GB Q2_0
GGUF of the same model on a 16 GB M4 Mac mini (cold by construction). Arms:
`--moe-cache-mib 12288 --moe-cache-host-mib 1024 --no-repack` (4096 on the
M4), with ubatch 512 or `-b 4096 -ub 4096`, and the engine off
(`LLAMA_LOCALAI_MOE_STREAM=0`) or on. `mmap` is the upstream build with
`-ngl 99 --cpu-moe --no-repack --no-host`: the experts stay in the mapping and
the CPU computes them.

| Device | Arm | doc6k prompt | prefill4k prompt |
|---|---|---|---|
| GB10 | mmap | 494.6 | 476.3 |
| GB10 | ubatch 512, off | 104.8 (66.9-116.5) | 225.0 (220.4-235.1) |
| GB10 | ubatch 512, on | 387.7 (373.0-399.5) | 392.9 (390.3-401.6) |
| GB10 | ubatch 4096, off | 159.0 (153.8-180.5) | 332.7 (219.6-393.1) |
| GB10 | ubatch 4096, on | 804.8 (756.7-825.3) | 818.8 (797.0-827.2) |
| GB10 | ubatch 4096, on, direct I/O | 450.0 (425.9-454.0) | 477.5 (468.4-479.5) |
| Thor | mmap | 226.7 | 218.4 |
| Thor | ubatch 512, off | 53.0 (52.6-57.8) | 160.2 (157.1-166.4) |
| Thor | ubatch 512, on | 280.3 (255.7-285.9) | 282.1 (280.0-284.0) |
| Thor | ubatch 4096, off | 260.5 (244.2-271.5) | 343.7 (315.7-361.0) |
| Thor | ubatch 4096, on | 518.7 (517.3-520.7) | 527.6 (520.1-534.5) |
| Thor | ubatch 4096, on, direct I/O | 332.9 (331.4-334.8) | 345.9 (345.0-350.1) |
| M4 | ubatch 512, off | 6.2 | 6.2 |
| M4 | ubatch 4096, on | 74.7 | 67.3 |

- GB10 decides the default. With ubatch 4096 the engine is 1.6x to 1.7x
  faster than `mmap` and 2.5x to 5x faster than off. Direct I/O, which stands
  in for a cold SSD, still ties the warm `mmap`.
- Engine on and off give the same text on every case and device.
- Decode does not change (21.6 to 23.5 tokens/s on GB10): the slot path is
  not touched.
- Peak RSS on GB10 drops from 56 to 60 GiB (off: the lazy mapping faults the
  experts into the process) to 30 to 31 GiB.
- With ubatch 512 the engine beats off but stays below `mmap` on GB10. This is
  why 0083 raises the ubatch to 4096 when it streams.

Fit (0083) on GB10 with no `-ngl` and no cache flags, under a 24 GiB RAM
budget (`LLAMA_LOCALAI_RAM_MIB=24576`). "System memory" is the drop of
`MemAvailable` from before the load, sampled every 2 s: on GB10 the process
RSS does not show device or pinned allocations, so the RSS column alone does
not say whether a run kept the budget. "GPU" is the memory of the CUDA
processes.

| Arm | Decode | doc6k prompt | prefill4k prompt | System memory GiB | GPU GiB | Peak RSS GiB |
|---|---|---|---|---|---|---|
| Engine off | 35.2-36.8 | 1033.1 (1028.8-1033.5) | 1001.2 (972.0-1008.0) | 73.6-73.9 | 44.4 | 28.2-29.3 |
| Engine on, first version | 11.5 (11.2-11.6) | 127.5 (127.4-127.7) | 124.6 (124.5-125.7) | not sampled | not sampled | 12.8-16.3 |
| Engine on | 23.8-24.0 | 478.9 (464.2-482.7) | 499.7 (482.6-503.1) | 23.7-23.9 | 20.7 | 7.5-11.3 |
| By hand: `-ngl 99 --moe-cache-mib 8192 --moe-cache-host-mib 768 -ub 4096`, no budget | 18.6-19.9 | 737.7 (621.8-769.3) | 763.1 (723.7-768.7) | 44.2-44.3 | 14.2 | 31.3-32.2 |

- With the engine off, fit_stream returns early because every layer fits on
  the integrated GPU, and the whole model goes to device memory: 74 GiB,
  outside the budget. Under a real memory limit of that size the load is
  killed. It is not a speed reference.
- The first version of 0083 picked a 1 GiB device tier, a 768 MiB host tier
  and ubatch 512. The non-expert host weights of this model (27 GB: token
  embeddings and a large input table) went into a pinned host buffer, because
  the host buffer stayed on for the host tier and the loader maps only the
  default buffer type. The fit counted that correctly as RAM, found no room
  and shrank everything. Peak RSS (12.8 to 16.3 GiB) does not show this.
- The fit now keeps those weights in the mapped file and pins only the host
  tier (see the decisions above). It picks a 14848 MiB device tier, a 768 MiB
  host tier and ubatch 4096. Decode is 2.0x and prompts 3.8x to 4.0x the first
  version, and the system memory in use stays at the budget (23.7 to 23.9 of
  24 GiB). The 2 GiB margin of the fit is mostly taken by memory that the
  measure does not count (the CUDA context and the server), so the budget has
  little room left.
- Prompts run on the direct I/O path, because the fit streams. They are below
  the warm-cache hand-set arm, and about at the direct I/O arm of the table
  above (450 / 478).
- The hand-set arm is not inside the budget: it also copies the 27 GB of host
  weights into pinned memory (44 GiB in use).
- On Thor the fit picks the same tiers: decode 18.9-19.0 (first version
  11.6-12.5), prompts 345.0 / 360.3 (100.9 / 98.1). On the 16 GB M4 the RAM
  that macOS reports is below the floor of the tiers, so the fit keeps the
  floor there (4 GiB device, 512 MiB host, ubatch 512), as before.
- Engine on, the fit and the hand-set arm give the same text.
- `fit_stream: off` still refuses a model that does not fit, with the memory
  it needs and the memory available in the message.

## Rules for 0084 (MoE streaming read-ahead)

With 0082 a prompt ubatch reads the experts of a layer in the copy callback
of that layer, and the GPU waits for the read. 0084 overlaps the read with
the compute of the layer before: while layer l computes, a background reader
fills one slot per expert tensor kind (gate, up, down) with experts of layer
l + 1. The router of layer l + 1 has not run yet, so the reader guesses: it
takes the experts that layer read most often in earlier ubatches. The copy
callback of layer l + 1 copies the experts the slot holds and reads the
others as before. The slots hold the same file bytes, so the result is the
same.

### What runs where

| Piece | File | What it does |
|---|---|---|
| Read-ahead | `src/localai-moe-stream.cpp` (`prefetcher`, `serve_from_slot`, `prefetch_next`, `note_uses`) | Counts the experts each layer reads, measures the compute time between two layers and the read speed, queues the read of the next layer once the last expert tensor of this layer is in, serves the copy callback from the slot. Own reader thread and pool (`_THREADS`, 6). |
| Fit (0083) | `common/localai-moe-stream-fit.cpp` | After the tiers are sized, takes the slots (`localai_moe_stream_prefetch_bytes()`) out of the device tier, so the memory stays as fitted. With no room above the smallest device tier it turns the read-ahead off (`localai_moe_stream_set_prefetch_bytes(0)`) and says so in the fit line. |

### Hooks

| # | File and function | Hook |
|---|---|---|
| P1 | `src/llama-context.cpp`, `~llama_context` | `localai_moe_stream_drain()` after `synchronize()`: waits for the reads and forgets the slots, since the model may be freed next. |

The other changes are in the LocalAI files of 0082 and 0083: the flush of
0082 serves from the slot before it reads, and the fit of 0083 takes the
slots from the device tier.

### Decisions

- Reading the whole next layer is what Strata does for a prompt chunk, and it
  is slower here. On the 16 GB M4 at a 1024-token ubatch a layer computes for
  0.1 to 0.15 s and uses about half of its routed experts (the device tier
  holds part of the rest); the disk needs about 0.4 s for all 708 MB of a
  layer. A whole-layer read made prompts 0.89x to 0.98x of off and a short
  prompt 2.8x slower (every ubatch above 32 tokens read the whole layer).
- So `auto` reads at most what the disk reads in the measured compute time
  (0.9 of it), the most used experts first, and at most
  `LLAMA_LOCALAI_MOE_PREFETCH_MIB` (384) for all slots. Nothing is read
  before one layer has gone by (the number of expert tensors per layer and
  the compute time are not known yet). `on` drops the timing rule and keeps
  the memory cap.
- The reads start once the last expert tensor of layer l is in: a read-ahead
  that starts after the first tensor of layer l slows the on-demand reads of
  the other tensors of layer l. A layer that ends without its last tensor
  (all its experts were in the device tier) releases the held reads when the
  next layer waits for them.
- The slots take memory. On the M4 the 708 MB whole-layer slots on top of
  hand-set tiers at ubatch 4096 pushed macOS into memory pressure (one ubatch
  took 342 s). The fit therefore takes the slots out of the device tier; with
  hand-set tiers (`moe_cache_mib`) they come on top, and the slot size is
  `LLAMA_LOCALAI_MOE_PREFETCH_MIB`.
- On Metal the slots are plain CPU memory (Metal has no host buffer type),
  on CUDA pinned host memory.

### Invariants

- The invariants of 0082 hold. In addition, an expert tensor is named
  `blk.<layer>.<kind>`, and the next layer's tensor of the same kind with a
  `moe_cache_source()` stride equal to `nb[2]` is found by name (up to 4
  layers ahead, for models with dense layers in between).
- Only the thread of the copy callback queues reads into a slot, and it waits
  for a running read of that slot before it serves or refills it.

### Variables

`LLAMA_LOCALAI_MOE_PREFETCH` (`auto`, `on`, `off`, `1`, `0`) is the switch.
`_MIB` (384, all slots, 0 turns it off) and `_THREADS` (6) are for tuning, in
`notSwitches`. `LLAMA_LOCALAI_MOE_STREAM_LOG=1` adds how many MiB of each
upload came from the slot; the read-ahead totals are logged at exit.

### Measurements

Model and harness as for 0082 and 0083. Prompt tokens per second as the
server reports them, medians of 3 with the range. Exact: the tokens and the
top-20 probabilities of 16 greedy tokens are identical with the read-ahead
off, on and auto (M4: after the 4K prompt and the 6K document; GB10 and
Thor: after the 4K prompt, with and without direct I/O), and the harness
found the same text in every arm on every device.

16 GB M4, Q2_0, cold by construction (the experts do not fit in RAM), hand
tiers so that the memory is the same: host tier 512 MiB, ubatch 1024, device
tier 4096 MiB (off) or 3712 MiB plus 384 MiB of slots (auto).

| Arm | doc6k prompt | prefill4k prompt | Decode, short / doc6k | Peak footprint |
|---|---|---|---|---|
| off, 4096 MiB tier | 61.8 (61.6-61.8) | 58.6 (58.3-59.0) | 5.11 / 4.67 | 5.96 GiB |
| auto, 3712 + 384 MiB | 71.0 (70.3-71.5) | 70.6 (67.5-71.5) | 5.23 / 4.73 | 5.91 GiB |
| auto, 3328 + 768 MiB | 71.8 (71.6-72.5) | 71.7 (71.2-71.9) | 5.07 / 4.56 | 5.56 GiB |

- 1.15x and 1.20x on prompts at the same memory; decode does not change.
  768 MiB gains 1% more on prompts and loses 2% to 4% decode (a smaller
  device tier), so the default is 384 MiB.
- 79% of the bytes read ahead were used, and no read of the next layer was
  waited for.

The same at ubatch 4096 (`-b 4096 -ub 4096`, same tiers), with Strata
v0.2.24 on the same model and box in the same session for reference
(Strata's speed as the client measured it):

| Arm | doc6k prompt | prefill4k prompt | Decode, short / doc6k | Peak footprint |
|---|---|---|---|---|
| off, 4096 MiB tier | 76.0 (69.7-76.1) | 74.2 (68.7-76.3) | 5.21 / 4.45 | 6.15 GiB |
| auto, 3712 + 384 MiB | 83.8 (76.8-85.8) | 83.9 (59.9-84.7) | 5.20 / 4.68 | 6.13 GiB |
| Strata | 85.2 (83.8-86.3) | 86.8 (84.4-87.5) | 4.30 / 4.00 | 15.4 GiB (process tree) |

- 1.10x and 1.13x; with it the prompt speed is at 0.97x to 0.98x of Strata.
- With no flags, fit_stream picks the ubatch from the RAM that macOS
  reports at load, and it moved between 512, 1024 and 2048 from run to run
  in the same session. At the same ubatch the read-ahead was 1.15x faster
  at 512 and 1.15x to 1.20x at 1024.

GB10 and Thor, IQ3_XXS. `warm`: `--moe-cache-mib 8192 --moe-cache-host-mib
768 -ub 4096`, page cache warm, the slots on top of the tiers. `direct I/O`:
the same with `LLAMA_LOCALAI_MOE_STREAM_DIRECT=on`, which stands in for a
disk without the model in the page cache. `fit`: no flags, 24 GiB RAM budget
(`LLAMA_LOCALAI_RAM_MIB=24576`): fit_stream picks a 768 MiB host tier, a 14848
MiB device tier (off) or 14464 MiB plus 384 MiB of slots (auto), ubatch 4096.

| Device | Arm | doc6k off | doc6k auto | prefill4k off | prefill4k auto | Decode doc6k off / auto |
|---|---|---|---|---|---|---|
| GB10 | warm | 599.8 (596.1-602.1) | 594.8 (590.5-599.7) | 760.2 (747.6-763.3) | 784.0 (779.5-794.1) | 18.1 / 18.3 |
| GB10 | direct I/O | 428.4 (428.3-428.5) | 466.4 (465.5-466.6) | 444.6 (442.6-445.9) | 489.3 (487.7-489.4) | 15.5 / 15.5 |
| GB10 | fit, 24 GiB | 463.0 (460.7-463.9) | 514.2 (513.1-514.6) | 481.1 (478.7-484.0) | 542.6 (541.0-543.0) | 24.0 / 23.7 |
| Thor | warm | 404.2 (404.2-404.8) | 427.7 (427.4-428.2) | 511.5 (507.1-511.9) | 531.0 (529.4-533.6) | 16.6 / 16.7 |
| Thor | direct I/O | 307.9 (305.9-308.5) | 349.8 (349.7-350.5) | 321.2 (320.6-323.9) | 382.6 (380.8-383.6) | 14.1 / 14.1 |
| Thor | fit, 24 GiB | 339.3 (338.8-339.8) | 379.3 (378.6-379.6) | 357.8 (355.6-358.6) | 414.9 (414.1-415.5) | 18.6 / 19.0 |

- GB10: 1.09x to 1.10x from the disk and 1.11x to 1.13x under the fit.
  Warm, prefill4k is 1.03x and doc6k 0.99x (the ranges overlap): with the
  model in the page cache the reads are short and there is little to hide.
- Thor: 1.04x to 1.06x warm, 1.14x to 1.19x from the disk, 1.12x to 1.16x
  under the fit.
- Decode: within 1% on both, except GB10 fit doc6k at 0.99x (23.7 against
  24.0, 1.3% slower): the device tier is 384 MiB smaller.

Memory. Under the fit the total stays the same, but the slots move memory
from the device tier to pinned host memory, so it shows in the process RSS:

- GB10 fit: peak RSS 7.9 to 8.3 GiB (doc6k) and 8.4 to 8.8 GiB (prefill4k),
  +0.4 GiB, the slots. GPU memory 20.69 to 20.31 GiB, -0.38 GiB, the device
  tier. The drop of MemAvailable from before the load is 24.12-24.23 GiB off
  and 24.14-24.26 GiB auto, so the system memory in use is the same.
- Thor fit: the same, RSS +0.4 GiB, GPU memory 20.68 to 20.29 GiB, system
  memory 24.13-24.19 GiB off and 24.11-24.15 GiB auto.
- M4: Metal has no pinned host buffer type, the slots are plain CPU memory;
  the peak footprint that macOS charges is the same or lower (table above).
- With hand-set tiers (the `warm` and `direct I/O` arms) the fit does not
  run, the slots come on top of the tiers: +0.4 GiB of system memory.

## Rules for 0087 (MoE streaming: page cache or direct I/O)

The memory budget of fit_stream (0061, 0083) covers the memory that the
kernel cannot take back: the weights in RAM, the tiers of the MoE cache, the
KV cache and the buffers. Before 0087, `auto` read a streamed model with
direct I/O, because the model did not fit that budget. The page cache is not
in the budget: the kernel takes it back when a process needs the memory. So
when the machine has free memory beyond the budget, direct I/O throws away a
cache that makes the next prompts faster.

### Decision

`choose_direct()` in `moe_stream_io.h`, unit tested in
`moe_stream_io_test.cpp`. It runs once per model file, at its first large
batch read, after the model, its caches and its buffers are allocated. On a
GPU that shares memory with the CPU, the device buffers are then already out
of MemAvailable.

| Mode | Streaming | Result |
|---|---|---|
| `on` | any | direct I/O |
| `off` | any | page cache |
| `auto` | no | direct I/O when the file is more than half the RAM, else the page cache (as before) |
| `auto` | yes | page cache when the free memory >= file + files already read through the page cache + 4 GiB, else direct I/O |
| `auto` | yes, free memory not known | direct I/O (as before) |

- The free memory is MemAvailable from `/proc/meminfo`. In a cgroup v2 with
  a memory limit it is at most `memory.max` less `memory.current`. The cgroup
  use counts its page cache, so this is the smaller estimate.
- The file size counts all the bytes of the file, not only the experts. This
  keeps the rule on the safe side.
- macOS has no MemAvailable: `auto` keeps direct I/O (F_NOCACHE) for a
  streamed model there. A 16 GB Mac that streams has no free memory for the
  page cache in any case.
- A discrete GPU on Linux uses the same rule. The reads go from the file to
  host memory in both cases, and the page cache is host memory. It was
  measured on GB10 only.
- A warning line, once per file, gives the read mode, the reason, the free
  memory and the margin, for example `localai_moe_stream: reading 43.81 GiB
  model file with buffered reads, 6 threads (auto, streaming, the free memory
  holds the model files and the margin: ...)`.

### Variables

`LLAMA_LOCALAI_MOE_STREAM_DIRECT` (`auto`, `on`, `off`, `1`, `0`), in
`notSwitches`. It takes three values, and a model option is a bool, so it has
no model option.

### Measurements

GB10, the IQ3_XXS model of 0082 (two files, 47 GB), fit_stream with a 24 GiB
budget, 8K context, greedy, n=3. Cold: `posix_fadvise(DONTNEED)` on both
files before the server starts, checked with `mincore` (0.00 GiB cached).
Tight: an anonymous allocation leaves about 12 GiB free. Seconds to the
first token, medians. Warm: the files are read into the page cache before
the server starts.

| Arm | First short prompt | story | doc6k | prefill4k | Decode doc6k t/s |
|---|---|---|---|---|---|
| cold, 90 GiB free, direct I/O | 11.1 | 1.77 | 12.01 | 6.85 | 18.3 |
| cold, 90 GiB free, page cache | 11.4 | 1.15 | 8.81 | 4.58 | 21.4 |
| warm, direct I/O | | 1.84 | 11.80 | 7.00 | |
| warm, page cache | | 0.77 | 6.83 | 4.45 | |
| cold, 12 GiB free, direct I/O | | 1.95 | 12.41 | 7.34 | |
| cold, 12 GiB free, page cache | | 2.13 | 15.86 | 8.95 | |

- With free memory, the page cache is 1.4x to 1.5x faster on the cold
  prompts and 1.6x to 2.4x faster warm. Decode is the same when warm.
- With 12 GiB free, the page cache is slower (it evicts the pages it just
  read), so `auto` keeps direct I/O there.
- No arm ran out of memory. Both modes read the same bytes, so the output
  does not change.

The rule itself, same setup, cold, n=3, medians (seconds to the first
token). The second pass sends new prompts to the same server.

| Arm | Read mode in the log | story | doc6k | prefill4k | story, pass 2 | doc6k, pass 2 |
|---|---|---|---|---|---|---|
| `auto`, 93 GiB free | buffered reads | 1.21 | 9.22 | 4.41 | 0.78 | 6.65 |
| `off` | buffered reads | 1.19 | 9.21 | 4.45 | 0.82 | 6.69 |
| `on` | O_DIRECT | 1.82 | 12.29 | 6.22 | 1.71 | 10.08 |
| `auto`, 15 GiB free | O_DIRECT | 2.00 | 12.85 | 6.51 | 1.98 | 10.64 |

- The free memory is the value in the log line, at the first read, after
  the load.
- `auto`, `on` and `off` gave the same text, byte for byte, in all 21
  answers. The answers with 15 GiB free differ from the others after 50 to
  600 characters. They are the same with `off` and with the read-ahead of
  0084 off, and the same again in a second job: with less free memory the
  fit keeps some tensors on the CPU, so this is a different placement, not
  the read mode.

Upstream watch: the llama.cpp documentation of the MoE cache
(https://llama.app/docs/moe-cache) describes direct I/O for the experts that
the cache reads, on when the mapped experts are more than 1.2 times the
available memory (free RAM or the container limit), with
`LLAMA_MOE_CACHE_DIRECT_IO` to force it. It has been in the pinned llama.cpp
since `aa16847d7c` (see the rules for 0080), but it covers only the uploads
that the upstream reader takes, not the reads of the prompt reader of 0082.
Compare the two rules on the cold arms above and drop 0087 if the upstream
rule covers the prompt reader.

## Rules for 0088 (an integrated GPU with a memory of its own)

fit_stream (0061, 0083) used to treat every device of type IGPU as unified
memory: its weights were charged to the RAM, judged against MemAvailable less
2 GiB, and the device tier of the MoE cache was capped by the RAM left. That is
right for Apple silicon, Jetson and GB10, and for a Strix Halo that maps the
RAM through GTT. It is wrong for an APU whose BIOS gives the GPU a large
carve-out: a Vulkan iGPU with 96 GiB dedicated reported 114 GiB next to 31 GiB
of RAM seen by the OS, and Qwen3-30B-A3B Q4_K_M (18.6 GB, stock llama.cpp
projects 18388 MiB against 114000 MiB free) was streamed from the disk:
decode 82 tokens/s fell to 32-49, the first prompt took twice as long,
`fit_stream: off` refused the load, and with a 12 GiB RAM cap the device tier
was 5760 MiB on a 114 GiB device.

### Hooks

| # | File and function | Hook |
|---|---|---|
| G1 | `common/localai-moe-stream-fit.cpp`, `localai_fit_devices()` | The devices of the load, as `llama_model_load` picks them (`src/llama.cpp`): the list of the model parameters when set, else the GPUs and RPC servers, and the integrated GPUs only when there is no GPU (an RPC server does not count) and only those of one backend. |
| G2 | same, `localai_device_shares_ram()` | Apple: true. Others: an IGPU whose `ggml_backend_dev_memory` total passes `igpu_shares_system_ram()` with the `MemTotal` of `/proc/meminfo`. A discrete GPU: false. |
| G3 | same, `localai_moe_facts()` | `unified` comes from G2 over the devices of G1, not from the device type. |
| G4 | `common/localai-fit-auto.cpp`, `localai_has_gpu()` and the `host_need` loop of `measure()` | The GPU test uses G1; an IGPU row adds its memory to `host_need` only when G2 says it shares the RAM. |

### Decisions

- Signal: ggml has no unified-memory flag. A Vulkan iGPU reports the sum of all
  heaps (dedicated part plus the GTT window), CUDA on Jetson and GB10 reports
  the system RAM, Metal a share of it. Memory that comes out of the system pool
  cannot exceed the RAM the OS sees, and the OS does not see a carve-out. So a
  total more than a quarter above `MemTotal` means a memory of its own. The
  quarter covers a small dedicated heap next to a GTT window over the whole
  RAM, and the few MiB between the CUDA and the kernel counts on GB10.
- Known gap: a carve-out smaller than about a third of the RAM the OS sees
  stays under the line and counts as shared, as before. Unknown sizes (no
  `/proc/meminfo`) count as shared. Apple always counts as shared.
- With a memory of its own the device is not unified: `check_igpu` is false,
  so a model with every layer on the GPU returns early (upstream's fit); the
  RAM check, `fit_stream: off` and the device tier see only the host weights,
  as with a discrete GPU. The host weights keep their buffer and repack
  (`keep_host_weights_mapped` is false).
- `LLAMA_LOCALAI_RAM_MIB`, a cgroup limit and `MemAvailable` do not change the
  decision: it uses the total RAM of the machine.
- Container limits: lxcfs and similar tools show the limit of the container as
  `MemTotal` in `/proc/meminfo`. A limit smaller than the device total would
  flip a unified device (GB10, Jetson) to "memory of its own". So the RAM is
  the larger of `MemTotal` and `sysinfo(2)` (`totalram`), which lxcfs does not
  change (`system_ram_total()`, tested with a 16 GiB limit on a 121 GiB
  machine). Docker and plain cgroup limits do not touch either value. Known
  limit: a runtime that also fakes `sysinfo(2)` (a seccomp-notify handler)
  can still make a shared device look like a carve-out; then set
  `LLAMA_LOCALAI_MOE_STREAM=0` or load the model with `fit_stream: on`.
- Tests: `moe_stream_policy_test.cpp` (`test_igpu_shares_ram`,
  `test_igpu_carve_out`, `test_system_ram_total`).

## Rules for 0089 (MoE streaming fit: prompt ubatch before the device tier)

0083 raises the prompt ubatch to 4096 tokens. When the device tier and the
compute buffer of that ubatch do not fit, the fit loop makes the device tier
smaller, then halves the ubatch. Before 0089 the tier never went below the
tier the fit reserved before streaming (`saved_c.moe_cache_size`, 4096 MiB on
the 16 GB M4). On Apple silicon the free RAM that macOS reports at load moves
by a few hundred MiB between runs, so with that floor the ubatch moved
between 512 and 2048 tokens from one load to the next. At 512 a 6K-token
prompt reads each expert 12 times.

### Rule

- `ubatch_first_on`: `auto` (default) is on for Metal on Apple silicon
  (`model_facts::apple`), off elsewhere; `on` and `off` force it.
- `ubatch_tier_floor`: with ubatch first the floor is the reserved tier less
  1 GiB (`ubatch_first_tier`), never below `min_device_tier`; without it the
  reserved tier (also never below `min_device_tier`).
- `shrink_for_over`: one step of the loop. A smaller tier while it stays at
  the floor or above; else half the ubatch and half of the excess from the
  tier; else the floor.
- `ubatch_first_pays`: when the loop with ubatch first still ends at the
  configured ubatch, the smaller tier buys nothing. The fit then runs again
  from the start with the reserved tier as the floor (the rule before 0089).
- The 0084 read-ahead slots still come out of the tier after the loop.
- The fit line adds `(ubatch before the device tier, down to N MiB)`, or
  `(ubatch first: no larger ubatch fits, the device tier keeps its floor)`.

All in `moe_stream_policy.h`, tested in `moe_stream_policy_test.cpp`.

### Measurements

16 GB Mac mini M4, Qwen3.8-Flash-Next GSQ-RCO Q2_0 (66 GB, shard 1 on the
internal SSD), no flags, harness `bench/moe-stream`, 3 runs per arm, the
arms alternate. Same binary, `LLAMA_LOCALAI_MOE_STREAM_UBATCH_FIRST=off`
against `auto`. Medians with the range; prompt speed as the server reports
it; footprint is the peak physical footprint that macOS charges.

| Run | Arm | Fit | doc6k prompt tok/s | prefill4k prompt tok/s | TTFT doc6k / prefill4k (s) | Decode short / doc6k | Footprint doc6k / prefill4k (GiB) |
|---|---|---|---|---|---|---|---|
| 1 | off | ub 512, tier 3712 | 51.3 (45.9-51.5) | 49.3 (48.0-49.8) | 117.5 / 81.5 | 5.22 / 4.51 | 5.84 / 6.44 |
| 1 | auto | ub 2048, tier 2688 | 82.2 (80.3-82.2) | 78.1 (55.4-79.4) | 73.3 / 51.5 | 4.89 / 4.28 | 5.15 / 5.78 |
| 2 | off | ub 512, tier 3712 | 51.6 (41.4-52.1) | 51.0 (21.2-51.7) | 116.8 / 78.8 | 5.24 / 4.61 | 5.85 / 6.41 |
| 2 | auto | ub 2048, tier 2688-2944 | 82.2 (81.2-82.3) | 79.3 (78.3-80.8) | 73.3 / 50.7 | 5.12 / 4.38 | 5.40 / 5.96 |

- Prompts 1.55x to 1.60x faster; decode 2% to 6% slower (the device tier is
  768 to 1024 MiB smaller); the footprint is 0.45 to 0.7 GiB lower, since
  the larger compute buffer takes less than the tier gives up.
- Exact: with the server's own fit for each arm, the 16 greedy tokens and
  their top-20 probabilities after the 4K prompt and the 6K document are
  identical, and the harness found the same 200-token answers in every arm.
- Swap stayed at 342.88 MiB used (as before the jobs) through every run.

Low memory, `LLAMA_LOCALAI_RAM_MIB=9216`:

| Build | Arm | Fit | doc6k prompt | prefill4k prompt | Decode short / doc6k | Footprint doc6k |
|---|---|---|---|---|---|---|
| without `ubatch_first_pays` | off | ub 512, tier 3712 | 51.8 | 50.8 | 5.29 / 4.72 | 5.83 |
| without `ubatch_first_pays` | auto | ub 512, tier 2688 | 53.1 | 52.1 | 5.12 / 4.42 | 4.86 |
| final | off | ub 512, tier 3712 | 51.6 | 51.3 | 5.26 / 4.63 | 5.84 |
| final | auto | ub 512, tier 3712 | 52.1 | 50.1 | 5.18 / 4.75 | 5.83 |

- The first build lowered the tier and still halved the ubatch to 512:
  decode 6% slower for no prompt gain. `ubatch_first_pays` restores the old
  choice there, and the two arms pick the same tiers.

Not measured: GB10 and Thor, where `auto` is off (the fit already keeps the
4096-token ubatch there, see 0083 and 0084); other Apple silicon sizes.

## Rules for 0017

The upstream server drafts up to a fixed `n_max` tokens per step (a
probability floor `p_min` can stop a draft model earlier). With
`spec_adaptive` on, the server asks `draft_policy.h` (LocalAI-owned, tested by
`draft_policy_test.cpp`, copied to `tools/server/` by `prepare.sh`) for the
draft length of each decoding slot at every step. The policy keeps:

- per slot, the acceptance of each draft position, with exponential decay
  (0.9 per verify step), shrunk towards a server-wide estimate (0.98), which a
  new request starts from;
- the wall time of a decode step (decode, drafter `process()` and sampling)
  by the number of tokens in the batch, bucketed by the number of decoding
  slots and the mean context length; only steps without prompt tokens count;
- the wall time of the drafter by the longest draft, by slot bucket;
- a calibration of the drafter's top-candidate probability against the
  observed acceptance, when the drafter reports it.

It picks the lengths that maximise `(slots + expected accepted tokens) /
(drafter time + step time)`, jointly for all slots (greedy by marginal gain),
and drafts nothing unless that beats plain decoding by 5%. A slot that falls
back drafts a 4-token probe after 8, 16, ... up to 128 plain steps; a probe
that produced no draft (an n-gram drafter found no match) is asked for again at
the next step, since it cost nothing. After the
drafter ran, drafts with probabilities are cut where the next token is not
worth its verify time. The length reaches the drafters through the existing
per-sequence limit (`common_speculative_draft_params::n_max`), which every
drafter type honours (the generic truncation in `common_speculative_draft()`),
so draft-simple, eagle3, MTP, DFlash, DSpark, DFlash2, LiliCorr and every
n-gram type work with it. `spec_max_streams` (0002) caps first: while drafting
is paused, every cap is 0 and the policy only measures plain steps. In
automatic mode a paused drafter also rests (it does not process the batches)
and wakes like after plain decoding: a draft model catches up, an MTP, EAGLE3
or DFlash drafter processes 32 batches before it drafts again.

With the field off (the default in `common.h`) the server takes the upstream
path: the only added work is two `ggml_time_us()` calls per step and one per
draft, whose results are discarded.

LocalAI sets the fields after the options and the passthrough flags, when the
drafter types are known (`serving_policy::resolve_spec_mode`, tested in
`serving_policy_test.cpp`). The model option `spec_mode` (`auto`, `adaptive`,
`fixed`, `off`) wins, then the older model option `spec_adaptive`, then a
`--spec-auto`, `--no-spec-auto`, `--spec-adaptive` or `--no-spec-adaptive`
passthrough flag. Without any of them the mode is `auto` (`spec_auto`).
`off` clears the drafter types. With `auto` and no `spec_n_max` set, LocalAI
sets the limit (`serving_policy::auto_draft_ceiling`): 16 for a draft model,
6 with `spec_p_min` 0.75 for MTP, 16 for the DFlash family (upstream clamps it
to the block size minus 1); n-gram types keep their own limits. Unless the
model sets `spec_max_streams`, automatic mode sets it to 1 for MTP and to 0
(never pause) for the other drafters. The decision
goes back to LocalAI as the `drafting` member of the load's engine defaults.
The patch is not involved: the fields stay plain bools.

### Automatic mode (spec_auto)

With `spec_auto` on (it sets `spec_adaptive` too, for the measurements), the
policy runs `draft_policy::mode_controller` instead of the per-slot lengths.
Per bucket of decoding streams it has up to three arms: plain decoding, drafts
of the limit, and drafts of half the limit (only for a limit of 4 or more).
It measures each arm's step time (drafter and decode) in windows of 16 steps
(exponential mean, two windows each at the start) and picks the arm with the
best predicted rate. A stream count seen for the first time (the tail of a
wave of requests passes through many, each for a few steps) starts from the
choice of the nearest settled count and times its other arms after 8 windows.
The predicted rate is `(streams + expected accepted tokens at the arm's
length) / step time`. The expected acceptance comes from the per-slot
acceptance counts above; a drafter that stops before the arm's length (MTP
with `spec_p_min`) is predicted at its measured effective length. A switch
needs a 3% better prediction, and 10% to leave plain decoding. In plain
decoding one stream drafts a 4-token sample now and then (every 8 to 256
steps, from the measured cost of a sample), so the acceptance of the current
text stays known; a sample accepted whole brings the next samples closer. An
arm's step time is measured again after 256 windows when its prediction is
within 70% of the chosen arm, and much later otherwise. Drafts are not cut by
probability in this mode.

Plain decoding must cost what upstream plain decoding costs, so the drafter
skips `common_speculative_process()` on plain steps (an n-gram drafter without
a draft context is not affected). Before a draft model drafts again,
`spec_sync_seq` decodes the skipped tokens into its memory, at most the last
256: an older gap restarts the sequence there, so a catch-up is one short
batch however long the drafter rested. A drafter that reads the target's
hidden states (MTP, EAGLE3, the DFlash family) cannot catch up: its sequence
restarts at the next batch it processes, and the policy has it process 32
batches (plain steps, not timed) before it drafts or samples again. The cost
of those batches counts in the sample interval. Every arm change and every
sample after a rest pays it, so the 10% start margin also guards against
flapping in and out of rest.

| Hook | Anchor (grep) | What it does |
|---|---|---|
MTP on GB10 (Ornith-1.5-35B-A3B Q8_0, embedded head, `spec_n_max` 6,
`spec_p_min` 0.75, 8 slots, unified KV, one slot per client, 256 tokens per
request, total tokens per second, median of 2 rounds, 3 or 4 at 4 streams,
2026-12-03):

| Prompts, streams | off | fixed | automatic, no cap | automatic, MTP at 1 stream |
|---|---|---|---|---|
| code, 1 | 52.0 | 66.4 | 66.5 | 66.7 |
| code, 2 | 71.0 | 76.1 | - | 68.6 |
| code, 4 | 88.7 | 78.4 | - | 84.8 |
| code, 8 | 106.8 | - | - | 102.2 |
| prose, 1 | 59.1 | 65.7 | 65.1 | 64.8 |
| prose, 2 | 84.8 | 72.9 | - | 82.0 |
| prose, 4 | 114.2 | 77.8 | - | 109.8 |
| prose, 8 | 150.9 | 78.1 | 144.3 | 143.9 |

(The column without a cap is from an earlier run with 8 non-pinned clients;
a cap of 2 streams lost 12% on prose at 2 streams.) With the head loaded,
plain decoding stays about 4% slower than without it and the time to the
first token is longer (8 to 13% at one stream), also while the head rests.
The likely cause is on the target side (it still exports hidden states for
the head); not measured. Skipping the
head's own pass over the prompt saved 2 to 4% of the time to the first token
at one stream and cost 6% of the speed on code, so it is not done.

| A1 | `spec_auto` in `common.h`, `--spec-auto` in `arg.cpp` | The field, off by default, and its flag (`LLAMA_ARG_SPEC_AUTO`). |
| A2 | `spec_auto measures drafting against plain decoding` in `server-context.cpp` | At load: the policy in automatic mode, and whether the drafters can catch up. |
| A3 | `spec_idle_step`, `spec_catch_up`, `spec_fill_gaps`, `spec_sync_seq` | Members and the catch-up of the draft memory (above `spec_paused_now`, so 0019's context is unchanged). |
| A4 | `spec_auto, after idle steps` in `pre_decode()` | Catch up a slot's draft memory before it drafts. |
| A5 | `spec_auto leaves the drafter idle` in `update_slots()` | Skip `common_speculative_process()` on a resting step, prompt tokens included (a resting drafter catches up or restarts anyway); fill the gaps first otherwise (catch up, or restart a feature drafter's sequence). |
| A6 | `dp.n_max` in the MTP and EAGLE3 loops of `speculative.cpp` | Stop drafting at the per-sequence limit when `result_p` is set, so a shorter arm also costs less drafter time. |

| Hook | Anchor (grep) | What it does |
|---|---|---|
| S1 | `spec_adaptive` in `common.h`, `--spec-adaptive` in `arg.cpp` | The field, off by default, and its flag (`LLAMA_ARG_SPEC_ADAPTIVE`). |
| S2 | `result_p` in `speculative.h` and `speculative.cpp` | Optional output of the drafter's top-candidate probability per drafted token, filled by draft-simple, eagle3, MTP, DFlash and DSpark next to `result`. Last field of the struct, so the server's positional initialiser is unchanged. |
| S8 | `judge acceptance on the verified part` in `speculative.cpp` | ngram-mod cuts its own draft to `n_max` before it records the draft length, only when `result_p` is set (spec_adaptive). Otherwise its acceptance check (`n_accepted / n_draft_last` below 0.25 five times) sees a 64-token draft of which only the capped part was verified, and resets its n-gram table again and again. |
| S3 | `spec_policy.plan` in `pre_decode()` | Before the slot scan: the generating slots, their cap (`get_n_draft_max()` and `common_speculative_n_max()`, 0 while paused or replaying a draft) and context length go in, a length per slot comes out (`spec_k`). Every 4096 steps one log line says what the policy chose (`spec_policy.report`). |
| S4 | `spec_k[slot.id]` at `n_draft_max` | The length caps `n_draft_max` for a fresh draft only; a pending (replayed) draft is left alone. 0 skips drafting for the slot. |
| S5 | `observe_draft`, `spec_policy.trim` after `common_speculative_draft` | Drafter wall time; then the cut of fresh drafts by probability (`spec_draft` and `spec_draft_q` shortened together, before the checkpoints and `n_draft_tokens`). |
| S6 | `spec_n_decode`, `observe_step` in `update_slots()` | Wall time of the decode loop and `post_decode()`, recorded only when the batch held decode tokens alone. |
| S7 | `observe_accept` in `post_decode()` | Drafted and accepted counts (and the probabilities) of each verify, before the rollback branch, skipped on a replay and with synthetic acceptance. |

`server-context.cpp` gets 51 lines, above the target of about 30: the plan
(S3) and the cut (S5) each need a loop over the slots to build the policy's
input, and keeping them in the server avoids exposing slot internals to the
header. Everything else is one or two lines per hook.

Upstream invariants it relies on. Check them after a bump:

1. `common_speculative_draft()` truncates every drafter's result to
   `dp.n_max` when it is positive (the generic path after `impl->draft()`).
   A drafter that ignores `dp.n_max` while drafting (MTP, DFlash) still
   drafts its full length, then gets cut: correct, but the drafter time does
   not shrink.
2. `pre_decode()` fills `common_speculative_get_draft_params()` with a
   positional initialiser; S2 adds its field after `seed`.
3. `post_decode()` verifies a draft with `common_sampler_sample_and_accept_n*`
   and returns before `common_speculative_accept()` on a rollback with a
   checkpoint (replay); S7 sits before that branch and skips the replay pass.
4. A slot's `spec_draft` is non-empty at the start of `pre_decode()` only for
   a replay; S3 and S4 leave such a slot alone.
5. The decode loop of `update_slots()` (`decode()` then `post_decode()` per
   `n_batch` chunk) is one step; S6 wraps it.

ngram-map-k and ngram-map-k4v remember how many tokens of a value were
accepted and draft no more than that next time, so a short cap of the policy
(a probe) can shorten their later drafts too. Not measured.

Greedy output does not depend on the draft length (verification accepts the
target's argmax), except where a different verify batch shape rounds the
logits differently at a near tie, as with any change of `n_max`.

Measured on NVIDIA Thor (sm_110), Qwen3-8B Q4_K_M, `llama-server` from one
binary with and without `--spec-adaptive`, 8 slots, 16384 context, 8 prompts
of 256 tokens per round with 1, 4 or 8 in flight, temperature 0, median of 3
rounds (total tokens per second; each round uses prompts no earlier round
used, so n-gram tables do not learn the answers):

| Drafter, prompts | 1 stream | 4 streams | 8 streams |
|---|---|---|---|
| Qwen3-0.6B Q8_0 draft, `n_max` 8, prose | +32.9% (42.9 vs 32.3) | +22.1% (53.9 vs 44.1) | +58.7% (138.5 vs 87.3) |
| Qwen3-0.6B Q8_0 draft, `n_max` 8, code edits | +0.2% | -5.9% (91.7 vs 97.5) | +0.4% |
| ngram-mod, code edits | +0.1% | -11.6% (100.7 vs 113.9) | -7.8% (102.3 vs 111.0) |
| ngram-mod, prose | 0.0% | +0.1% | +0.3% |

Measured on NVIDIA GB10, the same model, draft model and server setup
(8 slots, total tokens per second, median of 3 rounds), adaptive against fixed:

| Drafter, prompts | 1 stream | 4 streams | 8 streams |
|---|---|---|---|
| Qwen3-0.6B Q8_0 draft, prose | +32.6% | +63.6% | +39.9% |
| Qwen3-0.6B Q8_0 draft, code edits | +2.6% | +9.7% | -0.8% |
| n-gram, code edits | +1.0% | -2.5% | -15.5% |
| n-gram, prose | -0.2% | +34.4% | -9.3% |

MTP on GB10 (Ornith-1.5-35B-A3B Q8_0, `--spec-type draft-mtp
--spec-draft-n-max 4`, 8 slots, 16384 context, same prompts and rounds,
2026-12-02), total tokens per second, adaptive against fixed, median of 3:

| Prompts | 1 stream | 4 streams | 8 streams |
|---|---|---|---|
| code edits | +6.8% (55.4 vs 51.9) | +16.1% (71.7 vs 61.8) | -13.8% (81.0 vs 94.0) |
| prose | +26.8% (53.5 vs 42.2) | -2.8% (59.6 vs 61.3) | +4.8% (109.8 vs 104.7) |

The runs spread a lot at 4 and 8 streams (fixed drafting, code edits, 8
streams: 79.9 to 98.4). Prose without any drafting was faster than both at 1
and 8 streams (57.9 and 143.3). It is not a clear win, so MTP keeps adaptive
drafting off.

On GB10 at 8 streams on prose, no drafting at all was faster still (294.6
tokens per second), which is what `spec_max_streams` is for. In this batched
setup greedy output with fixed drafting already differs from greedy output
without drafting on most prose prompts, so the output differences between the
runs come from the numerics of the batch size, not from the policy.

The policy stops a draft model that does not pay on prose and is about even
with fixed drafting on code edits, so LocalAI turns it on by default for a
draft model. With n-gram drafting on code edits at several streams it was
slower than fixed drafting on Thor, so it stays off for the n-gram types.
Without drafting at all, prose at 4 and 8 streams is faster still
(68.6 and 249.0 tokens per second): the draft model's `process()` of every
target batch runs whether the policy drafts or not, which only
`spec_max_streams` (0002) or no draft model avoids. A suspect for the
multi-stream loss is the cost of the plan itself (a greedy pass over up to
512 draft positions per step, each with an interpolation scan of the cost
table); profile it before turning the default on for n-gram drafting.

Drop 0017 when upstream chooses the draft length from measured cost
(ggml-org/llama.cpp#27210 adaptive MTP depth, #33352 adaptive n-gram and
#33429 cover parts of it; probe: an adaptive or `n_max` decision in
`common/speculative.cpp` or `tools/server/server-context.cpp`), and map
`spec_adaptive` to the upstream switch.

## Rules for 0018 and 0019 (draft vocabulary trim)

A drafter that scores the whole vocabulary at every drafted token reads its
output matrix once per token: for an MTP head on a model with a vocabulary of
248,320 tokens that is a 2048 x 248320 matrix, 540 MB in Q8_0. 0018 (backport of
#31031) lets the draft context use a copy of only the listed rows of the head
(`llama_context_params::vocab_subset`), in the type and buffer of the head; the
draft multiplies by the copy and scatters the result into a full-size logits
tensor of -inf, so the sampler, the probabilities and `d2t`-less drafters need
no change. The target keeps its full head and verifies every drafted token, so
the output does not change: a token outside the list is never drafted, and that
only lowers the acceptance.

0019 adds what LocalAI needs on top, in the files of its own
(`draft_vocab_policy.h`, copied to `common/` by `prepare.sh`; `common/localai-draft-vocab.h`):

- `vocab_trim`: no file, a shortlist built when the draft context is created
  from the token attributes of the vocabulary: the control and user-defined
  tokens (the chat markers) and the end-of-generation tokens, then the lowest
  ids up to the size. The ids of a byte-level BPE vocabulary are numbered by
  merge order, so the low ids are the common pieces (the same fill the
  upstream list builder uses for the slots it has no counts for).
- `vocab_auto`: the size comes from the vocabulary (`draft_vocab_policy::auto_size`,
  an eighth of it, a multiple of 1024, none below 100,000 tokens), and the server
  keeps the faster head: `llama_set_draft_vocab(ctx, bool)` switches the draft
  context between the shortlist and the full head (a graph reserve on the next
  decode, and the shortlist pointer is part of the graph reuse check), and
  `draft_vocab_policy::controller` compares the tokens per second of the
  server (tokens produced by the verifies over drafter plus step time) in
  alternating windows of 48 steps, probing the other head for one window every 512
  steps. A text the shortlist does not cover (another language) falls back to
  the full vocabulary, and comes back when the shortlist wins again.

LocalAI sets the fields from the model option `spec_vocab_trim` in
`grpc-server.cpp`: `auto` (for `draft-mtp` only), `auto` (for `draft-mtp` only; the default, `draft_vocab_policy::default_mode`), `off`, a number, or
the path of a list file. A `--spec-draft-vocab` passthrough flag sets the same
fields when the option is not set. Unit tests: `draft_vocab_policy_test.cpp`.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| V1 | `vocab_subset` in `llama.h`, `llama-context.cpp`, `llama-graph.cpp` (0018) | The reduced head: parameters, the copy at load, the multiplication and the scatter in `build_lora_mm`. |
| V2 | `llama_set_draft_vocab`, `vocab_subset_active` (0019) | Run-time switch of the draft context; `llm_graph_params::allow_reuse` compares the shortlist pointer. |
| V3 | `vocab_derive` in `speculative.cpp` (0019) | Builds the ids when no file is given, before the draft context is created (for a draft model after it is loaded, for MTP against the target model). It clears `vocab_auto` when there is no shortlist. |
| V4 | `spec_vocab` in `server-context.cpp` (0019) | Tokens and drafter time of each step go into the controller; a change of head calls `llama_set_draft_vocab` on the draft context. Only decode-only steps with a draft count. |
| V5 | `--spec-draft-vocab` in `arg.cpp` (0019) | `auto` and a number next to a file name. |

Measured on NVIDIA Thor (secondary target), Ornith-1.5-35B-A3B Q8_0 (248,320-token
vocabulary, the MTP head reuses the 540 MB output matrix), `llama-server` with
`--spec-type draft-mtp --spec-draft-n-max 4`, 8 slots, one server at a time
(two 38 GB servers do not fit), 8 prompts of 256 tokens per round, temperature
0, median of 3 rounds of total tokens per second. P is the requests in flight.
The full head was measured before, in the middle of and after the runs; the two
full-head runs agree to 0.4% at P=1.

| Setting | prose P=1 | code P=1 | acceptance prose / code |
|---|---|---|---|
| full head | 44.7 / 44.5 / 44.3 | 52.6 / 52.7 / 52.8 | 0.281 / 0.573 |
| 32768 lowest ids (`spec_vocab_trim:32768`) | 53.1 (+19%) | 58.0 (+10%) | 0.260 / 0.504 |
| 65536 lowest ids | 52.8 (+18%) | 58.4 (+11%) | 0.274 / 0.552 |
| `auto` (30720 ids and the guard) | 51.9 (+17%) | 58.0 (+10%) | 0.262 / 0.506 |
| PR list `mix32` (32768) | 53.1 (+19%) | 53.4 (+1.4%) | 0.266 / 0.437 |
| PR list `mix48` (49152) | 53.5 (+20%) | 54.3 (+3%) | 0.271 / 0.465 |

At P=4 the Thor numbers moved with the time of day: the same full-head server
measured 55.8 and 82.1 tokens per second on prose in two runs of the same job,
so only a comparison inside one stretch of time means anything. Inside one
stretch (the job with `full`, `auto`, 32768, `full`): `auto` against the full
head, prose +9% (61.0 against 55.8) and code -1.7% (62.9 against 64.0, inside
the spread of 3%); 32768 against the second full-head run, prose +8% (88.9
against 82.1). No repeatable loss at P=4.

The acceptance drops a little (prose 0.281 to 0.260, code 0.573 to 0.504 at
32768) and the head saving is larger, so the speed rises. The lowest ids beat
the frequency lists of #31031 on code (0.504 against 0.437) because those lists
were built from answers to chat prompts; they cover English and code worse and
Korean and Chinese better (token coverage of this repository's text: English
documentation 93.0% against 89.9%, C++ 94.0% against 85.1%, Korean 44.5% against
70.7%, Chinese 40.2% against 62.7%, at 32768 ids). Text in a language the
shortlist does not cover is what the guard is for. Output: the greedy text is
the same as the full head for 58 of 96 requests, and the two full-head runs
agree with each other on 59 of 96, so the differences are the numerics of the
batch shape (the verify window differs), as for any change of the draft.

NVIDIA GB10 (the baseline for the default), same model and settings, median of
3 rounds, tokens per second. At one request the gain is clear and repeatable:

| Setting | prose P=1 | code P=1 | acceptance prose / code |
|---|---|---|---|
| full head | 47.7 / 48.8 | 57.6 / 57.4 | 0.277 / 0.572 |
| 32768 lowest ids | 57.3 (+18%) | 63.8 (+11%) | 0.252 / 0.509 |
| 65536 lowest ids | 57.4 (+18%) | 67.0 (+17%) | 0.270 / 0.551 |
| `auto` | 55.9 (+16%) | 63.1 (+10%) | 0.254 / 0.524 |

At P=4 the same full-head server moved by 10% between two runs (prose 91.0 and
75.3, code 88.6 and 80.4), so the P=4 rows only bound the effect: `auto` prose
98.7 (+8% against the better full run), `auto` code 81.8 (between the two
full runs), 65536 prose 97.1 and code 89.5. No repeatable loss. Greedy text
equals the full head for 60 of 96 requests for `auto` and 65536 and for the
second full-head run alike, so the differences are batch numerics, not the
trim. Decision: `auto` is the default for `draft-mtp`. The 65536 size looked
better on code here and equal on Thor; the guard and the eighth rule stay, as
the larger shortlist costs part of the saving on a smaller head.

Upstream invariants. Check them after a bump:

1. `build_lora_mm` is the only place the output head is multiplied for the
   MTP graphs; a model that multiplies its head elsewhere keeps the full head
   (the reduced head is looked up by the weight tensor).
2. A draft that maps its vocabulary with `d2t` ignores the list (upstream
   warns), the list holds target ids.
3. `llm_graph_params::allow_reuse` decides graph reuse; a field that changes
   the graph shape must be compared there.

## Rules for 0060 (memory fit record)

The memory fit (`common_fit_params()`, called by `common_fit_apply()` before
the model loads) changes a local copy of the model and context parameters and
logs what it did. Only the tensor split and the tensor override list, which
are buffers of `common_params`, survive it; the chosen `n_gpu_layers`, the
context size and the reason why the fit gave up do not. 0060 keeps them in
`common_params::localai_fit` (`common/localai-fit-report.h`, header only), so
`grpc-server.cpp` reads them from `server_context_impl::params_base` after the
load and builds the `memory_fit` object of the load result
(`fit_report.h`, tested by `fit_report_test.cpp`). The patch changes no
decision of the fit and has no switch. `prepare.sh` probes the field
(`LOCALAI_HAS_FIT_REPORT`); a fork without the patch returns no report.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| R1 | `localai-fit-report.h` in `common.h` | The include and the field `localai_fit` after `fit_params_target`. |
| R2 | `localai_fit_report_begin` in `common.cpp` | `common_fit_apply()` clears the record, then records the inputs and keeps the status that `common_fit_params()` returns (upstream discards it). |
| R3 | `localai_fit_report_end` in `common.cpp` | Records `n_gpu_layers` and `n_ctx` after the fit. |
| R4 | `localai_fit_last_message()` in `fit.cpp` | Each catch block of `common_fit_params()` keeps the exception message ("n_gpu_layers already set by user to 999, abort", ...). |
| R5 | `n_ctx_loaded` in `common.cpp` | The size of the context that `common_init_result` created. |
| R6 | `localai_fit` in `server-context.cpp` | `server_context_impl::load_model()` copies the record from its `params_base` to the caller's `params`. |

The record also keeps the tensor split and the override list that the fit
wrote (they live in buffers of the server's own copy of the parameters, which
the caller cannot reach). `grpc-server.cpp` takes the rest from the loaded
model: the GPU devices
(`llama_model_n_devices`, `llama_model_get_device` from `src/llama-ext.h`),
the layer count, and the per-device layer counts that the fit writes to
`tensor_split` with two or more GPUs. A layer counts as "experts in host memory" when an override
with a host buffer type matches its FFN tensors (`blk.N.ffn_...`); a pattern
without a layer number (`cpu_moe`) counts every layer.

Upstream invariants it relies on. Check them after a bump:

1. `common_fit_apply()` is the only caller of `common_fit_params()` for the
   main model, and `common_init_result` passes the caller's `common_params`
   to it by reference (the server's `params_base`).
2. `common_fit_params()` reports every give-up by throwing
   `common_params_fit_exception` or `std::runtime_error` inside
   `common_params_fit_impl()` and catching it.
3. The fit writes per-device layer counts to `tensor_split` only with two or
   more devices, and its overrides use `blk\.N\.ffn_...` patterns with the
   CPU buffer type for host memory.
4. `n_gpu_layers` -1 means auto to the fit and all layers to the loader; the
   fit gives up when it is anything else ("already set by user").

Drop 0060 when upstream returns the fit's decisions to the caller (probe: a
result struct or out-parameter of `common_fit_params()` or
`common_fit_apply()`), and read that instead.

## Rules for 0061 (fit_stream)

Upstream's fit (`common/fit.cpp`) compares the model with the free memory of
the GPUs only and treats host memory as unlimited. It never sets the MoE
cache, the load mode or repacking. With `--repack` (on by default) and the
pinned host buffer of a GPU backend (unless `--no-host`), the host weights are
copied to ordinary memory: only tensors in the default CPU buffer type stay
backed by the mapping (`llama-model.cpp`, the `buffer_from_host_ptr` branch
where the weight buffers are created). So a MoE model larger than RAM runs out of memory instead of
reading its experts from the file.

0061 runs after the fit, in `common_fit_apply()`, from
`common/localai-fit-auto.cpp`:

1. It skips everything when the fit left every layer on a GPU and no tensor
   override points to host memory (a model that fits keeps upstream's path and
   load time; `on` still streams), and when the fit reported an error.
2. It measures the model again with the fitted parameters
   (`common_get_device_memory_data()`, a `no_alloc` load).
3. MoE cache: when expert weights stay in host memory and `moe_cache_size` is
   0 (and there is no draft or MTP model), it reserves a cache of a quarter of
   the host weights, at most 4 GiB, in steps of 256 MiB, and runs the fit again
   with the cache set: the cache is part of the memory of the context, so the
   fit gives it room by keeping fewer experts on the GPU. It halves the cache
   up to twice when that does not fit, and goes back to the first fit when no
   size works. (Sizing the cache from the memory the fit left free finds almost
   none: the fit fills each GPU up to its margin.)
4. Host memory: when the weights, context and compute buffers in host memory
   (plus everything on an integrated GPU, which shares the RAM) exceed the
   available RAM less 2 GiB, it streams: load mode `mmap` (from `auto` or
   `none`), no repack, no host buffer. A load mode the user set to `mlock`,
   `mmap+mlock` or `dio` is kept, with a warning, and nothing streams. The
   available RAM is `MemAvailable`, capped by the headroom of the process's
   cgroup v2 and of each parent with a `memory.max` (file cache counts as free).
   A CPU-only load, where the fit gives up, takes the same path.
5. While streaming, the loader maps the expert tensors with random access
   advice and without `MAP_POPULATE` (`src/localai-stream.h`), and the CPU
   `MUL_MAT_ID` asks the kernel to read the experts the op selected, all at
   once, in 128 KiB steps (`ggml/src/ggml-cpu/localai-expert-readahead.h`).
6. It records what it did in `common_params::localai_fit` (0060), which the
   `memory_fit` report returns.

The no-repack and no-host step sits behind one function,
`localai_fit_stream_plain_mmap_path()`, which returns true today. A
disk-backed host MoE cache (upstream #33248) keeps the experts out of the host
buffers and uploads faster from pinned memory, so a backport of it makes that
function return false while its cache is on.

Switches: `common_params::localai_fit_stream` (0 off, 1 auto, 2 on, -1 unset;
model option `fit_stream`). The field wins; unset, the environment variable
`LLAMA_LOCALAI_FIT_STREAM=off|auto|on` gives the default, then auto.
`grpc-server.cpp` sets the field from the model option, else from the instance
default `LOCALAI_FIT_STREAM` (an invalid value is ignored with a warning), so
that the option of a model wins.

Modes. `auto` streams only when the host weights do not fit in the available
RAM; `on` always streams. `off` is not upstream's behaviour: a load whose host
weights do not fit in the available RAM would otherwise be paged in from disk
by the kernel (a plain mmap), so `off` refuses it. `localai_fit_auto_apply()`
sets `common_params::localai_fit.refusal`, and `common_init_result` stops
before it loads the model; `grpc-server.cpp` puts the message in the load error
("model does not fit in memory and disk streaming is disabled (fit_stream:
off): it needs N MiB of host memory and M MiB are available"). With `off` it
does no MoE cache reservation and no mapping change. A model that fits, or that
the fit left entirely on the GPUs, takes the upstream path. Nothing in
`fit_stream` writes to disk: no usage profile, sidecar file or trace exists. A
feature that writes would be a separate switch, off by default. For A/B tests:
`LLAMA_LOCALAI_STREAM_MADV=0` keeps upstream's mapping advice while streaming,
`LLAMA_LOCALAI_EXPERT_READAHEAD=0` turns the read-ahead off (fit_stream sets it
to 1 when it streams, unless it is set).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `localai_fit_stream` in `common.h` | The switch field. |
| F2 | `localai_fit_auto_apply` in `common.cpp` | Runs fit_stream after `common_fit_params()`; the include. |
| F2b | `localai_fit.refusal` in `common.cpp` | `common_init_result` stops before loading when `fit_stream` off refused the load. |
| F3 | `localai-fit-auto.cpp` in `common/CMakeLists.txt`, `localai-stream.cpp` in `src/CMakeLists.txt` | Build the new files. |
| F4 | `localai_stream_active` in `llama-model-loader.cpp` | `init_mappings()` adds the expert tensor ranges to the ranges it gives `llama_mmap` (random advice, no populate) while streaming. |
| F5 | `localai_expert_readahead` in `ggml-cpu.c` | After `MUL_MAT_ID` groups the rows by expert (thread 0), the read-ahead of the selected experts. |

Upstream invariants it relies on. Check them after a bump:

1. `common_fit_apply()` gets the `llama_model_params` and
   `llama_context_params` that `common_init_result` then loads with.
2. `common_get_device_memory_data()` returns one entry per device of the
   model, then the host, each with model, context and compute bytes.
3. `llama_mmap` maps a "lazy" range with `POSIX_MADV_RANDOM` and leaves out
   `MAP_POPULATE` when any such range exists; the WILLNEED prefetch covers the
   rest of the file.
4. Host tensors in the default CPU buffer type are backed by the mapping when
   the load mode maps the file (`buffer_from_host_ptr`).
5. In `ggml_compute_forward_mul_mat_id`, thread 0 fills `matrix_row_counts`
   before the barrier, and expert `e` of `src0` is `nb[2]` bytes at
   `e * nb[2]`.

Measured on a 16-core x86 host without a GPU, Qwen3-30B-A3B Q4_K_M (17.3
GiB file, 18396 MiB in host memory with a 4096 context), 16 threads, varied
token ids (a repeated token selects the same experts every step and hides the
cost of streaming), page cache dropped before each run, two runs each:

| Setting | Memory limit | Load | pp64 or pp256 t/s | tg t/s | Major faults |
|---|---|---|---|---|---|
| fit_stream off | none | 6.2 s | 297, 291 (pp256) | 20.0, 19.9 | 18 |
| fit_stream auto (does not stream) | none | 6.4 s | 291, 289 (pp256) | 19.8, 19.9 | 13 |
| fit_stream off | cgroup 10 GiB | killed (out of memory) after 8 s | - | - | - |
| auto: mmap, no repack, no host, random advice, read-ahead | cgroup 10 GiB | 1.0 s | 182, 189 (pp64) | 11.7, 11.6 | 800 |
| same without the read-ahead | cgroup 10 GiB | 3.9 s | 202, 202 (pp64) | 6.1, 6.1 | 2.55 M |
| same with upstream's advice (populate, sequential) and no read-ahead | cgroup 10 GiB | 12.0 s | 6.3, 6.3 (pp64) | 0.14, 0.15 | 120 k |
| auto (streams) | cgroup 6 GiB | 0.9 s | 15.8, 16.4 (pp64) | 5.6, 5.6 | 2.4 k, 3.0 k |
| fit_stream on (streams although RAM is enough) | none | 1.0 s | 375, 386 (pp256) | 17.2, 17.5 | 353, 118 |

The random advice is what makes streaming usable (upstream's
`MAP_POPULATE` and sequential read-ahead thrash once the file does not fit),
and the read-ahead doubles decode on top of it. When the model fits, streaming
costs about 13% of decode on this host (no repacked kernels), which is why
`auto` streams only when the host weights do not fit. Without a memory limit
fit_stream measures once more at load (about 0.2 s) and changes nothing.
Turning repacking off changes the CPU kernels used for the host weights, so
streamed output is not bit-identical with a repacked load; the advice and the
read-ahead are only hints.

Through LocalAI's `llama-cpp` grpc-server (CPU build, same model, a
`LoadModel` and one 128-token `Predict` with a 73-token prompt): without a
limit and with `fit_stream` auto, the load result carries `memory_fit` with
`status` `unchanged`, `streaming` false, and decode runs at 18.4 tokens per
second (18.6 with an explicit `gpu_layers: 999`, `auto_layers` false). Under a
10 GiB cgroup limit, auto reports `status` `adjusted`, `streaming` true,
`load_mode` `mmap`, `repack` false, `no_host` true, 18167 MiB needed against
10170 MiB available, and decodes at 10.8 tokens per second; with
`fit_stream:off` the backend is killed and the load fails. `fit_stream:on`
without a limit streams as well (14.1 tokens per second).

MoE cache on NVIDIA Thor (sm_110, unified memory, `llama-bench`-like probe
with 512 prompt and 128 generated tokens of varied token ids), Ornith 1.5
35B-A3B Q8_0 (37.8 GB), context 8192, fit target 90 GiB so that the fit must
keep experts in host memory (9 layers without a cache; no real out-of-memory
case exists on this 122 GB host):

| Setting | Layers with experts in host memory | Decode t/s (3 runs) |
|---|---|---|
| no cache (`fit_stream` off) | 9 | 26.2, 26.8, 26.4 |
| `fit_stream` auto: reserves 1536 MiB and fits again | 11 | 33.6, 33.6, 32.2 |
| explicit `moe_cache_mib` 2048 | 12 | 38.5, 42.3 |
| explicit `moe_cache_mib` 8192 | 19 | 38.4, 38.2 |

A cache set after the fit, from the memory the fit left free, would be almost
empty: the fit fills each GPU up to its margin (233 MiB left here). That is
why 0061 reserves the cache and fits again. A model that fits (Qwen3-8B
Q4_K_M, 37 of 37 layers on the GPU) is not touched by `auto`: same layers,
prompt 1277 and decode 40.0 t/s with `fit_stream` off, 1279 and 40.2 with auto
(3 runs each, within 1%).

The three modes on a model that does not fit, with `LLAMA_LOCALAI_RAM_MIB=20000`
(a 20000 MiB RAM budget) for the 37.8 GB model on Thor, 64 prompt and 16
generated tokens:

| Mode | CPU only | With the GPU (experts of 11 layers in host memory, 1536 MiB cache) |
|---|---|---|
| `off` | load refused: "model does not fit in memory and disk streaming is disabled (fit_stream: off): it needs 35834 MiB of host memory and 20000 MiB are available (2048 MiB are kept free)" | load refused (needs 35850 MiB) |
| `auto` | streams (mmap, no repack, no host buffer): 6.7 t/s | streams: 27.5 t/s |
| `on` | streams: 10.3 t/s | streams: 22.3 t/s |

Not done: reading ahead the experts of layer l+1 from the choices of the
previous token, the read-ahead in the MoE cache copy callback, a contiguous
per-expert file layout and #33248 itself.

## Rules for 0008

Scope: `common/` only. New files `common/gbnf-to-lark.{h,cpp}` (the
translation); additions to `common/llguidance.cpp` (the sampler); small hooks
in `common/sampling.cpp`, `common/sampling.h`, `common/common.h` and
`common/CMakeLists.txt`. No change to `src/`, the server or GBNF itself.

With `grammar_llguidance` off (the default), sampling goes through the
upstream code. Three changes reach the existing llguidance path (the
JSON-schema grammars LocalAI sends with `%llguidance`), and only when such a
grammar is in use:

- the llguidance tokenizer marks added (user-defined) tokens such as
  `<tool_call>` special: a grammar matches them by id, not by text
  (`common_llg_token_is_special`);
- the end token of the llguidance tokenizer is EOT only when EOT ends the
  generation, EOS otherwise: gpt-oss has `<|end|>` as EOT but goes on after
  it (`<|end|><|start|>assistant...`), and llguidance stops the grammar at its
  end token;
- the one-token fast path: when the mask is not computed yet and at most 8
  candidates are left, each one is checked with `llg_matcher_validate_tokens`
  instead of computing the mask over the whole vocabulary.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| L1 | `grammar_llguidance` in `common.h` | The field, off by default. |
| L2 | `llama_sampler_init_llg_from_gbnf` in `sampling.cpp` | In `common_sampler_init`, before the GBNF branch: for an `OUTPUT_FORMAT` or `TOOL_CALLS` grammar that is GBNF, try llguidance; on failure log a warning and go on to the upstream GBNF branch, now guarded by `!grmr`. |
| L3 | `grammar_on_llg` in `sampling.cpp` | The upstream prefill loop skips the llguidance sampler, which prefills itself. |
| L4 | `common_llg_token_is_special` in `llguidance.cpp` | The tokenizer change above. |
| L5 | `LLG_FAST_PATH_MAX` in `llguidance.cpp` | The fast path above, in `llama_sampler_llg_apply`. |
| L6 | `llama_sampler_llg_gbnf` in `llguidance.cpp` | The sampler of a translated grammar: lazy triggers, prefill, fast path, GBNF shadow and fallback. The last 8 compiled grammars are kept per process and cloned, since an agent sends the same tool set every turn (Qwen3-Coder format, 128 tools: 430 ms to compile, 19 ms from the cache). |

Upstream invariants it relies on. Check them after a bump:

1. GBNF syntax as `llama-grammar.cpp` parses it, and the generators emit only
   `<[id]>` and `!<[id]>` token references (no `<name>`). A new construct
   makes the translation throw, and the request uses GBNF with a warning.
2. Lazy trigger semantics of `llama_grammar_accept_impl`: token triggers
   (the trigger token is fed to the grammar), patterns matched against the
   text since the start (`^...$` must match all of it), the replay from the
   first non-empty capture group, tokens that start before it fed as a
   partial piece. `llg_gbnf_trigger_find` and the accept function copy this.
3. `common_sampler_init` builds the trigger patterns (`WORD` escaped,
   `PATTERN_FULL` anchored) before the grammar branch, and computes the
   prefill tokens from `params.generation_prompt` after it. The sampler
   computes the same prefill for its GBNF replay.
4. `common_sampler_sample` checks the sampled token alone first (an array of
   one candidate) and applies the grammar to the full array only after a
   rejection. The fast path and the GBNF shadow rely on this.
5. Speculative decoding saves and restores the grammar with
   `llama_sampler_clone` and `llama_sampler_copy`; the sampler has no
   `copy_state`, so the copy goes through clone. The clone copies the
   matcher, the trigger state, the history and the GBNF shadow.
6. The llguidance C API of the pinned version (v1.0.1): `llg_new_matcher`,
   `llg_matcher_validate_tokens`, `llg_matcher_is_stopped`,
   `llg_clone_matcher`.

Why the translation is more than a GBNF to Lark port (keep these when
editing `gbnf-to-lark.cpp`):

- llguidance runs a rule one byte per Earley step and stops at 50000 items
  per mask. The "text until a delimiter" and trigger-scan automata of the
  generated grammars (one rule per state) are right-linear, so each group
  becomes regex terminals by state elimination; token steps stay rules.
- llguidance lexes greedily and never backtracks. A text terminal that may
  hold part of its delimiter would swallow it, so a sequence "group rest"
  folds the rest into a copy of the group (`fold_group_suffixes`). Where
  lexeme boundaries still differ between alternatives (two templates of the
  tree: an undeclared-tool alternative in LFM2.5, the header literals of
  muse-glimmer), the GBNF shadow catches the rejection and the request goes on
  on GBNF.
- llguidance matches a special token only by id. A literal that spells one
  also accepts the token, and free text (`[^...]`, `.`) also accepts the
  special tokens the grammar does not name with `<[id]>`, except
  end-of-generation tokens.
- A llguidance lexeme never matches the empty string, so a regex terminal of
  the state elimination that can be empty is written `TERM?`: two special
  tokens in a row have no text between them.

The check: `llg_template_grammars_check.cpp` (ctest with
`-DLLAMA_GRPC_BUILD_TESTS=ON` and llguidance) builds the tool grammar of every
template in `models/templates` for a fixed tool set, through the server path
(chat session, trigger conversion), with the vocab files of the tree. It
translates and compiles each grammar and replays free text, the call the
template renders, the call glued to text (a trigger inside a token), and a
call with a wrong argument, token by token on both engines, with a
clone-and-restore halfway. It fails when a grammar does not translate or
compile, or when the engines disagree. CI runs it on every pull request
that touches `backend/cpp/llama-cpp` (`tests-llama-cpp-llg-templates` in
`test-extra.yml`), through `llg-template-check.sh`: a CPU build of the pin
with the patches and llguidance, no gRPC. The same script runs locally
(`LLGUIDANCE_PREBUILT=<dir>` skips cargo). By hand on a built tree:

```
llg_template_grammars_check llama.cpp/models/templates \
  llama.cpp/models/ggml-vocab-qwen35.gguf llama.cpp/models/ggml-vocab-llama-bpe.gguf \
  llama.cpp/models/ggml-vocab-gemma-4.gguf
```

`LLG_CHECK_ONLY=<name>` runs one template, `LLG_CHECK_DUMP=<dir>` writes the
GBNF and Lark of each, `LLG_CHECK_SHOW=1` prints the rendered call.

Drop 0008 when upstream runs its generated grammars on llguidance with lazy
triggers (probe: `llguidance` next to `grammar_lazy` or `grammar_triggers` in
`common/sampling.cpp` or `common/llguidance.cpp`), or when the generators can
emit llguidance grammars directly. If upstream changes `common_llg`, the
tokenizer in `llguidance.cpp` or the grammar branch of `common_sampler_init`,
re-port L2 to L5 from the anchors above.

## Rules for 0014 (CUDA MMVQ weight staging before the PDL wait)

Scope: the CUDA backend, NVIDIA Hopper and newer (the archs where ggml uses
programmatic dependent launch, `GGML_CUDA_USE_PDL`). New file
`ggml/src/ggml-cuda/localai-pdl-stage.cuh`; hooks in `mmvq.cu` and one field
in `common.cuh`. HIP, MUSA and older archs compile to the upstream code.

With PDL a kernel can be resident while the kernels before it still run;
`ggml_cuda_pdl_sync()` makes it wait for them. Upstream `mul_mat_vec_q`
waits before it touches any memory, weights included, and never triggers its
successor early. With 0014, a block without MUL_MAT_ID ids computes its src0
offset from the block index, prefetches all of its src0 rows (and the fused
gate rows) into L2, then waits. After the main loop it calls
`ggml_cuda_pdl_lc()`, so the next kernel can launch during the reduction and
the store. Arithmetic and summation order are unchanged: results are
bit-identical.

Safety: the code before the wait can overlap any earlier kernel of the chain,
not only the previous one (a kernel such as `quantize_q8_1` triggers its
successor at its start). So it reads only tensors in a buffer with usage
`GGML_BACKEND_BUFFER_USAGE_WEIGHTS`, which no kernel of the graph writes.
A quantized KV cache or any compute tensor as src0 keeps the upstream order.
The early trigger is safe because a dependent kernel still waits for the full
completion of this one (`griddepcontrol.wait` semantics) before it reads dst,
and the code before its own wait never writes.

`LLAMA_LOCALAI_PDL_STAGE` (read once per process): `0` runs the upstream
code, `1` (default) stages weights, `2` stages any src0. `2` exists for
`test-backend-ops`, which does not allocate its tensors as weights. The model
option `localai_pdl_stage` writes `1` (`true`) or `0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| P1 | `localai_pdl_stage` in `ggml_cuda_mm_fusion_args_device` (`common.cuh`) | One `int` field that carries the staging bits to the kernel. |
| P2 | `localai_pdl_stage_mmvq` before `ggml_cuda_pdl_sync()` in `mul_mat_vec_q` (`mmvq.cu`) | The L2 prefetch of the block's rows, only without ids. |
| P3 | `localai_pdl_stage_trigger` before `tmp_shared` in `mul_mat_vec_q` | The early launch trigger after the main loop. |
| P4 | `fusion_local.localai_pdl_stage` in `ggml_cuda_mul_mat_vec_q` | Sets the bits from the buffer usage of src0 and of the fused gate. |
| P5 | `#include "localai-pdl-stage.cuh"` at the top of `mmvq.cu` | |

Upstream invariants it relies on. Check them after a bump:

1. `mul_mat_vec_q` calls `ggml_cuda_pdl_sync()` once, before the first read
   of ids, src1 or dst, and the channel and sample of src0 without ids are
   `fastdiv(channel_dst, channel_ratio)` and `fastdiv(blockIdx.z,
   sample_ratio)`.
2. Every thread of the block reaches the line after the main K loop (no early
   return before it), and nothing after it reads an input the next kernel
   can write.
3. Weight tensors live in buffers with usage
   `GGML_BACKEND_BUFFER_USAGE_WEIGHTS` and no graph node writes them.
4. Each PDL-launched kernel calls `ggml_cuda_pdl_sync()` before it reads the
   output of an earlier kernel and writes nothing before it.

Measured on NVIDIA Thor (sm_110) and GB10 (DGX Spark, sm_121), CUDA 13.0,
the same binary with the switch off and on, alternated, 3 runs of
`llama-bench -n 128 -p 0 -r 5 -fa 1`, medians (t/s; spread across runs
under 1%):

| Model | Thor off | Thor on | on/off | GB10 off | GB10 on | on/off |
|---|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | 40.58 | 43.12 | 1.063 | 46.93 | 53.32 | 1.136 |
| gpt-oss-20b MXFP4 | 53.83 | 57.34 | 1.065 | 86.28 | 89.41 | 1.036 |
| Ornith-1.5-35B-A3B Q8_0 (MoE) | 52.05 | 55.49 | 1.066 | 63.78 | 65.64 | 1.029 |

The early trigger alone gave -0.9% to +1.3%, and a prefetch of only the first
weight line of each thread gave +0.2% to +4.2%; the whole-row prefetch is
what helps. In `test-backend-ops perf` a lone MUL_MAT (n 1 to 4) gets slower
on Thor (geomean +7.8%, up to +23% for Q4_K with k = 4096) and is unchanged on
GB10 (geomean -1.4%): with nothing running before the kernel, the prefetch
only adds requests. In a graph the prefetch overlaps the kernels before the
mat-vec. Upstream PDL as a whole gives +0.1% to +1.4% on these devices
(`GGML_CUDA_PDL=0` against the default), so the gain comes from the staging,
not from PDL itself.

Drop it when the pin contains an equivalent: watch for MMVQ code before
`ggml_cuda_pdl_sync()` or a `ggml_cuda_pdl_lc()` in the dense
`mul_mat_vec_q`.

## Rules for 0015 (CUDA few-row MMQ start per GPU)

Scope: the CUDA backend, NVIDIA Thor (sm_110, cc 1100) and GB10 (DGX Spark,
sm_121, cc 1210). New file `ggml/src/ggml-cuda/localai-mmq-few-start.cuh`,
one include and one hook in `mmq-few.cu`. Other GPUs, HIP and MUSA run the
upstream start. No new kernel: it only moves the point where
`ggml_cuda_should_use_mmq_few()` hands a matmul with few src1 columns from
MMVQ to few-row MMQ, so both sides are upstream kernels that
`test-backend-ops` covers. The results are within `test-backend-ops`
tolerance, not bit-identical (the two kernels round differently;
perplexity with 3-token micro-batches moves in the third decimal, for
example Qwen3-8B 5.0268 off, 5.0134 on).

What upstream does at the pin (`ggml_cuda_mmq_few_min_ncols`): on GB10,
few-row MMQ from 2 columns for every type that has a few-row decoder
(IQ4_NL and IQ4_XS from 8), `MUL_MAT_ID` included. On other NVIDIA GPUs from
Ampere on, `MUL_MAT` from 3 to 6 columns by type (Q4_K 4, Q8_0 5, tuned on
an RTX 5090) and `MUL_MAT_ID` after the MMVQ limit (9).

0015 changes, when `LLAMA_LOCALAI_MMQ_FEW_START` is unset or `1`:

| GPU | `MUL_MAT` | `MUL_MAT_ID` |
|---|---|---|
| Thor | Q4_K from 2 (upstream 4), Q8_0 from 4 (upstream 5) | Q8_0 from 6 (upstream 9) |
| GB10 | every type from 3 (upstream 2) | unchanged |

`0` runs the upstream start everywhere. The model option
`localai_mmq_few_start` writes `1` (`true`) or `0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| S1 | `localai_mmq_few_start_min_ncols` in `ggml_cuda_should_use_mmq_few` (`mmq-few.cu`) | Wraps the upstream start from `ggml_cuda_mmq_few_min_ncols`; returns it unchanged when it is 0 (no few-row decoder, or a row too short). |
| S2 | `#include "localai-mmq-few-start.cuh"` at the top of `mmq-few.cu` | |

Upstream invariants it relies on. Check them after a bump:

0. The upstream start also depends on `fp4` (NVFP4 weights on Blackwell,
   ggml-org/llama.cpp#32610). 0015 leaves NVFP4 as upstream: the GB10 rule
   raises a start only to 3, below the NVFP4 start, and the Thor rules name
   Q4_K and Q8_0 only.
1. `ggml_cuda_should_use_mmq_few()` is the only place that decides between
   MMVQ and few-row MMQ for `MUL_MAT` and `MUL_MAT_ID` with 2 to 8 columns,
   and every caller goes through it: the dense and `MUL_MAT_ID` dispatch
   and the graph-sync check in `ggml-cuda.cu`, and the fusion checks in
   `fusion.cu`, so a fused node and its kernel agree.
2. A start the hook returns is only a lower bound: the alignment and
   row-length checks after it still apply, and a matmul that fails them
   runs MMVQ as upstream does.
3. The GB10 entry was measured with 0014 on (MMVQ weight staging). With
   `LLAMA_LOCALAI_PDL_STAGE=0`, MMVQ at 2 columns is slower and the
   upstream start may be the better one.
4. When upstream retunes `ggml_cuda_mmq_few_min_ncols` for Thor or GB10,
   measure again and drop the entry that no longer wins.

Measured on Thor and GB10, CUDA 13.0, the same binary with the switch off
and on, alternated, 3 runs, median t/s (spread between runs under 1% unless
noted), `llama-batched-bench -npp 128 -ntg 64` decode, and `llama-bench -p N
-ub 8 -n 0` for an N-token window in one micro-batch:

GB10 (`llama-batched-bench -npp 128 -ntg 128` decode t/s; window pp2 and
pp3), upstream start vs 0015:

| Model | 1 stream | 2 streams | 3 streams | pp2 | pp3 |
|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | 52.08 / 52.04 (-0.1%) | 94.53 / 98.57 (+4.3%) | 140.20 / 139.69 (-0.4%) | 94.51 / 98.48 (+4.2%) | 142.54 / 142.93 (+0.3%) |
| Llama-3.1-8B Q4_K_M | 52.93 / 52.93 (0.0%) | 96.06 / 100.13 (+4.2%) | 142.61 / 141.83 (-0.5%) | 96.17 / 99.86 (+3.8%) | 144.66 / 145.22 (+0.4%) |
| Ornith-1.5-35B-A3B Q8_0 | 63.30 / 64.34 (+1.6%, spread 2%) | 97.66 / 98.82 (+1.2%) | 124.98 / 125.30 (+0.3%) | 91.31 / 91.10 (-0.2%) | 119.33 / 120.17 (+0.7%) |

At 1 and 3 streams the two settings run the same kernels, so those
differences are noise.

GB10 again with the final patch (`-npp 128 -ntg 64`, 4 streams added), switch
off vs on:

| Model | 1 | 2 | 3 | 4 | pp2 | pp3 | pp4 |
|---|---|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | -0.1% | 91.97 / 95.86 (+4.2%) | -0.6% | -0.6% | 92.26 / 95.84 (+3.9%) | 0.0% | +0.2% |
| Llama-3.1-8B Q4_K_M | -0.3% | 92.99 / 97.27 (+4.6%) | -0.5% | -0.7% | 93.38 / 97.07 (+4.0%) | +0.3% | -0.3% |
| Ornith-1.5-35B-A3B Q8_0 | -0.5% | +1.2% | +0.5% | +0.7% | +0.4% | -1.3% | +0.5% |

From 3 columns up both settings run few-row MMQ on GB10, so the cells
other than 2 streams and pp2 are noise.

Thor (`-npp 128 -ntg 64`), switch off vs on:

| Model | 1 | 2 | 3 | 4 | 6 | 8 | pp2 | pp3 | pp4 |
|---|---|---|---|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | +1.0% | 77.82 / 87.14 (+12.0%) | 97.50 / 125.21 (+28.4%) | +0.4% | +0.3% | -0.1% | 78.58 / 87.83 (+11.8%) | 101.12 / 131.32 (+29.9%) | +1.2% |
| Ornith-1.5-35B-A3B Q8_0 | -0.3% | +1.5% | +0.5% | +2.0% | 163.93 / 174.62 (+6.5%) | 183.52 / 199.90 (+8.9%) | -1.2% (spread 3%) | +1.1% | +0.4% |

Llama-3.1-8B Q4_K_M on Thor measured like Qwen3-8B: 78.86 / 89.54 (+13.5%)
at 2 streams and 99.82 / 129.65 (+29.9%) at 3.

Op level (`test-backend-ops perf`, us per op, Thor, upstream start vs
few-row from 2): Q4_K 4096x4096 at 2 and 3 columns 53.7 and 66.0 vs 32.4,
Q4_K 12288x4096 158 and 204 vs 92, Q8_0 8192x2048 at 2 to 4 columns 60 to
83 vs 51. Losses that kept the table narrow: Q6_K 4096x12288 at 2 and 3
columns 168 and 177 vs 193, the Q8_0 output head (248320 rows) at 2 and 3
columns 2150 vs 2414, Q8_0 `MUL_MAT_ID` at 2 to 4 tokens
(Ornith-1.5-35B-A3B decode at 2 streams 3% to 9% slower). On GB10, MMVQ at 2 columns beats few-row MMQ for
Q6_K 4096x12288 (173 vs 202), Q8_0 4096x4096 (18 vs 24) and Q4_K 4096x12288
(83 vs 92); at 3 columns and up few-row MMQ wins. Moving the GB10 output
heads to 4 columns, or `MUL_MAT_ID` to 3 or 4 tokens, measured 0% to 2.5%
slower and is not in the table.

GB10 `MUL_MAT_ID`, measured and not carried: a later few-row start for
MoE experts (MMVQ below it), against the GB10 start of 0015 (upstream, 2
tokens). Decode t/s, `-npp 128 -ntg 128`, 6 alternated rounds, median;
the spread between rounds is under 1% in every cell:

| Model | Start | 2 | 3 | 4 | 6 | 8 |
|---|---|---|---|---|---|---|
| Ornith-1.5-35B-A3B Q8_0 | 2 (0015) | 98.79 | 125.69 | 148.56 | 182.59 | 209.67 |
| | 4 | -0.7% | -1.7% | -0.1% | 0.0% | +0.1% |
| | 5 | -0.6% | -1.6% | -3.0% | +0.7% | -0.1% |
| | 6 | -0.6% | -1.7% | -3.0% | +0.9% | +0.1% |
| | 9 (never) | -0.5% | -1.6% | -3.1% | -5.6% | -8.5% |
| OLMoE-1B-7B Q8_0 | 2 (0015) | 246.04 | 308.53 | 355.42 | 442.62 | 517.35 |
| | 4 | -8.0% | -13.6% | 0.0% | +0.1% | +0.1% |
| | 5 | -8.1% | -13.6% | -18.6% | +0.6% | +0.1% |
| | 6 | -8.0% | -13.5% | -18.5% | +0.3% | -0.3% |
| | 9 (never) | -8.1% | -13.6% | -18.5% | -26.9% | -35.6% |

Every token count that moves to MMVQ is slower, and no start is faster
anywhere by more than 1%. gpt-oss-20b (MXFP4 experts, K=2880, which
few-row MMQ does not take) is within 0.2% for every start. At op level
(`test-backend-ops perf`) MMVQ is faster at 2 tokens for the Ornith expert
shapes (Q8_0 512x2048: 14.3 vs 33.6 us; 2048x512: 15.8 vs 29.0 us) and
slower from 4 tokens up (8 tokens: 317 vs 281 us, 303 vs 272 us), but the
2-token gain does not show end to end. On Thor few-row MMQ for `MUL_MAT_ID`
starts at 6 tokens, as in the table above.

Drop or retune it when the pin changes `ggml_cuda_mmq_few_min_ncols` for
these GPUs (probe: a Thor entry, or a GB10 start other than 2).

## Rules for 0016 (CUDA MUL_MAT_ID with 2 to 8 tokens, expert read once)

Scope: the CUDA backend. New file `ggml/src/ggml-cuda/localai-mmvq-moe-group.cuh`
(kernel and host launch), one include and one dispatch branch in `mmvq.cu`.

What upstream does at the pin, for `MUL_MAT_ID` with 2 to 24 tokens:

- Few-row MMQ (`mmq-few.cu`) groups the tokens by expert: one CUDA block
  per (expert, group of up to 8 of its tokens), so each expert is read once
  per window. It covers Q8_0, Q3_K to Q6_K, IQ3_S, IQ4_NL and IQ4_XS. On GB10
  it starts at 2 tokens (8 for IQ4_*), on other NVIDIA GPUs only above the
  MMVQ limit (9 tokens on Ada and newer, `ggml_cuda_mmq_few_min_ncols`).
- Everything else up to 8 tokens runs `mul_mat_vec_q_moe`: one warp per
  (token, slot) pair, so an expert shared by several tokens is read once per
  token. That is MXFP4 and the legacy types on GB10, and every type on Thor
  and other NVIDIA GPUs.

0016 replaces the second case: the grid keeps one CUDA block per pair and
row block; the block of the first pair of an expert computes all pairs of
that expert against one read of the expert rows, and the other blocks exit.

It measured faster only for MXFP4 and Q5_0 on GB10, so those are the default;
the other cases run the upstream kernel. On Thor it was slower for every type
it was measured on (MXFP4 and Q8_0 models; fewer SMs: the leader blocks leave
too little parallelism), and on GB10 Q2_K, IQ4_NL and IQ4_XS lose too. The
default is limited to GB10, so Thor never runs it unless the switch is 1. `LLAMA_LOCALAI_MOE_GROUP_SMALL` (read once): unset = the
default above, `0` = upstream everywhere, `1` = every supported type on every
GPU (Q4_0 to Q8_0, MXFP4, Q2_K to Q6_K, IQ4_NL, IQ4_XS; not NVFP4, not the
shared-expert fusion). The model option `localai_moe_group_small` writes `1`
(`true`) or `0` (`false`); unset leaves the variable alone, so the default
stays `auto`. The model editor shows that default as Auto.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| G1 | `localai_mul_mat_vec_q_moe_group_launch` before `Multi-token MUL_MAT_ID path` in `mul_mat_vec_q_switch_ncols_dst` (`mmvq.cu`) | Launches the grouped kernel and returns, or falls through to the upstream kernel. |
| G2 | `#include "localai-mmvq-moe-group.cuh"` above `mul_mat_vec_q_switch_ncols_dst` | The header uses the type tables of `mmvq.cu` (`get_vec_dot_q_cuda`, `get_vdr_mmvq`), so it is included after them. |

Upstream invariants it relies on. Check them after a bump:

1. `mul_mat_vec_q_switch_ncols_dst` sends `ids && ncols_dst > 1` to
   `mul_mat_vec_q_moe_launch`, with the same strides (`stride_col_y` per
   token, `stride_channel_y` per slot, dst `[row, slot, token]`).
2. The MMVQ dot products `vec_dot_*_q8_1(vx, y, kbx, iqs)` and
   `get_vdr_mmvq` keep their signatures.
3. The fusion struct fields `gate`, `x_bias`, `gate_bias`, `glu_op`,
   `glu_limit` mean what they mean in `mul_mat_vec_q_moe`; with
   `shared_up`, `x_scale` or `gate_scale` set the upstream kernel runs.
4. `ggml_cuda_mmq_few_min_ncols` still leaves MXFP4 out of few-row MMQ.
5. A negative expert id skips the slot and its rows of the result are zero
   (ggml-org/llama.cpp#33618, in `mul_mat_vec_q` and `mul_mat_vec_q_moe`).
   The grouped kernel writes zeros for such an entry and does not group it
   with other entries; the entry of an id below zero never reads weights.
   If upstream adds MXFP4 there, GB10 no longer reaches 0016 and the patch
   can go.

Measured with the switch off (`0`) and on (`1`), same binary, alternated,
2 runs, `llama-batched-bench -npp 128 -ntg 64`, decode t/s (spread under 1%):

| Model, device | 2 seq | 4 seq | 8 seq |
|---|---|---|---|
| gpt-oss-20b MXFP4, GB10, off / on | 132.0 / 133.0 | 198.5 / 211.5 | 256.8 / 288.4 |
| Ornith 35B-A3B Q8_0, GB10, off / on | 99.7 / 99.5 | 149.4 / 149.3 | 211.0 / 211.4 |
| gpt-oss-20b MXFP4, Thor, off / on | 107.3 / 72.5 | 132.2 / 92.2 | 137.0 / 104.1 |
| Ornith 35B-A3B Q8_0, Thor, off / on | 97.6 / 82.8 | 134.0 / 103.7 | 183.5 / 121.2 |

GB10 recheck of the other types (2026-12-02 owner decision: GB10 decides, Thor
checks). OLMoE-1B-7B (64 experts, 8 used); Q4_K_M is the model's own file, the
other types were requantized from its Q8_0 file with `llama-quantize
--allow-requantize` (speed does not depend on the values). `llama-batched-bench
-npp 128 -ntg 64`, decode t/s, switch `0` / `1`, median of 3 alternated runs
(spread under 1.5% unless noted); change of `1` against `0`:

| Experts | 2 seq | 4 seq | 8 seq |
|---|---|---|---|
| gpt-oss-20b MXFP4 (control) | +1.8% | +6.9% | +13.2% |
| Q5_0 | -0.2% | +3.5% | +8.0% |
| Q4_0 | -1.3% | -0.5% | -0.5% |
| IQ4_NL | -1.8% | -1.0% | -1.0% |
| IQ4_XS | +1.1% | -1.0% | +0.2% (-5.2% at 6) |
| Q2_K | -3.7% | -5.4% | -7.9% |
| Q4_K_M (Q4_K and Q6_K), Q6_K, Q8_0 | within +-1% | within +-1% | within +-1% |

Q4_K, Q5_K, Q6_K and Q8_0 do not reach the kernel on GB10 (few-row MMQ takes
them from 2 tokens), so they are unchanged. Q5_0 is the one other type that
wins, so the GB10 default covers MXFP4 and Q5_0. Q4_1 and Q5_1 were not
measured and stay off. A Q5_0 MoE model was not measured on Thor; the default
does not reach Thor. `test-backend-ops -o MUL_MAT_ID` passes with the switch
`0` and `1` on GB10.

Ornith on GB10 does not change because few-row MMQ already takes its Q8_0
experts. Single-stream decode does not change (one token never reaches the
kernel). `test-backend-ops -o MUL_MAT_ID` and `-o MUL_MAT_ID_FUSION` pass
with the switch on (`1`) on Thor, GB10 and, for an earlier tree, ROCm
gfx1151. A rewrite with the tokens as compile-time columns was faster than
this kernel on Thor for gpt-oss but still slower than upstream (verify-window
proxy `llama-perplexity -ub 8`: 14.2 s upstream, 18.1 s grouped), so it was
not kept.

Drop it when the pin contains an equivalent: few-row MMQ for MXFP4, or an
expert-grouped MMVQ MoE path.

## Rules for 0020 (drop the page cache after a buffered load)

Scope: `llama_model_loader::load_all_data()` when the load is buffered (no mmap,
no direct I/O) and one of the buffers it fills belongs to an integrated GPU
(`GGML_BACKEND_DEVICE_TYPE_IGPU`: CUDA with `prop.integrated`, Vulkan iGPU,
SYCL iGPU). Linux only; other systems compile the hook to nothing. New file
`src/localai-page-cache.h`; three hooks in `llama-model-loader.cpp`.

Why: ggml-cuda reports `mmap_support = false` for an integrated GPU, so the
loader reads every tensor with `read()` into a staging buffer and copies it to
the device buffer. The kernel keeps what `read()` returned, so after the load
the page cache holds the whole model file and the device buffers hold a second
copy, in the same physical memory. The kernel gives page cache back when
memory runs short, but not always fast enough for a large `cudaMalloc` or a
second model that loads next. The patch calls `posix_fadvise(POSIX_FADV_DONTNEED)`
for each tensor right after it was copied and once for the whole file after the
last tensor (read-ahead brings back pages of tensors that were released before).
The call is a hint for clean unmapped pages: mapped pages stay (a partial
offload with mmap does not reach this code) and a failure is ignored. No
arithmetic changes, so results are identical.

Not covered: a discrete GPU keeps the cache (its weights are in separate
memory, and a reload of the model is faster from cache); Apple Metal wraps the
mapped file without a copy, so there is no second copy. When the same model
loads again, it is read from disk: that is the price of the freed memory.

`LLAMA_LOCALAI_DROP_PAGE_CACHE` (read once per process): `0` runs the upstream
loader, anything else or unset drops the cache on an integrated GPU (the
default). The model option `localai_drop_page_cache` writes `1` (`true`) or `0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| D1 | `localai-page-cache.h` in `llama-model-loader.cpp` | The include. |
| D2 | `localai_drop_cache` before `read_buf` in `load_all_data()` | The decision, once per call: not mmap, switch on, an integrated GPU among the buffers. |
| D3 | `the tensor has its own memory now` | The drop of one tensor's range after it was read (not for tensors that come from a mapping). |
| D4 | `read-ahead brought back pages` | The drop of the whole file after the last tensor. |

Upstream invariants it relies on. Check them after a bump:

- `llama_file::file_id()` and `has_direct_io()` exist and `file_id()` is the file descriptor.
- `load_all_data()` reads tensors that are not mapped with `file->read_raw*()` in the `else` branch of `from_mapping`, and a tensor has its own memory when the loop turn ends.
- The CUDA (and Vulkan) backend reports an integrated GPU as `GGML_BACKEND_DEVICE_TYPE_IGPU`.

Upstream watch: ggml-org/llama.cpp#32992 does the same for every buffered load
(`llama_file::drop_cache()`, called after each tensor and once per file). Drop
0020 when the pin contains it.

Measurements (Thor, sm_110, 128 GB shared memory; `llama-bench -ngl 99 -p 0 -n 32`,
the file evicted from the cache before each run, switch on and off alternated, 3
pairs per model, same binary):

| Model | Page cache after load, off | Page cache after load, on | Lowest free memory during load, off / on | Load time, off / on | Decode tg32 t/s, off / on |
|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M (5.0 GB) | +4.9 GB | +0.0 GB | 30.1 to 30.5 GB / 34.3 to 35.0 GB | 4.5 s / 5.0 to 5.5 s | 42.0 to 42.3 / 41.7 to 42.0 |
| gpt-oss-20b MXFP4 (12.1 GB) | +11.8 GB | +0.0 GB | 17.9 to 18.1 GB / 26.2 to 27.8 GB | 7.2 to 7.3 s / 8.4 to 8.7 s | 54.1 to 54.2 / 53.3 to 54.0 |

The patch keeps the whole model file out of the page cache: free memory after the
load is higher by the size of the file, and the peak during the load by 4 to 9 GB.
GB10 (the baseline), same method (`-n 128 -r 3`, 3 pairs per model):

| Model | Page cache after load, off | Page cache after load, on | Lowest free memory during load, off / on | Load time, off / on | Decode tg128 t/s, off / on |
|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M (5.0 GB) | +4.9 GB | +0.0 GB | 34.7 GB / 39.4 to 39.6 GB | 12.0 to 12.2 s / 11.9 to 12.1 s | 51.6 to 51.8 / 51.6 to 51.9 (means 51.71 / 51.77) |
| gpt-oss-20b MXFP4 (12.1 GB) | +11.8 GB | +0.0 GB | 5.0 to 5.3 GB / 15.5 to 16.9 GB | 13.9 to 14.4 s / 14.0 to 14.7 s | 85.3 to 86.6 / 86.4 to 86.6 (means 86.04 / 86.51) |

On GB10 decode is unchanged (+0.1% and +0.5%, inside the spread) and the load is
not slower, while the lowest free memory during the load is higher by 5 GB and
10 GB. Costs: on Thor the load takes about 1 s longer per 5 to 12 GB (a
`posix_fadvise` call per tensor), and on both the cache stays cold for the next
load of the same file. The Thor decode numbers above were 0.1% to 1.7% lower with
the patch; GB10 does not show it, so it is read as noise. It is a memory saver, not
a speed patch. Default on, because GB10 shows the benefit (the whole file leaves the
page cache, so a larger model or context fits) with decode and load time unchanged.
`LLAMA_LOCALAI_DROP_PAGE_CACHE=0` or the model option `localai_drop_page_cache:false`
turns it off, for example when the same large model is loaded again and again.

## Rules for 0021 (sampling without the full candidate array)

Scope: `common/sampling.cpp`, every backend (the sampling runs on the host).
New file `common/localai-fast-sample.h`; hooks in `sampling.cpp`.

`common_sampler_sample()` fills a candidate array of `n_vocab` entries from
the logits row and runs the sampler chain on it. With a 150K to 250K
vocabulary the fill and the top-k sort over it are host time between two
decode steps, paid once per sampled row: per slot at every step, and per
row of a speculative verify. 0021 picks, per sampler at init, one of two
shortcuts:

- Argmax. The chain ends with the greedy sampler (the condition of
  `common_sampler_init`: temperature 0, or top-k 1 last), and every other
  sampler in it keeps the largest logit (top-k, top-p, min-p, top-n-sigma,
  temperature) or is a no-op in its configuration. `common_sampler_sample()`
  returns the argmax of the row. The candidates are built from the same row,
  with the same chain, only when a caller asks for them
  (`common_sampler_get_candidates()`).
- Top-k prefix. Every sampler before the first top-k with `0 < k <= 256` is a
  no-op in its configuration (penalties 1/0/0, DRY multiplier 0,
  top-n-sigma <= 0, typical-p >= 1, top-p >= 1, min-p <= 0, XTC off). The k
  largest logits are selected from the row with a heap, sorted in descending
  order and marked sorted, which is the state upstream's top-k leaves; the
  whole chain then runs on them as usual (top-k sees a sorted array of size k
  and does nothing). This covers the default server chain at any temperature
  and the samplers of the drafters (draft-simple, MTP, EAGLE-3: top-k 10).

Exactness: both shortcuts give up, and the row takes the upstream path, when
the order is not unique (a logit equal to the largest one, or to the k-th
largest one, inside or outside the selection), when the row has a NaN, and
when a backend sampler already worked on the row. A sort with ties is not the
same across algorithms, so this keeps the tokens equal to upstream's. They
are never used with a logit bias (user biases or suppressed tokens), a
reasoning budget, or mirostat; the argmax is not used while a grammar
applies, and the top-k prefix not when the grammar is applied first. With
`LLAMA_LOCALAI_FAST_SAMPLE=0` (read once per process) every call takes the
upstream path. The model option `localai_fast_sample` writes `1` (`true`) or
`0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `#include "localai-fast-sample.h"` in `sampling.cpp` | The header. |
| F2 | `localai_fast_sample lfast` in `struct common_sampler` | The choice and the lazy-candidates state, after `rng`. |
| F3 | `.lfast   = */ localai_fast_sample_init` in `common_sampler_init()` | The choice, from the parameters, once per sampler. |
| F4 | `.lfast   = */ gsmpl->lfast` in `common_sampler_clone()`, `dst->lfast` in `common_sampler_copy()` | A clone or a copy keeps the choice. |
| F5 | `localai_fast_sample_argmax`, `localai_fast_sample_top_k` before `gsmpl->set_logits(ctx, idx)` in `common_sampler_sample()` | The shortcuts; the upstream fill runs when neither applies. |
| F6 | `build the candidates the argmax skipped` in `common_sampler_get_candidates()` | Builds the candidates of an argmax sample on demand. |

`sampling.cpp` gets 24 added lines and loses none; the header has 209.

Upstream invariants it relies on. Check them after a bump:

1. `common_sampler_init()` puts the logit bias sampler first (user biases and
   `llama_vocab_get_suppress_tokens()`), then `params.samplers` in order, then
   the greedy sampler under the condition the header copies, else `dist`.
   A new sampler type is not a no-op for the header (`default:` returns
   false), so it turns the shortcuts off until it is added.
2. The no-op conditions in `localai_fast_sample_noop()` match the early
   returns of the samplers in `src/llama-sampler.cpp`.
3. `llama_sampler_top_k_impl()` does not sort an array marked sorted and only
   sets its size to k.
4. `set_logits()` is the only filler of `cur`, and it uses the backend
   sampler's probabilities, logits or candidates when
   `llama_get_sampled_*_ith()` return them; the shortcuts check the same three.
5. `common_sampler` is initialised positionally up to `rng`; F2 is the next
   member.
6. Callers read the candidates of the last sample through
   `common_sampler_get_candidates()`, not through `cur_p` directly.

Measured with `llama-server` from one binary (`-np 8 -c 32768 -fa on`), the
switch off and on in two servers, alternated, 8 prose prompts of 192 tokens
per round, total tokens per second, medians of 3 rounds (spread in brackets):

| Model, setup | NVIDIA GB10 off / on | Thor off / on |
|---|---|---|
| Qwen3-8B Q4_K_M, temperature 0, 1 stream | 48.9 [48.7-49.0] / 50.3 [50.0-50.3], +2.7% | 42.2 / 42.2, 0.0% |
| same, 8 streams | 275.1 / 285.6, +3.8% | 246.3 / 245.8, -0.2% |
| Qwen3-8B, temperature 0.7 seed 42, 1 stream | 48.5 / 50.0, +2.9% | 42.0 / 42.3, +0.6% |
| same, 8 streams | 270.8 / 280.9, +3.7% | 246.3 [246.1-247.9] / 251.5 [251.3-251.6], +2.1% |
| Qwen3-8B + Qwen3-0.6B draft, `n_max` 8, 1 stream | 46.5 / 47.2, +1.5% | 34.3 / 34.8, +1.6% |
| Ornith-1.5-35B-A3B Q8_0, `draft-mtp`, 1 stream | 48.6 [47.0-49.7] / 50.0 [47.8-50.5], +3.0% (6 rounds; first run of 3: +0.1%) | 44.3 / 42.9, -3.2% (3 rounds) |

At 1 stream the output of every request was identical with the switch off
and on (temperature 0 and temperature 0.7 with a fixed seed; with 8 streams
the text depends on the batching in both settings).

Thor MTP: one run of 3 alternated pairs was lower with the switch on in all 3
(44.3/43.0, 42.2/40.6, 44.4/42.9 tok/s off/on). On GB10, the baseline, a rerun
of 6 alternated rounds was faster with the switch on in 6 of 6 pairs (+1.5% to
+3.6%), with 48 of 48 outputs identical. Thor blocks the default only on a
repeatable loss of more than about 3%; the Thor rerun has not run yet. If it
confirms the loss, keep the drafters' samplers (`common/speculative.cpp`:
top-k alone, or top-k then temperature) on the upstream path in
`localai_fast_sample_init()`. `LLAMA_LOCALAI_FAST_SAMPLE=0` turns the patch off.

## Rules for 0022 (graph arenas per ubatch shape, backport of #31156)

Scope: `src/llama-context.cpp` and `.h`, `src/llama-graph.h`,
`ggml/src/ggml-backend.cpp`, `ggml/src/ggml-alloc.c` and their headers. The
pull request is at head `cd9748c6906b3758e016647ccaeb0d98737e4004`; the patch
is its source part, regenerated on the pin and the patches before it, without
the `tests/test-alloc.cpp` cases.

Upstream keeps two built graphs (`gf_res_prev[n_outputs > 0]`). When the
shape of the ubatch changes, as it does at every step of speculative decoding
(the number of drafted tokens changes) and whenever a stream starts or ends,
the graph is rebuilt, split again and its CUDA graph captured again. The pull
request keeps an LRU of graph arenas, one per topology, up to
`clamp(8 * n_seq_max, 16, 64)`. A ubatch of `n_ubatch` tokens runs on the main
scheduler as before; a smaller one gets a scheduler of its own, created on
first use, that allocates its graph in the compute buffers of the main
scheduler (`ggml_backend_sched_share_buffers()`); `ggml_backend_sched_acquire()`
tells whether another scheduler allocated in those buffers since, in which
case the graph is allocated again (the graph itself is kept).

LocalAI changes, in `llama-context.cpp`:

| Hook | Anchor (grep) | What it does |
|---|---|---|
| A1 | `localai_graph_arenas_mode()` before the `llama_context` constructor | `LLAMA_LOCALAI_GRAPH_ARENAS`, read once per process: `0` off, `1` (unset) the default, `2` the pull request as it is. |
| A2 | `LLAMA_LOCALAI_GRAPH_ARENAS=0 keeps two graphs` in the constructor | Off: two arenas, both on the main scheduler. |
| A3 | `a prompt ubatch (not every token is an output)` in `process_ubatch()` | Mode `1`: a ubatch where not every token is an output (a prompt) runs on the main scheduler. |

Why A3: a prompt ubatch rarely repeats its shape, so the scheduler the pull
request creates for it is set up and not used again. In
`llama-batched-bench` (128-token prompts) that made prompt processing 3.4%
slower at 1 and 2 sequences, about 4 ms per prompt. Decode and speculative
verify ubatches output every token, so they keep their arenas. A prompt still
takes an arena slot for its graph (the LRU evicts it first, as it is not used
again).

Off (`0`) is not byte-for-byte upstream: the two graphs are picked by topology
(LRU) instead of by `n_outputs > 0`, both on the main scheduler. The graphs
and the results are the same; only which of the two is rebuilt can differ.

Upstream invariants it relies on. Check them after a bump:

1. `process_ubatch()` builds, allocates and computes one ubatch, and
   `n_outputs` holds the number of output rows of that ubatch when it runs
   (set in `decode()` before the call).
2. Every user of the built graph's scheduler outside `process_ubatch()` goes
   through `llm_graph_result::get_sched()` (the pull request changes the
   `sched.get()` calls in `decode()`, `encode()` and `extract_layer_inputs()`;
   `output_embd_spans()`, which the pin added for pooled outputs, takes the
   scheduler from the graph result for the same reason).
   A new `ggml_backend_sched_get_tensor_backend(sched.get(), ...)` on an
   output tensor after a bump must change too.
3. `sched_reserve()` and `memory_update()` reset the graph results; the patch
   also drops the arena schedulers there, because they share the buffers of
   the main scheduler that is replaced.
4. Other patches on the same files: 0018 and 0019 (`llama-context.cpp`,
   `ggml-backend.cpp`) apply before 0022, 0082 (`llama-context.cpp`) after it.
   Regenerate 0022 on top of 0018 and 0019, and check that 0082 still applies
   without fuzz.

Measured on NVIDIA GB10 with `llama-server -np 8 -c 32768 -fa on`, Qwen3-8B
Q4_K_M, 8 prose prompts of 192 tokens per round, alternated rounds, total
tokens per second, medians (spread), switch off (`0`) / on (`1`), fast sampling
(0021) on in both:

| Setup | Off / on | Faster rounds | Outputs at 1 stream |
|---|---|---|---|
| Qwen3-0.6B draft, fixed `n_max` 8, 1 stream | 45.1 [42.7-50.0] / 47.5 [44.7-52.1], +5.3% | 4 of 4 | 32 of 32 identical |
| same, 4 streams | 103.3 / 104.4, +1.1% | 3 of 4 | |
| Qwen3-0.6B draft, adaptive length (0017), 1 stream | 56.4 [55.9-57.5] / 60.9 [60.0-61.2], +8.0% | 3 of 3 | changes run to run in both settings |
| same, 4 streams | 125.7 / 131.2, +4.4% | 1 of 3, noisy | |
| Ornith-1.5-35B-A3B Q8_0, `draft-mtp`, 1 stream | 48.4 / 49.2, +1.5% | 3 of 3 | 24 of 24 identical |
| no draft, 1 stream | 49.1 / 50.1, +2.1% | 2 of 2 | 16 of 16 identical |
| no draft, 8 streams | 281.6 / 287.6, +2.1% | 2 of 2 | |

An earlier GB10 run with the pull request as it is (mode `2`) and 6 rounds:
fixed draft +5.0% (1 stream, 6 of 6 rounds, 48 of 48 identical) and +8.4%
(4 streams), adaptive draft +6.7% and +6.8%, MTP +0.6%. On Thor the same
build measured +1.2% with the fixed draft, -1.9% with MTP and +0.4% / -0.3%
without a draft (3 rounds).

`llama-batched-bench`, 128-token prompts, 128 generated tokens, medians of 3,
on / off:

| Sequences | 1 | 2 | 4 | 8 |
|---|---|---|---|---|
| Decode, mode `1` / `0` | 0.0% | +0.1% | +0.8% | +0.5% |
| Prompt, mode `1` / `0` | +1.7% | +0.3% | 0.0% | -0.8% |
| Prompt, mode `2` / `0` (the pull request) | -3.4% | -3.4% | -0.5% | -1.3% |
| Prompt, mode `1` / `2` | +1.9% | +1.9% | -0.1% | +0.3% |

## Rules for 0023 (MMVQ row bounds, from #33019)

Scope: `ggml/src/ggml-cuda/mmvq.cu`, so CUDA and HIP. The patch is only the bug
fix of the pull request (head `73728b85d22f5627ddd465d333460f4cefd8aed4`):
`mul_mat_vec_q` gets `nrows_x`, as `mul_mat_vec_q_moe` already does, and uses it
to guard the bias read and the result write.

The bug: a block of the single-token kernel can compute several rows. When the
row count is not a multiple of the rows per block, the last block has rows past
the end. They were guarded by `stride_col_dst`, which for `MUL_MAT_ID` with one
token is the size of all experts' outputs of that token. The extra rows went
into the next expert's output, or past the end of the buffer.

It needs all of these:

- `MUL_MAT_ID` with a quantized weight type and one token (a MoE model that
  decodes one sequence, or a one-token ubatch);
- several rows per block: short rows (`small_k`; with four warps, a row shorter
  than 1024 elements for Q8_0, 2048 for Q4_0, Q4_K, Q5_K and Q6_K, 4096 for
  Q2_K, Q3_K and IQ4_XS), or a GPU and type with several rows at any length (Jetson
  Orin; two rows for some low-bit types);
- an expert row count that is not a multiple of the rows per block (2 or 4).

The hidden and expert sizes of the published MoE configurations checked here
(Qwen3 and Qwen3.5 MoE, Mixtral, gpt-oss, OLMoE, Granite MoE, LFM2 MoE,
GLM-4.5-Air, DeepSeek-V3, Hunyuan A13B, Gemma 4 MoE) are all multiples of 32,
so none of them reaches it. A model with other sizes would.

Without the patch the `MUL_MAT_FUSION` cases of the pull request with
`use_id=1`, `n=29` and `k=1792` fail on NVIDIA Thor (wrong values and NaN, 4 to
6 cases per run, 3 runs). LocalAI does not carry the test cases, so add them by
hand to check a re-port.

There is no switch: it is a bug fix.

Upstream invariants it relies on: `mul_mat_vec_q_switch_ncols_dst()` has
`nrows_x`, the number of output rows of one expert (or of the matrix), and the
kernel's `dst` row 0 of a block is `rows_per_cuda_block * blockIdx.x`. Check
that `localai-mmvq-moe-group.cuh` (0016) keeps its own `nrows_x` guard.

## Rules for 0024 and 0025 (short-row MMVQ, from #33019)

Scope: the quantized mat-vec kernel for one column with several rows per block
(`small_k`), CUDA and HIP (RDNA does not take that path). Both patches need 0023
and do not change results. Source: ggml-org/llama.cpp#33019,
0024 from head `73728b85d22f5627ddd465d333460f4cefd8aed4`, 0025 from the first
revision `8d9e8f29990360ac1ee43e7863ce9df4bf7a519c`.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| G1 | `localai_split_gate` in `common.cuh` | The switch value in the fusion arguments of the kernel. |
| G2 | `split gate loop below (0024)` in `mmvq.cu` | The first loop skips the gate weights when the switch is on and `small_k`. |
| G3 | `the gate weights of all rows in their own loop (0024)` | The second loop. It must stay before `localai_pdl_stage_trigger()` (0014), which says that all inputs are read. |
| G4 | `localai_split_gate_enabled(device)` in `ggml_cuda_mul_mat_vec_q()` | Sets G1. |
| L1 | `localai_small_k_inclusive(device)` in `should_use_small_k` | Takes `small_k` also when the row fills exactly one loop iteration. |

Default: unset runs both on Jetson Thor only, `0` runs the upstream code and `1`
the patch, on any GPU. Thor is the test of both headers: compute capability 11.0
and a device of type IGPU (it shares the memory of the CPU), so a discrete card
of compute capability 11.0 does not match. The `integrated` field of
`ggml_cuda_info()` is forced to false at the pin, so the test uses `type`. GB10
(12.1) does not match. Check both after a bump.

Upstream invariants: the first loop of `mul_mat_vec_q` and the second one must
walk the same rows and blocks and add to `tmp_gate` in the same order, and
`should_use_small_k` compares `blocks_per_row_x` with
`nwarps * blocks_per_iter_1warp`. Check both after a bump.

Measured by LocalAI: `llama-bench -ngl 99 -fa 1 -p 0 -n 128 -r 3`, 4 alternated
rounds, medians, tg128 tokens per second, change against both switches off. The
spread of a cell is at most about 1.5%.

NVIDIA GB10 (`<` is upstream; measured against the series without the patches,
with the cutoff change as a temporary build switch):

| Model | split | cutoff `<=` | both |
|---|---|---|---|
| Qwen2.5-3B Q3_K_M | +0.1% | +0.6% | +0.7% |
| Qwen2.5-3B IQ4_XS | +0.6% | -0.1% | +0.5% |
| Qwen2.5-1.5B Q4_K_M | -0.1% | -0.7% | -0.2% |
| Qwen2.5-3B Q4_K_M | -0.0% | -1.1% | -1.3% |
| OLMoE-1B-7B Q4_K_M | -0.1% | -3.0% | -2.7% |
| Llama-3.1-8B Q3_K_M | +0.2% | +0.6% | +0.4% |
| Qwen3-8B Q4_K_M | -0.2% | -0.2% | -0.2% |

NVIDIA Thor, the patches as carried. The first three columns come from one build
(change against both off), the last from the build with this default (no
variable set against both set to `0`):

| Model | split (0024) | cutoff (0025) | both | default |
|---|---|---|---|---|
| Qwen2.5-3B Q3_K_M | +3.6% | +5.5% | +10.0% | +10.2% |
| Qwen2.5-3B IQ4_XS | not run | not run | not run | +9.7% |
| Qwen2.5-1.5B Q4_K_M | +2.8% | +0.2% | +2.8% | +3.0% |
| Qwen2.5-3B Q4_K_M | -0.0% | +17.9% | +21.6% | +22.2% |
| OLMoE-1B-7B Q4_K_M | -0.5% | +6.9% | +18.0% | +18.5% |
| Llama-3.1-8B Q3_K_M (long rows) | -0.0% | -0.8% | -0.3% | -0.4% |
| Qwen3-8B Q4_K_M (long rows) | not run | not run | not run | +0.1% |

With 4 sequences the decode runs on other kernels and does not change (within
0.6% with the default). Prompt processing with `llama-bench -p 512,2048` does
not change either (within 0.4% on the seven models).

Few columns, the other use of this kernel (five short-row models, both at `1`
against both at `0`): 2 and 3 streams change by -0.2% to +1.4% and a 3-token
window by -0.1% to +1.8%. A 2-token window is too noisy on Thor to resolve a
small difference (spread up to 18%; -3.6% to +6.0%).

Exactness: on Thor `test-backend-ops` passes `MUL_MAT_FUSION` (1614),
`MUL_MAT_ID` (1097) and `MUL_MAT` (2815) with no variable set and with both at
`1`, and greedy and seeded (temperature 0.8) output is byte-identical with the
switches at `0`, unset and at `1` on the seven models.

Numbers of the pull request, not measured by LocalAI (RTX 3060, CUDA 13.5,
tg128): split +20.8% (Qwen2.5-3B Q3_K_M), +13.4% (IQ4_XS), +11.1% (Qwen2.5-1.5B
Q4_K_M), no change for longer rows. With the `<=` cutoff and the split together
it reports up to +5.9% more rows gaining (Qwen2.5-3B Q4_K_M, OLMoE, Llama 3.2
1B); a reviewer measured 1.4% to 1.8% slower decode for Llama-3.1-8B with it on
an RTX 5090 and a slowdown of the cutoff alone on all six models tried on GB10.

Why Thor only: GB10 gains nothing from the split and loses 1% to 3% with the
cutoff. Discrete cards stay on the upstream code because LocalAI has not
measured one.

## Rules for 0040 (HIP Q6_K on MMQ on RDNA3.5)

Scope: the HIP build of `ggml-cuda`, RDNA3.5 GPUs (gfx115x, for example
Radeon 8060S). New file `ggml/src/ggml-cuda/localai-rdna35-q6k.cuh` (the
switch), one include and one branch in `mmq.cu`.

Upstream `ggml_cuda_should_use_mmq` sends a Q6_K weight with more than 256
columns (`ne11`, the tokens of the micro-batch) to dequantize-to-F16 plus a
hipBLAS GEMM on RDNA3.5. Up to 512 columns, MMQ (int8 WMMA) is faster on
that GPU. That covers the default micro-batch of 512: the Q6_K tensors of a
Q4_K_M model (half of `ffn_down` and `attn_v`) and every weight of a Q6_K
model. From 1024 columns hipBLAS is faster again, so the patch stops at 512.

`LLAMA_LOCALAI_RDNA35_Q6K_MMQ=0` (read once per process) restores the
upstream choice. It is on by default: it passes `test-backend-ops -o MUL_MAT`
(the stock cases, and the model's own Q6_K shapes with 512 columns through
`--test-file`) and is faster on every model it touches at micro-batch 512,
with no change elsewhere.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| Q1 | `localai-rdna35-q6k.cuh` in `mmq.cu` | Include of the switch. |
| Q2 | `LocalAI: patch 0040` in `mmq.cu` | In the RDNA3/RDNA4_M branch of `ggml_cuda_should_use_mmq`, `case GGML_TYPE_Q6_K`: on RDNA3.5 with the switch on, return `ne11 <= 512`. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_should_use_mmq(type, cc, ne11, n_experts)` has an
   `amd_wmma_available(cc)` branch with a per-type `switch` that returns
   `ne11 <= 256` for Q6_K on RDNA3.5.
2. `GGML_CUDA_CC_IS_RDNA3_5(cc)` exists in `common.cuh`.

Measured on Radeon 8060S (gfx1151, ROCm 7.2.4), pin `75bfc7de2e`, the same
binary with the switch off and on, alternated, 4 to 6 pairs, warm, medians
of the paired ratio (llama-bench, `-ngl 99`):

| Model | Run | off (t/s) | on (t/s) | on/off |
|---|---|---|---|---|
| Qwen3-8B Q6_K | pp512 | 889 | 962 | +8.3% |
| Qwen3-8B Q6_K | pp1024, `-ub 1024` (all columns) | 1067 | 969 | -9.2% (why the patch stops at 512) |
| Qwen3-8B Q4_K_M | pp512 / pp2048 | 1292 / 1253 | 1322 / 1282 | +2.5% / +2.3% |
| Llama-3.1-8B Q4_K_M | pp512 / pp2048 | 1310 / 1265 | 1338 / 1297 | +2.3% / +2.5% |
| Qwen3-8B Q4_K_M | pp2048, `-ub 2048` (all columns) | 1273 | 1249 | -1.9% (why the patch stops at 512) |
| all | tg128, pp256 `-ub 256` | | | 0% |

Drop it when the pin changes the RDNA3.5 Q6_K case of
`ggml_cuda_should_use_mmq` (no open upstream pull request does this at the
pin), after a new A/B at micro-batch 512 and 1024.

## Rules for 0041 (HIP flash attention without GQA on RDNA3.5)

Scope: the HIP build of `ggml-cuda`, RDNA3.5 GPUs. New file
`ggml/src/ggml-cuda/localai-rdna35-fa.cuh` (the switch), an include and and a branch in `fattn.cu`.

Upstream uses the WMMA flash attention kernel on RDNA when the GQA
optimization applies (two or more query heads per K/V head) and, since
ggml-org/llama.cpp#32930, for unmasked attention without GQA. A masked prompt
of a model with one query head per K/V head (OLMoE and other MHA models) still
runs on the generic tile kernel, which on gfx1151 took about twice as long as
the Vulkan backend for the same op. The patch selects the WMMA kernel on
RDNA3.5 for prompts of more than 8 tokens when: no GQA, a mask, no ALiBi, head
size 64 or 128 for K and V, F16 K and V, KV length a multiple of
`FATTN_KQ_STRIDE`. Decode and GQA models keep the upstream kernels. Upstream
now compiles the `ncols2 == 1` variants for every AMD target, so the patch no
longer changes the device code (the measurements below were taken before
that, on the earlier pin).

`LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA=0` (read once per process) restores the
upstream kernel choice. It is on
by default: it passes all 4466 `test-backend-ops -o FLASH_ATTN_EXT` cases
with the switch on, and was faster on both MHA models measured, with no
change on GQA models or decode.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `localai-rdna35-fa.cuh` in `fattn.cu` | Include of the switch. |
| F2 | `LocalAI: patch 0041` in `fattn.cu` | In `ggml_cuda_get_best_fattn_kernel`, just above the "AMD WMMA is faster than the tile kernel" branch: return `BEST_FATTN_KERNEL_MMA_F16` under the conditions above. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_get_best_fattn_kernel` computes `gqa_ratio`, `max_bias`,
   `n_kv` and `cc` before the AMD WMMA branch, and that branch is still gated
   on `gqa_opt_applies` or `!mask`. If upstream opens WMMA to masked attention
   with `gqa_ratio == 1`, drop the patch.
2. `ggml_cuda_flash_attn_ext_mma_f16_switch_ncols2` picks `ncols2 = 1` when
   the GQA optimization does not apply, and `switch_ncols1` reaches the
   `ncols1 = 16/32/64` instances for prompts, and `flash_attn_ext_f16` compiles
   those with `ncols2 == 1` for AMD when `ncols1 * ncols2 >= 16` and
   DKQ <= 256.
3. `RDNA3_5` is defined in `vendors/hip.h` for gfx1150 to gfx1153.

Measured on Radeon 8060S, same binary switch off and on, alternated, 4 to 5
pairs, warm, medians of the paired ratio:

| Model | Run | off (t/s) | on (t/s) | on/off |
|---|---|---|---|---|
| OLMoE-1B-7B Q8_0 (MHA) | pp512 / pp2048 | 4383 / 3980 | 4422 / 4194 | +1.9% / +6.2% |
| OLMoE-1B-7B Q8_0 | tg64 at depth 2048 | 114.3 | 114.3 | 0% |
| Qwen3-8B Q4_K_M (GQA) | pp512, tg64 | | | 0% (not selected) |
| OLMoE-1B-7B Q8_0 | `llama-batched-bench` 512+128, 1 / 8 sequences, prompt | 4371 / 4212 | 4349 / 4322 | -0.2% / +2.8% (6 pairs, spread about 5%) |

Drop it when the pin runs MHA prompt attention on the WMMA kernel for
RDNA3.5 (ggml-org/llama.cpp#32930 covers only unmasked attention; check every
change to the AMD WMMA branch of `ggml_cuda_get_best_fattn_kernel`).

### 0040 and 0041 together

Same binary, both switches off against the defaults (both on), 4 pairs:

| Model | pp512 | pp2048 | tg128 |
|---|---|---|---|
| Qwen3-8B Q6_K | +8.7% (894 -> 971) | +10.1% (873 -> 961) | 0% |
| Qwen3-8B Q4_K_M | +3.6% (1256 -> 1307) | +2.1% (1252 -> 1278) | 0% |
| Llama-3.1-8B Q4_K_M | +3.4% (1273 -> 1327) | +2.6% (1261 -> 1293) | 0% |
| OLMoE-1B-7B Q8_0 | +4.0% (4309 -> 4481) | +4.0% (3997 -> 4158) | 0% |
| OLMoE-1B-7B Q4_K_M | +2.9% (4272 -> 4375) | +5.5% (3891 -> 4099) | 0% |

`test-backend-ops` with the defaults: MUL_MAT 2815/2815, MUL_MAT_ID
1097/1097, FLASH_ATTN_EXT 4466/4466, GET_ROWS 239/239.

AMD ideas measured on the same GPU and not carried (do not add them back
without new numbers):

- 4-byte loads from 2-byte aligned Q8_0/Q6_K/Q4_0 blocks in `get_int_b2`
  (the decode idea behind repacked "Q8_0 planes"): OLMoE Q8_0 and Qwen3-8B
  decode and prompt unchanged (within 0.3%). Decode is not bound by load
  instructions here.
- rocBLAS through hipBLASLt (`ROCBLAS_USE_HIPBLASLT=1`): +1.0% to +1.3%
  prompt on Qwen3-8B Q4_K_M before 0040. With 0040 the Q6_K GEMMs no longer
  reach hipBLAS at micro-batch 512, so the remaining hipBLAS calls (the F32
  MoE router, small) do not pay for a patch. Users can still set the
  variable.
- The ggml-cuda kernels built for gfx1151 with ROCm 7.2.4 were checked for
  the LDS wait the compiler can drop before a barrier
  (llvm/llvm-project#220357, not in the ROCm 7.2.4 compiler): no barrier is
  reachable with an LDS store in flight (0 of 19901 barriers, with 0040 and
  0041). Re-check after a ROCm or pin bump.

## Rules for 0070 (Metal MUL_MAT_ID with few tokens)

Scope: the Metal backend only. New files
`ggml/src/ggml-metal/kernels/localai_moe_fewrow.metal` (the kernel) and
`ggml/src/ggml-metal/ggml-metal-localai-moe.cpp` (the dispatch), one line each
in `ggml/src/ggml-metal/CMakeLists.txt` and `ggml-metal-device.m` to build and
load them, a branch in `ggml-metal-ops.cpp`, and test cases in
`tests/test-backend-ops.cpp`.

Below 32 tokens, upstream runs `kernel_mul_mv_id`: one mat-vec per (token,
slot) pair. Tokens routed to the same expert each read and dequantize that
expert's weights. `kernel_localai_mul_mv_id_fewrow` keeps the same grid; the
threadgroup of the first pair of an expert computes every pair routed to that
expert (the 32 threads of a simdgroup split K, load the activation chunk of up
to 4 pairs once and use it for 4 weight rows), and the other pairs exit.

It is used only where it measured faster than upstream on an Apple M4: Q8_0
experts, 8 to 31 tokens, F32 activations, at most 256 (token, slot) pairs.
For Q4_0, Q4_K, Q6_K and MXFP4 experts, and below 8 tokens, the kernel was
slower (the generic dequantization costs more than the weight reads it saves),
so those cases run the upstream kernels. Measurements are below.

`LLAMA_LOCALAI_METAL_MOE_FEWROW=0` (read once per process) turns it off; the
op then runs exactly the upstream code. It is on by default: it passes `test-backend-ops -o MUL_MAT_ID` and was
faster in every model run where it applies, with no regression where it does
not.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| M1 | `ggml_metal_localai_moe_fewrow_encode` in `ggml-metal-ops.cpp` | In `ggml_metal_op_mul_mat_id_impl` (a static function; `ggml_metal_op_mul_mat_id` is only a wrapper since llama.cpp 75bfc7de2e), an `else if` between the `use_mm` branch and the upstream mat-vec branch: when the helper encodes the op, the upstream branch is skipped. Plus the prototype above `_impl`. Check on every bump that the hook is in the function that builds `get_pipeline_mul_mv_id`: other `else` branches with similar context exist (the flash attention scratch-size helper), and a patch applied with fuzz can land in the wrong one. |
| M2 | `localai_moe_fewrow` in `ggml-metal-device.m` | One `X(...)` entry in `GGML_METAL_LIBS`, so the kernel file is compiled and its functions are indexed. |
| M3 | `ggml-metal-localai-moe.cpp`, `localai_moe_fewrow.metal` in `ggml-metal/CMakeLists.txt` | The host file in `ggml_add_backend_library` and the kernel in `METALLIB_KERNEL_SOURCES`. |
| M4 | `LocalAI: patches/0070` in `tests/test-backend-ops.cpp`, from `patches/tests/0070-metal-moe-fewrow-tests.diff` (not applied by `prepare.sh`) | Eval cases (Q8_0 on 4 experts, so tokens share experts, 8 to 31 tokens, broadcast and skipped slots) and perf cases (Q8_0 and Q4_K, 64 experts top-8 and 8 experts top-2, 1 to 31 tokens). |

Upstream invariants it relies on. Check them after a bump:

1. The function that dispatches `MUL_MAT_ID` (`ggml_metal_op_mul_mat_id_impl` at the pin; `ggml_metal_op_mul_mat_id` before the wrapper split) ends with `if (use_mm) {...} else {mat-vec}`
   and the mat-vec branch is `kernel_mul_mv_id` with one threadgroup per
   (row block, pair). M1 sits between the two branches.
2. `ggml_metal_kargs_mul_mv_id` has `nei0`, `nei1`, `nbi1`, `ne00`, `ne01`,
   `nb01`, `nb02`, `ne11`, `nb11`, `nb12`, `ne0`, `ne1`; the kernel reads
   them by name.
3. The ids are int32, `-1` marks a skipped slot, and its output row is zero.
4. `kernels/dequantize.h` has `dequantize_q8_0(block, il, float4x4)` with
   16 weights per `il`.
5. The per-kind library table (`GGML_METAL_LIBS`) and the embed loop in
   `CMakeLists.txt` load every file of `METALLIB_KERNEL_SOURCES`.

Measured on an Apple M4 (10-core GPU, 16 GB), pin `779b413a67`, the same
binary with the switch off and on, alternated, 3 runs each, medians (spread
under 3% unless noted):

| Run | off | on | on/off |
|---|---|---|---|
| op, Q8_0, 64 experts top-8, m 1024, k 2048: 8 / 16 / 31 tokens (us) | 1046 / 1985 / 3662 | 941 / 1411 / 2124 | 1.11 / 1.41 / 1.72 |
| op, Q8_0, 8 experts top-2, m 4096, k 4096: 8 / 16 / 31 tokens (us) | 1409 / 2715 / 4998 | 1437 / 2201 / 4410 | 0.98 / 1.23 / 1.13 |
| OLMoE-1B-7B Q8_0, `llama-batched-bench` decode, 8 / 16 sequences (t/s) | 133.8 / 142.5 | 201.6 / 245.8 | 1.51 / 1.73 |
| OLMoE-1B-7B Q8_0, `llama-perplexity -c 512 --chunks 3`, `-ub 8` / `-ub 16` (s, wall) | 11.21 / 10.55 | 7.37 / 6.13 | 1.52 / 1.72 |
| same, 1 and 4 sequences, `-ub 4`, pp512, tg128; OLMoE Q4_K_M | | | 1.00 |

Perplexity is unchanged (4.7501 and 4.7503 at `-ub 8`). `llama-perplexity`
with a small `-ub` stands in for a speculative verify window: each batch is
8 or 16 consecutive tokens of real text. The batched-bench sequences decode
random tokens, so their experts overlap less than in real use.

Drop it when the pin contains an equivalent: watch ggml-org/llama.cpp#30047
(few-row MMA kernels for MUL_MAT_ID) or any upstream change that shares
expert weight reads below 32 tokens. `upstream-watch.sh` probes for
`mul_mv_mma_id`.

## Rules for 0071 (Metal decode flash attention with GQA)

Scope: the Metal backend only. New files
`ggml/src/ggml-metal/kernels/localai_fa_gqa.metal` (the kernel) and
`ggml/src/ggml-metal/ggml-metal-localai-fa.cpp` (the choice of pipeline,
grid and threadgroup memory), one line each in
`ggml/src/ggml-metal/CMakeLists.txt` and `ggml-metal-device.m`, a few lines
in the vec branch of `ggml_metal_op_flash_attn_ext` in `ggml-metal-ops.cpp`,
and test cases in `tests/test-backend-ops.cpp`.

`kernel_flash_attn_ext_vec` runs one threadgroup per query head: with GQA,
each head of a group reads the K/V of the group again, and so does each
block of query rows. `kernel_localai_fa_gqa` gives a threadgroup R (query row,
head) pairs of one KV head, and each simdgroup dequantizes every K/V element
once for the R pairs. The softmax, the split of the KV over the workgroups
and the output layout are those of the vec kernel, so the upstream
`kernel_flash_attn_ext_vec_reduce` still combines the workgroups.

It is used only where it measured faster than upstream on an Apple M4,
single-token decode (one query row) over a KV of 4096 cells or more, with
no ALiBi, sparse mask or `kv_rows` list:

| K/V | head size | query heads per KV head | R |
|---|---|---|---|
| Q8_0 | 64 | 4 or more | 4 |
| Q8_0 | 128 | 8 or more | 2 |
| F16 | 64 | 8 or more | 2 |

Elsewhere it was slower, the speculative verify windows (2 to 8 query rows)
and short contexts (too few threadgroups) included: with F16 K/V the GQA re-reads of upstream already come from the
cache, and with several rows the vec kernel is limited by compute, which
sharing the reads does not change. Those cases run the upstream kernel.
Measurements are below.

`LLAMA_LOCALAI_METAL_FA_GQA=0` (read once per process) turns it off; the op
then runs exactly the upstream code. It is on by default: it passes `test-backend-ops -o FLASH_ATTN_EXT` and was
faster where it applies; elsewhere the upstream kernel runs.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `ggml_metal_localai_fa_gqa(lib, op,` in `ggml-metal-ops.cpp` | After the upstream vec pipeline is chosen: `localai_tg0`, `localai_tg1` and `localai_smem` start as the upstream grid and threadgroup memory, and the helper replaces them and the pipeline when the GQA kernel applies. Plus the prototype above `ggml_metal_op_flash_attn_ext_use_vec`. |
| F2 | `localai_smem`, `localai_tg0` in `ggml-metal-ops.cpp` | The upstream `smem` line and the two `dispatch_threadgroups` lines of the vec branch read these variables. |
| F3 | `localai_fa_gqa` in `ggml-metal-device.m` | One `X(...)` entry in `GGML_METAL_LIBS`. |
| F4 | `ggml-metal-localai-fa.cpp`, `localai_fa_gqa.metal` in `ggml-metal/CMakeLists.txt` | The host file and the kernel source. |
| F5 | `LocalAI: patches/0071` in `tests/test-backend-ops.cpp`, from `patches/tests/0071-metal-fa-gqa-rows-tests.diff` (not applied by `prepare.sh`) | Eval cases (GQA 4 and 8, head sizes 64 and 128, KV 4100, 1 to 4 rows, F16 and Q8_0, no mask, sinks, softcap, a partial last KV block) and perf cases (KV 4k to 32k, 1 to 8 rows). |

Upstream invariants it relies on. Check them after a bump:

1. The vec path writes, for `nwg > 1`, the partial results to `tmp` with the
   layout `[row][DV/4][nwg]` float4 followed by `[row][nwg][S, M]`, and
   `kernel_flash_attn_ext_vec_reduce` reads that layout. The GQA kernel
   writes the same layout.
2. The pad kernel (`has_kvpad`) writes K, V and the mask of the last partial
   block of 32 to the `pad` buffer in the order K, V, mask, as the vec kernel
   reads them.
3. `ggml_metal_kargs_flash_attn_ext_vec` keeps its field names; K/V head
   `h / (ne02/ne_12_2)` serves query head `h`.
4. `nsg` and `nwg` are chosen before the pipeline, and the vec branch calls
   `dispatch_threadgroups` with `(rows, heads, ne03*nwg)`.

Measured on an Apple M4 (10-core GPU, 16 GB), pin `779b413a67`, the same
binary with the switch off and on, alternated, 3 runs each, medians (spread
under 3%):

| Run (one query row, 8 KV heads) | off (us) | on (us) | on/off |
|---|---|---|---|
| op, Q8_0, head 64, GQA 4, KV 4096 / 32768 | 79.1 / 540.9 | 66.9 / 431.2 | 1.18 / 1.25 |
| op, Q8_0, head 64, GQA 8, KV 4096 / 32768 | 162.5 / 1074.0 | 124.3 / 771.1 | 1.31 / 1.39 |
| op, Q8_0, head 128, GQA 8, KV 4096 / 32768 | 280.8 / 1884.4 | 250.1 / 1590.6 | 1.12 / 1.18 |
| op, F16, head 64, GQA 8, KV 4096 / 32768 | 107.2 / 812.5 | 102.6 / 687.9 | 1.04 / 1.18 |
| op, all other measured cases (F16 head 128, GQA 4 F16, 4 rows) | | | 0.97 to 1.02 |

| Model, Q8_0 KV, `llama-bench` | off (t/s) | on (t/s) | on/off |
|---|---|---|---|
| Llama-3.2-1B Q4_K_M (head 64, GQA 4), tg64 at depth 8192 / 32768 | 85.2 / 55.5 | 87.5 / 60.9 | 1.03 / 1.10 |
| Qwen2.5-3B Q4_K_M (head 128, GQA 8), tg64 at depth 8192 / 32768 | 37.7 / 25.6 | 37.9 / 26.7 | 1.00 / 1.04 |

The first runs, without the KV gate, gave 0.98 for tg128 of Llama-3.2-1B
at depth 0; the gate (4096 cells or more) keeps short contexts on the
upstream kernel. With F16 KV both models run the upstream path, at 1.00.

Drop it when the pin contains an equivalent: watch ggml-org/llama.cpp#30728
(Metal GQA vec decode) or any upstream vec kernel that reads K/V once per
GQA group. `upstream-watch.sh` probes for `FA_VEC_GQA` or a `_gqa` vec
pipeline.

## Rules for 0085 (prompt-sized warmup)

The cost is paid once per load instead of by the first request. On a DGX Spark
(GB10) the load takes about 0.4 s longer, both for a 35B model (about 40 s to
load, so 1%) and for a 0.8B model (about 2.4 s, so 17%). Smaller extra times
were measured on some models (0.03 s on a 0.6B embedding model, 0.06 s on a
1.2B model). The cost does not grow with the batch between 33 and 512 tokens.

`warmup:false` removes the cost and brings the first-request penalty back.

## Rules for 0090 (patch report)

LocalAI sets as little as it can and lets the patches pick their defaults per
GPU. 0090 makes that visible without a GPU table in LocalAI: the answer for each
CUDA or HIP switch comes from the patch's own code.

| Switch | How 0090 answers |
|---|---|
| 0010 `localai_mmq_stream_k_order`, 0012 `localai_fa_ncols2` | `localai_mmq_stream_k_order_enabled(cc)` and `localai_fa_ncols2_enabled(cc)` on an NVIDIA GPU, the test of their hooks in `mmq.cuh` and `fattn.cu`; on Automatic they are on for GB10 and off elsewhere |
| 0014 `localai_pdl_stage` | `localai_pdl_stage_mode()`; runs where ggml uses PDL: NVIDIA, Hopper or newer, `GGML_CUDA_USE_PDL` in the build and a Hopper or newer kernel compiled (`ggml_cuda_highest_compiled_arch`) |
| 0015 `localai_mmq_few_start` | `localai_mmq_few_start_enabled()`, then `localai_mmq_few_start_min_ncols()` asked with the upstream starts 2 and 9 for Q4_K, Q8_0, Q4_0 and Q6_K: on when it changes one of them for this GPU |
| 0016 `localai_moe_group_small` | `localai_moe_group_small_types()`, a small accessor at the end of `mmvq.cu` that asks `localai_moe_group_small_enabled()` for every supported type; on Automatic the types go to `detail` |
| 0024 `localai_split_gate`, 0025 `localai_small_k_inclusive` | their enable functions with the device index, on any GPU but RDNA (which does not take the `small_k` path); on Automatic they are on for Thor and off elsewhere |
| 0040, 0041 | their enable functions and `GGML_CUDA_CC_IS_RDNA3_5(cc)`, the test of their hooks in `mmq.cu` and `fattn.cu` |

The report is built once per process, after the switches are set and the model
is loaded. A change to the GPU test of one of these patches must change its line
in `localai-patch-report.cu`. `patch_report.h` adds the devices of the model
(ggml device type IGPU, or a Metal device, is `shared` memory) and the rules of
the switches without a GPU test:

| Switch | Rule |
|---|---|
| 0020 `localai_drop_page_cache` | on Linux with an integrated GPU (ggml device type IGPU), the test of its hook; Metal is GPU, not IGPU. When the memory fit's `load_mode` maps the file (`mmap`, `mmap+mlock`, `auto`), `not_used` with detail `mmap`: the loader drops the page cache only when it reads the file |
| 0021, 0022 | every backend |
| 0070, 0071 | a Metal device |
| 0082 `localai_moe_stream` | any GPU (it acts only when a MoE model is streamed) |
| 0084 `localai_moe_prefetch` | any GPU (it acts only when a MoE model is streamed) |
| 0091 `localai_moe_cache_preload` | any GPU (it acts only with a MoE cache) |

A switch's variable set to `0` is `off`. A fork without 0090 sends no CUDA part,
so those switches are left out and the editor shows the plain default.

## Rules for 0091 (MoE cache: fill at load)

The device tier of the MoE cache starts empty. Upstream fills it only with
the experts that batches of 32 tokens or less select (generation and short
prompts); larger batches read the cache and upload the experts they miss to
a temporary copy. So the first short prompts after a load read almost every
expert they use from the model file. On GB10 the first short prompt of the
47 GB IQ3_XXS model of 0082 took 2.1 s, and later short prompts 0.6 s.

### What it does

At the end of the warmup, when the context has a MoE cache (the hand-set
`--moe-cache-mib` or the device tier of fit_stream), one batch of 512 tokens
runs: a fixed text, padded with spread token ids. During the batch:

1. The scheduler copy callback of a large batch reads the selected experts
   of each layer (`sched_copy_experts`). With counting on, it adds them to
   per-layer use counts (`note_usage`).
2. After the callback has put the experts of the layer on the device for
   the batch, `preload_copy` takes, the first time it sees the layer, the
   most used experts (`preload_pick`), at most the slots of the group divided
   by its layers (`preload_slots_per_layer`, both in `moe_stream_io.h`, unit
   tested). It plans them in the LRU of the cache like a miss, then copies
   them, device to device, from the batch copy into the slots. Each expert
   tensor of the layer (gate, up, down) is copied when its callback runs.
3. While counting, `copy_experts` does not copy a planned layer from the
   cache to the batch copy: the banks of that layer are filled one at a
   time, so a slot can be planned and still empty.

Counting stops after the batch, and the memory is cleared. The warning line
`common_init_from_params: LocalAI: MoE cache preload: N experts, X GiB,
batch of 512 tokens, T s` gives the result.

- No new read: the batch reads its experts in any case (0082), so the fill
  costs the batch and the device copies.
- The same share of slots for each layer keeps the fill from evicting the
  experts it just put in another layer.
- The experts of the warmup run (one or two tokens, through the slots) stay
  unless the fill needs their slots.
- Batches of 32 tokens or less go through the slots, not the copy callback,
  so a preload size of 32 or less skips the fill.
- Skipped with an encoder, and when the model has no decoder.

### Variables

`LLAMA_LOCALAI_MOE_CACHE_PRELOAD` (`0`, `off`, `false` turn it off) is the
switch, set by the model option `localai_moe_cache_preload`.
`LLAMA_LOCALAI_MOE_CACHE_PRELOAD_TOKENS` (512) is the batch size, at most the
batch and ubatch sizes and the context, for tuning (`notSwitches`).

### Measurements

GB10, the IQ3_XXS model of 0082, fit_stream with a 31437 MiB budget (the
memory Strata streaming uses), device tier 21120 MiB, 8K context, page cache
warm, greedy, n=3, medians. Seconds to the first token / milliseconds of
prompt processing in the server. Pass 2 sends new prompts to the same server.

| Arm | First short | story | doc6k | prefill4k | Short, pass 2 | story, pass 2 | doc6k, pass 2 | Ready |
|---|---|---|---|---|---|---|---|---|
| off | 2.15 / 2038 | 0.68 / 593 | 7.75 / 7632 | 4.23 / 4005 | 0.71 / 574 | 0.69 / 592 | 6.43 / 6314 | 14.3 s |
| on (512 tokens) | 0.72 / 612 | 0.68 / 571 | 6.56 / 6444 | 4.25 / 4047 | 0.73 / 602 | 0.69 / 585 | 6.39 / 6289 | 17.3 s |

- The fill copies 11728 experts (18.97 GiB) in 2.9 to 3.1 s, the whole
  added load time. The large-batch hit rate of the run goes from 42% to 76%.
- The first short prompt now costs what later short prompts cost. The rest
  of the gap to the resident model (0.2 s) is the path of prompts of 33 to
  256 tokens.
- Decode speed did not change (25.6 to 30.2 t/s in all arms).
- Off and on gave the same text, byte for byte, in all 21 answers.
- 1024 tokens fill the same experts (11735 against 11728, the device tier
  is full) for 0.3 s more and gave no gain: first short prompt 0.71 s
  against 0.68 s with 512 in the same job (n=3). So 512 is the default.
- A slow preload of 1024 tokens in batches of 32 (an earlier experiment)
  reached 0.54 s for the first short prompt but cost 12.8 s of load time.

## Rules for 0002

- Scope: server scheduling policy and small getters. The hooks live in
  `tools/server/server-context.cpp`, the option fields in `common/common.h`.
  0003 and 0004 also touch `server-task.h` (the priority, queue time and
  uncached-token fields) and `server-queue.*` (the deferred-queue pick), as
  approved by the maintainer. Any other file needs the maintainer's approval.
- No kernels, no model code, no ggml API changes, no environment variables, no
  instrumentation.
- The arithmetic lives in `serving_policy.h` (LocalAI-owned, tested by
  `serving_policy_test.cpp`). `prepare.sh` copies it to `tools/server/` before
  the build. The hooks only collect slot state and act on the decisions.
- Every hook runs only when `params_base.paged_serving` is set, or, for the
  prefill budget, when `params_base.prefill_budget != 0`. With the fields off,
  the server behaves exactly as upstream. Keep it that way: no moved
  statements, no changed upstream defaults. The fields default to off in
  `common.h`; LocalAI sets them in `grpc-server.cpp`
  (`serving_policy::resolve_paged`, `serving_policy::resolve_prefill_budget`),
  so a plain `llama-server` built from the patched tree is unchanged.
- Defaults in LocalAI: paged serving is on unless the model sets
  `paged_kv:false` or an option it cannot run with. The prefill budget follows
  it: adaptive (`default_prefill_budget_paged`) with paged serving, 0 without.
  So `paged_kv:false` alone gives the upstream server: prompts are read in
  `n_batch` steps. A model that sets `prefill_budget` keeps its value in both
  modes. `prefill_long` (1024) matters only while a budget is on.
- `grpc-server.cpp` checks `LOCALAI_HAS_SERVING_POLICY` (a `prepare.sh` probe
  for `paged_serving` in `common.h`). Forks that drop `patches/` (bonsai,
  turboquant, olala) still build and run without paged serving. They warn
  only when a model sets `paged_kv:true` or `prefill_budget`.

## Disk prompt cache (0006, 0007)

0006 and 0007 touch `server-slot-sched.*` and `server-common.*`, outside the
scope of 0002. The maintainer approved this for the disk prompt cache. The
arithmetic lives in `prompt_cache_policy.h` (LocalAI-owned, tested by
`prompt_cache_policy_test.cpp`), which `prepare.sh` copies to
`tools/server/`. `grpc-server.cpp` checks `LOCALAI_HAS_PROMPT_CACHE_DISK` (a
`prepare.sh` probe for `cache_disk_ns_quota_mib` in `common.h`), so forks
without the patches build and run without the disk tier.

With `cache_disk_path` empty (the default in `common.h`) nothing below runs:
a plain `llama-server` built from the patched tree behaves as upstream with
#32303, except for the file names (D2). LocalAI sets the fields in
`grpc-server.cpp` when the node that started the backend gives a directory
(`LOCALAI_PROMPT_CACHE_ROOT`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| D1 | `set_cache_key`, `any_salt` in `server-common.*` | Cache key of `server_tokens`: a salt seeds the first block of the prefix hash chain (zeros: the shared namespace, as upstream), and `get_common_prefix` returns 0 between different salts. So live slots, the RAM cache and the disk never share a prefix across namespaces. `persist` is false once a token of a zero-retention request is in the prompt; such a request has a private salt (`prompt_cache_policy::private_salt`), so its cells never reach a prompt that may be saved. A restored slot file has `any_salt`: the next task adopts it, and it is never persisted. |
| D2 | `re_file_name`, `make_name` in `server-slot-sched.cpp` | File names `{compat}-{namespace}-{hash}.cache`, the namespace being the first 16 hex characters of the salt. LocalAI's janitor reads it to apply per-user quotas and to purge one user. |
| D3 | `enqueue`, `writer_loop`, `write_behind`, `server_state_buf` | `pop_oldest()` moves the state to a writer thread; the queue is bounded (`prompt_cache_policy::queue_limit`) and drops its oldest entry when full. When all slots go idle, the idle slots worth keeping go to the RAM cache and the newest RAM entry not on disk yet goes to the writer as a snapshot that shares its state buffers (`server_state_buf`, filled once and only read after), so a large entry is written in the background without a copy, one at a time. A lookup takes the directory with `try_lock` and gives up while a write runs, so no request waits for the disk. |
| D4 | `wants`, `likely_reused`, `observe_prompt` | Written only: persistable prompts of at least `cache_disk_min_tokens` (1024 from LocalAI), whose prefix was seen in at least two requests (`seen_counter`, fed at the `keep_first(n_past)` launch), when a read could beat the prompt speed (`should_write`). At most 3 checkpoints per file (`keep_checkpoints`). |
| D5 | `check_space` | Free space of the filesystem before each write: below the low watermark (max of 15% and 10 GiB) no writes and the oldest files go until the watermark is met; below the critical one (5%) the tier is off until free space is above the low watermark again. One log line per change. |
| D6 | `opts.ttl_s`, `opts.ns_quota` | Files unused for longer than the ttl are deleted on the next scan and never matched. A namespace over its quota loses its own oldest files first. |
| D7 | `should_read`, `observe_prefill` | A file is read only if reading it beats computing the tokens it adds (`LOCALAI_PROMPT_CACHE_READ_MBPS` from LocalAI's probe, the prompt speed measured on this model and kept in `.speed` across restarts). Unknown speeds do not block. |
| D8 | `flush_prompt_cache(int64_t deadline_us)`, `flushed` | The save on stop is bounded (3 s in `destroy()`), once per loaded model. `Free()` in `grpc-server.cpp` stops the server loop, saves within 3 s (`drain`, then the RAM entries newest first; a write past the deadline is abandoned) and answers Unimplemented so LocalAI still stops the process. |

## Hook reference

Line numbers drift with every bump. Find each hook by the grep anchor.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| H1 | `kv_unified_per_slot = 0;` in `common.h` | Fields `paged_serving`, `paged_preempt`, `kv_output_reserve`, `prefill_budget`, `prefill_long`. |
| H2 | `paged_n_cells`, `paged_used`, `paged_src` in `copy_prompt_to` and `copy_state_to` | Cells a slot holds: `llama_memory_seq_pos_max - seq_pos_min + 1`, or its prompt length if larger. A slot that copied another slot's prompt records the source and the cell count; `paged_used` counts those shared cells once while the source still runs the parent task (`serving_policy::unique_cells`). |
| H3 | `paged_admit`, called at `if (slot.state == SLOT_STATE_PROCESSING_PROMPT \|\| slot.state == SLOT_STATE_STARTED)` | A new prompt starts only when the pool has room for it plus the output reserve, after the claims of the running slots. Otherwise the slot stays in `SLOT_STATE_STARTED` and asks again next step. Idle or waiting slots lose their cached cells first (`paged_purge`). First come, first served by task id, so a preempted request goes before newer ones. A resumed request needs only the part of its reserve it has not generated. With the RAM prompt cache, the launch path saves the slot's old prompt and sets `paged_cache_load`; the cache is loaded here, at admission, so a waiting slot holds no cells. |
| H4 | `n_fill_max` before `next, batch any pending prompts` | Decode-first prefill budget: the prompt-fill loops stop at `n_fill_max` instead of `n_batch`. Equal to `n_batch` when the budget is off. A negative `prefill_budget` asks for the adaptive budget (`serving_policy::step_prefill_budget`). It counts only the generating slots that started to decode (`paged_t_decode`) before the oldest held-back prompt arrived (`paged_t_prompt`, set at launch and again at a preemption for recompute; `serving_policy::protected_streams`). A burst of long prompts is then read in whole batches, while streams that were decoding before the burst keep their short gap. | Each slot stops at `n_fill_lim`: `n_fill_max` when `serving_policy::budget_applies(task n_tokens, prefill_long)`, else `n_batch`, so prompts up to `prefill_long` tokens are read whole.
| H5 | `paged_preempt_pass`, called after `batch.clear()` in `pre_decode()` | When decode plus the rest of the admitted prompts need more cells than the pool has, drop the cached cells of idle or waiting slots. With `paged_preempt`, then preempt a running slot until the step fits or one slot is left: the one holding the fewest cells, the youngest on a tie; a request preempted `paged_max_preemptions` times (2) is skipped while another can go. A preempted request is admitted again only with room for its tokens plus `resume_need`'s spare (twice the reserve, at least 256 cells). Without `paged_preempt` an overflow reaches the upstream decode failure, which fails every in-flight stream with HTTP 500: keep it on. |
| H6 | `paged_resume`, `paged_resume_fill`, `paged_ckpt_at` | A preempted slot keeps its text tokens in `paged_resume`, loses its cells, waits for admission, decodes the tokens again without outputs, then generates on. Its sampler and grammar keep their state. Recurrent and hybrid memory (`seq_rm` FULL or RS) resume the same way: the full removal frees the recurrent cell and the recompute from position 0 rebuilds it. For those, and for SWA, the recompute stops once 4 tokens before the end of the original prompt to make the context checkpoint the upstream prompt path would have made, so the next turn can reuse the prefix. |
| H7 | `paged_attach`, called before `pos_next = slot.prompt.tokens.pos_next(n_past)` in the `SLOT_STATE_STARTED` branch | Prefix sharing: when another slot (busy or idle) holds a longer prefix of the new prompt, at least `paged_min_attach` (256) tokens, the slot drops its own cells and `seq_cp`s that prefix. Off for SWA, recurrent and hybrid memory, multimodal, draft models, aLoRA, shared-prefix children and `n_cache_reuse`. |
| H8 | `spec_paused_now` in `pre_decode()` | Drafting pauses when more than `spec_max_streams` slots decode and resumes with hysteresis (`serving_policy::spec_paused`). n-gram drafting (no draft model) is resumable: the tables are rebuilt after a resume. |
| H9 | `pop_deferred_task` in `server-queue.cpp` (0003, 0004) | The freed slot goes to the deferred task with the highest priority (#32219); with `paged_order`, by `serving_policy::goes_before` (class with aging, overtake cap, fewest uncached tokens, arrival). `n_uncached_hint` is set before a task is deferred. |
| H10 | `paged_fill_order`, `fill_slot` | With `paged_order`, the prompt fill visits waiting and prefilling slots by the same key, parents before children; `paged_admit` uses the key instead of the task id. `prefill_cap` limits one request's prompt tokens per step while others read prompts. |
| H11 | `paged_trim_idle`; `cache_idle_slots()` after a launch | When the pool is short, the least recently used idle slot is saved to the RAM prompt cache once and trimmed from the tail, only as much as needed (at least `paged_min_trim`). With `paged_lazy_save`, the save-and-clear of idle slots after each launch is skipped. |
| H12 | `serving_policy::near_end_checkpoint` after `const auto n_tokens_start` in the prompt-fill loop | Upstream makes a context checkpoint at the start of every prompt step that ends within `n_ubatch` tokens of the prompt end (`near_prompt_end`). With whole-batch steps that is two checkpoints, at `min(n_batch, 4 + n_ubatch)` and 4 tokens before the end. When the prefill budget or `prefill_cap` splits the prompt into small steps it made one per step (12 for a 4096-token prompt in 175-token steps, each a copy of the recurrent state with the GPU idle). With paged serving or a budget on, `near_prompt_end` is kept only for the first step in that window that has no checkpoint of this request yet, and for the step 4 tokens before the end. The checkpoints of user-message starts, of the score boundary and the `checkpoint_min_step` spacing are unchanged. |

Draft models and MTP resume too: the recompute batches go through
`common_speculative_process()` like any target batch, so the draft KV is
rebuilt with the target's; at load a draft context smaller than the target
context is logged, as the draft would fill up first.

A slot that cannot be recomputed (a multimodal prompt, aLoRA) is saved to a
RAM stash instead (`paged_stash`, `paged_unstash`): its sequence state
(`llama_state_seq_get_data_ext`, target and draft), its prompt and its slot
state are kept on the slot, its cells are freed, and at admission the state
is set back (`llama_state_seq_set_data_ext`) and the slot goes on from the
state it was in. The stash of all slots is capped at `cache_ram`
(`serving_policy::stash_fits`; -1 no limit, 0 no stash). Score requests are
never victims: they are short forks of one prompt. A slot that neither
recomputes nor fits the stash (the parent or a child of a shared prompt, a
full stash) is
preempted only when no resumable slot is left. It fails with the retryable
error "KV pool full, preempted; retry the request" (HTTP 503 class). Each
such abort logs `aborts = N`; each recompute logs `preemptions = N`; each
admission wait logs `waits = N`.

## Upstream invariants the hooks rely on

Check each one after a bump. If one no longer holds, redesign the hook rather
than force the old hunk in.

1. Slot lifecycle `STARTED -> PROCESSING_PROMPT -> DONE_PROMPT -> GENERATING`.
   A slot in `STARTED` has not touched `slot.stats` (`update_prompt_start`
   asserts on a second call), so H3 can return before it.
2. `pre_decode()` calls `batch.clear()`, then scans the generating slots and
   appends their sampled (and draft) tokens, then fills prompts. H5 runs
   between `batch.clear()` and that scan; H4 reads `batch.size()` as the
   decode load.
3. A generating slot's `prompt.tokens` holds every decoded token; the last
   sampled token (`slot.sampled`) is not in it until
   `handle_last_sampled_token()`. H6 relies on this to rebuild the KV cells.
4. `send_error()`, `release()` and `prompt_clear()` free a slot and its cells.
   `try_clear_idle_slots()` clears one idle slot per call.
5. `slot.task` is `const`: H6 keeps the resume buffer on the slot, not in the
   task.
6. The end-of-prompt branch (`slot.prompt.n_tokens() == slot.task->n_tokens()`)
   calls `init_sampler()` and `set_output()`. H6 bypasses it on purpose: no
   logits are needed, and `init_sampler()` would reset the sampler.
7. `post_decode()` skips a slot whose `i_batch` is outside the batch. H6 sets
   `i_batch = -1` when it preempts.
8. The decode-failure branch in `decode()` ("Context size has been exceeded")
   is untouched. It stays the last safety net.
9. With the unified KV cache, `find_slot()` places tokens in any free cells
   (no contiguous run needed), so a count of free cells is enough.
10. Prompt copies between slots go through `server_slot::copy_prompt_to()` and
    `copy_state_to()` (`seq_cp`), and a child task's `id_parent` is the task id
    of the slot it copied from. H2 hooks both to count shared cells once.
11. The launch path calls `update_prompt_cache()` (save the old prompt, load the
    best cache match) under `plan.update_cache`. Paged serving splits it: save
    at launch, `prompt_load()` at admission.

## Re-porting after a bump

1. Run `prepare.sh` on the new pin. Note which hunk of 0002 fails.
2. Find the new place with the grep anchors above. Re-check the invariants of
   that hook.
3. Edit a checkout of the pin with 0001 applied, then regenerate the patch with
   `git diff` from that tree (paths `a/` and `b/`, `-p1`).
4. Prove it, in order:
   - `bash backend/cpp/run-unit-tests.sh` (policy unit test).
   - Flag-off parity: the same greedy requests, stock pin and patched pin with
     the options off, must give identical text.
   - Overcommit: `paged_kv` with a small pool and more requests than fit, all
     requests complete (`make test-extra-backend-llama-cpp-paged`).
   - Budget: with `prefill_budget:256`, the longest decode gap during a long
     prompt drops (`tests/serving-bench`, workload `mixed`).
   - Parity with preemption: greedy outputs of preempted streams match the
     unpreempted run, except at near ties (top-1 margin below 0.1 nats).
   - Bench smoke against the last recorded numbers.
5. Record the result in the bump pull request.

## Upstream watch

When one of these lands upstream, part of 0002 can go. The probe is a grep on
the new pin.

| Upstream item | Probe | When it lands | Re-benchmark |
|---|---|---|---|
| ggml-org/llama.cpp#30970 `--slot-attach` (open, does not apply to the pin) | `slot_attach` in `common/common.h` | Drop H7, map `slot_attach` to it; keep H2's shared-cell count in step with it; re-check victim choice | shared, overcommit, parity |
| ggml-org/llama.cpp#32358 shared prefix across slots (open draft, does not apply to the pin) | `copy_prefix_to` or `shares_cells` in `tools/server` | Same as #30970, whichever merges first | shared, overcommit |
| ggml-org/llama.cpp#32219 request priority (open) | `int priority` in `tools/server/server-task.h` at the pin | Drop 0003; 0004 keeps its own ordering on top | hol, collide |
| ggml-org/llama.cpp#10718 chunked prefill (open) | `n_chunk_pp` or a new budget field in `common.h` | Delete H4, map `prefill_budget` to the upstream field | mixed, budget arms vs upstream |
| Preemption TODO in `decode()` ("try to terminate only the largest active slot") | the TODO is gone, or a new preempt symbol | Delete H5 and H6, keep H3 if upstream has no admission, map `paged_preempt` | overcommit-preempt, parity |
| ggml-org/llama.cpp#32520 quantized-KV `kv_rows` on CUDA (merged) | `kv_rows` in `ggml/src/ggml-cuda/fattn-vec*` | No hunk change; update the docs; add a q8_0 KV arm | steady, single on GPU |
| ggml-org/llama.cpp#32303 disk prompt cache (open) | `cache_disk_path` in `common/common.h` | Drop 0006; re-port 0007 onto the merged version (file names, lora handling) | reload warm, zero-retention, other user |
| ggml-org/llama.cpp#31031 draft vocabulary list (open, applies to the pin) | `vocab_subset` in `include/llama.h` | Drop 0018; re-port 0019 onto the merged parameter names | MTP draft vocabulary A/B below |
| ggml-org/llama.cpp#24124 `--kv-unified-per-slot` (merged) | `kv_unified_per_slot` in `common.h` (`HAS_KV_UNIFIED_PER_SLOT`) | Nothing to do; H3 respects `n_ctx_slot()` | overcommit with a per-slot cap |

`upstream-watch.sh [llama.cpp dir]` runs these probes on a checkout and prints
`LANDED` or `absent` for each item. Run it on the bump pull request's pin.
Running it from the bump workflow and commenting on the pull request is a
follow-up.

Paged serving switches itself off at load for a purely recurrent model
(`llama_model_is_recurrent` and not `llama_model_is_hybrid`): such a model
keeps one state per slot and no KV pool, so counting tokens against
`n_ctx` would only make requests wait.

## Known limits

- Multimodal and aLoRA requests resume from the RAM stash, which holds the
  whole sequence state in host memory (for example about 56 MiB for 512
  tokens of Qwen3-0.6B) up to `cache_ram`, on top of the prompt cache. The
  parent or a child of a shared prompt (`n` > 1 completions) is not stashed
  and still fails with the retryable error as a last resort.
  Admission and the prefill budget work for them; preemption aborts them only
  as a last resort.
- Shared cells are counted once only for prompt copies between slots
  (parallel completions, shared prompt prefixes) while the source runs the
  parent task. After the parent moves on, the child's copy counts as its own:
  safe, slightly conservative. Score forks live within one step and are not
  counted.
- A resumed stream recomputes its KV cells in prompt-sized batches, which
  round differently from the token-by-token decode that first wrote them.
  Greedy output can then change at a near tie (top-1 margin below about
  0.1 nats). Requests that are not preempted are not affected.
- A preempted request still waits until an older running request frees
  enough cells; under a full pool that can take as long as one request's
  generation. The backend logs each wait (`resuming after waiting`).
- Defaults: paged serving uses 8 slots when `parallel` is unset. The KV cache
  is shared and does not grow, but per-slot state does (sampler; recurrent
  state and checkpoints of hybrid and recurrent models).
- Waiting requests keep their slot. `parallel` is the limit of requests in
  flight, waiting or running.
- Vulkan, SYCL and ROCm read K/V through the dense-mask fallback: correct,
  slower than CPU, CUDA and Metal.

## Rules for 0092 (fused gate/up/GLU MMQ for IQ2 and IQ3 experts)

Upstream fuses the gate and up matmuls of a MoE layer and their GLU in one
MMQ kernel, for the types whose tile loader reads its rows through
`ggml_cuda_mmq_x_row`. 0092 does the same for IQ2_XXS, IQ2_XS, IQ2_S,
IQ3_XXS and IQ3_S. At the pin no upstream pull request does it.

### What it does

- `mmq-load-tiles.cuh`: the five loaders take the `has_fusion` template
  argument and interleave the up and gate rows like the loaders of the
  supported types. `mmq.cuh`: `ggml_cuda_mmq_fusion_supported` lists the five
  types. The kernel, the GLU epilogue and the graph match are upstream's.
- `localai-mmq-fused-iq.cuh` holds the type test and the switch.
  `ggml_cuda_mul_mat_q_fusion_matches` in `fusion.cu` asks it, so with the
  switch off the graph does not fuse these types and runs as upstream.
- Upstream's own checks still apply: fewer than 128 rows per expert, or a
  tiling below 90% efficiency, runs unfused.
- `localai-patch-report.cu` (0090) has a row for the switch.

### Experts of the measured model

Qwen3.8 Flash-Next IQ3_XXS has 41.7 GiB of expert weights. The gate and up
tensors are 62.6% of them and are all of the five types; the down tensors
(IQ4_NL and Q2_0, 37.4%) are not part of the fusion. Of the expert bytes:
IQ3_S gate and up 21.4%, IQ2_S 12.3%, IQ2_XS 11.1%, IQ2_XXS 8.9%, IQ3_XXS
8.8%. The patch does not change what is read or computed per byte. It saves
one expert sort, one activation quantization and one GLU kernel per layer,
so the gain is a few percent of the prompt time, not a share of the bytes.

### Variables

`LLAMA_LOCALAI_MMQ_FUSED_IQ` (`0` turns it off) is the switch, set by the
model option `localai_mmq_fused_iq`. On by default.

### Exactness

The integer dot products and the GLU are the same. The fused kernel adds
each output in one block; the unfused MoE path on NVIDIA can split a long
row across blocks (stream-k) and add the parts later, so the last digits
can differ.

- `test-backend-ops`, Thor: the `MUL_MAT_FUSION` cases of the five types
  (dense and MUL_MAT_ID, inputs fixed by a seed) are bit-identical fused and
  unfused.
- GB10, Qwen3.8 Flash-Next IQ3_XXS, greedy, 16 tokens with top-5 logprobs
  after a 4K and a 6K prompt, at ubatch 2048 and 4096: the text is
  byte-identical fused and unfused in all four cases. The largest difference
  of the logprob of a chosen token is 0.11 (6K, ubatch 2048, position 10; the
  smallest gap to the second candidate in that answer is 0.23); at ubatch
  4096 it is 0.06 (4K) and 0.04 (6K). The same prompt changes by 0.09 to 0.18
  between ubatch 2048 and 4096 with the switch off, so the switch changes
  the numbers by about as much as the ubatch size does.
- A chat prompt of 3.9K tokens, 8 tokens of answer, four prompts that differ
  in one nonce word. At ubatch 2048 the logprobs of fused and unfused are
  bit-identical. At ubatch 4096, and in the streamed run, the text differed
  for two of the four prompts: the first token to differ is the 7th of the
  answer (`the` against `**`, after "Based on the text provided,"), a
  near tie. For the two prompts that flipped, the gap of the top two
  candidates is 0.06 and 0.01 nats fused, and 0.04 and 0.05 unfused. The logprob of `the`
  moved by 0.001 to 0.056. Unfused alone, ubatch 2048 against 4096 moves it
  by up to 0.10 and flips the same kind of tie, and the four nonce prompts
  already give both words at one setting. So this is batch-shape noise at a
  tie, not a wrong answer.
- Cause, partly confirmed: forcing tiling instead of stream-k in the
  unfused path (a scratch switch, not carried) also flips these ties, at
  ubatch 4096 and 2048, with logprobs that differ from both other arms. The
  scratch switch changes every MMQ matmul, not only the MoE one, so it shows
  that summation order moves these numbers; it does not isolate the MoE
  path.
- Upstream's own fused Q4_K path differs from its unfused path the same way.

### Test cases of the Metal patches

The `test-backend-ops` cases of 0070 and 0071 live in `patches/tests/`, not
in the applied patches: `tests/test-backend-ops.cpp` changes on almost every
llama.cpp bump, and LocalAI does not build it, so a stale test hunk would
fail the bump for nothing. To check a patch on a Mac after a bump, apply the
patches as `prepare.sh` does, then `patch -p1 < patches/tests/<file>.diff`,
build `test-backend-ops` with Metal and run `-o MUL_MAT_ID` and
`-o FLASH_ATTN_EXT`. 0071 depends on the layout of the vec reduce buffer and
the pad buffer order: a change there builds fine but gives wrong results, so
run these tests after every bump that touches `ggml-metal-ops.cpp`.

## MoE streaming backports (0080, 0081)

These two patches are the base of the MoE expert streaming work: running an
MoE model whose experts do not fit in RAM and VRAM by reading the experts
from the SSD as the router selects them. Both are the diffs of open upstream
pull requests, so a bump refreshes them mechanically. They are
larger than the 30-line rule for LocalAI patches because they are not
LocalAI code: do not edit them beyond what a rebase needs. An adaptation that cannot be avoided goes in a
separate small fix-up patch after them.

| Patch | Pull request | Head commit | Files (lines added / removed) |
|---|---|---|---|
| 0080 | #33248 `llama_moe_cache: add disk-backed host cache` | `f2c2b94e6e` | `src/llama-moe-cache.cpp` 299/17, `src/llama-mmap.cpp` 128/0, `src/llama-model.cpp` 44/0, `src/llama-model.h` 11/0, `common/arg.cpp` 13/0, `src/llama-model-loader.{h,cpp}` 7/6, small lines in `common/common.{h,cpp}`, `common/speculative.cpp`, `include/llama.h`, `docs/moe-cache.md`; tests `test-arg-parser.cpp`, `test-llama-archs.cpp`, `test-llama-mmap.cpp` 93/7 |
| 0081 | #32515 `llama : read ahead offloaded tensors when the mapping is not populated` | `540ab0953d` | `src/llama-mmap.cpp` 12/4, `src/llama-model-loader.cpp` 6/0 |

0080 is rebased, not byte-identical to the pull request: the pin added a
`pos_invariant` argument to `get_model` in `tests/test-llama-archs.cpp`, so
the new argument of the pull request now follows it.

What 0080 does when `moe_cache_host_size` is above 0:

- Every routed expert tensor of a layer that the MoE cache serves becomes a
  forced-lazy tensor: it is never read at load. The model keeps the GGUF
  files open and records each expert tensor's file, offset and stride
  (`llama_model::moe_cache_source`).
- On a device-cache miss, inside the scheduler copy callback, a second
  ClassLRU plans the host tier, a pool of 6 threads reads the missing experts
  with `pread`, and the host slots are uploaded to the device slots. The
  callback waits for the reads.
- Only ubatches of 32 tokens or fewer use the slot path. Larger ubatches
  (prompt processing) upload uncached experts from the lazy mapping.
- The MoE cache needs a GPU backend; CPU-only builds compile the code and
  never use it.

With the option at 0 (the default), no tensor changes its load mode and the
upstream path runs. The model option `moe_cache_host_mib` sets it; fit_stream
sets it by itself when it streams a MoE model (0083).

0081 has no switch. It changes when the pages of a lazily loaded tensor are
read (ahead of the copy instead of fault by fault), not which bytes are
loaded. It applies to models that have lazy tensors and load with mmap, for
example models with a per-layer embedding table.

The parity benchmark for this work is in `bench/moe-stream/` (see its
README).

Each patch starts with an author block, then a blank line, then the
description (`patch` skips both): `Upstream-Author:` (name and GitHub
handle), `Upstream-PR:` (the pull request URL) and `Adapted-by:` (who
carries it and what was changed, or "carried as the pull request has it").
A fix-up patch of LocalAI's own starts with `Author:` instead.

Rules for each bump:

1. Check each pull request with `gh pr view N -R ggml-org/llama.cpp --json
   state,mergeCommit,headRefOid`. When it is merged and the pin contains the
   merge commit, delete the patch.
2. When the head commit has moved, take `gh pr diff N -R ggml-org/llama.cpp`,
   put the header back (pull request, head commit, drop condition) and check
   that the whole stack applies with `patch -p1` and no fuzz.
3. When it stops applying and the pull request has not moved, rebase it on
   the pin from the pull request's head, regenerate it with `git diff` from a
   checkout of the pin with the earlier patches applied, and say "rebased" in
   the header.
4. When a pull request is closed without a merge, delete its patch and the
   streaming patches that build on it, or carry a LocalAI port with a new
   header.

Upstream invariants 0080 relies on, which a bump can break even when the
diff still applies: `llama_moe_cache` keeps its ClassLRU planner and the
scheduler copy callback (`sched_copy_experts`); `llama_file` can be opened
twice on one path; the model loader keeps `TENSOR_READ_LAZY` for tensors
read on demand.

Since the bump to `aa16847d7c` the upstream MoE cache has its own reader
(`moe_cache_reader`, ggml-org/llama.cpp#33698: 8 threads, direct I/O into a
ring of pinned slots, used for the unpinned mmap'd experts when they are more
than 1.2 times the available memory) and its own pinning of the host experts
in place with `-lm auto` (#33612, #33966). Both work on the same uploads as
the host tier and the streaming engine, so three rules hold:

- `sched_copy_experts` asks the streaming engine first (`localai_moe_stream_defer`,
  0082), then the upstream reader (`upload_experts`); both are flushed at the end
  of the copy. The engine takes only the experts that are file-backed (host tier
  on); every other upload goes to the upstream reader as before.
- `moe_cache_pins::pin` returns 0 when the host tier is on (0082): pinning
  would load every expert of the lazy mapping, which the tier avoids.
- 0080 no longer adds `no_host()`: upstream has it. It keeps its own
  `moe_cache_host_size()` and `moe_cache_source()`.

The direct I/O rule of the upstream reader (more than 1.2 times the available
memory) and the page-cache rule of 0087 are separate: the first applies to
uploads the upstream reader takes, the second to the reads of the engine.

## Rules for 0082 and 0083 (MoE streaming engine)

The engine runs a MoE model whose experts do not fit in RAM and VRAM by
reading the experts from the model file as the router selects them, through
the tiers of the MoE cache (0080): SSD, host tier (pinned RAM), device tier
(VRAM), `MUL_MAT_ID`. It is never the default for a model that fits: it runs
only when fit_stream (0061) decides to stream, or when the model sets
`moe_cache_host_mib`. It only reads the model file and never writes to disk.

### What runs where

| Piece | File | What it does |
|---|---|---|
| Read planning | `moe_stream_io.h` (here, copied to `llama.cpp/src/` by `prepare.sh`) | Sorts and merges the reads, cuts them into pieces that fit the staging buffers, aligns direct I/O, parses `auto`/`on`/`off` and chooses direct I/O or the page cache (0087). Unit test `moe_stream_io_test.cpp`. |
| Prompt reader (0082) | `src/localai-moe-stream.{h,cpp}` | Takes the uploads of file-backed experts from `sched_copy_experts`, reads them with N threads into two pinned staging buffers per device, uploads with `ggml_backend_tensor_set_async`. Host-memory destinations are read directly. |
| Fit policy | `moe_stream_policy.h` (here, copied to `llama.cpp/common/`) | Whether the host tier goes on, the host and device tier sizes, the prompt batch and how much of the device tier it may take (0089). Unit test `moe_stream_policy_test.cpp`. |
| Fit (0083) | `common/localai-moe-stream-fit.{h,cpp}` | Reads the expert facts from the GGUF files, measures the memory with the host tier on (`common_fit_measure`), applies the policy, records `moe_cache_host_mib` and `n_ubatch` in the fit report. |

### Hooks

| # | File and function | Hook |
|---|---|---|
| E1 | `src/CMakeLists.txt` | `localai-moe-stream.cpp` in the `llama` sources. |
| E2 | `src/llama-context.cpp`, `sched_copy_experts` | The two upstream `ggml_backend_tensor_set_async(... src->data ...)` calls run only when `localai_moe_stream_defer()` does not take the range; `localai_moe_stream_flush()` before the final `return true`. |
| E3 | `common/CMakeLists.txt` | `localai-moe-stream-fit.cpp` in the `common` sources. |
| E4 | `common/localai-fit-auto.cpp`, streaming branch | `localai_moe_stream_fit()` before the plain-mapping settings; `localai_fit_stream_plain_mmap_path()` returns false when the host tier is on (0083 sets the mapped-weight settings itself). `localai_moe_stream_fit_reset()` at the start of each fit. The early return for a model with every layer on the GPU also asks `localai_moe_stream_check_igpu()`, so a GPU that shares the RAM still gets the RAM check. `localai_ram_available()` asks `localai_moe_stream_ram_available_os()` when `/proc/meminfo` is missing (macOS). |
| E5 | `common/localai-fit-report.h` | Fields `moe_cache_host_mib` and `n_ubatch`. |
| E6 | `src/llama-moe-cache.cpp`, cache constructor | The host tier buffer type stays pinned (`ggml_backend_dev_host_buffer_type`) with `no_host` set when `localai_moe_stream_pinned_host_tier()` is true (unified memory only); one include. |

### Decisions of the fit

- The host tier goes on only with a GPU backend, routed experts, a MoE cache
  in device memory (fit_stream reserves one), no RPC device and no draft model
  or MTP context. Otherwise fit_stream streams the plain mapping as before.
- An integrated GPU reports the free system memory as its own, and does not
  see a cgroup limit, so the fit can put a MoE model that does not fit in RAM
  entirely on the GPU. With the engine on, a MoE model and a GPU that shares
  the RAM (an integrated GPU, Apple silicon), fit_stream checks the RAM in
  that case too.
- macOS has no `/proc/meminfo`, so fit_stream knew no RAM figure there and
  never streamed, and `fit_stream: off` never refused a load.
  `localai_moe_stream_ram_available_os()` gives it the free, inactive,
  purgeable and speculative pages. This applies to every model on macOS,
  not only MoE models.
- When no MoE cache is reserved yet (the experts are on the GPU) and the fit
  placed the layers itself, the engine turns the host tier on, which moves the
  experts out of the device buffers, and fits again with the smallest device
  tier reserved. Layers placed by hand are left alone.
- Unified memory (an integrated GPU, Apple silicon): one pool feeds both
  tiers, and the host tier holds a second copy of what the device tier holds.
  So the host tier is the smallest that one 32-token ubatch needs, and the
  device tier gets the RAM left.
- Discrete GPU: the host tier gets the RAM left (up to all experts), the
  device tier the VRAM left.
- The prompt ubatch goes up to 4096 tokens (capped by the context, never
  lowered): each ubatch above 32 tokens reads every expert it uses once, so a
  4K prompt reads them once instead of eight times. The larger compute buffer
  comes out of the device tier; when the tier would drop below one token's
  experts, the ubatch is halved.
- On unified memory, the host weights that are not experts (token embeddings
  and other input tables) stay in the mapped file, as on the plain streaming
  path: the fit sets `no_host` and turns off repacking, and only the host
  tier of the MoE cache is pinned (hook E6). Without this the loader copies
  them into a pinned host buffer, and a model with a large input table needs
  that full size in RAM. The RAM check counts the mapped weights as page
  cache: it keeps 1 GiB for them and leaves the rest out.
- On a discrete GPU the host weights load as before (host buffer, repack) and
  the RAM check counts them (`keep_host_weights_mapped()` in
  `moe_stream_policy.h`). With some layers on the CPU, their weights can be
  many GiB. If they stayed mapped and out of the count, the host tier (pinned,
  up to the RAM left) could take the RAM their pages need, and they would be
  read from the disk again for every token. Not measured on a discrete GPU;
  found by reading the code.
- fit_stream `off` still refuses a model that does not fit, and a model that
  fits is not touched.

### Invariants

- `sched_copy_experts` keeps the two upload calls from `src->data` for
  ubatches above the slot path, and the scheduler synchronizes the split
  backend before the callback. The engine also synchronizes before it reuses
  a staging buffer.
- `llama_model::moe_cache_source()` returns the file, offset and stride of an
  expert tensor, with the stride equal to `nb[2]`; the engine checks this and
  falls back to the upstream upload otherwise.
- The staging buffers come from `ggml_backend_dev_host_buffer_type()` (pinned)
  or the CPU buffer type, and live for the process.

### Variables

`LLAMA_LOCALAI_MOE_STREAM` is the switch. The others are read once, for tuning
and A/B tests, and are in `notSwitches`: `_DIRECT` (`auto`: direct I/O when
the file is more than half the RAM, or when fit_stream streams and the free
memory does not hold the file, see 0087), `_IO_THREADS` (6),
`_STAGING_MIB` (64, two buffers), `_PIECE_KIB` (4096), `_LOG` (one line per
upload), `_UBATCH` (4096, 0 keeps the configured ubatch),
`_UBATCH_FIRST` (`auto`: on for Metal on Apple silicon, see 0089).

### Measurements

Harness `bench/moe-stream`: greedy, context 8192, one slot, prompt tokens per
second as medians with the range. `doc6k` is a 6K-token document with 200
tokens of decode, `prefill4k` a 4K-token prompt. The model is a 47 GB IQ3_XXS
MoE GGUF on GB10 and Thor (page cache warm, no memory limit) and a 66 GB Q2_0
GGUF of the same model on a 16 GB M4 Mac mini (cold by construction). Arms:
`--moe-cache-mib 12288 --moe-cache-host-mib 1024 --no-repack` (4096 on the
M4), with ubatch 512 or `-b 4096 -ub 4096`, and the engine off
(`LLAMA_LOCALAI_MOE_STREAM=0`) or on. `mmap` is the upstream build with
`-ngl 99 --cpu-moe --no-repack --no-host`: the experts stay in the mapping and
the CPU computes them.

| Device | Arm | doc6k prompt | prefill4k prompt |
|---|---|---|---|
| GB10 | mmap | 494.6 | 476.3 |
| GB10 | ubatch 512, off | 104.8 (66.9-116.5) | 225.0 (220.4-235.1) |
| GB10 | ubatch 512, on | 387.7 (373.0-399.5) | 392.9 (390.3-401.6) |
| GB10 | ubatch 4096, off | 159.0 (153.8-180.5) | 332.7 (219.6-393.1) |
| GB10 | ubatch 4096, on | 804.8 (756.7-825.3) | 818.8 (797.0-827.2) |
| GB10 | ubatch 4096, on, direct I/O | 450.0 (425.9-454.0) | 477.5 (468.4-479.5) |
| Thor | mmap | 226.7 | 218.4 |
| Thor | ubatch 512, off | 53.0 (52.6-57.8) | 160.2 (157.1-166.4) |
| Thor | ubatch 512, on | 280.3 (255.7-285.9) | 282.1 (280.0-284.0) |
| Thor | ubatch 4096, off | 260.5 (244.2-271.5) | 343.7 (315.7-361.0) |
| Thor | ubatch 4096, on | 518.7 (517.3-520.7) | 527.6 (520.1-534.5) |
| Thor | ubatch 4096, on, direct I/O | 332.9 (331.4-334.8) | 345.9 (345.0-350.1) |
| M4 | ubatch 512, off | 6.2 | 6.2 |
| M4 | ubatch 4096, on | 74.7 | 67.3 |

- GB10 decides the default. With ubatch 4096 the engine is 1.6x to 1.7x
  faster than `mmap` and 2.5x to 5x faster than off. Direct I/O, which stands
  in for a cold SSD, still ties the warm `mmap`.
- Engine on and off give the same text on every case and device.
- Decode does not change (21.6 to 23.5 tokens/s on GB10): the slot path is
  not touched.
- Peak RSS on GB10 drops from 56 to 60 GiB (off: the lazy mapping faults the
  experts into the process) to 30 to 31 GiB.
- With ubatch 512 the engine beats off but stays below `mmap` on GB10. This is
  why 0083 raises the ubatch to 4096 when it streams.

Fit (0083) on GB10 with no `-ngl` and no cache flags, under a 24 GiB RAM
budget (`LLAMA_LOCALAI_RAM_MIB=24576`). "System memory" is the drop of
`MemAvailable` from before the load, sampled every 2 s: on GB10 the process
RSS does not show device or pinned allocations, so the RSS column alone does
not say whether a run kept the budget. "GPU" is the memory of the CUDA
processes.

| Arm | Decode | doc6k prompt | prefill4k prompt | System memory GiB | GPU GiB | Peak RSS GiB |
|---|---|---|---|---|---|---|
| Engine off | 35.2-36.8 | 1033.1 (1028.8-1033.5) | 1001.2 (972.0-1008.0) | 73.6-73.9 | 44.4 | 28.2-29.3 |
| Engine on, first version | 11.5 (11.2-11.6) | 127.5 (127.4-127.7) | 124.6 (124.5-125.7) | not sampled | not sampled | 12.8-16.3 |
| Engine on | 23.8-24.0 | 478.9 (464.2-482.7) | 499.7 (482.6-503.1) | 23.7-23.9 | 20.7 | 7.5-11.3 |
| By hand: `-ngl 99 --moe-cache-mib 8192 --moe-cache-host-mib 768 -ub 4096`, no budget | 18.6-19.9 | 737.7 (621.8-769.3) | 763.1 (723.7-768.7) | 44.2-44.3 | 14.2 | 31.3-32.2 |

- With the engine off, fit_stream returns early because every layer fits on
  the integrated GPU, and the whole model goes to device memory: 74 GiB,
  outside the budget. Under a real memory limit of that size the load is
  killed. It is not a speed reference.
- The first version of 0083 picked a 1 GiB device tier, a 768 MiB host tier
  and ubatch 512. The non-expert host weights of this model (27 GB: token
  embeddings and a large input table) went into a pinned host buffer, because
  the host buffer stayed on for the host tier and the loader maps only the
  default buffer type. The fit counted that correctly as RAM, found no room
  and shrank everything. Peak RSS (12.8 to 16.3 GiB) does not show this.
- The fit now keeps those weights in the mapped file and pins only the host
  tier (see the decisions above). It picks a 14848 MiB device tier, a 768 MiB
  host tier and ubatch 4096. Decode is 2.0x and prompts 3.8x to 4.0x the first
  version, and the system memory in use stays at the budget (23.7 to 23.9 of
  24 GiB). The 2 GiB margin of the fit is mostly taken by memory that the
  measure does not count (the CUDA context and the server), so the budget has
  little room left.
- Prompts run on the direct I/O path, because the fit streams. They are below
  the warm-cache hand-set arm, and about at the direct I/O arm of the table
  above (450 / 478).
- The hand-set arm is not inside the budget: it also copies the 27 GB of host
  weights into pinned memory (44 GiB in use).
- On Thor the fit picks the same tiers: decode 18.9-19.0 (first version
  11.6-12.5), prompts 345.0 / 360.3 (100.9 / 98.1). On the 16 GB M4 the RAM
  that macOS reports is below the floor of the tiers, so the fit keeps the
  floor there (4 GiB device, 512 MiB host, ubatch 512), as before.
- Engine on, the fit and the hand-set arm give the same text.
- `fit_stream: off` still refuses a model that does not fit, with the memory
  it needs and the memory available in the message.

## Rules for 0084 (MoE streaming read-ahead)

With 0082 a prompt ubatch reads the experts of a layer in the copy callback
of that layer, and the GPU waits for the read. 0084 overlaps the read with
the compute of the layer before: while layer l computes, a background reader
fills one slot per expert tensor kind (gate, up, down) with experts of layer
l + 1. The router of layer l + 1 has not run yet, so the reader guesses: it
takes the experts that layer read most often in earlier ubatches. The copy
callback of layer l + 1 copies the experts the slot holds and reads the
others as before. The slots hold the same file bytes, so the result is the
same.

### What runs where

| Piece | File | What it does |
|---|---|---|
| Read-ahead | `src/localai-moe-stream.cpp` (`prefetcher`, `serve_from_slot`, `prefetch_next`, `note_uses`) | Counts the experts each layer reads, measures the compute time between two layers and the read speed, queues the read of the next layer once the last expert tensor of this layer is in, serves the copy callback from the slot. Own reader thread and pool (`_THREADS`, 6). |
| Fit (0083) | `common/localai-moe-stream-fit.cpp` | After the tiers are sized, takes the slots (`localai_moe_stream_prefetch_bytes()`) out of the device tier, so the memory stays as fitted. With no room above the smallest device tier it turns the read-ahead off (`localai_moe_stream_set_prefetch_bytes(0)`) and says so in the fit line. |

### Hooks

| # | File and function | Hook |
|---|---|---|
| P1 | `src/llama-context.cpp`, `~llama_context` | `localai_moe_stream_drain()` after `synchronize()`: waits for the reads and forgets the slots, since the model may be freed next. |

The other changes are in the LocalAI files of 0082 and 0083: the flush of
0082 serves from the slot before it reads, and the fit of 0083 takes the
slots from the device tier.

### Decisions

- Reading the whole next layer is what Strata does for a prompt chunk, and it
  is slower here. On the 16 GB M4 at a 1024-token ubatch a layer computes for
  0.1 to 0.15 s and uses about half of its routed experts (the device tier
  holds part of the rest); the disk needs about 0.4 s for all 708 MB of a
  layer. A whole-layer read made prompts 0.89x to 0.98x of off and a short
  prompt 2.8x slower (every ubatch above 32 tokens read the whole layer).
- So `auto` reads at most what the disk reads in the measured compute time
  (0.9 of it), the most used experts first, and at most
  `LLAMA_LOCALAI_MOE_PREFETCH_MIB` (384) for all slots. Nothing is read
  before one layer has gone by (the number of expert tensors per layer and
  the compute time are not known yet). `on` drops the timing rule and keeps
  the memory cap.
- The reads start once the last expert tensor of layer l is in: a read-ahead
  that starts after the first tensor of layer l slows the on-demand reads of
  the other tensors of layer l. A layer that ends without its last tensor
  (all its experts were in the device tier) releases the held reads when the
  next layer waits for them.
- The slots take memory. On the M4 the 708 MB whole-layer slots on top of
  hand-set tiers at ubatch 4096 pushed macOS into memory pressure (one ubatch
  took 342 s). The fit therefore takes the slots out of the device tier; with
  hand-set tiers (`moe_cache_mib`) they come on top, and the slot size is
  `LLAMA_LOCALAI_MOE_PREFETCH_MIB`.
- On Metal the slots are plain CPU memory (Metal has no host buffer type),
  on CUDA pinned host memory.

### Invariants

- The invariants of 0082 hold. In addition, an expert tensor is named
  `blk.<layer>.<kind>`, and the next layer's tensor of the same kind with a
  `moe_cache_source()` stride equal to `nb[2]` is found by name (up to 4
  layers ahead, for models with dense layers in between).
- Only the thread of the copy callback queues reads into a slot, and it waits
  for a running read of that slot before it serves or refills it.

### Variables

`LLAMA_LOCALAI_MOE_PREFETCH` (`auto`, `on`, `off`, `1`, `0`) is the switch.
`_MIB` (384, all slots, 0 turns it off) and `_THREADS` (6) are for tuning, in
`notSwitches`. `LLAMA_LOCALAI_MOE_STREAM_LOG=1` adds how many MiB of each
upload came from the slot; the read-ahead totals are logged at exit.

### Measurements

Model and harness as for 0082 and 0083. Prompt tokens per second as the
server reports them, medians of 3 with the range. Exact: the tokens and the
top-20 probabilities of 16 greedy tokens are identical with the read-ahead
off, on and auto (M4: after the 4K prompt and the 6K document; GB10 and
Thor: after the 4K prompt, with and without direct I/O), and the harness
found the same text in every arm on every device.

16 GB M4, Q2_0, cold by construction (the experts do not fit in RAM), hand
tiers so that the memory is the same: host tier 512 MiB, ubatch 1024, device
tier 4096 MiB (off) or 3712 MiB plus 384 MiB of slots (auto).

| Arm | doc6k prompt | prefill4k prompt | Decode, short / doc6k | Peak footprint |
|---|---|---|---|---|
| off, 4096 MiB tier | 61.8 (61.6-61.8) | 58.6 (58.3-59.0) | 5.11 / 4.67 | 5.96 GiB |
| auto, 3712 + 384 MiB | 71.0 (70.3-71.5) | 70.6 (67.5-71.5) | 5.23 / 4.73 | 5.91 GiB |
| auto, 3328 + 768 MiB | 71.8 (71.6-72.5) | 71.7 (71.2-71.9) | 5.07 / 4.56 | 5.56 GiB |

- 1.15x and 1.20x on prompts at the same memory; decode does not change.
  768 MiB gains 1% more on prompts and loses 2% to 4% decode (a smaller
  device tier), so the default is 384 MiB.
- 79% of the bytes read ahead were used, and no read of the next layer was
  waited for.

The same at ubatch 4096 (`-b 4096 -ub 4096`, same tiers), with Strata
v0.2.24 on the same model and box in the same session for reference
(Strata's speed as the client measured it):

| Arm | doc6k prompt | prefill4k prompt | Decode, short / doc6k | Peak footprint |
|---|---|---|---|---|
| off, 4096 MiB tier | 76.0 (69.7-76.1) | 74.2 (68.7-76.3) | 5.21 / 4.45 | 6.15 GiB |
| auto, 3712 + 384 MiB | 83.8 (76.8-85.8) | 83.9 (59.9-84.7) | 5.20 / 4.68 | 6.13 GiB |
| Strata | 85.2 (83.8-86.3) | 86.8 (84.4-87.5) | 4.30 / 4.00 | 15.4 GiB (process tree) |

- 1.10x and 1.13x; with it the prompt speed is at 0.97x to 0.98x of Strata.
- With no flags, fit_stream picks the ubatch from the RAM that macOS
  reports at load, and it moved between 512, 1024 and 2048 from run to run
  in the same session. At the same ubatch the read-ahead was 1.15x faster
  at 512 and 1.15x to 1.20x at 1024.

GB10 and Thor, IQ3_XXS. `warm`: `--moe-cache-mib 8192 --moe-cache-host-mib
768 -ub 4096`, page cache warm, the slots on top of the tiers. `direct I/O`:
the same with `LLAMA_LOCALAI_MOE_STREAM_DIRECT=on`, which stands in for a
disk without the model in the page cache. `fit`: no flags, 24 GiB RAM budget
(`LLAMA_LOCALAI_RAM_MIB=24576`): fit_stream picks a 768 MiB host tier, a 14848
MiB device tier (off) or 14464 MiB plus 384 MiB of slots (auto), ubatch 4096.

| Device | Arm | doc6k off | doc6k auto | prefill4k off | prefill4k auto | Decode doc6k off / auto |
|---|---|---|---|---|---|---|
| GB10 | warm | 599.8 (596.1-602.1) | 594.8 (590.5-599.7) | 760.2 (747.6-763.3) | 784.0 (779.5-794.1) | 18.1 / 18.3 |
| GB10 | direct I/O | 428.4 (428.3-428.5) | 466.4 (465.5-466.6) | 444.6 (442.6-445.9) | 489.3 (487.7-489.4) | 15.5 / 15.5 |
| GB10 | fit, 24 GiB | 463.0 (460.7-463.9) | 514.2 (513.1-514.6) | 481.1 (478.7-484.0) | 542.6 (541.0-543.0) | 24.0 / 23.7 |
| Thor | warm | 404.2 (404.2-404.8) | 427.7 (427.4-428.2) | 511.5 (507.1-511.9) | 531.0 (529.4-533.6) | 16.6 / 16.7 |
| Thor | direct I/O | 307.9 (305.9-308.5) | 349.8 (349.7-350.5) | 321.2 (320.6-323.9) | 382.6 (380.8-383.6) | 14.1 / 14.1 |
| Thor | fit, 24 GiB | 339.3 (338.8-339.8) | 379.3 (378.6-379.6) | 357.8 (355.6-358.6) | 414.9 (414.1-415.5) | 18.6 / 19.0 |

- GB10: 1.09x to 1.10x from the disk and 1.11x to 1.13x under the fit.
  Warm, prefill4k is 1.03x and doc6k 0.99x (the ranges overlap): with the
  model in the page cache the reads are short and there is little to hide.
- Thor: 1.04x to 1.06x warm, 1.14x to 1.19x from the disk, 1.12x to 1.16x
  under the fit.
- Decode: within 1% on both, except GB10 fit doc6k at 0.99x (23.7 against
  24.0, 1.3% slower): the device tier is 384 MiB smaller.

Memory. Under the fit the total stays the same, but the slots move memory
from the device tier to pinned host memory, so it shows in the process RSS:

- GB10 fit: peak RSS 7.9 to 8.3 GiB (doc6k) and 8.4 to 8.8 GiB (prefill4k),
  +0.4 GiB, the slots. GPU memory 20.69 to 20.31 GiB, -0.38 GiB, the device
  tier. The drop of MemAvailable from before the load is 24.12-24.23 GiB off
  and 24.14-24.26 GiB auto, so the system memory in use is the same.
- Thor fit: the same, RSS +0.4 GiB, GPU memory 20.68 to 20.29 GiB, system
  memory 24.13-24.19 GiB off and 24.11-24.15 GiB auto.
- M4: Metal has no pinned host buffer type, the slots are plain CPU memory;
  the peak footprint that macOS charges is the same or lower (table above).
- With hand-set tiers (the `warm` and `direct I/O` arms) the fit does not
  run, the slots come on top of the tiers: +0.4 GiB of system memory.

## Rules for 0087 (MoE streaming: page cache or direct I/O)

The memory budget of fit_stream (0061, 0083) covers the memory that the
kernel cannot take back: the weights in RAM, the tiers of the MoE cache, the
KV cache and the buffers. Before 0087, `auto` read a streamed model with
direct I/O, because the model did not fit that budget. The page cache is not
in the budget: the kernel takes it back when a process needs the memory. So
when the machine has free memory beyond the budget, direct I/O throws away a
cache that makes the next prompts faster.

### Decision

`choose_direct()` in `moe_stream_io.h`, unit tested in
`moe_stream_io_test.cpp`. It runs once per model file, at its first large
batch read, after the model, its caches and its buffers are allocated. On a
GPU that shares memory with the CPU, the device buffers are then already out
of MemAvailable.

| Mode | Streaming | Result |
|---|---|---|
| `on` | any | direct I/O |
| `off` | any | page cache |
| `auto` | no | direct I/O when the file is more than half the RAM, else the page cache (as before) |
| `auto` | yes | page cache when the free memory >= file + files already read through the page cache + 4 GiB, else direct I/O |
| `auto` | yes, free memory not known | direct I/O (as before) |

- The free memory is MemAvailable from `/proc/meminfo`. In a cgroup v2 with
  a memory limit it is at most `memory.max` less `memory.current`. The cgroup
  use counts its page cache, so this is the smaller estimate.
- The file size counts all the bytes of the file, not only the experts. This
  keeps the rule on the safe side.
- macOS has no MemAvailable: `auto` keeps direct I/O (F_NOCACHE) for a
  streamed model there. A 16 GB Mac that streams has no free memory for the
  page cache in any case.
- A discrete GPU on Linux uses the same rule. The reads go from the file to
  host memory in both cases, and the page cache is host memory. It was
  measured on GB10 only.
- A warning line, once per file, gives the read mode, the reason, the free
  memory and the margin, for example `localai_moe_stream: reading 43.81 GiB
  model file with buffered reads, 6 threads (auto, streaming, the free memory
  holds the model files and the margin: ...)`.

### Variables

`LLAMA_LOCALAI_MOE_STREAM_DIRECT` (`auto`, `on`, `off`, `1`, `0`), in
`notSwitches`. It takes three values, and a model option is a bool, so it has
no model option.

### Measurements

GB10, the IQ3_XXS model of 0082 (two files, 47 GB), fit_stream with a 24 GiB
budget, 8K context, greedy, n=3. Cold: `posix_fadvise(DONTNEED)` on both
files before the server starts, checked with `mincore` (0.00 GiB cached).
Tight: an anonymous allocation leaves about 12 GiB free. Seconds to the
first token, medians. Warm: the files are read into the page cache before
the server starts.

| Arm | First short prompt | story | doc6k | prefill4k | Decode doc6k t/s |
|---|---|---|---|---|---|
| cold, 90 GiB free, direct I/O | 11.1 | 1.77 | 12.01 | 6.85 | 18.3 |
| cold, 90 GiB free, page cache | 11.4 | 1.15 | 8.81 | 4.58 | 21.4 |
| warm, direct I/O | | 1.84 | 11.80 | 7.00 | |
| warm, page cache | | 0.77 | 6.83 | 4.45 | |
| cold, 12 GiB free, direct I/O | | 1.95 | 12.41 | 7.34 | |
| cold, 12 GiB free, page cache | | 2.13 | 15.86 | 8.95 | |

- With free memory, the page cache is 1.4x to 1.5x faster on the cold
  prompts and 1.6x to 2.4x faster warm. Decode is the same when warm.
- With 12 GiB free, the page cache is slower (it evicts the pages it just
  read), so `auto` keeps direct I/O there.
- No arm ran out of memory. Both modes read the same bytes, so the output
  does not change.

The rule itself, same setup, cold, n=3, medians (seconds to the first
token). The second pass sends new prompts to the same server.

| Arm | Read mode in the log | story | doc6k | prefill4k | story, pass 2 | doc6k, pass 2 |
|---|---|---|---|---|---|---|
| `auto`, 93 GiB free | buffered reads | 1.21 | 9.22 | 4.41 | 0.78 | 6.65 |
| `off` | buffered reads | 1.19 | 9.21 | 4.45 | 0.82 | 6.69 |
| `on` | O_DIRECT | 1.82 | 12.29 | 6.22 | 1.71 | 10.08 |
| `auto`, 15 GiB free | O_DIRECT | 2.00 | 12.85 | 6.51 | 1.98 | 10.64 |

- The free memory is the value in the log line, at the first read, after
  the load.
- `auto`, `on` and `off` gave the same text, byte for byte, in all 21
  answers. The answers with 15 GiB free differ from the others after 50 to
  600 characters. They are the same with `off` and with the read-ahead of
  0084 off, and the same again in a second job: with less free memory the
  fit keeps some tensors on the CPU, so this is a different placement, not
  the read mode.

Upstream watch: the llama.cpp documentation of the MoE cache
(https://llama.app/docs/moe-cache) describes direct I/O for the experts that
the cache reads, on when the mapped experts are more than 1.2 times the
available memory (free RAM or the container limit), with
`LLAMA_MOE_CACHE_DIRECT_IO` to force it. It has been in the pinned llama.cpp
since `aa16847d7c` (see the rules for 0080), but it covers only the uploads
that the upstream reader takes, not the reads of the prompt reader of 0082.
Compare the two rules on the cold arms above and drop 0087 if the upstream
rule covers the prompt reader.

## Rules for 0088 (an integrated GPU with a memory of its own)

fit_stream (0061, 0083) used to treat every device of type IGPU as unified
memory: its weights were charged to the RAM, judged against MemAvailable less
2 GiB, and the device tier of the MoE cache was capped by the RAM left. That is
right for Apple silicon, Jetson and GB10, and for a Strix Halo that maps the
RAM through GTT. It is wrong for an APU whose BIOS gives the GPU a large
carve-out: a Vulkan iGPU with 96 GiB dedicated reported 114 GiB next to 31 GiB
of RAM seen by the OS, and Qwen3-30B-A3B Q4_K_M (18.6 GB, stock llama.cpp
projects 18388 MiB against 114000 MiB free) was streamed from the disk:
decode 82 tokens/s fell to 32-49, the first prompt took twice as long,
`fit_stream: off` refused the load, and with a 12 GiB RAM cap the device tier
was 5760 MiB on a 114 GiB device.

### Hooks

| # | File and function | Hook |
|---|---|---|
| G1 | `common/localai-moe-stream-fit.cpp`, `localai_fit_devices()` | The devices of the load, as `llama_model_load` picks them (`src/llama.cpp`): the list of the model parameters when set, else the GPUs and RPC servers, and the integrated GPUs only when there is no GPU (an RPC server does not count) and only those of one backend. |
| G2 | same, `localai_device_shares_ram()` | Apple: true. Others: an IGPU whose `ggml_backend_dev_memory` total passes `igpu_shares_system_ram()` with the `MemTotal` of `/proc/meminfo`. A discrete GPU: false. |
| G3 | same, `localai_moe_facts()` | `unified` comes from G2 over the devices of G1, not from the device type. |
| G4 | `common/localai-fit-auto.cpp`, `localai_has_gpu()` and the `host_need` loop of `measure()` | The GPU test uses G1; an IGPU row adds its memory to `host_need` only when G2 says it shares the RAM. |

### Decisions

- Signal: ggml has no unified-memory flag. A Vulkan iGPU reports the sum of all
  heaps (dedicated part plus the GTT window), CUDA on Jetson and GB10 reports
  the system RAM, Metal a share of it. Memory that comes out of the system pool
  cannot exceed the RAM the OS sees, and the OS does not see a carve-out. So a
  total more than a quarter above `MemTotal` means a memory of its own. The
  quarter covers a small dedicated heap next to a GTT window over the whole
  RAM, and the few MiB between the CUDA and the kernel counts on GB10.
- Known gap: a carve-out smaller than about a third of the RAM the OS sees
  stays under the line and counts as shared, as before. Unknown sizes (no
  `/proc/meminfo`) count as shared. Apple always counts as shared.
- With a memory of its own the device is not unified: `check_igpu` is false,
  so a model with every layer on the GPU returns early (upstream's fit); the
  RAM check, `fit_stream: off` and the device tier see only the host weights,
  as with a discrete GPU. The host weights keep their buffer and repack
  (`keep_host_weights_mapped` is false).
- `LLAMA_LOCALAI_RAM_MIB`, a cgroup limit and `MemAvailable` do not change the
  decision: it uses the total RAM of the machine.
- Container limits: lxcfs and similar tools show the limit of the container as
  `MemTotal` in `/proc/meminfo`. A limit smaller than the device total would
  flip a unified device (GB10, Jetson) to "memory of its own". So the RAM is
  the larger of `MemTotal` and `sysinfo(2)` (`totalram`), which lxcfs does not
  change (`system_ram_total()`, tested with a 16 GiB limit on a 121 GiB
  machine). Docker and plain cgroup limits do not touch either value. Known
  limit: a runtime that also fakes `sysinfo(2)` (a seccomp-notify handler)
  can still make a shared device look like a carve-out; then set
  `LLAMA_LOCALAI_MOE_STREAM=0` or load the model with `fit_stream: on`.
- Tests: `moe_stream_policy_test.cpp` (`test_igpu_shares_ram`,
  `test_igpu_carve_out`, `test_system_ram_total`).

## Rules for 0089 (MoE streaming fit: prompt ubatch before the device tier)

0083 raises the prompt ubatch to 4096 tokens. When the device tier and the
compute buffer of that ubatch do not fit, the fit loop makes the device tier
smaller, then halves the ubatch. Before 0089 the tier never went below the
tier the fit reserved before streaming (`saved_c.moe_cache_size`, 4096 MiB on
the 16 GB M4). On Apple silicon the free RAM that macOS reports at load moves
by a few hundred MiB between runs, so with that floor the ubatch moved
between 512 and 2048 tokens from one load to the next. At 512 a 6K-token
prompt reads each expert 12 times.

### Rule

- `ubatch_first_on`: `auto` (default) is on for Metal on Apple silicon
  (`model_facts::apple`), off elsewhere; `on` and `off` force it.
- `ubatch_tier_floor`: with ubatch first the floor is the reserved tier less
  1 GiB (`ubatch_first_tier`), never below `min_device_tier`; without it the
  reserved tier (also never below `min_device_tier`).
- `shrink_for_over`: one step of the loop. A smaller tier while it stays at
  the floor or above; else half the ubatch and half of the excess from the
  tier; else the floor.
- `ubatch_first_pays`: when the loop with ubatch first still ends at the
  configured ubatch, the smaller tier buys nothing. The fit then runs again
  from the start with the reserved tier as the floor (the rule before 0089).
- The 0084 read-ahead slots still come out of the tier after the loop.
- The fit line adds `(ubatch before the device tier, down to N MiB)`, or
  `(ubatch first: no larger ubatch fits, the device tier keeps its floor)`.

All in `moe_stream_policy.h`, tested in `moe_stream_policy_test.cpp`.

### Measurements

16 GB Mac mini M4, Qwen3.8-Flash-Next GSQ-RCO Q2_0 (66 GB, shard 1 on the
internal SSD), no flags, harness `bench/moe-stream`, 3 runs per arm, the
arms alternate. Same binary, `LLAMA_LOCALAI_MOE_STREAM_UBATCH_FIRST=off`
against `auto`. Medians with the range; prompt speed as the server reports
it; footprint is the peak physical footprint that macOS charges.

| Run | Arm | Fit | doc6k prompt tok/s | prefill4k prompt tok/s | TTFT doc6k / prefill4k (s) | Decode short / doc6k | Footprint doc6k / prefill4k (GiB) |
|---|---|---|---|---|---|---|---|
| 1 | off | ub 512, tier 3712 | 51.3 (45.9-51.5) | 49.3 (48.0-49.8) | 117.5 / 81.5 | 5.22 / 4.51 | 5.84 / 6.44 |
| 1 | auto | ub 2048, tier 2688 | 82.2 (80.3-82.2) | 78.1 (55.4-79.4) | 73.3 / 51.5 | 4.89 / 4.28 | 5.15 / 5.78 |
| 2 | off | ub 512, tier 3712 | 51.6 (41.4-52.1) | 51.0 (21.2-51.7) | 116.8 / 78.8 | 5.24 / 4.61 | 5.85 / 6.41 |
| 2 | auto | ub 2048, tier 2688-2944 | 82.2 (81.2-82.3) | 79.3 (78.3-80.8) | 73.3 / 50.7 | 5.12 / 4.38 | 5.40 / 5.96 |

- Prompts 1.55x to 1.60x faster; decode 2% to 6% slower (the device tier is
  768 to 1024 MiB smaller); the footprint is 0.45 to 0.7 GiB lower, since
  the larger compute buffer takes less than the tier gives up.
- Exact: with the server's own fit for each arm, the 16 greedy tokens and
  their top-20 probabilities after the 4K prompt and the 6K document are
  identical, and the harness found the same 200-token answers in every arm.
- Swap stayed at 342.88 MiB used (as before the jobs) through every run.

Low memory, `LLAMA_LOCALAI_RAM_MIB=9216`:

| Build | Arm | Fit | doc6k prompt | prefill4k prompt | Decode short / doc6k | Footprint doc6k |
|---|---|---|---|---|---|---|
| without `ubatch_first_pays` | off | ub 512, tier 3712 | 51.8 | 50.8 | 5.29 / 4.72 | 5.83 |
| without `ubatch_first_pays` | auto | ub 512, tier 2688 | 53.1 | 52.1 | 5.12 / 4.42 | 4.86 |
| final | off | ub 512, tier 3712 | 51.6 | 51.3 | 5.26 / 4.63 | 5.84 |
| final | auto | ub 512, tier 3712 | 52.1 | 50.1 | 5.18 / 4.75 | 5.83 |

- The first build lowered the tier and still halved the ubatch to 512:
  decode 6% slower for no prompt gain. `ubatch_first_pays` restores the old
  choice there, and the two arms pick the same tiers.

Not measured: GB10 and Thor, where `auto` is off (the fit already keeps the
4096-token ubatch there, see 0083 and 0084); other Apple silicon sizes.

## Rules for 0017

The upstream server drafts up to a fixed `n_max` tokens per step (a
probability floor `p_min` can stop a draft model earlier). With
`spec_adaptive` on, the server asks `draft_policy.h` (LocalAI-owned, tested by
`draft_policy_test.cpp`, copied to `tools/server/` by `prepare.sh`) for the
draft length of each decoding slot at every step. The policy keeps:

- per slot, the acceptance of each draft position, with exponential decay
  (0.9 per verify step), shrunk towards a server-wide estimate (0.98), which a
  new request starts from;
- the wall time of a decode step (decode, drafter `process()` and sampling)
  by the number of tokens in the batch, bucketed by the number of decoding
  slots and the mean context length; only steps without prompt tokens count;
- the wall time of the drafter by the longest draft, by slot bucket;
- a calibration of the drafter's top-candidate probability against the
  observed acceptance, when the drafter reports it.

It picks the lengths that maximise `(slots + expected accepted tokens) /
(drafter time + step time)`, jointly for all slots (greedy by marginal gain),
and drafts nothing unless that beats plain decoding by 5%. A slot that falls
back drafts a 4-token probe after 8, 16, ... up to 128 plain steps; a probe
that produced no draft (an n-gram drafter found no match) is asked for again at
the next step, since it cost nothing. After the
drafter ran, drafts with probabilities are cut where the next token is not
worth its verify time. The length reaches the drafters through the existing
per-sequence limit (`common_speculative_draft_params::n_max`), which every
drafter type honours (the generic truncation in `common_speculative_draft()`),
so draft-simple, eagle3, MTP, DFlash, DSpark, DFlash2, LiliCorr and every
n-gram type work with it. `spec_max_streams` (0002) caps first: while drafting
is paused, every cap is 0 and the policy only measures plain steps. In
automatic mode a paused drafter also rests (it does not process the batches)
and wakes like after plain decoding: a draft model catches up, an MTP, EAGLE3
or DFlash drafter processes 32 batches before it drafts again.

With the field off (the default in `common.h`) the server takes the upstream
path: the only added work is two `ggml_time_us()` calls per step and one per
draft, whose results are discarded.

LocalAI sets the fields after the options and the passthrough flags, when the
drafter types are known (`serving_policy::resolve_spec_mode`, tested in
`serving_policy_test.cpp`). The model option `spec_mode` (`auto`, `adaptive`,
`fixed`, `off`) wins, then the older model option `spec_adaptive`, then a
`--spec-auto`, `--no-spec-auto`, `--spec-adaptive` or `--no-spec-adaptive`
passthrough flag. Without any of them the mode is `auto` (`spec_auto`).
`off` clears the drafter types. With `auto` and no `spec_n_max` set, LocalAI
sets the limit (`serving_policy::auto_draft_ceiling`): 16 for a draft model,
6 with `spec_p_min` 0.75 for MTP, 16 for the DFlash family (upstream clamps it
to the block size minus 1); n-gram types keep their own limits. Unless the
model sets `spec_max_streams`, automatic mode sets it to 1 for MTP and to 0
(never pause) for the other drafters. The decision
goes back to LocalAI as the `drafting` member of the load's engine defaults.
The patch is not involved: the fields stay plain bools.

### Automatic mode (spec_auto)

With `spec_auto` on (it sets `spec_adaptive` too, for the measurements), the
policy runs `draft_policy::mode_controller` instead of the per-slot lengths.
Per bucket of decoding streams it has up to three arms: plain decoding, drafts
of the limit, and drafts of half the limit (only for a limit of 4 or more).
It measures each arm's step time (drafter and decode) in windows of 16 steps
(exponential mean, two windows each at the start) and picks the arm with the
best predicted rate. A stream count seen for the first time (the tail of a
wave of requests passes through many, each for a few steps) starts from the
choice of the nearest settled count and times its other arms after 8 windows.
The predicted rate is `(streams + expected accepted tokens at the arm's
length) / step time`. The expected acceptance comes from the per-slot
acceptance counts above; a drafter that stops before the arm's length (MTP
with `spec_p_min`) is predicted at its measured effective length. A switch
needs a 3% better prediction, and 10% to leave plain decoding. In plain
decoding one stream drafts a 4-token sample now and then (every 8 to 256
steps, from the measured cost of a sample), so the acceptance of the current
text stays known; a sample accepted whole brings the next samples closer. An
arm's step time is measured again after 256 windows when its prediction is
within 70% of the chosen arm, and much later otherwise. Drafts are not cut by
probability in this mode.

Plain decoding must cost what upstream plain decoding costs, so the drafter
skips `common_speculative_process()` on plain steps (an n-gram drafter without
a draft context is not affected). Before a draft model drafts again,
`spec_sync_seq` decodes the skipped tokens into its memory, at most the last
256: an older gap restarts the sequence there, so a catch-up is one short
batch however long the drafter rested. A drafter that reads the target's
hidden states (MTP, EAGLE3, the DFlash family) cannot catch up: its sequence
restarts at the next batch it processes, and the policy has it process 32
batches (plain steps, not timed) before it drafts or samples again. The cost
of those batches counts in the sample interval. Every arm change and every
sample after a rest pays it, so the 10% start margin also guards against
flapping in and out of rest.

| Hook | Anchor (grep) | What it does |
|---|---|---|
MTP on GB10 (Ornith-1.5-35B-A3B Q8_0, embedded head, `spec_n_max` 6,
`spec_p_min` 0.75, 8 slots, unified KV, one slot per client, 256 tokens per
request, total tokens per second, median of 2 rounds, 3 or 4 at 4 streams,
2026-12-03):

| Prompts, streams | off | fixed | automatic, no cap | automatic, MTP at 1 stream |
|---|---|---|---|---|
| code, 1 | 52.0 | 66.4 | 66.5 | 66.7 |
| code, 2 | 71.0 | 76.1 | - | 68.6 |
| code, 4 | 88.7 | 78.4 | - | 84.8 |
| code, 8 | 106.8 | - | - | 102.2 |
| prose, 1 | 59.1 | 65.7 | 65.1 | 64.8 |
| prose, 2 | 84.8 | 72.9 | - | 82.0 |
| prose, 4 | 114.2 | 77.8 | - | 109.8 |
| prose, 8 | 150.9 | 78.1 | 144.3 | 143.9 |

(The column without a cap is from an earlier run with 8 non-pinned clients;
a cap of 2 streams lost 12% on prose at 2 streams.) With the head loaded,
plain decoding stays about 4% slower than without it and the time to the
first token is longer (8 to 13% at one stream), also while the head rests.
The likely cause is on the target side (it still exports hidden states for
the head); not measured. Skipping the
head's own pass over the prompt saved 2 to 4% of the time to the first token
at one stream and cost 6% of the speed on code, so it is not done.

| A1 | `spec_auto` in `common.h`, `--spec-auto` in `arg.cpp` | The field, off by default, and its flag (`LLAMA_ARG_SPEC_AUTO`). |
| A2 | `spec_auto measures drafting against plain decoding` in `server-context.cpp` | At load: the policy in automatic mode, and whether the drafters can catch up. |
| A3 | `spec_idle_step`, `spec_catch_up`, `spec_fill_gaps`, `spec_sync_seq` | Members and the catch-up of the draft memory (above `spec_paused_now`, so 0019's context is unchanged). |
| A4 | `spec_auto, after idle steps` in `pre_decode()` | Catch up a slot's draft memory before it drafts. |
| A5 | `spec_auto leaves the drafter idle` in `update_slots()` | Skip `common_speculative_process()` on a resting step, prompt tokens included (a resting drafter catches up or restarts anyway); fill the gaps first otherwise (catch up, or restart a feature drafter's sequence). |
| A6 | `dp.n_max` in the MTP and EAGLE3 loops of `speculative.cpp` | Stop drafting at the per-sequence limit when `result_p` is set, so a shorter arm also costs less drafter time. |

| Hook | Anchor (grep) | What it does |
|---|---|---|
| S1 | `spec_adaptive` in `common.h`, `--spec-adaptive` in `arg.cpp` | The field, off by default, and its flag (`LLAMA_ARG_SPEC_ADAPTIVE`). |
| S2 | `result_p` in `speculative.h` and `speculative.cpp` | Optional output of the drafter's top-candidate probability per drafted token, filled by draft-simple, eagle3, MTP, DFlash and DSpark next to `result`. Last field of the struct, so the server's positional initialiser is unchanged. |
| S8 | `judge acceptance on the verified part` in `speculative.cpp` | ngram-mod cuts its own draft to `n_max` before it records the draft length, only when `result_p` is set (spec_adaptive). Otherwise its acceptance check (`n_accepted / n_draft_last` below 0.25 five times) sees a 64-token draft of which only the capped part was verified, and resets its n-gram table again and again. |
| S3 | `spec_policy.plan` in `pre_decode()` | Before the slot scan: the generating slots, their cap (`get_n_draft_max()` and `common_speculative_n_max()`, 0 while paused or replaying a draft) and context length go in, a length per slot comes out (`spec_k`). Every 4096 steps one log line says what the policy chose (`spec_policy.report`). |
| S4 | `spec_k[slot.id]` at `n_draft_max` | The length caps `n_draft_max` for a fresh draft only; a pending (replayed) draft is left alone. 0 skips drafting for the slot. |
| S5 | `observe_draft`, `spec_policy.trim` after `common_speculative_draft` | Drafter wall time; then the cut of fresh drafts by probability (`spec_draft` and `spec_draft_q` shortened together, before the checkpoints and `n_draft_tokens`). |
| S6 | `spec_n_decode`, `observe_step` in `update_slots()` | Wall time of the decode loop and `post_decode()`, recorded only when the batch held decode tokens alone. |
| S7 | `observe_accept` in `post_decode()` | Drafted and accepted counts (and the probabilities) of each verify, before the rollback branch, skipped on a replay and with synthetic acceptance. |

`server-context.cpp` gets 51 lines, above the target of about 30: the plan
(S3) and the cut (S5) each need a loop over the slots to build the policy's
input, and keeping them in the server avoids exposing slot internals to the
header. Everything else is one or two lines per hook.

Upstream invariants it relies on. Check them after a bump:

1. `common_speculative_draft()` truncates every drafter's result to
   `dp.n_max` when it is positive (the generic path after `impl->draft()`).
   A drafter that ignores `dp.n_max` while drafting (MTP, DFlash) still
   drafts its full length, then gets cut: correct, but the drafter time does
   not shrink.
2. `pre_decode()` fills `common_speculative_get_draft_params()` with a
   positional initialiser; S2 adds its field after `seed`.
3. `post_decode()` verifies a draft with `common_sampler_sample_and_accept_n*`
   and returns before `common_speculative_accept()` on a rollback with a
   checkpoint (replay); S7 sits before that branch and skips the replay pass.
4. A slot's `spec_draft` is non-empty at the start of `pre_decode()` only for
   a replay; S3 and S4 leave such a slot alone.
5. The decode loop of `update_slots()` (`decode()` then `post_decode()` per
   `n_batch` chunk) is one step; S6 wraps it.

ngram-map-k and ngram-map-k4v remember how many tokens of a value were
accepted and draft no more than that next time, so a short cap of the policy
(a probe) can shorten their later drafts too. Not measured.

Greedy output does not depend on the draft length (verification accepts the
target's argmax), except where a different verify batch shape rounds the
logits differently at a near tie, as with any change of `n_max`.

Measured on NVIDIA Thor (sm_110), Qwen3-8B Q4_K_M, `llama-server` from one
binary with and without `--spec-adaptive`, 8 slots, 16384 context, 8 prompts
of 256 tokens per round with 1, 4 or 8 in flight, temperature 0, median of 3
rounds (total tokens per second; each round uses prompts no earlier round
used, so n-gram tables do not learn the answers):

| Drafter, prompts | 1 stream | 4 streams | 8 streams |
|---|---|---|---|
| Qwen3-0.6B Q8_0 draft, `n_max` 8, prose | +32.9% (42.9 vs 32.3) | +22.1% (53.9 vs 44.1) | +58.7% (138.5 vs 87.3) |
| Qwen3-0.6B Q8_0 draft, `n_max` 8, code edits | +0.2% | -5.9% (91.7 vs 97.5) | +0.4% |
| ngram-mod, code edits | +0.1% | -11.6% (100.7 vs 113.9) | -7.8% (102.3 vs 111.0) |
| ngram-mod, prose | 0.0% | +0.1% | +0.3% |

Measured on NVIDIA GB10, the same model, draft model and server setup
(8 slots, total tokens per second, median of 3 rounds), adaptive against fixed:

| Drafter, prompts | 1 stream | 4 streams | 8 streams |
|---|---|---|---|
| Qwen3-0.6B Q8_0 draft, prose | +32.6% | +63.6% | +39.9% |
| Qwen3-0.6B Q8_0 draft, code edits | +2.6% | +9.7% | -0.8% |
| n-gram, code edits | +1.0% | -2.5% | -15.5% |
| n-gram, prose | -0.2% | +34.4% | -9.3% |

MTP on GB10 (Ornith-1.5-35B-A3B Q8_0, `--spec-type draft-mtp
--spec-draft-n-max 4`, 8 slots, 16384 context, same prompts and rounds,
2026-12-02), total tokens per second, adaptive against fixed, median of 3:

| Prompts | 1 stream | 4 streams | 8 streams |
|---|---|---|---|
| code edits | +6.8% (55.4 vs 51.9) | +16.1% (71.7 vs 61.8) | -13.8% (81.0 vs 94.0) |
| prose | +26.8% (53.5 vs 42.2) | -2.8% (59.6 vs 61.3) | +4.8% (109.8 vs 104.7) |

The runs spread a lot at 4 and 8 streams (fixed drafting, code edits, 8
streams: 79.9 to 98.4). Prose without any drafting was faster than both at 1
and 8 streams (57.9 and 143.3). It is not a clear win, so MTP keeps adaptive
drafting off.

On GB10 at 8 streams on prose, no drafting at all was faster still (294.6
tokens per second), which is what `spec_max_streams` is for. In this batched
setup greedy output with fixed drafting already differs from greedy output
without drafting on most prose prompts, so the output differences between the
runs come from the numerics of the batch size, not from the policy.

The policy stops a draft model that does not pay on prose and is about even
with fixed drafting on code edits, so LocalAI turns it on by default for a
draft model. With n-gram drafting on code edits at several streams it was
slower than fixed drafting on Thor, so it stays off for the n-gram types.
Without drafting at all, prose at 4 and 8 streams is faster still
(68.6 and 249.0 tokens per second): the draft model's `process()` of every
target batch runs whether the policy drafts or not, which only
`spec_max_streams` (0002) or no draft model avoids. A suspect for the
multi-stream loss is the cost of the plan itself (a greedy pass over up to
512 draft positions per step, each with an interpolation scan of the cost
table); profile it before turning the default on for n-gram drafting.

Drop 0017 when upstream chooses the draft length from measured cost
(ggml-org/llama.cpp#27210 adaptive MTP depth, #33352 adaptive n-gram and
#33429 cover parts of it; probe: an adaptive or `n_max` decision in
`common/speculative.cpp` or `tools/server/server-context.cpp`), and map
`spec_adaptive` to the upstream switch.

## Rules for 0018 and 0019 (draft vocabulary trim)

A drafter that scores the whole vocabulary at every drafted token reads its
output matrix once per token: for an MTP head on a model with a vocabulary of
248,320 tokens that is a 2048 x 248320 matrix, 540 MB in Q8_0. 0018 (backport of
#31031) lets the draft context use a copy of only the listed rows of the head
(`llama_context_params::vocab_subset`), in the type and buffer of the head; the
draft multiplies by the copy and scatters the result into a full-size logits
tensor of -inf, so the sampler, the probabilities and `d2t`-less drafters need
no change. The target keeps its full head and verifies every drafted token, so
the output does not change: a token outside the list is never drafted, and that
only lowers the acceptance.

0019 adds what LocalAI needs on top, in the files of its own
(`draft_vocab_policy.h`, copied to `common/` by `prepare.sh`; `common/localai-draft-vocab.h`):

- `vocab_trim`: no file, a shortlist built when the draft context is created
  from the token attributes of the vocabulary: the control and user-defined
  tokens (the chat markers) and the end-of-generation tokens, then the lowest
  ids up to the size. The ids of a byte-level BPE vocabulary are numbered by
  merge order, so the low ids are the common pieces (the same fill the
  upstream list builder uses for the slots it has no counts for).
- `vocab_auto`: the size comes from the vocabulary (`draft_vocab_policy::auto_size`,
  an eighth of it, a multiple of 1024, none below 100,000 tokens), and the server
  keeps the faster head: `llama_set_draft_vocab(ctx, bool)` switches the draft
  context between the shortlist and the full head (a graph reserve on the next
  decode, and the shortlist pointer is part of the graph reuse check), and
  `draft_vocab_policy::controller` compares the tokens per second of the
  server (tokens produced by the verifies over drafter plus step time) in
  alternating windows of 48 steps, probing the other head for one window every 512
  steps. A text the shortlist does not cover (another language) falls back to
  the full vocabulary, and comes back when the shortlist wins again.

LocalAI sets the fields from the model option `spec_vocab_trim` in
`grpc-server.cpp`: `auto` (for `draft-mtp` only), `auto` (for `draft-mtp` only; the default, `draft_vocab_policy::default_mode`), `off`, a number, or
the path of a list file. A `--spec-draft-vocab` passthrough flag sets the same
fields when the option is not set. Unit tests: `draft_vocab_policy_test.cpp`.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| V1 | `vocab_subset` in `llama.h`, `llama-context.cpp`, `llama-graph.cpp` (0018) | The reduced head: parameters, the copy at load, the multiplication and the scatter in `build_lora_mm`. |
| V2 | `llama_set_draft_vocab`, `vocab_subset_active` (0019) | Run-time switch of the draft context; `llm_graph_params::allow_reuse` compares the shortlist pointer. |
| V3 | `vocab_derive` in `speculative.cpp` (0019) | Builds the ids when no file is given, before the draft context is created (for a draft model after it is loaded, for MTP against the target model). It clears `vocab_auto` when there is no shortlist. |
| V4 | `spec_vocab` in `server-context.cpp` (0019) | Tokens and drafter time of each step go into the controller; a change of head calls `llama_set_draft_vocab` on the draft context. Only decode-only steps with a draft count. |
| V5 | `--spec-draft-vocab` in `arg.cpp` (0019) | `auto` and a number next to a file name. |

Measured on NVIDIA Thor (secondary target), Ornith-1.5-35B-A3B Q8_0 (248,320-token
vocabulary, the MTP head reuses the 540 MB output matrix), `llama-server` with
`--spec-type draft-mtp --spec-draft-n-max 4`, 8 slots, one server at a time
(two 38 GB servers do not fit), 8 prompts of 256 tokens per round, temperature
0, median of 3 rounds of total tokens per second. P is the requests in flight.
The full head was measured before, in the middle of and after the runs; the two
full-head runs agree to 0.4% at P=1.

| Setting | prose P=1 | code P=1 | acceptance prose / code |
|---|---|---|---|
| full head | 44.7 / 44.5 / 44.3 | 52.6 / 52.7 / 52.8 | 0.281 / 0.573 |
| 32768 lowest ids (`spec_vocab_trim:32768`) | 53.1 (+19%) | 58.0 (+10%) | 0.260 / 0.504 |
| 65536 lowest ids | 52.8 (+18%) | 58.4 (+11%) | 0.274 / 0.552 |
| `auto` (30720 ids and the guard) | 51.9 (+17%) | 58.0 (+10%) | 0.262 / 0.506 |
| PR list `mix32` (32768) | 53.1 (+19%) | 53.4 (+1.4%) | 0.266 / 0.437 |
| PR list `mix48` (49152) | 53.5 (+20%) | 54.3 (+3%) | 0.271 / 0.465 |

At P=4 the Thor numbers moved with the time of day: the same full-head server
measured 55.8 and 82.1 tokens per second on prose in two runs of the same job,
so only a comparison inside one stretch of time means anything. Inside one
stretch (the job with `full`, `auto`, 32768, `full`): `auto` against the full
head, prose +9% (61.0 against 55.8) and code -1.7% (62.9 against 64.0, inside
the spread of 3%); 32768 against the second full-head run, prose +8% (88.9
against 82.1). No repeatable loss at P=4.

The acceptance drops a little (prose 0.281 to 0.260, code 0.573 to 0.504 at
32768) and the head saving is larger, so the speed rises. The lowest ids beat
the frequency lists of #31031 on code (0.504 against 0.437) because those lists
were built from answers to chat prompts; they cover English and code worse and
Korean and Chinese better (token coverage of this repository's text: English
documentation 93.0% against 89.9%, C++ 94.0% against 85.1%, Korean 44.5% against
70.7%, Chinese 40.2% against 62.7%, at 32768 ids). Text in a language the
shortlist does not cover is what the guard is for. Output: the greedy text is
the same as the full head for 58 of 96 requests, and the two full-head runs
agree with each other on 59 of 96, so the differences are the numerics of the
batch shape (the verify window differs), as for any change of the draft.

NVIDIA GB10 (the baseline for the default), same model and settings, median of
3 rounds, tokens per second. At one request the gain is clear and repeatable:

| Setting | prose P=1 | code P=1 | acceptance prose / code |
|---|---|---|---|
| full head | 47.7 / 48.8 | 57.6 / 57.4 | 0.277 / 0.572 |
| 32768 lowest ids | 57.3 (+18%) | 63.8 (+11%) | 0.252 / 0.509 |
| 65536 lowest ids | 57.4 (+18%) | 67.0 (+17%) | 0.270 / 0.551 |
| `auto` | 55.9 (+16%) | 63.1 (+10%) | 0.254 / 0.524 |

At P=4 the same full-head server moved by 10% between two runs (prose 91.0 and
75.3, code 88.6 and 80.4), so the P=4 rows only bound the effect: `auto` prose
98.7 (+8% against the better full run), `auto` code 81.8 (between the two
full runs), 65536 prose 97.1 and code 89.5. No repeatable loss. Greedy text
equals the full head for 60 of 96 requests for `auto` and 65536 and for the
second full-head run alike, so the differences are batch numerics, not the
trim. Decision: `auto` is the default for `draft-mtp`. The 65536 size looked
better on code here and equal on Thor; the guard and the eighth rule stay, as
the larger shortlist costs part of the saving on a smaller head.

Upstream invariants. Check them after a bump:

1. `build_lora_mm` is the only place the output head is multiplied for the
   MTP graphs; a model that multiplies its head elsewhere keeps the full head
   (the reduced head is looked up by the weight tensor).
2. A draft that maps its vocabulary with `d2t` ignores the list (upstream
   warns), the list holds target ids.
3. `llm_graph_params::allow_reuse` decides graph reuse; a field that changes
   the graph shape must be compared there.

## Rules for 0060 (memory fit record)

The memory fit (`common_fit_params()`, called by `common_fit_apply()` before
the model loads) changes a local copy of the model and context parameters and
logs what it did. Only the tensor split and the tensor override list, which
are buffers of `common_params`, survive it; the chosen `n_gpu_layers`, the
context size and the reason why the fit gave up do not. 0060 keeps them in
`common_params::localai_fit` (`common/localai-fit-report.h`, header only), so
`grpc-server.cpp` reads them from `server_context_impl::params_base` after the
load and builds the `memory_fit` object of the load result
(`fit_report.h`, tested by `fit_report_test.cpp`). The patch changes no
decision of the fit and has no switch. `prepare.sh` probes the field
(`LOCALAI_HAS_FIT_REPORT`); a fork without the patch returns no report.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| R1 | `localai-fit-report.h` in `common.h` | The include and the field `localai_fit` after `fit_params_target`. |
| R2 | `localai_fit_report_begin` in `common.cpp` | `common_fit_apply()` clears the record, then records the inputs and keeps the status that `common_fit_params()` returns (upstream discards it). |
| R3 | `localai_fit_report_end` in `common.cpp` | Records `n_gpu_layers` and `n_ctx` after the fit. |
| R4 | `localai_fit_last_message()` in `fit.cpp` | Each catch block of `common_fit_params()` keeps the exception message ("n_gpu_layers already set by user to 999, abort", ...). |
| R5 | `n_ctx_loaded` in `common.cpp` | The size of the context that `common_init_result` created. |
| R6 | `localai_fit` in `server-context.cpp` | `server_context_impl::load_model()` copies the record from its `params_base` to the caller's `params`. |

The record also keeps the tensor split and the override list that the fit
wrote (they live in buffers of the server's own copy of the parameters, which
the caller cannot reach). `grpc-server.cpp` takes the rest from the loaded
model: the GPU devices
(`llama_model_n_devices`, `llama_model_get_device` from `src/llama-ext.h`),
the layer count, and the per-device layer counts that the fit writes to
`tensor_split` with two or more GPUs. A layer counts as "experts in host memory" when an override
with a host buffer type matches its FFN tensors (`blk.N.ffn_...`); a pattern
without a layer number (`cpu_moe`) counts every layer.

Upstream invariants it relies on. Check them after a bump:

1. `common_fit_apply()` is the only caller of `common_fit_params()` for the
   main model, and `common_init_result` passes the caller's `common_params`
   to it by reference (the server's `params_base`).
2. `common_fit_params()` reports every give-up by throwing
   `common_params_fit_exception` or `std::runtime_error` inside
   `common_params_fit_impl()` and catching it.
3. The fit writes per-device layer counts to `tensor_split` only with two or
   more devices, and its overrides use `blk\.N\.ffn_...` patterns with the
   CPU buffer type for host memory.
4. `n_gpu_layers` -1 means auto to the fit and all layers to the loader; the
   fit gives up when it is anything else ("already set by user").

Drop 0060 when upstream returns the fit's decisions to the caller (probe: a
result struct or out-parameter of `common_fit_params()` or
`common_fit_apply()`), and read that instead.

## Rules for 0061 (fit_stream)

Upstream's fit (`common/fit.cpp`) compares the model with the free memory of
the GPUs only and treats host memory as unlimited. It never sets the MoE
cache, the load mode or repacking. With `--repack` (on by default) and the
pinned host buffer of a GPU backend (unless `--no-host`), the host weights are
copied to ordinary memory: only tensors in the default CPU buffer type stay
backed by the mapping (`llama-model.cpp`, the `buffer_from_host_ptr` branch
where the weight buffers are created). So a MoE model larger than RAM runs out of memory instead of
reading its experts from the file.

0061 runs after the fit, in `common_fit_apply()`, from
`common/localai-fit-auto.cpp`:

1. It skips everything when the fit left every layer on a GPU and no tensor
   override points to host memory (a model that fits keeps upstream's path and
   load time; `on` still streams), and when the fit reported an error.
2. It measures the model again with the fitted parameters
   (`common_get_device_memory_data()`, a `no_alloc` load).
3. MoE cache: when expert weights stay in host memory and `moe_cache_size` is
   0 (and there is no draft or MTP model), it reserves a cache of a quarter of
   the host weights, at most 4 GiB, in steps of 256 MiB, and runs the fit again
   with the cache set: the cache is part of the memory of the context, so the
   fit gives it room by keeping fewer experts on the GPU. It halves the cache
   up to twice when that does not fit, and goes back to the first fit when no
   size works. (Sizing the cache from the memory the fit left free finds almost
   none: the fit fills each GPU up to its margin.)
4. Host memory: when the weights, context and compute buffers in host memory
   (plus everything on an integrated GPU, which shares the RAM) exceed the
   available RAM less 2 GiB, it streams: load mode `mmap` (from `auto` or
   `none`), no repack, no host buffer. A load mode the user set to `mlock`,
   `mmap+mlock` or `dio` is kept, with a warning, and nothing streams. The
   available RAM is `MemAvailable`, capped by the headroom of the process's
   cgroup v2 and of each parent with a `memory.max` (file cache counts as free).
   A CPU-only load, where the fit gives up, takes the same path.
5. While streaming, the loader maps the expert tensors with random access
   advice and without `MAP_POPULATE` (`src/localai-stream.h`), and the CPU
   `MUL_MAT_ID` asks the kernel to read the experts the op selected, all at
   once, in 128 KiB steps (`ggml/src/ggml-cpu/localai-expert-readahead.h`).
6. It records what it did in `common_params::localai_fit` (0060), which the
   `memory_fit` report returns.

The no-repack and no-host step sits behind one function,
`localai_fit_stream_plain_mmap_path()`, which returns true today. A
disk-backed host MoE cache (upstream #33248) keeps the experts out of the host
buffers and uploads faster from pinned memory, so a backport of it makes that
function return false while its cache is on.

Switches: `common_params::localai_fit_stream` (0 off, 1 auto, 2 on, -1 unset;
model option `fit_stream`). The field wins; unset, the environment variable
`LLAMA_LOCALAI_FIT_STREAM=off|auto|on` gives the default, then auto.
`grpc-server.cpp` sets the field from the model option, else from the instance
default `LOCALAI_FIT_STREAM` (an invalid value is ignored with a warning), so
that the option of a model wins.

Modes. `auto` streams only when the host weights do not fit in the available
RAM; `on` always streams. `off` is not upstream's behaviour: a load whose host
weights do not fit in the available RAM would otherwise be paged in from disk
by the kernel (a plain mmap), so `off` refuses it. `localai_fit_auto_apply()`
sets `common_params::localai_fit.refusal`, and `common_init_result` stops
before it loads the model; `grpc-server.cpp` puts the message in the load error
("model does not fit in memory and disk streaming is disabled (fit_stream:
off): it needs N MiB of host memory and M MiB are available"). With `off` it
does no MoE cache reservation and no mapping change. A model that fits, or that
the fit left entirely on the GPUs, takes the upstream path. Nothing in
`fit_stream` writes to disk: no usage profile, sidecar file or trace exists. A
feature that writes would be a separate switch, off by default. For A/B tests:
`LLAMA_LOCALAI_STREAM_MADV=0` keeps upstream's mapping advice while streaming,
`LLAMA_LOCALAI_EXPERT_READAHEAD=0` turns the read-ahead off (fit_stream sets it
to 1 when it streams, unless it is set).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `localai_fit_stream` in `common.h` | The switch field. |
| F2 | `localai_fit_auto_apply` in `common.cpp` | Runs fit_stream after `common_fit_params()`; the include. |
| F2b | `localai_fit.refusal` in `common.cpp` | `common_init_result` stops before loading when `fit_stream` off refused the load. |
| F3 | `localai-fit-auto.cpp` in `common/CMakeLists.txt`, `localai-stream.cpp` in `src/CMakeLists.txt` | Build the new files. |
| F4 | `localai_stream_active` in `llama-model-loader.cpp` | `init_mappings()` adds the expert tensor ranges to the ranges it gives `llama_mmap` (random advice, no populate) while streaming. |
| F5 | `localai_expert_readahead` in `ggml-cpu.c` | After `MUL_MAT_ID` groups the rows by expert (thread 0), the read-ahead of the selected experts. |

Upstream invariants it relies on. Check them after a bump:

1. `common_fit_apply()` gets the `llama_model_params` and
   `llama_context_params` that `common_init_result` then loads with.
2. `common_get_device_memory_data()` returns one entry per device of the
   model, then the host, each with model, context and compute bytes.
3. `llama_mmap` maps a "lazy" range with `POSIX_MADV_RANDOM` and leaves out
   `MAP_POPULATE` when any such range exists; the WILLNEED prefetch covers the
   rest of the file.
4. Host tensors in the default CPU buffer type are backed by the mapping when
   the load mode maps the file (`buffer_from_host_ptr`).
5. In `ggml_compute_forward_mul_mat_id`, thread 0 fills `matrix_row_counts`
   before the barrier, and expert `e` of `src0` is `nb[2]` bytes at
   `e * nb[2]`.

Measured on a 16-core x86 host without a GPU, Qwen3-30B-A3B Q4_K_M (17.3
GiB file, 18396 MiB in host memory with a 4096 context), 16 threads, varied
token ids (a repeated token selects the same experts every step and hides the
cost of streaming), page cache dropped before each run, two runs each:

| Setting | Memory limit | Load | pp64 or pp256 t/s | tg t/s | Major faults |
|---|---|---|---|---|---|
| fit_stream off | none | 6.2 s | 297, 291 (pp256) | 20.0, 19.9 | 18 |
| fit_stream auto (does not stream) | none | 6.4 s | 291, 289 (pp256) | 19.8, 19.9 | 13 |
| fit_stream off | cgroup 10 GiB | killed (out of memory) after 8 s | - | - | - |
| auto: mmap, no repack, no host, random advice, read-ahead | cgroup 10 GiB | 1.0 s | 182, 189 (pp64) | 11.7, 11.6 | 800 |
| same without the read-ahead | cgroup 10 GiB | 3.9 s | 202, 202 (pp64) | 6.1, 6.1 | 2.55 M |
| same with upstream's advice (populate, sequential) and no read-ahead | cgroup 10 GiB | 12.0 s | 6.3, 6.3 (pp64) | 0.14, 0.15 | 120 k |
| auto (streams) | cgroup 6 GiB | 0.9 s | 15.8, 16.4 (pp64) | 5.6, 5.6 | 2.4 k, 3.0 k |
| fit_stream on (streams although RAM is enough) | none | 1.0 s | 375, 386 (pp256) | 17.2, 17.5 | 353, 118 |

The random advice is what makes streaming usable (upstream's
`MAP_POPULATE` and sequential read-ahead thrash once the file does not fit),
and the read-ahead doubles decode on top of it. When the model fits, streaming
costs about 13% of decode on this host (no repacked kernels), which is why
`auto` streams only when the host weights do not fit. Without a memory limit
fit_stream measures once more at load (about 0.2 s) and changes nothing.
Turning repacking off changes the CPU kernels used for the host weights, so
streamed output is not bit-identical with a repacked load; the advice and the
read-ahead are only hints.

Through LocalAI's `llama-cpp` grpc-server (CPU build, same model, a
`LoadModel` and one 128-token `Predict` with a 73-token prompt): without a
limit and with `fit_stream` auto, the load result carries `memory_fit` with
`status` `unchanged`, `streaming` false, and decode runs at 18.4 tokens per
second (18.6 with an explicit `gpu_layers: 999`, `auto_layers` false). Under a
10 GiB cgroup limit, auto reports `status` `adjusted`, `streaming` true,
`load_mode` `mmap`, `repack` false, `no_host` true, 18167 MiB needed against
10170 MiB available, and decodes at 10.8 tokens per second; with
`fit_stream:off` the backend is killed and the load fails. `fit_stream:on`
without a limit streams as well (14.1 tokens per second).

MoE cache on NVIDIA Thor (sm_110, unified memory, `llama-bench`-like probe
with 512 prompt and 128 generated tokens of varied token ids), Ornith 1.5
35B-A3B Q8_0 (37.8 GB), context 8192, fit target 90 GiB so that the fit must
keep experts in host memory (9 layers without a cache; no real out-of-memory
case exists on this 122 GB host):

| Setting | Layers with experts in host memory | Decode t/s (3 runs) |
|---|---|---|
| no cache (`fit_stream` off) | 9 | 26.2, 26.8, 26.4 |
| `fit_stream` auto: reserves 1536 MiB and fits again | 11 | 33.6, 33.6, 32.2 |
| explicit `moe_cache_mib` 2048 | 12 | 38.5, 42.3 |
| explicit `moe_cache_mib` 8192 | 19 | 38.4, 38.2 |

A cache set after the fit, from the memory the fit left free, would be almost
empty: the fit fills each GPU up to its margin (233 MiB left here). That is
why 0061 reserves the cache and fits again. A model that fits (Qwen3-8B
Q4_K_M, 37 of 37 layers on the GPU) is not touched by `auto`: same layers,
prompt 1277 and decode 40.0 t/s with `fit_stream` off, 1279 and 40.2 with auto
(3 runs each, within 1%).

The three modes on a model that does not fit, with `LLAMA_LOCALAI_RAM_MIB=20000`
(a 20000 MiB RAM budget) for the 37.8 GB model on Thor, 64 prompt and 16
generated tokens:

| Mode | CPU only | With the GPU (experts of 11 layers in host memory, 1536 MiB cache) |
|---|---|---|
| `off` | load refused: "model does not fit in memory and disk streaming is disabled (fit_stream: off): it needs 35834 MiB of host memory and 20000 MiB are available (2048 MiB are kept free)" | load refused (needs 35850 MiB) |
| `auto` | streams (mmap, no repack, no host buffer): 6.7 t/s | streams: 27.5 t/s |
| `on` | streams: 10.3 t/s | streams: 22.3 t/s |

Not done: reading ahead the experts of layer l+1 from the choices of the
previous token, the read-ahead in the MoE cache copy callback, a contiguous
per-expert file layout and #33248 itself.

## Rules for 0008

Scope: `common/` only. New files `common/gbnf-to-lark.{h,cpp}` (the
translation); additions to `common/llguidance.cpp` (the sampler); small hooks
in `common/sampling.cpp`, `common/sampling.h`, `common/common.h` and
`common/CMakeLists.txt`. No change to `src/`, the server or GBNF itself.

With `grammar_llguidance` off (the default), sampling goes through the
upstream code. Three changes reach the existing llguidance path (the
JSON-schema grammars LocalAI sends with `%llguidance`), and only when such a
grammar is in use:

- the llguidance tokenizer marks added (user-defined) tokens such as
  `<tool_call>` special: a grammar matches them by id, not by text
  (`common_llg_token_is_special`);
- the end token of the llguidance tokenizer is EOT only when EOT ends the
  generation, EOS otherwise: gpt-oss has `<|end|>` as EOT but goes on after
  it (`<|end|><|start|>assistant...`), and llguidance stops the grammar at its
  end token;
- the one-token fast path: when the mask is not computed yet and at most 8
  candidates are left, each one is checked with `llg_matcher_validate_tokens`
  instead of computing the mask over the whole vocabulary.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| L1 | `grammar_llguidance` in `common.h` | The field, off by default. |
| L2 | `llama_sampler_init_llg_from_gbnf` in `sampling.cpp` | In `common_sampler_init`, before the GBNF branch: for an `OUTPUT_FORMAT` or `TOOL_CALLS` grammar that is GBNF, try llguidance; on failure log a warning and go on to the upstream GBNF branch, now guarded by `!grmr`. |
| L3 | `grammar_on_llg` in `sampling.cpp` | The upstream prefill loop skips the llguidance sampler, which prefills itself. |
| L4 | `common_llg_token_is_special` in `llguidance.cpp` | The tokenizer change above. |
| L5 | `LLG_FAST_PATH_MAX` in `llguidance.cpp` | The fast path above, in `llama_sampler_llg_apply`. |
| L6 | `llama_sampler_llg_gbnf` in `llguidance.cpp` | The sampler of a translated grammar: lazy triggers, prefill, fast path, GBNF shadow and fallback. The last 8 compiled grammars are kept per process and cloned, since an agent sends the same tool set every turn (Qwen3-Coder format, 128 tools: 430 ms to compile, 19 ms from the cache). |

Upstream invariants it relies on. Check them after a bump:

1. GBNF syntax as `llama-grammar.cpp` parses it, and the generators emit only
   `<[id]>` and `!<[id]>` token references (no `<name>`). A new construct
   makes the translation throw, and the request uses GBNF with a warning.
2. Lazy trigger semantics of `llama_grammar_accept_impl`: token triggers
   (the trigger token is fed to the grammar), patterns matched against the
   text since the start (`^...$` must match all of it), the replay from the
   first non-empty capture group, tokens that start before it fed as a
   partial piece. `llg_gbnf_trigger_find` and the accept function copy this.
3. `common_sampler_init` builds the trigger patterns (`WORD` escaped,
   `PATTERN_FULL` anchored) before the grammar branch, and computes the
   prefill tokens from `params.generation_prompt` after it. The sampler
   computes the same prefill for its GBNF replay.
4. `common_sampler_sample` checks the sampled token alone first (an array of
   one candidate) and applies the grammar to the full array only after a
   rejection. The fast path and the GBNF shadow rely on this.
5. Speculative decoding saves and restores the grammar with
   `llama_sampler_clone` and `llama_sampler_copy`; the sampler has no
   `copy_state`, so the copy goes through clone. The clone copies the
   matcher, the trigger state, the history and the GBNF shadow.
6. The llguidance C API of the pinned version (v1.0.1): `llg_new_matcher`,
   `llg_matcher_validate_tokens`, `llg_matcher_is_stopped`,
   `llg_clone_matcher`.

Why the translation is more than a GBNF to Lark port (keep these when
editing `gbnf-to-lark.cpp`):

- llguidance runs a rule one byte per Earley step and stops at 50000 items
  per mask. The "text until a delimiter" and trigger-scan automata of the
  generated grammars (one rule per state) are right-linear, so each group
  becomes regex terminals by state elimination; token steps stay rules.
- llguidance lexes greedily and never backtracks. A text terminal that may
  hold part of its delimiter would swallow it, so a sequence "group rest"
  folds the rest into a copy of the group (`fold_group_suffixes`). Where
  lexeme boundaries still differ between alternatives (two templates of the
  tree: an undeclared-tool alternative in LFM2.5, the header literals of
  muse-glimmer), the GBNF shadow catches the rejection and the request goes on
  on GBNF.
- llguidance matches a special token only by id. A literal that spells one
  also accepts the token, and free text (`[^...]`, `.`) also accepts the
  special tokens the grammar does not name with `<[id]>`, except
  end-of-generation tokens.
- A llguidance lexeme never matches the empty string, so a regex terminal of
  the state elimination that can be empty is written `TERM?`: two special
  tokens in a row have no text between them.

The check: `llg_template_grammars_check.cpp` (ctest with
`-DLLAMA_GRPC_BUILD_TESTS=ON` and llguidance) builds the tool grammar of every
template in `models/templates` for a fixed tool set, through the server path
(chat session, trigger conversion), with the vocab files of the tree. It
translates and compiles each grammar and replays free text, the call the
template renders, the call glued to text (a trigger inside a token), and a
call with a wrong argument, token by token on both engines, with a
clone-and-restore halfway. It fails when a grammar does not translate or
compile, or when the engines disagree. CI runs it on every pull request
that touches `backend/cpp/llama-cpp` (`tests-llama-cpp-llg-templates` in
`test-extra.yml`), through `llg-template-check.sh`: a CPU build of the pin
with the patches and llguidance, no gRPC. The same script runs locally
(`LLGUIDANCE_PREBUILT=<dir>` skips cargo). By hand on a built tree:

```
llg_template_grammars_check llama.cpp/models/templates \
  llama.cpp/models/ggml-vocab-qwen35.gguf llama.cpp/models/ggml-vocab-llama-bpe.gguf \
  llama.cpp/models/ggml-vocab-gemma-4.gguf
```

`LLG_CHECK_ONLY=<name>` runs one template, `LLG_CHECK_DUMP=<dir>` writes the
GBNF and Lark of each, `LLG_CHECK_SHOW=1` prints the rendered call.

Drop 0008 when upstream runs its generated grammars on llguidance with lazy
triggers (probe: `llguidance` next to `grammar_lazy` or `grammar_triggers` in
`common/sampling.cpp` or `common/llguidance.cpp`), or when the generators can
emit llguidance grammars directly. If upstream changes `common_llg`, the
tokenizer in `llguidance.cpp` or the grammar branch of `common_sampler_init`,
re-port L2 to L5 from the anchors above.

## Rules for 0014 (CUDA MMVQ weight staging before the PDL wait)

Scope: the CUDA backend, NVIDIA Hopper and newer (the archs where ggml uses
programmatic dependent launch, `GGML_CUDA_USE_PDL`). New file
`ggml/src/ggml-cuda/localai-pdl-stage.cuh`; hooks in `mmvq.cu` and one field
in `common.cuh`. HIP, MUSA and older archs compile to the upstream code.

With PDL a kernel can be resident while the kernels before it still run;
`ggml_cuda_pdl_sync()` makes it wait for them. Upstream `mul_mat_vec_q`
waits before it touches any memory, weights included, and never triggers its
successor early. With 0014, a block without MUL_MAT_ID ids computes its src0
offset from the block index, prefetches all of its src0 rows (and the fused
gate rows) into L2, then waits. After the main loop it calls
`ggml_cuda_pdl_lc()`, so the next kernel can launch during the reduction and
the store. Arithmetic and summation order are unchanged: results are
bit-identical.

Safety: the code before the wait can overlap any earlier kernel of the chain,
not only the previous one (a kernel such as `quantize_q8_1` triggers its
successor at its start). So it reads only tensors in a buffer with usage
`GGML_BACKEND_BUFFER_USAGE_WEIGHTS`, which no kernel of the graph writes.
A quantized KV cache or any compute tensor as src0 keeps the upstream order.
The early trigger is safe because a dependent kernel still waits for the full
completion of this one (`griddepcontrol.wait` semantics) before it reads dst,
and the code before its own wait never writes.

`LLAMA_LOCALAI_PDL_STAGE` (read once per process): `0` runs the upstream
code, `1` (default) stages weights, `2` stages any src0. `2` exists for
`test-backend-ops`, which does not allocate its tensors as weights. The model
option `localai_pdl_stage` writes `1` (`true`) or `0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| P1 | `localai_pdl_stage` in `ggml_cuda_mm_fusion_args_device` (`common.cuh`) | One `int` field that carries the staging bits to the kernel. |
| P2 | `localai_pdl_stage_mmvq` before `ggml_cuda_pdl_sync()` in `mul_mat_vec_q` (`mmvq.cu`) | The L2 prefetch of the block's rows, only without ids. |
| P3 | `localai_pdl_stage_trigger` before `tmp_shared` in `mul_mat_vec_q` | The early launch trigger after the main loop. |
| P4 | `fusion_local.localai_pdl_stage` in `ggml_cuda_mul_mat_vec_q` | Sets the bits from the buffer usage of src0 and of the fused gate. |
| P5 | `#include "localai-pdl-stage.cuh"` at the top of `mmvq.cu` | |

Upstream invariants it relies on. Check them after a bump:

1. `mul_mat_vec_q` calls `ggml_cuda_pdl_sync()` once, before the first read
   of ids, src1 or dst, and the channel and sample of src0 without ids are
   `fastdiv(channel_dst, channel_ratio)` and `fastdiv(blockIdx.z,
   sample_ratio)`.
2. Every thread of the block reaches the line after the main K loop (no early
   return before it), and nothing after it reads an input the next kernel
   can write.
3. Weight tensors live in buffers with usage
   `GGML_BACKEND_BUFFER_USAGE_WEIGHTS` and no graph node writes them.
4. Each PDL-launched kernel calls `ggml_cuda_pdl_sync()` before it reads the
   output of an earlier kernel and writes nothing before it.

Measured on NVIDIA Thor (sm_110) and GB10 (DGX Spark, sm_121), CUDA 13.0,
the same binary with the switch off and on, alternated, 3 runs of
`llama-bench -n 128 -p 0 -r 5 -fa 1`, medians (t/s; spread across runs
under 1%):

| Model | Thor off | Thor on | on/off | GB10 off | GB10 on | on/off |
|---|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | 40.58 | 43.12 | 1.063 | 46.93 | 53.32 | 1.136 |
| gpt-oss-20b MXFP4 | 53.83 | 57.34 | 1.065 | 86.28 | 89.41 | 1.036 |
| Ornith-1.5-35B-A3B Q8_0 (MoE) | 52.05 | 55.49 | 1.066 | 63.78 | 65.64 | 1.029 |

The early trigger alone gave -0.9% to +1.3%, and a prefetch of only the first
weight line of each thread gave +0.2% to +4.2%; the whole-row prefetch is
what helps. In `test-backend-ops perf` a lone MUL_MAT (n 1 to 4) gets slower
on Thor (geomean +7.8%, up to +23% for Q4_K with k = 4096) and is unchanged on
GB10 (geomean -1.4%): with nothing running before the kernel, the prefetch
only adds requests. In a graph the prefetch overlaps the kernels before the
mat-vec. Upstream PDL as a whole gives +0.1% to +1.4% on these devices
(`GGML_CUDA_PDL=0` against the default), so the gain comes from the staging,
not from PDL itself.

Drop it when the pin contains an equivalent: watch for MMVQ code before
`ggml_cuda_pdl_sync()` or a `ggml_cuda_pdl_lc()` in the dense
`mul_mat_vec_q`.

## Rules for 0015 (CUDA few-row MMQ start per GPU)

Scope: the CUDA backend, NVIDIA Thor (sm_110, cc 1100) and GB10 (DGX Spark,
sm_121, cc 1210). New file `ggml/src/ggml-cuda/localai-mmq-few-start.cuh`,
one include and one hook in `mmq-few.cu`. Other GPUs, HIP and MUSA run the
upstream start. No new kernel: it only moves the point where
`ggml_cuda_should_use_mmq_few()` hands a matmul with few src1 columns from
MMVQ to few-row MMQ, so both sides are upstream kernels that
`test-backend-ops` covers. The results are within `test-backend-ops`
tolerance, not bit-identical (the two kernels round differently;
perplexity with 3-token micro-batches moves in the third decimal, for
example Qwen3-8B 5.0268 off, 5.0134 on).

What upstream does at the pin (`ggml_cuda_mmq_few_min_ncols`): on GB10,
few-row MMQ from 2 columns for every type that has a few-row decoder
(IQ4_NL and IQ4_XS from 8), `MUL_MAT_ID` included. On other NVIDIA GPUs from
Ampere on, `MUL_MAT` from 3 to 6 columns by type (Q4_K 4, Q8_0 5, tuned on
an RTX 5090) and `MUL_MAT_ID` after the MMVQ limit (9).

0015 changes, when `LLAMA_LOCALAI_MMQ_FEW_START` is unset or `1`:

| GPU | `MUL_MAT` | `MUL_MAT_ID` |
|---|---|---|
| Thor | Q4_K from 2 (upstream 4), Q8_0 from 4 (upstream 5) | Q8_0 from 6 (upstream 9) |
| GB10 | every type from 3 (upstream 2) | unchanged |

`0` runs the upstream start everywhere. The model option
`localai_mmq_few_start` writes `1` (`true`) or `0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| S1 | `localai_mmq_few_start_min_ncols` in `ggml_cuda_should_use_mmq_few` (`mmq-few.cu`) | Wraps the upstream start from `ggml_cuda_mmq_few_min_ncols`; returns it unchanged when it is 0 (no few-row decoder, or a row too short). |
| S2 | `#include "localai-mmq-few-start.cuh"` at the top of `mmq-few.cu` | |

Upstream invariants it relies on. Check them after a bump:

0. The upstream start also depends on `fp4` (NVFP4 weights on Blackwell,
   ggml-org/llama.cpp#32610). 0015 leaves NVFP4 as upstream: the GB10 rule
   raises a start only to 3, below the NVFP4 start, and the Thor rules name
   Q4_K and Q8_0 only.
1. `ggml_cuda_should_use_mmq_few()` is the only place that decides between
   MMVQ and few-row MMQ for `MUL_MAT` and `MUL_MAT_ID` with 2 to 8 columns,
   and every caller goes through it: the dense and `MUL_MAT_ID` dispatch
   and the graph-sync check in `ggml-cuda.cu`, and the fusion checks in
   `fusion.cu`, so a fused node and its kernel agree.
2. A start the hook returns is only a lower bound: the alignment and
   row-length checks after it still apply, and a matmul that fails them
   runs MMVQ as upstream does.
3. The GB10 entry was measured with 0014 on (MMVQ weight staging). With
   `LLAMA_LOCALAI_PDL_STAGE=0`, MMVQ at 2 columns is slower and the
   upstream start may be the better one.
4. When upstream retunes `ggml_cuda_mmq_few_min_ncols` for Thor or GB10,
   measure again and drop the entry that no longer wins.

Measured on Thor and GB10, CUDA 13.0, the same binary with the switch off
and on, alternated, 3 runs, median t/s (spread between runs under 1% unless
noted), `llama-batched-bench -npp 128 -ntg 64` decode, and `llama-bench -p N
-ub 8 -n 0` for an N-token window in one micro-batch:

GB10 (`llama-batched-bench -npp 128 -ntg 128` decode t/s; window pp2 and
pp3), upstream start vs 0015:

| Model | 1 stream | 2 streams | 3 streams | pp2 | pp3 |
|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | 52.08 / 52.04 (-0.1%) | 94.53 / 98.57 (+4.3%) | 140.20 / 139.69 (-0.4%) | 94.51 / 98.48 (+4.2%) | 142.54 / 142.93 (+0.3%) |
| Llama-3.1-8B Q4_K_M | 52.93 / 52.93 (0.0%) | 96.06 / 100.13 (+4.2%) | 142.61 / 141.83 (-0.5%) | 96.17 / 99.86 (+3.8%) | 144.66 / 145.22 (+0.4%) |
| Ornith-1.5-35B-A3B Q8_0 | 63.30 / 64.34 (+1.6%, spread 2%) | 97.66 / 98.82 (+1.2%) | 124.98 / 125.30 (+0.3%) | 91.31 / 91.10 (-0.2%) | 119.33 / 120.17 (+0.7%) |

At 1 and 3 streams the two settings run the same kernels, so those
differences are noise.

GB10 again with the final patch (`-npp 128 -ntg 64`, 4 streams added), switch
off vs on:

| Model | 1 | 2 | 3 | 4 | pp2 | pp3 | pp4 |
|---|---|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | -0.1% | 91.97 / 95.86 (+4.2%) | -0.6% | -0.6% | 92.26 / 95.84 (+3.9%) | 0.0% | +0.2% |
| Llama-3.1-8B Q4_K_M | -0.3% | 92.99 / 97.27 (+4.6%) | -0.5% | -0.7% | 93.38 / 97.07 (+4.0%) | +0.3% | -0.3% |
| Ornith-1.5-35B-A3B Q8_0 | -0.5% | +1.2% | +0.5% | +0.7% | +0.4% | -1.3% | +0.5% |

From 3 columns up both settings run few-row MMQ on GB10, so the cells
other than 2 streams and pp2 are noise.

Thor (`-npp 128 -ntg 64`), switch off vs on:

| Model | 1 | 2 | 3 | 4 | 6 | 8 | pp2 | pp3 | pp4 |
|---|---|---|---|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M | +1.0% | 77.82 / 87.14 (+12.0%) | 97.50 / 125.21 (+28.4%) | +0.4% | +0.3% | -0.1% | 78.58 / 87.83 (+11.8%) | 101.12 / 131.32 (+29.9%) | +1.2% |
| Ornith-1.5-35B-A3B Q8_0 | -0.3% | +1.5% | +0.5% | +2.0% | 163.93 / 174.62 (+6.5%) | 183.52 / 199.90 (+8.9%) | -1.2% (spread 3%) | +1.1% | +0.4% |

Llama-3.1-8B Q4_K_M on Thor measured like Qwen3-8B: 78.86 / 89.54 (+13.5%)
at 2 streams and 99.82 / 129.65 (+29.9%) at 3.

Op level (`test-backend-ops perf`, us per op, Thor, upstream start vs
few-row from 2): Q4_K 4096x4096 at 2 and 3 columns 53.7 and 66.0 vs 32.4,
Q4_K 12288x4096 158 and 204 vs 92, Q8_0 8192x2048 at 2 to 4 columns 60 to
83 vs 51. Losses that kept the table narrow: Q6_K 4096x12288 at 2 and 3
columns 168 and 177 vs 193, the Q8_0 output head (248320 rows) at 2 and 3
columns 2150 vs 2414, Q8_0 `MUL_MAT_ID` at 2 to 4 tokens
(Ornith-1.5-35B-A3B decode at 2 streams 3% to 9% slower). On GB10, MMVQ at 2 columns beats few-row MMQ for
Q6_K 4096x12288 (173 vs 202), Q8_0 4096x4096 (18 vs 24) and Q4_K 4096x12288
(83 vs 92); at 3 columns and up few-row MMQ wins. Moving the GB10 output
heads to 4 columns, or `MUL_MAT_ID` to 3 or 4 tokens, measured 0% to 2.5%
slower and is not in the table.

GB10 `MUL_MAT_ID`, measured and not carried: a later few-row start for
MoE experts (MMVQ below it), against the GB10 start of 0015 (upstream, 2
tokens). Decode t/s, `-npp 128 -ntg 128`, 6 alternated rounds, median;
the spread between rounds is under 1% in every cell:

| Model | Start | 2 | 3 | 4 | 6 | 8 |
|---|---|---|---|---|---|---|
| Ornith-1.5-35B-A3B Q8_0 | 2 (0015) | 98.79 | 125.69 | 148.56 | 182.59 | 209.67 |
| | 4 | -0.7% | -1.7% | -0.1% | 0.0% | +0.1% |
| | 5 | -0.6% | -1.6% | -3.0% | +0.7% | -0.1% |
| | 6 | -0.6% | -1.7% | -3.0% | +0.9% | +0.1% |
| | 9 (never) | -0.5% | -1.6% | -3.1% | -5.6% | -8.5% |
| OLMoE-1B-7B Q8_0 | 2 (0015) | 246.04 | 308.53 | 355.42 | 442.62 | 517.35 |
| | 4 | -8.0% | -13.6% | 0.0% | +0.1% | +0.1% |
| | 5 | -8.1% | -13.6% | -18.6% | +0.6% | +0.1% |
| | 6 | -8.0% | -13.5% | -18.5% | +0.3% | -0.3% |
| | 9 (never) | -8.1% | -13.6% | -18.5% | -26.9% | -35.6% |

Every token count that moves to MMVQ is slower, and no start is faster
anywhere by more than 1%. gpt-oss-20b (MXFP4 experts, K=2880, which
few-row MMQ does not take) is within 0.2% for every start. At op level
(`test-backend-ops perf`) MMVQ is faster at 2 tokens for the Ornith expert
shapes (Q8_0 512x2048: 14.3 vs 33.6 us; 2048x512: 15.8 vs 29.0 us) and
slower from 4 tokens up (8 tokens: 317 vs 281 us, 303 vs 272 us), but the
2-token gain does not show end to end. On Thor few-row MMQ for `MUL_MAT_ID`
starts at 6 tokens, as in the table above.

Drop or retune it when the pin changes `ggml_cuda_mmq_few_min_ncols` for
these GPUs (probe: a Thor entry, or a GB10 start other than 2).

## Rules for 0016 (CUDA MUL_MAT_ID with 2 to 8 tokens, expert read once)

Scope: the CUDA backend. New file `ggml/src/ggml-cuda/localai-mmvq-moe-group.cuh`
(kernel and host launch), one include and one dispatch branch in `mmvq.cu`.

What upstream does at the pin, for `MUL_MAT_ID` with 2 to 24 tokens:

- Few-row MMQ (`mmq-few.cu`) groups the tokens by expert: one CUDA block
  per (expert, group of up to 8 of its tokens), so each expert is read once
  per window. It covers Q8_0, Q3_K to Q6_K, IQ3_S, IQ4_NL and IQ4_XS. On GB10
  it starts at 2 tokens (8 for IQ4_*), on other NVIDIA GPUs only above the
  MMVQ limit (9 tokens on Ada and newer, `ggml_cuda_mmq_few_min_ncols`).
- Everything else up to 8 tokens runs `mul_mat_vec_q_moe`: one warp per
  (token, slot) pair, so an expert shared by several tokens is read once per
  token. That is MXFP4 and the legacy types on GB10, and every type on Thor
  and other NVIDIA GPUs.

0016 replaces the second case: the grid keeps one CUDA block per pair and
row block; the block of the first pair of an expert computes all pairs of
that expert against one read of the expert rows, and the other blocks exit.

It measured faster only for MXFP4 and Q5_0 on GB10, so those are the default;
the other cases run the upstream kernel. On Thor it was slower for every type
it was measured on (MXFP4 and Q8_0 models; fewer SMs: the leader blocks leave
too little parallelism), and on GB10 Q2_K, IQ4_NL and IQ4_XS lose too. The
default is limited to GB10, so Thor never runs it unless the switch is 1. `LLAMA_LOCALAI_MOE_GROUP_SMALL` (read once): unset = the
default above, `0` = upstream everywhere, `1` = every supported type on every
GPU (Q4_0 to Q8_0, MXFP4, Q2_K to Q6_K, IQ4_NL, IQ4_XS; not NVFP4, not the
shared-expert fusion). The model option `localai_moe_group_small` writes `1`
(`true`) or `0` (`false`); unset leaves the variable alone, so the default
stays `auto`. The model editor shows that default as Auto.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| G1 | `localai_mul_mat_vec_q_moe_group_launch` before `Multi-token MUL_MAT_ID path` in `mul_mat_vec_q_switch_ncols_dst` (`mmvq.cu`) | Launches the grouped kernel and returns, or falls through to the upstream kernel. |
| G2 | `#include "localai-mmvq-moe-group.cuh"` above `mul_mat_vec_q_switch_ncols_dst` | The header uses the type tables of `mmvq.cu` (`get_vec_dot_q_cuda`, `get_vdr_mmvq`), so it is included after them. |

Upstream invariants it relies on. Check them after a bump:

1. `mul_mat_vec_q_switch_ncols_dst` sends `ids && ncols_dst > 1` to
   `mul_mat_vec_q_moe_launch`, with the same strides (`stride_col_y` per
   token, `stride_channel_y` per slot, dst `[row, slot, token]`).
2. The MMVQ dot products `vec_dot_*_q8_1(vx, y, kbx, iqs)` and
   `get_vdr_mmvq` keep their signatures.
3. The fusion struct fields `gate`, `x_bias`, `gate_bias`, `glu_op`,
   `glu_limit` mean what they mean in `mul_mat_vec_q_moe`; with
   `shared_up`, `x_scale` or `gate_scale` set the upstream kernel runs.
4. `ggml_cuda_mmq_few_min_ncols` still leaves MXFP4 out of few-row MMQ.
5. A negative expert id skips the slot and its rows of the result are zero
   (ggml-org/llama.cpp#33618, in `mul_mat_vec_q` and `mul_mat_vec_q_moe`).
   The grouped kernel writes zeros for such an entry and does not group it
   with other entries; the entry of an id below zero never reads weights.
   If upstream adds MXFP4 there, GB10 no longer reaches 0016 and the patch
   can go.

Measured with the switch off (`0`) and on (`1`), same binary, alternated,
2 runs, `llama-batched-bench -npp 128 -ntg 64`, decode t/s (spread under 1%):

| Model, device | 2 seq | 4 seq | 8 seq |
|---|---|---|---|
| gpt-oss-20b MXFP4, GB10, off / on | 132.0 / 133.0 | 198.5 / 211.5 | 256.8 / 288.4 |
| Ornith 35B-A3B Q8_0, GB10, off / on | 99.7 / 99.5 | 149.4 / 149.3 | 211.0 / 211.4 |
| gpt-oss-20b MXFP4, Thor, off / on | 107.3 / 72.5 | 132.2 / 92.2 | 137.0 / 104.1 |
| Ornith 35B-A3B Q8_0, Thor, off / on | 97.6 / 82.8 | 134.0 / 103.7 | 183.5 / 121.2 |

GB10 recheck of the other types (2026-12-02 owner decision: GB10 decides, Thor
checks). OLMoE-1B-7B (64 experts, 8 used); Q4_K_M is the model's own file, the
other types were requantized from its Q8_0 file with `llama-quantize
--allow-requantize` (speed does not depend on the values). `llama-batched-bench
-npp 128 -ntg 64`, decode t/s, switch `0` / `1`, median of 3 alternated runs
(spread under 1.5% unless noted); change of `1` against `0`:

| Experts | 2 seq | 4 seq | 8 seq |
|---|---|---|---|
| gpt-oss-20b MXFP4 (control) | +1.8% | +6.9% | +13.2% |
| Q5_0 | -0.2% | +3.5% | +8.0% |
| Q4_0 | -1.3% | -0.5% | -0.5% |
| IQ4_NL | -1.8% | -1.0% | -1.0% |
| IQ4_XS | +1.1% | -1.0% | +0.2% (-5.2% at 6) |
| Q2_K | -3.7% | -5.4% | -7.9% |
| Q4_K_M (Q4_K and Q6_K), Q6_K, Q8_0 | within +-1% | within +-1% | within +-1% |

Q4_K, Q5_K, Q6_K and Q8_0 do not reach the kernel on GB10 (few-row MMQ takes
them from 2 tokens), so they are unchanged. Q5_0 is the one other type that
wins, so the GB10 default covers MXFP4 and Q5_0. Q4_1 and Q5_1 were not
measured and stay off. A Q5_0 MoE model was not measured on Thor; the default
does not reach Thor. `test-backend-ops -o MUL_MAT_ID` passes with the switch
`0` and `1` on GB10.

Ornith on GB10 does not change because few-row MMQ already takes its Q8_0
experts. Single-stream decode does not change (one token never reaches the
kernel). `test-backend-ops -o MUL_MAT_ID` and `-o MUL_MAT_ID_FUSION` pass
with the switch on (`1`) on Thor, GB10 and, for an earlier tree, ROCm
gfx1151. A rewrite with the tokens as compile-time columns was faster than
this kernel on Thor for gpt-oss but still slower than upstream (verify-window
proxy `llama-perplexity -ub 8`: 14.2 s upstream, 18.1 s grouped), so it was
not kept.

Drop it when the pin contains an equivalent: few-row MMQ for MXFP4, or an
expert-grouped MMVQ MoE path.

## Rules for 0020 (drop the page cache after a buffered load)

Scope: `llama_model_loader::load_all_data()` when the load is buffered (no mmap,
no direct I/O) and one of the buffers it fills belongs to an integrated GPU
(`GGML_BACKEND_DEVICE_TYPE_IGPU`: CUDA with `prop.integrated`, Vulkan iGPU,
SYCL iGPU). Linux only; other systems compile the hook to nothing. New file
`src/localai-page-cache.h`; three hooks in `llama-model-loader.cpp`.

Why: ggml-cuda reports `mmap_support = false` for an integrated GPU, so the
loader reads every tensor with `read()` into a staging buffer and copies it to
the device buffer. The kernel keeps what `read()` returned, so after the load
the page cache holds the whole model file and the device buffers hold a second
copy, in the same physical memory. The kernel gives page cache back when
memory runs short, but not always fast enough for a large `cudaMalloc` or a
second model that loads next. The patch calls `posix_fadvise(POSIX_FADV_DONTNEED)`
for each tensor right after it was copied and once for the whole file after the
last tensor (read-ahead brings back pages of tensors that were released before).
The call is a hint for clean unmapped pages: mapped pages stay (a partial
offload with mmap does not reach this code) and a failure is ignored. No
arithmetic changes, so results are identical.

Not covered: a discrete GPU keeps the cache (its weights are in separate
memory, and a reload of the model is faster from cache); Apple Metal wraps the
mapped file without a copy, so there is no second copy. When the same model
loads again, it is read from disk: that is the price of the freed memory.

`LLAMA_LOCALAI_DROP_PAGE_CACHE` (read once per process): `0` runs the upstream
loader, anything else or unset drops the cache on an integrated GPU (the
default). The model option `localai_drop_page_cache` writes `1` (`true`) or `0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| D1 | `localai-page-cache.h` in `llama-model-loader.cpp` | The include. |
| D2 | `localai_drop_cache` before `read_buf` in `load_all_data()` | The decision, once per call: not mmap, switch on, an integrated GPU among the buffers. |
| D3 | `the tensor has its own memory now` | The drop of one tensor's range after it was read (not for tensors that come from a mapping). |
| D4 | `read-ahead brought back pages` | The drop of the whole file after the last tensor. |

Upstream invariants it relies on. Check them after a bump:

- `llama_file::file_id()` and `has_direct_io()` exist and `file_id()` is the file descriptor.
- `load_all_data()` reads tensors that are not mapped with `file->read_raw*()` in the `else` branch of `from_mapping`, and a tensor has its own memory when the loop turn ends.
- The CUDA (and Vulkan) backend reports an integrated GPU as `GGML_BACKEND_DEVICE_TYPE_IGPU`.

Upstream watch: ggml-org/llama.cpp#32992 does the same for every buffered load
(`llama_file::drop_cache()`, called after each tensor and once per file). Drop
0020 when the pin contains it.

Measurements (Thor, sm_110, 128 GB shared memory; `llama-bench -ngl 99 -p 0 -n 32`,
the file evicted from the cache before each run, switch on and off alternated, 3
pairs per model, same binary):

| Model | Page cache after load, off | Page cache after load, on | Lowest free memory during load, off / on | Load time, off / on | Decode tg32 t/s, off / on |
|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M (5.0 GB) | +4.9 GB | +0.0 GB | 30.1 to 30.5 GB / 34.3 to 35.0 GB | 4.5 s / 5.0 to 5.5 s | 42.0 to 42.3 / 41.7 to 42.0 |
| gpt-oss-20b MXFP4 (12.1 GB) | +11.8 GB | +0.0 GB | 17.9 to 18.1 GB / 26.2 to 27.8 GB | 7.2 to 7.3 s / 8.4 to 8.7 s | 54.1 to 54.2 / 53.3 to 54.0 |

The patch keeps the whole model file out of the page cache: free memory after the
load is higher by the size of the file, and the peak during the load by 4 to 9 GB.
GB10 (the baseline), same method (`-n 128 -r 3`, 3 pairs per model):

| Model | Page cache after load, off | Page cache after load, on | Lowest free memory during load, off / on | Load time, off / on | Decode tg128 t/s, off / on |
|---|---|---|---|---|---|
| Qwen3-8B Q4_K_M (5.0 GB) | +4.9 GB | +0.0 GB | 34.7 GB / 39.4 to 39.6 GB | 12.0 to 12.2 s / 11.9 to 12.1 s | 51.6 to 51.8 / 51.6 to 51.9 (means 51.71 / 51.77) |
| gpt-oss-20b MXFP4 (12.1 GB) | +11.8 GB | +0.0 GB | 5.0 to 5.3 GB / 15.5 to 16.9 GB | 13.9 to 14.4 s / 14.0 to 14.7 s | 85.3 to 86.6 / 86.4 to 86.6 (means 86.04 / 86.51) |

On GB10 decode is unchanged (+0.1% and +0.5%, inside the spread) and the load is
not slower, while the lowest free memory during the load is higher by 5 GB and
10 GB. Costs: on Thor the load takes about 1 s longer per 5 to 12 GB (a
`posix_fadvise` call per tensor), and on both the cache stays cold for the next
load of the same file. The Thor decode numbers above were 0.1% to 1.7% lower with
the patch; GB10 does not show it, so it is read as noise. It is a memory saver, not
a speed patch. Default on, because GB10 shows the benefit (the whole file leaves the
page cache, so a larger model or context fits) with decode and load time unchanged.
`LLAMA_LOCALAI_DROP_PAGE_CACHE=0` or the model option `localai_drop_page_cache:false`
turns it off, for example when the same large model is loaded again and again.

## Rules for 0021 (sampling without the full candidate array)

Scope: `common/sampling.cpp`, every backend (the sampling runs on the host).
New file `common/localai-fast-sample.h`; hooks in `sampling.cpp`.

`common_sampler_sample()` fills a candidate array of `n_vocab` entries from
the logits row and runs the sampler chain on it. With a 150K to 250K
vocabulary the fill and the top-k sort over it are host time between two
decode steps, paid once per sampled row: per slot at every step, and per
row of a speculative verify. 0021 picks, per sampler at init, one of two
shortcuts:

- Argmax. The chain ends with the greedy sampler (the condition of
  `common_sampler_init`: temperature 0, or top-k 1 last), and every other
  sampler in it keeps the largest logit (top-k, top-p, min-p, top-n-sigma,
  temperature) or is a no-op in its configuration. `common_sampler_sample()`
  returns the argmax of the row. The candidates are built from the same row,
  with the same chain, only when a caller asks for them
  (`common_sampler_get_candidates()`).
- Top-k prefix. Every sampler before the first top-k with `0 < k <= 256` is a
  no-op in its configuration (penalties 1/0/0, DRY multiplier 0,
  top-n-sigma <= 0, typical-p >= 1, top-p >= 1, min-p <= 0, XTC off). The k
  largest logits are selected from the row with a heap, sorted in descending
  order and marked sorted, which is the state upstream's top-k leaves; the
  whole chain then runs on them as usual (top-k sees a sorted array of size k
  and does nothing). This covers the default server chain at any temperature
  and the samplers of the drafters (draft-simple, MTP, EAGLE-3: top-k 10).

Exactness: both shortcuts give up, and the row takes the upstream path, when
the order is not unique (a logit equal to the largest one, or to the k-th
largest one, inside or outside the selection), when the row has a NaN, and
when a backend sampler already worked on the row. A sort with ties is not the
same across algorithms, so this keeps the tokens equal to upstream's. They
are never used with a logit bias (user biases or suppressed tokens), a
reasoning budget, or mirostat; the argmax is not used while a grammar
applies, and the top-k prefix not when the grammar is applied first. With
`LLAMA_LOCALAI_FAST_SAMPLE=0` (read once per process) every call takes the
upstream path. The model option `localai_fast_sample` writes `1` (`true`) or
`0` (`false`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `#include "localai-fast-sample.h"` in `sampling.cpp` | The header. |
| F2 | `localai_fast_sample lfast` in `struct common_sampler` | The choice and the lazy-candidates state, after `rng`. |
| F3 | `.lfast   = */ localai_fast_sample_init` in `common_sampler_init()` | The choice, from the parameters, once per sampler. |
| F4 | `.lfast   = */ gsmpl->lfast` in `common_sampler_clone()`, `dst->lfast` in `common_sampler_copy()` | A clone or a copy keeps the choice. |
| F5 | `localai_fast_sample_argmax`, `localai_fast_sample_top_k` before `gsmpl->set_logits(ctx, idx)` in `common_sampler_sample()` | The shortcuts; the upstream fill runs when neither applies. |
| F6 | `build the candidates the argmax skipped` in `common_sampler_get_candidates()` | Builds the candidates of an argmax sample on demand. |

`sampling.cpp` gets 24 added lines and loses none; the header has 209.

Upstream invariants it relies on. Check them after a bump:

1. `common_sampler_init()` puts the logit bias sampler first (user biases and
   `llama_vocab_get_suppress_tokens()`), then `params.samplers` in order, then
   the greedy sampler under the condition the header copies, else `dist`.
   A new sampler type is not a no-op for the header (`default:` returns
   false), so it turns the shortcuts off until it is added.
2. The no-op conditions in `localai_fast_sample_noop()` match the early
   returns of the samplers in `src/llama-sampler.cpp`.
3. `llama_sampler_top_k_impl()` does not sort an array marked sorted and only
   sets its size to k.
4. `set_logits()` is the only filler of `cur`, and it uses the backend
   sampler's probabilities, logits or candidates when
   `llama_get_sampled_*_ith()` return them; the shortcuts check the same three.
5. `common_sampler` is initialised positionally up to `rng`; F2 is the next
   member.
6. Callers read the candidates of the last sample through
   `common_sampler_get_candidates()`, not through `cur_p` directly.

Measured with `llama-server` from one binary (`-np 8 -c 32768 -fa on`), the
switch off and on in two servers, alternated, 8 prose prompts of 192 tokens
per round, total tokens per second, medians of 3 rounds (spread in brackets):

| Model, setup | NVIDIA GB10 off / on | Thor off / on |
|---|---|---|
| Qwen3-8B Q4_K_M, temperature 0, 1 stream | 48.9 [48.7-49.0] / 50.3 [50.0-50.3], +2.7% | 42.2 / 42.2, 0.0% |
| same, 8 streams | 275.1 / 285.6, +3.8% | 246.3 / 245.8, -0.2% |
| Qwen3-8B, temperature 0.7 seed 42, 1 stream | 48.5 / 50.0, +2.9% | 42.0 / 42.3, +0.6% |
| same, 8 streams | 270.8 / 280.9, +3.7% | 246.3 [246.1-247.9] / 251.5 [251.3-251.6], +2.1% |
| Qwen3-8B + Qwen3-0.6B draft, `n_max` 8, 1 stream | 46.5 / 47.2, +1.5% | 34.3 / 34.8, +1.6% |
| Ornith-1.5-35B-A3B Q8_0, `draft-mtp`, 1 stream | 48.6 [47.0-49.7] / 50.0 [47.8-50.5], +3.0% (6 rounds; first run of 3: +0.1%) | 44.3 / 42.9, -3.2% (3 rounds) |

At 1 stream the output of every request was identical with the switch off
and on (temperature 0 and temperature 0.7 with a fixed seed; with 8 streams
the text depends on the batching in both settings).

Thor MTP: one run of 3 alternated pairs was lower with the switch on in all 3
(44.3/43.0, 42.2/40.6, 44.4/42.9 tok/s off/on). On GB10, the baseline, a rerun
of 6 alternated rounds was faster with the switch on in 6 of 6 pairs (+1.5% to
+3.6%), with 48 of 48 outputs identical. Thor blocks the default only on a
repeatable loss of more than about 3%; the Thor rerun has not run yet. If it
confirms the loss, keep the drafters' samplers (`common/speculative.cpp`:
top-k alone, or top-k then temperature) on the upstream path in
`localai_fast_sample_init()`. `LLAMA_LOCALAI_FAST_SAMPLE=0` turns the patch off.

## Rules for 0022 (graph arenas per ubatch shape, backport of #31156)

Scope: `src/llama-context.cpp` and `.h`, `src/llama-graph.h`,
`ggml/src/ggml-backend.cpp`, `ggml/src/ggml-alloc.c` and their headers. The
pull request is at head `cd9748c6906b3758e016647ccaeb0d98737e4004`; the patch
is its source part, regenerated on the pin and the patches before it, without
the `tests/test-alloc.cpp` cases.

Upstream keeps two built graphs (`gf_res_prev[n_outputs > 0]`). When the
shape of the ubatch changes, as it does at every step of speculative decoding
(the number of drafted tokens changes) and whenever a stream starts or ends,
the graph is rebuilt, split again and its CUDA graph captured again. The pull
request keeps an LRU of graph arenas, one per topology, up to
`clamp(8 * n_seq_max, 16, 64)`. A ubatch of `n_ubatch` tokens runs on the main
scheduler as before; a smaller one gets a scheduler of its own, created on
first use, that allocates its graph in the compute buffers of the main
scheduler (`ggml_backend_sched_share_buffers()`); `ggml_backend_sched_acquire()`
tells whether another scheduler allocated in those buffers since, in which
case the graph is allocated again (the graph itself is kept).

LocalAI changes, in `llama-context.cpp`:

| Hook | Anchor (grep) | What it does |
|---|---|---|
| A1 | `localai_graph_arenas_mode()` before the `llama_context` constructor | `LLAMA_LOCALAI_GRAPH_ARENAS`, read once per process: `0` off, `1` (unset) the default, `2` the pull request as it is. |
| A2 | `LLAMA_LOCALAI_GRAPH_ARENAS=0 keeps two graphs` in the constructor | Off: two arenas, both on the main scheduler. |
| A3 | `a prompt ubatch (not every token is an output)` in `process_ubatch()` | Mode `1`: a ubatch where not every token is an output (a prompt) runs on the main scheduler. |

Why A3: a prompt ubatch rarely repeats its shape, so the scheduler the pull
request creates for it is set up and not used again. In
`llama-batched-bench` (128-token prompts) that made prompt processing 3.4%
slower at 1 and 2 sequences, about 4 ms per prompt. Decode and speculative
verify ubatches output every token, so they keep their arenas. A prompt still
takes an arena slot for its graph (the LRU evicts it first, as it is not used
again).

Off (`0`) is not byte-for-byte upstream: the two graphs are picked by topology
(LRU) instead of by `n_outputs > 0`, both on the main scheduler. The graphs
and the results are the same; only which of the two is rebuilt can differ.

Upstream invariants it relies on. Check them after a bump:

1. `process_ubatch()` builds, allocates and computes one ubatch, and
   `n_outputs` holds the number of output rows of that ubatch when it runs
   (set in `decode()` before the call).
2. Every user of the built graph's scheduler outside `process_ubatch()` goes
   through `llm_graph_result::get_sched()` (the pull request changes the
   `sched.get()` calls in `decode()`, `encode()` and `extract_layer_inputs()`;
   `output_embd_spans()`, which the pin added for pooled outputs, takes the
   scheduler from the graph result for the same reason).
   A new `ggml_backend_sched_get_tensor_backend(sched.get(), ...)` on an
   output tensor after a bump must change too.
3. `sched_reserve()` and `memory_update()` reset the graph results; the patch
   also drops the arena schedulers there, because they share the buffers of
   the main scheduler that is replaced.
4. Other patches on the same files: 0018 and 0019 (`llama-context.cpp`,
   `ggml-backend.cpp`) apply before 0022, 0082 (`llama-context.cpp`) after it.
   Regenerate 0022 on top of 0018 and 0019, and check that 0082 still applies
   without fuzz.

Measured on NVIDIA GB10 with `llama-server -np 8 -c 32768 -fa on`, Qwen3-8B
Q4_K_M, 8 prose prompts of 192 tokens per round, alternated rounds, total
tokens per second, medians (spread), switch off (`0`) / on (`1`), fast sampling
(0021) on in both:

| Setup | Off / on | Faster rounds | Outputs at 1 stream |
|---|---|---|---|
| Qwen3-0.6B draft, fixed `n_max` 8, 1 stream | 45.1 [42.7-50.0] / 47.5 [44.7-52.1], +5.3% | 4 of 4 | 32 of 32 identical |
| same, 4 streams | 103.3 / 104.4, +1.1% | 3 of 4 | |
| Qwen3-0.6B draft, adaptive length (0017), 1 stream | 56.4 [55.9-57.5] / 60.9 [60.0-61.2], +8.0% | 3 of 3 | changes run to run in both settings |
| same, 4 streams | 125.7 / 131.2, +4.4% | 1 of 3, noisy | |
| Ornith-1.5-35B-A3B Q8_0, `draft-mtp`, 1 stream | 48.4 / 49.2, +1.5% | 3 of 3 | 24 of 24 identical |
| no draft, 1 stream | 49.1 / 50.1, +2.1% | 2 of 2 | 16 of 16 identical |
| no draft, 8 streams | 281.6 / 287.6, +2.1% | 2 of 2 | |

An earlier GB10 run with the pull request as it is (mode `2`) and 6 rounds:
fixed draft +5.0% (1 stream, 6 of 6 rounds, 48 of 48 identical) and +8.4%
(4 streams), adaptive draft +6.7% and +6.8%, MTP +0.6%. On Thor the same
build measured +1.2% with the fixed draft, -1.9% with MTP and +0.4% / -0.3%
without a draft (3 rounds).

`llama-batched-bench`, 128-token prompts, 128 generated tokens, medians of 3,
on / off:

| Sequences | 1 | 2 | 4 | 8 |
|---|---|---|---|---|
| Decode, mode `1` / `0` | 0.0% | +0.1% | +0.8% | +0.5% |
| Prompt, mode `1` / `0` | +1.7% | +0.3% | 0.0% | -0.8% |
| Prompt, mode `2` / `0` (the pull request) | -3.4% | -3.4% | -0.5% | -1.3% |
| Prompt, mode `1` / `2` | +1.9% | +1.9% | -0.1% | +0.3% |

## Rules for 0023 (MMVQ row bounds, from #33019)

Scope: `ggml/src/ggml-cuda/mmvq.cu`, so CUDA and HIP. The patch is only the bug
fix of the pull request (head `73728b85d22f5627ddd465d333460f4cefd8aed4`):
`mul_mat_vec_q` gets `nrows_x`, as `mul_mat_vec_q_moe` already does, and uses it
to guard the bias read and the result write.

The bug: a block of the single-token kernel can compute several rows. When the
row count is not a multiple of the rows per block, the last block has rows past
the end. They were guarded by `stride_col_dst`, which for `MUL_MAT_ID` with one
token is the size of all experts' outputs of that token. The extra rows went
into the next expert's output, or past the end of the buffer.

It needs all of these:

- `MUL_MAT_ID` with a quantized weight type and one token (a MoE model that
  decodes one sequence, or a one-token ubatch);
- several rows per block: short rows (`small_k`; with four warps, a row shorter
  than 1024 elements for Q8_0, 2048 for Q4_0, Q4_K, Q5_K and Q6_K, 4096 for
  Q2_K, Q3_K and IQ4_XS), or a GPU and type with several rows at any length (Jetson
  Orin; two rows for some low-bit types);
- an expert row count that is not a multiple of the rows per block (2 or 4).

The hidden and expert sizes of the published MoE configurations checked here
(Qwen3 and Qwen3.5 MoE, Mixtral, gpt-oss, OLMoE, Granite MoE, LFM2 MoE,
GLM-4.5-Air, DeepSeek-V3, Hunyuan A13B, Gemma 4 MoE) are all multiples of 32,
so none of them reaches it. A model with other sizes would.

Without the patch the `MUL_MAT_FUSION` cases of the pull request with
`use_id=1`, `n=29` and `k=1792` fail on NVIDIA Thor (wrong values and NaN, 4 to
6 cases per run, 3 runs). LocalAI does not carry the test cases, so add them by
hand to check a re-port.

There is no switch: it is a bug fix.

Upstream invariants it relies on: `mul_mat_vec_q_switch_ncols_dst()` has
`nrows_x`, the number of output rows of one expert (or of the matrix), and the
kernel's `dst` row 0 of a block is `rows_per_cuda_block * blockIdx.x`. Check
that `localai-mmvq-moe-group.cuh` (0016) keeps its own `nrows_x` guard.

## Rules for 0024 and 0025 (short-row MMVQ, from #33019)

Scope: the quantized mat-vec kernel for one column with several rows per block
(`small_k`), CUDA and HIP (RDNA does not take that path). Both patches need 0023
and do not change results. Source: ggml-org/llama.cpp#33019,
0024 from head `73728b85d22f5627ddd465d333460f4cefd8aed4`, 0025 from the first
revision `8d9e8f29990360ac1ee43e7863ce9df4bf7a519c`.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| G1 | `localai_split_gate` in `common.cuh` | The switch value in the fusion arguments of the kernel. |
| G2 | `split gate loop below (0024)` in `mmvq.cu` | The first loop skips the gate weights when the switch is on and `small_k`. |
| G3 | `the gate weights of all rows in their own loop (0024)` | The second loop. It must stay before `localai_pdl_stage_trigger()` (0014), which says that all inputs are read. |
| G4 | `localai_split_gate_enabled(device)` in `ggml_cuda_mul_mat_vec_q()` | Sets G1. |
| L1 | `localai_small_k_inclusive(device)` in `should_use_small_k` | Takes `small_k` also when the row fills exactly one loop iteration. |

Default: unset runs both on Jetson Thor only, `0` runs the upstream code and `1`
the patch, on any GPU. Thor is the test of both headers: compute capability 11.0
and a device of type IGPU (it shares the memory of the CPU), so a discrete card
of compute capability 11.0 does not match. The `integrated` field of
`ggml_cuda_info()` is forced to false at the pin, so the test uses `type`. GB10
(12.1) does not match. Check both after a bump.

Upstream invariants: the first loop of `mul_mat_vec_q` and the second one must
walk the same rows and blocks and add to `tmp_gate` in the same order, and
`should_use_small_k` compares `blocks_per_row_x` with
`nwarps * blocks_per_iter_1warp`. Check both after a bump.

Measured by LocalAI: `llama-bench -ngl 99 -fa 1 -p 0 -n 128 -r 3`, 4 alternated
rounds, medians, tg128 tokens per second, change against both switches off. The
spread of a cell is at most about 1.5%.

NVIDIA GB10 (`<` is upstream; measured against the series without the patches,
with the cutoff change as a temporary build switch):

| Model | split | cutoff `<=` | both |
|---|---|---|---|
| Qwen2.5-3B Q3_K_M | +0.1% | +0.6% | +0.7% |
| Qwen2.5-3B IQ4_XS | +0.6% | -0.1% | +0.5% |
| Qwen2.5-1.5B Q4_K_M | -0.1% | -0.7% | -0.2% |
| Qwen2.5-3B Q4_K_M | -0.0% | -1.1% | -1.3% |
| OLMoE-1B-7B Q4_K_M | -0.1% | -3.0% | -2.7% |
| Llama-3.1-8B Q3_K_M | +0.2% | +0.6% | +0.4% |
| Qwen3-8B Q4_K_M | -0.2% | -0.2% | -0.2% |

NVIDIA Thor, the patches as carried. The first three columns come from one build
(change against both off), the last from the build with this default (no
variable set against both set to `0`):

| Model | split (0024) | cutoff (0025) | both | default |
|---|---|---|---|---|
| Qwen2.5-3B Q3_K_M | +3.6% | +5.5% | +10.0% | +10.2% |
| Qwen2.5-3B IQ4_XS | not run | not run | not run | +9.7% |
| Qwen2.5-1.5B Q4_K_M | +2.8% | +0.2% | +2.8% | +3.0% |
| Qwen2.5-3B Q4_K_M | -0.0% | +17.9% | +21.6% | +22.2% |
| OLMoE-1B-7B Q4_K_M | -0.5% | +6.9% | +18.0% | +18.5% |
| Llama-3.1-8B Q3_K_M (long rows) | -0.0% | -0.8% | -0.3% | -0.4% |
| Qwen3-8B Q4_K_M (long rows) | not run | not run | not run | +0.1% |

With 4 sequences the decode runs on other kernels and does not change (within
0.6% with the default). Prompt processing with `llama-bench -p 512,2048` does
not change either (within 0.4% on the seven models).

Few columns, the other use of this kernel (five short-row models, both at `1`
against both at `0`): 2 and 3 streams change by -0.2% to +1.4% and a 3-token
window by -0.1% to +1.8%. A 2-token window is too noisy on Thor to resolve a
small difference (spread up to 18%; -3.6% to +6.0%).

Exactness: on Thor `test-backend-ops` passes `MUL_MAT_FUSION` (1614),
`MUL_MAT_ID` (1097) and `MUL_MAT` (2815) with no variable set and with both at
`1`, and greedy and seeded (temperature 0.8) output is byte-identical with the
switches at `0`, unset and at `1` on the seven models.

Numbers of the pull request, not measured by LocalAI (RTX 3060, CUDA 13.5,
tg128): split +20.8% (Qwen2.5-3B Q3_K_M), +13.4% (IQ4_XS), +11.1% (Qwen2.5-1.5B
Q4_K_M), no change for longer rows. With the `<=` cutoff and the split together
it reports up to +5.9% more rows gaining (Qwen2.5-3B Q4_K_M, OLMoE, Llama 3.2
1B); a reviewer measured 1.4% to 1.8% slower decode for Llama-3.1-8B with it on
an RTX 5090 and a slowdown of the cutoff alone on all six models tried on GB10.

Why Thor only: GB10 gains nothing from the split and loses 1% to 3% with the
cutoff. Discrete cards stay on the upstream code because LocalAI has not
measured one.

## Rules for 0040 (HIP Q6_K on MMQ on RDNA3.5)

Scope: the HIP build of `ggml-cuda`, RDNA3.5 GPUs (gfx115x, for example
Radeon 8060S). New file `ggml/src/ggml-cuda/localai-rdna35-q6k.cuh` (the
switch), one include and one branch in `mmq.cu`.

Upstream `ggml_cuda_should_use_mmq` sends a Q6_K weight with more than 256
columns (`ne11`, the tokens of the micro-batch) to dequantize-to-F16 plus a
hipBLAS GEMM on RDNA3.5. Up to 512 columns, MMQ (int8 WMMA) is faster on
that GPU. That covers the default micro-batch of 512: the Q6_K tensors of a
Q4_K_M model (half of `ffn_down` and `attn_v`) and every weight of a Q6_K
model. From 1024 columns hipBLAS is faster again, so the patch stops at 512.

`LLAMA_LOCALAI_RDNA35_Q6K_MMQ=0` (read once per process) restores the
upstream choice. It is on by default: it passes `test-backend-ops -o MUL_MAT`
(the stock cases, and the model's own Q6_K shapes with 512 columns through
`--test-file`) and is faster on every model it touches at micro-batch 512,
with no change elsewhere.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| Q1 | `localai-rdna35-q6k.cuh` in `mmq.cu` | Include of the switch. |
| Q2 | `LocalAI: patch 0040` in `mmq.cu` | In the RDNA3/RDNA4_M branch of `ggml_cuda_should_use_mmq`, `case GGML_TYPE_Q6_K`: on RDNA3.5 with the switch on, return `ne11 <= 512`. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_should_use_mmq(type, cc, ne11, n_experts)` has an
   `amd_wmma_available(cc)` branch with a per-type `switch` that returns
   `ne11 <= 256` for Q6_K on RDNA3.5.
2. `GGML_CUDA_CC_IS_RDNA3_5(cc)` exists in `common.cuh`.

Measured on Radeon 8060S (gfx1151, ROCm 7.2.4), pin `75bfc7de2e`, the same
binary with the switch off and on, alternated, 4 to 6 pairs, warm, medians
of the paired ratio (llama-bench, `-ngl 99`):

| Model | Run | off (t/s) | on (t/s) | on/off |
|---|---|---|---|---|
| Qwen3-8B Q6_K | pp512 | 889 | 962 | +8.3% |
| Qwen3-8B Q6_K | pp1024, `-ub 1024` (all columns) | 1067 | 969 | -9.2% (why the patch stops at 512) |
| Qwen3-8B Q4_K_M | pp512 / pp2048 | 1292 / 1253 | 1322 / 1282 | +2.5% / +2.3% |
| Llama-3.1-8B Q4_K_M | pp512 / pp2048 | 1310 / 1265 | 1338 / 1297 | +2.3% / +2.5% |
| Qwen3-8B Q4_K_M | pp2048, `-ub 2048` (all columns) | 1273 | 1249 | -1.9% (why the patch stops at 512) |
| all | tg128, pp256 `-ub 256` | | | 0% |

Drop it when the pin changes the RDNA3.5 Q6_K case of
`ggml_cuda_should_use_mmq` (no open upstream pull request does this at the
pin), after a new A/B at micro-batch 512 and 1024.

## Rules for 0041 (HIP flash attention without GQA on RDNA3.5)

Scope: the HIP build of `ggml-cuda`, RDNA3.5 GPUs. New file
`ggml/src/ggml-cuda/localai-rdna35-fa.cuh` (the switch), an include and and a branch in `fattn.cu`.

Upstream uses the WMMA flash attention kernel on RDNA when the GQA
optimization applies (two or more query heads per K/V head) and, since
ggml-org/llama.cpp#32930, for unmasked attention without GQA. A masked prompt
of a model with one query head per K/V head (OLMoE and other MHA models) still
runs on the generic tile kernel, which on gfx1151 took about twice as long as
the Vulkan backend for the same op. The patch selects the WMMA kernel on
RDNA3.5 for prompts of more than 8 tokens when: no GQA, a mask, no ALiBi, head
size 64 or 128 for K and V, F16 K and V, KV length a multiple of
`FATTN_KQ_STRIDE`. Decode and GQA models keep the upstream kernels. Upstream
now compiles the `ncols2 == 1` variants for every AMD target, so the patch no
longer changes the device code (the measurements below were taken before
that, on the earlier pin).

`LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA=0` (read once per process) restores the
upstream kernel choice. It is on
by default: it passes all 4466 `test-backend-ops -o FLASH_ATTN_EXT` cases
with the switch on, and was faster on both MHA models measured, with no
change on GQA models or decode.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `localai-rdna35-fa.cuh` in `fattn.cu` | Include of the switch. |
| F2 | `LocalAI: patch 0041` in `fattn.cu` | In `ggml_cuda_get_best_fattn_kernel`, just above the "AMD WMMA is faster than the tile kernel" branch: return `BEST_FATTN_KERNEL_MMA_F16` under the conditions above. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_get_best_fattn_kernel` computes `gqa_ratio`, `max_bias`,
   `n_kv` and `cc` before the AMD WMMA branch, and that branch is still gated
   on `gqa_opt_applies` or `!mask`. If upstream opens WMMA to masked attention
   with `gqa_ratio == 1`, drop the patch.
2. `ggml_cuda_flash_attn_ext_mma_f16_switch_ncols2` picks `ncols2 = 1` when
   the GQA optimization does not apply, and `switch_ncols1` reaches the
   `ncols1 = 16/32/64` instances for prompts, and `flash_attn_ext_f16` compiles
   those with `ncols2 == 1` for AMD when `ncols1 * ncols2 >= 16` and
   DKQ <= 256.
3. `RDNA3_5` is defined in `vendors/hip.h` for gfx1150 to gfx1153.

Measured on Radeon 8060S, same binary switch off and on, alternated, 4 to 5
pairs, warm, medians of the paired ratio:

| Model | Run | off (t/s) | on (t/s) | on/off |
|---|---|---|---|---|
| OLMoE-1B-7B Q8_0 (MHA) | pp512 / pp2048 | 4383 / 3980 | 4422 / 4194 | +1.9% / +6.2% |
| OLMoE-1B-7B Q8_0 | tg64 at depth 2048 | 114.3 | 114.3 | 0% |
| Qwen3-8B Q4_K_M (GQA) | pp512, tg64 | | | 0% (not selected) |
| OLMoE-1B-7B Q8_0 | `llama-batched-bench` 512+128, 1 / 8 sequences, prompt | 4371 / 4212 | 4349 / 4322 | -0.2% / +2.8% (6 pairs, spread about 5%) |

Drop it when the pin runs MHA prompt attention on the WMMA kernel for
RDNA3.5 (ggml-org/llama.cpp#32930 covers only unmasked attention; check every
change to the AMD WMMA branch of `ggml_cuda_get_best_fattn_kernel`).

### 0040 and 0041 together

Same binary, both switches off against the defaults (both on), 4 pairs:

| Model | pp512 | pp2048 | tg128 |
|---|---|---|---|
| Qwen3-8B Q6_K | +8.7% (894 -> 971) | +10.1% (873 -> 961) | 0% |
| Qwen3-8B Q4_K_M | +3.6% (1256 -> 1307) | +2.1% (1252 -> 1278) | 0% |
| Llama-3.1-8B Q4_K_M | +3.4% (1273 -> 1327) | +2.6% (1261 -> 1293) | 0% |
| OLMoE-1B-7B Q8_0 | +4.0% (4309 -> 4481) | +4.0% (3997 -> 4158) | 0% |
| OLMoE-1B-7B Q4_K_M | +2.9% (4272 -> 4375) | +5.5% (3891 -> 4099) | 0% |

`test-backend-ops` with the defaults: MUL_MAT 2815/2815, MUL_MAT_ID
1097/1097, FLASH_ATTN_EXT 4466/4466, GET_ROWS 239/239.

AMD ideas measured on the same GPU and not carried (do not add them back
without new numbers):

- 4-byte loads from 2-byte aligned Q8_0/Q6_K/Q4_0 blocks in `get_int_b2`
  (the decode idea behind repacked "Q8_0 planes"): OLMoE Q8_0 and Qwen3-8B
  decode and prompt unchanged (within 0.3%). Decode is not bound by load
  instructions here.
- rocBLAS through hipBLASLt (`ROCBLAS_USE_HIPBLASLT=1`): +1.0% to +1.3%
  prompt on Qwen3-8B Q4_K_M before 0040. With 0040 the Q6_K GEMMs no longer
  reach hipBLAS at micro-batch 512, so the remaining hipBLAS calls (the F32
  MoE router, small) do not pay for a patch. Users can still set the
  variable.
- The ggml-cuda kernels built for gfx1151 with ROCm 7.2.4 were checked for
  the LDS wait the compiler can drop before a barrier
  (llvm/llvm-project#220357, not in the ROCm 7.2.4 compiler): no barrier is
  reachable with an LDS store in flight (0 of 19901 barriers, with 0040 and
  0041). Re-check after a ROCm or pin bump.

## Rules for 0070 (Metal MUL_MAT_ID with few tokens)

Scope: the Metal backend only. New files
`ggml/src/ggml-metal/kernels/localai_moe_fewrow.metal` (the kernel) and
`ggml/src/ggml-metal/ggml-metal-localai-moe.cpp` (the dispatch), one line each
in `ggml/src/ggml-metal/CMakeLists.txt` and `ggml-metal-device.m` to build and
load them, a branch in `ggml-metal-ops.cpp`, and test cases in
`tests/test-backend-ops.cpp`.

Below 32 tokens, upstream runs `kernel_mul_mv_id`: one mat-vec per (token,
slot) pair. Tokens routed to the same expert each read and dequantize that
expert's weights. `kernel_localai_mul_mv_id_fewrow` keeps the same grid; the
threadgroup of the first pair of an expert computes every pair routed to that
expert (the 32 threads of a simdgroup split K, load the activation chunk of up
to 4 pairs once and use it for 4 weight rows), and the other pairs exit.

It is used only where it measured faster than upstream on an Apple M4: Q8_0
experts, 8 to 31 tokens, F32 activations, at most 256 (token, slot) pairs.
For Q4_0, Q4_K, Q6_K and MXFP4 experts, and below 8 tokens, the kernel was
slower (the generic dequantization costs more than the weight reads it saves),
so those cases run the upstream kernels. Measurements are below.

`LLAMA_LOCALAI_METAL_MOE_FEWROW=0` (read once per process) turns it off; the
op then runs exactly the upstream code. It is on by default: it passes `test-backend-ops -o MUL_MAT_ID` and was
faster in every model run where it applies, with no regression where it does
not.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| M1 | `ggml_metal_localai_moe_fewrow_encode` in `ggml-metal-ops.cpp` | In `ggml_metal_op_mul_mat_id_impl` (a static function; `ggml_metal_op_mul_mat_id` is only a wrapper since llama.cpp 75bfc7de2e), an `else if` between the `use_mm` branch and the upstream mat-vec branch: when the helper encodes the op, the upstream branch is skipped. Plus the prototype above `_impl`. Check on every bump that the hook is in the function that builds `get_pipeline_mul_mv_id`: other `else` branches with similar context exist (the flash attention scratch-size helper), and a patch applied with fuzz can land in the wrong one. |
| M2 | `localai_moe_fewrow` in `ggml-metal-device.m` | One `X(...)` entry in `GGML_METAL_LIBS`, so the kernel file is compiled and its functions are indexed. |
| M3 | `ggml-metal-localai-moe.cpp`, `localai_moe_fewrow.metal` in `ggml-metal/CMakeLists.txt` | The host file in `ggml_add_backend_library` and the kernel in `METALLIB_KERNEL_SOURCES`. |
| M4 | `LocalAI: patches/0070` in `tests/test-backend-ops.cpp`, from `patches/tests/0070-metal-moe-fewrow-tests.diff` (not applied by `prepare.sh`) | Eval cases (Q8_0 on 4 experts, so tokens share experts, 8 to 31 tokens, broadcast and skipped slots) and perf cases (Q8_0 and Q4_K, 64 experts top-8 and 8 experts top-2, 1 to 31 tokens). |

Upstream invariants it relies on. Check them after a bump:

1. The function that dispatches `MUL_MAT_ID` (`ggml_metal_op_mul_mat_id_impl` at the pin; `ggml_metal_op_mul_mat_id` before the wrapper split) ends with `if (use_mm) {...} else {mat-vec}`
   and the mat-vec branch is `kernel_mul_mv_id` with one threadgroup per
   (row block, pair). M1 sits between the two branches.
2. `ggml_metal_kargs_mul_mv_id` has `nei0`, `nei1`, `nbi1`, `ne00`, `ne01`,
   `nb01`, `nb02`, `ne11`, `nb11`, `nb12`, `ne0`, `ne1`; the kernel reads
   them by name.
3. The ids are int32, `-1` marks a skipped slot, and its output row is zero.
4. `kernels/dequantize.h` has `dequantize_q8_0(block, il, float4x4)` with
   16 weights per `il`.
5. The per-kind library table (`GGML_METAL_LIBS`) and the embed loop in
   `CMakeLists.txt` load every file of `METALLIB_KERNEL_SOURCES`.

Measured on an Apple M4 (10-core GPU, 16 GB), pin `779b413a67`, the same
binary with the switch off and on, alternated, 3 runs each, medians (spread
under 3% unless noted):

| Run | off | on | on/off |
|---|---|---|---|
| op, Q8_0, 64 experts top-8, m 1024, k 2048: 8 / 16 / 31 tokens (us) | 1046 / 1985 / 3662 | 941 / 1411 / 2124 | 1.11 / 1.41 / 1.72 |
| op, Q8_0, 8 experts top-2, m 4096, k 4096: 8 / 16 / 31 tokens (us) | 1409 / 2715 / 4998 | 1437 / 2201 / 4410 | 0.98 / 1.23 / 1.13 |
| OLMoE-1B-7B Q8_0, `llama-batched-bench` decode, 8 / 16 sequences (t/s) | 133.8 / 142.5 | 201.6 / 245.8 | 1.51 / 1.73 |
| OLMoE-1B-7B Q8_0, `llama-perplexity -c 512 --chunks 3`, `-ub 8` / `-ub 16` (s, wall) | 11.21 / 10.55 | 7.37 / 6.13 | 1.52 / 1.72 |
| same, 1 and 4 sequences, `-ub 4`, pp512, tg128; OLMoE Q4_K_M | | | 1.00 |

Perplexity is unchanged (4.7501 and 4.7503 at `-ub 8`). `llama-perplexity`
with a small `-ub` stands in for a speculative verify window: each batch is
8 or 16 consecutive tokens of real text. The batched-bench sequences decode
random tokens, so their experts overlap less than in real use.

Drop it when the pin contains an equivalent: watch ggml-org/llama.cpp#30047
(few-row MMA kernels for MUL_MAT_ID) or any upstream change that shares
expert weight reads below 32 tokens. `upstream-watch.sh` probes for
`mul_mv_mma_id`.

## Rules for 0071 (Metal decode flash attention with GQA)

Scope: the Metal backend only. New files
`ggml/src/ggml-metal/kernels/localai_fa_gqa.metal` (the kernel) and
`ggml/src/ggml-metal/ggml-metal-localai-fa.cpp` (the choice of pipeline,
grid and threadgroup memory), one line each in
`ggml/src/ggml-metal/CMakeLists.txt` and `ggml-metal-device.m`, a few lines
in the vec branch of `ggml_metal_op_flash_attn_ext` in `ggml-metal-ops.cpp`,
and test cases in `tests/test-backend-ops.cpp`.

`kernel_flash_attn_ext_vec` runs one threadgroup per query head: with GQA,
each head of a group reads the K/V of the group again, and so does each
block of query rows. `kernel_localai_fa_gqa` gives a threadgroup R (query row,
head) pairs of one KV head, and each simdgroup dequantizes every K/V element
once for the R pairs. The softmax, the split of the KV over the workgroups
and the output layout are those of the vec kernel, so the upstream
`kernel_flash_attn_ext_vec_reduce` still combines the workgroups.

It is used only where it measured faster than upstream on an Apple M4,
single-token decode (one query row) over a KV of 4096 cells or more, with
no ALiBi, sparse mask or `kv_rows` list:

| K/V | head size | query heads per KV head | R |
|---|---|---|---|
| Q8_0 | 64 | 4 or more | 4 |
| Q8_0 | 128 | 8 or more | 2 |
| F16 | 64 | 8 or more | 2 |

Elsewhere it was slower, the speculative verify windows (2 to 8 query rows)
and short contexts (too few threadgroups) included: with F16 K/V the GQA re-reads of upstream already come from the
cache, and with several rows the vec kernel is limited by compute, which
sharing the reads does not change. Those cases run the upstream kernel.
Measurements are below.

`LLAMA_LOCALAI_METAL_FA_GQA=0` (read once per process) turns it off; the op
then runs exactly the upstream code. It is on by default: it passes `test-backend-ops -o FLASH_ATTN_EXT` and was
faster where it applies; elsewhere the upstream kernel runs.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| F1 | `ggml_metal_localai_fa_gqa(lib, op,` in `ggml-metal-ops.cpp` | After the upstream vec pipeline is chosen: `localai_tg0`, `localai_tg1` and `localai_smem` start as the upstream grid and threadgroup memory, and the helper replaces them and the pipeline when the GQA kernel applies. Plus the prototype above `ggml_metal_op_flash_attn_ext_use_vec`. |
| F2 | `localai_smem`, `localai_tg0` in `ggml-metal-ops.cpp` | The upstream `smem` line and the two `dispatch_threadgroups` lines of the vec branch read these variables. |
| F3 | `localai_fa_gqa` in `ggml-metal-device.m` | One `X(...)` entry in `GGML_METAL_LIBS`. |
| F4 | `ggml-metal-localai-fa.cpp`, `localai_fa_gqa.metal` in `ggml-metal/CMakeLists.txt` | The host file and the kernel source. |
| F5 | `LocalAI: patches/0071` in `tests/test-backend-ops.cpp`, from `patches/tests/0071-metal-fa-gqa-rows-tests.diff` (not applied by `prepare.sh`) | Eval cases (GQA 4 and 8, head sizes 64 and 128, KV 4100, 1 to 4 rows, F16 and Q8_0, no mask, sinks, softcap, a partial last KV block) and perf cases (KV 4k to 32k, 1 to 8 rows). |

Upstream invariants it relies on. Check them after a bump:

1. The vec path writes, for `nwg > 1`, the partial results to `tmp` with the
   layout `[row][DV/4][nwg]` float4 followed by `[row][nwg][S, M]`, and
   `kernel_flash_attn_ext_vec_reduce` reads that layout. The GQA kernel
   writes the same layout.
2. The pad kernel (`has_kvpad`) writes K, V and the mask of the last partial
   block of 32 to the `pad` buffer in the order K, V, mask, as the vec kernel
   reads them.
3. `ggml_metal_kargs_flash_attn_ext_vec` keeps its field names; K/V head
   `h / (ne02/ne_12_2)` serves query head `h`.
4. `nsg` and `nwg` are chosen before the pipeline, and the vec branch calls
   `dispatch_threadgroups` with `(rows, heads, ne03*nwg)`.

Measured on an Apple M4 (10-core GPU, 16 GB), pin `779b413a67`, the same
binary with the switch off and on, alternated, 3 runs each, medians (spread
under 3%):

| Run (one query row, 8 KV heads) | off (us) | on (us) | on/off |
|---|---|---|---|
| op, Q8_0, head 64, GQA 4, KV 4096 / 32768 | 79.1 / 540.9 | 66.9 / 431.2 | 1.18 / 1.25 |
| op, Q8_0, head 64, GQA 8, KV 4096 / 32768 | 162.5 / 1074.0 | 124.3 / 771.1 | 1.31 / 1.39 |
| op, Q8_0, head 128, GQA 8, KV 4096 / 32768 | 280.8 / 1884.4 | 250.1 / 1590.6 | 1.12 / 1.18 |
| op, F16, head 64, GQA 8, KV 4096 / 32768 | 107.2 / 812.5 | 102.6 / 687.9 | 1.04 / 1.18 |
| op, all other measured cases (F16 head 128, GQA 4 F16, 4 rows) | | | 0.97 to 1.02 |

| Model, Q8_0 KV, `llama-bench` | off (t/s) | on (t/s) | on/off |
|---|---|---|---|
| Llama-3.2-1B Q4_K_M (head 64, GQA 4), tg64 at depth 8192 / 32768 | 85.2 / 55.5 | 87.5 / 60.9 | 1.03 / 1.10 |
| Qwen2.5-3B Q4_K_M (head 128, GQA 8), tg64 at depth 8192 / 32768 | 37.7 / 25.6 | 37.9 / 26.7 | 1.00 / 1.04 |

The first runs, without the KV gate, gave 0.98 for tg128 of Llama-3.2-1B
at depth 0; the gate (4096 cells or more) keeps short contexts on the
upstream kernel. With F16 KV both models run the upstream path, at 1.00.

Drop it when the pin contains an equivalent: watch ggml-org/llama.cpp#30728
(Metal GQA vec decode) or any upstream vec kernel that reads K/V once per
GQA group. `upstream-watch.sh` probes for `FA_VEC_GQA` or a `_gqa` vec
pipeline.

## Rules for 0085 (prompt-sized warmup)

The cost is paid once per load instead of by the first request. On a DGX Spark
(GB10) the load takes about 0.4 s longer, both for a 35B model (about 40 s to
load, so 1%) and for a 0.8B model (about 2.4 s, so 17%). Smaller extra times
were measured on some models (0.03 s on a 0.6B embedding model, 0.06 s on a
1.2B model). The cost does not grow with the batch between 33 and 512 tokens.

`warmup:false` removes the cost and brings the first-request penalty back.

## Rules for 0090 (patch report)

LocalAI sets as little as it can and lets the patches pick their defaults per
GPU. 0090 makes that visible without a GPU table in LocalAI: the answer for each
CUDA or HIP switch comes from the patch's own code.

| Switch | How 0090 answers |
|---|---|
| 0010 `localai_mmq_stream_k_order`, 0012 `localai_fa_ncols2` | `localai_mmq_stream_k_order_enabled(cc)` and `localai_fa_ncols2_enabled(cc)` on an NVIDIA GPU, the test of their hooks in `mmq.cuh` and `fattn.cu`; on Automatic they are on for GB10 and off elsewhere |
| 0014 `localai_pdl_stage` | `localai_pdl_stage_mode()`; runs where ggml uses PDL: NVIDIA, Hopper or newer, `GGML_CUDA_USE_PDL` in the build and a Hopper or newer kernel compiled (`ggml_cuda_highest_compiled_arch`) |
| 0015 `localai_mmq_few_start` | `localai_mmq_few_start_enabled()`, then `localai_mmq_few_start_min_ncols()` asked with the upstream starts 2 and 9 for Q4_K, Q8_0, Q4_0 and Q6_K: on when it changes one of them for this GPU |
| 0016 `localai_moe_group_small` | `localai_moe_group_small_types()`, a small accessor at the end of `mmvq.cu` that asks `localai_moe_group_small_enabled()` for every supported type; on Automatic the types go to `detail` |
| 0024 `localai_split_gate`, 0025 `localai_small_k_inclusive` | their enable functions with the device index, on any GPU but RDNA (which does not take the `small_k` path); on Automatic they are on for Thor and off elsewhere |
| 0040, 0041 | their enable functions and `GGML_CUDA_CC_IS_RDNA3_5(cc)`, the test of their hooks in `mmq.cu` and `fattn.cu` |

The report is built once per process, after the switches are set and the model
is loaded. A change to the GPU test of one of these patches must change its line
in `localai-patch-report.cu`. `patch_report.h` adds the devices of the model
(ggml device type IGPU, or a Metal device, is `shared` memory) and the rules of
the switches without a GPU test:

| Switch | Rule |
|---|---|
| 0020 `localai_drop_page_cache` | on Linux with an integrated GPU (ggml device type IGPU), the test of its hook; Metal is GPU, not IGPU. When the memory fit's `load_mode` maps the file (`mmap`, `mmap+mlock`, `auto`), `not_used` with detail `mmap`: the loader drops the page cache only when it reads the file |
| 0021, 0022 | every backend |
| 0070, 0071 | a Metal device |
| 0082 `localai_moe_stream` | any GPU (it acts only when a MoE model is streamed) |
| 0084 `localai_moe_prefetch` | any GPU (it acts only when a MoE model is streamed) |
| 0091 `localai_moe_cache_preload` | any GPU (it acts only with a MoE cache) |

A switch's variable set to `0` is `off`. A fork without 0090 sends no CUDA part,
so those switches are left out and the editor shows the plain default.

## Rules for 0091 (MoE cache: fill at load)

The device tier of the MoE cache starts empty. Upstream fills it only with
the experts that batches of 32 tokens or less select (generation and short
prompts); larger batches read the cache and upload the experts they miss to
a temporary copy. So the first short prompts after a load read almost every
expert they use from the model file. On GB10 the first short prompt of the
47 GB IQ3_XXS model of 0082 took 2.1 s, and later short prompts 0.6 s.

### What it does

At the end of the warmup, when the context has a MoE cache (the hand-set
`--moe-cache-mib` or the device tier of fit_stream), one batch of 512 tokens
runs: a fixed text, padded with spread token ids. During the batch:

1. The scheduler copy callback of a large batch reads the selected experts
   of each layer (`sched_copy_experts`). With counting on, it adds them to
   per-layer use counts (`note_usage`).
2. After the callback has put the experts of the layer on the device for
   the batch, `preload_copy` takes, the first time it sees the layer, the
   most used experts (`preload_pick`), at most the slots of the group divided
   by its layers (`preload_slots_per_layer`, both in `moe_stream_io.h`, unit
   tested). It plans them in the LRU of the cache like a miss, then copies
   them, device to device, from the batch copy into the slots. Each expert
   tensor of the layer (gate, up, down) is copied when its callback runs.
3. While counting, `copy_experts` does not copy a planned layer from the
   cache to the batch copy: the banks of that layer are filled one at a
   time, so a slot can be planned and still empty.

Counting stops after the batch, and the memory is cleared. The warning line
`common_init_from_params: LocalAI: MoE cache preload: N experts, X GiB,
batch of 512 tokens, T s` gives the result.

- No new read: the batch reads its experts in any case (0082), so the fill
  costs the batch and the device copies.
- The same share of slots for each layer keeps the fill from evicting the
  experts it just put in another layer.
- The experts of the warmup run (one or two tokens, through the slots) stay
  unless the fill needs their slots.
- Batches of 32 tokens or less go through the slots, not the copy callback,
  so a preload size of 32 or less skips the fill.
- Skipped with an encoder, and when the model has no decoder.

### Variables

`LLAMA_LOCALAI_MOE_CACHE_PRELOAD` (`0`, `off`, `false` turn it off) is the
switch, set by the model option `localai_moe_cache_preload`.
`LLAMA_LOCALAI_MOE_CACHE_PRELOAD_TOKENS` (512) is the batch size, at most the
batch and ubatch sizes and the context, for tuning (`notSwitches`).

### Measurements

GB10, the IQ3_XXS model of 0082, fit_stream with a 31437 MiB budget (the
memory Strata streaming uses), device tier 21120 MiB, 8K context, page cache
warm, greedy, n=3, medians. Seconds to the first token / milliseconds of
prompt processing in the server. Pass 2 sends new prompts to the same server.

| Arm | First short | story | doc6k | prefill4k | Short, pass 2 | story, pass 2 | doc6k, pass 2 | Ready |
|---|---|---|---|---|---|---|---|---|
| off | 2.15 / 2038 | 0.68 / 593 | 7.75 / 7632 | 4.23 / 4005 | 0.71 / 574 | 0.69 / 592 | 6.43 / 6314 | 14.3 s |
| on (512 tokens) | 0.72 / 612 | 0.68 / 571 | 6.56 / 6444 | 4.25 / 4047 | 0.73 / 602 | 0.69 / 585 | 6.39 / 6289 | 17.3 s |

- The fill copies 11728 experts (18.97 GiB) in 2.9 to 3.1 s, the whole
  added load time. The large-batch hit rate of the run goes from 42% to 76%.
- The first short prompt now costs what later short prompts cost. The rest
  of the gap to the resident model (0.2 s) is the path of prompts of 33 to
  256 tokens.
- Decode speed did not change (25.6 to 30.2 t/s in all arms).
- Off and on gave the same text, byte for byte, in all 21 answers.
- 1024 tokens fill the same experts (11735 against 11728, the device tier
  is full) for 0.3 s more and gave no gain: first short prompt 0.71 s
  against 0.68 s with 512 in the same job (n=3). So 512 is the default.
- A slow preload of 1024 tokens in batches of 32 (an earlier experiment)
  reached 0.54 s for the first short prompt but cost 12.8 s of load time.

## Rules for 0002

- Scope: server scheduling policy and small getters. The hooks live in
  `tools/server/server-context.cpp`, the option fields in `common/common.h`.
  0003 and 0004 also touch `server-task.h` (the priority, queue time and
  uncached-token fields) and `server-queue.*` (the deferred-queue pick), as
  approved by the maintainer. Any other file needs the maintainer's approval.
- No kernels, no model code, no ggml API changes, no environment variables, no
  instrumentation.
- The arithmetic lives in `serving_policy.h` (LocalAI-owned, tested by
  `serving_policy_test.cpp`). `prepare.sh` copies it to `tools/server/` before
  the build. The hooks only collect slot state and act on the decisions.
- Every hook runs only when `params_base.paged_serving` is set, or, for the
  prefill budget, when `params_base.prefill_budget != 0`. With the fields off,
  the server behaves exactly as upstream. Keep it that way: no moved
  statements, no changed upstream defaults. The fields default to off in
  `common.h`; LocalAI sets them in `grpc-server.cpp`
  (`serving_policy::resolve_paged`, `serving_policy::resolve_prefill_budget`),
  so a plain `llama-server` built from the patched tree is unchanged.
- Defaults in LocalAI: paged serving is on unless the model sets
  `paged_kv:false` or an option it cannot run with. The prefill budget follows
  it: adaptive (`default_prefill_budget_paged`) with paged serving, 0 without.
  So `paged_kv:false` alone gives the upstream server: prompts are read in
  `n_batch` steps. A model that sets `prefill_budget` keeps its value in both
  modes. `prefill_long` (1024) matters only while a budget is on.
- `grpc-server.cpp` checks `LOCALAI_HAS_SERVING_POLICY` (a `prepare.sh` probe
  for `paged_serving` in `common.h`). Forks that drop `patches/` (bonsai,
  turboquant, olala) still build and run without paged serving. They warn
  only when a model sets `paged_kv:true` or `prefill_budget`.

## Disk prompt cache (0006, 0007)

0006 and 0007 touch `server-slot-sched.*` and `server-common.*`, outside the
scope of 0002. The maintainer approved this for the disk prompt cache. The
arithmetic lives in `prompt_cache_policy.h` (LocalAI-owned, tested by
`prompt_cache_policy_test.cpp`), which `prepare.sh` copies to
`tools/server/`. `grpc-server.cpp` checks `LOCALAI_HAS_PROMPT_CACHE_DISK` (a
`prepare.sh` probe for `cache_disk_ns_quota_mib` in `common.h`), so forks
without the patches build and run without the disk tier.

With `cache_disk_path` empty (the default in `common.h`) nothing below runs:
a plain `llama-server` built from the patched tree behaves as upstream with
#32303, except for the file names (D2). LocalAI sets the fields in
`grpc-server.cpp` when the node that started the backend gives a directory
(`LOCALAI_PROMPT_CACHE_ROOT`).

| Hook | Anchor (grep) | What it does |
|---|---|---|
| D1 | `set_cache_key`, `any_salt` in `server-common.*` | Cache key of `server_tokens`: a salt seeds the first block of the prefix hash chain (zeros: the shared namespace, as upstream), and `get_common_prefix` returns 0 between different salts. So live slots, the RAM cache and the disk never share a prefix across namespaces. `persist` is false once a token of a zero-retention request is in the prompt; such a request has a private salt (`prompt_cache_policy::private_salt`), so its cells never reach a prompt that may be saved. A restored slot file has `any_salt`: the next task adopts it, and it is never persisted. |
| D2 | `re_file_name`, `make_name` in `server-slot-sched.cpp` | File names `{compat}-{namespace}-{hash}.cache`, the namespace being the first 16 hex characters of the salt. LocalAI's janitor reads it to apply per-user quotas and to purge one user. |
| D3 | `enqueue`, `writer_loop`, `write_behind`, `server_state_buf` | `pop_oldest()` moves the state to a writer thread; the queue is bounded (`prompt_cache_policy::queue_limit`) and drops its oldest entry when full. When all slots go idle, the idle slots worth keeping go to the RAM cache and the newest RAM entry not on disk yet goes to the writer as a snapshot that shares its state buffers (`server_state_buf`, filled once and only read after), so a large entry is written in the background without a copy, one at a time. A lookup takes the directory with `try_lock` and gives up while a write runs, so no request waits for the disk. |
| D4 | `wants`, `likely_reused`, `observe_prompt` | Written only: persistable prompts of at least `cache_disk_min_tokens` (1024 from LocalAI), whose prefix was seen in at least two requests (`seen_counter`, fed at the `keep_first(n_past)` launch), when a read could beat the prompt speed (`should_write`). At most 3 checkpoints per file (`keep_checkpoints`). |
| D5 | `check_space` | Free space of the filesystem before each write: below the low watermark (max of 15% and 10 GiB) no writes and the oldest files go until the watermark is met; below the critical one (5%) the tier is off until free space is above the low watermark again. One log line per change. |
| D6 | `opts.ttl_s`, `opts.ns_quota` | Files unused for longer than the ttl are deleted on the next scan and never matched. A namespace over its quota loses its own oldest files first. |
| D7 | `should_read`, `observe_prefill` | A file is read only if reading it beats computing the tokens it adds (`LOCALAI_PROMPT_CACHE_READ_MBPS` from LocalAI's probe, the prompt speed measured on this model and kept in `.speed` across restarts). Unknown speeds do not block. |
| D8 | `flush_prompt_cache(int64_t deadline_us)`, `flushed` | The save on stop is bounded (3 s in `destroy()`), once per loaded model. `Free()` in `grpc-server.cpp` stops the server loop, saves within 3 s (`drain`, then the RAM entries newest first; a write past the deadline is abandoned) and answers Unimplemented so LocalAI still stops the process. |

## Hook reference

Line numbers drift with every bump. Find each hook by the grep anchor.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| H1 | `kv_unified_per_slot = 0;` in `common.h` | Fields `paged_serving`, `paged_preempt`, `kv_output_reserve`, `prefill_budget`, `prefill_long`. |
| H2 | `paged_n_cells`, `paged_used`, `paged_src` in `copy_prompt_to` and `copy_state_to` | Cells a slot holds: `llama_memory_seq_pos_max - seq_pos_min + 1`, or its prompt length if larger. A slot that copied another slot's prompt records the source and the cell count; `paged_used` counts those shared cells once while the source still runs the parent task (`serving_policy::unique_cells`). |
| H3 | `paged_admit`, called at `if (slot.state == SLOT_STATE_PROCESSING_PROMPT \|\| slot.state == SLOT_STATE_STARTED)` | A new prompt starts only when the pool has room for it plus the output reserve, after the claims of the running slots. Otherwise the slot stays in `SLOT_STATE_STARTED` and asks again next step. Idle or waiting slots lose their cached cells first (`paged_purge`). First come, first served by task id, so a preempted request goes before newer ones. A resumed request needs only the part of its reserve it has not generated. With the RAM prompt cache, the launch path saves the slot's old prompt and sets `paged_cache_load`; the cache is loaded here, at admission, so a waiting slot holds no cells. |
| H4 | `n_fill_max` before `next, batch any pending prompts` | Decode-first prefill budget: the prompt-fill loops stop at `n_fill_max` instead of `n_batch`. Equal to `n_batch` when the budget is off. A negative `prefill_budget` asks for the adaptive budget (`serving_policy::step_prefill_budget`). It counts only the generating slots that started to decode (`paged_t_decode`) before the oldest held-back prompt arrived (`paged_t_prompt`, set at launch and again at a preemption for recompute; `serving_policy::protected_streams`). A burst of long prompts is then read in whole batches, while streams that were decoding before the burst keep their short gap. | Each slot stops at `n_fill_lim`: `n_fill_max` when `serving_policy::budget_applies(task n_tokens, prefill_long)`, else `n_batch`, so prompts up to `prefill_long` tokens are read whole.
| H5 | `paged_preempt_pass`, called after `batch.clear()` in `pre_decode()` | When decode plus the rest of the admitted prompts need more cells than the pool has, drop the cached cells of idle or waiting slots. With `paged_preempt`, then preempt a running slot until the step fits or one slot is left: the one holding the fewest cells, the youngest on a tie; a request preempted `paged_max_preemptions` times (2) is skipped while another can go. A preempted request is admitted again only with room for its tokens plus `resume_need`'s spare (twice the reserve, at least 256 cells). Without `paged_preempt` an overflow reaches the upstream decode failure, which fails every in-flight stream with HTTP 500: keep it on. |
| H6 | `paged_resume`, `paged_resume_fill`, `paged_ckpt_at` | A preempted slot keeps its text tokens in `paged_resume`, loses its cells, waits for admission, decodes the tokens again without outputs, then generates on. Its sampler and grammar keep their state. Recurrent and hybrid memory (`seq_rm` FULL or RS) resume the same way: the full removal frees the recurrent cell and the recompute from position 0 rebuilds it. For those, and for SWA, the recompute stops once 4 tokens before the end of the original prompt to make the context checkpoint the upstream prompt path would have made, so the next turn can reuse the prefix. |
| H7 | `paged_attach`, called before `pos_next = slot.prompt.tokens.pos_next(n_past)` in the `SLOT_STATE_STARTED` branch | Prefix sharing: when another slot (busy or idle) holds a longer prefix of the new prompt, at least `paged_min_attach` (256) tokens, the slot drops its own cells and `seq_cp`s that prefix. Off for SWA, recurrent and hybrid memory, multimodal, draft models, aLoRA, shared-prefix children and `n_cache_reuse`. |
| H8 | `spec_paused_now` in `pre_decode()` | Drafting pauses when more than `spec_max_streams` slots decode and resumes with hysteresis (`serving_policy::spec_paused`). n-gram drafting (no draft model) is resumable: the tables are rebuilt after a resume. |
| H9 | `pop_deferred_task` in `server-queue.cpp` (0003, 0004) | The freed slot goes to the deferred task with the highest priority (#32219); with `paged_order`, by `serving_policy::goes_before` (class with aging, overtake cap, fewest uncached tokens, arrival). `n_uncached_hint` is set before a task is deferred. |
| H10 | `paged_fill_order`, `fill_slot` | With `paged_order`, the prompt fill visits waiting and prefilling slots by the same key, parents before children; `paged_admit` uses the key instead of the task id. `prefill_cap` limits one request's prompt tokens per step while others read prompts. |
| H11 | `paged_trim_idle`; `cache_idle_slots()` after a launch | When the pool is short, the least recently used idle slot is saved to the RAM prompt cache once and trimmed from the tail, only as much as needed (at least `paged_min_trim`). With `paged_lazy_save`, the save-and-clear of idle slots after each launch is skipped. |
| H12 | `serving_policy::near_end_checkpoint` after `const auto n_tokens_start` in the prompt-fill loop | Upstream makes a context checkpoint at the start of every prompt step that ends within `n_ubatch` tokens of the prompt end (`near_prompt_end`). With whole-batch steps that is two checkpoints, at `min(n_batch, 4 + n_ubatch)` and 4 tokens before the end. When the prefill budget or `prefill_cap` splits the prompt into small steps it made one per step (12 for a 4096-token prompt in 175-token steps, each a copy of the recurrent state with the GPU idle). With paged serving or a budget on, `near_prompt_end` is kept only for the first step in that window that has no checkpoint of this request yet, and for the step 4 tokens before the end. The checkpoints of user-message starts, of the score boundary and the `checkpoint_min_step` spacing are unchanged. |

Draft models and MTP resume too: the recompute batches go through
`common_speculative_process()` like any target batch, so the draft KV is
rebuilt with the target's; at load a draft context smaller than the target
context is logged, as the draft would fill up first.

A slot that cannot be recomputed (a multimodal prompt, aLoRA) is saved to a
RAM stash instead (`paged_stash`, `paged_unstash`): its sequence state
(`llama_state_seq_get_data_ext`, target and draft), its prompt and its slot
state are kept on the slot, its cells are freed, and at admission the state
is set back (`llama_state_seq_set_data_ext`) and the slot goes on from the
state it was in. The stash of all slots is capped at `cache_ram`
(`serving_policy::stash_fits`; -1 no limit, 0 no stash). Score requests are
never victims: they are short forks of one prompt. A slot that neither
recomputes nor fits the stash (the parent or a child of a shared prompt, a
full stash) is
preempted only when no resumable slot is left. It fails with the retryable
error "KV pool full, preempted; retry the request" (HTTP 503 class). Each
such abort logs `aborts = N`; each recompute logs `preemptions = N`; each
admission wait logs `waits = N`.

## Upstream invariants the hooks rely on

Check each one after a bump. If one no longer holds, redesign the hook rather
than force the old hunk in.

1. Slot lifecycle `STARTED -> PROCESSING_PROMPT -> DONE_PROMPT -> GENERATING`.
   A slot in `STARTED` has not touched `slot.stats` (`update_prompt_start`
   asserts on a second call), so H3 can return before it.
2. `pre_decode()` calls `batch.clear()`, then scans the generating slots and
   appends their sampled (and draft) tokens, then fills prompts. H5 runs
   between `batch.clear()` and that scan; H4 reads `batch.size()` as the
   decode load.
3. A generating slot's `prompt.tokens` holds every decoded token; the last
   sampled token (`slot.sampled`) is not in it until
   `handle_last_sampled_token()`. H6 relies on this to rebuild the KV cells.
4. `send_error()`, `release()` and `prompt_clear()` free a slot and its cells.
   `try_clear_idle_slots()` clears one idle slot per call.
5. `slot.task` is `const`: H6 keeps the resume buffer on the slot, not in the
   task.
6. The end-of-prompt branch (`slot.prompt.n_tokens() == slot.task->n_tokens()`)
   calls `init_sampler()` and `set_output()`. H6 bypasses it on purpose: no
   logits are needed, and `init_sampler()` would reset the sampler.
7. `post_decode()` skips a slot whose `i_batch` is outside the batch. H6 sets
   `i_batch = -1` when it preempts.
8. The decode-failure branch in `decode()` ("Context size has been exceeded")
   is untouched. It stays the last safety net.
9. With the unified KV cache, `find_slot()` places tokens in any free cells
   (no contiguous run needed), so a count of free cells is enough.
10. Prompt copies between slots go through `server_slot::copy_prompt_to()` and
    `copy_state_to()` (`seq_cp`), and a child task's `id_parent` is the task id
    of the slot it copied from. H2 hooks both to count shared cells once.
11. The launch path calls `update_prompt_cache()` (save the old prompt, load the
    best cache match) under `plan.update_cache`. Paged serving splits it: save
    at launch, `prompt_load()` at admission.

## Re-porting after a bump

1. Run `prepare.sh` on the new pin. Note which hunk of 0002 fails.
2. Find the new place with the grep anchors above. Re-check the invariants of
   that hook.
3. Edit a checkout of the pin with 0001 applied, then regenerate the patch with
   `git diff` from that tree (paths `a/` and `b/`, `-p1`).
4. Prove it, in order:
   - `bash backend/cpp/run-unit-tests.sh` (policy unit test).
   - Flag-off parity: the same greedy requests, stock pin and patched pin with
     the options off, must give identical text.
   - Overcommit: `paged_kv` with a small pool and more requests than fit, all
     requests complete (`make test-extra-backend-llama-cpp-paged`).
   - Budget: with `prefill_budget:256`, the longest decode gap during a long
     prompt drops (`tests/serving-bench`, workload `mixed`).
   - Parity with preemption: greedy outputs of preempted streams match the
     unpreempted run, except at near ties (top-1 margin below 0.1 nats).
   - Bench smoke against the last recorded numbers.
5. Record the result in the bump pull request.

## Upstream watch

When one of these lands upstream, part of 0002 can go. The probe is a grep on
the new pin.

| Upstream item | Probe | When it lands | Re-benchmark |
|---|---|---|---|
| ggml-org/llama.cpp#30970 `--slot-attach` (open, does not apply to the pin) | `slot_attach` in `common/common.h` | Drop H7, map `slot_attach` to it; keep H2's shared-cell count in step with it; re-check victim choice | shared, overcommit, parity |
| ggml-org/llama.cpp#32358 shared prefix across slots (open draft, does not apply to the pin) | `copy_prefix_to` or `shares_cells` in `tools/server` | Same as #30970, whichever merges first | shared, overcommit |
| ggml-org/llama.cpp#32219 request priority (open) | `int priority` in `tools/server/server-task.h` at the pin | Drop 0003; 0004 keeps its own ordering on top | hol, collide |
| ggml-org/llama.cpp#10718 chunked prefill (open) | `n_chunk_pp` or a new budget field in `common.h` | Delete H4, map `prefill_budget` to the upstream field | mixed, budget arms vs upstream |
| Preemption TODO in `decode()` ("try to terminate only the largest active slot") | the TODO is gone, or a new preempt symbol | Delete H5 and H6, keep H3 if upstream has no admission, map `paged_preempt` | overcommit-preempt, parity |
| ggml-org/llama.cpp#32520 quantized-KV `kv_rows` on CUDA (merged) | `kv_rows` in `ggml/src/ggml-cuda/fattn-vec*` | No hunk change; update the docs; add a q8_0 KV arm | steady, single on GPU |
| ggml-org/llama.cpp#32303 disk prompt cache (open) | `cache_disk_path` in `common/common.h` | Drop 0006; re-port 0007 onto the merged version (file names, lora handling) | reload warm, zero-retention, other user |
| ggml-org/llama.cpp#31031 draft vocabulary list (open, applies to the pin) | `vocab_subset` in `include/llama.h` | Drop 0018; re-port 0019 onto the merged parameter names | MTP draft vocabulary A/B below |
| ggml-org/llama.cpp#24124 `--kv-unified-per-slot` (merged) | `kv_unified_per_slot` in `common.h` (`HAS_KV_UNIFIED_PER_SLOT`) | Nothing to do; H3 respects `n_ctx_slot()` | overcommit with a per-slot cap |

`upstream-watch.sh [llama.cpp dir]` runs these probes on a checkout and prints
`LANDED` or `absent` for each item. Run it on the bump pull request's pin.
Running it from the bump workflow and commenting on the pull request is a
follow-up.

Paged serving switches itself off at load for a purely recurrent model
(`llama_model_is_recurrent` and not `llama_model_is_hybrid`): such a model
keeps one state per slot and no KV pool, so counting tokens against
`n_ctx` would only make requests wait.

## Known limits

- Multimodal and aLoRA requests resume from the RAM stash, which holds the
  whole sequence state in host memory (for example about 56 MiB for 512
  tokens of Qwen3-0.6B) up to `cache_ram`, on top of the prompt cache. The
  parent or a child of a shared prompt (`n` > 1 completions) is not stashed
  and still fails with the retryable error as a last resort.
  Admission and the prefill budget work for them; preemption aborts them only
  as a last resort.
- Shared cells are counted once only for prompt copies between slots
  (parallel completions, shared prompt prefixes) while the source runs the
  parent task. After the parent moves on, the child's copy counts as its own:
  safe, slightly conservative. Score forks live within one step and are not
  counted.
- A resumed stream recomputes its KV cells in prompt-sized batches, which
  round differently from the token-by-token decode that first wrote them.
  Greedy output can then change at a near tie (top-1 margin below about
  0.1 nats). Requests that are not preempted are not affected.
- A preempted request still waits until an older running request frees
  enough cells; under a full pool that can take as long as one request's
  generation. The backend logs each wait (`resuming after waiting`).
- Defaults: paged serving uses 8 slots when `parallel` is unset. The KV cache
  is shared and does not grow, but per-slot state does (sampler; recurrent
  state and checkpoints of hybrid and recurrent models).
- Waiting requests keep their slot. `parallel` is the limit of requests in
  flight, waiting or running.
- Vulkan, SYCL and ROCm read K/V through the dense-mask fallback: correct,
  slower than CPU, CUDA and Metal.

## Rules for 0092 (fused gate/up/GLU MMQ for IQ2 and IQ3 experts)

Upstream fuses the gate and up matmuls of a MoE layer and their GLU in one
MMQ kernel, for the types whose tile loader reads its rows through
`ggml_cuda_mmq_x_row`. 0092 does the same for IQ2_XXS, IQ2_XS, IQ2_S,
IQ3_XXS and IQ3_S. At the pin no upstream pull request does it.

### What it does

- `mmq-load-tiles.cuh`: the five loaders take the `has_fusion` template
  argument and interleave the up and gate rows like the loaders of the
  supported types. `mmq.cuh`: `ggml_cuda_mmq_fusion_supported` lists the five
  types. The kernel, the GLU epilogue and the graph match are upstream's.
- `localai-mmq-fused-iq.cuh` holds the type test and the switch.
  `ggml_cuda_mul_mat_q_fusion_matches` in `fusion.cu` asks it, so with the
  switch off the graph does not fuse these types and runs as upstream.
- Upstream's own checks still apply: fewer than 128 rows per expert, or a
  tiling below 90% efficiency, runs unfused.
- `localai-patch-report.cu` (0090) has a row for the switch.

### Experts of the measured model

Qwen3.8 Flash-Next IQ3_XXS has 41.7 GiB of expert weights. The gate and up
tensors are 62.6% of them and are all of the five types; the down tensors
(IQ4_NL and Q2_0, 37.4%) are not part of the fusion. Of the expert bytes:
IQ3_S gate and up 21.4%, IQ2_S 12.3%, IQ2_XS 11.1%, IQ2_XXS 8.9%, IQ3_XXS
8.8%. The patch does not change what is read or computed per byte. It saves
one expert sort, one activation quantization and one GLU kernel per layer,
so the gain is a few percent of the prompt time, not a share of the bytes.

### Variables

`LLAMA_LOCALAI_MMQ_FUSED_IQ` (`0` turns it off) is the switch, set by the
model option `localai_mmq_fused_iq`. On by default.

### Exactness

The integer dot products and the GLU are the same. The fused kernel adds
each output in one block; the unfused MoE path on NVIDIA can split a long
row across blocks (stream-k) and add the parts later, so the last digits
can differ where it does. The dense `test-backend-ops` cases (MUL_MAT with
the fusion) are bit-identical fused and unfused, with stream-k on or off.
Upstream's own fused path for Q4_K is not text-identical to its unfused path
either. The size of the difference is that of changing the ubatch size.

### Test cases

The 25 `MUL_MAT_FUSION` cases for the five types live in
`patches/tests/0092-cuda-mmq-fused-gate-up-iq-tests.diff`, as for 0070 and
0071. Apply the patches as `prepare.sh` does, then `patch -p1 <` the diff,
build `test-backend-ops` with CUDA and run `-o MUL_MAT_ID` and
`-o MUL_MAT_FUSION`.

### Measurements

GB10, Qwen3.8 Flash-Next IQ3_XXS (IQ3_XXS, IQ3_S, IQ2_S experts), one binary
with the switch alternated, order on/off/off/on, medians. Prompt processing
time in the server.

| Case | Ubatch | On, ms | Off, ms | Faster |
|---|---|---|---|---|
| prompt 3.9K tokens | 2048 | 3104 | 3182 | 2.5% |
| prompt 5.8K tokens | 2048 | 4569 | 4701 | 2.8% |
| prompt 3.9K tokens | 4096 | 2924 | 3072 | 4.8% |
| prompt 5.8K tokens | 4096 | 4447 | 4631 | 4.0% |
| prompt 3.9K, streamed (equal memory) | 4096 | 3941 | 3942 | 0.0% |
| prompt 5.8K, streamed (equal memory) | 4096 | 6254 | 6222 | -0.5% |

- n=6 per cell for the first four rows, n=3 for the streamed rows. The
  spread of each cell is under 1.5%.
- Decode: 34.1 t/s on and off at ubatch 4096, and 34.0 to 34.3 on and off at
  2048 in the repeat arms (one first arm ran at 26 t/s: a cold start, not
  the switch).
- Text and logprobs: see Exactness above.
- `test-backend-ops` on Thor and GB10: `-o MUL_MAT_ID` and `-o MUL_MAT_FUSION`
  pass with the 25 new cases. Dense results are bit-identical fused and
  unfused.
