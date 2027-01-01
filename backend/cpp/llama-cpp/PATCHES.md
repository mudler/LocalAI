# oh-my-llama.cpp

LocalAI's pimped llama.cpp backend: upstream llama.cpp with our patches, kept close to upstream.
Credit goes to llama.cpp and to the authors of the upstream pull requests we carry.

The backend pins `LLAMA_VERSION` in `Makefile` to llama.cpp commit
applies all 148 patches through `0390-greedy-verify-rows-taps.patch` in filename order.

If a patch fails to apply, the build stops.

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
| `0003-server-request-priority.patch` | Backport of ggml-org/llama.cpp#32219: `server_task::priority` and the deferred-queue order by priority. Drop it when the pin contains #32219. |
| `0004-paged-admission-order.patch` | Order of waiting requests (class with aging, uncached tokens, arrival) at the deferred queue, the admission wait and the prompt fill; the per-request prefill cap; idle-slot eviction least recently used first with save and tail trim; lazy idle-slot save. |
| `0005-grammar-repetition-limit.patch` | The limit of the GBNF repetition check in `src/llama-grammar.cpp` comes from `LLAMA_GRAMMAR_MAX_REPETITION` when it is set to a positive number (upstream: a fixed 2000). `grpc-server.cpp` sets it from the `grammar_max_repetition` option, 100000 by default (`grammar_engine.h`). Drop it when the pin can configure the limit (ggml-org/llama.cpp#20867 and the PRs linked there). |
| `0006-server-prompt-cache-disk.patch` | Gone: ggml-org/llama.cpp#32303 (the disk tier under the RAM prompt cache) is merged and the pin contains it. 0007 and 0100 are ported onto the merged code. The number stays free. |
| `0007-prompt-cache-disk-localai.patch` | LocalAI hooks on the disk prompt cache of upstream #32303: cache namespaces (a salt on `server_tokens`, the namespace in the file name), zero-retention prompts kept off disk, the writer thread, the bounded save on unload, retention (ttl, namespace quota), free-space watermarks, the read-or-recompute gate and fewer checkpoints per file. See "Disk prompt cache" below. |
| `0008-llguidance-template-grammars.patch` | The grammars llama.cpp generates (chat-template tool calls, a response format next to tools) run on llguidance when `common_params_sampling::grammar_llguidance` is set: the GBNF is translated to llguidance Lark at sampler creation, the lazy triggers are kept, and the request falls back to GBNF when translation, compilation or llguidance fails, or when llguidance rejects a sampled token that GBNF accepts. `grpc-server.cpp` sets the field when `grammar_engine` is `llguidance` (`template_grammars_on_llguidance`, `grammar_engine.h`). Rules below. |
| `0010-cuda-mmq-stream-k-column-order.patch` | The pin contains ggml-org/llama.cpp#32921 (MMQ stream-k walks the column tiles outermost when a block gets several tiles, J == 128), which upstream limits to GB10 at compile time and at launch. This patch is only the LocalAI part on top of it: the runtime switch, and the removal of the compile-time GB10 limit so that the switch can turn the order on for every NVIDIA GPU. Drop it when upstream has an equivalent switch. On by default only on GB10 (DGX Spark); `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER=0`, or the model option `localai_mmq_stream_k_order:false`, runs the upstream code everywhere, and `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER=1`, or `localai_mmq_stream_k_order:true`, runs it on every NVIDIA GPU. Rules below. |
| `0011-gemma4-thinking-off-after-tool.patch` | Gemma 4 with thinking off: after a tool result the template adds no generation prompt, so nothing closes the thought channel and the answer was parsed as reasoning (LocalAI #13613). `common/parsers/gemma4.cpp` appends the empty closed channel (`<\|channel>thought\n<channel\|>`) there, as the template does for a new model turn. Thinking on is unchanged. `gemma4_thinking_check.cpp` checks it against the template of the tree (ctest and `llg-template-check.sh`). Drop it when the pin does the same. |
| `0012-cuda-fa-mma-ncols2-head-padding.patch` | Backport of ggml-org/llama.cpp#31641 (open): from 32 tokens up, the MMA flash attention kernel picks the `ncols2` that pads the GQA ratio least (ratios 5, 6, 9, 12). Test cases left out. Drop it when the pin contains #31641. On by default only on GB10 (DGX Spark); `LLAMA_LOCALAI_FA_NCOLS2=0`, or the model option `localai_fa_ncols2:false`, runs the upstream code everywhere, and `LLAMA_LOCALAI_FA_NCOLS2=1`, or `localai_fa_ncols2:true`, runs it on every NVIDIA GPU. Rules below. |
| `0014-cuda-mmvq-pdl-weight-staging.patch` | CUDA, Hopper and newer: the quantized mat-vec kernel (MMVQ) prefetches its weight rows into L2 before it waits for the previous kernel (PDL), and lets the next kernel launch once it has read its inputs. Weights only, bit-identical results. New header plus small hooks; `LLAMA_LOCALAI_PDL_STAGE=0`, or the model option `localai_pdl_stage:false`, runs the upstream code. Rules below. |
| `0015-cuda-mmq-few-start.patch` | CUDA: the number of src1 columns (2 to 8 decoding sequences, a speculative verify window) where few-row MMQ takes over from the mat-vec kernel, per GPU, where it measured faster. NVIDIA Thor: `MUL_MAT` Q4_K from 2 columns and Q8_0 from 4, `MUL_MAT_ID` Q8_0 from 6 tokens (earlier than upstream). GB10: `MUL_MAT` from 3 columns (upstream 2). Other GPUs keep the upstream start. New header plus one hook in `mmq-few.cu`; `LLAMA_LOCALAI_MMQ_FEW_START=0`, or the model option `localai_mmq_few_start:false`, runs the upstream start. Rules below. |
| `0016-cuda-mmvq-moe-group-small.patch` | CUDA: `MUL_MAT_ID` with 2 to 8 tokens on the MMVQ path reads each expert once for all tokens routed to it. On by default only for MXFP4 and Q5_0 experts on GB10 (DGX Spark), where it measured faster; `LLAMA_LOCALAI_MOE_GROUP_SMALL=0`, or the model option `localai_moe_group_small:false`, runs the upstream code everywhere, and `LLAMA_LOCALAI_MOE_GROUP_SMALL=1`, or `localai_moe_group_small:true`, runs it for every supported type. Rules below. |
| `0017-spec-adaptive-draft.patch` | Speculative drafting decided while serving (`draft_policy.h`). `common_params::spec_auto` (`--spec-auto`): per number of decoding streams, plain decoding, drafts of the limit or drafts of half the limit, whichever measured fastest. `common_params::spec_adaptive` (`--spec-adaptive`): always draft, a length per slot from the measured acceptance and step time. Both off in `common.h`; LocalAI picks with the model option `spec_mode` (default `auto`). Rules below. |
| `0018-spec-draft-vocab-list.patch` | Backport of ggml-org/llama.cpp#31031 (open): `--spec-draft-vocab FNAME` makes the draft context score only the token ids of a list (and the end-of-generation ids) with a copy of those rows of the LM head; the target still verifies every token over the full vocabulary. `scripts/build-draft-vocab.py` builds a list from a corpus. Test, documentation page and README lines of the pull request left out. Drop it when the pin contains #31031. |
| `0019-spec-draft-vocab-auto.patch` | Draft vocabulary trim without a list file: `common_params_speculative_draft::vocab_trim` (a shortlist of the control and end-of-generation tokens plus the lowest ids) and `vocab_auto` (the size from the vocabulary, and a run-time choice between the shortlist and the full head from the measured tokens per second). Model option `spec_vocab_trim` (`auto`, `off`, a size or a list file), `--spec-draft-vocab` also takes `auto` and a number. Rules below. |
| `0020-drop-page-cache-after-load.patch` | Linux, GPU that shares memory with the CPU (CUDA or Vulkan integrated GPU: GB10, Thor, Orin): the loader reads the weights with `read()` and the kernel keeps the whole file in the page cache next to the device copy. `load_all_data()` now drops each tensor's cached pages right after the copy, and the whole file once at the end (`posix_fadvise` with `POSIX_FADV_DONTNEED`). New header plus three hooks; `LLAMA_LOCALAI_DROP_PAGE_CACHE=0`, or the model option `localai_drop_page_cache:false`, runs the upstream loader. Related: ggml-org/llama.cpp#32992 (open). Rules below. |
| `0021-fast-sample-top-k.patch` | Sampling without the full candidate array: a greedy sampler chain takes the argmax of the logits row, and a chain whose first effective sampler is top-k (the default server chain, the drafters' samplers) gets the k largest logits straight from the row. The sampled tokens are the upstream ones, ties included; a NaN falls back. New header plus small hooks in `common/sampling.cpp`; `LLAMA_LOCALAI_FAST_SAMPLE=0`, or the model option `localai_fast_sample:false`, runs the upstream code. Rules below. |
| `0022-graph-arenas-per-topology.patch` | Backport of ggml-org/llama.cpp#31156 (open): the context keeps the graphs of up to 16 to 64 ubatch shapes instead of two, and a decode or speculative verify ubatch smaller than `n_ubatch` gets a scheduler of its own that shares the compute buffers of the main one, so its graph, splits and CUDA graph are reused when the number of streams or drafted tokens changes. Test cases of the pull request left out. `LLAMA_LOCALAI_GRAPH_ARENAS=0`, or the model option `localai_graph_arenas:false`, keeps two graphs on the main scheduler. Drop it when the pin contains #31156. Rules below. |
| `0023-cuda-mmvq-small-k-row-bounds.patch` | Gone: the row-bounds fix of #33019 is in the pin as ggml-org/llama.cpp#32159 (`nrows_dst` argument of the single-token quantized mat-vec kernel). 0024 to 0026 are ported onto it. The number stays free. |
| `0024-cuda-mmvq-split-gate-weights.patch` | Only the header of the `localai_split_gate` switch. The gate/up read split of ggml-org/llama.cpp#33019 is in the pin and always on, so the switch has no effect and always reports on. Kept so the patch report and the option name keep working. | Drop with the option `localai_split_gate`. |
| `0025-cuda-mmvq-small-k-inclusive.patch` | CUDA and HIP: the pin takes the small-k mat-vec kernel for a row of exactly the small-k limit on every GPU (ggml-org/llama.cpp#33019). This patch keeps that cutoff on by default only on NVIDIA Thor and uses `<` elsewhere, because `<=` made plain decode slower on GB10. `LLAMA_LOCALAI_SMALL_K_INCLUSIVE=0`, or the model option `localai_small_k_inclusive:false`, uses `<` on every GPU; `LLAMA_LOCALAI_SMALL_K_INCLUSIVE=1`, or `localai_small_k_inclusive:true`, uses `<=` on every GPU. Rules below. | Drop when upstream chooses the cutoff per GPU, with the option. |
| `0026-cuda-mmvq-thor-geometry.patch` | **Changes output: results can differ from upstream in the last bits (the sum of a row is added in another order).** CUDA, NVIDIA Thor: the quantized mat-vec kernel (MMVQ) runs a block of 1 or 2 warps on 4 rows, not 4 warps on one row, for one token of an expert matmul (`MUL_MAT_ID`, rows up to 2048 long) and for 1 to 3 columns of the dense matmuls with at least 2048 rows (Q6_K, Q8_0; 1 warp up to 2048 long, 2 warps up to 4096). Q5_K, Q6_K and Q8_0 only. Runs by default on NVIDIA Thor only (compute capability 11.0, shared memory); `LLAMA_LOCALAI_MMVQ_GEOM=0` or the model option `localai_mmvq_geom:false` turns it off, `LLAMA_LOCALAI_MMVQ_GEOM=1` or `localai_mmvq_geom:true` turns it on for every NVIDIA GPU. Measured on GB10 and not turned on there: forced on, plain decode is 2 to 4% slower. Drop it when upstream takes a geometry of this kind for Thor. Rules below. |
| `0040-hip-rdna35-q6k-mmq.patch` | HIP on RDNA3.5 (gfx115x): Q6_K matrix multiplications with 257 to 512 columns run on MMQ instead of dequantize + hipBLAS, for the weight shapes where MMQ is faster (an input size that is a multiple of 2048, 3072 or more output rows). `LLAMA_LOCALAI_RDNA35_Q6K_MMQ=0`, or the model option `localai_rdna35_q6k_mmq:false`, runs the upstream code; `all` takes MMQ for every shape. Rules below. |
| `0041-hip-rdna35-fa-wmma-nogqa.patch` | HIP on RDNA3.5: prompt flash attention for models without GQA runs on the WMMA kernel instead of the tile kernel. `LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA=0`, or the model option `localai_rdna35_fa_wmma_nogqa:false`, runs the upstream code. Rules below. |
| `0060-fit-report.patch` | A record of what the memory fit (`--fit`, `common/fit.cpp`) decided: status, the reason when it gave up, `n_gpu_layers` and the context before and after, in `common_params::localai_fit`. `grpc-server.cpp` returns it with the load result (`fit_report.h`). Changes no decision. Rules below. |
| `0061-fit-auto.patch` | fit_stream, the host-memory part of the memory fit: sizes the MoE cache from the GPU memory the fit left free, and when the host weights do not fit in the available RAM, loads them from the mapped file (mmap, no repack, no pinned host buffer) with random access advice and expert-keyed read-ahead instead of running out of memory. Model option `fit_stream` (auto by default), `LLAMA_LOCALAI_FIT_STREAM`. Rules below. |
| `0070-metal-moe-fewrow.patch` | Metal: below 32 tokens, the tokens routed to the same expert share one read of its Q8_0 weights in `MUL_MAT_ID` (speculative verify windows, several decoding sequences). New kernel and dispatch files plus small hooks; `LLAMA_LOCALAI_METAL_MOE_FEWROW=0`, or the model option `localai_metal_moe_fewrow:false`, runs the upstream code. Rules below. |
| `0071-metal-fa-gqa-rows.patch` | Metal: single-token decode flash attention over a long KV reads and dequantizes each K/V element once for several query heads of a GQA group (Q8_0 K/V, or F16 with head size 64 and 8 or more heads per KV head). New kernel and dispatch files plus small hooks; `LLAMA_LOCALAI_METAL_FA_GQA=0`, or the model option `localai_metal_fa_gqa:false`, runs the upstream code. Rules below. |
| `0080-moe-cache-disk-host.patch` | Backport of ggml-org/llama.cpp#33248 (open). With `--moe-cache-host-mib N` and `--moe-cache-mib`, the cache reads host-placed routed expert weights of GPU layers from GGUF files on demand. A RAM tier serves device-cache misses. Device weights keep their placement. Off (0) by default. Drop it when the pin contains #33248. See "MoE streaming backports" below. |
| `0081-mmap-readahead.patch` | Backport of ggml-org/llama.cpp#32515 (open), unmodified: on Linux the loader reads ahead each tensor it copies out of a lazily populated mapping, in 128 KiB `MADV_WILLNEED` steps. No switch. Drop it when the pin contains #32515. See "MoE streaming backports" below. |
| `0082-moe-stream-prefill.patch` | MoE streaming engine, prompt path: with the host tier of the MoE cache (0080) on, ubatches above 32 tokens no longer fault the experts in from the lazy mapping on one thread. `src/localai-moe-stream.cpp` takes their uploads from the scheduler copy callback (two hooks), reads the ranges with a pool of threads (`pread`, or direct I/O when the page cache cannot hold the experts) into two pinned staging buffers and uploads from there. Same bytes, same result. `LLAMA_LOCALAI_MOE_STREAM=0`, or the model option `localai_moe_stream:false`, runs the upstream upload and turns off 0083. Rules below. |
| `0083-moe-stream-fit-tiers.patch` | MoE streaming engine, fit: when fit_stream (0061) streams a MoE model with a GPU and a MoE cache, `common/localai-moe-stream-fit.cpp` turns on the host tier of the MoE cache instead of the plain mapping, sizes the host and device tiers from the measured memory, and raises the prompt ubatch to 4096. The decisions are in `moe_stream_policy.h`, unit tested here. Same switch as 0082. Rules below. |
| `0084-moe-stream-prompt-prefetch.patch` | MoE streaming engine, read-ahead: while a layer computes a prompt ubatch, `src/localai-moe-stream.cpp` reads experts of the next layer into one slot per expert tensor kind (the ones that layer read most, as many as the disk reads in the measured compute time, 384 MiB in all); the copy callback of the next layer copies the experts the slot holds and reads the others. fit_stream (0083) takes the slots out of the device tier. Same bytes, same result. Auto by default: on when the timing pays and the tier has room. `LLAMA_LOCALAI_MOE_PREFETCH=0`, or the model option `localai_moe_prefetch:false`, reads on demand as before; `LLAMA_LOCALAI_MOE_PREFETCH=1` (`localai_moe_prefetch:true`) reads ahead without the timing rule. Rules below. |
| `0085-warmup-prompt-batch.patch` | After the two-token warmup of `common_init_from_params`, one decode of up to 128 tokens, so the first prompt does not pay the one-time setup of a prompt batch. Skipped with an encoder, a MoE cache, streamed weights or no GPU offload. No switch of its own: the model option `warmup:false` turns the whole warmup off. Costs load time, see "Rules for 0085" below. |
| `0086-engram-fit.patch` | Compare the requested per-layer embedding placement with the upstream lazy CPU mapping before the general fit. Uses the 0061 host budget and `common_fit_measure`. Skipped when memory fitting is off; the no-allocation loader reports marked tensors. The estimate counts a draft model or MTP context next to the target (`engram_fit::measure_extra`, as `common_fit_params` does with `extra`), and ignores the mmap capability of the device: the table is in a CPU buffer, and with `lazy_mode: on` the loader maps it from the file even where upstream AUTO turns mmap and lazy off (an integrated GPU, #28160, #31943). A device shares the RAM by `localai_device_shares_ram()` (0088). The logic is in `engram_placement.h`, no patch changed. When the table fits in RAM next to everything else on a discrete GPU, with room left for the RAM prompt cache (`cache_ram`, no limit means never), the checkpoints of every slot (128 MiB each, at most `n_ctx_checkpoints` per slot) and 2 GiB more than the fit margin, the loader reads it once into memory (`lazy_mode` off, load mode none, policy `resident`) instead of mapping it lazily: the lazy rows cost about 1 ms per prompt token on a cold page cache (RTX 5090, 24 GB RAM: about 1,000 tokens/s against 12,400 resident). A resident table is pinned host memory (`RssShmem`) that the kernel cannot reclaim, so an under-sized margin ends in the OOM killer after hours of use (issue 14058: 32 GiB RAM, Qwen4-35B-A3B Q8_0, 21.6 GB `RssShmem` after load). `LLAMA_LOCALAI_RESIDENT_ENGRAM=0` keeps the lazy mapping; an explicit `lazy_mode` or load mode always wins. Integrated or shared-memory GPUs are not changed. |
| `0087-moe-stream-direct-auto.patch` | MoE streaming engine, read mode: in `auto`, the prompt reader of 0082 reads a streamed model through the page cache when the free memory holds it, and uses direct I/O only when it does not. At the first read of each model file it takes MemAvailable (capped by the room under a cgroup v2 memory limit) and reads through the page cache when that is at least the file, plus the files it already reads that way, plus 4 GiB. Otherwise, or when the free memory is not known (macOS), it uses direct I/O as before. The memory budget of the fit does not change. A warning line gives the choice and the reason. `LLAMA_LOCALAI_MOE_STREAM_DIRECT=on` or `off` forces it. Same bytes, same result. Rules below. |
| `0088-igpu-own-memory.patch` | fit_stream (0061, 0083): an integrated GPU counts as unified memory (its weights charged to the RAM, the device tier capped by the RAM) only when it shares the system RAM, decided by `igpu_shares_system_ram()` in `moe_stream_policy.h` (the device's reported memory against `MemTotal`). An integrated GPU with a large BIOS carve-out is handled like a discrete GPU: a model that fits the device is not streamed, `fit_stream: off` does not refuse it. The devices of the fit are built as `llama_model_load` does (an integrated GPU only when no discrete GPU exists). No switch. Rules below. |
| `0089-moe-stream-ubatch-first.patch` | MoE streaming fit, prompt ubatch: when the device tier and the compute buffer of the 4096-token prompt ubatch do not fit, `fit_stream` lets the device tier give up to 1 GiB of the tier the fit reserved (never less than one token's experts per layer) before it halves the ubatch. `auto` (default) turns it on for Metal on Apple silicon only. `LLAMA_LOCALAI_MOE_STREAM_UBATCH_FIRST=on` or `off` forces it. The fit line says when it is on and gives the floor. Rule in `moe_stream_policy.h` (`ubatch_first_on`, `ubatch_tier_floor`, `shrink_for_over`), unit tested. Rules below. |
| `0090-localai-patch-report.patch` | ggml-cuda's backend registry hands out `ggml_backend_localai_patch_report`: per CUDA or HIP device its name, architecture, whether it is integrated, and for each switch of 0014, 0015, 0016, 0040 and 0041 whether the patch runs there, answered by the patch's own switch reader and GPU test. `grpc-server.cpp` returns it as `engine_defaults` with the load result (`patch_report.h`). Changes no decision, no switch. Rules below. |
| `0091-moe-cache-preload.patch` | MoE cache, fill at load: at the end of the warmup of `common_init_from_params`, with a MoE cache on, one batch of 512 tokens runs with usage counting on. The copy callback counts the experts each layer selects and, once a layer's experts are on the device for the batch, copies the most used ones (the slots of the group divided by its layers) into the cache, device to device. The fill reads nothing more from the model file. Same output. On by default when a MoE cache is on; no effect without one. `LLAMA_LOCALAI_MOE_CACHE_PRELOAD=0`, or the model option `localai_moe_cache_preload:false`, leaves the cache empty at load as before. Rules below. |
| `0092-cuda-mmq-fused-gate-up-iq.patch` | CUDA, MoE with IQ2 or IQ3 experts: the gate and up matmuls and the GLU of a layer run as one fused MMQ kernel for IQ2_XXS, IQ2_XS, IQ2_S, IQ3_XXS and IQ3_S, as upstream does for Q4_K, Q5_K, Q6_K, Q8_0, IQ4_XS and NVFP4. The five tile loaders take their rows through `ggml_cuda_mmq_x_row`, and `ggml_cuda_mmq_fusion_supported` lists the types. One expert sort and one activation quantization instead of two, and no GLU kernel. On GB10, Qwen3.8 Flash-Next IQ3_XXS read 3.9K and 5.8K token prompts 2.5% to 2.8% faster at ubatch 2048 and 4.0% to 4.8% at 4096; decode and streamed prompts did not change. The sum of each output is made in one block, so the last digits can differ from the unfused path. On by default on NVIDIA CUDA; `LLAMA_LOCALAI_MMQ_FUSED_IQ=0`, or the model option `localai_mmq_fused_iq:false`, runs the upstream path. Drop it when the pin fuses these types. Rules below. |
| `0094-cuda-fa-q4-0-sparse-rows.patch` | Backport of ggml-org/llama.cpp#34075 (open): `ggml_get_to_fp16_rows_cuda` gets a q4_0 row converter, the contract of the q8_0 one of #33682 (in the pin). The sparse flash attention decode of the qwen4exp layers (the `n_kv_max` hint) then converts only the listed rows of a q4_0 K/V cache to f16 and takes the sparse MMA kernel, where it took the dense vec kernel that reads every cell. Test cases of the pull request left out. On GB10, Qwen3.8 Flash-Next IQ3_XXS with q4_0 K/V decoded 10% faster at a 32K context and 21% faster at 64K; short contexts did not change. The kernel is not bit-identical to the dense one: a long greedy answer can diverge after a few dozen tokens. On by default on NVIDIA CUDA; `LLAMA_LOCALAI_FA_Q4_0_ROWS=0`, or the model option `localai_fa_q4_0_rows:false`, runs the upstream path. Drop it when the pin contains #34075. Rules below. |
| `0093-spec-ngram-auto.patch` | N-gram drafting by default, with a self-off rule: with automatic drafting on (`spec_auto`), no draft model and no MTP, the server drafts from the text itself (ngram-simple, upstream limits). A drafter that reads only the token history runs in the decode thread (the hand-over to the queue worker cost 1% to 3% of a step where nothing was drafted). `ngram_gate.h` times decode steps by streams and batch size, charges each drafting slot its share of what a verify costs all streams, cuts drafts to the length that pays, stops a slot whose drafts do not pay (probes of 4 tokens, one slot per step, after 8 to 64 steps), and tests the whole mode against plain steps for each number of streams from two. A mixture-of-experts model drafts while one stream decodes (`spec_max_streams` 1 unless the model sets it); one that streams its experts (a MoE cache) gets the drafter only with a single slot. Same output: the target verifies every token. On by default; no effect with a draft model, MTP or `spec_mode:off`. `LLAMA_LOCALAI_NGRAM_AUTO=0`, or the model option `localai_ngram_auto:false`, restores upstream behaviour. Rules below. |
| `0095-dflash2-attn-mix-tap.patch` | Gone: ggml-org/llama.cpp#33695 is merged: the Qwen4-35B-A3B DFlash2 drafter taps the gated attention pre-mix when its GGUF carries `dflash.target_feature_tap = attn_input`. A drafter GGUF without that key reads the stream mean again; 0136 restores the attention tap for that case. The public drafter that every `qwen4-35b-a3b-*-dflash2` gallery entry downloads, `linsonkurian/Qwen4-35B-A3B-Dflash2-GGUF` file `dflash2-Qwen4-35B-A3B-BF16.gguf` (revision b30ca2cf), has no such key, so it relies on 0136. The number stays free. |
| `0096-cuda-lightning-indexer-small-tile.patch` | **Changes output: greedy results can differ from upstream (keys rounded to half precision for batches of 2 to 7 tokens); seen on GB10 with MTP at 8K and 100K.** Backport of ggml-org/llama.cpp#33993 (open): for 2 to 7 tokens (a speculative verify window, several decoding sequences) the 4-head lightning indexer of the qwen4exp layers runs the tile kernel, which reads the keys once for several tokens. The prompt path does not change. On Thor, Qwen4-35B-A3B decoding 4 or 6 sequences at a 32K context was 2.6% to 4.8% faster, and 4 sequences at 100K 11% faster; with MTP, one stream, 0% to 1.6%. Runs by default on NVIDIA GB10 and Thor; `LLAMA_LOCALAI_LI_SMALL_TILE=0` or the model option `localai_li_small_tile:false` turns it off, `LLAMA_LOCALAI_LI_SMALL_TILE=1` or `localai_li_small_tile:true` turns it on for every GPU. On GB10, 6 sequences decoded 5% faster at 32K and 34% faster at 100K, 4 sequences 18% faster at 100K. Drop it when the pin contains #33993. Rules below. |
| `0097-cuda-hc-norm-fusion.patch` | CUDA, prompts of 32 tokens or more, models with hyper-connection residual streams (qwen4exp): the RMS_NORM and MUL in front of each mix are not run. The matmul quantises its input straight from the raw stream and the DSV4_HC_PRE computes the norm again. Same arithmetic, bit-identical output. On GB10, Qwen4-35B-A3B read 4K, 16K and 100K token prompts 4% to 5% faster; on Thor, 4K and 16K prompts about 2% faster. Runs by default on NVIDIA GB10 and Thor and, with 0124, on AMD Strix Halo (RDNA3.5); `LLAMA_LOCALAI_HC_NORM=0` or the model option `localai_hc_norm:false` turns it off, `LLAMA_LOCALAI_HC_NORM=1` or `localai_hc_norm:true` turns it on for every NVIDIA GPU and for RDNA3.5. Rules below. |
| `0100-prompt-cache-disk-async-read.patch` | Disk prompt cache with paged serving: the cache file is read on a reader thread, so the other slots decode while a prompt is restored. Same state, same output. On GB10 with 8 decoding streams, the longest gap between two tokens during a restore went from 0.69 s to 0.22 s at 16K tokens and from 3.5 s to 1.0 s at 128K (file not in the page cache); on Thor from 0.43 s to 0.18 s and from 1.8 s to 0.45 s. The restored request gets its first token later (up to 0.2 s on Thor, 1.2 s at 128K on GB10). A request alone reads on the server loop as before. On by default; `LLAMA_LOCALAI_DISK_ASYNC_READ=0` reads on the server loop again. Rules below. |
| `0101-checkpoint-fork.patch` | RAM prompt cache, models that restore from context checkpoints (hybrid, recurrent, SWA): a request that leaves a cached conversation before its last checkpoint (another conversation with the same system prompt) saves or keeps that conversation instead of overwriting it. Switch: `LLAMA_LOCALAI_CKPT_FORK=0`. See "Rules for 0101" below. |
| `0102-mtp-lookup.patch` | Automatic native MTP can propose exact copies from the prompt on one stream. Set `LLAMA_LOCALAI_MTP_LOOKUP=0` or `localai_mtp_lookup:false` to disable. See "Rules for 0102" below. |
| `0106-mmq-group.patch` | CUDA MoE prompt processing. MMQ uses a narrower tile for the last 24 or fewer rows of an expert. Automatic on SM80 or integrated NVIDIA GPUs with compute capability 11.0 or later for the shapes below. Set `LLAMA_LOCALAI_MMQ_GROUP=0` or `localai_mmq_group:false` to disable. Set `LLAMA_LOCALAI_MMQ_GROUP=1` or `localai_mmq_group:true` to try other NVIDIA GPUs and shapes. |
| `0107-gdn-mma.patch` | **Can change generated text, including greedy output.** CUDA gated delta net (GDN) prompt processing. The default also permits SM80, Jetson AGX Orin and Thor. Set `LLAMA_LOCALAI_GDN_MMA=1` or `localai_gdn_mma:true` to allow the upstream tensor core kernel on SM80, Jetson AGX Orin and Thor. Set `LLAMA_LOCALAI_GDN_MMA=0` or `localai_gdn_mma:false` to run exactly upstream: the kernel runs on the GPUs where upstream runs it (Blackwell, Ada, GA10x) and on no other. `LLAMA_LOCALAI_GDN_MMA=none` (environment only) turns the kernel off on every GPU, upstream's included, for experiments. |
| `0108-greedy-rows.patch` | On a single SM80 or SM120 CUDA GPU, copy only the winning token IDs for eligible greedy decode batches. Shares the switch for 0021. Set `LLAMA_LOCALAI_FAST_SAMPLE=0` or `localai_fast_sample:false` to disable both. |
| `0109-cuda-ssm-conv-prefill.patch` | CUDA prompt processing for state space models. Read the input and convolution state in one kernel. Set `LLAMA_LOCALAI_SSM_CONV_PREFILL=0` or `localai_ssm_conv_prefill:false` to use the upstream path. |
| `0110-resident-experts.patch` | With automatic memory fitting, keep Qwen4 Q8_0 experts in RAM when the mapped embedding table would otherwise trigger disk streaming. See "Rules for 0110" for GPU, memory and context limits. |
| `0111-auto-mtp-fit.patch` | When LocalAI detects an embedded MTP head at load time, prefer the placement from 0110 if it fits. Explicit drafting settings take priority. |
| `0112-short-mtp.patch` | Pause automatic MTP for eight short greedy requests on the SM120 configuration below. Explicit drafting and fast sampling settings take priority. |
| `0113-hip-ssm-conv-prefill.patch` | HIP prefill convolution on AMD gfx1151. The switch is shared with 0109. Set `LLAMA_LOCALAI_SSM_CONV_PREFILL=0` or `localai_ssm_conv_prefill:false` to disable it. |
| `0114-direct-pack.patch` | On one NVIDIA GB10, RTX 5090 or RTX PRO 6000 Blackwell, pack routed SwiGLU activations for a Q5_K down projection. Set `LLAMA_LOCALAI_DIRECT_PACK=0` or `localai_direct_pack:false` to disable it. |
| `0115-sophon.patch` | Load the DuplexJev audio projector, checkpoint audio and reasoning prefixes, and stream Sophon-TTS-Flash voices. |
| `0116-cuda-hc-post-norm-fusion.patch` | CUDA, prompts of 32 tokens or more, qwen4exp: the gated residual update that ends a block, the norm of the next mix and its q8_1 quantisation run in one kernel. Same arithmetic, bit-identical output. Follows the policy of 0097 (`localai_hc_norm`), on RDNA3.5 too with 0124; `LLAMA_LOCALAI_HC_POST=0` goes back to the kernels of 0097. Rules below. |
| `0117-cuda-hc-gate-fusion.patch` | CUDA, prompts of 32 tokens or more, qwen4exp: the gate matmul of a hyper-connection mix is computed inside the `DSV4_HC_PRE` kernel with dp4a, so the gate never reaches memory. Same arithmetic, bit-identical output. Follows the policy of 0097 (`localai_hc_norm`) on NVIDIA, and is off by default on AMD (0124); `LLAMA_LOCALAI_HC_GATE=0` runs the matmul. On GB10, Qwen4-35B-A3B read 4K and 16K prompts 8% to 9% faster with 0116 and 0117 together. Rules below. |
| `0118-skip-resident-prefetch.patch` | Models with per-layer token embeddings (Qwen4, Gemma 4, DeepSeek 4.1, Hy V4) hint the system with `madvise(MADV_WILLNEED)` for every row of the table before each token: about 64 system calls and 0.2 ms before the first kernel of a decode step. When `mincore()` shows that 99.9% or more of the table is in memory, the hints are skipped. Linux only. The output is unchanged. On an RTX PRO 6000, Qwen4-35B-A3B decode is 5% to 10% faster. Rules below. |
| `0119-cuda-mmvq-pdl-coherent-activation-loads.patch` | CUDA, Hopper and newer: the `vec_dot_*_q8_1` functions of the quantized mat-vec kernel (MMVQ) read the q8_1 activation without `restrict` (`GGML_CUDA_RESTRICT`), so nvcc does not emit `ld.global.nc` for it after the PDL wait. Closes the stale-read hazard that 0014 widens. Bit-identical, speed within noise. Rules below. |
| `0120-cuda-mmvq-expert-prefetch.patch` | CUDA, MUL_MAT_ID mat-vec kernels (one token, two to eight tokens, grouped by expert): once a block knows its expert, it prefetches all lines of its weight rows and of the fused gate rows into L2 before the K loop. Hint only, bit-identical output. Automatic when unset: on for DGX Spark (GB10) only, by the owner's decision of 2026-12-15; `LLAMA_LOCALAI_EXPERT_PF=0` (`localai_expert_pf:false`) runs the upstream code, `LLAMA_LOCALAI_EXPERT_PF=1` (`localai_expert_pf:true`) runs it on every GPU. GB10 +2.3% at one stream, flat at 4 and 8 streams; Thor 0.8% to 2.5% slower. Rules and numbers below. |
| `0121-cuda-moe-group-range.patch` | CUDA, `MUL_MAT_ID` with 25 to 128 tokens of a 256 expert, 8 used model (many-stream verify rounds, DFlash2 batches, short prompt chunks). Few-row MMQ takes up to 64 tokens (upstream 24); full MMQ with 24 to 128 tokens uses a 16 column tile (upstream 8). Automatic when unset: on for NVIDIA Thor only; GB10 measured within noise. `LLAMA_LOCALAI_MOE_GROUPS=0` (`localai_moe_groups:false`) runs the upstream choice, `LLAMA_LOCALAI_MOE_GROUPS=1` (`localai_moe_groups:true`) runs it on every NVIDIA GPU. Not bit-identical for 25 to 64 tokens (last bits). Rules below. |
| `0122-cuda-int8-dense.patch` | CUDA, dense projections of a prompt batch (`attn_qkv_gate`, `attn_q`, `attn_output`, `ssm_out` of block 8 or later, Q5_K, Q6_K or Q8_0 weights, 128 or more columns): an int8 W8A8 GEMM with one scale per weight row and per token replaces MMQ; the int8 rows are built from the weights at first use. Automatic when unset: on for NVIDIA Thor and GB10 only (not the RTX 5090: mean KL 0.062 at 4K and 0.058 at 16K against stock, past the floor, and no speed on top of 0128). `LLAMA_LOCALAI_INT8_DENSE=0` (`localai_int8_dense:false`) runs MMQ and keeps the old output, `LLAMA_LOCALAI_INT8_DENSE=1` (`localai_int8_dense:true`) runs it on every NVIDIA GPU from Ampere on (not measured). Changes the output (KL divergence 0.012 on Thor, about the size of 0015). Rules below. |
| `0124-hip-hc-fusions.patch` | HIP, AMD RDNA3.5 (Strix Halo, gfx1151), prompts of 32 tokens or more, qwen4exp: runs the 0097 and 0116 hyper-connection fusions (the norm of a mix without the normalised stream; the gated residual update, the norm and the q8_1 quantisation in one kernel) on HIP. The matchers were off in the HIP build and tested for an NVIDIA GPU; the kernels need no change. Same arithmetic, bit-identical output. Qwen4-35B-A3B read 16K prompts 5% faster and 8 streams of 512 and 4K tokens 4% to 6% faster; decode does not change. On by default on RDNA3.5 with the switch of 0097 (`localai_hc_norm`); the 0117 gate fusion stays off on AMD because it is slower there (`LLAMA_LOCALAI_HC_GATE=1` forces it). The patch report says on or off for `localai_hc_norm` on RDNA3.5 and not_used on every other AMD GPU. Rules below. |
| `0125-cuda-glue-fusions.patch` | CUDA, prompt processing of qwen4exp (Qwen4) models, batches of 32 tokens or more, quantised weights that take the MMQ path. Three fusions with one switch: the closing norm of a GDN layer (`RMS_NORM`, `MUL`, `SIGMOID`, `MUL`) and the q8_1 quantiser of the `ssm_out` matmul run in one kernel; the same for the output gate of a full-attention layer (`CONT`, `SIGMOID`, `MUL`) and the quantiser of the `wo` matmul; and the q8_1 image of an F32 matmul input is kept for the next matmul that reads the same tensor (two GDN input projections, three attention projections, two shared expert projections). Bit-identical: the arithmetic is that of the unfused kernels, expression by expression. Automatic when unset: on for NVIDIA GB10 and Jetson Thor. `LLAMA_LOCALAI_GLUE=0` (`localai_glue:false`) runs the upstream nodes, `LLAMA_LOCALAI_GLUE=1` (`localai_glue:true`) runs it on every NVIDIA GPU. Prompt of 16K tokens: GB10 +6.1% (2922 to 3100 tok/s), Thor +3.6% (1557 to 1613); decode within 0.2%. Rules below. |
| `0128-cuda-gdn-ninfer.patch` | CUDA, `GATED_DELTA_NET` for prompts (64 tokens or more per sequence) of a model with 16 q/k heads and 32 value heads, 128 wide (Qwen3.5 and Qwen4 35B-A3B). Chunked kernels adapted from NInfer (Apache-2.0, see `THIRD_PARTY_NOTICES.md`): they replace the 0107 kernels while the switch is on. Automatic when unset: on for DGX Spark (GB10) and NVIDIA Thor, off elsewhere. On the discrete SM120 cards (RTX 5090 class) the first token came 15% (4K) and 7% (16K) sooner, but the output moved by a mean KL of 0.068 and 0.060 against stock, past the floor, so they need the switch. `LLAMA_LOCALAI_GDN_NINFER=0` (`localai_gdn_ninfer:false`) runs the 0107 or autoregressive kernels, `LLAMA_LOCALAI_GDN_NINFER=1` (`localai_gdn_ninfer:true`) runs it on every NVIDIA GPU of compute capability 9.0 or higher (the kernels use `mbarrier.try_wait`). **Changes output: q, k and the value tile are BF16 in the tensor cores, the logits differ in the last bits and a greedy reply can differ.** Rules below. |
| `0134-cuda-prefill-framework.patch` | CUDA: the prefill framework. A registry of fused prompt kernels (fusion families) in new files `localai-pf-*.cu`, reached from about 30 lines of hooks in upstream files, and the activation image: a family can write the q8_1 MMQ input of the next quantized matmul next to its float output, and the matmul (dense or `MUL_MAT_ID`) reads it instead of quantizing again. Registers no family by itself. `LLAMA_LOCALAI_PREFILL_FUSION=0`, or the model option `localai_prefill_fusion:false`, turns all exact families off; `LLAMA_LOCALAI_PREFILL_FUSION=1`, or `localai_prefill_fusion:true`, turns them all on; unset runs the families marked for auto on NVIDIA GB10 and Thor. A family that changes numbers has its own variable and option. Rules below. |
| `0135-cuda-pf-rms-mul-q8.patch` | CUDA: the self-test family of 0134, `rms_mul_q8`: `RMS_NORM` then `MUL` read by full-MMQ matmuls writes the q8_1 image of its output in the same kernel. Bit-identical (test cases `PF_RMS_MUL_Q8` and `PF_RMS_MUL_Q8_EXACT`). Not marked for auto: it runs only with `localai_prefill_fusion:true` or `LLAMA_LOCALAI_PF_RMS_MUL_Q8=1`. |
| `0139-cuda-pf-shexp-tail.patch` | CUDA, prompt batches of 32 tokens or more of a mixture-of-experts model with a shared expert and a gate (Qwen3.5-MoE, Qwen4): the shared-expert tail `out = moe + shexp*sigmoid(g)` (`SIGMOID`, a broadcast `MUL`, `ADD`) runs as one kernel, without the two intermediate tensors. A prefill framework family (0134), bit-identical (test cases `PF_SHEXP_TAIL` and `PF_SHEXP_TAIL_EXACT`). Automatic on GB10 and Thor (faster in every round of an alternated A/B at 4K and 16K); follows `localai_prefill_fusion`; `LLAMA_LOCALAI_PF_SHEXP_TAIL=0/1` turns it off or on for one A/B run. |
| `0136-dflash2-tap-default.patch` | A DFlash2 drafter for Qwen4-35B-A3B that has no `dflash.target_feature_tap` key reads the attention input, as 0095 did, so the public drafters published before the key (`linsonkurian/Qwen4-35B-A3B-Dflash2-GGUF`) keep their acceptance. A GGUF with the key is read as upstream reads it. Switch: `LLAMA_LOCALAI_DFLASH_TAP=mean` (environment only) keeps the layer input. Drop when the public drafters carry the key. |
| `0137-skip-mixed-cpu-pin.patch` | Decode speed of a model that runs on the GPU with its token table in host memory: ggml-org/llama.cpp#34579 pins the mixed-batch embedding path to the CPU, which adds a CPU split and a copy to every decode step (Qwen4-35B-A3B on Jetson Thor: 7% to 8% of tg128). The patch skips the pin. `LLAMA_LOCALAI_MIXED_CPU_PIN=1` restores the upstream pin, env only. A server that switches between mixed and plain batches rebuilds the graph once at the switch. Drop it when upstream makes the pin free in decode. |
| `0138-idle-prompt-save.patch` | Server, every backend. When all slots are idle, save the finished prompt of each idle slot to the RAM prompt cache at once, instead of when the next task takes the slot (stock llama.cpp saves in front of that task's first ubatch: 28 ms for the 76 MiB state of Qwen4 on DGX Spark, 12 ms on Jetson Thor). The cache holds the same state, so the output is identical. On when unset. `LLAMA_LOCALAI_IDLE_SAVE=0` keeps the upstream order; it is a backend-only A/B switch with no model option. Rules below. |
| `0140-cuda-ssm-conv-hist-prefill.patch` | CUDA, NVIDIA SM80, SM120, SM121 and SM110. Fuse the prefill convolution of the rollback layout too. With drafting on (MTP), a recurrent layer keeps the history of its conv columns, and 0109 did not cover that layout: every prompt ubatch of a Qwen4 model ran an unfused concat, a copy, a transpose and the slow long-token convolution (about 4.5% of a 16,384-token prompt). The same tile kernel now reads the window from the history and stores the last columns back in place. Same arithmetic as 0109, so the output is identical. The switch of 0109 covers it; `LLAMA_LOCALAI_SSM_CONV_HIST=0` turns off only this layout, a backend-only A/B switch with no model option. Rules below. |
| `0141-moshi-kv-cache-include.patch` | Build fix: `src/models/moshi.cpp` does `new llama_kv_cache(...)` without including `llama-kv-cache.h`, so the file does not compile at the pin. One include line. Drop it when the pin has the include. |
| `0145-ckpt-hugepages.patch` | llama.cpp library, all hosts with Linux transparent huge pages set to `madvise`. Ask for huge pages (`madvise` with `MADV_HUGEPAGE`) on the host buffer of a state save before its first byte is written: the context checkpoint taken at the end of every prompt (two per request), the prompt-cache save and the idle save of 0138. The buffer is fresh and never touched, and with 4 KiB pages its first touch costs a page fault, or the pinning by `cudaHostRegister` of the batched copy, about 24 ms for the 63 MiB checkpoint of a Qwen4 prompt on NVIDIA GB10. The bytes of the state do not change, so the output is identical. Linux only and a hint only, and given only when the kernel has plenty of free huge pages (`/proc/buddyinfo`: after the buffer, at least 1 GiB and a quarter of the free memory): without free huge pages a huge-page fault waits for memory compaction and the save takes many times longer. `LLAMA_LOCALAI_CKPT_HUGEPAGES=0` turns it off, a backend-only A/B switch with no model option. Rules below. |
| `0146-cuda-int8-dense-wide.patch` | CUDA, dense projections of a prompt batch that 0122 leaves on MMQ: `attn_qkv`, `attn_gate`, `attn_k`, `attn_v`, the indexer `q_proj` and `k_proj`, and the shared expert (`ffn_gate_shexp`, `ffn_up_shexp`, `ffn_down_shexp`), block 8 or later, 128 or more columns. The same int8 W8A8 GEMM as 0122. Automatic when unset: on for Jetson Thor and GB10, off on every other GPU. `LLAMA_LOCALAI_INT8_DENSE_WIDE=1` (`localai_int8_dense_wide:true`) turns it on for every NVIDIA GPU from Ampere on, `LLAMA_LOCALAI_INT8_DENSE_WIDE=0` (`localai_int8_dense_wide:false`) turns it off; `LLAMA_LOCALAI_INT8_DENSE=0` still wins. **Changes the output (mean KL 0.039 at a 4K and 0.053 at a 16K context against the default output; a change of the batch size alone gives 0.040 and 0.053).** Rules below. |
| `0147-cuda-int8-dense-share-quant.patch` | CUDA, the int8 dense path of 0122 and 0146: a warp-per-token quantiser, the int8 image of an activation kept for the next matmul of the graph that reads the same tensor, a token tile of 64. The output is bit-identical to the output of 0122 and 0146 without it. `LLAMA_LOCALAI_INT8_DENSE_SHARE=0` quantises for every matmul, `LLAMA_LOCALAI_INT8_DENSE_BN=128` restores the 128 tile from 1024 tokens up, `LLAMA_LOCALAI_INT8_DENSE_QUANT=0` restores the block quantiser (all three for tests, not editor switches). Rules below. |
| `0149-cuda-nvfp4-mmvq-warp-per-row.patch` | CUDA, NVFP4 expert matmul of one token (`MUL_MAT_ID` with `ncols_dst` 1, fused gate/up included): one warp reads one row of an expert matrix, where the upstream block of two or four warps shares a row group, so the weight reads reach more of the memory bandwidth. The sum of every row is added in the same order, so the output is bit-identical. Rows of 2048 columns or less only. Automatic when unset: on for GB10 and Jetson Thor, upstream geometry on every other GPU, the RTX 5090 included. `LLAMA_LOCALAI_NVFP4_MMVQ_GEOM=1` (`localai_nvfp4_mmvq_geom:true`) forces it on, `LLAMA_LOCALAI_NVFP4_MMVQ_GEOM=0` (`localai_nvfp4_mmvq_geom:false`) restores the upstream geometry. Rules below. |
| `0150-cuda-mxfp4-gb10.patch` | Experimental CUDA single-token MXFP4 expert projections on GB10. Off by default. Enable with `LLAMA_LOCALAI_MXFP4_GB10=1` or `localai_mxfp4_gb10:true`. A different reduction order can change the output. |
| `0152-cuda-moe-groups-nvfp4-tile.patch` | CUDA, the full-MMQ tile of 0121: NVFP4 experts keep the upstream tile width for every token count. The 16 column tile cost 12% to 15% of the decode speed of MTP drafting with 8 streams (24 to 40 verify tokens a step) of Qwen4-35B-A3B NVFP4 on Jetson Thor, against stock llama.cpp. The tile width changes no bit of the result. No switch: `localai_moe_groups` still turns the rest of 0121 on and off. Rules below. |
| `0153-cuda-pdl-stage-column-cap.patch` | CUDA, the weight staging of 0014: a matmul stages its weights before the PDL wait only when dst has 4 columns or less (tokens of the step for `MUL_MAT_ID`). With 8 streams of plain decoding on Jetson Thor the staging cost 1.2% against stock llama.cpp; with 4 or fewer streams it gains or is neutral. The sums are unchanged, so the output is bit-identical. `LLAMA_LOCALAI_PDL_STAGE_MAX_COLS=0` removes the limit (backend-only A/B switch, no model option). Rules below. |
| `0154-cuda-softcap-relu-sqr-fusion.patch` | CUDA, the clamped squared ReLU of the Nemotron and NemoChonk expert layers, `relu(tanh(x/c)*c)^2`: the five graph nodes (`SCALE`, `TANH`, `SCALE`, `RELU`, `SQR`) run as one kernel with the same float operations in the same order, so the activation is read and written once, where the two older fusions (softcap, relu_sqr) did it twice. F32, contiguous, no reader of an inner value; otherwise the two older fusions run. The output is bit-identical. Automatic when unset: on for GB10 and Jetson Thor, the two older fusions on every other GPU. `LLAMA_LOCALAI_SOFTCAP_RELU_SQR=1` (`localai_softcap_relu_sqr:true`) runs it on every NVIDIA GPU, `LLAMA_LOCALAI_SOFTCAP_RELU_SQR=0` (`localai_softcap_relu_sqr:false`) runs the two older fusions; `LLAMA_LOCALAI_SOFTCAP_RELU_SQR_TRACE=1` prints one line per fused node (tests only). Rules below. |
| `0155-cuda-mmq-few-dense.patch` | CUDA, Jetson Thor, dense `MUL_MAT` of a decode step with 4 to 16 columns (decoding sequences, verify tokens), Q8_0 and Q6_K weights of 6 MiB or more: few-row MMQ first prefetches the src0 rows of its CUDA block into L2 in address order. Upstream compiles that prefetch into the GB10 device code only; a kernel flag runs it in the Thor (sm_110) device code. The sums and their order do not change, so the output is bit-identical. Q8_0 with up to 16 columns, Q6_K with up to 8 columns and rows of up to 4096 values; the other shapes measured slower or the same and keep the upstream code. On when unset, on Thor only; GB10 and every other GPU, the RTX 5090 included, are not changed. `LLAMA_LOCALAI_MMQ_FEW_DENSE=0` (`localai_mmq_few_dense:false`) runs the upstream kernel. Rules below. |
| `0156-cuda-mmq-few-short.patch` | CUDA, Jetson Thor and GB10, dense `MUL_MAT` with Q8_0 or Q6_K rows shorter than 2048 values (the output projection of an attention block with a narrow inner width, the down projection of a shared expert): few-row MMQ in the mode where each warp takes its own 16 rows, which upstream uses for `MUL_MAT_ID` only. Thor: from 4 columns (MMVQ ran up to 8 columns, MMQ above). GB10: from 9 columns (MMQ ran). Up to 24 columns. Not bit-identical to MMVQ or MMQ; within the `test-backend-ops` tolerance. Unset: on Thor only. `LLAMA_LOCALAI_MMQ_FEW_SHORT=1` (`localai_mmq_few_short:true`) runs it on Thor and GB10; `LLAMA_LOCALAI_MMQ_FEW_SHORT=0` (`localai_mmq_few_short:false`) runs the upstream kernels. Every other GPU, the RTX 5090 included, is not changed at any value. Rules below. |
| `0220-cuda-greedy-rows-one-to-eight.patch` | CUDA, plain greedy decode of 1 to 8 rows. Extends 0108: the device picks the token IDs for 1 to 8 rows (0108: 4 to 8) on every NVIDIA card from compute capability 8.0 (0108: 8.0 and 12.0 only), so one stream and the GB10 and Jetson Thor take it too. The reduction kernels are those of 0108. The switch of 0021 and 0108 (`LLAMA_LOCALAI_FAST_SAMPLE`) turns it off. `LLAMA_LOCALAI_GREEDY_ROWS_MIN` raises the lower bound of the row range, for A/B tests only (4 is the range of 0108, 9 turns the device IDs off). Rules below. |
| `0230-server-hostprof.patch` | Server loop and context, all hosts. Stage counters, off by default: `LLAMA_LOCALAI_HOSTPROF=1` prints, to stderr and for every 128 steps of the same row count, the average microseconds of the part of a decode step that the GPU waits for (the gap between the end of one step and the launch of the next, split into `pre_decode`, `post_decode`, the sampling, the token text, `process_token`, the partial result and the rest), the time of the launch and of the wait, the parts of `decode()` (batch and memory set-up, memory apply, graph reuse or rebuild, inputs, compute, tail), the number of steps that took the device token IDs or a backend sampler, and why the device IDs were refused. The counters live in `hostprof.h`. It changes no output; off, each hook is one branch on a static flag. Rules below. |
| `0231-context-sync-once.patch` | llama.cpp library, all backends. The getters of the outputs (`llama_get_logits_ith`, the sampled token, logits and probabilities, the embeddings) wait for the device once per decode instead of once per call. Each call used to synchronize every backend; a host sampler makes four or five calls per slot, so eight streams made about forty stream synchronizations per step. The context remembers that it is synchronized: `synchronize()` sets the flag and every graph compute clears it. The returned values do not change. `LLAMA_LOCALAI_SYNC_ONCE=0` restores the call on every getter (backend-only A/B switch, no model option). Rules below. |
| `0232-cuda-argmax-lowest-index.patch` | CUDA backend. The argmax kernel returns the lowest index when the largest values of a row are equal, as the CPU sampler does; before, the merge of lanes and warps made the winner depend on the layout. Rows without ties give the same index. No switch: it makes the device pick equal to the host pick. Found by the tie test of the backend sampling default (see 0220). |
| `0250-server-result-batch.patch` | Server loop, all hosts. The results that one decode step makes (a token of each running request, a final result) reach the reader threads together: `post_decode()` runs between `hold()` and `release()` of the result queue, so a step takes the queue lock once and wakes the readers once. Upstream takes the lock, scans the waiting IDs and wakes every reader for each result; with eight streams that is eight wake-ups of eight readers per step, and the readers that wake take the lock the next send needs. The results and their order do not change, and no result waits for the next decode. On by default: `localai_result_batch:false` or `LLAMA_LOCALAI_RESULT_BATCH=0` sends each result at once, as upstream does. Measured on Thor with Qwen4-35B-A3B NVFP4 (stage counters of 0230, two alternated rounds): the send stage of a step goes from 286-296 us to 15 us with eight streams and from 99-109 us to 8 us with four; with one stream it is 6 us and 3 us. Rules below. |
| `0251-server-yield-park.patch` | Server loop, all hosts. A decode runs inside `yield_to_queue()`, where a worker thread answers metrics and slot queries. At the end of the yield upstream wakes the worker and waits until it says it is done, also when the worker holds no task, which is nearly every step: two thread wake-ups in the gap between two steps. With the switch on, the loop thread waits only for a worker that holds a task; a worker that holds none leaves on its own under the queue lock, or serves the next yield when that one starts first. The tasks a yield serves and declines do not change. Off in the library: `LLAMA_LOCALAI_YIELD_PARK=1` turns it on and any other value keeps the upstream hand-over. The backend turns it on for a load whose GPUs share the memory of the CPU (GB10, Thor), where it is measured; `localai_yield_park:false` or `LLAMA_LOCALAI_YIELD_PARK=0` turns it off there, and `localai_yield_park:true` turns it on anywhere. A discrete card, Metal and a CPU load keep the upstream hand-over until they are measured. Measured with Qwen4-35B-A3B NVFP4 (stage counters of 0230): the part of the gap between two steps that no other stage owns (`other`) goes from 312-385 us to 12-56 us on GB10 at one, four and eight streams (three alternated rounds), and from 82-127 us to 50-75 us on Thor (two rounds). Rules below. |
| `0252-hostprof-context-marks.patch` | llama.cpp library, all hosts. Finer marks for the stage counters of 0230: with `LLAMA_LOCALAI_HOSTPROF=1` a `ctxsub` line follows each `ctxprof` line and splits the host stages of a decode call (argument checks, batch allocator, memory update, split into ubatches, prepare of the recurrent state and of the attention cache, output reserve, cells of the ubatch, the indexer cache with its pool layout and pool state, graph arena, reuse check, and the build and the launch of a call that rebuilt the graph). `LLAMA_LOCALAI_HOSTPROF_STEPS` sets the calls per printed line (128). It changes no output; off, each mark is one branch on a static flag. |
| `0253-memory-kpool-state-reuse.patch` | llama.cpp library, all backends; it acts on a model with a pooled indexer (the indexed hybrid memory of Qwen4). The pool state of a ubatch (which pools to compute again) lives in the batch context, which is new for every decode, so every decode allocated two work vectors, one of them with one entry per cell of the indexer cache, and cleared them: 384 KiB for a context of 98304 tokens, whatever the number of streams. An entry counts only when it equals the generation of the current ubatch, so the memory object keeps the vectors and the generation of the last batch context and the next one goes on from them. The pools a ubatch marks do not change. On by default: `localai_kpool_reuse:false` or `LLAMA_LOCALAI_KPOOL_REUSE=0` makes new vectors for every decode. Measured on Thor with Qwen4-35B-A3B NVFP4 at a context of 98304 tokens (stage counters of 0230 and 0252, two alternated rounds): the pool state mark goes from 102-109 us to 2-3 us per decode, and the `apply` stage with it from 117 us to 16 us with one stream and from 154 us to 48-53 us with eight. Rules below. |
| `0310-kv-pad-per-sequence.patch` | llama.cpp library, all backends and all hosts. Pad `n_kv` (attention mask width) and the k-pool count of the sparse-attention indexer by the number of decoding sequences, so the llama graph is not built again every 32 steps at 8 streams. Upstream pads `n_kv` to 256 cells and the pool count to 64 pools; each decoding sequence adds one cell (a quarter pool) a step, so 8 sequences cross a pad every 32 steps, and each crossing costs a direct step (+40 ms on a 55 ms step) and a capture step in ggml-cuda. The pads grow with the tokens of a decode ubatch (128 cells a token, a multiple of 256, at most 2048; pools in units of 64 to 1024, never above the pad of the reserved graph). One sequence, a prompt chunk (more than 64 tokens) and the graph reserve keep the upstream pads. Padded cells and pools are masked, so the sums are unchanged. On by default on a load whose GPUs share the memory of the CPU (GB10, Thor), where it was measured; the backend sets the variable to 0 on a discrete card, Metal and a CPU load (as for 0250 and 0253), which keep the upstream pads until they are measured there. `LLAMA_LOCALAI_KV_PAD=0` (`localai_kv_pad:false`) restores the upstream pads, `LLAMA_LOCALAI_KV_PAD=1` (`localai_kv_pad:true`) forces this patch's pads on any load, a number above 1 sets a fixed `n_kv` pad. Rules below. |
| `0311-mtp-wide.patch` | Server, all backends and all hosts; a load with native MTP in automatic mode, one decoding stream. Automatic mode (0017) picks between plain decoding, drafts of the ceiling and drafts of half the ceiling; on text that accepts little, both draft arms lose, plain decoding rests the drafter, and the drafter then needs 32 plain steps before it drafts again. With the switch on, the controller of `draft_policy.h` has a fourth arm, a draft of two tokens without the drafter's confidence cut (`mode_params::floor_len`), and the LocalAI server raises the MTP ceiling of automatic mode from 6 to 16 (`serving_policy.h`, `mtp_auto_ceiling`). The model verifies every draft token as before. Off in the library: `LLAMA_LOCALAI_MTP_WIDE=1` (`localai_mtp_wide:true`) turns it on and any other value keeps the three arms and the ceiling of 6. The backend turns it on for a load on NVIDIA Thor whose only drafter is the MTP head of the model file (no draft model file), where it is measured faster; a load with a separate MTP draft file (NemoChonk) was slower with it and keeps the ceiling of 6; `LLAMA_LOCALAI_MTP_WIDE=0` (`localai_mtp_wide:false`) turns it off there. `LLAMA_LOCALAI_MTP_CEILING` (1 to 32) sets the ceiling alone and `LLAMA_LOCALAI_SPEC_FLOOR` (1 to 3) the floor length alone, on any device; `spec_n_max` still wins over both. Rules below. |
| `0320-cuda-gdn-ninfer-heads.patch` | CUDA, `GATED_DELTA_NET` for prompts (64 tokens or more per sequence) of a model with whole q/k head groups and a head layout that 0107 and 0128 do not take (NemoChonk Nano: 24 q/k heads and 24 value heads, whose padded value heads, 64 live columns of 128, run through it too), which ran the kernel that goes one token at a time: the chunked kernels of 0128 run it, as they do not depend on the head counts. Automatic when unset: on for Jetson Thor and GB10 and off on every other GPU, the RTX 5090 included, and only where 0128 runs. `LLAMA_LOCALAI_GDN_HEADS=1` (`localai_gdn_heads:true`) runs it on every NVIDIA GPU where 0128 runs, `LLAMA_LOCALAI_GDN_HEADS=0` (`localai_gdn_heads:false`) keeps the one-token kernel. **Changes output: q, k and the value tile are BF16 in the tensor cores, as in 0128.** `LLAMA_LOCALAI_GDN_HEADS_TRACE` prints the layouts it takes. Rules below. |
| `0322-cuda-qkv-conv-in-place.patch` | CUDA, the short convolution of a recurrent layer whose input is a `CONCAT` of two or three projections (NemoChonk Nano: q, k and v), prompt batches of 64 tokens or more: a new kernel reads each projection where it is and does the conv state window, the store of the last columns, the convolution and the SiLU, with the arithmetic of `ssm_conv_state_f32`, so the output is bit-identical. `graph_optimize` moves the `CONCAT` nodes in front of the conv state and keeps the projections allocated until the SiLU. Automatic when unset: on for Jetson Thor and GB10 and off on every other GPU, the RTX 5090 included. `LLAMA_LOCALAI_QKV_CONV=1` (`localai_qkv_conv:true`) runs it on every CUDA GPU, `LLAMA_LOCALAI_QKV_CONV=0` (`localai_qkv_conv:false`) keeps the `CONCAT` copy. `LLAMA_LOCALAI_QKV_CONV_TRACE` is for debugging. Rules below. |
| `ggml-ext/core/localai-ext-switches.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch) and its first operation `localai.hc.pre`, CUDA, prompt processing (32 tokens or more) of qwen4exp (Qwen4) models whose hyper-connection mix has split `hc_*_down` and `hc_*_inject` tensors (the public NVFP4 file). The model builder emits one node for the norm, the down and inject matmuls, the silu, the gate and the stream mix, in place of the upstream nodes. Output equal to the upstream nodes on GB10 and Jetson Thor (the arithmetic of 0097 and 0117 and the matmul of the MMQ path). Automatic when unset: on for NVIDIA GB10 and Jetson Thor. `LLAMA_LOCALAI_EXT_HC_PRE=0` (`localai_ext_hc_pre:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_HC_PRE=1` (`localai_ext_hc_pre:true`) runs it on every NVIDIA GPU. Files with the merged `hc_*_down_inject` tensor keep 0097, 0116 and 0117 unless `LLAMA_LOCALAI_EXT_IMPL=hc.pre:new` asks for the new node. A second switch selects the kernel of the gate inside the node: the integer dot products run on the int8 tensor cores (MMA) in place of dp4a, with the same int32 block sums in the same order, so the output has the same bits. Automatic when unset: on for Jetson Thor, for batches of 1,024 tokens or more; GB10 keeps dp4a, which measured faster there. `LLAMA_LOCALAI_EXT_HC_GATE_MMA=0` (`localai_ext_hc_gate_mma:false`) keeps the dp4a kernel, `LLAMA_LOCALAI_EXT_HC_GATE_MMA=1` (`localai_ext_hc_gate_mma:true`) runs the tensor-core kernel for every batch on every NVIDIA GPU from Ampere on where the node runs. A third switch is the second operation, `localai.hc.post`: the update of the hyper-connection streams after a block (`DSV4_HC_POST` with its sigmoid) as one node whose kernel handles four values per thread, with the expression of the upstream kernel, so the output has the same bits. Automatic when unset: on for Jetson Thor. `LLAMA_LOCALAI_EXT_HC_POST=0` (`localai_ext_hc_post:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_HC_POST=1` (`localai_ext_hc_post:true`) runs it on every NVIDIA GPU where `localai.hc.pre` runs. A fourth switch changes the numerical output: the residual streams of a prompt batch stay in half precision (16 bits) between the operations of the extension that write and read them (`localai.hc.post` and `localai.hc.pre` for qwen4exp, `localai.sm.read` and `localai.sm.write` for nemochonk). Automatic when unset: on for Jetson Thor and NVIDIA GB10, where the change of the output is measured at the level of the changes already accepted. `LLAMA_LOCALAI_EXT_ROWS16=0` (`localai_ext_rows16:false`) keeps the F32 streams and the bits of the upstream graph, `LLAMA_LOCALAI_EXT_ROWS16=1` (`localai_ext_rows16:true`) is the same as unset; other GPUs keep the F32 streams. The Maximum level of the prompts row lists it. A fifth switch selects the third operation, `localai.moe.fp4`: the expert feed-forward of a prompt batch (256 tokens or more) of a model whose expert weights are NVFP4, as one node on the FP4 tensor cores (compute capability 12.0 and 12.1), in place of the upstream `MUL_MAT_ID` chain. It is a numerics variant: the activations are quantised to NVFP4 by the rule of the upstream path and the sums are made in another order, so the output changes (figures in the rules). It keeps a second copy of the expert weights on the device. Off when unset. `LLAMA_LOCALAI_EXT_MOE_FP4=1` (`localai_ext_moe_fp4:true`) runs it on NVIDIA GB10 when that copy needs at most half of the free memory; `LLAMA_LOCALAI_EXT_MOE_FP4=0` (`localai_ext_moe_fp4:false`) builds the upstream nodes. A switch for the MXFP4 form of the same node changes the output too: the routed experts of a model whose expert weights are MXFP4, with no gate and a squared ReLU (NemoChonk Nano), run in `localai.moe.fp4` on the FP4 tensor cores, with a second copy of the expert weights about as large as the weights. Automatic when unset: on for an NVIDIA GPU that shares the memory of the CPU, compute capability 12.0 or newer with the FP4 tensor-core instruction in the build (GB10), when the copy of all the MXFP4 layers fits in the free memory with 12 GiB to spare, else it stays off with a log line and the report row `off (memory)`; discrete cards are outside the Automatic rule. `LLAMA_LOCALAI_EXT_MOE_MXFP4=1` (`localai_ext_moe_mxfp4:true`) applies the same memory rule on every GPU with the FP4 tensor-core instruction (compute capability 12.0 and 12.1); `LLAMA_LOCALAI_EXT_MOE_MXFP4=0` (`localai_ext_moe_mxfp4:false`) builds the upstream nodes. Rules for the MXFP4 form below. A sixth switch selects a third kernel for the gate of `localai.hc.pre`: the same int8 tensor-core product and mix as the kernel of `localai_ext_hc_gate_mma`, pipelined (the inputs of the next 32 tokens are copied into shared memory while the tensor cores work on the current ones), with the same int32 block sums and float expressions in the same order, so the output has the same bits. Automatic when unset: on for Jetson Thor and NVIDIA GB10, for batches of 256 tokens or more. `LLAMA_LOCALAI_EXT_HC_GATE_TILE=0` (`localai_ext_hc_gate_tile:false`) keeps the kernel that `localai_ext_hc_gate_mma` chooses, `LLAMA_LOCALAI_EXT_HC_GATE_TILE=1` (`localai_ext_hc_gate_tile:true`) runs it for every batch on every NVIDIA GPU from Ampere on that has the shared memory for it, where the node runs. Rules below. |
| `ggml-ext/core/localai-ext-ffn-post.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch), its operations `localai.ffn.post` and `localai.moe.sum`, CUDA, prompt processing (32 tokens or more) of qwen4exp (Qwen4) layers where `localai.hc.post` runs. `build_moe_ffn` returns one `localai.moe.sum` node for the weighted sum of the routed experts, and `build_hc_combine` of the feed-forward block emits one `localai.ffn.post` node for that sum (or the output of `localai.moe.fp4`), the shared-expert tail and the stream update, so the sum and the output of the block are not written and read again. It computes the expressions of the upstream kernels in their order, so the output has the same bits. Automatic when unset: on for Jetson Thor and NVIDIA GB10. `LLAMA_LOCALAI_EXT_FFN_POST=0` (`localai_ext_ffn_post:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_FFN_POST=1` (`localai_ext_ffn_post:true`) runs it on every NVIDIA GPU where `localai.hc.post` runs. Rules below. |
| `ggml-ext/core/localai-ext-moe-few.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch), its operation `localai.moe.few`, CUDA, steps of 1 to 8 tokens (a decoding step, or the verification of up to 7 drafted tokens) of mixture-of-experts layers whose gate, up and down experts are NVFP4 with their scales (the public NVFP4 file of Qwen4-35B-A3B). `build_moe_ffn` emits one node for the routed experts in place of the five upstream kernels (the input to Q8_1, the gate/up/SwiGLU mat-vec, the hidden values to Q8_1, the down mat-vec, the weighted sum): three kernels, where a CUDA block reads and decodes the rows of an expert once for all the tokens of the step that use it. It computes the expressions of the upstream mat-vec kernels in their order, so the output has the same bits, and a token has the same bits in a step of 1 token and in a verification step. Automatic when unset: on for Jetson Thor (NVIDIA GB10 was not faster). `LLAMA_LOCALAI_EXT_MOE_FEW=0` (`localai_ext_moe_few:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_MOE_FEW=1` (`localai_ext_moe_few:true`) runs it on every NVIDIA GPU. Rules below. |
| `ggml-ext/core/localai-ext-hc-few.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch), its operation `localai.hc.few`, CUDA, steps of 1 to 16 tokens (a decoding step, or the verification of up to 15 drafted tokens) of the hyper-connection mix of Qwen4 with the split layout (the public NVFP4 file of Qwen4-35B-A3B). `build_hc_mix` (hook H3, the builder of `localai.hc.pre`) emits one node in place of the eleven upstream kernels of the mix: the norm, one q8_1 image of the normalised stream that the upstream matmul kernels of the down and inject weights both read, and up to 8 tokens one kernel for the scale, the SiLU, the gate product, the sigmoid and the mix of the streams. It computes the expressions of the upstream kernels in their order, so the output has the same bits at every width. Automatic when unset: on for NVIDIA GB10 and Jetson Thor. `LLAMA_LOCALAI_EXT_HC_FEW=0` (`localai_ext_hc_few:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_HC_FEW=1` (`localai_ext_hc_few:true`) runs it on every NVIDIA GPU. Rules below. |
| `ggml-ext/core/localai-ext-hc-few-pair.h` | The ggml extension, the pair of `localai.hc.few`: where the down and inject matmuls of the node take few-row MMQ (3 tokens and more on GB10, 4 and more on Jetson Thor), one launch of `ggml_cuda_mul_mat_q_few_pair` (0341) runs both on the one image of the node. The output is bit-identical. Automatic when unset: on for NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (GB10, Jetson Thor; `localai_dev::auto_ext_hc_few_pair`). `LLAMA_LOCALAI_EXT_HC_FEW_PAIR=0` (`localai_ext_hc_few_pair:false`) keeps two launches, `LLAMA_LOCALAI_EXT_HC_FEW_PAIR=1` (`localai_ext_hc_few_pair:true`) runs the pair on every NVIDIA GPU that runs the node. Rules in the section of `localai.hc.few`. |
| `ggml-ext/core/localai-ext-q8-few.h` | The ggml extension, one q8_1 image of an activation for the matmuls of a short step (1 to 16 columns) that read it (`cuda/localai-ext-q8-few.cu`, hook H13 in `mmvq.cu`, `mmq-few.cu` and `ggml-cuda.cu`): the first mat-vec or few-row MMQ of a step that quantises a tensor keeps the image in one of 4 slots of the context, and the next matmuls of the same graph that read the same tensor, with the same shape and layout, take it. The output is bit-identical. Jetson Thor, with `localai_ext_hc_few_tr` on, two rounds: 1, 2, 3, 4 and 8 tokens 0.8%, 0.4% to 0.5%, 0.1% to 0.3%, 0.0% to 0.7% and 0.4% faster. Switch `LLAMA_LOCALAI_EXT_Q8_FEW`, `localai_ext_q8_few`: unset Automatic, on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (`auto_ext_q8_few` in `device_rules.h`); `LLAMA_LOCALAI_EXT_Q8_FEW=1` or `localai_ext_q8_few:true` on every NVIDIA GPU, `LLAMA_LOCALAI_EXT_Q8_FEW=0` or `localai_ext_q8_few:false` the upstream path. |
| `ggml-ext/core/localai-ext-hc-few-tr.h` | The ggml extension, the gate kernel of `localai.hc.few` with the 4 x T warp sums of a warp reduced together (`localai_ext_hc_few_gate_tr` in `cuda/localai-ext-hc-few.cu`): at each of the 5 XOR steps of `warp_reduce_sum` a lane keeps half of its values and sends the other half, so each value is the same tree of additions. The output is bit-identical. Jetson Thor, two rounds: 3, 4 and 8 tokens 1.3% to 1.5%, 1.7% to 3.6% and 4.4% to 4.9% faster; 1 and 2 tokens inside the noise of the harness. NVIDIA GB10 (SM 2,190 MHz) with `localai_ext_q8_few`, two rounds: 1, 2, 4 and 8 tokens 0.5% to 0.7%, 0.9% to 1.3%, 0.8% to 1.3% and 1.7% to 2.2% faster; served, 1, 4 and 8 streams with drafting off 0.5%, 0.6% and 1.8% faster per stream, every burst faster. Switch `LLAMA_LOCALAI_EXT_HC_FEW_TR`, `localai_ext_hc_few_tr`: unset Automatic, on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (`auto_ext_hc_few_tr` in `device_rules.h`); `LLAMA_LOCALAI_EXT_HC_FEW_TR=1` or `localai_ext_hc_few_tr:true` on every NVIDIA GPU, `LLAMA_LOCALAI_EXT_HC_FEW_TR=0` or `localai_ext_hc_few_tr:false` the upstream path. |
| `ggml-ext/core/localai-ext-moe-down.h` | The ggml extension, its operation `localai.moe.down`, CUDA, prompt batches that the MMQ path of `MUL_MAT_ID` takes (more than 8 tokens, and more than few-row MMQ takes): the squared ReLU (soft-capped or not) of the routed experts of a block without a gate and their down product, as one node (`cuda/localai-ext-moe-down.cu`, the builder `localai_ext_build_moe_down`, hook H16 in `llama-graph.cpp` and `mmq.cu`). The product is the upstream MMQ code; its quantiser applies the activation as it reads the up product, so the activated rows are never written. The output has the same bits. Automatic when unset: the rule `auto_ext_moe_down` of `device_rules.h`. `LLAMA_LOCALAI_EXT_MOE_DOWN=0` (`localai_ext_moe_down:false`) keeps the upstream nodes, `LLAMA_LOCALAI_EXT_MOE_DOWN=1` (`localai_ext_moe_down:true`) runs it on every NVIDIA GPU. Rules below. |
| `ggml-ext/core/localai-ext-moe-half.h` | The ggml extension, half a warp per row in the MUL_MAT_ID mat-vec of 2 to 8 tokens (`localai_ext_mul_mat_vec_q_moe_half` in `cuda/localai-ext-moe-half.cuh`, switch in `cuda/localai-ext-moe-half.cu`, hook H16 in `mmvq.cu`): `mul_mat_vec_q_moe` gives each row a warp of 32 lanes, and a row that half a warp reads in one pass (the expert down projection of Qwen4, K = 512, 8 NVFP4 blocks) left lanes 16 to 31 adding zeros. The two halves of a warp now take their own rows, 4 rows a block, with the lane mapping of the first half and a reduction over 16 lanes. The output is bit-identical (the upstream lanes 16 to 31 add 0.0f). NVIDIA GB10 (SM 2,190 MHz), two rounds against the switch off: 2, 3, 4, 6 and 8 tokens 1.0% to 1.6%, 0.9% to 1.5%, 1.8% to 2.2%, 2.9% to 3.5% and 4.1% to 4.6% faster; 4, 8 and 2 sequences of 1, 1 and 4 tokens 0.7% to 0.8%, 0.8% to 1.4% and 2.1% to 2.5% faster; 4 sequences of 4 tokens (MMQ, not this kernel) and 1 token unchanged. Jetson Thor with `localai_ext_moe_few` off, two rounds: 2, 3, 4 and 8 tokens 6.2%, 15%, 8.6% and 13% faster; 4 and 8 sequences of 1 token 9% and 13% faster; 1 token unchanged (another kernel). Switch `LLAMA_LOCALAI_EXT_MOE_HALF`, `localai_ext_moe_half`: unset Automatic, on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (`auto_ext_moe_half` in `device_rules.h`); `LLAMA_LOCALAI_EXT_MOE_HALF=1` or `localai_ext_moe_half:true` on every NVIDIA GPU, `LLAMA_LOCALAI_EXT_MOE_HALF=0` or `localai_ext_moe_half:false` the upstream kernel. |
| `ggml-ext/core/localai-ext-moe-tiles.h` | The ggml extension, persistent blocks over the expert tiles in use in the MUL_MAT_ID matmul of 9 to 32 tokens over NVFP4 experts (`localai_ext_moe_tiles` in `cuda/localai-ext-moe-tiles.cuh`, switch in `cuda/localai-ext-moe-tiles.cu`, hook H18 in `mmq.cu`, CUDA only): with few tokens the ids path of `mul_mat_q` has tiles of 8 columns and one tile slot per (token, expert) pair, so a step of 16 tokens launches 128 slots times the row tiles while 45 to 70 slots hold an expert; the other blocks start, read the tile list and return. The kernel launches at most 2 blocks per streaming multiprocessor. Each block makes one bit per slot in use (one ballot per warp) and takes every n-th (slot, row tile) pair. A tile is computed with the statements of `mul_mat_q_process_tile` (the same weight and activation tiles in shared memory, the upstream `vec_dot` in the same order from a zero sum, the upstream write-back), so the result is bit-identical; `check-hooks.sh` names the upstream lines the kernel repeats. With FP4 activations the weight tile is filled with `cp.async` copies of the same words to the same places, waited for once per step of K. A block gives the L2 cache a hint for the weights of its next step of K, or of the first step of its next tile. Exactness: the hash of the logits of every step is equal with the switch at 0 and at 1 (GB10: 30 of 30 windows in each of 2 rounds; RTX 5090: FP4 and 8-bit activations); op tests `LOCALAI_MOE_TILES` in `test-backend-ops`. GB10 (SM clock capped at 2,197 MHz), Qwen4-35B-A3B NVFP4: a step of 12 to 32 rows 4.6% to 8.3% faster in 2 rounds (4 sequences of 4 rows 47.06 to 44.27 ms); served drafted decode in 3 alternated rounds, 4 streams 3.5% to 8.8% faster, 8 streams 4.1% to 7.5% faster, 1 stream (4 rows, other kernels) within 1.0% both ways; decode without drafts unchanged. RTX 5090: 0.5% to 2.4% slower with FP4 activations, so a discrete card is outside the rule. The first GB10 numbers were measured with the kernel parameters set at run time, before the final version with fixed constants. The landed code (`d43e23cac8`) was then checked on a GB10 with one job: 30 of 30 logit hashes equal with the switch on and off, and drafted decode 3.2% to 12.9% faster at 4 streams and 3.3% to 9.8% faster at 8 streams in every round. One stream was within noise (the docs prompt read 5.1% and 1.7% slower in two of three rounds and equal in the third). The final code also ran on an RTX 5090 (equal hashes, op tests pass). Not measured on Jetson Thor (Auto stays off there until one job measures it). Automatic: NVIDIA with shared memory at compute capability 12.0 or newer (`auto_ext_moe_tiles` in `device_rules.h`). `LLAMA_LOCALAI_EXT_MOE_TILES=0` or `localai_ext_moe_tiles:false` keeps the upstream launch; `LLAMA_LOCALAI_EXT_MOE_TILES=1` or `localai_ext_moe_tiles:true` runs the kernel on every NVIDIA GPU. The ideas (persistent blocks over a list of the work in use, weights brought ahead of their use) are also in the expert kernels of other engines; no code of them is used. |
| `ggml-ext/core/localai-ext-head-screen.h` | The ggml extension, a screen of the output head for decoding steps whose logits only feed the device greedy pick (`localai.head.screen`, builder `builder/localai-ext-head-screen.cpp`, CUDA in `cuda/localai-ext-head-screen.cu`, CPU reference in `cpu/localai-ext-cpu-head-screen.cpp`, hook H19 in `llama-graph.h`, `llama-graph.cpp`, `llama-context.h`, `llama-context.cpp` and `qwen4exp.cpp`). `llama_context::decode` marks a step that takes the greedy-rows path of 0108 and 0220 (a greedy request with no sampler that reads the logits, 1 to 8 ordered rows, one device, no embeddings); the mark is a field of the graph parameters and of the reuse key, so a step that needs real logits never runs this graph. At load the CUDA side splits the Q8_0 head into planes: the high 5 bits (or 6 bits with `LLAMA_LOCALAI_EXT_HEAD_SCREEN_BITS=6`) of each stored value and the scale of each block. No value is rounded again: a stored value q is 2^s h + l with 0 <= l < 2^s, so the dot product of a row is bounded from both sides by the dot product of h and the sum of the positive and negative input values. The screen reads the planes (1,408 bytes per row in place of 2,176), takes the largest lower bound of each column and keeps every row whose upper bound is not below it (with a margin of 127/4096 of the bound for the rounding of the float sums). The kept rows are computed with the arithmetic of the upstream `mul_mat_vec_q` for Q8_0 (the same blocks per thread, the same warp count, the same reduction; `check-hooks.sh` names the upstream lines), the other rows are minus infinity. The largest value of each column, and every row tied with it, has the bits of the upstream head, so the token the device or the host picks is the same. At load a check runs the screen and the exact pass on random input against the upstream kernel for each width: a width whose bits differ, or whose bounds do not hold every value, keeps the upstream head. Memory: 350 MB of device memory for the head of Qwen4-35B-A3B (248,320 rows by 2,048), 413 MB with 6 bits; the planes are made only when the free memory exceeds them by 1 GiB, else the upstream head runs. The list of kept rows has room for every row, so a step with many kept rows is slower, never wrong. Without `localai_ext_head_screen_rows` only steps of 1 row are screened: the screen of a warp per row is slower than the upstream head at 2 and 3 rows (3.1 and 4.4 ms against 2.2 ms in the op benchmark on Jetson Thor); the op tests force the node for every width. A step with a drafter loaded does not take the greedy-rows path. Exactness: op tests `LOCALAI_HEAD_SCREEN_EXACT` in `test-backend-ops`; `LLAMA_LOCALAI_EXT_HEAD_SCREEN_CHECK=1` also runs the full head in each step and counts the values that differ. Measured on Jetson Thor (Qwen4-35B-A3B NVFP4, Q8_0 head, plain greedy decode, 256 steps, 2 alternated rounds, no clock cap): 1 stream 18.15 ms to 17.15 ms per step with 5 bits (0.98 and 1.04 ms, about 5.5% faster), 0.46 ms with 6 bits; 4 and 8 streams are not screened and are unchanged (within 0.1 ms); a 4-row verify step is unchanged. Op benchmark, 1 column: 1.5 to 1.9 ms against 2.4 ms for the upstream head. The tokens are the same in every cell, and the check counted 0 differing values over 96 steps, with 34.5 kept rows per step on average (most 474). Automatic: NVIDIA with shared memory at compute capability 11.0 or newer (`auto_ext_head_screen` in `device_rules.h`). A discrete card also reads fewer bytes, but the planes take memory of the card and the kernel was not measured there, so it is outside the rule. `LLAMA_LOCALAI_EXT_HEAD_SCREEN=0` or `localai_ext_head_screen:false` keeps the upstream head; `LLAMA_LOCALAI_EXT_HEAD_SCREEN=1` or `localai_ext_head_screen:true` uses the screen on every NVIDIA GPU of compute capability 8.0 or newer. Steps of 2 to 8 rows (several greedy requests decoding together, the verify rows of speculative decoding with MTP) are screened only with `LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS` (option `localai_ext_head_screen_rows`, needs `localai_ext_head_screen`): a tensor-core screen (one warp per tile of 16 head rows, one int8 MMA per block of 32 values for all columns, the planes staged through shared memory) bounds every logit, only the tiles of 16 rows that can hold the largest value are computed in full with the sums of the upstream kernel of that width (the mat-vec at 2 and 3 rows, the few-row matmul of 0155 at 4 to 8 rows), so the greedy tokens are the same (bit-identical), and the greedy requests keep the device greedy pick in place of backend sampling. At load each width of 2 or more is also timed: the screen pass must take at most 85% of the time of the upstream head of that width on the device, else the width keeps the upstream head. Measured on Jetson Thor (Qwen4-35B-A3B NVFP4, Q8_0 head, 2 boots each way in the order off, on, on, off, tokens per second per stream): plain greedy decode, 1 stream, 54.62 to 56.96 (documents, 4.3% faster) and 55.28 to 57.22 (structured text, 3.5% faster); 8 streams 23.61 to 24.22 (2.6% faster) and 22.39 to 22.96 (2.5% faster); MTP, 1 stream, 82.56 to 84.01 (1.8% faster) and 100.49 to 104.21 (3.7% faster); DFlash2 level (it keeps its own path). Op benchmark against the upstream head: 1.63 ms against 2.23 ms at 2 rows, 1.96 against 2.22 at 3 rows, 2.04 against 2.06 at 4 rows. The check counted 0 differing values over 3078 plain steps, 2762 steps of 1 and 8 streams and 1012 MTP steps, and 24 greedy prompts gave the same text. Automatic: the same rule as `localai_ext_head_screen` (NVIDIA with shared memory at compute capability 11.0 or newer; off on discrete cards). `LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS=0` or `localai_ext_head_screen_rows:false` keeps the full head for these steps; `LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS=1` or `localai_ext_head_screen_rows:true` turns it on. The idea of a screen of the head over a coarse copy of the weights is from the int8 head screen of Basalt (MIT) and the head screen of gufo (MIT); no code of either is used. |
| `ggml-ext/core/localai-ext-gdn.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch), its operation `localai.gdn`, CUDA (sm_90 and newer), prompt batches of 512 to 16384 tokens and up to 4 sequences of the gated delta net layers of Qwen4 (16 q/k heads and 32 value heads of 128, a convolution of width 4). `build_layer_attn_linear` of qwen4exp (hook H12) emits one node in place of the convolution with its window and store (0109), the SiLU, the two L2 norms of q and k and `GATED_DELTA_NET` (0128): one kernel reads the raw qkv rows once and writes the BF16 q/k packets, the gates and solves of the chunks and the value rows as BF16, then the recurrence of 0128 reads them. The F32 output of the convolution and of the norms is never written. Each value has the expressions of the kernel it replaces, in the same order, so the output and both states have the same bits as the upstream nodes where those run the kernels of 0109 and 0128. Automatic when unset: on for NVIDIA GB10 and Jetson Thor while 0109 and 0128 are on there. `LLAMA_LOCALAI_EXT_GDN=0` (`localai_ext_gdn:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_GDN=1` (`localai_ext_gdn:true`) runs it on every NVIDIA GPU of compute capability 9.0 or newer. With a drafter loaded (`localai_ext_gdn_replay`, `ggml-ext/builder/localai-ext-gdn.cpp`): in a context that takes back drafted tokens by replay (`rs_replay`: the target of MTP, a draft model or n-gram drafting). Such a context keeps the inputs of short batches so that it can replay them, and its conv history has another layout, so the node was never used there and a prompt with a drafter loaded ran the separate kernels. A prompt batch that replays no kept token and is too long to be kept itself now runs the node: its window is the first three columns of the history (a transposed copy of 3 x 8192 floats per sequence), its new window goes to a scratch copy, and the last three raw columns go to the history, the values the replay graph commits for such a batch. A guard input refuses the reuse of that graph for a batch that replays tokens. The values are those of the replay graph, so the output does not change. On by default where `localai.gdn` runs: `localai_ext_gdn_replay:false` or `LLAMA_LOCALAI_EXT_GDN_REPLAY=0` keeps the separate kernels in such a context. Rules below. |
| `ggml-ext/core/localai-ext-hc-link.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch), the linked form of `localai.hc.post` and `localai.ffn.post`, CUDA, prompt batches of 32 tokens or more of qwen4exp where `localai.hc.pre` runs. The node that writes the hyper-connection streams after a block also computes the RMS norm of each stream row, the 8-bit image (q8_1, the MMQ layout) and the row scales that the next `localai.hc.pre` reads, in one buffer that the allocator owns; the next mix takes that node as an extra source and skips its quantise kernel, so the streams are not read again for the norm. Each value has the expressions of the kernels it replaces, so the output has the same bits. Automatic when unset: on for NVIDIA GPUs that share memory with the CPU, compute capability 11.0 or newer (`auto_ext_hc_link`). `LLAMA_LOCALAI_EXT_HC_LINK=0` (`localai_ext_hc_link:false`) keeps the quantise kernel in the mix, `LLAMA_LOCALAI_EXT_HC_LINK=1` (`localai_ext_hc_link:true`) runs it on every NVIDIA GPU. Rules below. |
| `ggml-ext/core/localai-ext-qsa.h` | The ggml extension (`ggml-ext/`, our own source files, not a patch), its operations `localai.qsa.pick` and `localai.qsa.mask`, CUDA, the block selection of the sparse attention of a qwen4exp (Qwen4) prompt batch. `build_qsa_mask` (hook H13) emits one node for the top-k of the block scores and the cell lists of the groups of 8 tokens, and one node for the mask of each token over its group's list, in place of `ggml_top_k` and the two `ggml_internal_top_k_rows` nodes. The selected blocks are those of the upstream radix select, ties included, so the output has the same bits; the node refuses the shapes where upstream sorts. Automatic when unset: the rule `auto_ext_qsa_pick` of `device_rules.h`, NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (GB10 and Jetson Thor). `LLAMA_LOCALAI_EXT_QSA_PICK=0` (`localai_ext_qsa_pick:false`) builds the upstream nodes, `LLAMA_LOCALAI_EXT_QSA_PICK=1` (`localai_ext_qsa_pick:true`) runs them on every NVIDIA GPU. Rules below. |
| `ggml-ext/core/localai-ext-qsa-score.h` | The ggml extension, its operation `localai.qsa.score`, CUDA: the lightning indexer scores of a qwen4exp prompt batch of 8 tokens or more (4 heads of 128, hook H14), 128 blocks against 32 tokens per CUDA block, with the tiles that the causal mask hides skipped. It computes the expressions of the upstream tile kernel in their order, so the output has the same bits. Automatic when unset: the rule `auto_ext_qsa_score` of `device_rules.h`, the device class of `localai.qsa.pick`. `LLAMA_LOCALAI_EXT_QSA_SCORE=0` (`localai_ext_qsa_score:false`) keeps the upstream kernel, `LLAMA_LOCALAI_EXT_QSA_SCORE=1` (`localai_ext_qsa_score:true`) runs it on every NVIDIA GPU. Rules below. |
| `ggml-ext/core/localai-ext-qsa-kv-max.h` | The ggml extension, the end of the mask of `localai.qsa.mask`: past the last tile that a token of the group sees the mask is -inf without a read of the list bytes, and flash attention over the row lists takes its `KV_max` from the pick buffer in place of scanning the mask (hook H15 in `fattn-common.cuh`). The attention reads the same tiles, so the output has the same bits. Automatic when unset: the rule `auto_ext_qsa_kv_max` of `device_rules.h`, the device class of `localai.qsa.pick`, and only where `localai.qsa.pick` runs. `LLAMA_LOCALAI_EXT_QSA_KV_MAX=0` (`localai_ext_qsa_kv_max:false`) writes and scans the whole mask, `LLAMA_LOCALAI_EXT_QSA_KV_MAX=1` (`localai_ext_qsa_kv_max:true`) runs it on every NVIDIA GPU that runs `localai.qsa.pick`. Rules below. |
| `0325-gguf-split-readers.patch` | `common/`, all backends and all hosts. Every reader of tensor headers opens all shards of a split GGUF (`gguf_shards.h`): the expert facts of the MoE streaming fit (0083), the resident expert check (0110) and the MTP head detection of a draft model. `params.model.get_paths()` lists only the first shard of a model that is loaded by its name. Unit test `gguf_shards_check`. |
| `0326-moe-fit-tiers-placement.patch` | `common/`, all backends. When the MoE cache that the fit reserved itself (not the user) and the host tier do not fit next to the experts on the GPU, the streaming fit (0083) fits the placement again with the shortfall added to the margin. The rule is `tiers_over` in `moe_stream_policy.h` (unit tested). A cache size set by the user is not changed. |
| `0327-cuda-gdn-close-split.patch` | CUDA, the close of a gated delta net layer (`RMS_NORM`, `MUL`, `SIGMOID` of the gate, `MUL`, the `MUL_MAT` of `ssm_out`) in a file that keeps `attn_gate` as a tensor of its own (the public NVFP4 file of Qwen4-35B-A3B), prompt batches: `graph_optimize` moves the norm next to the gate so that the fusion of 0125 matches, and when `ssm_out` takes the int8 path of 0122 one kernel writes the int8 image and the per-token scales of that path. The output is bit-identical. Automatic when unset: on for Jetson Thor and GB10, off elsewhere; needs 0125 on. `LLAMA_LOCALAI_GDN_CLOSE_SPLIT=1` (`localai_gdn_close_split:true`) turns it on for every NVIDIA GPU, `LLAMA_LOCALAI_GDN_CLOSE_SPLIT=0` (`localai_gdn_close_split:false`) turns it off. Rules below. |
| `0328-cuda-ptq1_0.patch` | Carry of ggml-org/llama.cpp#29676: PTQ1_0, the packed base-3 ternary type of the Bonsai models (128 weights in 28 bytes), on CUDA: `GET_ROWS`, the conversion to F32 and F16, MMQ, and a mat-vec kernel of its own for up to 8 columns. Without it a PTQ1_0 matrix runs on the CPU. HIP and MUSA keep the generic kernels. No switch. **Drop it when the pin contains #29676**; 0333 and 0334 then need a rebase. Rules below. |
| `0329-x86-ptq1_0-vec-dot.patch` | Carry of ggml-org/llama.cpp#35395: the CPU dot product of PTQ1_0 on x86. **Drop it when the pin contains #35395.** |
| `0330-arm-ptq1_0-vec-dot.patch` | Carry of ggml-org/llama.cpp#35410: the CPU dot product of PTQ1_0 on Arm. **Drop it when the pin contains #35410.** |
| `0331-ternary-load.patch` | All backends. Reads the type PQ2_0 (id 142) of the PrismML files, also from the first ternary files that store it under the id of Q2_0, and keeps ternary weights in the type the devices of the load run best: PTQ1_0 on integrated NVIDIA GPUs, Q2_0 on other GPUs, PQ2_0 when no GPU takes part. The conversion does not change a value. `LLAMA_LOCALAI_TERNARY_TYPE` (environment only: `auto`, `ptq1_0`, `pq2_0`, `q2_0`, `file`) picks the type. Files without a ternary tensor load as before. Rules below. |
| `0332-cpu-pq2_0-q1_0-repack.patch` | CPU. A dot product for PQ2_0 and repacked rows on AVX2, AVX-512 VNNI and NEON; the same repacked rows for Q1_0 on x86. No switch: `--no-repack` turns repacked rows off. Rules below. |
| `0333-cuda-q1_0-mmvq.patch` | CUDA, matrix-vector products (up to 8 columns) of Q1_0 weights, one bit per weight: they run on the kernel of 0328. **Changes the last bits of the output**: the partial sums of a row are added in another order. It also makes a fused norm skip the q8_1 copy for matmuls that run on this kernel, PTQ1_0 included. Automatic when unset: on for integrated NVIDIA GPUs, off on discrete ones. `LLAMA_LOCALAI_Q1_MMVQ=1` (`localai_q1_mmvq:true`) turns it on for every NVIDIA GPU from Turing on, `LLAMA_LOCALAI_Q1_MMVQ=0` (`localai_q1_mmvq:false`) restores the upstream kernel. Rules below. |
| `0334-cuda-ptq1_0-one-column.patch` | CUDA, the kernel of 0328 with one column (plain decoding): all loads of the weight blocks and activations of an item are issued before the arithmetic. No switch. Rules below. |
| `0335-metal-ternary-mv.patch` | Metal. PTQ1_0 products (`MUL_MAT`; `MUL_MAT_ID` and `GET_ROWS` stay on the CPU), and a faster mat-vec kernel for Q2_0 with one row. With it 0331 keeps a PTQ1_0 file as it is on Apple GPUs. No switch. **Drop the PTQ1_0 part when the pin has Metal kernels for the type.** Rules below. |
| `0336-cuda-ptq1_0-prefill.patch` | CUDA, prompt processing of PTQ1_0 weights: a matmul kernel for tiles of 128 columns. The output keeps every bit. Automatic when unset: on for the GB10 and Jetson Thor. `LLAMA_LOCALAI_PTQ1_J128=1` turns it on for every NVIDIA GPU with sm_90 or newer, `=0` turns it off (environment only). Rules below. |
| `0337-cuda-hadamard-q8.patch` | CUDA, the Bonsai 2 models: the Hadamard rotation in front of the matmuls writes their quantized activations in one kernel, in the prompt and in decode. A family of the framework of 0134; the output keeps every bit. `LLAMA_LOCALAI_PREFILL_FUSION` (auto: GB10 and Jetson Thor), `LLAMA_LOCALAI_PF_HADAMARD_Q8` for this family alone. Rules below. |
| `0338-cuda-gb10-async-y.patch` | CUDA on the GB10 only: prompt processing of Q1_0 and Q2_0 weights loads the next activation tile while the first one is in use. The output keeps every bit. No switch. Rules below. |
| `0339-cuda-glu-q8.patch` | CUDA, prompt processing with 1-bit and ternary weights in models without a rotation: the SwiGLU writes the quantized activations of the matmul that follows. A family of the framework of 0134; the output keeps every bit. `LLAMA_LOCALAI_PREFILL_FUSION` (auto: GB10 and Jetson Thor), `LLAMA_LOCALAI_PF_GLU_Q8` for this family alone. Rules below. |
| `0340-server-prompt-cache-resize.patch` | `tools/server/`. `set_prompt_cache_limit()` sets the size limit of the RAM prompt cache after `load_model()` and resizes the write queue of the disk tier with it (`set_queue_limit()`, `prompt_cache_policy::resized_limit` and `resized_queue_limit`); the size limit of the disk tier (`prompt_cache_disk_max_size_mib`) does not change. `has_prompt_cache()` says whether the cache is on. `grpc-server.cpp` calls it once after the load when the model file sets no `cache_ram` and no `--cache-ram`, with the size from `prompt_cache_policy::plan_cache_ram` (free host memory after the load, the memory kind and, with paged serving, the floor of the RAM stash). `LOCALAI_HAS_PROMPT_CACHE_RESIZE` (a `prepare.sh` probe) keeps forks without it on llama.cpp's 8192 MiB. See "Disk prompt cache" below. |
| `0341-cuda-mmq-few-pair.patch` | CUDA, few-row MMQ: `ggml_cuda_mul_mat_q_few_pair`, two Q8_0 matrices with the same rows (the down and inject projections of the hyper-connection mix of Qwen4) in one launch on one q8_1 image. The blocks past the rows of the first matrix read the second one; each row has the bits of the launch of its own matrix. Only the ggml extension calls it (`localai.hc.few`, switch `localai_ext_hc_few_pair`); the patch has no switch and changes nothing by itself. HIP and MUSA return false. Rules in the section of `localai.hc.few`. |
| `0342-cuda-int8-dense-band.patch` | CUDA, the int8 GEMM of 0122, prompt batches whose int8 image of the activation (tokens x K bytes) is larger than 0.55 of the L2 cache of the device: the grid takes the tokens in bands that fit in a third of L2, and each band walks every weight tile before the next band starts, so the activation is read from L2 and not again from memory for every weight tile. The L2 size is read from the device at run time. Below that size the grid keeps the order of 0122. The output is bit-identical. Automatic when unset: on for every NVIDIA GPU where 0122 runs. `LLAMA_LOCALAI_INT8_DENSE_BAND=1` (`localai_int8_dense_band:true`) turns it on, `LLAMA_LOCALAI_INT8_DENSE_BAND=0` (`localai_int8_dense_band:false`) turns it off. Rules below. |
| `0343-nemochonk-sparse-fa.patch` | Pass the 2048-entry NemoChonk indexer bound to Flash Attention. The backend chooses the kernel. See the checks below. |
| `0344-prompt-sweep.patch` | `common/`, `tools/server/`, DeepSeek V4.1 with a MoE cache: after the memory fit the logical batch grows to 16384 tokens, the micro-batch stays. llama.cpp skips the layers after the last K/V source layer in every micro-batch of a call but the last, and one micro-batch per call left nothing to skip. A request that is alone gets the long call. Same output: the checkpoint cuts near the end of a prompt stay where the short batch puts them. On by default. `LLAMA_LOCALAI_PROMPT_SWEEP=0`, or the model option `localai_prompt_sweep:false`, keeps one micro-batch per call; a number sets the size. The sizes are in `prompt_sweep.h` (unit test `prompt_sweep_test.cpp`). Rules below. |
| `0346-cuda-gb10-indexer-prefill.patch` | CUDA GB10 Lightning Indexer reuses a key tile across 16 tokens for long 512-token batches. See the dispatch and numerical checks below. |
| `0347-cuda-gb10-top-k.patch` | Bound the score working set for wide GB10 radix Top-K batches. See the chunk and selection checks below. |
| `0350-mtp-prompt-lite.patch` | llama.cpp library, all backends; a model with an MTP head drafting (Qwen4, NemoChonk). While the target reads a prompt, and after each check of drafted tokens, the MTP draft context decodes the same tokens with no output row, only to leave the K/V and indexer cells of its block behind for the next drafts. It ran the whole block (query, attention, feed-forward network and experts, head). After the graph is built, every node that no write into the memory of the context depends on is set to `GGML_OP_NONE` in place, so the kept nodes keep their order, their use counts and their kernels, and the cells hold the same bits. The decode of that context also waited on the host for the target rows before it built its graph; the wait now comes right before the compute, so the graph is built while the target still runs. Off in the library. Automatic when unset: the server turns it on for a load whose GPUs are all NVIDIA GPUs that share the CPU memory, compute capability 11.0 or newer (DGX Spark, Jetson Thor), or AMD GPUs that share the CPU memory (a Strix Halo: first token 1% to 2% sooner, same decode speed, 2 rounds); a discrete card keeps the whole block. `LLAMA_LOCALAI_MTP_PROMPT_LITE=1` (`localai_mtp_prompt_lite:true`) turns it on everywhere, `LLAMA_LOCALAI_MTP_PROMPT_LITE=0` (`localai_mtp_prompt_lite:false`) runs the whole block and waits first. Rules below. |
| `0351-moe-fit-user-tier.patch` | `common/`, all backends. A MoE cache size that the user sets (`moe_cache_mib`) without a host tier size is kept exactly. The streaming fit (0083) used it as a minimum and grew it to the room on the GPU. Only a cache that the fit reserved itself is sized again. A user size also stays when the prompt ubatch does not fit (0089), and the read-ahead slots (0084) come on top of it, or read-ahead goes off. The rules are `grown_device_tier`, `device_tier_floor` and `place_read_ahead` in `moe_stream_policy.h` (unit tested). No switch: it is a fix. |
| `0352-cuda-int8-dense-reclaimable-memory.patch` | CUDA, the int8 dense path of 0122 and 0146 on a GPU that shares the memory of the CPU (GB10, Jetson). The int8 rows of a weight are built only when the device has their bytes plus 1 GiB free. The check read the free memory of the driver, which leaves the file cache out: after a model file was read it failed with most of the memory available, and the weights that came later stayed on MMQ with no message. The check now counts the memory that the kernel gives back on demand (`MemAvailable`), as the memory report of the backend does at load, and the first failure writes one warning. A GPU with its own memory keeps the value of the driver. The output changes only where the old check failed. `LLAMA_LOCALAI_INT8_DENSE_FREE=driver` restores the old reading (tests, no model option). Rules below: "Rules for 0352". |
| `0353-cuda-qkv-conv-replay.patch` | CUDA, the in-place convolution of 0322 in a context that keeps rollback snapshots (a drafter is loaded: MTP, a draft model or n-gram drafting), prompt batches of 64 tokens or more. In such a context the conv state of a recurrent layer is a history (`build_conv_state_replay`): `GET_ROWS` takes the window columns from the history and the store writes the last columns back, so the pattern of 0322 did not match and a NemoChonk Nano prompt kept the `CONCAT` copies of the q, k and v projections and the upstream kernel. `graph_optimize` now moves the `CONCAT` nodes in front of the `GET_ROWS`, and the kernel of 0322 reads the window through the column indices and writes the store with the strides of the history, with the arithmetic of `ssm_conv_state_f32`, so the output is bit-identical. On when unset wherever 0322 runs; it never runs where 0322 does not. `LLAMA_LOCALAI_QKV_CONV_REPLAY=0` (`localai_qkv_conv_replay:false`) keeps the `CONCAT` copy and the upstream kernel in such a context. `LLAMA_LOCALAI_QKV_CONV_TRACE` is for debugging. Rules below. |
| ~~`0354-cuda-mul-mat-strided-batched-dim3.patch`~~ | Dropped at the bump to `a83f1919f` (December 2026): the pin contains ggml-org/llama.cpp#35989 as `3c13a6e30951f860e91391cc898ed1407daa3c73`. The lines the patch and its test overlay added are identical to the added lines of that commit (checked line by line: the `else if` branch of `ggml_cuda_mul_mat_cublas_impl` and the `BF16 x F32 1x37x4` test case). Nothing else of the patch remains. |
| `0355-prompt-cache-disk-content-id.patch` | `tools/server/`, all backends. The compat id of the disk prompt cache identifies a model file (also mmproj, draft, LoRA, control vector) by base name, size and the sha256 in `<file>.sha256`, when that file is not older than the model file; else by path, size and mtime as upstream. A copy of the same weights on another machine can then read an entry. Every shard of a split GGUF (`split.count`, `gguf_shards.h`) is identified this way, because the first shard can hold metadata only. Covered by `prompt_cache_disk_check`. |
| `0356-logprobs-top-only.patch` | `tools/server/`, all backends; replies with log-probabilities. The server computes only the probabilities a reply reads: an exact path (always on) with upstream's steps into a kept array, dividing only the entries it returns, so every value is bit-identical; and a one-pass path that selects the top tokens with the top-k scan of 0021 and sums the exponentials with a vector exponential, with no candidate array. The one-pass probabilities differ from upstream's in the last digits; tokens and order do not. Automatic: on for a load whose GPUs share the memory of the CPU (measured on Jetson Thor), off elsewhere; `LLAMA_LOCALAI_FAST_LOGPROBS=0` (`localai_fast_logprobs:false`) keeps the exact path and `LLAMA_LOCALAI_FAST_LOGPROBS=1` (`localai_fast_logprobs:true`) takes the one pass on any device. See "Rules for 0356". |
| `0357-sampler-chain-no-reserve.patch` | llama.cpp library, all backends; requests sampled on the backend. `set_sampler()` asks for a scheduler reserve only when the chains do not fit the chains that the last reserve counted (each chain no more backend nodes than a different counted chain, on any sequence), not for every request, and not when a sampler is removed; it marks the graphs of every arena as not allocated instead. Follows upstream ggml-org/llama.cpp#35544 (open), changed for the graph arenas of this series. Same output, so no switch. **Drop it when the pin contains #35544.** See "Rules for 0357". |
| `0358-fast-sample-logit-bias.patch` | `common/`, all backends; host sampler chain. The argmax and top-k shortcuts of 0021 also run with a logit bias (`ignore_eos`, `ban_scripts`, a `logit_bias_file`, the suppress tokens of a vocabulary): they read a copy of the row with the biases added in the order of the logit bias sampler. Same token and candidates as before, so the switch of 0021 (`LLAMA_LOCALAI_FAST_SAMPLE=0`) covers it. See "Rules for 0358". |
| `0359-mtp-prompt-tail.patch` | `common/speculative.cpp`, `tools/server/server-context.cpp` and the header `mtp_prompt_tail.h`, all backends; a model with an MTP head drafting (Qwen4, NemoChonk). While the target reads a prompt, the MTP draft context decodes the same tokens again only to leave its K/V and indexer cells for the later drafts (the catch-up of 0350). With the switch on, the catch-up reads only the last 4096 tokens of a prompt: the server tells the drafter where the prompt ends, a batch with no token to read runs no draft decode and waits for nothing, and the draft sequence restarts at the first token it reads, as after an idle stretch of the drafter. The target reads every token and checks every draft, so the output is the same; only the drafts can change. A prompt with images is read whole. Off by default. `LLAMA_LOCALAI_MTP_PROMPT_TAIL=1` (`localai_mtp_prompt_tail:true`) turns it on with a window of 4096 tokens, a number of 256 or more sets the window (tests, no model option), `0` (`localai_mtp_prompt_tail:false`) reads every token. Rules below. |
| `0360-reuse-prompt-buffers.patch` | On a forced eviction of the sole RAM entry, reuse its exclusive target and draft buffers when their individual sizes, namespace and LoRA match. Requires persistable prompts and the disk tier off. Host RAM only, no GPU path, so no switch and no card is affected. Rules below: "Rules for 0360". |
| `0361-prompt-cache-disk-device-class.patch` | `tools/server/`, `src/llama-ext.h`, all backends. The compat id of the disk prompt cache includes the device class of the model (`prompt_cache_policy::device_class`: `gpu` for CUDA and ROCm, `cpu`, `metal`, `vulkan`, `sycl`, others by registry name, `gpu+cpu` for a split model), from the device of each layer and of the output layer. Tensors that a buffer type override puts on another device do not count. Entries written before this patch are not read again. `has_better` reads the directory again when it changed, so a file that another process added is found on a warm slot too. Covered by `prompt_cache_policy_test` and `prompt_cache_disk_check`. The new `device_class` argument of `server_prompt_cache_disk_compat` breaks the call sites in upstream `tests/test-server-component.cpp`. `prepare.sh` does not apply the fix: apply `patches/tests/0361-prompt-cache-disk-device-class-tests.diff` to the patched source and build `test-server-component` (it also checks that another device class gives another id). |
| `0362-prompt-cache-disk-live-speed.patch` | `tools/server/`, all backends. The disk prompt cache writes `.speed` (the measured prompt speed) before an entry, when the file is missing or the speed changed by a tenth or more, and not only when the cache is destroyed. The cluster copy of LocalAI reads it for each entry it uploads, and another node needs it to decide whether a request waits for the entry. A process that was killed also keeps its speed. Covered by `prompt_cache_disk_check`. |
| `0364-localai-device-report.patch` | CUDA and HIP. The backend registry also hands out `ggml_backend_localai_device_report`: the `devices` part of the report of 0090 (index, name, architecture, integrated) and nothing else, so it runs no switch reader. `grpc-server.cpp` asks it for the compute capability before it applies the model options, because the Maximum level of a speed row decides from it which switch variables to write. The report of 0090 builds its text once, at its first call, and the readers it runs (0026, 0121 and others) cache their variable at that call: asked first, it printed the steps that Maximum turned on as off, and 0026 and 0121 never saw the variable. The server now writes the variables first and builds the report after them. A tree without 0364 falls back to the report of 0090 for the devices. No switch, no change of any decision. See "Rules for 0364". |
| `0365-state-arena.patch` | `ggml/src/ggml-cuda/` (`batch-copy.cu`, new `localai-state-arena.cu{,h}`, the registry and the report) and `common/common.{h,cpp}`, NVIDIA CUDA. The host buffers of state saves (context checkpoints, prompt-cache saves, the idle save of 0138 and the buffers a restore reads) come from one pinned host arena that is registered once at load with the flags of the batched copy; the batched copy of upstream takes the device pointer of a span inside the arena and registers nothing per copy. A freed buffer goes back to the arena and the next save reuses it. The same bytes are copied, so the states are bit-identical. The arena is the RAM prompt cache limit plus a quarter (at least 512 MiB), at most an eighth of the host memory and half of the memory available after the load (`prompt_cache_policy::state_arena_bytes`, `grpc-server.cpp` reserves it); a buffer under 1 MiB or one that does not fit takes the heap and the registration per copy, as upstream. Not on HIP and MUSA (no batched copy there). Automatic when unset: on where every CUDA device is an NVIDIA GPU that shares the memory of the CPU, compute capability 11.0 or newer (`device_rules.h`, measured on Jetson Thor); a discrete card keeps the registration per copy. `LLAMA_LOCALAI_STATE_ARENA=0` (`localai_state_arena:false`) registers every copy as upstream, `LLAMA_LOCALAI_STATE_ARENA=1` (`localai_state_arena:true`) reserves the arena on any NVIDIA GPU. `LLAMA_LOCALAI_STATE_ARENA_MIB` sets the size for tests. See "Rules for 0365". |
| `0366-cuda-attn-glue.patch` | CUDA, the full attention layers of Qwen4 (qwen4exp), prompt batches. For batches of 32 tokens or more the sigmoid output gate and its `MUL` run in the quantizer of the `attn_output` matmul: one kernel writes the int8 image and the per-token scales of the int8 GEMM of 0122, or the q8_1 input of MMQ. With the selected attention of the QSA patches, the graph builds the q pad right after the rope, and the fused `RMS_NORM`, `MUL` and `ROPE` of upstream writes the rope into the padded tensor and clears the tail rows, so the `PAD` copy is gone. The output is bit-identical. Automatic when unset: on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, GB10), off elsewhere. `LLAMA_LOCALAI_ATTN_GLUE=1` (`localai_attn_glue:true`) turns both on for every NVIDIA GPU, `2` the gate only, `3` the pad only, `LLAMA_LOCALAI_ATTN_GLUE=0` (`localai_attn_glue:false`) turns both off and keeps the upstream node order. Rules below. |
| `0367-greedy-verify-rows.patch` | Speculative decoding (an MTP or n-gram drafter), greedy replies, models with a vocabulary of 248,320 tokens (Qwen4). Extends 0108 and 0220: the device picks the token ID of each verify row (the last token and the draft tokens of each reply, up to 64 rows in a step) with the reduction of 0108, and `common_sampler_sample_and_accept_n` takes the IDs, as `common_sampler_sample` already took one. The host argmax over 248,320 logits per row, one row after the other while the GPU waits, is gone from those steps. A tie, a NaN or an infinity in a row sends the whole step to the host sampler, so the accepted tokens are those of the host path (the output is bit-identical). The step takes the IDs only when every row belongs to a reply that samples the argmax and nothing else reads the logits; a replay, a rejection test, a synthetic acceptance, a grammar, token probabilities, a logit bias, an embedding row or a prompt row keep the host path. Automatic when unset: on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, GB10), off elsewhere. `LLAMA_LOCALAI_VERIFY_IDS=1` (`localai_verify_ids:true`) turns it on for every NVIDIA GPU of compute capability 8.0 or newer, `LLAMA_LOCALAI_VERIFY_IDS=0` (`localai_verify_ids:false`) keeps the host argmax. `LLAMA_LOCALAI_VERIFY_IDS_CHECK=1` also reads the logits of each verify step and logs every row whose device ID differs from the host argmax (tests). Rules below. |
| `0368-exact-verify.patch` | **Opt in, off by default on every device; Maximum does not turn it on.** CUDA. Exact verify: each row of a small batch (2 to 64 rows, such as the verify rows of speculative decoding) gets the same bits as the same token decoded alone, so with one reply at a time a greedy reply with a drafter (MTP, DFlash2) is the same as without one. The CUDA kernels pick a launch geometry or another kernel from the number of rows, and each one adds up a row in another order. With the switch, a product of 2 to 64 rows runs the kernel that one row gets on chunks of columns, the experts run one token at a time, flash attention runs one launch per row with a fixed split of the keys, the graph fusions are off, and the last layer runs on every row of a prompt also without a drafter. Measured on Jetson Thor with Qwen4-35B-A3B (NVFP4): 24 of 24 greedy replies the same with MTP, DFlash2 and no drafter at one reply at a time; at eight replies at once 4 of 24 (not exact). Cost: MTP 38% to 43% slower at one reply on Thor (23% to 24% on GB10), 55% to 61% at eight (52% on GB10); no drafter 20% slower on Thor (11% on GB10). `LLAMA_LOCALAI_EXACT_VERIFY=1` (`localai_exact_verify:true`) turns it on, `LLAMA_LOCALAI_EXACT_VERIFY=0` (`localai_exact_verify:false`) or unset keeps the usual kernels. Rules below. |
| `0375-cuda-moe-group-needs-shared-experts.patch` | CUDA, MXFP4 and Q5_0 experts at 2 to 8 tokens (extends 0016). On the default setting the grouped expert mat-vec of 0016 runs only while the entries of the window repeat experts: the expected number of entries per distinct expert, `n / (E * (1 - (1 - 1/E)^n))` for `n` = tokens times used experts over `E` experts, must be at least 1.15. A model with many experts and few used (512 with 10 used: 1.02 to 1.08 at 2 to 8 tokens) shares almost nothing, and the grouped kernel (one block of one warp per entry) was 10 to 53 percent slower per call than the upstream kernel at 2 to 6 tokens, which put plain decode at 4 streams a few percent below stock llama.cpp. 32 experts with 4 used (1.18 to 1.55 at 3 to 8 tokens) keeps the grouped kernel. `LLAMA_LOCALAI_MOE_GROUP_SMALL=1` still forces it and `0` turns it off; no new switch. Rules below. |
| `0376-cuda-int8-dense-bf16-rows.patch` | CUDA, the int8 GEMM of 0122 and 0146 and the GDN chain of 0128, prompt batches of Qwen4 (qwen4exp) where `localai.gdn` of the ggml extension runs. With the switch on, the model builder reads the qkv rows of each gated delta net layer as BF16: it casts the qkv matmul to BF16 (`ggml_cast`) and `localai.gdn` takes the BF16 rows. On CUDA a `MUL_MAT` whose only reader is a cast to BF16 runs as one int8 GEMM that writes the BF16 rows from its epilogue (`localai-int8-dense-cast.cu`; the same rounding as the cast, so the fusion itself is bit-identical), and `chain_prepare_kernel` reads BF16 rows (widened to F32 on load). The rows move 16 KB per token where they moved 32 KB. The values are rounded to BF16 before the convolution, so the output changes. The backend takes the BF16 rows only where the int8 path takes the weight (block 8 on); the other layers keep F32 rows. Off when unset. `LLAMA_LOCALAI_GDN_QKV_BF16=1` (`localai_gdn_qkv_bf16:true`) turns it on; the Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU. Rules below. |
| `0377-hip-moe-reduce-order.patch` | CUDA and HIP, the weighted sum of the routed experts (`moe_weighted_reduction`, used for prompt batches). A LocalAI kernel with the body of the upstream one and the grid swapped to (column blocks, tokens), so the blocks that run at the same time belong to one token and read whole expert rows. With Qwen4-35B-A3B on a Radeon 8060S (gfx1151) the upstream grid reads 1 KiB of each row at 8 KiB and 64 KiB strides and gets about 55 GB/s; the new grid takes 0.7 ms per 2048-token batch, not 2.7 ms. Bit-identical. New switch `localai_moe_reduce_order`: unset is Automatic (AMD RDNA3.5 that shares the CPU memory), `LLAMA_LOCALAI_MOE_REDUCE_ORDER=0` or `localai_moe_reduce_order:false` keeps the upstream grid, `LLAMA_LOCALAI_MOE_REDUCE_ORDER=1` or `localai_moe_reduce_order:true` runs the new grid on every GPU. Rules below. |
| `0390-greedy-verify-rows-taps.patch` | Speculative decoding with a block drafter of the DFlash family (DFlash, DFlash2, DSpark), greedy replies, models with a vocabulary of 248,320 tokens (Qwen4). Extends 0367: such a drafter reads the inputs of some target layers (`cparams.embeddings_layer_inp`), and 0367 kept the host path in those steps, so the logits of every verify row went to the host (7.9 MB for 8 rows) and the host took the argmax of each row while the GPU waited. With the switch the device picks the IDs in those steps too; the layer inputs leave the device by their own copy, as the hidden states of an MTP drafter do in 0367. The conditions of 0367 for the rows and the sampler are unchanged, and a tie, a NaN or an infinity still sends the step to the host sampler (the output is bit-identical). It needs `localai_verify_ids` on. Automatic when unset: on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, GB10), off elsewhere. `LLAMA_LOCALAI_VERIFY_IDS_TAPS=1` (`localai_verify_ids_taps:true`) turns it on wherever 0367 is on, `LLAMA_LOCALAI_VERIFY_IDS_TAPS=0` (`localai_verify_ids_taps:false`) keeps the host argmax in those steps. Rules below. |
| `0345-moe-prefetch-recent.patch` | MoE streaming read-ahead (0084): picks the experts to read ahead by a moving average of the last micro-batches, never one that the device tier holds, and after the last layer of a skipping micro-batch (0344) reads ahead for the first layer. Same bytes, same result. The switch of 0084 covers it; `LLAMA_LOCALAI_MOE_PREFETCH_RECENT=0` picks as 0084 did. Rules below. |
| `0348-ds4-gguf.patch` | DeepSeek V4.1, all backends. Loads the GGUF files that the ds4 engine publishes (one Engram table per layer in rows of E4M3 codes and scales, Hugging Face names for the hyperparameters) without a conversion. The format is detected from the metadata, so there is no switch; other files take the same path as before. The tables stay mapped from the file, and a CPU op decodes the rows that a batch looks up. Rules below. |
| `0349-sampler-penalties-by-count.patch` | All backends, host sampler chain. The repeat, frequency and presence penalties visit the tokens of the penalty window and index the candidate directly, where they looked up all 248,000 candidates of the vocabulary in a hash map (about 2 ms per row per step on Qwen4). Same arithmetic and result, so no switch. See "Rules for 0349". |
| `0361-server-prompt-lane.patch` | **Prototype, off by default.** `tools/server/`, CUDA: a long prompt with nothing to reuse is read in a second `llama_context` on the same model (the prompt lane) by a worker thread, beside the decode steps of the other slots, then copied into the slot. Only with `LLAMA_LOCALAI_PROMPT_LANE=1` or `localai_prompt_lane:true`. Also, not behind the switch: the int8 weight image of 0122 is published only after it is built. Rules below. |
| `0363-cuda-mmvq-group-keeps-tuned-launch.patch` | CUDA: the MMVQ group that upstream added (ggml-org/llama.cpp#34307, `e251ff1fd`: the MUL_MATs of one input run in one launch, and a graph pass moves them together) is not used on a device where our mat-vec launch acts: where 0026 acts (Jetson Thor by default, any NVIDIA device with `LLAMA_LOCALAI_MMVQ_GEOM=1`) and on NVIDIA Hopper and newer while 0014 stages the weight rows (so the RTX 5090 and RTX PRO 6000 too). The group launch uses the generic geometry and has no weight staging, so on Thor it replaced the tuned launch of the dense Q8_0 projections of Qwen4 and cost 0.9 ms per decode token (4.6 percent). No new switch: `LLAMA_LOCALAI_MMVQ_GEOM=0` gives the upstream rule back (group on wherever upstream has it), and where 0026 does not act `LLAMA_LOCALAI_PDL_STAGE=0` does too. **The gain that the upstream group may give on a discrete card is forgone until it is measured there.** The GB10 (group off upstream) is unchanged. Where it acts, the output is that of the old pin. |
| `0144-kv-cache-swa-cache-types.patch` | Carry of ggml-org/llama.cpp#35154 (open, head `e09483ccbf39153b8b8825586cb5d0bf7006d7dc`): `--cache-type-k-swa` and `--cache-type-v-swa` give the sliding-window layers their own K and V cache types (Muse Glimmer 1.5, DeepSeek V4.1). The whole pull request with its tests and docs. **Drop it when the pin contains #35154.** |
| `0240-cuda-ssm-conv-prefill-long-ubatch.patch` | CUDA, NVIDIA SM80, SM120, SM121 and SM110. The fused prefill convolution of 0109 and 0140 now takes ubatches of up to 16,384 tokens, not 2,048. A longer ubatch ran the unfused copy, the slow long-token convolution and the SiLU (about 300 ms more per 16K prompt). Same arithmetic, so the output is identical; ubatches of 2,048 tokens or fewer run as before. The switches of 0109 and 0140 cover it. Rules below. |
| `prompt_chunk.h` | The backend (`grpc-server.cpp`, no patch), prompts of a model on a GPU whose batch size LocalAI chose: the batch and the micro-batch grow from 2048 to 4096 tokens, so a prompt is read in fewer chunks and a mixture-of-experts model reads its expert weights fewer times. **Changes the output** (the kernels sum in another order for another batch size). Automatic when unset: on for NVIDIA GB10 with one slot (parallel 1, after paged serving chose its slot count) when `LLAMA_LOCALAI_EXT_MOE_FP4` asks for the `localai.moe.fp4` node, the model has NVFP4 experts and the free memory holds the model, the node's copy of the experts twice and 4 GiB (`prompt_chunk_moe_fp4_expected`); also on, with one slot or with the step limit of `localai_prompt_chunk_slots` (a default load has 8 slots), for the batch of 2048 that LocalAI chose on NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (`auto_prompt_chunk_one_slot` in `device_rules.h`) when the `general.architecture` of the model is one where the chunk was measured (`qwen4exp`, `nemochonk`: `prompt_chunk_arch_measured`); off on every other load, discrete GPUs included. `LLAMA_LOCALAI_PROMPT_CHUNK=0` (`localai_prompt_chunk:false`) keeps 2048, `LLAMA_LOCALAI_PROMPT_CHUNK=1` (`localai_prompt_chunk:true`) turns it on for every GPU and any slot count, a number of 256 or more sets the chunk (tests); the Maximum level of Faster prompts sets it. A batch or micro-batch the user set, an embedding model and a CPU model keep their sizes. A second switch, `LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS` (`localai_prompt_chunk_slots`, header only, same file), is automatic when unset and on: with several slots both Automatic rules then also apply, and the longer chunk runs only in steps where no slot decodes (a step with decoding slots holds the batch of 2048 the load had before the chunk); `LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS=0` (`localai_prompt_chunk_slots:false`) keeps the earlier behaviour (both Automatic rules need one slot, an explicit chunk runs in every step), `LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS=1` (`localai_prompt_chunk_slots:true`) is the default. It does nothing unless `localai_prompt_chunk` gives a longer chunk, and it is not a Maximum switch. Rules below. |
| `backend_sampling.h` | The backend (`grpc-server.cpp`, no patch), replies with a temperature above 0: the token of a plain chain (temperature, top-k, top-p, min-p, a seeded draw) is picked on the GPU by the backend sampler of upstream llama.cpp, so the step does not copy the logits row to the host and does not sample there. **Changes the output** in rare seeded draws (the GPU adds in another order; the distribution is the same). Auto: on when the GPU shares its memory with the CPU and the model does not draft, off elsewhere; `LLAMA_LOCALAI_GPU_SAMPLE_TEMP=0` (`localai_gpu_sample_temp:false`) turns it off and `LLAMA_LOCALAI_GPU_SAMPLE_TEMP=1` (`localai_gpu_sample_temp:true`) turns it on for every GPU. A request with a penalty, DRY, XTC, typical-p, Mirostat, top-n-sigma, adaptive-p, a logit bias, token probabilities or a grammar keeps the host chain, as do more than 8 requests at once. The rules and the figures are in "Rules for the temperature chain". A second switch of the same file, `LLAMA_LOCALAI_GPU_SAMPLE_PENALTY=0` (`localai_gpu_sample_penalty:false`), lets a greedy or temperature chain with a repeat, frequency or presence penalty (window of 1 to 1024 tokens) use the same backend sampler; Auto: on under the same rule, `LLAMA_LOCALAI_GPU_SAMPLE_PENALTY=1` (`localai_gpu_sample_penalty:true`) turns it on for every GPU. Rules in "Rules for penalties on the backend". |
| `draft_policy.h` | The backend (`grpc-server.cpp`, no patch), a model with its MTP head inside the file and no draft length set, one request at a time: the drafter drafts a fixed 3 tokens at every step with p_min 0, with no arms, no rests and no confidence cut, as it already does for several requests ("Rules for 0017"). The model verifies every draft token, so the output is the same. Auto: on for NVIDIA GB10 and for an AMD GPU that shares the memory of the CPU (`auto_mtp_shared_fixed`, "Fixed MTP drafts on a Strix Halo" below), off elsewhere; `LLAMA_LOCALAI_SPEC_MULTI_STREAMS=1` (`localai_mtp_one_stream:true`) turns it on for any load and `LLAMA_LOCALAI_SPEC_MULTI_STREAMS=2` (`localai_mtp_one_stream:false`) goes back to the earlier behaviour (the path starts at 2 streams); 0 turns the whole multi-stream path off, which no option writes. GB10, Qwen4-35B-A3B NVFP4, one request: documents +22%, conversation +42%, structured text +11%, prose +8%; 4 and 8 requests -3% to +7%. Discrete GPUs, Thor and block drafters are unchanged by this switch. A second switch of the same file, `LLAMA_LOCALAI_SPEC_LEN_TUNE=1` (`localai_mtp_len_tune:true`), measures the draft length instead of fixing it (see "Measured MTP draft length" below); auto: on when every GPU of the load is an NVIDIA card with its own memory and the model has its MTP head inside the file and no draft length set; `LLAMA_LOCALAI_SPEC_LEN_TUNE=0` (`localai_mtp_len_tune:false`) goes back to automatic mode. A third switch, `LLAMA_LOCALAI_SPEC_WINDOW_PRICE=1` (`localai_draft_window_price:true`), prices the draft length of every round of the many-stream path from the measured step time of each length and the chance of each draft position, the same length for every slot of the round, with the length the path drafts without it as a checked floor (see "Window price of the MTP draft length" below); off by default (it measured slower on an RTX 5090); it acts from 2 streams, and a length the user set turns it off. `LLAMA_LOCALAI_SPEC_WINDOW_PRICE=0` (`localai_draft_window_price:false`) keeps the fixed or measured length. A fourth switch, `LLAMA_LOCALAI_SPEC_ACCEPT_GATE=1` (`localai_draft_accept_gate:true`), acts where the many-stream path drafts a fixed length: it drafts 5 tokens while the measured acceptance of the first two draft positions is at or above 0.84 and returns to the fixed length at or below 0.79 (see "Acceptance gate of the fixed draft length" below); off by default; a length the user set turns it off, and the window price replaces it when both are on. `LLAMA_LOCALAI_SPEC_ACCEPT_GATE=0` (`localai_draft_accept_gate:false`) keeps the fixed length. On the fixed-length path (GB10, Thor) new requests whose prompts the drafter read, and a step in which every slot still holds a draft to verify, no longer count as a rest of the drafter (no wake of 32 plain steps); see "No false rests of the drafter" below. `LLAMA_LOCALAI_SPEC_PENDING_REST=1`, env only, restores the old reading. A fifth switch, `localai_dflash_one_stream` (`LLAMA_LOCALAI_DFLASH_ONE_STREAM`), is for a DFlash-family drafter alone in automatic mode with no draft length set: one decoding stream takes the many-stream path and drafts a fixed 3 tokens at every step, 7 while the acceptance gate is open (`mode_params::one_fixed_len` and `one_gate_len`; the gate opens when the first two draft positions are accepted at 0.84 or more on average and closes at 0.79, with the guard of `localai_draft_accept_gate`; no arms, no rests of the drafter, no verdicts), and two and more streams keep their rule; Automatic turns it on for a load whose GPUs are NVIDIA GPUs that share the memory of the CPU at compute capability 11.0 or newer (`auto_dflash_one_stream` in `device_rules.h`), and the server then also writes `LLAMA_LOCALAI_SPEC_MULTI_STREAMS=1`. `LLAMA_LOCALAI_DFLASH_ONE_STREAM=1` (`localai_dflash_one_stream:true`) turns it on for any GPU load with such a drafter, `LLAMA_LOCALAI_DFLASH_ONE_STREAM=0` (`localai_dflash_one_stream:false`) keeps the arms of one stream; for any other drafter the server writes `0`. See "One stream with a DFlash-family drafter" below. The figures are in "Rules for 0017". |
| `draft_vocab_policy.h` | The backend (`grpc-server.cpp`, no patch), the guard of the draft vocabulary of an MTP head: paired probes compare the shortlist and the full head on the same replies instead of alternating windows. The model verifies every draft token, so the output is the same. Auto: on for NVIDIA GB10 and for an AMD GPU that shares the memory of the CPU, with the one-stream drafts and, without the variable, wherever `localai_mtp_wide` is on (Jetson Thor); and for an MTP head in a separate draft file (NemoChonk) on a load whose GPUs are NVIDIA GPUs that share the memory of the CPU, compute capability 11.0 or newer (`device_rules.h`, `auto_mtp_file_vocab_paired`; Jetson Thor, NemoChonk, two boots each way: one stream documents 4% faster and structured text level, four streams within the spread of the runs, because the windows of the earlier rule already held the short list for most of a run); a discrete card keeps the windows; `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=1` (`localai_mtp_vocab_paired:true`) forces them on and `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=0` (`localai_mtp_vocab_paired:false`) keeps the windows. Paired probes alone: +9% to +18% at one stream on three kinds of text on GB10. The full head replaces the shortlist only when its extra tokens pay for its extra drafter time and two probes in a row say so; a probe in which the slot count changes is dropped (guard fix, rules below). The rules are in "Rules for 0018 and 0019 (draft vocabulary trim)". |
| `draft_quant.h` | The backend (`grpc-server.cpp`, no patch), a drafter file with full-precision weights (BF16, F16 or F32 matrices) given as the draft model, for example a DFlash-family drafter or an MTP draft model: the file is quantized once to Q8_0 into `.localai-draft-cache/` next to it and that copy is loaded. The model verifies every draft token, so each emitted token is its own pick. Any error loads the original file; a file that is already quantized is not changed. Auto: on for a load whose GPUs are NVIDIA GPUs that share the memory of the CPU at compute capability 11.0 or newer (`auto_draft_quant` in `device_rules.h`), off elsewhere; `LLAMA_LOCALAI_DRAFT_QUANT=1` (`localai_draft_quant:true`) turns it on for any load, `LLAMA_LOCALAI_DRAFT_QUANT=0` (`localai_draft_quant:false`) loads the file as it is. When the device rule turns it on, the server writes the variable, so the report shows it on. Qwen4-35B-A3B, DFlash2 drafter: 754 MiB (BF16) to 401 MiB (Q8_0); one stream 3.5% to 4.8% faster on Jetson Thor; greedy output equal on 24 of 24 prompts. See "A quantized copy of a full-precision drafter" below. |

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
are on when unset, so `false` is the only useful value. 0010, 0012, 0016,
0024, 0025, 0026, 0096, 0097, 0116, 0117, 0120, 0121, 0122, 0125, 0128, 0134 (through its family 0139, on GB10 and Thor) and the extension switches `localai_ext_hc_pre`, `localai_ext_hc_gate_mma`, `localai_ext_hc_gate_tile`, `localai_ext_hc_post`, `localai_ext_ffn_post`, `localai_ext_moe_few` (on for Jetson Thor), `localai_ext_hc_few` (on for GB10 and Jetson Thor), `localai_ext_hc_few_pair` (on for GB10 and Jetson Thor), `localai_ext_gdn` (on for GB10 and Jetson Thor, where 0109 and 0128 run), `localai_ext_moe_down` (on for GB10 and Jetson Thor) and `localai_ext_rows16` are automatic when unset. 0149 is automatic when unset (on for GB10 and Jetson Thor). 0320, 0322 and 0327 are automatic when unset (on for GB10 and Jetson Thor); 0320 acts only where 0128 runs, 0327 only where 0125 runs. 0342 is automatic when unset (on for every NVIDIA GPU) and acts only where 0122 runs and the image of a batch is larger than 0.55 of L2. 0146 is automatic when unset (on for GB10 and Jetson Thor). 0333 is automatic when unset (on for integrated NVIDIA GPUs from Turing on). Other GPUs keep the upstream path unless the switch is 1. 0155 and 0156 are on when unset on Jetson Thor only; 0156 runs on GB10 when it is set to 1. They do nothing on other GPUs. The extension switch `localai_ext_moe_fp4` is off when unset; the prompt chunk (`localai_prompt_chunk`) is automatic when unset, on with one slot for the measured architectures on NVIDIA GPUs that share memory with the CPU (cc 11.0 or newer), and follows `localai_ext_moe_fp4` on GB10 with one slot (with several slots only while `localai_prompt_chunk_slots`, automatic and on when unset, is on); 0147 is on and has no editor switch. For these
switches, `true` requests the kernel and `false` disables it.
0106 automatically selects eligible shapes on SM80 and integrated SM110 or newer GPUs.
0107 automatically includes SM80 and integrated SM87 and SM110 GPUs. Set
`false` to use the autoregressive kernel on all NVIDIA GPUs.
0109 is on for eligible shapes on SM80, SM120, SM121 and integrated SM110 GPUs.
0113 uses the same switch on AMD gfx1151 with a different shape check.
0114 is on for eligible NVFP4 and Q5_K projections on one NVIDIA GB10, RTX 5090 or RTX PRO 6000 Blackwell.
0014 also reads `2` from the environment, which the option never writes.
0118 has no model option. `LLAMA_LOCALAI_SKIP_PREFETCH=0` always issues the read-ahead hints of a per-layer embedding table, for A/B tests.

After a load the backend reports what each switch does on the model's
devices (`engine_defaults`, `patch_report.h`, "Rules for 0090" below): on, off
or not used on this hardware, and who set it. A new switch needs a rule in
`report_rule_of` too (`patch_report_test` fails without one), and a CUDA or HIP
switch a line in `localai-patch-report.cu` of 0090 that asks the patch's own
code.

Device rules of Automatic (`device_rules.h`, no patch). Where a switch is
Automatic, the decision "is this a device where it was measured" is a rule
over the properties of the device: vendor, compute capability, memory shared
with the CPU (ggml device type IGPU), SM count, L2 size, warp size and the
int8 and FP4 tensor-core instructions of the build. It is not a list of card
names. `prepare.sh` copies the header and the CUDA side that fills the
properties from ggml-cuda (`device_props_cuda.cuh`) into
`ggml/src/ggml-cuda/`; the CUDA and HIP patches and the ggml extension call
`localai_dev::auto_<switch>(localai_dev_props(device))`, and `grpc-server.cpp`
calls the load rules (`load_shares_cpu_memory`, `auto_yield_park`,
`auto_gpu_sample_temp`) with the ggml device types. `device_rules_test`
holds a table of device classes (GB10, Jetson Thor, Jetson AGX Orin, A100,
H100, RTX 4090, RTX 5090, RTX PRO 6000, Strix Halo, an RDNA3 card, CPU, Apple
and some classes that do not exist yet) with the state of each rule before and
after a change. A difference without a written reason fails the test, and so
does any change on the devices a switch was measured on. Change a rule only
with a measurement in this file on the class of device it admits. These
switches ask the rules: 0096, 0097 (through 0124), 0134, 0154, 0320, 0322,
0327, 0251 (`localai_yield_park`), `localai_gpu_sample_temp`, `localai_gpu_sample_penalty`, 0356
(`localai_fast_logprobs`) and the extension switches `localai_ext_hc_pre`, `localai_ext_hc_gate_tile`,
`localai_ext_ffn_post`, `localai_ext_hc_few`, `localai_ext_gdn` and `localai_ext_rows16`.

The per-device rule of these switches is "an NVIDIA GPU that shares memory
with the CPU, compute capability 11.0 or newer" (`nvidia_unified_measured`).
The floor is the lowest measured device: Jetson Thor (11.0); GB10 (12.1) is
the other one. On the devices that exist today it gives the same answer as
the old "Thor or GB10" test; a later integrated NVIDIA GPU at or above 11.0
takes the defaults, a discrete card of any compute capability does not, and
Jetson AGX Orin (8.7) does not (no end-to-end measurement there). 0124 adds
AMD RDNA3.5 for `localai_hc_norm` (measured on Strix Halo).

Seven bit-identical switches have a lower floor, compute capability 8.0 with
shared memory (`nvidia_unified_op_tested`): `localai_qkv_conv`,
`localai_prefill_fusion`, `localai_softcap_relu_sqr`, `localai_ext_hc_pre`,
`localai_ext_hc_gate_tile`, `localai_ext_ffn_post` and `localai_ext_hc_few`.
Their op tests pass on Jetson AGX Orin with the switch forced on and off (an
sm_87 build of `test-backend-ops` with the CUDA toolkit of the board). Orin has
no end-to-end speed run of them, so an Orin user gets them on by default with
no speed measurement; the output does not change. `localai_hc_norm` and
`localai_gdn_close_split` stay at 11.0: their op tests abort in
`cublasCreate` on that board, with the switch on and off. The load rule of
`localai_yield_park`, `localai_gpu_sample_temp`, `localai_gpu_sample_penalty`, `localai_fast_logprobs` and the
other unified-memory defaults of `grpc-server.cpp` is "every GPU of the load shares memory with the
CPU". It is unchanged, and it already covers Jetson AGX Orin, AMD APUs such as
Strix Halo and integrated GPUs under Vulkan, where these defaults were not
measured. Metal reports its device as a discrete GPU, so an Apple load is
outside it.

Some rules still name one device, because the two measured devices with
shared memory disagree and no property separates them yet: 0025
(`localai_small_k_inclusive`, faster on Thor, slower on GB10) and the
mat-vec geometry of `localai_mmvq_geom` (the same). Their hardware text says
"Automatic: Jetson Thor only". `localai_split_gate` (0024) has no effect at
this pin; its text no longer claims an Automatic rule.

Discrete cards. An RTX 5090 (compute capability 12.0) was measured against
stock llama.cpp at the pin, Qwen4-35B-A3B NVFP4, 3 alternated rounds:

- Automatic is at or above stock in every plain cell: decode 9% to 16%
  faster, long prompts up to 18% faster. pdl_stage and fast_sample carry the
  decode gain and keep the output; they stay on by default there. Forced off,
  decode at 8 streams is 6% below stock.
- int8_dense (0122) and gdn_ninfer (0128) moved the output past the floor
  (mean KL 0.062 and 0.068 at 4K). Their Automatic rules no longer admit
  12.0; the switches still opt in. gdn_ninfer brings the first token 15% (4K)
  and 7% (16K) sooner there; int8_dense adds no speed on top of it.
- Maximum admits no discrete class (`max_rules()` in `device_rules.h`).
  mmvq_geom loses 3% decode alone, and 14% with int8_dense_wide under MTP.
  li_small_tile, moe_groups, prompt_chunk and gdn_heads have one round only.
  ext_moe_fp4 and ext_rows16 do not run on 12.0.
- Open: the RTX PRO 6000 (12.0, 188 SMs) has no measurement. It takes the
  same rules as the RTX 5090. MTP drafting under Automatic is 3% to 8% below
  stock MTP on the RTX 5090. That is the draft policy, not a switch: fixed 3
  or 4 tokens is faster than stock. It needs its own rule.

The model editor groups the switches into speed rows (`speedRows` in
`patches.go`): each switch names its `Row`, whether it `ChangesOutput` and, if
it does, a `Quality` line that quotes only figures recorded in this file. Off
writes every switch of a row as `false`, and Automatic writes nothing. Maximum
writes one option for the row, `localai_maximum_prompts` or
`localai_maximum_replies`, and leaves the switches unset. grpc-server.cpp reads
that option. For each switch of the row in `max_rules()` of `device_rules.h`
that the model and the environment do not set, it sets the variable to 1 only
when the device class of the rule admits every GPU of the load. The patch
report gives such a switch the origin `maximum`. Today the class of every
switch is "NVIDIA, shares the CPU memory, compute capability 11.0 or newer", so
Jetson Thor and GB10 get the Maximum switches, and other devices get nothing from
Maximum. Two switches follow their Automatic rule instead: `localai_mmvq_geom`
(plain decode 2% to 4% slower on GB10) and `localai_moe_groups` (within noise on
GB10) are on for Maximum on Jetson Thor only. Maximum never admits a device that
the Automatic rule of a switch leaves out, unless a measurement says it should.
The micro-batch rule of the prompt chunk looks at the option `ubatch`, not at the
sizes: a user who sets `ubatch` to the same number as the batch keeps it
(`prompt_chunk_ubatch_is_default`). Add a
class to `max_rules()` only with a measurement, and give its source. A switch
marked `Maximum` in `patches.go` needs a rule in `max_rules()` for the same
row; `patches_test.go` checks this. A new switch needs a row (or an entry in the
test's advanced-only list), an exactness and, when it changes output, a quality
line.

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

Published tests show slowdowns on some discrete NVIDIA GPUs. Both
switches default to GB10 only. Use `0` for the upstream kernel or `1`
to try the change on every NVIDIA GPU.

On an RTX 5090 at `d6affb538`, we tested 0012 alone on Qwen2.5 1.5B
Instruct Q4_K_M with six query heads per KV head. It reduced the tile
width from eight to two. Over six rotating rounds with seven repetitions
each, the median paired change was +0.01% for 40 input tokens, +1.42%
for 512 and +4.78% for 2048. The 2048-token results ranged from −12.69%
to +19.83%. Decode changed by −0.01% over 128 tokens. Greedy responses
matched for a 63-token prompt. For 441 and 1737 input tokens, the first
20 and 61 output IDs matched before the replies diverged.

The [Qwen4 tests on RTX 5090](https://github.com/mudler/qwen4-benchmarks/blob/e0cab1c7adee7443d157b95208b00a7ddef97e57/reports/extended.md#cuda-patch-decisions)
also found changes with 0010. Only two of 18 response hashes matched both
controls. That model has eight query heads per KV head, so 0012 does
not remove any padding.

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

With the switch off, 0010 walks the tiles in the old upstream order with the same
arithmetic, but the kernel source is the pull request's (now in the pin): the tile index decode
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

- 0117 (the gate of a hyper-connection mix inside the `DSV4_HC_PRE` kernel with dp4a)
  on AMD RDNA3.5 (Strix Halo, HIP): Qwen4-35B-A3B prompt reading 5% to 12% slower
  with 0097, 0116 and 0117 together than with the upstream nodes (4K 5%, 16K 12%,
  8 streams of 512 tokens 11%, of 4K tokens 10%; one round of alternated arms),
  while 0097 and 0116 without it were faster. The quantised matmul runs on the
  matrix units there and beats the dp4a loop. The kernel builds and is bit-identical
  on HIP (`HC_NORM_MIX_EXACT` passes with `LLAMA_LOCALAI_HC_GATE=1`); it stays off
  on AMD unless forced.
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

- Fusing the gate of the shared expert into the end of the MoE layer
  (Qwen4-35B-A3B, CUDA; the idea of the public engine ALDRISE v8.1.0, which
  overlaps the shared expert and defers its gate). The graph runs, per layer,
  a gate mat-vec (F32, 2048 columns, one value per token), a sigmoid, a MUL of
  the shared output by the gate and an ADD into the routed sum. The best case
  of a fusion is one kernel that does sigmoid, MUL and ADD (bit-identical when
  it keeps the two roundings), or the same work done inside the weighted
  reduction or the `DSV4_HC_POST` kernel. It removes the sigmoid, the MUL and
  the ADD and adds one read of the shared output. Not built: the bound is under
  2% of both prompt and decode time, which is the line this series uses to
  stop before writing a kernel. Measured with Nsight Systems on Thor (sm_110a),
  `llama-bench -fa 1 -ub 2048`, kernels with 2048 output columns, one pass
  after the warm-up pass (both are in the nsys file, so halve the totals):
  at pp4096 the four kernels take 66 ms of 5,139 ms of kernel time (1.29%),
  at pp16384 261 ms of 21,109 ms (1.24%). Per kernel at 16K: mat-vec 72.7 us
  (624 calls), sigmoid 33.8 us (strided kernel, shared by other sigmoids),
  MUL 120.0 us, ADD 157.5 us. The part a fusion can remove (sigmoid, MUL,
  ADD, minus one extra read of the shared output, about 25% of the ADD) is
  about 0.7% of Thor prompt time. At decode (tg128, 129 steps) a layer spends
  2.6 us in the mat-vec, 1.5 us in the sigmoid, 1.8 us in the MUL and 1.8 us
  in the ADD: 7.6 us of about 500 us per layer; removing all four gives 1.5%
  and the fusable three give 0.7%. GB10 (not profiled again for this entry;
  the GB10 profile of 0116 and 0117 gives 6.1% of 16K prompt time to all
  element-wise kernels together): these kernels move the same bytes at the same
  273 GB/s, so on the faster GB10 their share is larger, at most about 1.6%
  for the group and about 1.2% for the fusable part at 16K, and under 1% at
  decode. No setting reaches the 2% line. Do not redo this without a new
  reason: a device or graph with more element-wise time (a model whose shared
  expert is larger than the routed one, say). Probe: profile the shared-gate kernels
  (grid 8 x 2048 MUL and 16384 ADD, 128 threads) and check that they are more
  than 3% of the prompt.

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
    GDN op replays the kept tokens. Nothing to carry. NemoChonk (Gated
    DeltaProduct, three delta steps per token) joined the list upstream in
    #35206, see the measured section below.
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
- MoE cache slots for prompts of 33 to 256 tokens (2026-12): with MoE
  streaming, ubatches of up to 256 tokens read their experts from the cache
  slots, as generation does, and the streaming engine reads the misses into
  the slots (upstream uses the slots only up to 32 tokens). GB10, Qwen3.8
  Flash-Next IQ3_XXS under a 31 GiB budget, with the fill at load (0091),
  n=3, server prompt ms, off against on: a second short prompt (37 tokens)
  588 against 461, a second story prompt 595 against 478, but a first 6K
  prompt 6435 against 6627 (+3.0%), a 4K prompt 4022 against 4177 (+3.9%)
  and a second 6K prompt 6238 against 6500 (+4.2%). Thor: 6K +2.6% and
  +2.9%, short prompts about the same. Text identical in all cases. A
  second try put the misses of these prompts first in line for eviction, so
  they could not push out the experts the cache held: the long prompts were
  as slow. The long prompts read the same bytes in both arms; their
  read-ahead (0084) waits more (230 waits, 0.7 s, against 22, under 0.05 s)
  when the short prompts no longer take the large-batch path, so the cost
  is in the read-ahead state, not in the cache contents. Raising the slot
  limit to 64 tokens with upstream's slot fill was slower too (second short
  prompt 1.00 s). Not carried.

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

At the pin `d01252fb5` most files in `patches/tests/` do not apply: upstream
split `tests/test-backend-ops.cpp` into `tests/test-backend-ops/`
(ggml-org/llama.cpp#35075). Port a file to the new layout before you use it.

The `test-backend-ops` cases of 0070 and 0071 live in `patches/tests/`, not
in the applied patches: `tests/test-backend-ops.cpp` changes on almost every
llama.cpp bump, and LocalAI does not build it, so a stale test hunk would
fail the bump for nothing. To check a patch on a Mac after a bump, apply the
patches as `prepare.sh` does, then `patch -p1 < patches/tests/<file>.diff`,
build `test-backend-ops` with Metal and run `-o MUL_MAT_ID` and
`-o FLASH_ATTN_EXT`. 0071 depends on the layout of the vec reduce buffer and
the pad buffer order: a change there builds fine but gives wrong results, so
run these tests after every bump that touches `ggml-metal-ops.cpp`.

Since llama.cpp #35075 (pin e922afc6e) `tests/test-backend-ops.cpp` is a
directory, `tests/test-backend-ops/`, with one file per group of ops
(`gemm`, `conv`, `attention`, `recurrent`, `fusion`, `other`, plus
`common.h` and `main.cpp`). The diffs in `patches/tests/` follow that layout:
each names the group file that holds its cases, and the prefill-framework
cases are in `tests/test-backend-ops/localai-pf-tests.inc`, included by
`fusion.cpp`. The diffs build on each other: apply all of them in file name
order, each with `patch -p1`, on the tree that `prepare.sh` made.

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
| 0080 | #33248 `llama_moe_cache: add disk-backed host cache` | `d16dbacf3c` | `src/llama-moe-cache.cpp` 405/26, `src/llama-mmap.{h,cpp}` 129/0, `src/llama-model.{h,cpp}` 55/2, `src/llama-model-loader.{h,cpp}` 28/8, `common/arg.cpp` 13/0, `common/common.{h,cpp}` 2/0, `common/speculative.cpp` 2/1, `include/llama.h` 2/0, `docs/moe-cache.md` 6/1, tests `test-arg-parser.cpp`, `test-llama-archs.cpp`, `test-llama-mmap.cpp` 117/12 |
| 0081 | #32515 `llama : read ahead offloaded tensors when the mapping is not populated` | `540ab0953d` | `src/llama-mmap.cpp` 12/4, `src/llama-model-loader.cpp` 6/0 |

0080 carries the upstream diff unchanged. It already passes `pos_invariant`
to `get_model` in `tests/test-llama-archs.cpp`.

What 0080 does when `moe_cache_host_size` is above 0:

- The loader resolves placement first. On GPU and integrated GPU layers,
  `TENSOR_READ_LAZY_CPU` makes routed expert weights file-backed only when
  they land in a host or CPU buffer. Both the fit pass and real load record
  the lazy tensors. The model keeps their GGUF files, offsets and strides
  (`llama_model::moe_cache_source`). With no such sources the host tier is off.
- 0086 keeps the explicit buffer override check and fit accounting for
  per-layer embeddings on the separate `TENSOR_READ_LAZY` path.
- On a device-cache miss a second LRU checks the host tier. For a host miss
  the upstream direct I/O reader can fill the host slot and upload the same
  bytes to the device. Otherwise six workers read the missing ranges with
  `pread` before upload. A step that exceeds the host slots uses the original
  weights.
- In-graph lookup for up to eight tokens still requires each expert to be
  in the device's host buffer (`supports_in_graph`). File-backed experts in
  the lazy CPU buffer use the scheduler copy callback.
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
- 0080 moves the existing `no_host()` definition and adds
  `moe_cache_host_size()` and `moe_cache_source()`.

The direct I/O rule of the upstream reader (more than 1.2 times the available
memory) and the page-cache rule of 0087 are separate: the first applies to
uploads the upstream reader takes, the second to the reads of the engine.
On macOS enable uncached reads explicitly with `LLAMA_MOE_CACHE_DIRECT_IO=1`.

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
model sets `spec_max_streams`, automatic mode sets it to 0 (never pause) for
every drafter. The decision
goes back to LocalAI as the `drafting` member of the load's engine defaults.
The patch is not involved: the fields stay plain bools.

**MTP default from two streams (`serving_policy::mtp_draft_default`).** For a load
whose every drafter is the model's own MTP head, on the NVIDIA GB10 (every GPU
`sm_121` in the report of 0090) and on NVIDIA Thor (`sm_110`), the mode stays
`auto`, so one active stream keeps the controller, and from two streams the
many-stream path of `draft_policy.h` drafts a fixed 2 tokens at every step (p_min 0)
with no probe steps and no verdicts. The switch is `mode_params::multi_fixed`,
read from `LLAMA_LOCALAI_SPEC_MULTI_FIXED=1`, which `grpc-server.cpp` sets for this
default; the length 2 is `spec_auto_len` (`serving_policy::mtp_fixed_n_max`). The
number of streams is the number of slots that may draft in the step. The
`spec_mode:auto` option and the `--spec-auto` flag, or `LLAMA_LOCALAI_MTP_FIXED=0`,
keep the controller at every number of streams. `LLAMA_LOCALAI_MTP_FIXED=1` makes
the mode `fixed` (2 tokens, p_min 0) at every number of streams, on any device. An
explicit `spec_n_max` stays and is the length from two streams. On the GB10 the length is 3 up to four
streams and 2 from five (`mode_params::multi_few_len` and `multi_few_streams`, read from
`LLAMA_LOCALAI_SPEC_MULTI_FEW_LEN` and `LLAMA_LOCALAI_SPEC_MULTI_FEW_STREAMS`, which `grpc-server.cpp`
sets only when no `spec_n_max` is set; the variables are for tests, there is no model option). Measured on the
GB10 (Qwen4-35B-A3B NVFP4, greedy, the real server, 3 rounds, aggregate tok/s) against the better of stock
llama.cpp with a draft length of 2 or 3: with length 2 everywhere LocalAI was 7.0% below at 2 streams, 9.0%
below at 4 and 1.7% below at 8; with length 3 up to four streams it is 0.8% above at 2, 1.5% below at 4 and at
stock at 8 (length 4: 5% above at 4 streams in one round, below at 2 and 8). Length 3 at 8 streams gives
234.7 against 230.0 tok/s but the p99 gap of a message rises from 99 to 113 ms, so 8 streams keep 2. On Thor
length 3 was below length 2 at 2 and 8 streams, so Thor keeps 2. On the GB10, for an MTP head inside the model
file and no `spec_n_max`, one stream also takes this path: `grpc-server.cpp` sets
`LLAMA_LOCALAI_SPEC_MULTI_STREAMS=1` (`mode_params::multi_streams`, default 2), so one stream drafts a fixed 3
tokens at every step with p_min 0, with no arms and no rests of the drafter, and it sets
`LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=1`, so the draft vocabulary guard compares the shortlist and the full head in
paired probes instead of alternating windows. With the arms the drafter rested on 19% to 36% of the steps at one
stream, drafts cut by p_min were already paid for, and the window guard kept the full head (2.7 ms a drafted
token against 1.0 ms with the shortlist) on about half of the steps. Measured on the GB10 (SM clock capped near
2,190 MHz; Qwen4-35B-A3B NVFP4, greedy, the real server, 3 rounds, 192-token replies, steady tok/s per stream)
against the earlier default: one stream 22% faster on documents, 42% on conversation, 11% on structured text and
8% on prose; 4 streams 1.5% to 7.4% faster and prose 2.8% slower (not in every round); 8 streams -1.3% to +5.6%.
One-stream speeds also vary less between rounds (within 0.5% against up to 25%). Each part alone gave less:
paired probes only +9% to +18% at one stream on three kinds, one-stream fixed drafts only +0.5% to +37%.
`LLAMA_LOCALAI_SPEC_MULTI_STREAMS=2` and `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=0` give back the earlier default.
Discrete GPUs and Thor do not change. DFlash2 and the
other block drafters, draft models and n-gram keep their defaults, and so does MTP
chained with another drafter. No patch changes: the files are `serving_policy.h`,
`draft_policy.h` and `grpc-server.cpp`. Measured with the shipped default on
the GB10 (Qwen4-35B-A3B, greedy, the real server, unified KV, 3 rounds, two
runs) against `LLAMA_LOCALAI_MTP_FIXED=0`: 2 streams +3% to +9% on average
(round means +0.5% to +11.4%), 4 streams +1% to +5% (round means +0.2% to
+7.1%), no cell below -2% in the second run and the worst cell -6.4% in the
first, where one cell varied by about 3% (median) across rounds; 1 stream is
unchanged, as it runs the controller. Forced fixed mode (`=1`) gained +12% at 2
streams and +4% at 4 streams in the same run. On Thor, fixed 2 gained 7.5% to
9.3% at 2 streams and 4.9% to 9.2% at 4 streams (round means), measured as fixed
mode; the shipped default is not measured there. Known cost: the controller
rests the MTP drafter in plain decoding at one stream, and entering the
many-stream path costs a wake of 32 plain steps (about 12% of a 256-token
request), which is why the default gains less than forced fixed mode. Not
fixed.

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

### A new request at one stream (automatic mode)

The rest of the drafter and the chosen arm used to carry over from one request
to the next. After a request that ended in plain decoding, the next one waited
32 steps for a drafter that had just read its whole prompt, or stayed plain
until a sample. Now, for a drafter that cannot catch up (MTP, EAGLE3, the DFlash
family), a new task that decodes alone starts with `trial` (8) steps at the
limit, without a wake, and the arm is then chosen from its own acceptance. It
gets no trial when prompt tokens went by while the drafter rested. A draft model
and n-gram drafting are unchanged: on NVIDIA Jetson Thor a Qwen3-0.6B draft for
Qwen3-8B with the trial lost 16% on 64-token prose (58.6 to 49.5 tokens per
second) and gained at most 6% elsewhere. EAGLE3 was not measured. While the arms are still being timed there is no
trial either. Several streams are unchanged.

Measured on GB10, Qwen4-35B-A3B, plain llama-server with the series, warmed,
one request at a time (prose, edit and code of 128 and of up to 1024 tokens,
so each request follows another kind of text), greedy, median of 2 runs,
tokens per second, before and after:

| Drafter | tokens | prose | edit | code |
|---|---|---|---|---|
| DFlash2, `n_max` 7 | 128 | 58.0 / 58.6 | 74.9 / 91.3 | 134 / 160 |
| DFlash2, `n_max` 7 | 1024 | 59.6 / 60.3 | 96.8 / 96.2 | 164 / 173 |
| MTP, `n_max` 6, `p_min` 0.75 | 128 | 63.8 / 65.7 | 96.4 / 126 | 129 / 129 |
| MTP, `n_max` 6, `p_min` 0.75 | 1024 | 66.8 / 63.3 | 110 / 115 | 112 / 115 |

The one lower cell (MTP, long prose) spread from 60 to 66 between runs, and an
earlier 3-run round on a cold server had both sides at 65. At 4 streams
(DFlash2) all cells were within the spread of the runs. Fixed drafting of 7
tokens gave 91.2 / 92.1 on the edits and 159 / 178 on the code.

On Jetson Thor the same change gained 4 to 32% on DFlash2 edit and code with
prose unchanged, and with an MTP head on Ornith-1.5-35B-A3B it gained 14 to
18% on 128-token edit and code.

Measured and not carried: a draft cut by probability (`p_min`) for DFlash2 in
automatic mode. GB10, one stream, `p_min` 0.4, 0.6 and 0.75 each gained some
cells (up to +23%) and lost others (up to -15%). At 4 streams `p_min` 0.6 lost
8 to 28%, because the per-sequence `p_min` override of the many-stream path
exists only for MTP. A model or a request can still set `spec_p_min`.

The released build was checked again on Jetson Thor (the trial limited to the
drafters above, median of 3, 64, 128 and 256 tokens): DFlash2 and MTP gained 1
to 71% on edit and code, DFlash2 prose was within 1%, and MTP prose lost 7, 5
and 4%. Draft model and n-gram cells did not move beyond the runs' spread.

Decision (December 2026): carried, with the MTP short prose loss accepted,
because edit and code gain far more. This is an exception to the rule that no
cell may be worse than noise. Not re-measured on GB10 after the trial was
limited to these drafters.

### Many streams (automatic mode, drafters that cannot catch up)

MTP, EAGLE3 and the DFlash family read the target's hidden states, so a rest
costs 32 steps of wake. From `multi_streams` (2) decoding streams they do not
use the arms above. Automatic mode drafts a fixed `multi_len` (3) tokens and
measures only its break-even: with `a` accepted tokens per slot and step, `t_d`
the step time with drafts (drafter included) and `t_p` without, drafting stays
while `(1 + a) * t_p / t_d >= 1.03`. It measures `a` and `t_d` in windows of 16
steps, `t_p` in 8 plain steps (again every 1,024 drafting steps). When drafting
loses it decodes plain for 32 steps, doubling up to 512, then tries again. The
drafter keeps processing the batches in the plain steps. State is kept per
number of streams (the buckets of `slot_bucket`). One stream keeps the arms. A
`spec_n_max` the user sets is the length on this path too
(`common_params::spec_auto_len`), under the same test.

On that path MTP also drafts with `p_min` 0 when Automatic chose the `p_min`
(`common_params::spec_auto_p_min`; a `p_min` of the model or the request
stays). At 4 streams on Thor, Qwen4-35B-A3B, drafts of 3: `p_min` 0 gave
121 / 184 / 186 tokens/s (prose / code / edit), `p_min` 0.75 gave
71 / 123 / 147, plain 112 / 113 / 105.

Since this path guards itself, `auto_draft_ceiling` no longer pauses MTP above
one stream (`max_streams` 0). One exception (`auto_keeps_mtp_pause`): a model
that sets `spec_p_min` above 0, as most gallery MTP entries do, keeps the pause
unless it sets `spec_max_streams`. Through the gRPC backend on Thor, 8 streams,
`spec_p_min:0.75` unpaused gave 98 / 120 tokens/s (prose / code) against 140
plain: the guard fell back to plain, but each trial step cost 204 to 220 ms
against 56. `spec_max_streams`, `spec_mode` `fixed` or `off`
and `spec_type:none` still apply.

Measured on GB10, Qwen4-35B-A3B, plain llama-server with the series, `-np 16`,
greedy, 256 new tokens, aggregate tokens/s, median of 2 runs per cell, change
against the previous default (MTP paused above one stream; DFlash2 on the
arms):

| Drafter | cell | 1 stream | 2 | 4 | 8 | 16 |
|---|---|---|---|---|---|---|
| MTP | prose | +8% | +21% | +10% | -5% | +3% |
| MTP | code | +11% | +57% | +59% | +28% | +37% |
| MTP | edit | +19% | +89% | +84% | +68% | +61% |
| DFlash2 | prose | -6% | +1% | +5% | +0% | +2% |
| DFlash2 | code | +7% | +18% | +14% | +4% | +18% |
| DFlash2 | edit | +3% | +17% | +3% | +0% | -2% |

One stream is unchanged code, so its column shows the run-to-run spread of
the arms. Against plain decoding, the worst cell of the new default is prose
at 8 streams (MTP -7%) and at 16 (DFlash2 -5%).

On Jetson Thor (one run per cell) MTP on the same model gained +28% to +73%
on code and edit at 2 and 4 streams with prose at -4% to +11%, and a dense
Qwen3.8-27B with an MTP head gained +74% to +167% at 4 streams and +12% to
+75% at 8, one stream unchanged.

Decision (December 2026): on by default on all hardware, because the path
decides from step times that it measures on the machine it runs on. Measured on
GB10 and Jetson Thor only; not on discrete NVIDIA, AMD, Apple or CPU. This
differs from the kernel patches, which run by default only where they were
measured. `spec_max_streams: 1` restores the earlier behaviour for a model.

Ornith-1.5-35B-A3B Q8_0 is the model where MTP unpaused under the arms lost
(-6% on prose at 8 streams on GB10). On Thor, 2 runs, new against previous
default at 4 and 8 streams: prose +4% and -4%, code +22% and +8%, edit +36%
and +18%. EAGLE3 was not measured.

MTP on AMD Strix Halo (December 2026, Radeon 8060S gfx1151, Qwen4-35B-A3B APEX
I-Balanced v2, 256 new tokens, greedy, prompts of 512 and 4096 tokens of prose and
code, 3 alternated rounds, decode tokens per second over the window in which all
streams generate, median against plain decoding):

| Backend | Streams | Fixed drafts of 1, 2, 3 | Automatic (as LocalAI sets it) |
|---|---|---|---|
| HIP | 1 | +28% to +42%, +31% to +50%, +21% to +71% | +16% to +56% |
| HIP | 4 | +8% to +22%, +10% to +33%, +7% to +46% | +8% to +28% |
| HIP | 8 | +28% to +30%, +14% to +22%, +18% to +34% | +4% (prose) and +27% (code) |
| Vulkan | 1 | drafts of 2 and 3: +32% to +65% | +10% to +58% |
| Vulkan | 2 | | -1% to +22% (one run) |
| Vulkan | 4 | drafts of 2 and 3: -25% to +1% | -15% to -4% |
| Vulkan | 8 | drafts of 2 and 3: -10% to +8% | -8% (prose) and +5% (code) |

On HIP the automatic mode stays at or above plain decoding in every cell. At 8
streams on prose it gained +4% where fixed drafts of 1 gained +28%; no fixed
length wins everywhere (drafts of 4 lost 11% to 17% on prose at 4 streams), so
none replaces it. On Vulkan drafting loses with 4 and 8
streams. Default change: MTP on Strix Halo with Vulkan pauses above two streams
(`spec_max_streams` 2, `serving_policy::auto_mtp_pause_streams`; the model
option wins). Paused, it ran 1% to 4% below plain decoding at 4 and 8 streams
(automatic: 4% to 15% below at 4 streams, 8% below to 5% above at 8), and it
does not touch 1 and 2 streams, where drafting pays. Not measured: 3 streams,
and the hysteresis (a paused drafter resumes at one stream).

The -22% at 8 streams of an earlier run of the automatic mode on HIP came from
the run, not from the policy: it started llama-server with `--spec-draft-p-min
0.75` and no LocalAI backend, so the many-stream path kept p_min 0.75 (the
backend marks the p_min it chose, `spec_auto_p_min`, so the policy may draft with
p_min 0 above one stream). With p_min 0.75 a verify step of 8 streams took 212
to 230 ms against 51 to 54 ms plain, the guard answered correctly with plain
decoding (0.56x to 0.73x), and its trial windows plus the drafter that keeps
reading the batches cost 20% to 33% at 8 streams and 5% to 25% at 4 (repeated
in this run with the same flags). With p_min 0 a step took 117 to 127 ms and the same
policy measured 1.05x to 1.40x at 8 streams and gained. A user who sets
`spec_p_min` above 0 keeps the MTP pause at one stream (`auto_keeps_mtp_pause`).
A candidate that tries shorter drafts before it pauses (a change of the policy
for discrete cards, not on master) did not change the HIP numbers beyond the
spread: 8 streams on prose +7% against +4%, 4 streams on prose +2% against +8%.

Drop 0017 when upstream chooses the draft length from measured cost
(ggml-org/llama.cpp#27210 adaptive MTP depth, #33352 adaptive n-gram and
#33429 cover parts of it; probe: an adaptive or `n_max` decision in
`common/speculative.cpp` or `tools/server/server-context.cpp`), and map
`spec_adaptive` to the upstream switch.

### Measured MTP draft length (localai_mtp_len_tune)

`draft_policy.h` (`mode_params::len_tune`), the backend, no patch. Output-neutral: the model verifies every draft token.

What was wrong. On an RTX 5090 (Qwen4-35B-A3B NVFP4, MTP head inside the file, one request, 512-token prompt) automatic mode decoded 309 tokens per second, stock llama.cpp MTP (`--spec-type draft-mtp`, 3 tokens) 327, and a fixed draft of 3 tokens in the same server 372. The load log said it had chosen drafts of 3, so the length alone was not the cause. A bisect (one round, same box and prompts; 512-token and 4K prompts, tokens per second) found where the gap is: automatic mode 309 and 281; the same with `spec_vocab_trim:off` 315 and 292; with `spec_p_min:0` 308 and 322; with a ceiling of 3 214 and 307; the many-stream path of the same policy at one stream (a fixed draft of 3, a drafter that never rests, a break-even check against plain decoding) 369 and 328; the same without the check 374 and 322; fixed mode with 3 tokens 372 and 325. So the loss sits in the one-stream controller (its arms of 6, 3 and 0 tokens and the rests of the drafter between them: drafts of 6 tokens decoded 303 against 376 for 3 in the earlier sweep), not in the length, p_min or the vocabulary trim. The paired probes of the vocabulary guard added 8% at 512 tokens on top of the many-stream path (402) and nothing at 4K (330).

The rule. Four parts, all measured on the machine:

1. One stream takes the many-stream path (`LLAMA_LOCALAI_SPEC_MULTI_STREAMS=1`): drafts of a measured length at every step, the drafter keeps processing the batches, and a break-even check against plain decoding drops drafting where it does not pay.
2. The length starts at 3. Every `tune_every` (24) steady windows of 16 steps the path drafts one window at length+1 and one at length-1. The step time of each length is a running average of its own steps (it depends on the hardware, not on the text). The acceptance of each draft position comes from the counts of all verified drafts (decay 0.99 per verified draft), shrunk towards the neighbouring position like the other estimates of this file. The predicted rate of a length is (1 + accepted tokens expected at that length) over its step time; the neighbour with the highest rate takes over when it predicts 3% more than the current length (`tune_margin`), and the next probe comes after 2 windows, so a climb goes on. No length above `tune_max` (8) or the longest allowed draft. A probe window feeds the step-time curve and the acceptance counts and nothing else (not the break-even check).
3. The guard of the draft vocabulary uses paired probes (`LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=1`, `localai_mtp_vocab_paired`).
4. A length the user set (`spec_n_max`, a flag) is kept and turns the tuning off.

Where it is on. Automatic: `device_rules.h` `auto_mtp_len_tune`: every GPU of the load is an NVIDIA card with its own memory, the model has its MTP head inside the file and no draft length is set (`grpc-server.cpp`). Jetson Thor and GB10 keep the fixed lengths measured on them (they report a shared memory), a Strix Halo takes its own fixed lengths ("Fixed MTP drafts on a Strix Halo" below), and a GPU with its own memory of another vendor keeps automatic mode (not measured): for them the switch is off and the code path is the one of the earlier build. `LLAMA_LOCALAI_SPEC_LEN_TUNE=1` (`localai_mtp_len_tune:true`) turns it on for any load, `LLAMA_LOCALAI_SPEC_LEN_TUNE=0` (`localai_mtp_len_tune:false`) goes back to automatic mode.

Unit tests (`draft_policy_test.cpp`): a simulated step time of base + per-token cost and a per-position acceptance, for acceptance 0.45 to 0.92 and per-token cost 800 to 6000 microseconds: the tuned length decodes within 3% of the best fixed length in all twelve cases (within 2.2% measured), follows a fall and a rise of the acceptance, settles near the best length at 4 streams, and does nothing without the switch.

Measured, RTX 5090 (32 GB, driver 620, 575 W cap), Qwen4-35B-A3B NVFP4 (public GGUF with the MTP head inside), greedy, 128 new tokens, f16 KV, 3 alternated rounds (medians of launches, each launch a warm-up and 3 repetitions), stock = `llama-server --spec-type draft-mtp` of the pinned llama.cpp:

Decode tokens per second per stream (higher is better; words are relative to stock):

| cell | stock llama.cpp MTP | automatic mode before | measured length |
|---|---|---|---|
| 512 prompt, 1 stream | 343.7 | 315.5 (8% slower) | **403.9 (18% faster)** |
| 4096 prompt, 1 stream | 297.0 | 288.4 (3% slower) | **334.3 (13% faster)** |
| 512 prompt, 4 streams | 174.9 | 175.6 (equal) | **186.0 (6% faster)** |
| 4096 prompt, 4 streams | 120.8 | 170.0 (41% faster) | **175.3 (45% faster)** |
| 512 prompt, 8 streams | 105.2 | 108.4 (3% faster) | **110.5 (5% faster)** |
| 4096 prompt, 8 streams | 54.5 | 72.8 (34% faster) | **80.1 (47% faster)** |

Ranges of the three launches (lowest to highest): 1 stream at 512 403.3 to 405.0 and at 4K 305.9 to 335.6; 4 streams at 512 174.1 to 188.5; 8 streams at 512 105.5 to 115.1. The 4-stream cell at 512 tokens varies by 5% to 10% from launch to launch in every arm, so a difference of a few percent there is not a result: in an earlier build of the same rule (probes at every round) its median over 10 launches was 176 against 181 for stock, and over 5 launches the build with its vocabulary guard on windows was 8% slower than the paired probes. The tuner moved the length from 3 to 2 at 7 to 8 streams (the step is 20% shorter and the prediction 7% higher) and between 3 and 4 at one stream on a 4K prompt. The first token at 512 tokens is not part of this change: it varied from 75 to 106 ms in the tuned build, 71 to 122 ms in the earlier Automatic and 77 to 88 ms in stock, and the 4K first token was equal.

At one stream the replies of the tuned build equal those of stock llama.cpp MTP in 6 of 6 cells (same prompts, greedy); the earlier Automatic differed from stock in 6 of 6.


Not measured: the RTX PRO 6000 (shares the rule), other prompt families, sampling with a temperature.


### Fixed MTP drafts on a Strix Halo (localai_mtp_one_stream, localai_mtp_vocab_paired, localai_mtp_prompt_lite)

`device_rules.h` `auto_mtp_shared_fixed`, `auto_mtp_prompt_lite`; `grpc-server.cpp`. Output-neutral: the model verifies every draft token.

What was wrong. On an AMD Strix Halo (gfx1151, 32 GB shared with the CPU, ROCm) with Qwen4-35B-A3B IQ2_XS (MTP head inside the file), automatic mode drafted up to 6 tokens and moved between lengths (one stream: "chose drafting up to 6 tokens", then "switched to drafting up to 3"). Stock llama.cpp MTP at depth 2 decoded faster on two of three documents. Six samples of each (2 rounds of 3 prompts), tokens per second, median and range: documents 71.0 (62.3 to 92.6) for the earlier Automatic mode against 84.9 (76.6 to 88.0) for stock depth 2 (16% slower) and 91.0 (86.8 to 92.4) for stock depth 3; structured text 106.0 against 87.3 and 87.5. The slow case is mostly one prompt: 66 on the first document against 85 (stock depth 2) and 91 (stock depth 3). Forcing the five draft-policy switches on (`localai_mtp_one_stream`, `localai_mtp_vocab_paired`, `localai_mtp_len_tune`, `localai_draft_window_price`, `localai_draft_accept_gate`) did not fix that prompt (69 to 73 tokens per second; documents median 79.6, structured text 98.3), and a fixed length of 2 on the tip fixed it on the first document and lost on another (82.9 median, one sample 62.4). So the five switches are not the cause. Of them only `localai_mtp_len_tune` had an Automatic rule (NVIDIA cards with their own memory), and it stays so; the other four are opt-in on every device and stay so. The cause is the controller of automatic mode, whose arms of 6, 3 and 0 tokens and rests between them cost more than they gain on this device, the same finding as on the RTX 5090 above.

The rule. A GPU that shares the memory of the CPU and is not NVIDIA takes the fixed-draft policy that the GB10 has (`mtp_draft::fixed_many`: from two streams a fixed draft of 2, up to 4 streams 3; one stream drafts a fixed 3 with paired vocabulary probes and no rests, `localai_mtp_one_stream` and `localai_mtp_vocab_paired`). The NVIDIA parts that share memory keep their own rules. A length the user set (`spec_n_max`, a flag) and `LLAMA_LOCALAI_MTP_FIXED=0` keep their effect. `localai_mtp_prompt_lite` (0350, same cache values) is on for the same GPUs.

Measured on the same Strix Halo, same server and prompts, 2 rounds with the order of the arms rotated, Qwen4-35B-A3B IQ2_XS, greedy, 256 new tokens, tokens per second, median of 6 samples (lowest to highest):

| cell | stock depth 2 | stock depth 3 | earlier Automatic | fixed 3 (new default) |
|---|---|---|---|---|
| documents, 512 prompt, 1 stream | 84.9 | 91.0 | 76.5 (67 to 93) | **92.1 (80 to 95)** |
| structured text, 512 prompt, 1 stream | 87.3 | 87.5 | 98.9 (92 to 107) | **100.3 (95 to 110)** |
| 4 streams, together | | | 168.1 (118 to 200) | **180.9 (154 to 212)** |

The stock columns come from an earlier run on the same box (same file, same prompts, same pinned llama.cpp; a second run could not start the stock server). The new default is 8% above stock depth 2 and 1% above stock depth 3 on documents, and 15% above both on structured text. Per prompt the new default is 41%, 2% and 6% faster than the earlier Automatic mode on the three documents and 6% faster, 9% slower and 12% faster on the three structured prompts. The first token stays 3% to 5% longer than stock (536 against 513 ms at 512 tokens; 748 against 725 ms at 780 tokens): the prompt runs 2% to 3% slower in this build, and `localai_mtp_prompt_lite` takes 1% to 2% of it (528 and 744 ms). The clocks stay at 2.5 to 2.7 GHz and 85 W median in every arm. 4 streams was not compared with stock.

### Window price of the MTP draft length (localai_draft_window_price)

`draft_policy.h` (`mode_params::window_price`), the backend, no patch. Off by default: no rule turns it on, because it measured slower (below). The model verifies every draft token: each emitted token is the target's own pick. The length is chosen from verified drafts of earlier rounds only, never from the target's output of the round, so sampling with a temperature keeps its distribution. A different length sends a token through a verify step of another row count, and the few-row kernels can round a near tie differently (as with any change of the draft length, see "Rules for 0017"), so a greedy reply can differ from a reply with another length.

The rule. For each number of streams from 2 up, the many-stream path keeps the measured step time of each draft length (drafter and verify, a running average of its own rounds; the first 2 rounds of a length are not timed, because a new batch shape builds its graph, and one slow round counts at most twice the time measured so far). The chance that draft position j is accepted given the ones before comes from the verified drafts of all slots with a short memory (decay 0.98 per verified draft). Each round drafts, for every slot, the length k with the most expected tokens per microsecond, (1 + sum of the chances that positions 0..j are all accepted, j < k) / step time of k. Only a length that was timed is chosen. Every 32 rounds one neighbour of the best length is probed for 4 rounds when it was never timed or not for 512 rounds; a longer neighbour never timed only when its extrapolated step time predicts within 5% of the best. The length is the same for every slot of a round: llama.cpp cuts the batch of a recurrent or hybrid model into ubatches of equal length per sequence, so slots with different lengths cost extra passes (GB10, 4 streams: rounds of 13 to 15 rows took 109 to 115 ms against 53 ms for 16 rows of equal length; a per-slot replay lost 22%). The floor: every 384 priced rounds, 16 rounds draft the length the path would draft without the switch; when they are 3% faster than the recent priced rounds twice in a row, that number of streams drafts the floor length for 2,048 rounds, doubled at each new loss up to 32,768. It replaces the fixed length and the measured length (`len_tune`) where it acts. One stream keeps its length: there the verify pass is 78% of the round on GB10 and a replay with the drafter's own probabilities predicted a priced window less than one percent faster than drafts of 3. A length the user set turns it off. The per-row verify cost is measured online, so the rule needs no change when the verify pass gets cheaper.

Offline replay before building (per-step logs of benchmark runs on the GB10, master of 2026-12-26: 25 one-stream, 20 four-stream and 48 eight-stream cell blocks; each verified draft gives the accepted run of a slot, censored at the drafted length; beyond it the run continues with the measured chance of the last position, or 0.9 times that; step time per length from the measured medians, interpolated with the one-sequence row costs):

| streams | fixed length of the default | priced length | priced against the default | best uniform length known in advance (bound) |
|---|---|---|---|---|
| 4 | 0.1943 tokens a ms (3) | 0.2042 to 0.2082 | 5% to 7% faster | 0.221 to 0.225 |
| 8 | 0.2671 (2) | 0.2775 to 0.2912 | 4% to 9% faster | 0.289 to 0.301 |

That is below the 8% asked of a new drafting rule at 4 streams, and the RTX 5090 confirms it: there the priced length was slower than the measured length in every cell (Qwen4-35B-A3B NVFP4, greedy, 128 new tokens, medians of 3 launches of 3 repetitions, decode tokens per second per stream):

| cell | measured length (default) | window price, first build (on at every stream count) | window price, final build |
|---|---|---|---|
| 512 prompt, 1 stream | 402.0 | 362.1 (10% slower, 2 launches) | not run (one stream keeps its length) |
| 4096 prompt, 1 stream | 334.3 | 289.7 (13% slower, 2 launches) | not run |
| 512 prompt, 4 streams | 173.1 | 160.8 (2 launches) | 173.8 (equal) |
| 4096 prompt, 4 streams | 178.0 | 163.5 (2 launches) | 168.0 (6% slower) |
| 512 prompt, 8 streams | 112.9 | 110.7 (1 launch) | 105.1 (7% slower) |
| 4096 prompt, 8 streams | 73.6 | 69.6 (1 launch) | 70.0 (5% slower) |

At 4 and 8 streams the measured-length column comes from the same build as the last column with the switch off, run alternately with it; that build also had a first form of the rest fix below, which no longer acts on this path. The predicted rates of the lengths were within 20% of each other (0.15 to 0.19 tokens a ms and slot at 4 streams), so the noise of the step times moved the price from 1 to 5 drafts and back; the probes and checks cost more than the price gained. It stays as an opt-in switch for a later measurement, when the verify row is cheaper and the lengths differ more.

### Acceptance gate of the fixed draft length (localai_draft_accept_gate)

`draft_policy.h` (`mode_params::accept_gate`), the backend, no patch. Off by default: no rule turns it on. The model verifies every draft token: each emitted token is the target's own pick. The length is chosen from verified drafts of earlier rounds only, never from the target's output of the round, so sampling with a temperature keeps its distribution. A different length sends a token through a verify step of another row count, and the few-row kernels can round a near tie differently (as with any change of the draft length, see "Rules for 0017"), so a greedy reply can differ from the reply at the fixed length on such a tie.

Why. The fixed length (2 or 3 tokens) is right for prose and conversation, where the drafter is accepted 0.6 to 0.8 of the time at the first position and less at the next ones. On structured output (JSON and similar) it is accepted about 0.85 to 0.9 at every position out to the seventh, so a longer draft wins more tokens than its verify rows cost. The window price tries to find the length from the measured step time of each length; that time carries an error of 5% to 10% over one reply, as large as the difference between neighbouring lengths, so the price settles on different lengths from run to run. The acceptance of the first positions is counted over hundreds of drafts and separates the two kinds of text without that error.

The rule (`accept_gate_next`, a pure function). Over the verified drafts of all slots, with a short memory (weight 0.993 per verified draft; every draft counts once, so a slot weighs by the drafts it made), a1 is the share accepted at the first position and a2 the share accepted at the second given the first. The gate opens when (a1 + a2) / 2 is at or above 0.84 on at least 48 drafts, and closes at or below 0.79. While it is open every slot of the round drafts 5 tokens instead of the fixed length (one length per round: llama.cpp cuts a batch of a recurrent or hybrid model with unequal lengths per sequence into extra passes). The thresholds are properties of the measured acceptance; no card or model is named.

The guard (`accept_gate_stop`, a pure function), per number of decoding streams. The floor length is timed for 32 rounds before the long one may run. After 64 timed long rounds (the first 2 rounds of a length are not timed: a new batch shape builds its graph):

1. A long round that takes more than 1.5 times the floor round shortens the long length by one token for this number of streams. The time between two messages of a stream grows with the round, so this bounds it.
2. A long length that gives under 0.75 of the tokens per time that the floor length is predicted to give at the same acceptance pauses for 512 rounds, doubled each time up to 8,192. The mark is low on purpose: both sides carry an error of about 10%, and in the measurement below a mark of 0.9 paused, after 64 long rounds at 4 streams, a length that ran 5% faster. The mark was lowered after that run; the acceptance is what closes the gate on text that does not take long drafts. Neither the lowered mark (0.9 to 0.75; a unit test built from the numbers of that run, not run on a device) nor the rebase over 10 master commits that followed was measured again: the table is from the earlier tree.

Precedence. The window price (`localai_draft_window_price`) replaces the gate when both are on. When the confidence cut of the drafter is on (`LLAMA_LOCALAI_SPEC_CONF_CUT=1`), one decoding stream is the cut's and the gate acts from two streams. A draft length the user set turns the gate off. The gate only acts on the fixed-length path (`multi_fixed`); where the draft length is measured (`localai_mtp_len_tune`) it does nothing.

Test variables, env only: `LLAMA_LOCALAI_SPEC_ACCEPT_GATE_LEN` (5), `LLAMA_LOCALAI_SPEC_ACCEPT_GATE_OPEN` and `LLAMA_LOCALAI_SPEC_ACCEPT_GATE_CLOSE` (percent, 84 and 79).

Measured, Qwen4-35B-A3B NVFP4, MTP head in the model file, greedy, 192 new tokens, 3 measured replies a cell, 2 alternated rounds, decode tokens per second per stream, default against the switch (both rounds, then the mean):

| cell | GB10 (SM 2,185 MHz mean, capped; 3,003 MHz maximum) | Jetson Thor (clocks not readable) |
|---|---|---|
| structured, 1 stream | 114.2, 114.6 against 112.0, 112.7 (gate never opened: the cell is shorter than its reaction time) | not on the fixed-length path |
| structured, 4 streams | 57.9, 61.6 against 63.0, 62.9 (5% faster) | 41.4, 41.8 against 44.6, 46.8 (10% faster) |
| structured, 8 streams | 37.8, 37.2 against 43.2, 41.5 (13% faster) | 27.5, 27.4 against 29.8, 29.1 (7% faster) |
| documents, 1 / 4 / 8 streams | 1% faster / 5% slower / level (gate closed in every round) | 1% faster / 1% slower / 2% slower (one short opening at 4 streams in one round) |
| conversation, 1 / 4 / 8 streams | level / 2% faster / 3% faster (gate closed in every round) | 1% faster / 2% faster / level (gate closed in every round) |

On documents and conversation the gate stayed closed and every round drafted the fixed length, so the differences there are the spread between runs (the replies of two runs differ at several streams, see below). On GB10 the documents cell at 4 streams was lower in both rounds with the gate on (5% slower on the mean) although the gate stayed closed in every round; two rounds do not show whether that is spread or a cost of the switch. On structured text the tokens per round went from 2.7 to 4.1 at 8 streams and from 3.3 to 4.2 at 4 streams (GB10). The guard shortened the long length to 4 at 8 streams on GB10 and to 4 and 3 at 4 and 8 streams on Thor. The 99th percentile of the time between two messages of a stream grew on structured text: GB10 69 to 87 ms at 4 streams and 85 to 130 ms at 8; Thor 81 to 107 ms and 119 to 171 ms. The guard bounds the mean round, not that tail; this is why the switch is opt-in.

Exactness as checked: in every cell of both devices each accepted draft equals the emitted token (0 mismatches). Byte equality of a drafted reply with the reply without a drafter does not hold on this model with or without the switch (GB10: 1 of 3 replies equal at one stream on documents and structured text, 0 on conversation, 9 to 10 of 24 on structured text at 8 streams, the same counts for the default and the switch), because the verify step of another batch shape can round a near tie differently.

Known limits. The gate reacts after about 150 verified drafts: 20 to 40 rounds at 4 and 8 streams, about 150 rounds at one stream, so a short single reply gets little of it. Streams with different kinds of text in one batch share one length. Lengths above 5 are not measured.

### One stream with a DFlash-family drafter (localai_dflash_one_stream)

`draft_policy.h` (`mode_params::one_fixed_len`, `one_gate_len`), the backend, no patch. A DFlash-family drafter
(DFlash, DFlash2, DSpark, the block drafters) alone, automatic mode, no draft length set. The model verifies every
draft token: each emitted token is the target's own pick. A different length sends a token through a verify step of
another row count, and the few-row kernels can round a near tie differently (as with any change of the draft length,
see "Rules for 0017"), so a greedy reply can differ from a reply with the switch off.

Why. At one stream automatic mode times three drafting arms (plain, the ceiling, half) and rests the drafter for 32
plain steps between them. A block drafter cannot catch up after a rest, and on structured text the arms left 40% of
the rounds plain (NVIDIA GB10, Qwen4-35B-A3B NVFP4 with its DFlash2 drafter: 3.08 tokens a round at 28.5 ms against
5.19 at 34.4 ms with a fixed 7). The many-stream path already drafts without rests; this switch starts it at one
stream (the server writes `LLAMA_LOCALAI_SPEC_MULTI_STREAMS=1`) and gives one stream a fixed length with no verdicts.

The rule. One stream drafts 3 tokens at every step. The acceptance gate of `localai_draft_accept_gate` runs for this
stream with its thresholds and its guard: while the first two draft positions are accepted at 0.84 or more on
average (verified drafts of all slots, short memory), the stream drafts 7 tokens, and at 0.79 or less it goes back
to 3. Two and more streams keep their own rule (the verdicts of the many-stream path). The lengths are properties of
the measured acceptance and of the step time per row; no card or model is named.

Measured on GB10 (SM clock capped at 2,177 to 2,190 MHz), DFlash2, one stream, decode tok/s per stream, two boots
per arm (environment arms on master before the switch, the same server):

| cell | arms (default) | many-stream path at one stream, length 3 (its verdicts kept drafting) | fixed 5 | fixed 7 |
|---|---|---|---|---|
| struct1 | 107.8 | 108.9 | 129.3 | 121.9 |
| docs1 | 93.5 | 95.9 | 92.4 | 87.9 |
| conv1 | 74.1 | 80.5 | 80.7 | 70.9 |

Length 3 is the fastest on documents and conversation, 7 on structured text (5 lost 1% on documents), so
the switch drafts 3 and opens the gate to 7 on text that accepts the drafts.

Jetson Thor, the same file and drafter, the branch build, switch off against unset (Automatic, on), two boots per
arm in the order off, on, on, off, decode tok/s per stream (median of 3 groups, mean of the boots): docs1 67.3 to
80.3 (19.2% faster), struct1 93.0 to 93.3 (level), conv1 70.8 to 71.1 (level), docs8 21.9 to 22.0 (level), struct8
27.8 to 26.9 (one boot of the on arm had the many-stream verdict decode plainly in a third of the steps; the code of
8 streams does not change). Greedy, 24 prompts of 128 tokens, one stream: plain against DFlash2 with the switch off
4 of 24 replies equal, against DFlash2 with the switch on 4 of 24; on against off 6 of 24.

NVIDIA GB10, the branch build, SM clock capped at 2,184 to 2,197 MHz, two boots per arm in the order off, on, on,
off, decode tok/s per stream (median of 3 groups, mean of the boots), DFlash2 off against unset: struct1 106.9 to
113.3 (6.0% faster), docs1 84.3 to 95.3 (13.0% faster), conv1 75.1 to 79.4 (5.8% faster), struct8 36.1 to 38.8
(7.6% faster: the tail of each group drains to one stream), docs8 31.3 to 31.8 (1.6% faster). MTP alone (the switch
does not apply, the code path is the same): struct1 114.5 and 114.0, docs1 102.6 and 103.2, conv1 88.0 and 88.1,
struct8 42.1 and 41.5, docs8 37.2 and 38.5, all within the spread of the boots.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switch unset the arms are kept there.
To turn it on for a class, measure it and change `auto_dflash_one_stream` in `device_rules.h`.

### A quantized copy of a full-precision drafter (localai_draft_quant)

`draft_quant.h` (the quantize step and the cache check) and `localai_draft_quant_path` in `grpc-server.cpp`, the
backend, no patch. The drafter is given as the draft model (`params.speculative.draft.mparams.path`). The model
verifies every draft token: each emitted token is the target's own pick, so a different drafter changes only which
tokens are proposed.

The rules.

- The switch acts only when every weight matrix of the file is BF16, F16 or F32 (bias vectors are ignored). A file with
  any quantized matrix is loaded as it is.
- The copy is Q8_0. It is written once to `.localai-draft-cache/` next to the drafter file. Its name holds a hash of the
  source file and of the type, so a changed source or type gives a new name.
- A side file with the suffix `.ok` holds the hash of the copy. The server checks it at every load, and a copy that
  does not match is made again.
- Any error (no write access, no disk space, a failed quantize step, a failed check) loads the original file.
- Costs: about 400 MiB of disk next to the drafter and a few seconds at the first load. Later loads only check the hash.
- Unset: the device rule `auto_draft_quant` in `device_rules.h` (NVIDIA GPUs that share the memory of the CPU, compute
  capability 11.0 or newer). `LLAMA_LOCALAI_DRAFT_QUANT=1` or `localai_draft_quant:true` turns it on for any load.
  `LLAMA_LOCALAI_DRAFT_QUANT=0` or `localai_draft_quant:false` loads the file as it is.
- When the device rule turns it on, the server writes `LLAMA_LOCALAI_DRAFT_QUANT=1`, so the report of loaded switches
  shows it on.
- Discrete cards: the device rule keeps it off (the drafter is loaded as it is). It has not been measured on a
  discrete card.

Why. The drafter reads all its weights at every drafted round. Q8_0 halves the bytes of a BF16 file. Qwen4-35B-A3B,
DFlash2 drafter: 754 MiB (BF16) to 401 MiB (Q8_0). One stream decoded 3.5% to 4.8% faster on Jetson Thor with the
copy; greedy output was equal on 24 of 24 prompts.

Measurements:

NVIDIA GB10 (SM clock 2,184 to 2,197 MHz), Qwen4-35B-A3B NVFP4, the BF16 DFlash2 drafter file in both arms, the
default load (batch 2048 managed by the server, ubatch at its default, 8 slots, context 98,304), on the tree of this
commit with the plain-hold and gate-memory rules before it. Cells in one server in the order struct1, docs1, conv1,
docs8, struct8; two boots per arm in ABBA order. Client tokens/s per stream, Automatic (the Q8_0 copy) against
`LLAMA_LOCALAI_DRAFT_QUANT=0`:

| cell | Q8_0 copy | BF16 file |
|---|---|---|
| struct1 | 118.8 | 109.2 |
| docs1 | 99.4 | 95.4 |
| conv1 | 82.5 | 79.7 |
| docs8 | 34.0 | 32.2 |
| struct8 | 42.2 | 40.8 |

Jetson Thor (same model and drafter, cells struct1, docs1, docs8, struct8 in one server, two to four boots per arm):
struct1 93.3 against 91.8, docs1 83.1 against 80.8, docs8 22.3 against 22.6, struct8 27.4 against 27.8. The Thor
8-stream cells are inside the spread of the boots (docs8 22.1 to 22.9, struct8 26.1 to 28.0). The first load made
the copy in 2.3 s. Later loads took 0.85 s for the check.

Discrete GPUs: not measured. With the switch unset they load the file as it is. To turn it on for a class, measure
it and change `auto_draft_quant` in `device_rules.h`.

### The plain hold of the many-stream verdict (draft_policy.h, LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX)

The many-stream path (`plan_multi`) measures 16 steps with drafts against 8 plain steps and drafts while
`(1 + accepted per slot) * plain step / step with drafts` is at least `multi_margin` (1.03). A lost verdict held
plain decoding for `multi_backoff_min` (32) steps, doubled at each loss up to 512, and the hold stayed with the
number of streams, not with the requests. Two changes, on by default:

- A loss by less than the margin (a ratio from 1/1.03 to 1.03) keeps the hold at 32 steps. Over 16 steps the
  accepted drafts of 8 streams move the ratio by about 4%, so such a verdict says "level", not "plain wins".
- When half of the streams of this number of streams are new requests since the verdict, a hold over 32 steps
  ends at 32 steps. The acceptance belongs to the text of the requests that were measured.

Why: Jetson Thor, Qwen4-35B-A3B NVFP4 with DFlash2, 8 streams. Documents were level (verdicts 0.95x to 1.07x), the
hold doubled, and it went on into the next structured requests, where drafting gave 1.2x: 41 to 43% of their steps
were plain in one build, 5 to 23% in another, from the order of the verdicts alone. The token of every step is
the target's own pick, so the replies do not depend on this rule beyond the draft length (see "Rules for 0017").
`LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX=0` restores the old hold.

NVIDIA GB10 (SM clock 2,184 to 2,197 MHz), the Q8_0 drafter, two boots each, documents then structured requests at
8 streams in one server: drafting pays clearly here (verdicts 1.26x to 1.61x at 8 streams), so the fix acts only on
the tails at 2 to 4 streams. struct8 40.0 tok/s per stream with the fix, 37.5 without (6.7% faster; boots 37.5 and
42.5 against 37.5 and 37.4), docs8 32.1 against 33.8 (5.0% slower in the mean, inside the spread of the boots
without the fix: 35.8 and 31.7). One stream does not use this path.

NVIDIA GB10 again (SM clock 2,184 to 2,197 MHz), the default load (batch 2048 managed by the server, ubatch at its
default, 8 slots, context 98,304), the BF16 DFlash2 file through `localai_draft_quant`, with the gate-memory rule of
the next commit. Cells struct1, docs1, conv1, docs8, struct8 in one server; two boots per arm in ABBA order. Client
tokens/s per stream, with the fix against without: docs8 34.0 against 33.6 (1.2% faster), struct8 42.2 against 42.6
(boots 41.5 and 42.9 against 42.6 and 42.6), docs1 99.4 against 99.6, conv1 82.5 against 82.5. struct1 118.8
against 122.5 is one stream, which does not use this path; its spread comes from when the acceptance gate opens
(boots 111.9 and 125.8). Jetson Thor (two to four boots per arm): docs8 22.3 against 21.8, struct8 27.4 against 26.9,
docs1 and struct1 level. No cell is slower beyond the spread of the boots.

### The acceptance gate forgets the earlier requests (draft_policy.h, LLAMA_LOCALAI_SPEC_GATE_FORGET)

The acceptance gate (`localai_draft_accept_gate`, and the gate of one stream with `localai_dflash_one_stream`) counts
the verified drafts of all slots with `gate_decay` 0.993, a memory of about 140 verified drafts. At one stream that is
more than a whole request, so the gate opened by a structured request stayed open through the next documents. On
NVIDIA GB10 (Qwen4-35B-A3B NVFP4, DFlash2, one stream), documents after structured requests drafted 1,202 tokens for
768 emitted (acceptance 0.41), against 848 (0.56) when the gate closed in time.

When half of the decoding streams are new requests and the gate is open, the verified drafts of the new requests
are also counted apart. After 48 of them (`gate_fresh`), if their score is under the close mark (0.79), the gate
closes and keeps only them as its memory; else nothing changes. A closed gate keeps its memory: opening still
needs `gate_min_seen` (48) verified drafts. The check waits for 48 drafts because the first drafts of a reply
accept less on all text: a first version that shrank the old memory to the weight of 12 drafts closed the gate at
the start of the next structured request too (structured text 13% slower on GB10). The target verifies every draft
token. `LLAMA_LOCALAI_SPEC_GATE_FORGET=0` keeps one memory for all requests.

Where it acts: only where the acceptance gate runs. By default, that is one stream with a DFlash-family drafter
under `localai_dflash_one_stream`, whose device rule turns it on for NVIDIA GPUs that share the memory of the CPU,
compute capability 11.0 or newer. The gate also runs where `LLAMA_LOCALAI_SPEC_ACCEPT_GATE=1` is set by hand. A
discrete card has no gate by default, so this rule does not change it; it has not been measured on one.

NVIDIA GB10 (SM clock 2,184 to 2,197 MHz), Qwen4-35B-A3B NVFP4 with the DFlash2 drafter (its Q8_0 copy in both arms),
the default load (batch 2048 managed by the server, ubatch at its default, 8 slots, context 98,304), on the tree of
this commit with the next one (`localai_draft_quant`). Cells in one server in the order struct1, docs1, conv1, docs8,
struct8; two boots per arm in ABBA order. Client tokens/s per stream, on against off:

| cell | on | off |
|---|---|---|
| struct1 | 118.8 | 116.5 |
| docs1 | 99.4 | 93.3 |
| conv1 | 82.5 | 82.6 |
| docs8 | 34.0 | 32.8 |
| struct8 | 42.2 | 37.8 |

### The acceptance gate opens on the drafts of a new request (draft_policy.h, LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN)

A closed gate opened only after `gate_min_seen` (48) verified drafts over its long memory (`gate_decay` 0.993). After
earlier text that accepted less, structured requests at one stream reached the open mark (0.84) after about 120
verified drafts, often after the request was over. On NVIDIA GB10 (Qwen4-35B-A3B NVFP4, DFlash2, one stream), two
boots of one build gave struct1 112 and 126 tokens/s per stream, by when the gate first opened.

While the gate is closed and half of the decoding streams are new requests, the drafts of the new requests are also
counted apart. After 24 of them (`gate_fresh_open_n`), and once more after 48, a score of 0.84 or more opens the gate
with those drafts as its memory. Then the close mark (0.79) and the fresh-evidence close check apply as before. The
target verifies every draft token. `LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN=0` opens on the long memory only.

Where it acts: only where the acceptance gate runs (by default one stream under `localai_dflash_one_stream`, NVIDIA
GPUs that share the memory of the CPU at compute capability 11.0 or newer). A discrete card has no gate by default.

The unit sim (`test_gate_fresh_open`, random acceptance, 400 seeds) has 3 prose requests, 4 structured, then documents
and prose. The first structured requests are 7% and 12% faster, and no request is more than 1.5% slower. Prose opens
the gate in under 6% of its rounds.

NVIDIA GB10 (Qwen4-35B-A3B NVFP4, DFlash2 drafter, SM clock 2,184 to 2,190 MHz). Four boots per arm in ABBA order;
off means `LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN=0`. Client tokens/s per stream. A cell is one warm-up request and three
measured requests on different prompts, so the numbers below are the mean of the three, with the median in brackets:

| cell | off | on |
|---|---|---|
| struct1 | 121.2 (121.1) | 144.1 (121.5) |
| docs1 | 94.2 (99.0) | 93.9 (99.2) |
| conv1 | 82.9 (82.6) | 83.1 (82.6) |
| docs8 | 32.7 (32.4) | 33.4 (33.2) |
| struct8 | 40.7 (41.7) | 41.1 (41.0) |

On, the first measured struct1 request runs at 205.0 tokens/s against 135.6 tokens/s in all four boots, so it is 51%
faster: the gate opens within that request. The next two requests are level, because the long memory has opened
the gate by then in both arms. The other cells are level within the spread of the boots.

### No false rests of the drafter on the fixed-length path (draft_policy.h)

Where the many-stream path drafts a fixed length (GB10 and Jetson Thor, `multi_fixed`), a rest of the drafter is followed by 32 plain "wake" steps before it drafts again, because a drafter that skipped batches cannot catch up. Two kinds of step were booked as rests although the drafter had processed everything:

1. The end of the earlier requests and the start of new ones. The last tokens of a reply leave no room to draft, so those steps rest the drafter; then the next requests arrive together, and the drafter reads their prompts with the target. When every stream of a round is a new request and no prompt went by while the drafter rested, it holds all that these streams decode: no wake (`plan_multi`, like `mode_controller::new_request` at one stream).
2. A step where every slot still holds a draft to verify (the drafts made at the end of a prompt): no slot may draft, but the batch carries the drafts, so the server runs the drafter on it. A paused step whose batch has more tokens than slots is not a rest (`policy::observe_step`, `mode_controller::undo_rest`).

A real pause still wakes for 32 steps. In the per-step logs of GB10 at 4 streams the wakes made 25% of the rounds plain, and a replay of the same rounds without them gave 0.189 tokens a ms against 0.175 (8% faster); at 8 streams 2%. The model verifies every draft token. `LLAMA_LOCALAI_SPEC_PENDING_REST=1`, env only, restores the old reading.

Measured, Qwen4-35B-A3B NVFP4, greedy, 2 alternated rounds, decode tokens per second per stream, old reading against the fix (kinds of text: documents, conversation, prose):

| cell | GB10 (SM 2,184 to 2,190 MHz, capped) | Jetson Thor |
|---|---|---|
| docs, 1 stream | 94.3 and 99.0 (5% faster) | not run |
| conv, 1 stream | 88.0 and 88.1 (equal) | not run |
| prose, 1 stream | 82.7 and 83.2 (1% faster) | not run |
| docs, 4 streams | 52.2 and 53.6 (3% faster) | 37.4 and 39.2 (5% faster) |
| conv, 4 streams | 42.8 and 43.7 (2% faster) | 33.7 and 34.5 (2% faster) |
| prose, 4 streams | 40.3 and 43.1 (7% faster) | 33.2 and 34.5 (4% faster) |
| docs, 8 streams | 32.9 and 33.3 (1% faster) | 24.0 and 24.7 (3% faster) |
| conv, 8 streams | 30.2 and 30.6 (1% faster) | 22.2 and 22.1 (equal) |
| prose, 8 streams | 29.6 and 29.8 (1% faster) | 22.6 and 22.9 (1% faster) |

The log shows the cause gone: on GB10 the old reading logged 9 rests in a round and the fix none; on Thor 400 plain 4-row steps and 167 plain 8-row steps became 15 and 8. GB10 one stream counts because there one stream takes the many-stream path.

Where the path measures its length instead (`len_tune`, NVIDIA cards with their own memory) the old reading stays: there the same two changes decoded 1% to 4% slower at 4 and 8 streams on an RTX 5090 (Qwen4-35B-A3B NVFP4, 3 alternated launches, decode tokens per second per stream, old reading against both changes: 512 prompt 4 streams 179.3 and 174.6, 4096 4 streams 177.3 and 172.3, 512 prompt 8 streams 111.7 and 106.8, 4096 8 streams 78.4 and 76.5; one stream 405.0 and 403.5, 332.4 and 334.2), so that path runs the code of the earlier build.

Unit tests (`draft_policy_test.cpp`): a simulated round of base + row cost x streams x length + drafter cost x length and a per-position acceptance, 2, 4 and 8 streams, acceptance 0.45 to 0.92, row cost 600 to 3000 microseconds: the priced length decodes within 5% of the best fixed length and never more than 1% below the fixed length of 3; on a text whose acceptance alternates every 300 rounds between 0.92 and 0.45 it is more than 5% faster than the best fixed length; a trap in which longer rounds accept little falls back to the floor (the fallback is logged); one stream keeps the floor length; rounds of a new length that cost 6 times more do not price it out; new requests after a rest of the earlier ones draft at once and a step of pending drafts gives no wake, on the fixed-length path only; a real pause still wakes.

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
- Paired probes, with the wide MTP drafts of 0311 (`LLAMA_LOCALAI_MTP_WIDE=1`,
  the Thor default; `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=1` or `0` forces them on
  or off). A window of 48 steps holds one to three replies when a draft has up
  to 16 tokens, and two replies can differ by a factor of 5 in tokens per step,
  so the windows compared the two heads on different text. On Thor the guard
  then kept the full head on most steps (in 15 of 18 measured passes, 12% to 30%
  of the steps were on the shortlist), although the shortlist was faster on every kind of text: the
  drafter waited 2.7 ms for each drafted token with the full head and 1.2 ms
  with the shortlist. This was the cause of the cells of the second pass that
  moved between rounds (rules for 0311). A paired probe changes the head every
  4 steps for 16 segments, in the order shortlist, full, full, shortlist, so
  both heads see the same replies, and it decides on the sums of that probe
  alone (the full head must be 10% faster to win). The server starts on the
  shortlist and probes after 128 steps. A probe costs 32 steps on the losing
  head (one probe in a table reply made that reply 12% slower), so a probe that
  keeps the head doubles the wait for the next one, from 512 to at most 2048
  steps, and a probe that changes the head sets it back to 512. Text that the
  shortlist stops covering is found within one wait and one probe.
  Without the wide drafts the windows stay as they are.
  A first probe could still take the full head by chance. It is 32 steps on each head,
  about one reply, and the tokens per step of a head move by 30% to 50% along one reply.
  On GB10 (Qwen4-35B-A3B NVFP4, drafted docs, one stream) 4 boots of 22 had a first
  probe, in the first docs reply, in which the full head looked 15% to 25% faster (shortlist 76 to
  85, full 95 to 97 tokens per second); the guard then held the full head for the docs
  cells, 13% to 15% slower per round (31.3 against 27.2 ms), because the full head costs about 1.5 ms
  more for each drafted token (3 drafts: 4.5 ms of 27 ms) and gives 3% to 5% more tokens
  per round. Three rules (`draft_vocab_policy.h`, tests in `draft_vocab_policy_test.cpp`):
  cost (`full_pays()`: the full head wins a probe only if its tokens per step rise by more than
  the drafter time it adds, measured in the probe, as a share of a shortlist step; a stall that
  only slows the shortlist steps cannot make it win), vote (the shortlist stays until two probes
  in a row say full, the second `confirm_wait` = 64 steps after the first, on other text; a probe
  that keeps the shortlist clears the vote; one probe is enough to go back to the shortlist) and
  load (a probe in which the number of decoding slots changes is dropped and repeated after
  `confirm_wait` steps, at most `max_discards` = 2 times in a row). The cost rule alone does not
  reject the recorded probes (their own tokens per step differ by 50%, the whole run's by 5%):
  the vote does, by asking for the same result on other text. Paired probes with
  the ceiling of 6 (`LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=1`) were faster on Thor
  (all prompts +6.5% to +8.6% in the first pass, +2.1% to +7.4% in the
  second) with one cell slower in every round (list copy -6%); that default
  is a separate change, not measured on GB10.

LocalAI sets the fields from the model option `spec_vocab_trim` in
`grpc-server.cpp`: `auto` (for `draft-mtp` only), `auto` (for `draft-mtp` only; the default, `draft_vocab_policy::default_mode`), `off`, a number, or
the path of a list file. A `--spec-draft-vocab` passthrough flag sets the same
fields when the option is not set. Unit tests: `draft_vocab_policy_test.cpp`.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| V1 | `vocab_subset` in `llama.h`, `llama-context.cpp`, `llama-graph.cpp` (0018) | The reduced head: parameters, the copy at load, the multiplication and the scatter in `build_lora_mm`. |
| V2 | `llama_set_draft_vocab`, `vocab_subset_active` (0019) | Run-time switch of the draft context; `llm_graph_params::allow_reuse` compares the shortlist pointer. |
| V3 | `vocab_derive` in `speculative.cpp` (0019) | Builds the ids when no file is given, before the draft context is created (for a draft model after it is loaded, for MTP against the target model). It clears `vocab_auto` when there is no shortlist. |
| V4 | `spec_vocab` in `server-context.cpp` (0019) | Tokens, step time, drafter time and the number of decoding slots of each step go into the controller; a change of head calls `llama_set_draft_vocab` on the draft context. Only decode-only steps with a draft count. The log line `spec_vocab_trim: ... head (tokens/s: shortlist S, full F) votes for the full head V, probes dropped D` is printed when the head changes and when a probe ends. 0093 and 0361 carry the lines around it as context. |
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

See also 0110 for the host memory estimate when the loader maps the
per-layer embedding table and caches complete expert layers on the GPU.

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

The early trigger is also the reason for 0119. With it, the kernels after a
dense MMVQ node are resident while that node still runs, so an SM no longer
drains between the MMVQ and the kernels that follow. A non-coherent load
(`ld.global.nc`, SASS `LDG.E.CONSTANT`) of the activation scratch can then hit
a line that an earlier node left in the L1 of that SM. See the rules for 0119.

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

## Rules for 0119 (CUDA MMVQ activation loads under PDL)

Scope: the CUDA backend, NVIDIA Hopper and newer (`GGML_CUDA_USE_PDL`).
`ggml/src/ggml-cuda/vecdotq.cuh` (the `block_q8_1 * bq8_1` argument of all
23 `vec_dot_*_q8_1` functions) and the `vec_dot_q_cuda_t` typedef in `mmvq.cu`.
`GGML_CUDA_RESTRICT` is `__restrict__` everywhere except on Hopper and newer
with PDL, where it is empty (upstream ggml-org/llama.cpp#24030). The patch only
swaps `__restrict__` for it on the activation argument. Weights keep
`__restrict__` and their non-coherent loads: no kernel of the graph writes them.

The problem. `griddepcontrol.wait` makes the writes of the earlier kernels
visible to the kernel that waits. PTX allows `ld.global.nc` only for data that
does not change while the kernel runs. Under PDL the activation (the q8_1 rows
that `quantize_q8_1` writes) changes while the waiting kernel is resident. A
non-coherent load can return an old line from the L1 of the SM. This is the
hazard that the Rust engine loopy found (stale `__ldg` after the wait moved its
MTP acceptance). In upstream code the kernel arguments are already protected,
but `vec_dot_*_q8_1` took `const block_q8_1 * __restrict__ bq8_1`, and the
compiler used that for the loads of the activation after inlining.

Evidence (CUDA 13.0, sm_110a, `cuobjdump -sass` of the `ggml-cuda` objects of
the series at the pin, 9403 kernels):

- The wait is `ACQBULK`, the trigger is `PREEXIT`. A probe kernel with
  `cudaGridDependencySynchronize()` and a `const float * __restrict__` read
  gives `ACQBULK` then `LDG.E.CONSTANT`; without `restrict` it gives `LDG.E`.
- No kernel has a global load (`LDG`) before `ACQBULK`. The only access before
  the wait is the 0014 `prefetch.global.L2` of weights.
- Dense `mul_mat_vec_q` instances with `LDG.E.CONSTANT` after the wait, before
  0119: Q2_K, Q3_K, Q6_K, IQ4_NL, IQ4_XS, MXFP4, NVFP4, Q1_0, Q2_0 (all
  `ncols_dst` 1 to 8). The loads at stride 36 bytes from the q8_1 pointer are
  the activation. After 0119 these instances have none. Q4_0, Q4_1, Q5_0,
  Q5_1, Q8_0, Q4_K and Q5_K already used plain loads. The IQ1, IQ2 and IQ3
  types keep `LDG.E.CONSTANT` of their constant lookup tables, which nothing
  writes, and read the activation with plain loads.
- Not changed by 0119, listed so that the next audit starts from them:
  `mul_mat_vec_q_moe` and `localai_mul_mat_vec_q_moe_group` keep non-coherent
  loads after removing `restrict` on `bq8_1` (other `restrict` arguments);
  `flash_attn_tile`, `k_get_rows`, `k_set_rows_quant`, `quantize_mmq_q8_1`,
  `concat`, `cpy_f32_q`, `mul_mat_q_few` carry `LDG.E.CONSTANT` after the wait
  too. They are upstream code, or 0015, and their predecessor triggers at its
  start already (upstream `quantize`, `norm`, `rope`).

Result on NVIDIA Thor (sm_110, CUDA 13.0), `LLAMA_LOCALAI_PDL_STAGE` 0 and 1
and `GGML_CUDA_PDL=0`, 5 runs each, SmolLM3-3B Q4_K_M and Qwen3-0.6B Q4_K_M
(both contain Q6_K tensors):

- Greedy text of 400 tokens: identical in all 15 runs per model, before and
  after 0119. The batch-1 perplexity chunks (6 chunks of 128) are identical.
  So the hazard did not show on this hardware in these runs; the patch removes a
  load that the PTX rules do not allow, it does not fix a seen failure.
- Speed, `llama-bench -p 4096 -n 128 -r 3 -fa 1`, 3 alternated repeats, medians
  of t/s (before, after): SmolLM3 pp4096 2957 and 2955 (-0.1%), tg128 96.9 and
  96.8 (-0.1%); Qwen3-0.6B pp4096 10723 and 10755 (+0.3%), tg128 280.0 and
  280.6 (+0.2%). Spread under 1.5%.

Drop it when the pin takes `GGML_CUDA_RESTRICT` (or no `restrict`) on the
`bq8_1` argument of the `vec_dot_*_q8_1` functions. Re-run this check after a
bump: dump the SASS of `mmvq.cu.o` for `sm_110a` and `sm_121a`, and list the
`mul_mat_vec_q` instances with `LDG.E.CONSTANT` after `ACQBULK`; only
instances of the IQ1, IQ2 and IQ3 types (lookup tables) may remain.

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

Draft acceptance with the changed verify windows (NVIDIA Thor, switch off
against on, `llama-server`, one stream, greedy, 8 requests of up to 384
tokens, 3 runs; drafts below are the largest number per step):

| Model and drafter | Accepted, off / on | Decode t/s, off / on |
|---|---|---|
| Qwen4-35B-A3B (mostly Q6_K and Q5_K), MTP, 6 drafts | 80.3% / 81.5% | 63.2 / 64.0 |
| Same, MTP, 3 drafts | 70.5% / 68.6% | 60.5 / 60.1 |
| Same, DFlash2, 7 drafts | 38.8% / 41.6% | 57.1 / 59.5 |
| Qwen3-8B Q4_K_M, Qwen3-0.6B draft model, 1 draft | 82.3% / 81.7% | 51.0 / 54.8 (+7.5%) |
| Same, 2 drafts | 74.6% / 75.0% | 53.7 / 63.2 (+17.6%) |

No loss of acceptance was found: the differences have both signs, and on the
requests whose text is the same with both settings the total accepted count
differs by 3 tokens or less and the total rate by 1.3 points or less (one
DFlash2 request alone went from 91% to 85%). The Qwen4 differences in t/s are not a gain of the patch,
because the texts differ. Drafted greedy text differs from plain greedy text in
3 to 5 of the 8 requests with the switch off as well as on, so verify batches
are not exact either way. With no drafting, the switch changed the Qwen4 text
in 5 of 8 requests and did not change the Qwen3 text.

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

Since 0375 the default (switch unset) also needs the window to share experts:
the expected entries per distinct expert must be at least 1.15 (see "Rules for
0375"). `1` still forces the grouped kernel for every shape.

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
vocabulary the fill and the top-k select over it are host time between two
decode steps, paid once per sampled row: per slot at every step, and per
row of a speculative verify. 0021 picks, per sampler at init, one of two
shortcuts:

- Argmax. The chain ends with the greedy sampler (the condition of
  `common_sampler_init`: temperature 0, or top-k 1 last), and every other
  sampler in it keeps the largest logit (top-k, top-p, min-p, top-n-sigma,
  temperature) or is a no-op in its configuration. `common_sampler_sample()`
  returns the argmax of the row, found in two passes over fixed-width lanes
  that the compiler vectorizes. The candidates are built from the same row,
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

Exactness: both shortcuts give the upstream token, ties included. Upstream's
top-k with `k <= 128` is `std::partial_sort`, a heap select: it acts only on a
value larger than the smallest of the `k` it holds. The header calls the same
function, with the same comparison, on the first `k` logits and those larger
values, in row order, so equal logits come out in upstream's order. Above 128
upstream sorts in buckets, so the prefix gives up on a tie at or above the
`k`-th largest logit. The argmax gives up on a tie at the largest logit, and
the row then takes the top-k prefix when the chain has one, else the upstream
path. Both give up when the row has a NaN and when a backend sampler already
worked on the row. They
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

`sampling.cpp` gets 24 added lines and loses none; the header has 280.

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
7. `llama_token_data_array_partial_sort_inplace()` runs `std::partial_sort`
   with `a.logit > b.logit` for `npartial <= 128`. Another algorithm or
   comparison changes the order of equal logits, and the prefix must follow it.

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

Ties in the prefix and the vectorized argmax were measured as two builds of
the series, before and after, both with the switch on. The argmax and the top-k
scan were most of the host time between two decode steps: on Thor the plain
argmax of one 248K-token row took about 1 ms inside the server. NVIDIA GB10,
Qwen4-35B-A3B Q4-class GGUF, `llama-server -np 16 --kv-unified`, drafts of 7
(`draft-dflash2`) and 3 (`draft-mtp`), 384 tokens per request, tokens per
second, medians of 3, the change in percent over an editing, a code and a prose
prompt:

| Setup | Greedy, top-k 1 | Temperature 0, default chain | Temperature 0.8 |
|---|---|---|---|
| `draft-dflash2`, 1 stream | +1.0% to +6.6% | +1.7% to +6.5% | +1.8% to +7.0% |
| `draft-mtp`, 1 stream | +1.3% to +1.8% | +1.3% to +4.4% | +2.1% to +4.3% |
| no draft, 1 stream | +0.6% to +2.3% | +1.3% to +2.2% | +2.0% to +4.4% |
| no draft, 8 streams (code, prose) | +6.4%, +8.3% | | +6.9%, +8.1% |

No cell was slower. The outputs of both builds and of the upstream path
(`LLAMA_LOCALAI_FAST_SAMPLE=0`) were identical in all 31 cells, temperature 0.8
with a fixed seed included.

On Thor the same two builds measured +2.3% to +10.6% with `draft-dflash2`,
+2.3% to +4.9% without a draft at 1 stream and +9.2% to +11.5% at 8 streams,
outputs identical in all 22 cells (`draft-mtp` not compared there).

A request with a logit bias, `ignore_eos` among them, still takes the upstream
path: a benchmark that sets it measures neither shortcut.

## Rules for 0108 (greedy token IDs on CUDA)

For a vocabulary of 248,320 tokens, copying four rows of float logits
to the host transfers 3,973,120 bytes per decode step. The server needs
only 16 bytes if every row has a unique winner and no caller needs the
logits. Patch 0108 lets the server ask for those IDs for one decode call.
It leaves ordinary llama.cpp callers and the public logits API unchanged.

- The batch must contain four to eight independent text tokens, one per
  generating slot, in a single microbatch in output order. The model
  must use one CUDA GPU with compute capability 8.0 or 12.0.
  The rows must be contiguous float32 values with this vocabulary size.
- Every sampler must qualify for the 0021 greedy shortcut at temperature
  zero. Prompts, active speculation, embeddings, grammars, logit biases,
  probability requests and backend sampling all use the usual path.
  Qwen4 defaults to temperature 1 in LocalAI. Only greedy requests can
  qualify. If you send protobuf requests directly, use `TypicalP=1` to
  match LocalAI. A zero value enables another sampler and excludes 0021
  from the greedy shortcut.
- A configured drafter excludes the batch unless it pauses. The
  automatic n-gram drafter from 0093 can pause while multiple streams
  generate. Only its direct mode qualifies, with no draft context and no
  pending draft tokens, probabilities or verification indices on any
  slot. Resuming the drafter restores the usual path. A text-only MoE
  model with resident experts and no explicit drafter takes this pause
  by default above one stream. To test without drafting, set
  `spec_type:none`.
- Patch 0112 also permits greedy IDs while automatic MTP pauses for
  eight short requests. The target still writes the hidden states.
  See "Rules for 0112" for the conditions.
- The two CUDA reductions compare ordered float bits to preserve
  subnormal values with fast math enabled. Positive and negative zero
  compare equal. A tie for first place, a nonfinite winner or any NaN
  restores the full transfer for the entire batch before sampling.
- The IDs belong to one batch view. No device pointer survives the call.
  Keep the eligibility checks in sync with all consumers in `post_decode`
  and `common_sampler_sample`. A new consumer of logits or candidates
  must exclude its requests before decode.

After `prepare.sh`, run `bash tests/greedy-rows.sh llama.cpp sm_120` on
an RTX 5090 or use `sm_80` on an A100. The test compares both reductions with the CPU argmax in
0021 for all five batch sizes. Include a server test with simultaneous
greedy requests, then repeat with log probabilities and nonzero
temperature to check the fallback. The switch report covers 0021 on all
backends. It does not indicate whether a specific batch ran on CUDA.

### A100 check for 0108

On an A100 SXM4 40 GB, we compared 0108 with the CPU shortcut in 0021.
We used one instrumented build of `llama-server` at `d6affb538d63`.
Qwen4-35B-A3B APEX I-Balanced v2 kept the per-layer token embedding on
the CPU. Eight slots shared an 8,192-token context. Drafting was off.
Each request used a 128-token prompt and generated 96 tokens at
temperature zero. We reversed launch order for the second pair.

| Streams | Entire burst (tokens/s) | Median paired change | Per-stream decode change |
|---|---|---|---|
| 4 | 192.97 → 201.09 | +3.62% | +5.39% |
| 8 | 256.68 → 271.82 | +5.42% | +10.00% |

All six bursts per setting improved after warmup. Independent bursts
can change request order. Responses varied even across repeated CPU
runs. With fixed request order, all 1,152 IDs at four streams and 2,304
at eight matched. A separate check compared 1,316 GPU selections with
the CPU argmax on the same logits. All matched.

### RTX 5090 check for 0108

We compared GPU selection with the CPU shortcut in 0021 in the same
instrumented build of `llama-server` at `d6affb538d63`. We used
Qwen4-35B-A3B with NVFP4 gate and up tensors, Q5_K down tensors and
the per-layer token embedding on the CPU. The context was 32,768 tokens.
Each stream sent a 512-token prompt and generated 128 tokens at
temperature zero. We alternated launch order and measured three bursts
per launch after warmup. We repeated runs with swap or request-time disk
reads, including a replacement pair at eight streams.

| Streams | Aggregate decode (tokens/s) | Entire burst (tokens/s) | Time to first token (ms) |
|---|---|---|---|
| 1 | 218.78 → 219.02 | 192.50 → 193.02 | 82.20 → 82.44 |
| 4 | 554.45 → 588.16 | 438.94 → 456.12 | 248.08 → 260.87 |
| 8 | 806.67 → 873.78 | 583.68 → 624.74 | 507.77 → 518.50 |

The table shows medians across six bursts per setting. Decode and
whole-burst throughput improved in all six pairs at four and eight
streams. One stream never selected IDs on the GPU. First-token latency
varied. At four streams the median paired increase was 11.11 ms.
Prompt evaluation alone took 10.56 ms longer in the median pair, before
the first eligible decode step. These runs do not establish a latency
benefit.

With fixed request order, the CPU and GPU returned identical IDs for
1,536 tokens at four streams and 3,072 at eight. Switching between one
and four streams with automatic n-gram drafting produced the same 1,408
IDs, including when drafting resumed. Forcing one invalid ID in each
of 508 batches restored CPU sampling and matched all 1,536 ordered IDs.
Independent requests can reach the scheduler in different orders.
In the timed bursts 8 of 24 responses at four streams and 14 of 48 at
eight matched byte for byte. Even two CPU runs matched only 6 of 12
and 8 of 24 respectively.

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
5. Pin 87fc32a54: upstream replaced the `hash_set.size` assert at the top of
   `ggml_backend_sched_reserve` and `ggml_backend_sched_alloc_graph` with
   `ggml_backend_sched_fit_graph(sched, graph)`. Only the context lines of two
   hunks of `ggml-backend.cpp` changed (the added `use_buffers` calls are the
   same), because the patch used the old assert as context. The new
   `ggml_backend_sched_reserve_size` only measures and does not allocate, so it
   has no `use_buffers` call.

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
and do not change results.

The pin now contains ggml-org/llama.cpp#33019, with the split and the `<=`
cutoff on for every GPU. 0024 carries only its switch header: its switch
changes nothing and reports on, and the hooks G2 and G3 below are gone. 0025
keeps hook L1, now on upstream's `<=` line, so that the cutoff is automatic on
Thor only. The text about the split below is the record of the earlier pins.

At the pin d01252fb5, `llama-bench -ngl 99 -fa 1 -n 128 -r 3`, Q4_K_M, 4
rotating rounds, median tg128 change against the previous pin:

| Model | GB10, `<=` | GB10, this patch | RTX 5090, `<=` | RTX 5090, this patch |
|---|---|---|---|---|
| OLMoE-1B-7B | -2.4% | +0.1% | +2.5% | 0.0% |
| Qwen2.5-3B | -2.6% | +0.1% | +1.3% | 0.0% |
| Qwen3-30B-A3B | -1.5% | +0.2% | +0.9% | +0.1% |
| Qwen3-8B (long rows) | +0.1% | 0.0% | 0.0% | 0.0% |

The RTX 5090 gains with `<=`. An automatic value per GPU is open work.

Source: ggml-org/llama.cpp#33019,
0024 from head `73728b85d22f5627ddd465d333460f4cefd8aed4`, 0025 from the first
revision `8d9e8f29990360ac1ee43e7863ce9df4bf7a519c`.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| G1 | `localai_split_gate` in `common.cuh` | The switch value in the fusion arguments of the kernel. |
| G2 | `split gate loop below (0024)` in `mmvq.cu` | The first loop skips the gate weights when the switch is on and `small_k`. |
| G3 | `the gate weights of all rows in their own loop (0024)` | The second loop. It must stay before `localai_pdl_stage_trigger()` (0014), which says that all inputs are read. |
| G4 | `localai_split_gate_enabled(device, src0, ids != nullptr)` in `ggml_cuda_mul_mat_vec_q()` | Sets G1. |
| L1 | `localai_small_k_inclusive(device)` in `should_use_small_k` | Takes `small_k` also when the row fills exactly one loop iteration. |

Automatic enables both changes on Thor (SM 11.0 and IGPU). Check the device
type after a pin change. Only the separate `integrated` field is cleared.
On other NVIDIA GPUs with compute capability 8.0 or higher, automatic enables
the split only for dense Q4_K rows with 1536 columns or dense Q3_K or
IQ4_XS rows with 2048 columns. The small row cutoff
and fusion requirements still apply. The model and environment switches
override the defaults independently. Use 0 for upstream behavior or 1 to
enable the corresponding change.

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

The [author of #33019](https://github.com/ggml-org/llama.cpp/pull/33019)
measured the split alone on an RTX 3060 with CUDA 13.5. Qwen2.5 1.5B
Q4_K_M improved from 220.10 to 244.56 tokens/s (+11.11%). The author used
`llama-bench` tg128 with four rounds of three repetitions. Qwen2.5 3B
gained 20.8% with Q3_K_M and 13.4% with IQ4_XS. Longer rows did not
benefit. With the `<=` cutoff and the split together, the author reports
gains of up to 5.9% on more models (Qwen2.5-3B Q4_K_M, OLMoE, Llama 3.2
1B); a reviewer measured 1.4% to 1.8% slower decode for Llama-3.1-8B with it on
an RTX 5090 and a slowdown of the cutoff alone on all six models tried on GB10.

In LocalAI tests on an RTX 5090, Qwen2.5 1.5B Q4_K_M decode improved from 802.42 to
810.75 tokens/s with the split alone. Six rotating rounds of tg128 with
seven repetitions each gave paired changes of +0.99% to +1.08%. All three
128-token greedy responses matched. The test confirmed a fused Q4_K split
at 1536 columns. It held the inclusive cutoff off. Keep the cutoff limited
to Thor because it slowed GB10 by 1% to 3%.

A second RTX 5090 run compared Automatic with Off at 256 generated
tokens. For each starting depth, we alternated six pairs with seven
repetitions per arm. At depth 0, decode rose from 801.76 to 810.35
tokens/s (median paired gain 1.07%). With 512 prior tokens it rose from
795.27 to 803.98 tokens/s (+1.12%). All twelve pairs improved. Off,
Automatic and On produced identical IDs and text in three greedy and
three sampled 128-token replies (temperature 0.65, seed 1).

For Qwen2.5 3B Q3_K_M on the RTX 5090, forcing the split alone
improved tg256 from 498.14 to 511.40 tokens/s at depth 0 and from
491.13 to 502.09 at depth 512. The six paired gains had medians of
2.67% and 2.26%. The fused rows used Q3_K with 2048 columns.
We held 0025 off. Three greedy responses and three responses sampled
at temperature 0.65 with seed 1 matched the disabled control for all
128 tokens.

A separate build tested Automatic on the same Q3_K model. It selected
the split for dense weights with 11,008 rows of 2048 values. At depth 0,
decode rose from 498.03 to 511.04 tokens/s (+2.62% median paired change).
At depth 512 it rose from 491.08 to 501.64 tokens/s (+2.21%). All twelve
pairs improved. The six greedy and sampled replies also matched across
Off, Automatic and On.

On the same RTX 5090, Qwen2.5 3B IQ4_XS uses dense rows with 2048
columns. The split alone improved tg256 from 544.20 to 555.35 tokens/s
at depth 0 and from 534.01 to 547.28 with 512 prior tokens. The median
paired gains were 2.06% and 2.47%. All six pairs improved at both depths.
The three greedy and three sampled replies matched the disabled control.

With Automatic instead of On, the same IQ4_XS test gained 2.06% at
depth 0 (544.14 to 555.37 tokens/s) and 2.47% at depth 512 (534.07 to
547.08 tokens/s). All twelve pairs improved. The six greedy and sampled
replies had identical IDs and text across Off, Automatic and On.

## Rules for 0026 (MMVQ launch geometry on Thor)

**This patch changes output: results can differ from upstream in the last bits
(the sum of a row is added in another order).**

Status: **carried for Thor only.** It is faster on NVIDIA Thor. On GB10 it was
measured and not turned on: forced on, plain decode is slower (see "Measured on
GB10"). GB10 has its own row in the mat-vec table at the pin (a doubled warp
count for one column, and a weight prefetch that only runs on GB10). The
numbers up to that subsection are from Thor.

Scope: the single-column and few-column quantized mat-vec kernel (MMVQ), CUDA,
types Q5_K, Q6_K and Q8_0. Thor uses the generic table at the pin (4 warps, one
row per block for one column; 4 warps and 2 rows for 2 to 4 columns). The
patch gives the kernel two template parameters (fixed warps and rows, 0 keeps the
table) and launches it with a block of 1 or 2 warps and 4 rows for these shapes:

| Shape | Types | Warps | Rows per block |
|---|---|---|---|
| `MUL_MAT_ID`, one token, row length up to 2048 | Q5_K, Q6_K, Q8_0 | 1 | 4 |
| `MUL_MAT`, 1 to 3 columns, at least 2048 rows, row length up to 2048 | Q6_K, Q8_0 | 1 | 4 |
| `MUL_MAT`, 1 to 3 columns, at least 2048 rows, row length up to 4096 | Q6_K, Q8_0 | 2 | 4 |

Other shapes, 4 or more columns (MMQ takes over there) and the grouped
`MUL_MAT_ID` kernels for 2 or more tokens (0016 and the upstream kernel) keep
their geometry. The row of a matmul is added in another order (fewer warps add
up the partial sums), so the last bit of a result can differ from upstream.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| K1 | `localai_nwarps` in `mmvq.cu` | Two template parameters of `mul_mat_vec_q` and its `__launch_bounds__`: fixed warps and rows (0 = the table). |
| L1 | `localai_mmvq_geom_launch<type>` in `mul_mat_vec_q_switch_ncols_dst` | Launches the kernel with the fixed geometry and returns, or returns false and the upstream code runs. It sits after the 0016 and `moe` branches. |
| H1 | `localai-mmvq-geom.cuh` | The switch (`localai_mmvq_geom_enabled`) and the shape rule (`localai_mmvq_geom_nwarps`). 0090 reports the switch. |
| H2 | `localai-mmvq-geom-launch.cuh` | The launcher. It includes the kernel, so only `mmvq.cu` includes it. |

Default: unset runs it on Jetson Thor only (compute capability 11.0 and a
device of type IGPU, as for 0025), `0` runs the upstream geometry, `1` runs
it on every NVIDIA GPU. The report of 0090 says `on` or `off` per device.

Upstream invariants: `mul_mat_vec_q` takes `nwarps` and `rows_per_cuda_block`
from `calc_nwarps` and `calc_rows_per_block`, the shared array
`tmp_shared[nwarps-1][ncols][rows][warp]` stays under 48 KiB for these shapes
(at most 2 warps, 4 rows, 3 columns), and `ggml_cuda_kernel_launch` takes the
kernel as a function pointer. Check all three after a bump, and check that
upstream has not added a Thor row to the table.

Measured on Thor with `test-backend-ops perf` (the weights fit the L2 cache, so
this shows the latency of the kernel, not its bandwidth), microseconds per
call, the table geometry against 1 warp and 4 rows (`2/4` is 2 warps, 4 rows),
one run per cell, shapes of Qwen4-35B-A3B (hidden 2048, 256 experts, 8 used,
expert rows 512 and 2048):

| Case | Columns | Table | New |
|---|---|---|---|
| `MUL_MAT_ID` Q5_K, 512 rows, row length 2048 | 1 | 22.4 | 19.2 |
| `MUL_MAT_ID` Q5_K, 2048 rows, row length 512 | 1 | 50.0 | 23.3 |
| `MUL_MAT_ID` Q6_K, 512 rows, row length 2048 | 1 | 23.7 | 21.4 |
| `MUL_MAT_ID` Q6_K, 2048 rows, row length 512 | 1 | 64.6 | 23.4 |
| `MUL_MAT_ID` Q8_0, 512 rows, row length 2048 | 1 | 38.0 | 21.9 |
| `MUL_MAT_ID` Q8_0, 2048 rows, row length 512 | 1 | 37.1 | 23.9 |
| `MUL_MAT` Q6_K, 12288 rows, row length 2048 | 1 / 2 / 3 | 60.8 / 81.2 / 100.9 | 52.6 / 62.1 / 74.5 |
| `MUL_MAT` Q6_K, 8192 rows, row length 2048 | 1 / 2 / 3 | 40.2 / 55.1 / 68.1 | 36.1 / 43.0 / 51.4 |
| `MUL_MAT` Q6_K, 2048 rows, row length 4096 (`2/4`) | 1 / 2 / 3 | 25.5 / 25.8 / 31.2 | 19.8 / 23.7 / 27.4 |
| `MUL_MAT` Q8_0, 8192 rows, row length 256 | 1 / 2 / 3 | 16.5 / 26.5 / 29.8 | 9.1 / 11.6 / 13.8 |
| `MUL_MAT` Q8_0, 2048 rows, row length 512 | 1 / 2 / 3 | 6.5 / 9.6 / 10.5 | 5.7 / 6.6 / 7.3 |
| `MUL_MAT` Q8_0, 2048 rows, row length 4096 (`2/4`) | 1 / 2 / 3 | 25.4 / 25.6 / 30.4 | 22.2 / 22.0 / 24.8 |

Where the geometry is not used, the sweep of 1, 2, 4 and 8 warps with 1, 2 and 4
rows per block found no gain, or a loss: Q8_0 with 260 rows and row length 8192
(1 warp is 2 to 4 times slower), Q6_K with 512 or 64 rows (up to 20% slower),
and every setting with 8 warps (2 to 4 times slower). 4 warps with 4 rows
matches the table. From 4 columns the kernel is not used on Thor (MMQ), and every
setting gives the same time. The grouped expert kernel for 2 or more tokens is
not reached by the sweep.

Measured end to end on Thor, `iBalanced-v2` Qwen4-35B-A3B (Q5_K and Q6_K
experts, Q6_K and Q8_0 dense), `llama-bench -ngl 99 -fa 1 -ub 2048 -n 128 -p 2,3,4
-r 3`, 3 alternated rounds, medians, tokens per second (switch off against unset):

| Cell | Off | On | Change | Range of both |
|---|---|---|---|---|
| tg128 | 54.64 | 58.41 | +6.9% | 54.6 to 55.0, 58.3 to 58.5 |
| pp2 | 71.18 | 77.64 | +9.1% | 71.1 to 72.2, 77.6 to 77.7 |
| pp3 | 93.32 | 100.13 | +7.3% | 93.0 to 93.6, 99.7 to 100.5 |
| pp4 | 110.87 | 111.01 | +0.1% | 110.4 to 111.3, 110.7 to 111.3 |

Parts (a build with a runtime override instead of the final patch): the
expert part alone gave +2.3% (tg128) and the dense part alone +2.2% (tg128), +6.7%
(pp2), +9.9% (pp3).

`llama-server -np 1 -c 16384 -fa on`, temperature 0, 256 tokens, 3 prompts (code,
prose, question), 3 alternated rounds each, tokens per second:

| Mode | Prompt | Off | On | Change |
|---|---|---|---|---|
| plain | code | 52.09 | 56.28 | +8.0% |
| plain | prose | 52.16 | 55.78 | +6.9% |
| plain | question | 52.33 | 55.13 | +5.4% |
| MTP, 3 drafts | code | 75.32 | 76.12 | +1.1% |
| MTP, 3 drafts | prose | 57.46 | 57.44 | 0.0% |
| MTP, 3 drafts | question | 79.72 | 80.77 | +1.3% |

The MTP gain is small because most of a verify window is the expert matmul for 2
to 4 tokens, which this patch does not change. Acceptance is identical with the
switch on and off (1398 of 2319 drafts).

Exactness: `test-backend-ops test -o MUL_MAT,MUL_MAT_ID` passes 4401 of 4401 cases
with the switch on and off. Greedy output is identical with and without the
switch in the 3 MTP runs, and **differs in the 3 plain-decode runs** (after 9,
283 and 566 characters, at a token where two choices were close): the sum of a
row is added in another order. Each setting repeats itself exactly across
rounds. No perplexity run was made. The owner decides whether a change in the
last bit of a kernel result is acceptable before this is carried by default.

### Measured on GB10

Same pin and series, built for `121a-real`, one binary,
`LLAMA_LOCALAI_MMVQ_GEOM=0` (off) against `1` (on), with the model, commands and
prompts of the Thor runs. 3 alternated rounds, medians, tokens per second:

| Cell | Off | On | Change | Range off | Range on |
|---|---|---|---|---|---|
| `llama-bench` tg128 | 64.15 | 61.81 | **-3.6%** | 64.14 to 64.20 | 61.76 to 61.91 |
| `llama-bench` pp2 | 92.39 | 92.96 | +0.6% | 91.2 to 92.5 | 91.9 to 93.5 |
| `llama-bench` pp3 | 133.28 | 133.85 | +0.4% | 132.0 to 134.6 | 132.1 to 135.1 |
| `llama-bench` pp4 | 164.16 | 166.56 | +1.5% | 163.0 to 164.5 | 162.7 to 166.9 |
| server plain, code | 62.77 | 61.24 | **-2.4%** | 62.1 to 63.0 | 60.9 to 61.3 |
| server plain, prose | 62.22 | 60.91 | **-2.1%** | 61.8 to 62.9 | 60.6 to 61.0 |
| server plain, question | 62.91 | 61.10 | **-2.9%** | 61.8 to 63.1 | 60.4 to 61.4 |
| server MTP, code | 101.18 | 100.62 | -0.6% | 100.7 to 101.4 | 100.1 to 101.6 |
| server MTP, prose | 82.84 | 83.23 | +0.5% | 82.7 to 83.2 | 83.0 to 83.9 |
| server MTP, question | 85.48 | 84.05 | -1.7% | 85.4 to 85.8 | 83.5 to 85.4 |

No cell reaches +2%, and plain decode is slower outside the noise. The default
stays Thor only.

Exactness: `test-backend-ops test -o MUL_MAT,MUL_MAT_ID` passes 4401 of 4401
cases off and on, and 152 of 152 cases of the shapes of the model (1 to 8
columns). Greedy output is identical off and on in the 3 MTP prompts (the same
accepted drafts, 496 of 800 per round) and differs in the 3 plain prompts (first
difference after 457, 175 and 190 characters). Each setting repeats itself in
all rounds.

`test-backend-ops perf` says the opposite of the end-to-end runs. Microseconds
per call, median of 3 rounds for the table geometry and the patch. "Best" is the
fastest of a sweep of 1, 2, 4 and 8 warps with 1, 2 and 4 rows per block (no 8
by 4), one run per geometry (`2/4` is 2 warps, 4 rows):

| Case | Columns | Table | Patch | Best |
|---|---|---|---|---|
| `MUL_MAT_ID` Q5_K, 512 rows, row length 2048 | 1 | 10.8 | 7.3 | 6.9 (`2/4`) |
| `MUL_MAT_ID` Q5_K, 2048 rows, row length 512 | 1 | 14.1 | 7.6 | 7.6 (`1/4`) |
| `MUL_MAT_ID` Q6_K, 512 rows, row length 2048 | 1 | 10.2 | 8.3 | 7.8 (`2/4`) |
| `MUL_MAT_ID` Q6_K, 2048 rows, row length 512 | 1 | 17.7 | 8.2 | 8.2 (`1/4`) |
| `MUL_MAT_ID` Q8_0, 512 rows, row length 2048 | 1 | 10.2 | 8.7 | 7.6 (`4/4`) |
| `MUL_MAT_ID` Q8_0, 2048 rows, row length 512 | 1 | 11.7 | 8.3 | 8.1 (`1/4`) |
| `MUL_MAT` Q6_K, 12288 rows, row length 2048 | 1 / 2 / 3 | 34.7 / 35.3 / 33.0 | 19.8 / 22.4 / 30.3 | 17.9 / 22.1 / 30.0 (`2/4`) |
| `MUL_MAT` Q6_K, 8192 rows, row length 2048 | 1 / 2 / 3 | 16.8 / 18.2 / 20.6 | 12.1 / 14.3 / 20.7 | 12.2 / 14.3 / 20.5 (`1/4`, `1/4`, `2/2`) |
| `MUL_MAT` Q6_K, 2048 rows, row length 4096 | 1 / 2 / 3 | 9.8 / 9.2 / 15.4 | 8.5 / 9.1 / 15.3 | 7.8 / 8.5 / 15.3 (`4/4`, `4/4`, `2/2`) |
| `MUL_MAT` Q6_K, 248320 rows, row length 2048 | 1 / 2 / 3 | 2042 / 2041 / 1748 | 2035 / 2053 / 1799 | 1972 / 1979 / 1783 |
| `MUL_MAT` Q8_0, 8192 rows, row length 256 | 1 / 2 / 3 | 5.6 / 8.3 / 9.4 | 4.0 / 4.8 / 5.7 | 4.2 / 4.8 / 5.7 (`1/4`) |
| `MUL_MAT` Q8_0, 2048 rows, row length 512 | 1 / 2 / 3 | 3.2 / 4.0 / 4.3 | 2.9 / 3.0 / 3.6 | 2.8 / 3.0 / 3.4 (`2/4`, `1/2`, `1/2`) |
| `MUL_MAT` Q8_0, 2048 rows, row length 4096 | 1 / 2 / 3 | 9.4 / 9.0 / 13.9 | 8.7 / **11.1** / 13.8 | 8.1 / 9.0 / 13.8 |

Do not use this test to choose a geometry on GB10. The small cases keep their
weights in the L2 cache. A real decode step reads them from memory, and the one
case that is too large for the cache (248320 rows) shows no gain. That this is
why the model gets slower is an inference, not a measurement. Cases where both
settings run the same kernel differ by up to 10% between runs, so read small
differences as noise.

Not measured: a discrete NVIDIA card, other models, and the expert part and the
dense part of the patch one at a time on GB10.

## Rules for 0040 (HIP Q6_K on MMQ on RDNA3.5)

Scope: the HIP build of `ggml-cuda`, RDNA3.5 GPUs (gfx115x, for example
Radeon 8060S). New file `ggml/src/ggml-cuda/localai-rdna35-q6k.cuh` (the
switch and the shape rule), one include, one branch and one new function
(`localai_rdna35_q6k_should_use_mmq_dense`) at the end of `mmq.cu`, its
declaration at the end of `mm.cuh`, and one call in `mm.cu`.

Upstream `ggml_cuda_should_use_mmq` sends a Q6_K weight with more than 256
columns (`ne11`, the tokens of the micro-batch) to dequantize-to-F16 plus a
hipBLAS GEMM on RDNA3.5. Up to 512 columns, MMQ (int8 WMMA) is faster on
that GPU. That covers the default micro-batch of 512: the Q6_K tensors of a
Q4_K_M model (half of `ffn_down` and `attn_v`) and every weight of a Q6_K
model. From 1024 columns hipBLAS is faster again, so the patch stops at 512.

MMQ is not faster for every weight shape. One Q6_K matrix multiplication with
500 and 512 columns, `test-backend-ops perf -o MUL_MAT` with the switch on
and off, 2 alternated rounds, Radeon 8060S, ROCm 7.2.4, medians of MMQ time
over hipBLAS time:

| Input size (ne00) | Output rows (ne01) | MMQ / hipBLAS |
|---|---|---|
| 2048 | 8192, 12288 | 0.75, 0.85 |
| 4096 | 3072, 4096, 14336 | 0.93 to 0.96, 0.75, 1.01 to 1.02 |
| 12288, 14336 | 4096 | 0.77 to 0.79 |
| 2048 | 64, 512 | 1.05, 1.55 |
| 4096 | 1024, 2048 | 1.91, 1.52 |
| 1536 | 3072 | 1.63 to 1.73 |
| 3072 | 256, 1536, 3072, 4096, 4608, 9216 | 1.01 to 1.44 |

So MMQ is used only when the input size is a multiple of 2048 and the weight
has 3072 or more output rows (`localai_rdna35_q6k_mmq_shape`). Only the dense
dispatch in `mm.cu` asks with the shape, through
`localai_rdna35_q6k_should_use_mmq_dense`. The other callers of
`ggml_cuda_should_use_mmq` (the fusions of 0097, the glue and the image
paths) get MMQ, as before the shape rule. `LLAMA_LOCALAI_RDNA35_Q6K_MMQ=all`
takes MMQ for every shape, the rule before 2026-12-25. Before the shape rule,
a hybrid model whose Q6_K weights all have an input size of 3072 (NemoChonk
Nano) read a 512-token prompt about 3% slower than stock llama.cpp on
Strix Halo (prompt 766 to 782 ms against 750 to 756 ms); with the switch off
it was 742 to 753 ms.

`LLAMA_LOCALAI_RDNA35_Q6K_MMQ=0` (read once per process) restores the
upstream choice. It is on by default: it passes `test-backend-ops -o MUL_MAT`
(the stock cases, and the model's own Q6_K shapes with 512 columns through
`--test-file`) and is faster on every model it touches at micro-batch 512,
with no change elsewhere.

It changes the output. MMQ and hipBLAS add a row in another order, so the
logits differ in the last bits and a greedy text can diverge after some tens
of tokens (the table below: 4 of 5 prompts equal over 64 tokens on an 8B
dense model, 1 of 5 on a mixture-of-experts model). The model option docs and
the editor label say so. Any numerics change stays behind
its switch and is on by default only where it measured at least 2% faster in
at least 2 settings on a model that takes the path: that holds for dense Q4_K_M
and Q6_K models (the 35B-A3B model gains 1.7% to 1.8%, below the bar, but takes
the same path and keeps the default). A default that would turn it off
must be a new measurement, not a guess.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| Q1 | `localai-rdna35-q6k.cuh` in `mmq.cu` | Include of the switch. |
| Q2 | `LocalAI: patch 0040` in `mmq.cu` | In the RDNA3/RDNA4_M branch of `ggml_cuda_should_use_mmq`, `case GGML_TYPE_Q6_K`: on RDNA3.5 with the switch on, return `ne11 <= 512`. |
| Q3 | `localai_rdna35_q6k_should_use_mmq_dense` at the end of `mmq.cu` and `mm.cuh` | `ggml_cuda_should_use_mmq`, then for Q6_K on RDNA3.5 with more than 256 columns and the switch on, the shape rule: false sends the weight to hipBLAS. |
| Q4 | `LocalAI: patch 0040` in `mm.cu` | The dense dispatch in `ggml_cuda_mul_mat` calls Q3 with `src0->ne[0]` and `src0->ne[1]` in place of `ggml_cuda_should_use_mmq`. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_should_use_mmq(type, cc, ne11, n_experts)` has an
   `amd_wmma_available(cc)` branch with a per-type `switch` that returns
   `ne11 <= 256` for Q6_K on RDNA3.5.
2. `GGML_CUDA_CC_IS_RDNA3_5(cc)` exists in `common.cuh`.
3. The dense path of `ggml_cuda_mul_mat` in `mm.cu` asks
   `ggml_cuda_should_use_mmq(src0->type, cc, ne11, 0)` once, with `src0` the weight.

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

Measured again on 2026-12-16 (same GPU, ROCm 7.2.4, series to 0117, `-fa 1 -ub 512`,
3 alternated rounds of 3 repeats, medians of the paired ratio) and the greedy text
of 5 prompts of 512 tokens, 64 new tokens, switch on against off:

| Model | pp512 | pp2048 (4 batches of 512) | Prompts with equal text |
|---|---|---|---|
| Qwen3-8B Q4_K_M | 1,347 against 1,312 t/s, +2.7% | 1,294 against 1,268 t/s, +2.4% | 4 of 5 |
| Qwen4 35B-A3B (APEX I-Balanced v2) | 1,172 against 1,153 t/s, +1.7% | 1,172 against 1,152 t/s, +1.8% | 1 of 5 |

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
| 0155 `localai_mmq_few_dense` | `localai_mmq_few_dense_state(cc)`: `not_used` unless the GPU is Thor and the build has its device code, then `localai_mmq_few_dense_enabled()` |
| 0156 `localai_mmq_few_short` | `localai_mmq_few_short_state(cc)`: `not_used` unless the GPU is Thor or GB10 and the build has its device code, then `localai_mmq_few_short_enabled(cc)`: unset is `on` for Thor and `off` for GB10 |
| 0320 `localai_gdn_heads` | `not_used` where `localai_gdn_ninfer_hw_ok(id)` is false (the hardware of 0128), then `localai_gdn_heads_enabled(id)`, which asks `localai_gdn_ninfer_enabled(id)` too |
| 0322 `localai_qkv_conv` | `not_used` on a GPU that is not NVIDIA, then `localai_qkv_conv::enabled(id)` |
| 0353 `localai_qkv_conv_replay` | `not_used` on a GPU that is not NVIDIA, then `localai_qkv_conv::replay_enabled(id)`: `on` where `localai_qkv_conv::enabled(id)` is true and the variable is not `0` |
| 0327 `localai_gdn_close_split` | `not_used` on a GPU that is not NVIDIA, then `on` when `localai_gdn_close_split_enabled(id)` and `localai_gdn_close_enabled(id)` (0125) are both true |
| 0366 `localai_attn_glue` | `not_used` on a GPU that is not NVIDIA, then `on` when `localai_attn_glue_enabled(id, gate)` or `localai_attn_glue_enabled(id, pad)` is true |
| 0367 `localai_verify_ids` | `not_used` on a GPU that is not NVIDIA, then `on` when `localai_verify_ids_enabled(id)` is true |
| 0368 `localai_exact_verify` | Not asked of the patch: `patch_report.h` (rule `opt_in_gpu`) reports `not_used` without a GPU, `on` when `LLAMA_LOCALAI_EXACT_VERIFY` is `1`, and `off` otherwise |
| 0390 `localai_verify_ids_taps` | `not_used` on a GPU that is not NVIDIA, then `on` when `localai_verify_ids_taps_enabled(id)` is true (it needs `localai_verify_ids_enabled(id)`) |
| 0342 `localai_int8_dense_band` | `not_used` on a GPU that is not NVIDIA, then `on` when `localai_int8_dense_band_enabled(cc)` and `localai_int8_dense_enabled(cc)` (0122) are both true |
| 0376 `localai_gdn_qkv_bf16` | `not_used` on a GPU that is not NVIDIA or older than Ampere, then `on` when `localai_gdn_qkv_bf16_enabled()` is true and the int8 path of 0122 or 0146 is on for the GPU (`localai_int8_dense_enabled(cc)` or `localai_int8_dense_wide_enabled(cc)`), else `off` |
| 0333 `localai_q1_mmvq` | `not_used` on a GPU that is not NVIDIA, then `localai_q1_mmvq_enabled(id)` |
| 0016 `localai_moe_group_small` | On CUDA and HIP, `localai_moe_group_small_types()`, a small accessor at the end of `mmvq.cu` that asks `localai_moe_group_small_enabled()` for every supported type; on Automatic the types go to `detail` |
| 0026 `localai_mmvq_geom` | `localai_mmvq_geom_enabled()` on devices with a warp size of 32, as required by `localai_mmvq_geom_launch()` |
| 0040, 0041 | their enable functions and `GGML_CUDA_CC_IS_RDNA3_5(cc)`, the test of their hooks in `mmq.cu` and `fattn.cu` |
| 0097 `localai_hc_norm` | `localai_hc_norm_enabled()` on NVIDIA GPUs and on AMD RDNA3.5 (0124); other AMD GPUs report `not_used`. The MUSA build disables the matcher. |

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
| 0344 `localai_prompt_sweep` | any GPU (it acts only for DeepSeek V4.1 with a MoE cache) |

A switch's variable set to `0` is `off`. A fork without 0090 sends no CUDA part,
so those switches are left out and the editor shows the plain default.

## Rules for 0364 (device report)

The report of 0090 is built once per process, at its first call, and it asks the
reader of each switch, which caches its variable the same way (a `static`). So
it must come after every step that writes a switch variable. The Maximum level
of a speed row writes variables, and it needs the compute capability of the GPUs
to decide which. 0364 gives it the devices alone:
`ggml_backend_localai_device_report` returns `{"devices":[{"index","name","arch","integrated"}]}`
and runs no switch reader. `grpc-server.cpp` (`localai_device_report`) uses it
for every load rule that runs before the model options are applied, writes the
Maximum variables, and the patch report of 0090 is built after them, at the end
of the load. A tree without 0364 falls back to the report of 0090 for the
devices; the Maximum states in its report are then those of the first call.
`device_rules_test.cpp` holds the order (`apply_maximum`, with a fake backend
that caches like the real one). Before this change the report was built before
the variables were written: it printed `localai_ext_moe_fp4` as `off` on GB10
although Maximum had turned it on, and 0026 and 0121 read their variable as unset
(their Automatic rule, Jetson Thor only), whatever Maximum wrote.

On a single gfx1151 GPU, start a fresh gRPC backend with the three switch
variables unset. Install `grpcio` and `grpcio-tools` in your test environment.
From `backend/cpp/llama-cpp`, generate the Python bindings and run the test.
Use the absolute path to a small GGUF on the backend host for `MODEL`.

```sh
python3 -m grpc_tools.protoc -I../.. --python_out=tests --grpc_python_out=tests ../../backend.proto
python3 tests/hip-patch-report.py "$MODEL" --mode on
```

Restart the backend and repeat with `--mode off`. The two mat-vec options
must follow the model settings. The norm fusion must report `not_used`
even when the model requests it.

On Radeon 8060S (HIP, gfx1151), both overrides slowed greedy decode on
llama.cpp `87fc32a54024`. With Granite 3.1 1B A400M Instruct (Q4_K and
Q6_K experts), 0016 lost 13% at two requests and 20% at four. With Qwen3
0.6B Q8_0, 0026 lost 2.3% at one request and 1.1% at two. Each figure is
the median of six runs relative to the surrounding off runs, using 96
tokens per request. The single-request responses matched. Concurrent
responses sometimes differed even between off runs, so these tests do
not establish output parity. Both switches stay off by default on this GPU.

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
- The fill can reuse slots occupied by the initial one- or two-token
  warmup. Each successful plan marks the host state as newer so the next
  in-graph lookup uploads the updated slot map and LRU. Otherwise a warmup
  expert can point to a slot that now holds a different expert. Run
  `bash tests/moe-cache-preload.sh` after `prepare.sh` to check this on CPU.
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

## Rules for 0094 (sparse flash attention decode for a q4_0 K/V cache)

Backport of ggml-org/llama.cpp#34075 (open), by nvmmonkey. #33682 (in the
pin) gave the sparse flash attention decode of the qwen4exp layers a q8_0 row
converter: the layer sets `n_kv_max`, the kernel converts only the listed
rows of the K/V cache to f16 and runs the MMA kernel. A q4_0 cache had no
converter and fell back to the dense vec kernel, which reads every cell, so
q4_0 decode at a long context was far slower than q8_0. 0094 adds the q4_0
converter (a generic rows variant of `dequantize_block`, with the full
conversion when the list covers about as much as the cache).

### What it does

- `convert.cu`: the converter and one line in `ggml_get_to_fp16_rows_cuda`.
  `localai-fa-q4-0-rows.cuh` holds the switch. `localai-patch-report.cu`
  (0090) has a row for it: on or off for an NVIDIA device, not used elsewhere.
- Only a q4_0 K/V cache that goes through the sparse path is affected: the
  prompt path and every other cache type are unchanged.

### Variables

`LLAMA_LOCALAI_FA_Q4_0_ROWS` (`0` turns it off) is the switch, set by the
model option `localai_fa_q4_0_rows`. On by default.

### Measurements (GB10, our runs)

Qwen3.8 Flash-Next IQ3_XXS, `llama-server` at the pin with the series,
`-ctk q4_0 -ctv q4_0 -fa on -c 73728`, greedy (temperature 0, seed 1), one
stream, three alternating runs per setting (a new server each), median.
Decode is tokens per second after the first token; the generated text has
192 tokens (256 for the 6K prompt). Time to first token did not change in any
cell (31.6 s at 32K and 63.2 s to 63.5 s at 64K, both settings).

| Prompt | off (tok/s) | on (tok/s) | on/off | runs, off | runs, on |
|---|---|---|---|---|---|
| 36 tokens | 28.0 | 28.1 | 1.00 | | |
| 5.8K tokens | 27.15 | 27.61 | 1.02 | 27.0 to 27.4 | 27.6 to 27.7 |
| 32K tokens | 24.46 | 26.91 | 1.10 | 24.3 to 24.5 | 26.9 to 27.0 |
| 62K tokens | 21.82 | 26.35 | 1.21 | 21.7 to 21.9 | 26.3 to 26.6 |

The decode rate with the switch on falls much less with the context (28.1 to
26.4 tok/s from a short to a 62K prompt, against 28.0 to 21.8 off).

### Exactness

- `test-backend-ops -o FLASH_ATTN_EXT`, GB10 (CUDA0), with the patch on: the
  `n_kv_max` cases 54 of 54 and the q4_0 K/V cases 10 of 10 pass against the
  CPU result.
- Greedy text, switch off against on, same prompt, same server settings: the
  36-token prompt is byte-identical in 3 of 3 runs, the 5.8K prompt in 1 of 3
  (the others diverge after 90 and 157 characters), the 32K and 62K prompts
  diverge in 6 of 6 runs, after 105 to 340 characters (about 20 to 70 tokens).
  The two kernels sum in a different order and read K differently (the
  dense one on the quantized cache, the sparse one on the f16 copy), so near
  ties flip. Quality against an f16 K/V cache (same
  model, `-fa on`): teacher-forced on the 64 tokens the dense q4_0 kernel
  generated, top-20 logprobs of each next token at 5.8K, 31K and 59K prompt
  tokens. Mean absolute difference of the logprob of the forced token to the
  f16 run, dense q4_0 (switch off) against sparse q4_0 (switch on): 0.044
  against 0.042 at 5.8K, 0.031 against 0.031 at 31K, 0.025 against 0.032 at
  59K; over the 192 tokens 0.0332 against 0.0352, a difference of +0.0019
  with a standard error of 0.0020. The largest difference is 0.94 against
  0.90 (the same token). The top candidate of the f16 run is also the top
  candidate in 188 of 192 positions for the dense and 188 of 192 for the
  sparse kernel. The sparse kernel is not farther from f16 than the dense
  one beyond noise (59K alone: +0.0075 with a standard error of 0.0038); the
  divergence of the greedy text is a different summation order of a q4_0
  cache, not a loss of quality. The pull request reports the same perplexity
  and KL divergence as master for the prompt path.
- Set the switch to `false` when the same words as the dense kernel matter
  more than the decode speed at a long context.

### Not measured

Thor and other GPUs, HIP, a q4_0 cache with a model that has no sparse layer
(it does not reach the converter), and the pull request's own RTX 3090 table.

Drop it when the pin contains #34075.

## Rules for 0095 (DFlash2 drafter reads the attention pre-mix)

0095 is gone since the pin moved to add4be32f: upstream #33695 taps the attention pre-mix when the drafter GGUF carries `dflash.target_feature_tap = attn_input`. The measurements below stay as the record of why the tap matters.

The qwen4exp graph keeps several hyper-connection residual streams. Upstream
hands a DFlash drafter the plain mean of the streams that enter each tapped
layer (`hc_stream_mean`). The Qwen4-35B-A3B DFlash2 drafter was trained on
the gated attention pre-mix, `attn_mix.cur` of `build_hc_mix`, which is built
a few lines later in the same loop. 0095 stores that tensor in
`t_layer_inp` for the tap layers. Layer ids, extraction and the drafter are
unchanged. ggml-org/llama.cpp#33695 (open, qwen4exp only) does the same;
#33879 (open, about 330 lines) makes the tap selectable per drafter. 0095 is
the minimal part of both. Drop it when the pin contains either.

### Variables

`LLAMA_LOCALAI_DFLASH_TAP`, read once: unset or `mix` taps the attention
pre-mix, `mean` the stream mean as upstream. No model option: it is listed
under `notSwitches` in `patches_test.go`.

### Measurements (NVIDIA Thor, our runs)

Qwen4-35B-A3B I-Balanced, `llama-server` at the pin with the series and the
switch, DFlash2 drafter (BF16), `-fa on --kv-unified -b 2048 -ub 2048 -c 16384
-np 1`, greedy (temperature 0, top_k 1, seed 1), one stream, 256 new tokens,
3 repetitions per cell (the spread between repetitions was 0.1 to 3 tok/s).
Mean length is predicted tokens per target step. Plain decoding
(`off`) ran at 52.5 (code), 52.2 (prose), 51.5 (copy of 1.5K tokens) and
50.4 (copy of 4K tokens) tok/s; MTP with 3 drafts at 84.9, 54.9, 59.1 and 59.0.

| Drafts (`n_max`) | Tap | Code length / tok/s | Prose length / tok/s | Copy 1.5K length / tok/s | Copy 4K length / tok/s |
|---|---|---|---|---|---|
| 2 | mean | 2.37 / 61.8 | 1.72 / 46.2 | 1.90 / 50.0 | 1.78 / 48.7 |
| 2 | mix | 2.59 / 69.4 | 1.95 / 53.5 | 1.95 / 53.0 | 1.60 / 45.5 |
| 3 | mean | 2.91 / 73.2 | 1.73 / 45.6 | 1.80 / 47.0 | 2.05 / 52.2 |
| 3 | mix | 3.32 / 84.0 | 2.05 / 53.6 | 2.10 / 54.5 | 2.36 / 57.7 |
| 4 | mean | 3.08 / 72.4 | 1.79 / 44.5 | 2.16 / 53.0 | 1.95 / 46.0 |
| 4 | mix | 3.88 / 90.5 | 2.10 / 51.9 | 2.44 / 59.5 | 2.38 / 55.5 |
| 5 | mean | 3.37 / 73.5 | 1.80 / 41.6 | 2.16 / 48.7 | 1.90 / 42.3 |
| 5 | mix | 4.13 / 88.6 | 2.10 / 47.5 | 2.50 / 55.9 | 2.53 / 55.1 |
| 6 | mean | 3.41 / 69.3 | 1.80 / 38.2 | 2.16 / 45.8 | 2.00 / 41.5 |
| 6 | mix | 4.57 / 91.2 | 2.13 / 45.5 | 2.57 / 53.5 | 2.53 / 51.5 |
| 7 | mean | 3.46 / 65.4 | 1.82 / 36.1 | 2.21 / 42.9 | 2.00 / 38.1 |
| 7 | mix | 5.02 / 91.7 | 2.15 / 42.4 | 2.57 / 49.5 | 2.53 / 48.0 |
| 7, p_min 0.3 | mean | 3.24 / 62.5 | 1.80 / 40.0 | 1.92 / 43.4 | 2.23 / 44.6 |
| 7, p_min 0.3 | mix | 4.83 / 92.0 | 2.21 / 48.2 | 2.63 / 55.2 | 2.97 / 58.9 |
| 7, p_min 0.5 | mean | 2.81 / 61.0 | 1.61 / 47.8 | 2.00 / 55.5 | 1.98 / 49.8 |
| 7, p_min 0.5 | mix | 4.34 / 91.1 | 1.84 / 53.5 | 2.13 / 58.7 | 2.84 / 66.6 |

- The mix tap is better than the mean tap in every cell but one (2 drafts on
  the 4K copy prompt, where both are close to plain decoding): the mean
  length is 9% to 54% longer on code, 14% to 22% on prose, 2% to 37% on the
  1.5K copy and up to 44% on the 4K copy, and tokens per second are 12% to
  49%, 12% to 20%, 6% to 27% and up to 34% higher.
- Code at 7 drafts went from a length of 3.46 to 5.02. Prose went from 1.82
  to only 2.15, so the drafter is not at the acceptance of its model card
  there. On prose the drafter is still slower than plain decoding at 4 or more drafts; only 2 or 3 drafts, or 7
  drafts with `p_min` 0.5, are level with it (53.5 against 52.2).
- Best `n_max` with the mix tap: code 7 (91.7 tok/s, flat from 4 up), prose
  2 or 3 (53.5), copy 4 (59.5), the 4K copy 3. With the mean tap: code 3 to
  5 (about 73), prose and copy 2 to 4. `p_min` 0.5 on 7 drafts is the best
  single setting with the mix tap on prose, copy and the 4K copy, and costs
  nothing on code (91.1 against 91.7); `p_min` 0.3 is in between. DFlash2 with
  the mix tap beats MTP with 3 drafts only on code (91.7 against 84.9) and on
  the 4K copy with `p_min` 0.5 (66.6 against 59.0); on prose MTP is level
  (54.9 against 53.5).
- The default draft length and `p_min` are not changed by 0095.

### Tap A/B: the Strata block-input tap rejected (Thor, our runs)

One stream, greedy, DFlash2 drafter in BF16 on Thor: target
Strata-0.2.30-Mathstral-Q4_K_M with DFlash2 draft-Mathstral-Q8_0. Three tap
variants compared: the tap 0095 carries (`attn_mix.cur`), the Strata
block-input tap (the hidden state after the tapped layer, post-norm), and a
mean-tap variant. `len2` is the mean accepted draft length.

| Tap | Code len2 / acc_rate / tps_median | Prose len2 / tps_median |
|---|---|---|
| `attn_mix.cur` (0095) | 5.05 / 0.578 / 97.5 | 2.25 / 44.7 |
| Strata block-input (layer+1, post-norm) | 2.76 / 0.252 / 54.1 | 1.78 / 35.6 |
| mean-tap variant | 3.44 / 0.349 / 67.7 | 1.96 |

- The current 0095 tap wins clearly in every cell: the acceptance rate on
  code is 0.578 against 0.252 for the block-input tap and 0.349 for the
  mean-tap variant, and code decode runs at 97.5 against 54.1 and 67.7 tok/s.
- **Keep the 0095 tap as is. Do not adopt the Strata block-input tap; no
  patch is needed for it.**

### Drafter quantization: a model-file choice, not a patch

The drafter quantization is a choice of drafter model file; no patch change
follows from it.

- The Q4_0 drafter keeps the acceptance of the BF16 drafter (mean accepted
  draft length about 5.15 against 5.05) and saves about 540 MiB of VRAM.
- Q8_0 measures between the two and is a middle option.

### Exactness

The target verifies every token, but the greedy text of a drafting arm
differs from plain decoding after 20 to 210 characters in every prompt, and
the same way for both taps and for MTP. Verify batches have another shape
than single-token steps, so the numbers differ in the last digits and a tie
flips (the known batch-shape noise). The three repetitions of each arm gave
the same text. This is not a proof of equal text; the tap only changes what
the drafter sees, never what the target accepts.

### Not measured

GB10 and other GPUs, a drafter that declares another feature source,
concurrent slots, contexts above 4K, other quantizations of the target.

## Rules for 0096 (tile kernel of the lightning indexer for 2 to 7 tokens)

**This patch changes output: greedy results can differ from upstream (keys
rounded to half precision for batches of 2 to 7 tokens); seen on GB10 with MTP
at 8K and 100K.** The maintainer accepted this for the decode gain on GB10 (see
"Measurements (GB10, our runs)" below). `0` restores the upstream output.

Backport of ggml-org/llama.cpp#33993 (open), by Pepijn de Vos, from
`ead26f2b3c18ddf359f2a14ea6b8ab6dc9d8ef97`. The 4-head lightning indexer
(`ggml/src/ggml-cuda/lightning-indexer.cu`) scores 8 tokens or more with a
tile kernel that reads the keys once per 8 tokens. Below 8 it uses the vector
kernel, which reads the whole key tensor once per token. With 0096, 2 to 4
tokens run a 4-token tile and 5 to 7 tokens the 8-token tile (HIP starts at 4,
as the pull request does). The prompt path and single-token decode do not
change.

### Hooks

`localai-li-small-tile.cuh` holds the switch. In `lightning-indexer.cu` the two
tile branches of `ggml_cuda_lightning_indexer()` ask it; their conditions are
the only part that differs from the pull request. `localai-patch-report.cu`
(0090) has a row for it.

### Variables

`LLAMA_LOCALAI_LI_SMALL_TILE`, set by the model option `localai_li_small_tile`.
Unset = on for NVIDIA GB10 and Thor only, `0` = the upstream kernels, `1` = on
for every GPU. GB10 is tested as in 0010, 0012 and 0016 (compute capability
12.1, which no discrete card has); Thor is compute capability 11.0 with shared
memory. The pull request reports a 1.85 to 3.65 times faster operation on
a desktop NVIDIA card. In a [four-stream Qwen4 test on RTX 5090](https://github.com/mudler/qwen4-benchmarks/blob/e0cab1c7adee7443d157b95208b00a7ddef97e57/reports/extended.md#cuda-patch-decisions),
decode reached 146.45 tokens/s per stream with 0096 off and 145.26 with
it on. Discrete cards keep the upstream path by default.

### Measurements (Thor, our runs)

Qwen4-35B-A3B APEX I-Balanced, the series at the pin with and without the
pull request, three alternated runs, median (min to max).

`llama-batched-bench -ngl 99 -fa on -b 2048 -ub 512 -kvu -pps -ntg 64`, decode
in tokens per second over all sequences:

| Context | Sequences | off | on | on/off |
|---|---|---|---|---|
| 8K | 1 | 51.41 (50.72 to 52.52) | 51.52 (51.46 to 52.40) | +0.2% |
| 8K | 2 | 79.00 (78.64 to 79.58) | 79.76 (78.75 to 80.37) | +1.0% |
| 8K | 4 | 118.14 (118.10 to 118.70) | 118.23 (118.08 to 119.10) | +0.1% |
| 8K | 6 | 143.63 (143.62 to 143.66) | 145.87 (145.52 to 146.21) | +1.6% |
| 32K | 1 | 47.54 (47.34 to 47.94) | 47.49 (47.02 to 47.61) | -0.1% |
| 32K | 2 | 72.95 (72.69 to 73.05) | 73.52 (72.92 to 73.68) | +0.8% |
| 32K | 4 | 102.86 (102.60 to 102.91) | 105.54 (105.53 to 105.86) | +2.6% |
| 32K | 6 | 116.13 (115.93 to 116.27) | 121.73 (121.71 to 122.32) | +4.8% |
| 100K | 1 | 41.77 (41.67 to 41.79) | 41.73 (41.59 to 41.86) | -0.1% |
| 100K | 4 | 70.66 (70.54 to 70.78) | 78.47 (78.37 to 78.96) | +11.1% |

Prompt processing was within 0.2% in every cell.

`llama-server`, one stream, `--spec-type draft-mtp --spec-draft-n-max 3`,
greedy, 256 tokens: decode +0.9% at 32K and +1.6% at 100K (58.49 to 59.00 and
43.98 to 44.66 tokens per second, the ranges overlap), -0.3% at 8K; the same
drafted and accepted tokens.

The op alone (`test-backend-ops perf`, F32 keys): at 65536 keys, 2, 3, 4 and 6
tokens ran 1.6, 2.3, 2.4 and 2.5 times faster; at 4096 keys 1.07 to 1.96 times.

The patch as carried, with its switch, in one build (32K context, three
alternated runs, median): 4 sequences 101.94 tokens per second with `0`, 104.83
unset (+2.8%) and 105.31 with `1`; 6 sequences 115.94, 122.09 (+5.3%) and
121.84. `test-backend-ops` passed 328 of 328 with each of the three settings.

### Exactness

- `test-backend-ops test -o LIGHTNING_INDEXER` on Thor, with the test cases of
  the pull request: 328 of 328 pass against the CPU result, with and without.
- Greedy `llama-server` with MTP at 8K, 32K and 100K: tokens and token
  logprobs identical in all 6 runs (3 off, 3 on).
- Four concurrent greedy requests without drafting did not repeat their own
  text from run to run with the patch off, so they show nothing either way.

### Measurements (GB10, our runs)

The series with 0096 at the pin, one binary, `LLAMA_LOCALAI_LI_SMALL_TILE=0`
(off) against `1` (on), the same model and commands as on Thor, three
alternated runs, median (min to max). `llama-batched-bench` decode in tokens
per second over all sequences:

| Context | Sequences | off | on | on/off |
|---|---|---|---|---|
| 8K | 1 | 61.45 (61.45 to 61.65) | 61.66 (61.28 to 61.93) | +0.3% |
| 8K | 2 | 102.18 (102.03 to 102.46) | 102.33 (101.84 to 102.60) | +0.1% |
| 8K | 4 | 158.43 (158.19 to 158.84) | 159.88 (158.39 to 159.94) | +0.9% |
| 8K | 6 | 204.51 (204.09 to 204.57) | 205.41 (204.83 to 205.74) | +0.4% |
| 32K | 1 | 59.09 (58.75 to 59.17) | 58.91 (58.77 to 59.14) | -0.3% |
| 32K | 2 | 97.30 (97.22 to 97.50) | 97.37 (97.36 to 97.43) | +0.1% |
| 32K | 4 | 149.71 (149.70 to 149.91) | 151.73 (151.28 to 151.73) | +1.3% |
| 32K | 6 | 174.56 (174.30 to 175.07) | 183.96 (183.47 to 184.19) | +5.4% |
| 100K | 1 | 53.95 (53.66 to 53.95) | 53.88 (53.79 to 54.05) | -0.1% |
| 100K | 2 | 81.29 (80.56 to 81.61) | 83.01 (82.93 to 83.11) | +2.1% |
| 100K | 4 | 101.43 (101.36 to 101.64) | 119.58 (119.49 to 119.65) | +17.9% |
| 100K | 6 | 102.90 (102.53 to 103.01) | 137.87 (137.53 to 138.02) | +34.0% |

Prompt processing was within 0.5% in every cell. The op alone (F32 keys, 65536
keys): 2, 3, 4 and 6 tokens ran 1.9, 2.7, 3.7 and 4.8 times faster; one token
did not change. Unset ran like `0` in these runs, made before GB10 was part of
the default.

`llama-server` with MTP, one stream, as on Thor: decode 83.04 to 83.07 tokens
per second at 8K, 86.38 to 86.44 at 32K, 58.50 to 61.65 at 100K. The 100K cell
is not a clean comparison: the two settings drafted differently (see below)
and each had one slow run (49.84 off, 55.18 on).

Exactness on GB10:

- `test-backend-ops test -o LIGHTNING_INDEXER`: 328 of 328 with `0` and with `1`.
- Greedy MTP: each setting repeated its own tokens and logprobs in 3 of 3 runs
  at all three lengths. Off and on agree at 32K. They do not at 8K and 100K:
  the first logprob difference is at token 140 and 57 (about 3e-6 and 1e-4),
  the first different token at 230 and 222, and the drafted token counts
  differ (210 and 213, 290 and 279). The tile kernel rounds the F32 keys to
  half precision, as the pull request says, so a near tie can resolve the
  other way. Thor gave identical output in the same test.

## Rules for 0097 (norm of a hyper-connection mix without the normalised stream)

A qwen4exp layer reads its parallel residual streams twice per mix through a
norm: `xn = RMS_NORM(x) * w`, then `MUL_MAT(w_down_inject, xn)` and
`DSV4_HC_PRE(xn, gate)`. Upstream writes `xn`, reads it to quantise it to
q8_1, and reads it again in `DSV4_HC_PRE`. 0097 skips the `RMS_NORM` and `MUL`
nodes: one kernel computes the row scale, multiplies and writes the q8_1 blocks
of the matmul straight from `x`, and the `DSV4_HC_PRE` kernel computes `xn`
again from `x` and the row scale. An allocation dependency keeps `x` alive
until then.

It runs only when the graph matches exactly: the norm output has no other
reader, the matmul would take the unfused MMQ path, `x` is a contiguous F32
tensor and the batch has 32 tokens or more. Decode does not change.

### Hooks

The kernels and the matcher are in `ggml/src/ggml-cuda/localai-hc-norm.cu`, the
switch in `localai-hc-norm.cuh`. Small hooks with "LocalAI:" comments are in
`fusion.cu`, `ggml-cuda.cu`, `mmq.cu`, `mmq.cuh`, `dsv4-hc.cu` and
`common.cuh`. `localai-patch-report.cu` (0090) has a row for it.

The kernels repeat the arithmetic of `rms_norm_f32`, `quantize_mmq_q8_1` and
the gated `dsv4_hc_pre`. When a pin bump changes one of these, change the copy
too, or `HC_NORM_MIX_EXACT` fails. ggml-org/llama.cpp#34207 (open) computes the
`dsv4_hc_pre` weights inside its kernel; check this patch when the pin
contains it.

### Variables

`LLAMA_LOCALAI_HC_NORM`, set by the model option `localai_hc_norm`. Unset = on
for NVIDIA GB10 and Thor and, since 0124, for AMD RDNA3.5 (Strix Halo), `0` = the upstream nodes, `1` = on for every
NVIDIA GPU and RDNA3.5. Other cards are not measured and stay off.

### Exactness

The cases live in `patches/tests/0097-cuda-hc-norm-fusion-tests.diff`.

- `HC_NORM_MIX` (7 cases, whole graph against the CPU) passes with `0` and `1`
  on Thor and GB10. The limit is 1e-3: CPU and GPU round the q8_1 input
  differently, with or without the patch.
- `HC_NORM_MIX_EXACT` (32, 257 and 2048 tokens) builds a fused and an unfused
  copy of the mix in one graph on the GPU and fails on any value that differs.
  It passes on Thor and GB10.
- `llama-perplexity`, 4 chunks of 2048 tokens: on against off has the same
  maximum KLD as off against off (0.000059 on Thor, 0.000064 on GB10) and the
  same top token in 100% of the positions.

### Measurements (our runs)

Qwen4-35B-A3B APEX I-Balanced, `llama-bench -ngl 99 -fa 1 -b 2048 -ub 2048
-ctk f16 -ctv f16 -n 0`, prompt tokens per second, `0` against `1`. 512 to 16K:
two alternated rounds of 3 runs, mean of the two. 100K: two alternated rounds
of 1 run.

| Hardware | Prompt | off | on | on/off |
|---|---|---|---|---|
| GB10 | 512 | 2234 | 2297 | +2.8% |
| GB10 | 4096 | 2523 | 2649 | +5.0% |
| GB10 | 16384 | 2463 | 2574 | +4.5% |
| GB10 | 102400 | 2206 | 2287 | +3.7% |
| Thor | 512 | 1020 | 1023 | +0.3% (noise) |
| Thor | 4096 | 1219 | 1245 | +2.1% |
| Thor | 16384 | 1190 | 1212 | +1.8% |

## Rules for 0102 (automatic history proposals)

With one slot and native single-head MTP, the server can propose a
continuation after 64 consecutive generated tokens match the original
prompt. It searches only the last 8,192 tokens. Every matching span with
enough tokens left must have the same continuation. This prevents a
generation loop from supplying its own evidence. A context shift turns
off lookup for the rest of the request. The target verifies every token.
Changes in batch size can affect floating-point rounding.

Each request starts with two MTP samples. A match proposes up to three
tokens. A complete acceptance doubles the window up to six tokens, within
the scheduler limit and the recurrent rollback capacity. Every 16 matches
the server takes another MTP sample. It compares tokens emitted over three
lookup steps with the number MTP could emit in the same time. A gain under
3% or a complete rejection pauses lookup for eight MTP steps. Another loss
doubles the delay up to 64 steps. A new request resets this history.

The policy leaves other drafting modes, explicit length and confidence
settings, probabilistic proposals, full checkpoint replay, multimodal
contexts, grammars and requests for token probabilities alone. Run
`mtp_lookup_test` after a pin update. Check that the normal MTP path still
processes each verification batch and selects the accepted hidden state.

### Measurements with automatic MTP

On llama.cpp `d6affb538` with the LocalAI patches, we compared lookup
off and on in the same `llama-server` executable. Qwen3.6-35B-A3B APEX
MTP I-Nano ran on one slot. Both arms processed 4,096 input tokens
and generated 256 tokens with greedy sampling. These are medians of
three paired percentage changes. Wall throughput includes prefill.

| GPU | Task | Decode | Wall throughput | Accepted history tokens |
| --- | --- | ---: | ---: | ---: |
| GB10 | Repeated JSON, first set | +17.8% | +8.4% | 366/366 |
| GB10 | Repeated JSON, second set | +23.9% | +12.8% | 345/345 |
| GB10 | Nested tool schema | +14.3% | +8.3% | 296/306 |
| GB10 | Quoted procedure | +21.3% | +11.0% | 304/309 |
| RTX 5090 | Repeated JSON | +10.0% | +7.3% | 357/357 |
| RTX 5090 | Nested tool schema | +11.3% | +4.8% | 315/324 |
| RTX 5090 | Quoted procedure | +4.9% | +3.6% | 342/351 |

The generated IDs matched whenever lookup supplied a proposal. We also
sampled 96 tokens at temperature 0.65 and seed 6631. Short copies left
little time to recover the cost of prefill. Across seven sampled pairs
where lookup ran, median decode throughput rose 5.4% but median wall
throughput fell 1.4%. In the two GB10 JSON pairs, wall throughput rose
3.8% in one pair and fell 3.0% in the other. Ten sampled pairs without
a match ranged from −4.3% to +4.7% in wall throughput.

Code edits, tool edits and a request that switched from copying to
explanation did not trigger lookup. Even with lookup off, the automatic
scheduler can choose different draft lengths as timings vary. Three
greedy runs of the mixed request produced three distinct replies on each
GPU. Holding the draft budget at six and using the full draft head on
GB10 gave identical IDs across both arms on all six greedy and six
sampled cases. At four slots, neither arm used lookup. All four JSON
streams matched on GB10 and three of the four prose streams differed.

## Rules for 0101 (a fork does not destroy the other conversation)

A hybrid or recurrent state cannot be rolled back. When two conversations
share a long system prompt, upstream picks the slot of the first one by
prefix similarity, saves it only if more than half of its tokens would be
lost, and then restores the checkpoint at the end of the system prompt. The
first conversation is gone, and its next turn computes its whole history
again. The same happens to an entry of the RAM cache, which a load removes.

The rule: a request is a **fork** of a prompt when it shares fewer tokens with
it than the prompt's last checkpoint covers. The next turn of a conversation is
never a fork, because it diverges after the checkpoint made 4 tokens before the
end of the previous prompt (`prompt_cache_policy::is_fork`).

- A slot that a fork takes over is saved to the RAM cache first.
- A load by a fork copies the entry and keeps it.
- The entry of the returning conversation wins over a forked slot, also when
  it keeps a smaller share of its tokens.

`LLAMA_LOCALAI_CKPT_FORK=0` is exactly upstream. There is no model option.

Measured on Thor (not on GB10 or other hardware): Qwen4-35B-A3B (iBalanced),
4 slots, unified KV, ubatch 512, one client per user, greedy, system prompt of
about 4.9K tokens, a next turn of about 110 new tokens. Median of 3 runs for
stock and 0101 in the first row, of 2 or 3 in the others. "Re-read" is the sum
of prompt tokens computed in the whole run.

| Workload | Re-read, stock | Re-read, 0101 | First token p50 from turn 2, stock | 0101 | Run time, stock | 0101 |
|---|---|---|---|---|---|---|
| 4 users in turn, 5 turns | 17296 | 7122 | 1.20 s | 0.34 s | 68.1 s | 57.2 s |
| the same, with thinking | 14832 | 7940 | 0.83 s | 0.44 s | 49.7 s | 41.7 s |
| per-user lines after the system prompt | 22482 | 8401 | 1.34 s | 0.34 s | 62.7 s | 46.0 s |
| 6 users at once, 4 slots | 27193 | 22367 | 1.58 s | 0.84 s | 55.9 s | 50.4 s |
| 4 users, 2 slots, 2.8K-token turns | 57187 | 57187 | 2.97 s | 2.97 s | 86.2 s | 86.1 s |
| 3 users, no shared system prompt, thinking | 6884 | 6884 | 0.58 s | 0.57 s | 32.5 s | 32.4 s |

The run-to-run spread of the run time was 0.4 s or less, except 1.7 s for
stock with concurrent users.

**Output.** Greedy text can differ from upstream in the shared-prompt rows:
upstream computes the history again in one piece, 0101 restores the state that
the conversation itself computed turn by turn, and the two differ in float
rounding. The reference is stock with every conversation in a slot of its own
(`id_slot`, `--no-cache-idle-slots`), where nothing disturbs it: 0101 gave the
same text as that reference in every turn of the four shared-prompt workloads
with one client at a time and of the no-shared-prompt one. With 6 concurrent
users there is no fixed reference, stock text already differs between its own
runs. With the switch off the text was that of stock.

**Memory.** A checkpoint of this model is 63 MiB. A cached conversation with 3
checkpoints and its state is about 400 MiB, so conversations that upstream
destroyed now use the RAM cache (1.6 GiB after the 4-user run against 63 MiB),
up to `cache_ram` (8192 MiB by default). A save took 10 to 46 ms. Against the undisturbed reference the first token
comes about 60 ms later (0.34 s against 0.28 s): the save and the restore.

**With paged serving** (the `grpc-server`, LocalAI's defaults, same model and
workloads, one client at a time, Thor). With the disk prompt cache off the gain
is that of the table above; with it on (the default) upstream recovers by
itself after the first turns, because a disk entry of the shared prefix makes
it save the slots, and little is left.

| Disk cache, workload | Re-read, stock | 0101 | First token p50 from turn 2, stock | 0101 | Run time, stock | 0101 | Runs |
|---|---|---|---|---|---|---|---|
| off, 4 users in turn | 17296 | 7119 | 1.19 s | 0.34 s | 60.7 s | 44.7 s | 2 |
| off, with thinking | 14832 | 7940 | 0.83 s | 0.43 s | 49.7 s | 41.7 s | 2 |
| off, per-user lines | 22594 | 8401 | 1.34 s | 0.34 s | 64.0 s | 44.9 s | 2 |
| on, 4 users in turn | 7353 | 7119 | 0.32 s | 0.33 s | 50.1 s | 46.0 s | 2 to 3 |
| on, per-user lines | 9038 | 8400 | 0.32 s | 0.33 s | 45.0 s | 44.8 s | 2 to 3 |
| on, 1 GiB `cache_ram` | 17296 | 16100 | 1.20 s | 1.07 s | 61.0 s | 53.8 s | 1 |
| on, 6 users at once | 32244 | 32242 | 1.20 s | 1.18 s | 55.9 s | 55.7 s | 1 |
| on, 6 users at once, 24K pool | 23463 | 22364 | 1.40 s | 0.91 s | 46.6 s | 44.5 s | 1 |

No request failed, was preempted or failed a restore in any cell, and the lowest
free memory and the server's RSS were as with stock. With paged serving the text
of 0101 is not always that of the undisturbed reference (all turns with
thinking, 11 to 15 of 20 in the other two cells; stock 4 to 10 of 20), and some
cells differ between their own runs, for stock as well.

Not measured: SWA models, discrete GPUs, GB10.

Measured and not carried, same runs:

- **A checkpoint where two prompts diverge** (vLLM's shared-prefix checkpoint).
  With the rule above it changed re-read by 3 tokens or fewer. Alone it cut
  re-read by 1% to 19%, added a 63 MiB checkpoint per fork, and changed text.
  A chat template already gives a checkpoint where each user message starts.
- **Always keeping the newest checkpoint and the one before it.** Not built:
  without a shared prompt each turn already re-read only its new message
  (the checkpoint 4 tokens before the end of the previous prompt is restored),
  although the spacing rule of `create_checkpoint` removed older checkpoints.

## Rules for 0106 (short expert tiles in CUDA MMQ)

When an expert has 75 rows, a width of 64 leaves just 11 rows for the
second tile. The hook in `mmq.cu` gives the second tile to a width-24 grid.
Both grids keep the original tile numbers. Each grid skips the tiles that
the other grid computes. This keeps the Stream-K boundaries and the order
of the partial sums. The extra launch costs time on batches with few short
tiles.

Automatic mode requires SM80 or an integrated NVIDIA GPU with compute
capability 11.0 or later. It matches 256 experts, 8 active per token, 512 by 2048
weights in either orientation, and IQ2_XXS, IQ2_S or Q3_K weights. The
batch must have 2048 or 1792 tokens, or four fewer if the server splits
the prompt. These are the Qwen3.6-35B-A3B shapes tested on Thor and GB10.
Other discrete GPUs stay off by default. An RTX 5090 did not show a consistent
gain.

`LLAMA_LOCALAI_MMQ_GROUP=1` bypasses these restrictions. Both modes require
NVIDIA MMA support, the regular width-64 MMQ kernel, enough shared memory
and compatible tile layouts, thread counts, occupancy and Stream-K settings.
Native FP4 and fallback kernels keep their existing paths.

After a pin change, apply `patches/tests/0106-mmq-group-tests.diff` to the
patched source. Build `test-backend-ops` and run the following command with
`LLAMA_LOCALAI_MMQ_GROUP` set to `0` and then `1`.

```sh
test-backend-ops test -b CUDA0 -o MUL_MAT_ID -p 'n_mats=64.*n=1024'
```

Build the `test-mmq-group` target for a byte comparison. It writes the raw
results of 24 matmuls on CUDA0 to standard output. The cases include 24 and
25 rows per expert, empty experts and skipped slots. Check that the three
hashes match on each device. Use a shell that reports pipeline errors.

```bash
set -eo pipefail
for mode in 0 auto 1; do
    LLAMA_LOCALAI_MMQ_GROUP=$mode test-mmq-group | sha256sum
done
```

Compare generated token IDs and top-three log probabilities on identical
prompts. The backend tests alone compare each mode to a reference with a
tolerance.

Run `bash tests/mmq-group-policy.sh` from the backend after `prepare.sh`.
This host test checks the compiled selector in a fresh process for each
environment setting. It supplies device properties in place of CUDA. The
GPU tests above check the actual kernels.

### Prompt throughput with automatic grouping

On llama.cpp `d6affb538` we loaded all layers of Qwen3.6-35B-A3B APEX
MTP I-Nano on one GPU and disabled drafting. Each pair used the same
server executable, one slot and a fresh process per arm. We compared
automatic grouping with `LLAMA_LOCALAI_MMQ_GROUP=0`. We set both batch
sizes to 2048 or 1792. The 32K prompt runs through many full batches.
It checks whether the extra launch pays off over a longer request.
The 128-token control cannot select the extra grid.

The table shows median paired changes in prompt tokens per second.
Each request generated 64 tokens. We used greedy sampling for code and
prose and temperature 0.7 with seed 1 for JSON.

| GPU | Batch | Pairs | 128 code | 4K code | 4K JSON | 32K prose |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Thor | 2048 | 12 | +0.02% | +2.34% | +1.98% | +1.89% |
| Thor | 1792 | 8 | +0.40% | +2.61% | +1.76% | +2.07% |
| GB10 | 2048 | 12 | +1.12% | +1.74% | +1.72% | +1.38% |
| GB10 | 1792 | 8 | +0.36% | +1.59% | +1.28% | +1.49% |

The grouped arm was faster on 58 of 60 long prompts on Thor and
60 of 60 on GB10. Across all long pairs, the geometric mean gain was
2.01% on Thor and 1.60% on GB10. The short control measures run-to-run
variation.
All 5,120 generated IDs per GPU matched their paired controls.
The top three token IDs and their log probabilities also matched. The raw matmul
results matched byte for byte with the switch off, automatic and on.

An earlier test on llama.cpp `87fc32a540` compared both modes on an RTX
5090 with Qwen3.6-35B-A3B APEX MTP I-Nano. Drafting was off. One slot
used a batch and microbatch of 2048 tokens. With all layers on the GPU,
the median paired change in prompt throughput over six pairs was −0.86%
for 4K code, +0.89% for 4K JSON and +0.52% for 32K prose. With ten
layers of experts in host memory and a 512 MiB GPU expert cache, the
changes over three pairs were −0.47%, −1.33% and −0.58% respectively.
All generated IDs and top-three log probabilities matched between modes.

### A100 check for 0106

We compared grouped and regular tiles on an A100 SXM4 40 GB with
Qwen3.6-35B-A3B APEX MTP I-Nano. Drafting and GDN MMA were off.
We used one slot, a batch and microbatch of 2048 tokens and reversed
the launch order for the second run. Each pair used the same code prompt.

For 128-token greedy outputs, median paired prompt throughput rose
2.02% at 2048 tokens (six pairs) and 1.55% at 4096 tokens (eight pairs).
Decode throughput changed by +0.16% and −0.03%, respectively.
Two additional 2048-token pairs stopped after one token in both modes.
We excluded them from timing. Two seeded 64-token pairs at 2048 tokens
gave +1.38% for prompt processing and −1.23% for decode. In a separate
check of 8 full-length seeded pairs, these changes were +2.50% and −0.27%.
Four more sampled pairs stopped after one or two tokens in both modes.
We excluded them from timing.
All generated IDs and top-three log probabilities matched. All 24 raw
matmul outputs matched byte for byte with automatic and disabled selection.

## Rules for 0107 (CUDA GDN prompt processing)

Upstream limits the chunked tensor core kernel to architectures on which
the authors measured its speed. The switch changes the architecture check
in `select_gdn_mma_path`. It keeps all upstream checks for shape, number of
tokens, MMA support and shared memory. It leaves HIP and MUSA unchanged.

The default and `LLAMA_LOCALAI_GDN_MMA=1` also admit NVIDIA GPUs with
compute capability 8.0 and integrated GPUs with compute capability 8.7 or 11.0.
Set it to `0` for the upstream choice: the extra devices are not admitted and
upstream's own devices keep the chunked kernel (a switch that is off must not run
slower than upstream; on an RTX 5090 a hard off cost 13% to 15% of the prompt
speed at 4K to 16K tokens). Set it to `none` (environment only, not a model
option) to select the autoregressive CUDA path even on GPUs where upstream uses
the chunked kernel, for experiments. Both `0` and `none` also turn off the
NInfer kernels of 0128, which sit behind this switch. The CUDA report shows whether the hardware qualifies. It cannot predict which batches a
model will send.

The two kernels accumulate in different orders. Small logit differences
can change the next token. Run `test-backend-ops test -b CUDA0 -o
GATED_DELTA_NET` in both modes and compare reference-token likelihoods
on fixed inputs. Revisit this patch when upstream changes the architecture
list or the kernel schedule.

### Speed and output checks

We compared the two kernels at llama.cpp `d6affb538` on
Qwen3.6-35B-A3B APEX MTP I-Nano. One slot used a 2048-token batch and
microbatch, all layers on the GPU and drafting off. We disabled 0106 in
both arms to isolate the change. On Thor, the median paired change in
prompt throughput over three pairs was +5.13% at 128 tokens, +29.01%
for 4K code, +29.33% for 4K JSON and +26.29% for 32K prose.

The 4K code replies differed with greedy decoding. The 4K JSON replies
also differed at temperature 0.7 with seed 1. Both differences repeated
in all three pairs. The 128-token and 32K cases matched.

On 8192 fixed positions in technical prose and C code, perplexity on Thor
changed from 2.998241 to 3.000645 (+0.080%, paired 95% block bootstrap
interval −0.132% to +0.291%). The highest-scoring token changed at 194
positions. It matched the reference at 6087 positions before the change
and 6070 after it. Both kernels retrieved all six keys from prompts up
to 32K tokens. These samples do not establish equal quality.

On Jetson AGX Orin, the same comparison gained 19.61% on 4K code,
18.53% on 4K JSON and 17.32% on 32K prose. Greedy and sampled replies
also changed. On the same 8192 reference positions, perplexity rose
from 2.995331 to 2.998909 (+0.119%, paired 95% block bootstrap interval
−0.170% to +0.406%). The highest-scoring token changed at 197 positions.
It matched the reference at 6071 positions before and 6073 after.
Both modes retrieved all six keys.

We also ran both 0106 and 0107 at their automatic settings on Thor.
Against both disabled, three pairs gave median prompt throughput gains
of 33.47% for 4K code, 32.46% for 4K JSON and 29.12% for 32K prose.
All 768 generated IDs and top-three log probabilities on Automatic
matched the separate run with only the GDN change enabled. The fixed
reference scores also matched that run.

The upstream kernel already runs on GB10 for compatible shapes. On
the same pin, we turned it off in an upstream build with a switch for
this experiment. Prompt throughput fell about 10% on the three long
cases. The JSON and prose replies changed. Keep the kernel choice
fixed when comparing generated text across builds.

### A100 check for 0107

We tested Qwen4-35B-A3B APEX I-Balanced v2 on an A100 SXM4 40 GB.
We changed only the GDN selector in an instrumented `llama-server`
at `d6affb538d63`. Drafting was off. The microbatch held 2,048 tokens.
With one active request across eight slots, the median paired prefill
gain was 11.94% at 2,048 tokens and 12.74% at 4,096. We reversed launch
order after the first two pairs per length.

With one slot, four greedy pairs per length gained 11.06% at 4,096
tokens and 14.02% at 16,384. Every prompt ran faster. Two of four
4,096-token replies changed. All four 16,384-token replies changed.
Both modes passed 102 CUDA GDN and cache fusion cases.

At 16,384 fixed positions in the server README, C code, synthetic
Italian sentences and JSON records, perplexity changed from 1.824824
to 1.822791. The paired 95% block bootstrap interval for the change
was −0.377% to +0.166%. The highest-scoring token changed at 765
positions. It matched the reference 13,443 times before and 13,466
times after the change.

Both modes returned 41 of 44 exact answers when completing a quoted
JSON value. Each retrieved all 12 codes and answered 24 arithmetic
and minimum-value questions correctly. Each missed three of eight
letter positions. A separate newline stop test scored 15 of 32 in
both modes. A leading newline produced an empty answer. These samples
do not establish equal quality.

## Rules for 0109 (CUDA convolution during prefill)

Qwen4 concatenates three columns of recurrent state with the transposed
projection before each four-tap convolution. At 2,048 tokens and 8,192
channels, each concatenation writes over 64 MiB. Patch 0109 reads the
projection directly and applies SiLU in the same kernel. It runs on
NVIDIA SM80, SM120 and SM121 GPUs and on integrated SM110 GPUs.
For the HIP implementation and its restrictions, see 0113.

- The CUDA graph must match `ggml_cuda_try_fuse_ssm_conv_state`.
  Preserve the upstream checks for other consumers, memory overlap,
  and the tail copy. The input state and its destination must coincide.
  Rollback history and replay use their original paths.
- Each sequence must contain 512 to 2,048 tokens. The kernel accepts
  one to four sequences, 8,192 channels, and a stride of 8,192 or
  12,288 floats per token. The four weights per channel must occupy
  16 consecutive bytes on a 16-byte boundary. All tensors use float32.
- One thread processes one channel for up to 16 tokens. Only the first
  tile reads and replaces the state for that channel. Every later tile
  reads the preceding three columns from the projection. Keep the
  projection live through SiLU in `ggml_cuda_gather_ssm_conv_state`.
- On a pin update, compare the tap order and bias addition with
  `ssm_conv_long_token_f32`. Check the state layout in
  `build_conv_state_at` and `build_conv_state_store`. The decode
  kernel still handles batches of up to 32 tokens per sequence.

After `prepare.sh`, apply the extra cases from the backend directory.

```sh
patch -d llama.cpp -p1 < patches/tests/0109-ssm-conv-prefill.diff
```

Build `test-backend-ops` with CUDA. Run `test-backend-ops test -b CUDA0
-o SSM_CONV_STATE` with `LLAMA_LOCALAI_SSM_CONV_PREFILL` set to
`0` and then `1`. The cases compare both the output and the updated
state. Check the kernel trace for the 2,044-token tail and the
four-sequence case. A second consumer of the concatenation must
prevent the fusion. The switch report shows device eligibility only.

### Prefill measurements for 0109

The tests use Qwen4 APEX I-Balanced v2, one slot, 2,048-token
microbatches, and 128 greedy output tokens. Each pair uses fresh
processes with the same binary and the same prompts. The table shows
the median paired change in prompt tokens per second. It excludes
one warmup per length and process.

| GPU | Server | Launch pairs × repetitions | 4,096 tokens | 16,384 tokens |
| --- | --- | --- | ---: | ---: |
| GB10 | Patched llama-server with dispatch logging | 6 × 2 | +4.09% | +4.15% |
| Thor | Patched llama-server with dispatch logging | 6 × 2 | +2.23% | +2.19% |
| RTX 5090 | LocalAI with dispatch logging | 3 × 3 | +3.19% | +3.24% |
| RTX 5090 | LocalAI with the final patch, default versus disabled | 3 × 3 | +2.58% | +3.13% |

The generated text matched in every pair. On the RTX 5090, the
final patch reduced median time to first token from 1,310 to 1,274 ms
at 16,384 tokens. The 512-token control split into 508 and 4 tokens.
Neither microbatch qualified. Median paired decode rates on both
long prompts changed by less than 1% on each device.

On an A100 SXM4 40 GB, an instrumented `llama-server` at the same pin
logged the first eligible dispatch. We used one slot and a 2,048-token
warmup per process. Four greedy pairs per length improved prefill by
a median of 1.56% at 4,096 tokens and 1.88% at 16,384. Every pair
improved. All 1,152 output IDs matched, including a 4,096-token prompt
at temperature 0.65 with seed 1.

With eight slots and one active request, we reversed launch order
for the second pair. Four greedy comparisons per length gave +1.57%
at 2,048 tokens and +2.20% at 4,096. Two sampled 2,048-token comparisons
gave −3.46% and +2.26%. All 1,152 IDs matched in these runs too.

## Vulkan checks on Strix Halo (December 2026)

The patched `llama-server` at `d6affb538` ran Qwen3.5-0.8B Artemis
Q4_K_M on a Radeon 8060S. All 25 layers ran on Vulkan. The tests used
one slot, a 4,096-token context, batch 2,048, microbatch 512 and flash
attention. Sampled runs used temperature 0.6 and seed 42. For each switch, the test
compared each of six runs with the mean of its adjacent controls and
took the median percentage change. The tests cover the standalone
server on Vulkan. HIP and concurrent requests remain untested here.

- **0093, automatic n-gram drafting.** On a 542-token copy prompt,
  greedy decode rose from 237 to 804 tokens/s over 192 generated tokens.
  Sampled decode rose from 234 to 592 tokens/s over 64 tokens. In each run, 0093
  proposed 161 greedy and 50 sampled tokens. The target accepted all of them.
  A 32-token prose prompt had no proposals and decode stayed within
  0.2%. Each output matched across all 13 runs. These cases ignored EOS.
- **0021, fast sampling.** Disabling it reduced greedy decode by 2.40%
  after 128 input tokens and 2.20% after 1,024. Sampled decode after
  128 tokens fell 2.14%. Token IDs matched. These tests and those for
  0022 and 0101 disabled automatic n-gram drafting.
- **0022, graph arenas.** Compared with mode 1, mode 0 changed prefill
  by +1.75% at 128 tokens and −0.13% at 1,024. Mode 2 changed it by
  −5.31% and +0.54%. The 128-token prompt always ran first after warmup.
  Decode changed by at most 0.60%. Token IDs matched.
- **0101, checkpoint forks.** Five requests alternated between two
  1,024-token prompts with a 768-token shared prefix. Each generated
  32 tokens. The first switch cost time (232 ms versus 224 ms with
  forks off). Returning to a branch reused 1,020 tokens instead of
  508. Median wall times for the three returns were 151, 151 and 146 ms
  with forks and 217, 218 and 218 ms without. All token IDs matched.
  This tested the RAM cache only.

Two Vulkan changes did not qualify. Changing the submission limit from
100 nodes to 32 or 512 gave no consistent prefill gain at both sizes.
The 32-node setting gained 2.63% at 128 tokens but lost 0.55% at 1,024.
The 512-node setting changed the same cases by +0.95% and −0.09%.

Changing the reduction in the recurrent gated delta net shader changed
greedy output after 1,024 input tokens. This affected all five variants
tested on 128-row states (4, 16 or 32 lanes per column, 8 lanes with
four packed rows, and 4 lanes with wave32). The four-lane variant
repeated the mismatch in all three confirmation runs. The 128-token
greedy and sampled outputs still matched.

## Measured and not carried (MTP proposal strategies, December 2026)

These trials used llama.cpp `87fc32a54` with the LocalAI patches and
Qwen3.6-35B-A3B APEX MTP I-Nano. One stream processed a 4,096-token
prompt. The table shows median changes in server decode tokens per
second over three paired greedy runs. The output cap was 96 tokens on
GB10 and 64 on Jetson AGX Thor. Prompt processing is excluded.

| Trial | Device | Repeated code | Repeated JSON | Prose |
| --- | --- | ---: | ---: | ---: |
| Extend three MTP tokens with up to three history tokens | GB10 | +15.8% | +38.9% | -4.8% |
| Same extension | Thor | +0.04% | +32.3% | -2.7% |
| Estimate acceptance separately at each draft position | GB10 | -1.3% | -0.04% | +5.3% |
| Same estimator | Thor | -0.8% | +1.1% | Output changed |

The extension used fixed three-token MTP as its control. All greedy
outputs matched. Prose had no matching continuations and slowed down
on both devices. A match after a neural draft still pays for that draft.

The estimator used adaptive MTP with a three-token ceiling as its
control. On Thor, two of three prose runs changed greedy tokens. A
48-token prose check at temperature 0.65 and seed 6631 also changed at
token 24. The GB10 prose result did not extend to code or JSON.

## Measured and not carried (December 2026)

### Short history matches with automatic MTP

At `d6affb538` we let one native MTP stream replace a neural proposal
with up to six tokens from recent history. A 16-token suffix or two
eight-token matches with the same continuation were enough. We tested
Qwen3.6-35B-A3B APEX MTP I-Nano on GB10. Each pair used the same
4,096-token input and generated 256 tokens with greedy sampling.

Repeated JSON matched the control in all three pairs. The median paired
change in decode speed was +18.4%. Code edits ranged from −14.4% to
+6.4%. On a request that switched from copying to explanation, all three
pairs produced different text. In one pair the target accepted all 51
copied tokens and the first difference came later, at token 86. A
96-token sample at temperature 0.65 and seed 6631 also differed. The
automatic control itself produced three distinct greedy explanations.
The length scheduler responds to elapsed time. These runs cannot
establish that the replacement preserved output. Patch 0102 instead
requires a 64-token match against the original prompt.

### Limits of automatic vocabulary screening

The two-bit screen did not consistently beat the existing automatic
shortlist. We ran a Qwen3.6-35B-A3B APEX MTP I-Nano model with one slot,
8,192 tokens of context and automatic draft length on `d6affb538`. Each
greedy request generated 256 tokens. The table shows median paired changes in
decode speed when the controller could also test the screen.

| GPU | Pairs | English prose | Code | Japanese | Korean | Added startup time |
|---|---:|---:|---:|---:|---:|---:|
| GB10 | 3 | −6.16% | −9.99% | +26.45% | −0.02% | 2.01 s |
| RTX 5090 | 6 | −1.55% | −1.03% | +4.67% | +3.40% | 1.50 s |

The screen used another 143,032,320 bytes. The controller kept its state
between requests. In one GB10 run it used the full head for the entire
Japanese response. The speed change includes the effect of switching
heads sooner. It does not measure the screen in isolation.

All Japanese responses matched across the paired runs. Some other
responses differed, including between repeats with screening disabled.
When we fixed the draft length at two and set the probability threshold
to zero on GB10, all nine paired responses matched. The two Japanese
speed changes then ranged from −39.81% to +27.22%. Each workload used
one prompt, so the results do not predict performance for a language.

## Measured and not carried (QSA indexer pool update, December 2026)

Fusing the pool update of the QSA indexer layers of Qwen4-35B-A3B into one
kernel cannot pay. We profiled the pin with patches 0001 to 0117 (`llama-bench`
with `-fa 1 -ub 2048`, and `llama-server` with 8 slots; nsys, graph nodes
traced one by one). A QSA layer (10 of 40) updates the pool with 12 kernels:
`fill`, `concat`, `set_rows` (raw key store), `get_rows` (member keys), three
`add` (sum of the 4 members), `scale`, `rms_norm`, `rope_multi`, `set_rows`
(pooled key store), and `get_rows` (read of all pooled keys for the scorer).
Every one of them runs on a few thousand floats, so at prompt time they take
a few microseconds each and at decode time they cost launches, not bytes.

| GPU | Test | Pool ops per QSA layer | Share of GPU kernel time | Upper bound of a fusion |
|---|---|---:|---:|---:|
| Thor | pp4096 | 152 us | 0.12% | under 0.1% |
| Thor | pp16384 | 196 us | 0.15% | under 0.15% |
| Thor | tg128, 1 stream | 24.5 us (chain 17.6 us) | 1.20% | about 0.7% |
| Thor | 8 streams, 128 tokens each (server) | 34.5 us (chain 19.7 us) | 0.70% | about 0.4% |

The upper bound at decode assumes one fused kernel of about 4 us replaces the
12 and keeps the whole difference of the measured chain (the wall time of the
11 update kernels, 17.6 us, less 4 us, over 10 layers). At prompt time the
bytes are 0.1% of the step and the kernels already run at launch cost. Both
are far below the 2% needed to carry a patch and the 5% needed to start one.
The public engine loopy (`update_pool_fused`) has this fusion, but we did not
measure it. Re-open only if the pool ops grow (a smaller compress ratio, or a
very large `n_new` per ubatch) or if the top-k and attention kernels that
follow them get much faster.

## Measured and not carried (replay rollback of NemoChonk, December 2026)

Before llama.cpp `a1798caa4` the pin lacked NemoChonk in `llm_arch_supports_rs_rollback` and in the `rs_replay` list, so every MTP
round saved a recurrent-state checkpoint, and every rejected draft restored it and decoded the accepted tokens once more (a whole
extra forward pass). A patch that added NemoChonk to both lists (the pending rows and the replay count in delta steps, 3 per
token; no kernel change) was measured and then dropped, because upstream #35206 landed the same change in that pin. Nothing is
carried; the numbers show what the upstream path gives.

Cost per verify round (F32 state, bytes): the rollback adds 46 to 85 MiB for NemoChonk Nano (K 3 to 6) on top of the 96 MiB state
read and write that a one-token step also pays, 0.7% to 1.3% of a decode step on GB10; for Qwen4 it adds 17 to 31 MiB on 120 MiB,
0.4% to 0.7% (0.2% to 0.4% on an RTX 5090). Per-position snapshots would move 144 to 360 MiB per round, 0.7% to 5.5% of a step.
The checkpoint path costs a forward pass per rejected draft, so replay is the design.

NemoChonk Nano APEX with its MTP draft model, fixed draft length, three alternated rounds, three prompts, median tokens per
second. Off is the checkpoint path (`n_rs_seq` 0), on is the replay rollback. GB10 had its clocks capped (SM 2190 of 3003 MHz).

| Draft length | GB10 off | GB10 on | Thor off | Thor on | Thor, pin `a1798caa4`, off | on |
|---|---|---|---|---|---|---|
| 1 | 39.1 | 49.1 | 37.6 | 45.8 | | |
| 2 | 39.2 | 51.8 | 35.8 | 47.9 | 37.2 | 48.2 |
| 3 | 35.5 | 51.2 | 33.1 | 45.9 | | |
| no drafting | 38.2 | | 34.2 | | 34.8 | |

On is 1.22 to 1.46 times faster than off in every round, and 1.29 to 1.40 times faster than plain decoding; the checkpoint path
gains 2% to 10% over plain at lengths 1 and 2 and loses 3% to 7% at length 3. Draft acceptance per drafted token does not change
(0.706 on and 0.710 off at length 1, 0.580 and 0.596 at length 2, 0.462 and 0.469 at length 3, GB10). Text is identical in all
18 requests at length 1 and in about half at lengths 2 and 3, as it is between the checkpoint path and plain decoding: a drafted
batch gives other float sums than a one-token step, so a greedy text can fork.

Exactness, with a forced rejection at every draft length d from 1 to K and every accepted count a from 0 to d (K 3 and 6), on the
upstream path: the logits of the accepted positions are bit-equal whatever tokens were rejected (CPU, tiny random NemoChonk: 88 of
88 and 344 of 344, and the real model on GB10 and Thor: the same). On the CPU the largest logit difference to a one-token run is
2.5e-5 and 2.9e-4, the checkpoint path's own is 1.6e-5 and 3.4e-4. On the real model on a GPU it is 2 to 9 for the replay, the
checkpoint path and the Qwen4 rollback alike (the float order of a drafted batch), not smaller, so bit-equality with a sequential
run is not reachable on this pin for any of them.

`test-backend-ops -o GATED_DELTA_NET` on CUDA (GB10, Thor) fails 7 to 9 cases of 16 heads with a long prompt (NMSE about 9e-6
against a limit of 1e-7), also on a build that has no NemoChonk patch, so that patch does not cause them. The RTX 5090 and RTX PRO 6000
were not measured.

## Measured and not carried (L2 cache hints and tile order from Basalt, December 2026)

We checked the cache tricks of Basalt master (MIT, `413be71dd`) that were not already in the series, as ideas only (no
Basalt code). A standalone benchmark ran our kernels with their arithmetic unchanged. Each launch started with a
flushed L2 (a 96 MiB write). We ran 3 or 4 alternated rounds of 10 launches and took the median. GB10 ran at an SM
clock of 2,190 MHz (capped), Jetson Thor at its default clocks. Every variant gave the same bytes as the kernel it
replaces. The stop rule was a kernel under 10% faster.

| Idea (Basalt commit) | Our kernel | GB10 | Jetson Thor | Why not |
|---|---|---|---|---|
| Single-pass FP4 quantiser, row kept on chip (`984277163`, `6a6acee4c`) | `ext_moe_quantize_input` of `localai.moe.fp4` | row in registers: 1.8% to 8.0% slower; with `__ldcs` loads: 4.9% faster to 3.1% slower (512 to 8,192 tokens, K 2,048 to 4,096) | registers: 6.6% to 37.5% slower; `__ldcs`: 10.7% faster at 2,048 tokens, 0.3% faster at 4,096, up to 6.1% slower at 8,192 | the kernel runs at 107 to 153 GB/s. Its time goes to the search over 5 scales, not to the second read, which already hits the cache. Holding the row lowers occupancy |
| Grouped token raster in the int8 GEMM (`0cdd4ad28`) | `li8d_gemm<64,4>` (0122), against the order that master runs (0342 bands) | groups of 512 tokens: K 2,048 at 4,096 tokens 2.1% to 19.6% slower; K 4,096 at 4,096 tokens 4.5% and 8.1% faster than the 0342 band of 2,048 tokens | K 4,096 at 4,096 tokens 6.6% and 6.8% faster; K 2,048 0.8% to 3.6% faster | under 10% for the shapes where it helps, and slower on GB10 for the K 2,048 projections, the largest int8 GEMMs of Qwen4. At ub 4096, ssm_out and attn_output take about 90 ms of a 16K prompt, so 8% of them is about 7 ms |
| Streaming stores (`__stcs`) of the F32 output of the int8 GEMM (an extension of `e1f31a8a2`) | `li8d_gemm` epilogue | K 2,048: 1.4% and 3.2% slower; K 4,096 without bands: 4.4% and 12.3% faster (master runs bands there) | 0.6% faster to 0.2% slower | about equal to the bands that master already runs |
| L2 priority on the int8 GEMM loads (`cp.async ... L2::cache_hint`, `evict_last` on the activation, `evict_first` on the weights) | `li8d_gemm` loads | the kernel stops with an illegal instruction on sm_121a | runs | does not run on GB10 |

Related result measured on our nodes. The weight hints of decode
(bulk L2 prefetch, `evict_first`, `L1::no_allocate`, `L2::256B`) gave no change on GB10 earlier in December.

## Measured and not carried (small upstream pull requests, December 2026)

GB10, Qwen3.8 Flash-Next IQ3_XXS unless said, greedy, three alternating runs,
median. Same binary, the pull request's path on and off.

| Pull request | What it does | Result | Why not |
|---|---|---|---|
| ggml-org/llama.cpp#34074 | skips the mmap prefetch when the model is larger than host RAM | cold load 81.2 s with and without; decode and first token unchanged | acts only on a model larger than RAM with no lazily read tensor; Flash-Next has a lazy per-layer shard. The author's 200 GB case was not measured |
| ggml-org/llama.cpp#33976 | qwen4exp: a RAM cache of the hot per-layer embedding rows and an F32 upload | with the shard lazily read (31 GiB budget, cache active): decode 26.7 to 26.9, 29.8 to 29.8, 25.9 to 26.0 tok/s in pass 1, 28.9 to 28.8, 30.1 to 30.4, 26.1 to 26.4 in pass 2; first token within 2%; text identical in 21 of 21 | gain under 2% (about 1% at most); in the default fit the table is in device memory and the path does not run |
| ggml-org/llama.cpp#34046 | qwen35 and qwen35moe: crop the output rows before `wo` of the last layer | Qwen3.8-27B Q4_K_M, prompt 4096 at ubatch 2048: 1024 to 1027 tok/s (+0.4%); prompt 512: +0.2% | one layer of the model; under the 2% bar. Exactness of the text was not checked |
| ggml-org/llama.cpp#33856 | ngram-mod stores a check value and returns nothing for a slot of another n-gram | read only, not run | drafts only, the target verifies, so output is unchanged; the author's own table shows about one point fewer useful draft tokens, twice the table memory and slower table calls |

### Drafting experiments on Qwen4-35B-A3B (not carried)

- **DFlash2 acceptance at long context: no defect.** An apparent fall from 0.93
  at 4K to 0.24 at 100K came from very small draft counts and a different
  prompt in each cell. With the same text behind 3K to 100K tokens of filler,
  acceptance varies more between prompts than between lengths (Thor and GB10).
  A larger drafter window made it worse (0.10, 0.04, 0.03, 0.02 for 2048 to
  16384 positions).
- **MTP and DFlash2 together: not built.** The pin runs several `spec_type`
  drafters in a fixed order and cannot load MTP with a separate drafter
  (ggml-org/llama.cpp#27839). From measured cells, a chooser that always took
  the better of the two would gain under 1% on GB10 and on Thor.
- **Target and drafter in one GGUF: not carried.** Two files with `draft_model`
  already work. A bundled file needs a loader patch and stock tools reject it.
- **DFlash2 step time.** On GB10 the verify graph costs about the same as in an
  engine written for this model; the difference is the time between graphs and
  a shorter draft window on prose. Patch 0021 removed part of the first.

### ggml-org/llama.cpp#34348 (CUDA: MMVF for F32 matrices of few rows)

Open pull request, read at the time of the Qwen4 patch scan. It moves the
few-rows rule that BF16 already has in front of the type switch of
`ggml_cuda_should_use_mmvf`, so that F32 routers with 4 or more columns can
take the mat-vec kernel instead of MMF. It applies on top of the series.

Measured on NVIDIA Thor (compute capability 11.0, 20 SMs), Qwen4-35B-A3B,
series without and with the pull request. `test-backend-ops -o MUL_MAT`:
2898 of 2898 on both, with the pull request's F32 cases.

| Setting | Without | With | Change |
|---|---:|---:|---:|
| `llama-bench -p 256 -ub 4`, tok/s, 3 alternated rounds | 150.1 | 150.9 | +0.5% |
| `llama-bench -p 256 -ub 8` | 205.4 | 205.3 | 0.0% |
| decode, 256 tokens, 9 requests | 56.2 (55.8 to 56.6) | 56.3 (55.5 to 56.6) | +0.1% |
| decode, `draft-mtp`, 3 draft tokens, 9 requests | 66.0 (65.2 to 66.3) | 66.5 (65.5 to 67.0) | +0.7% |

Greedy text was identical in all requests of each setting, with the same
accepted draft count (158 of 288).

Why not carried: the rule never fires for this model on this GPU, so the
differences above are noise. A debug print showed the router (256 rows, K
2048) at 4 and 8 columns failing the budget `rows x columns x 256 <= SMs x K`:
at 4 columns it needs at least 128 SMs. GB10 was not run.

Open, if someone asks again:

- Discrete GPUs: the pull request reports +5.6% at `-ub 4` for this model on
  an RTX 5090 (170 SMs). LocalAI has not measured it.
- Routers with few rows (gpt-oss, 32 experts) can pass the budget on small
  GPUs too. Not measured by LocalAI.
- Where the rule fires, F32 runs in FP32 instead of TF32, so the pull request
  says its output differs slightly from upstream. It is not bit-identical.

### ggml-org/llama.cpp#34218 (CUDA: MoE mat-vec for 2 to 8 tokens)

Open pull request. It tunes the upstream `MUL_MAT_ID` kernel for 2 to 8
tokens on Hopper (compute capability 9.0) in two ways: 4 rows per block when
the K loop has 1 or 2 iterations, and 2 warps per token for the fused gate
and up of Q4_K, Q5_K and Q6_K at up to 3 tokens. It leaves every other GPU as
before. It applies on top of the series at the pin with line offsets only, and
it does not touch the kernels of 0016, 0026 or 0092.

Measured on NVIDIA Thor (compute capability 11.0), Qwen4-35B-A3B with Q5_K,
Q6_K and Q8_0 experts, with the Hopper condition replaced by a switch, same
binary, 3 alternated rounds, median. `test-backend-ops -o MUL_MAT_ID`
(1596 of 1596) and `-o MUL_MAT_FUSION` (2072 of 2072) pass with the changes
off and on.

| Setting | Off | 4 rows | 2 warps | Both |
|---|---:|---:|---:|---:|
| `llama-bench -p 512 -ub 2`, tok/s | 111.4 | +0.6% | -1.3% | -0.4% |
| `-ub 3` | 141.8 | +1.4% | -2.5% | -1.3% |
| `-ub 4` | 150.2 | +1.4% | -0.1% | +1.2% |
| `-ub 8` | 204.6 | +1.9% | 0.0% | +1.7% |
| `llama-batched-bench` decode, 2 sequences | 93.1 | 0.0% | -0.1% | -1.3% |
| decode, 4 sequences | 130.8 | +1.3% | +0.2% | +1.0% |
| decode, 8 sequences | 177.7 | +1.4% | +0.2% | +1.4% |
| `draft-dflash2`, 3 draft tokens, 1 stream | 73.1 | +1.0% | -0.6% | +0.1% |
| `draft-dflash2`, 7 draft tokens, 1 stream | 63.7 | +1.1% | -0.5% | +1.2% |

The text and the draft counts of the drafting runs were identical in all four
arms, greedy and at temperature 0.8 with a fixed seed.

Why not carried: no setting reaches 2%. The split over 2 warps is slower on
Thor. No GB10 run: there, few-row MMQ takes Q4_K, Q5_K, Q6_K and Q8_0 experts
from 2 tokens, so this model does not reach the changed kernel.

Open, if someone asks again:

- Hopper: the pull request reports +0.7% to +6% on an H200 at `-ub` 2 to 8.
  LocalAI has not measured it. It needs a discrete-GPU measurement.
- Types that stay on this kernel on GB10 (Q4_0, Q4_1, Q5_1) and MXFP4 experts
  on Thor were not measured end to end.

### Two scheduler changes to the paged serving policy (not carried)

Measured on NVIDIA Thor with Qwen3-8B Q4_K_M, `-b 2048 -ub 2048`, 32 slots,
unified KV, paged serving with its defaults, greedy, same binary with the
change switched on and off, medians. The long prompts are 8192 tokens.
GB10 was not run.

**A fair-share floor for `prefill_cap`** (`cap = max(prefill_cap, prompt room
of the step / prompts being read)`, as vLLM raises its long-prompt threshold).
The floor acts only when two or three prompts are read at once: with four or
more, the share of a 2048-token step is at most the default cap of 512.

| Cell (4 or 5 runs per arm) | Cap 512 | With the floor |
|---|---:|---:|
| 2 long prompts beside 1 decoding stream: mean first token | 11.37 s | 10.61 s |
| the same: tokens/s | 482 | 495 |
| the same: longest gap of the decoding stream | 1.29 s | 2.35 s |
| 2 long prompts, idle server: mean first token | 13.26 s | 13.65 s |
| 2 long prompts, idle server: tokens/s | 921 | 930 |
| 3 long prompts: mean first token | 21.26 s | 21.39 s |

Why not carried: one cell is faster, and it pays for it with a stall of the
running stream that is almost twice as long. Larger prompt steps are not
cheaper per token on this model, so the total prefill work does not change.
The 99th percentile of the gaps in that cell falls from 986 ms to 47 ms, but
only because half as many gaps (8 instead of 16) now fall below the 1% mark.

**Order by uncached tokens only under KV pressure.** Without pressure the
gate is the same as order by arrival, so that order was measured.

| Cell, no KV pressure (3 runs per arm) | By uncached tokens | By arrival |
|---|---:|---:|
| 32 prompts of 256 to 8192 tokens: mean first token | 36.4 s | 45.0 s |
| the same: median first token | 18.4 s | 29.8 s |
| 16 such prompts beside 8 decoding streams: mean first token | 11.1 s | 13.1 s |
| the same: median first token | 5.0 s | 6.2 s |

Why not carried: the order by uncached tokens (shortest first) helps with and
without KV pressure. Throughput is the same within 1%.

### ggml-org/llama.cpp#34122 (CUDA: q8_1 rows of RMS_NORM*w written by the norm)

Open pull request, read at its head `3a845a3d`. The fused norm kernel also
writes its output as q8_1 rows, and MMVQ reads them instead of quantizing its
input once per matmul. It applies on top of the series with small fuzz.

Measured on NVIDIA Thor (compute capability 11.0), one build, the pull
request's environment variable `GGML_CUDA_CONVERT_SCRATCH` 0 and 1.

- `test-backend-ops` for RMS_NORM, RMS_NORM_MUL_ADD, MUL_MAT and MUL_MAT_ID
  passes. These tests do not go through `graph_optimize`, so they do not cover
  the new path.
- `llama-perplexity` output is identical on Qwen4-35B-A3B and Qwen3.8-27B
  Q4_K_M at ubatch 1, 4 and 8, also with the V projection on the CPU.
- Server, 192 tokens, 1 and 8 streams, 3 alternated rounds: single-stream text
  is identical. Text at 8 streams differs between repeats of the same arm too.
- On dense models the path runs: with `GGML_CUDA_DISABLE_GRAPHS=1`,
  `quantize_q8_1` calls over one prompt and 16 decode tokens drop from 2707 to
  897 (Qwen3-0.6B). With graph replay on, Qwen3.8-27B drops from 677 to 257.
- **On Qwen4-35B-A3B it does not run at all**: 7289 calls with 0 and with 1,
  also with `LLAMA_LOCALAI_HC_NORM=0`. In `qwen4exp.cpp`, attention and FFN
  read the output of the hyper-connection mix (`DSV4_HC_PRE`), not of
  `RMS_NORM * w`, and the one norm that does feed a matmul is reshaped to a
  wider row, which the pull request's lookup rejects. The Qwen4 rows below
  therefore show only noise.

| Setting (decode tok/s, 3 rounds) | Change with the rows from the norm |
|---|---:|
| Qwen4-35B-A3B, `llama-batched-bench`, 1 and 8 streams | 55.6 to 55.6, 175.5 to 175.8 |
| Qwen4-35B-A3B, server, plain, MTP and DFlash2, 15 cells | -2.0% to +0.8% |
| Qwen3.8-27B Q4_K_M, `llama-batched-bench`, 1 and 8 streams | 13.3 to 13.4, 88.9 to 87.9 |
| Qwen3.8-27B Q4_K_M, server, plain and DFlash2, 12 cells | -0.8% to +0.2% |
| Qwen3-0.6B Q4_K_M, `llama-batched-bench`, 1 and 8 streams | +0.2%, +1.1% |

Why not carried: no setting gains 2%. Where the path runs, the quantize
launches go away, but they do not cost measurable decode time on this GPU.
For Qwen4 there is nothing to gain from it.

Open, if someone asks again:

- Discrete GPUs: the pull request reports +2.5% to +7% decode on an RTX PRO
  6000 Blackwell. LocalAI has not measured it.
- GB10 was not run.

## Rules for 0002

- Scope: server scheduling policy and small getters. The hooks live in
  `tools/server/server-context.cpp`, the option fields in `common/common.h`.
  0003 and 0004 also touch `server-task.h` (the priority, queue time and
  uncached-token fields) and `server-queue.*` (the deferred-queue order), as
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
  for `paged_serving` in `common.h`). Forks that drop `patches/`
  still build and run without paged serving. They warn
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

Sizes (0340). The write queue is `queue_limit(cache_ram)`: half of the RAM
cache, the whole cache up to 3 GiB, at least 256 MiB, 4 GiB without a RAM
limit. It was a quarter between 256 MiB and 2 GiB: a state larger than the
queue is always dropped, and one state of a 40k-token chat of a hybrid 35B
model with a q8_0 KV cache is 1.25 GiB, so with `cache_ram:4096` every such
save was dropped. A model file without `cache_ram` gets the RAM cache of
`auto_cache_ram_mib`: the free host memory after the load
(`free_after_load`: MemAvailable less the host weights of a mapped, not locked
load, since the kernel counts them as page cache, and limited by every cgroup
v2 level of the process), less max(4 GiB, an eighth of the memory), a quarter
of that (a third on a discrete GPU) for the cache and its queue together,
between 256 MiB and 8192 MiB. The memory kind comes from where the weights are
(`memory_kind_of`), not from `n_gpu_layers`. With paged serving the size is at
least the KV cache of the contexts, at most 8192 MiB (`stash_floor_mib`): the
RAM stash of preempted slots that cannot be read again is capped by
`cache_ram` (`serving_policy::stash_fits`). Unknown free memory keeps 8192
MiB. The load reports the size in `engine_defaults.prompt_cache`. The disk
tier keeps its own size limit; only its write queue follows the RAM cache.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| D1 | `set_cache_key`, `any_salt` in `server-common.*` | Cache key of `server_tokens`: a salt field (zeros: the shared namespace), and `get_common_prefix` returns 0 between different salts. The files of the disk tier carry no salt: their tokens are marked `any_salt` and `find` checks the namespace of the file name (the first 8 bytes of the salt) before it compares tokens; a loaded state takes the salt of the request. So live slots, the RAM cache and the disk never share a prefix across namespaces. `persist` is false once a token of a zero-retention request is in the prompt; such a request has a private salt (`prompt_cache_policy::private_salt`), so its cells never reach a prompt that may be saved. A restored slot file has `any_salt`: the next task adopts it, and it is never persisted. |
| D1b | `get_tokens_raw`, `get_media_marks` in `server-common.*`, `reuse_chain` in `server-slot-sched.cpp` | The reuse counter hashes the tokens as they are (media placeholders included, `get_tokens()` asserts with a projector loaded) plus the media ids, in `prompt_cache_policy::block_chain`. `prompt_cache_disk_check.cpp` (ctest, `LLAMA_GRPC_BUILD_TESTS=ON`) runs the real `server_prompt_cache_disk`: restart hit, no hit across namespaces, zero retention, partial prefix, the reuse rule, a multimodal server. |
| D2 | `re_file_name`, `make_name` in `server-slot-sched.cpp` | File names `{compat}-{namespace}-{hash}.cache`, the hash being the first half of the SHA-256 of the prompt (`server_tokens::get_hash()`, the media ids included) and the namespace the first 16 hex characters of the salt. LocalAI's janitor reads it to apply per-user quotas and to purge one user. |
| D3 | `enqueue`, `writer_loop`, `write_behind`, `server_state_buf` | `pop_oldest()` moves the state to a writer thread; the queue is bounded (`prompt_cache_policy::queue_limit`) and drops its oldest entry when full. When all slots go idle, the idle slots worth keeping go to the RAM cache and the newest RAM entry not on disk yet goes to the writer as a snapshot that shares its state buffers (`server_state_buf`, filled once and only read after), so a large entry is written in the background without a copy, one at a time. A lookup takes the directory with `try_lock` and gives up while a write runs, so no request waits for the disk. |
| D4 | `wants`, `likely_reused`, `observe_prompt` | Written only: persistable prompts of at least `cache_disk_min_tokens` (1024 from LocalAI), whose prefix was seen in at least two requests (`seen_counter`, fed at the `keep_first(n_past)` launch; upstream no longer keeps block hashes, so `prompt_cache_policy::block_chain` computes them from the tokens, the salt and the media ids, only when the disk tier is on), when a read could beat the prompt speed (`should_write`). At most 3 checkpoints per file (`keep_checkpoints`). |
| D5 | `check_space` | Free space of the filesystem before each write: below the low watermark (max of 15% and 10 GiB) no writes and the oldest files go until the watermark is met; below the critical one (5%) the tier is off until free space is above the low watermark again. One log line per change. |
| D6 | `opts.ttl_s`, `opts.ns_quota` | Files unused for longer than the ttl are deleted on the next scan and never matched. A namespace over its quota loses its own oldest files first. |
| D7 | `should_read`, `observe_prefill` | A file is read only if reading it beats computing the tokens it adds (`LOCALAI_PROMPT_CACHE_READ_MBPS` from LocalAI's probe, the prompt speed measured on this model and kept in `.speed` across restarts; 0362 writes it with the entries). Unknown speeds do not block. |
| D8 | `flush_prompt_cache(int64_t deadline_us)`, `flushed` | The save on stop is bounded (3 s in `destroy()`), once per loaded model. `Free()` in `grpc-server.cpp` stops the server loop, saves within 3 s (`drain`, then the RAM entries newest first; a write past the deadline is abandoned) and answers Unimplemented so LocalAI still stops the process. |
| D9 | `start_read`, `reader_loop`, `paged_disk_read` (0100) | See "Rules for 0100" below. |

## Rules for 0100 (disk prompt restores off the server loop)

A restore from the disk tier read the whole cache file inside
`paged_admit`, so no slot decoded until the read ended. The files are large:
about 27 MiB per 1000 tokens for Qwen4-35B-A3B, 3.4 GiB at 128K.

- The lookup (`find`, `refresh`, the read-or-recompute gate) stays on the
  server thread. Only the file read moves to one reader thread. It copies what
  it needs from the entry and takes no lock while it reads; `touch`, the
  statistics and the removal of a bad file run afterwards under the locks.
- The slot waits as for free cells: it holds no cells and it keeps its place
  in the admission order, so a younger request does not pass it. The restore
  into the context (`llama_state_seq_set_data_ext`) stays on the server loop.
- A request that goes away drops its read; a queued read is skipped.
- The thread reads only when another slot is generating at the moment the
  request is admitted. A restored request that is alone gets its first token
  sooner from the blocking read: the thread read took 0.1 to 0.2 s longer on
  GB10 for nothing, and nobody gained from it.
- Only paged serving. Without it the launch path reads on the server loop, as
  before.
- `LLAMA_LOCALAI_DISK_ASYNC_READ=0` turns it off. There is no model option.

Measured with Qwen4-35B-A3B Q4, 8 decoding streams, the cache file on the
local disk, one restore per run, 3 runs, medians in milliseconds. "Gap" is the
longest time between two tokens of a stream during the restore (median
stream). "Cold" drops the file from the page cache first.

GB10, `grpc-server` with the default paged serving, cold:

| Prompt tokens | Gap, off | Gap, on | First token of the restored request, off | on |
|---|---|---|---|---|
| 16384 | 687 | 220 | 728 | 917 |
| 131072 | 3545 | 1012 | 3686 | 4853 |

The GB10 runs above read on the thread also when the request was alone; the
alone case is in the Thor table below. With 8 streams the code path is the
same as measured.

Thor, `grpc-server` with the default paged serving, cold, 3 runs, medians
[range], with the gate (a run of the rebased series on the pin of 2026-12-15
gave the same, within 10%): "off" is `LLAMA_LOCALAI_DISK_ASYNC_READ=0`.

| Prompt tokens | Streams | Gap, off | Gap, on | First token, off | First token, on | Read, off | Read, on |
|---|---|---|---|---|---|---|---|
| 16384 | 0 | - | - | 421 [417-443] | 405 [398-407] | 292 | 281 |
| 16384 | 8 | 398 [394-398] | 169 [168-171] | 449 [434-453] | 504 [483-538] | 271 | 270 |
| 131072 | 0 | - | - | 1963 [1933-2003] | 1945 [1944-1948] | 1491 | 1475 |
| 131072 | 8 | 1858 [1837-1872] | 448 [440-454] | 1953 [1950-1976] | 2138 [2064-2139] | 1426 | 1534 |

Alone, "on" took the blocking path (the log shows `read:`, not `reader_loop:`),
so the first token is the same as with the switch off. With 8 streams the read
on the thread was 0.1 s slower at 128K on Thor and 1.1 s slower on GB10, where
the streams and the read compete for the same memory; that is the whole extra
first-token time and it cannot be removed without stalling the streams again.
Ways to shorten it, not measured: several threads reading chunks of the file,
and a buffer that is not zero-filled before the read.

Thor, `llama-server` with the same paged serving settings. "Before" is the
build without the patch. The median gap without a restore was 55 ms, and the
admission of a small new request alone made a gap of about 210 ms.

| Prompt tokens | State MiB | Read on the loop, cold / warm | Gap before, cold / warm | Gap after, cold / warm | First token before, cold / warm | After, cold / warm |
|---|---|---|---|---|---|---|
| 4096 | 289 | 162 / 53 | 279 / 177 | 133 / 133 | 317 / 192 | 310 / 238 |
| 16384 | 590 | 289 / 87 | 428 / 233 | 180 / 180 | 467 / 265 | 504 / 339 |
| 65536 | 1793 | 752 / 217 | 1011 / 469 | 297 / 292 | 1078 / 563 | 1178 / 657 |
| 131072 | 3396 | 1353 / 377 | 1793 / 774 | 449 / 450 | 1890 / 899 | 2084 / 1091 |

The price: the restored request gets its first token later, because its read
now shares the machine with 8 decoding streams: up to 0.2 s later on Thor, and
on GB10 0.2 s at 16K and 1.2 s at 128K. The other streams get tokens in that
time. What is left of the gap includes the copy of the state to the GPU, which
stays on the server loop (16 ms at 4K and 0.23 to 0.27 s at 128K on Thor).

Outputs of a restored request were the same with the switch on and off: greedy
on GB10 and Thor at 16K and 128K through `grpc-server`; greedy and temperature
0.8 (fixed seed) on Thor at all four sizes, also against the build without the
patch, and for two restores in flight at once. A file that fails in the reader
thread (a checkpoint size that does not fit, found only when the file is read)
and truncated files were removed and the prompt was computed again. A client that left during a 128K read did
not disturb the server.

With 0101 (`LLAMA_LOCALAI_CKPT_FORK`) on the same build, on Thor with one
stream generating: a fork of a conversation on the disk was restored on the
thread and the next turn of the first conversation then computed 100 tokens
(2148 with the fork rule off); counts, disk loads and outputs were the same
with the thread and with the blocking read, with the fork rule on and off.

Not measured: discrete GPUs, Metal.

## Rules for 0093 (n-gram drafting by default, with a self-off rule)

LocalAI's drafting mode `auto` (`spec_auto`) is on for every model, but with no
draft model and no MTP it had nothing to draft with, so the server decoded one
token per step. Upstream's n-gram drafters need no model and no memory: they
copy the tokens that followed the last occurrence of the current words. They
gain a lot on text that repeats its input (code edits, quotes, summaries that
quote) and are not on by default, because a rejected draft costs a verify
batch and on some engines that cost is large.

### What it does

1. **Default drafter.** In `load_model`, before the output limits are sized, a
   server with `spec_auto`, no multimodal projector, no embedding mode, no
   draft model and no drafter type gets `ngram-simple` with upstream's
   defaults (lookup 12, draft up to 48). With a draft model, MTP, any
   configured type or `spec_mode:off`, nothing changes. `LLAMA_LOCALAI_NGRAM_AUTO=0`
   adds nothing.

   **An explicit `none` adds nothing either.** `spec_type:none` (or
   `speculative_type:none`, or the passthrough flag `--spec-type:none`) means
   no drafting. An unset type has the same value in `common_params`, so
   `grpc-server.cpp` records that the model asked for it and turns
   `spec_auto` off (a log line says so). It wins over `spec_mode:auto`,
   `--spec-auto`, `localai_ngram_auto:true` and `LLAMA_LOCALAI_NGRAM_AUTO`:
   those only say how a drafter runs, `spec_type` says which one. With a draft
   model nothing changes. `LLAMA_ARG_SPEC_TYPE` is not read by this backend.
2. **No hand-over.** The server called `yield_to_queue` around
   `common_speculative_draft` and `common_speculative_process` on every step,
   so the queue worker took the step for a lookup that takes microseconds.
   When every drafter reads only the token history (`spec_ngram_only`) both
   run in the decode thread, and `process()` is skipped (an n-gram drafter
   reads no prompt). This is the 1% to 3% that the no-draft cells lost.
3. **The rule** (`ngram_gate.h`, standard library only, `ngram_gate_test.cpp`):
   - The wall time of decode-only steps is kept per number of decoding
     streams and per class of batch size (1, 2, 3-4, 5-8, 9-16, 17-32, 33-64,
     65-128 tokens). `rho` is the extra cost of a step with drafts, in plain
     steps. A class nobody timed costs at least the largest smaller class
     that was timed.
   - A step with `n` streams and `d` drafting slots that costs `1 + rho` plain
     steps makes `sum(accepted) - n * rho` more tokens than `n` plain steps.
     A slot is charged `n * rho / d`. (Charging only `rho / d` was a bug: all
     streams wait for the verify.)
   - Per slot: the draft length starts at 8, grows by 4 when a draft was
     accepted by half and paid, halves when it did not pay, and is cut to the
     longest length (halving down to 1) whose expected gain, the slot's
     smoothed acceptance times the length minus the charge, is positive,
     with the same length assumed in every slot that is on.
   - A score of `accepted - charge` per verify, decayed by 0.7, turns the slot
     off below -1. It waits 8 steps (then 16, 32, 64 after each failed probe)
     and asks with 4 tokens, one slot per step; a probe accepted by half or
     more with a gain brings it back at once. A new request starts again.
   - A test of the whole mode, for each number of streams from two (one
     stream is left to the rules above): 12 steps with drafting allowed and 12
     without, then a stretch of 128 steps (doubling while the verdict repeats,
     at most 2048) in the winner. Drafting stays on unless the plain steps
     made 3% more tokens per second. If the drafting block ran more than 15%
     above the rate of plain steps timed before, the plain block is skipped.
     The verdict is logged (`ngram_auto: N streams: A tokens/s with drafting, B
     without: ...`). It exists because the cost model cannot see everything: on
     a hybrid model with a streamed MoE the verify batches of 8 streams left
     the fast expert-cache path (it serves up to 32 tokens) and the model
     predicted a gain that was a loss of 15% to 28%.
4. **Mixture-of-experts: drafting for one stream at a time.** After the model
   loads, a server that got the default drafter from step 1 and finds an expert
   count above 0 (`<architecture>.expert_count`) in the metadata does one of
   two things.
   - Experts in memory: it sets `spec_max_streams` to 1 (0002), so drafting
     pauses while more than one stream decodes. For the default drafter the
     patch skips the hysteresis of 0002: the drafter has no state, so it drafts
     again at the first step with the count back at the limit, also under a
     limit the model sets. A
     `spec_max_streams` of the model wins. An explicit 0 arrives as -1, which
     0002 reads as never pause too: `grpc-server.cpp` writes it, because 0 is
     also the value of a model that set nothing.
   - Streamed experts (a MoE cache: `moe_cache_size`, `moe_cache_host_size`,
     or the fit record of `fit_stream`): the drafter stays with `n_parallel` 1
     and is dropped with several slots.
   Why: several streams that verify drafts together cost what the rule cannot
   see well. The MoE expert cache serves batches of 32 tokens or less, so the
   verify batch of 4 or 8 streams leaves that path (about 25 plain steps on the
   streamed Flash-Next model); a hybrid model that undoes a partly accepted
   draft with a checkpoint restore replays it one step later. Measured with the
   drafter at several streams: streamed Flash-Next story -3.0% at 4 streams and
   code -8.2% at 8 streams; resident Flash-Next doc6k -5.7% (the rule before
   the replay charge) and -4.4% (with it) at 4 streams; resident
   Qwen4-35B-A3B code -8% at 4 and 8 streams. Dense models draft at any number
   of streams. The gate charges one token for each draft that is undone by a
   restore (`rollback_cost`) once the server has seen one, and a slot for which
   no draft length pays waits and probes as one that fell back.
5. A request with `n_probs > 0` gets no draft (upstream returns none for it
   with a draft).

### With paged serving

An n-gram drafter, the default one or a configured one (`spec_ngram_only`: no
draft context, every type an n-gram one), must not change what paged serving
does for a slot. The hooks of 0002 test `can_speculate()`, which is true for
it, so this patch narrows two of them:

- **Prefix attach (H7)** is on. Before this, the default drafter turned prefix
  sharing between live slots off without a word. The drafter has no state to
  copy, and it drafts from the slot's tokens, which hold the attached prefix
  (`common_speculative_begin` gets them too). Attach needs a memory with
  partial removal, so a rejected draft only removes the slot's own positions
  after the shared ones.
- **Preemption pass (H5).** It claims one cell for a decoding slot, plus the
  draft of a replay, instead of up to 64: a new n-gram draft is optional, so no
  cached prompt is dropped and no request is preempted for it. `paged_spare`
  holds the cells nobody claimed, and the fresh drafts of the step are cut to
  them, so a verify batch does not overflow the pool. Near a full pool,
  drafting stops.

The other tests of `can_speculate()` in 0002 apply as they are: preemption,
resume and the RAM stash drop the pending draft and give the drafter the tokens
again. A draft model and MTP keep the behaviour of 0002. With the switch off,
`spec_ngram_only` is false and a configured n-gram drafter does too.


### Variables

`LLAMA_LOCALAI_NGRAM_AUTO` (`0`, `off`, `false` turn the whole patch off) is the
switch, set by the model option `localai_ngram_auto`. The values `yield` (the
direct draft only) and `gate` (the rule only) exist for A/B runs and are not
options. The server reads it once in `load_model` (`ngram_gate::init_mode`).

### Measurements

Measured: GB10, greedy, n=3, new default against no drafting. Dense Qwen3-8B,
1 stream: no-draft cells -0.9% to +0.7%, code +306%, edit +170%, quote +444%.
Streamed Flash-Next, 1 slot: no-draft cells +0.2% to +1.5%, code +65%, edit
+127%, quote +145%; 4 and 8 slots: no drafter, all cells within +2.4% of
no drafting. Resident MoE, one stream decoding at a time (Gemma 4 26B-A4B,
GB10, through the server, `parallel: 8`, median of three): code +192%, edit
+241%, quote +260%, other cells within +-1%. At 2, 4 and 8 streams the drafter
pauses and every cell is within +-2% of no drafting. Second request arriving
while the first drafts: the first slows to the plain 2-stream rate while both
decode, then drafting resumes (code, 208 to 401 tokens/s after the second
request ends); outputs match the solo runs, no errors. A model that ships its
own MTP head (Qwen3.5-35B-A3B) never takes this path; its numbers are the same
on the old and new code within run-to-run noise.

GB10, llama.cpp at the pin with the seriesGB10, llama.cpp at the pin with the series, greedy, three rounds with the arms
rotated, `none` = `LLAMA_LOCALAI_NGRAM_AUTO=0`, `old` = ngram-simple with
`--spec-auto` and the switch off (what an operator got by setting the type),
`new` = the default of this patch. Cells: short, story, doc6k (6000-token
prompt, two passes with new prompts), and three that repeat their input: quote,
edit, code. Decode tokens per second, median of the rounds, then the median of
the per-round ratios against `none`.

Flash-Next IQ3_XXS streamed (`fit_stream`, 31437 MiB budget), 1 stream:

| Cell | none | old | new | new vs none |
|---|---|---|---|---|
| short | 27.1 | 26.8 | 27.4 | +1.5% |
| story | 29.4 | 29.0 | 29.8 | +1.5% |
| doc6k | 25.2 | 24.5 | 25.5 | +1.0% |
| doc6k, pass 2 | 27.9 | 27.4 | 28.0 | +0.5% |
| code | 24.4 | 36.5 | 39.6 | +64.8% |
| edit | 29.1 | 67.5 | 66.0 | +126.8% |
| quote | 26.1 | 62.7 | 63.8 | +144.6% |

With the replay charge of item 3 (the final gate) the same cells gave doc6k
-1.1%, doc6k pass 2 +0.2% and code +24.4% (n=3): the charge costs part of the
code gain on this hybrid model, and the other cells did not change.

`old` lost 3.0% on doc6k (143 drafted tokens, 17% accepted) and 1.2% to 2.4%
on short prompts that drafted nothing (the hand-over). Flash-Next, 4 and 8
streams: the default drafter is not added (item 4 of the list above). The same code without that step measured, against `none`, story
-3.0% at 4 streams and code -8.2% at 8 streams (drafting made 64% to 80% of its
drafts accepted, but the verify batches left the expert-cache path). With the
step, `new` against `none` (n=3):

| Cell | 4 streams none | 4 streams new | 8 streams none | 8 streams new |
|---|---|---|---|---|
| story | 59.8 | 61.1 (+2.4%) | 87.1 | 85.6 (+1.8%) |
| doc6k | 53.2 | 53.2 (-0.0%) | 74.6 | 78.7 (+0.5%) |
| code | 53.9 | 54.1 (+0.3%) | 85.0 | 85.7 (+0.8%) |
| quote | 64.4 | 65.0 (+1.0%) | 96.7 | 97.6 (+0.1%) |


Dense Qwen3-8B Q4_K_M, 1 stream (`old` lost 2.7% to 3.7% in every cell where it
drafted nothing or little; `new` -0.9% to +0.7%):

| Cell | none | old | new | new vs none |
|---|---|---|---|---|
| short | 49.9 | 48.3 | 49.7 | -0.1% |
| story | 49.8 | 48.5 | 49.8 | +0.4% |
| doc6k | 42.1 | 40.7 | 42.0 | -0.4% |
| code | 46.6 | 185.7 | 189.1 | +306% |
| edit | 41.7 | 112.4 | 113.8 | +170% |
| quote | 41.8 | 237.2 | 227.5 | +444% |

Dense, 4 streams: no-draft cells -0.4% to -0.7% (`old` -1.7% to -2.3%), code
+155%, edit +140%, quote +264%. 8 streams: no-draft cells -0.9% to +0.2%
(`old` -1.8% to -3.3%), code +105%, edit +116%, quote +219%.

MTP (Qwen4 APEX Balanced, `--spec-type draft-mtp`), 1 and 8 streams: this
patch does nothing with MTP (the drafter is not an n-gram one, nothing is
added), so the two arms run the same code; they differed by -0.9% to +5.9%
except doc6k at 8 streams (-9.6%, with `none` itself spread over 164 to 176
t/s), which is the run-to-run spread of MTP at 8 streams.

Jetson Thor, dense Qwen3-8B, 1 and 4 streams (secondary): no-draft cells
-0.9% to +0.8%; 1 stream code +222%, edit +144%, quote +327%; 4 streams code
+71%, edit +74%, quote +135%.

Exactness: the output is the same in almost every cell. The differences against
`none` were checked at the first diverging position with the top-5 logprobs of
the `none` run (`nonelp`, one request per cell, which leaves the backend
sampler): Flash-Next, 1 stream: doc6k pass 1 token 220 (` Movement` against
` Logic`, gap 0.026) and code token 184 (` size` against ` item`, gap 0.127;
`old` and the `none` rerun differ at the same token). Dense, 1 stream: short
token 197 (gap 0.113) and, for `old`, token 109 (gap 0.009). Batch shape moves a
logit by about that much: with no drafted token at all, other arms differed
from `none` at gaps up to 0.39 in an earlier run. At 4 and 8 streams some
cells differ from `none` where nothing was drafted, in `old` and `new` alike,
so these come from the batch layout of a server that can draft, not from the
drafts; their gaps were not measured.

### Rules

- The patch must not change a request that sets a draft model, MTP,
  `spec_type:none` or `spec_mode:off`.
- LocalAI itself must not write `spec_type:none` into a model that did not ask
  for it, or the default drafter is gone without a word. Today only the editor
  writes it: the 16 and 32 stream profiles, and the drafting choice Off (the
  Automatic choice writes no type). A configured n-gram type gets no default
  drafter, but it does run in the decode thread, under the rule and with the paged serving
  behaviour above.
- A paged serving hook that tests `can_speculate()` must be checked for an
  n-gram drafter. Run `test-extra-backend-llama-cpp-paged` with the default on.
- Every hook is marked `// LocalAI: ngram_auto`. New logic goes in
  `ngram_gate.h` (copied into `tools/server/` by `prepare.sh`), which has no
  llama.cpp types and is unit tested.
- Keep the whole-mode test: the cost model alone lost 16% to 28% on a streamed
  MoE at 4 and 8 streams.
- A verdict test needs decode-only steps; steps with prompt tokens are not
  counted.

### Not measured

A discrete GPU, Strix, Apple. A resident MoE model with the drafter: item 4
turns it off, so it was measured only without item 4. Concurrency above 8 streams.
Temperature above 0 (the target samples every token; the draft only decides
which positions are verified together).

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
| H7 | `paged_attach`, called before `pos_next = slot.prompt.tokens.pos_next(n_past)` in the `SLOT_STATE_STARTED` branch | Prefix sharing: when another slot (busy or idle) holds a longer prefix of the new prompt, at least `paged_min_attach` (256) tokens, the slot drops its own cells and `seq_cp`s that prefix. Off for SWA, recurrent and hybrid memory, multimodal, draft models, MTP, aLoRA, shared-prefix children and `n_cache_reuse`. On for a slot whose drafters are all n-gram ones when 0093 is on (see its rules). |
| H8 | `spec_paused_now` in `pre_decode()` | Drafting pauses when more than `spec_max_streams` slots decode and resumes with hysteresis (`serving_policy::spec_paused`). n-gram drafting (no draft model) is resumable: the tables are rebuilt after a resume. |
| H9 | `pop_deferred_tasks` in `server-queue.cpp` (0003, 0004) | A freed slot moves every deferred task to the front of the main queue, in this order: highest priority, then the task that asks for the slot (#32219); with `paged_order`, by `serving_policy::goes_before` (class with aging, overtake cap, fewest uncached tokens, arrival). A task that cannot start is deferred again, so `defer()` stamps `t_queued_us` only once: a new stamp would reset the aging and the longest wait. `n_uncached_hint` is set before a task is deferred. |
| H10 | `paged_fill_order`, `fill_slot` | With `paged_order`, the prompt fill visits waiting and prefilling slots by the same key, parents before children; `paged_admit` uses the key instead of the task id. `prefill_cap` limits one request's prompt tokens per step while others read prompts. |
| H11 | `paged_trim_idle`; `cache_idle_slots()` after a launch | When the pool is short, the least recently used idle slot is saved to the RAM prompt cache once and trimmed from the tail, only as much as needed (at least `paged_min_trim`). With `paged_lazy_save`, the save-and-clear of idle slots after each launch is skipped. |
| H12 | `serving_policy::near_end_checkpoint` after `const auto n_tokens_start` in the prompt-fill loop | Upstream makes a context checkpoint at the start of every prompt step that ends within `n_ubatch` tokens of the prompt end (`near_prompt_end`). With whole-batch steps that is two checkpoints, at `min(n_batch, 4 + n_ubatch)` and 4 tokens before the end. When the prefill budget or `prefill_cap` splits the prompt into small steps it made one per step (12 for a 4096-token prompt in 175-token steps, each a copy of the recurrent state with the GPU idle). With paged serving or a budget on, `near_prompt_end` is kept only for the first step in that window that has no checkpoint of this request yet, and for the step 4 tokens before the end. The checkpoints of user-message starts, of the score boundary and the `checkpoint_min_step` spacing are unchanged. |
| NA1 | `ngram_gate::init_mode`, then `params_base.speculative.types = { COMMON_SPECULATIVE_TYPE_NGRAM_SIMPLE }` after `params_base = params;` in `load_model()` | The default drafter, before `server_output_limits`. |
| NA2 | `spec_ngram_only = ` after `common_speculative_init` | Every drafter reads the token history only. |
| NA3 | `spec_gate.begin_plan` before `// determine which slots are generating and drafting`; `spec_gate.cap(` after `spec_k[slot.id]` | The slots the rule plans for, and the draft length of each slot. |
| NA4 | `run_draft` around `common_speculative_draft` in `pre_decode()` | No hand-over for an n-gram drafter. |
| NA5 | `spec_gate.begin_step` after `spec_n_decode = batch.size()` | The streams, draft tokens and drafting slots of the step. |
| NA6 | `gate_tokens_before`, `spec_gate.observe_step`, `observe_iteration`, `take_verdicts` after the decode loop | Times the step and counts the tokens it made. |
| NA7 | `spec_gate_pending` in the accept loop, drained after the step | The verified drafts, applied once the step is timed. |
| NA8 | `spec_ngram_only && ngram_gate::current_mode().direct` before the `common_speculative_process` call | The drafter reads no prompt. |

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

## Pin bump to `a83f1919f` (December 2026)

The bump moved the pin from `a1798caa4` over 136 upstream commits (20 touch `ggml/src/ggml-cuda`, 9 `src/llama-*`, 8
`tools/server`, 10 `common/`). The series then went through 0361 (master moved while the bump was prepared). All 136
patches are kept, in the same order, except 0354, which was dropped (see below). 16 patches needed a hand port, 16 more
were regenerated because earlier context moved, and the rest apply unchanged at fuzz 0.

| Patch | Upstream change | Port |
|---|---|---|
| 0001 | `slot.set_batch_decision` is `set_batch_span` | context line and the hunk in the prompt loop |
| 0018 | BF16 activations (`--act-type bf16`) add `f32_act` to `build_lora_mm` | the reduced head rows are chosen before the matmul |
| 0022 | `graph_reserve` clears the arenas in another function | `gf_res_invalidate()` in the second reset |
| 0080 | `act_type` sits between the cache types and the MoE cache fields | one field in `common_params` |
| 0134 | `enable_graph_optimization` became `ggml_cuda_graph_opt_enabled()` | the call of `localai_pf_optimize` |
| 0144 | `type_act` in `llama_context_params`, `--act-type` option; `llama_kv_cache_dsa_iswa` takes the SWA cache types | the two SWA cache types go after `type_act` and the option; `glm-dsa.cpp` passes them |
| 0135 | the D2S6 q8_1 layout is gone from MMQ | the rms-mul-q8 kernel writes the plain layout only |
| 0348 | `load_tensors` has `bool has_host_exps` between the PLE prefetch block and the `ml.ctx_map` loop | the Engram prefetch block stays after the PLE block; the later hunk context follows |
| 0155 | `vecdotq.cuh` include in `mmq-few.cu` became `quantize-unpack.cuh` | the include hunk |
| 0322 | the SSM conv fusion also takes a cast (`ggml_cuda_is_cast`) | the qkv conv try-fuse stays on `CONCAT` only |
| 0328 | MMQ tiles are chosen by `ggml_cuda_mmq_get_load_tiles` | the PTQ1_0 loader is a case there; MMVQ through `mmvq_get_src1_q8_1` |
| 0333 | the same MMVQ restructure | the planar path calls the new helper |
| 0337 | the same | the planar-image lookup and its assert |
| 0353 | the SSM conv fusion also takes a cast, so 0322 keeps its own `CONCAT` block | the call of `try_fuse_hist` follows the one of 0322 in that block |
| 0359 | the vision-token branch of the batch loop in `speculative.cpp` has a `t.source` case | the skip of tokens that the tail cuts goes before that branch |
| 0361 | `common-context.cuh` has `GGML_USE_HGGC` in its `#if`; `add_mtmd_chunk` moved | the two blocks go before the `#if` and before `server_context_impl` |
| 0354 | dropped: the pin contains #35989 (`3c13a6e30`) | the added lines of the patch and of its test overlay are identical to the added lines of that commit, checked line by line; the patch and the overlay are removed |

The patches 0012, 0014, 0015, 0016, 0025, 0026, 0092, 0109, 0115, 0119, 0120, 0121, 0125, 0140, 0149 and 0150 are
regenerated for the new context. The `patches/tests` overlays 0109, 0140, 0240
and 0322 follow the new `test_ssm_conv_state` signature and a changed neighbour line. The ext test cases of `ffn.post` and
`hc.link` declare group `other`, where they are registered (upstream's `--check-groups` test now checks this).

The extension needed three changes. The hook of `localai.q8.few` moved into `mmvq_get_src1_q8_1`, which also serves the
grouped mat-vec, so the one image of an input now also serves a MUL_MAT_ID step of one token (it was limited to
`ids == nullptr`). `check-hooks.sh` follows two changed Qwen4 lines. Upstream's BF16 support sets a compute type from the stream type in `build_hc_mix` (`qwen4exp_compute_type`, which accepts F32 or BF16 only) and casts `block_out` and `inject` to the residual type in `build_hc_combine`. With the 16-bit rows of the extension (F16 streams) that asserted at model load, so the hook of `localai.hc.pre` now sits in front of the compute type and converts the streams to F32 there, and the hook of `localai.hc.post` sits in front of the casts. The `localai.moe.down` quantiser (`localai-ext-moe-down.cu`) loses its D2S6 case, as upstream removed that q8_1 layout, and its hook check line is dropped. Upstream's opt-in BF16 activations make every
extension helper return before it builds a node (`localai_ext_act_f32`): the extension ops read F32 streams.

Upstream overlap to decide on a later bump (only 0354 was dropped): ggml-org/llama.cpp#32458 (top-k candidates straight from
the logits, after the pin of this bump) overlaps 0021; `c75707e2f` (CUDA mul_mat kernels for skinny matrices at few
columns, #36014) overlaps the few-row MMQ patches 0015, 0155 and 0156.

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
| ggml-org/llama.cpp#32303 disk prompt cache (open) | `cache_disk_path` in `common/common.h` | Drop 0006; re-port 0007 onto the merged version (file names, how a file is matched, lora handling) | reload warm, zero-retention, other user |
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


## Rules for 0110 (Q8 experts in host memory)

The fit can count the entire per-layer embedding table against RAM even
when the loader maps it from the file and reads rows on demand. On Qwen4
35B Q8_0 this adds 20,752 MiB to the estimate. When this would trigger
disk streaming, 0110 checks whether the routed experts fit in host memory
with the GPU cache that 0061 reserved.

The automatic path requires all of the following.

- Linux with a readable cgroup v2 hierarchy, one discrete CUDA SM120 GPU
  with pinned host buffers, and a CPU backend that can map the table.
- A Qwen4 experimental backbone with 40 routed layers and one inactive
  NextN layer. Each active layer has 256 Q8_0 experts, selects eight and
  uses 2048 input and 512 intermediate channels. The first file must
  contain all the active gate, up and down expert tensors.
- Automatic placement, cache sizing, loading, lazy mapping and
  `fit_stream`. The fitted context must equal the requested context
  (1 to 32,768 tokens), with one to eight sequences, FP16 keys and
  values, and batch and microbatch sizes up to 2048.
- No draft model or MTP context, adapters, metadata overrides, embedding
  requests or multimodal projector. If LocalAI detects an embedded MTP
  head and enables drafting, the existing draft placement still applies.

The fit must have placed a contiguous suffix of expert layers on the CPU.
The first layer of that suffix can be partial. In that case the trial
moves only its routed experts to the CPU, so the GPU cache can serve
the entire layer. A trial load estimate must confirm the same mapped
byte count as the GGUF metadata. The host estimate then excludes that
mapping and reserves 3 GiB for the OS and mapped pages. It observes
`LLAMA_LOCALAI_RAM_MIB`, cgroup memory limits and available RAM.
The device estimate must leave the configured fit target plus 512 MiB.
If necessary the fit reduces the cache by 256 MiB and measures again,
up to three times. If any check fails, the original fit still applies.

Check `memory_fit.stream_reasons` for the mapped table size and the
final cache budget. The report shows `load_mode: none` for the resident
weights, `streaming: false`, and the selected `moe_cache_mib`. The
embedding table still uses its own lazy mapping. The host layer count
includes the inactive NextN layer. GPU cache statistics count only
active layers.

To force streaming, set `fit_stream:on`. To disable automatic cache
sizing and streaming, use `fit_stream:off` (the load can then fail for
lack of RAM). Explicit offload, cache and mapping settings, including
a zero cache size, bypass 0110 and retain the existing fit rules.

**Measurement.** With Qwen4-35B-A3B Q8_0 on an RTX 5090 (32 GiB VRAM,
24 GiB host RAM), the earlier automatic fit streamed expert weights
from disk. Both runs used llama.cpp `d6affb538`, a 32,768-token context,
automatic memory placement and drafting off. Each request used a
512-token prompt and generated 128 tokens greedily. The table shows
medians of three warm bursts per launch. Throughput includes prefill
and decode across all requests. TTFT is time to first token per request.

| Streams | Cache (MiB) | Aggregate tokens/s, before → after | TTFT (ms), before → after |
|---|---:|---:|---:|
| 1 | 4096 | 20.5 → 79.3 | 3974 → 804 |
| 8 | 3840 | 90.8 → 253.1 | 5315 → 1679 |

A trial that only subtracted the mapped bytes left a partial expert
layer on the CPU. At eight streams, median decode fell from 19.9 to
13.8 tokens/s per stream. The complete-layer policy reached 53.8 and
kept over 1 GiB of VRAM free in these runs. These results depend on RAM
pressure, disk throughput and the experts each prompt selects.

## Rules for 0111 (automatic MTP and expert placement)

When LocalAI reads an embedded MTP head from the GGUF metadata during a
load, it marks that choice in the request to the backend. A saved
`spec_type:draft-mtp` is an explicit choice, even if an earlier importer
wrote it. Existing configurations and older clients without the marker
keep their draft settings. To require the embedded head, set
`spec_type:draft-mtp`. To disable drafting, use `spec_type:none`.

Only a head detected at load time can trigger a trial without drafting.
The gRPC backend first checks the model geometry and device. It then
fits a copy of the parameters with the output limits for plain decoding.
The trial cannot select a streaming tier or change disk read-ahead.
If 0110 confirms that all the routed expert weights fit with the cache,
the backend uses that placement and skips both MTP and automatic n-gram
drafting. See `memory_fit.stream_reasons` and the drafting report. The
original MTP request remains in effect if the trial fails.

This policy can change generated text. In particular, speculative
verification and plain decoding use different batch shapes. Check the
model on your workload before relying on reproducible answers.

On the same RTX 5090 and Q8_0 model as 0110, a 32,768-token context
with no placement or draft options used the resident cache. The prior
backend selected the embedded MTP head. Using the same LocalAI frontend,
512 input tokens and 128 generated tokens per request, median warm
throughput changed from 42.2 to 80.5 tokens/s with one stream and
from 44.4 to 246.7 tokens/s in aggregate with eight streams.
Each figure is the median of three bursts after a separate cold burst.
The first response took longer. With one stream, time to first token
including model load rose from 30.8–30.9 s to 36.6–37.7 s across two
launches per backend. The test did not flush the OS file cache.

A separate check replayed three 128-token continuations with the
same prompts and a 508 + 4 token prefill split. With the same routed
layers, the in-graph cache and uncached CUDA agreed on all 384 top
tokens. Some logits differed after the four-token tail. Assigning the
first 13 routed layers to the CPU instead of the last 13 changed one
top token in the uncached comparison. Treat a different placement as
a change that can affect generated text.

## Rules for 0112 (short greedy requests with automatic MTP)

When streams accept different numbers of proposals, they finish at
different times. The last few tokens can require many small verification
batches. Patch 0112 pauses automatic MTP when eight short requests start
together. It uses the existing idle and wake transitions in `draft_policy`.

The pause requires all of the following.

- The backend sees one discrete CUDA SM120 device with 170 streaming
  multiprocessors. Unified memory is off.
- The model uses the Qwen4 experimental architecture, 40 routed layers,
  one embedded MTP layer, 256 experts and eight experts per token.
  The GPU holds all routed down projections. Layers 0–4 and 36–39 use
  Q6_K. Layers 5–35 use Q5_K.
- LocalAI detects the embedded head at load time (0111). Eight slots
  run ordinary greedy completions. No request needs probabilities,
  embeddings or a grammar. No speculative proposal or replay is pending.
- Each prompt has at most 1,024 tokens. All eight requests have the same
  generation limit, at most 256 tokens. Each request has generated at
  most eight tokens when the pause starts.

When the first request finishes, the pause continues only for the same
tasks with at most eight tokens left. A new task cannot inherit a pause.
During the pause, 0108 can return token IDs for four to eight independent
decode rows. The target still saves the hidden states for MTP.

Set `spec_type:draft-mtp` to retain the previous drafting policy. Any
explicit setting of `localai_fast_sample` or `LLAMA_LOCALAI_FAST_SAMPLE`
also prevents this pause. The server logs `pausing automatic MTP for eight
short requests` when it starts a pause.

Changing the verification batch shape can change greedy output. For
reproducibility, check generated text as well as throughput on your workload.

### RTX 5090 check for 0112

The LocalAI HTTP test used Qwen4 35B APEX-I-Balanced-v2 with a
32,768-token context, FP16 KV cache and 2,048-token batches.
The GPU held the model layers. The CPU held the per-layer embedding
table. Each request used 512 prompt tokens, 128 generated tokens,
temperature zero and seed 1. The default configuration let LocalAI
detect MTP. The control with drafting off used `spec_type:none`.

The table gives aggregate output tokens per second, including prompt
processing. Each value is the median of three warm bursts after a
separate cold burst. The two values in each cell come from fresh
server launches. The control with drafting off used one launch.

| Streams | Automatic MTP before 0112 | Automatic MTP with 0112 | Drafting off |
|---|---:|---:|---:|
| 1 | 264.8, 264.1 | 258.4, 258.1 | 207.1 |
| 4 | 449.0, 434.3 | 452.4, 449.1 | 457.3 |
| 8 | 487.3, 515.2 | 579.1, 573.6 | 611.5 |
| 8, distinct prompt bodies | 475.3, 464.0 | 566.3, 559.6 | 598.3 |

The pause stayed off at one and four streams. The one-stream runs
with the patch were slightly slower. A third launch of the original
backend after these tests reached 261.5 tokens/s. Its median time to
first token was 103 ms, as in both launches with the patch.

At eight streams the standard prompts share most of their text.
The other eight-stream test used different text in each slot.

A separate replay forced the same prefixes as the batch shrank from
eight streams to one. All 800 token choices and hidden-state rows
matched ordinary decoding. Patch 0108 handled 752 rows. The remaining
48 rows used the ordinary path. Repeated concurrent HTTP requests
could produce different text even before 0112.

## Rules for 0113 (HIP convolution during prefill)

[llama.cpp PR 34386](https://github.com/ggml-org/llama.cpp/pull/34386)
splits a long convolution into 64-token tiles. On gfx1151, the kernel from
0109 can use that tile size with 6,144 channels. This keeps the original
decode, replay and rollback paths intact.

- Require one or two sequences with 128 to 2,048 tokens each. Each token
  must occupy 6,144 contiguous floats. Keep the alignment, overlap and
  state checks from 0109. The original CUDA shape limits still apply to CUDA.
- Check the exact device code in `localai-ssm-conv-policy.cuh`. Other RDNA3.5
  GPUs must report `not_used`. On gfx1151 the report shows whether the
  device can use the kernel. Each graph must also pass the shape checks.
- Apply the test diff shown in 0109. Run `test-backend-ops test -b ROCm0
  -o SSM_CONV_STATE` with the switch off and on. Compare outputs and updated
  state for full and partial tiles. Test fallback with an extra reader,
  padded stride, three sequences and inputs outside the token limits.
- On a pin update, check whether upstream already tiles the state kernel.
  Compare against upstream before keeping this specialization.

### Prefill measurements for 0113

Radeon 8060S (gfx1151), ROCm 7.2.4, Qwen3.5 0.8B Artemis Q4_K_M,
flash attention on, `-ngl 99`. Each pair used the same
release binary with `LLAMA_LOCALAI_SSM_CONV_PREFILL=0` and with the
variable unset. The first arm alternated across six pairs. The table
shows median tokens per second from `llama-bench` and the median of
the six paired changes. Each arm ran two repetitions per pair.

| Microbatch | Workload | Off | Default | Paired change |
|---:|---|---:|---:|---:|
| 512 | 128 prompt tokens | 6,402 | 6,780 | +6.65% |
| 512 | 512 prompt tokens | 9,713 | 10,462 | +7.27% |
| 512 | 2,048 prompt tokens | 9,768 | 10,524 | +7.68% |
| 512 | 32 generated tokens | 243.64 | 243.32 | -0.18% |
| 2,048 | 128 prompt tokens | 6,786 | 7,199 | +6.13% |
| 2,048 | 512 prompt tokens | 9,878 | 10,915 | +9.23% |
| 2,048 | 2,048 prompt tokens | 7,252 | 8,713 | +20.65% |
| 2,048 | 32 generated tokens | 241.54 | 232.40 | -0.38% |

The default processed prompts faster in all 36 pairs. Decode rates
varied between runs. Both settings passed all 108 convolution tests.
A separate HIP trace for a 128-token prompt showed 18 calls to
`localai_ssm_conv::prefill` by default and none with the switch off.

For the HTTP check, each arm started a fresh `llama-server` with one slot,
4,096 context tokens and no speculation or prompt cache. After a warmup,
all 60 paired responses matched exactly, including 4,224 greedy tokens
and 1,152 tokens at temperature 0.7 with seed 42. For a 2,048-token
prompt and 96 greedy output tokens, the paired median gain in output
tokens per second over the entire request was 2.07% at microbatch 512
and 7.72% at microbatch 2,048. The 128-token prompt showed no consistent
HTTP gain. Median decode changes ranged from -0.67% to +0.45%. One run
at microbatch 512 slowed by 36% during decode with a 512-token prompt.
The other five pairs did not reproduce that loss.

## Rules for 0114 (direct activation packing on GB10 and selected discrete SM120 GPUs)

The NVFP4 gate and up projections already share a CUDA kernel. On a
matching graph, this kernel now packs its SwiGLU result in Q8_1 format
for the Q5_K down projection. The down projection reuses the same expert
order. Weights, the gate and up matrix products, and the down matrix
product retain their original formats and reductions.

- Require one visible physical and logical CUDA device with native FP4
  support. Use integrated SM121 (GB10) or discrete SM120 with 170 or
  188 streaming multiprocessors (RTX 5090 or RTX PRO 6000 Blackwell
  Server Edition). For SM120, leave
  `GGML_CUDA_ENABLE_UNIFIED_MEMORY` unset. Setting it to any value
  excludes this path. The patch report indicates device eligibility.
  Actual dispatch also requires all the checks below.
- Require eight of 256 experts, a width of 2,048 and an expert width of
  512. The microbatch must contain exactly 2,044 or 2,048 tokens. The
  smaller size occurs when the server holds back a four-token tail.
- Match the same input and expert IDs on both projections. Only the down
  projection may consume the SwiGLU output. Require F32 activations,
  compatible contiguous weights, native FP4 activation quantization on
  gate and up, and a 64-column tile on both operations.
- Keep the graph's F32 SwiGLU buffer for packed data. Check capacity,
  alignment, overlapping inputs and shared memory before dispatch.
  Do not zero skipped experts until the input has been consumed. The
  down output may reuse that input. Set every skipped output row to zero.
- Set `LLAMA_LOCALAI_DIRECT_PACK=0` or `localai_direct_pack:false` to
  restore separate packing and routing. Enabling the switch does not
  override the device, graph or memory checks. Forcing 0106 keeps its
  original dispatch.
- On a pin update, check the Q8_1 DS4 layout, tile geometry, skipped
  IDs, scale handling and graph lifetimes. Apply the test diff below
  after the main series. Build the test for the target device. Compare
  the default with the disabled path. Confirm activation in a CUDA
  trace. A passing test on a device with no dispatch tests fallback only.

```sh
patch -d llama.cpp -p1 --fuzz=0 < patches/tests/0114-direct-pack-tests.diff
cmake --build llama.cpp/build --target test-backend-ops
llama.cpp/build/bin/test-backend-ops test -b CUDA0 -o LOCALAI_DIRECT_PACK
LLAMA_LOCALAI_DIRECT_PACK=0 llama.cpp/build/bin/test-backend-ops test -b CUDA0 -o LOCALAI_DIRECT_PACK
```

### GB10 measurements for 0114

We compared the default with `LLAMA_LOCALAI_DIRECT_PACK=0` in the same
llama-server binary on GB10, with CUDA 13.0 and llama.cpp `d6affb538`.
We used [WhiskyAKM's Qwen4 35B A3B GGUF](https://huggingface.co/WhiskyAKM/Qwen4-35B-A3B-NVFP4-GGUF/blob/7bf7807b760670652d8f68e5255837e0e063e46a/qwen4-35b-a3b-iq4_nl-nvfp4.gguf)
with NVFP4 gate and up weights and Q5_K down weights. The server used
a 32,768-token context, F16 KV, flash attention, batch and microbatch
2,048, and CPU placement for the per-layer token embedding. Fit and
repacking were off.

For each length we ran four pairs of server launches, reversing the
order between pairs. Each launch served a warmup and three measured
greedy requests with 128 output tokens and no prompt reuse. Rates and
times are medians. Changes are medians of the 12 paired ratios.

| Prompt tokens | Prefill tokens/s off → default | Prefill change | First token ms off → default | Decode change | End-to-end output rate change |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 4,096 | 2,728 → 2,776 | +1.82% | 1,568 → 1,539 | −0.58% | +0.38% |
| 16,384 | 2,784 → 2,840 | +1.94% | 6,103 → 5,979 | −0.14% | +1.38% |

All 24 requests improved prefill. All 32 single-stream responses matched
including warmups. In separate checks at these lengths all 256 greedy
and 256 sampled token IDs matched (temperature 0.65, seed 1). The eight
operator cases matched the original graph exactly for both lengths of
microbatch, including mixed or entirely masked experts and zero inputs.
A separate CUDA trace at 16,384 tokens recorded 312 direct launches.
The number of routing launches fell from 624 to 312.

With 512 output tokens after a 4,096-token prompt, all four measured
pairs improved prefill (+2.09%). Decode fell by 0.34% and the output
rate over the entire request changed by +0.06%. This optimization
targets time to first token. It does not accelerate token generation.

For 512-token inputs and 128 output tokens, six paired bursts across
two pairs of launches gave a 1.79% drop in aggregate throughput at
four streams and a 0.94% gain at eight. At four streams, first-token
latency rose by 2.09% and the direction of the throughput change
reversed between launch pairs. Separate traces of these short workloads
showed no direct packing. With the same prompts assigned to the same slots on
fresh servers, all 1,536 greedy and 1,536 sampled token IDs matched.
Independent bursts could return different text, even with 0114 off.

### RTX 5090 measurements for 0114

We compared the previous selector with the new default on an RTX 5090
using CUDA 13.2 and llama.cpp `467be7e230`. We used the same GGUF,
32K context, batch sizes and sampling settings as in the GB10 test.
We set load mode to `none` and lazy mode to `off`. We excluded server
launches with disk reads during timed requests or process swap.

All 24 single-stream prefill measurements improved across four launch
pairs. All 32 response hashes matched, including warmups. Each change
below is the median of 12 paired ratios with 128 output tokens.

| Prompt tokens | Prefill change | First token latency change | Decode change | End-to-end output rate change |
| ---: | ---: | ---: | ---: | ---: |
| 4,096 | +1.79% | −2.04% | +0.36% | +0.92% |
| 16,384 | +1.68% | −1.60% | +0.43% | +1.19% |

A separate run on llama.cpp `d6affb538` improved prefill by 1.65%
at 4,096 tokens and 1.32% at 16,384. Decode changed by −0.24% and
+0.12%, respectively.

On the newer pin, a 16,384-token CUDA trace showed 312 direct launches.
Routing launches fell from 624 to 312. There were no direct launches
during decode. All eight operator cases passed in both switch modes.
With 512 output tokens after a 4,096-token prompt, the median paired
prefill change was +2.04%, decode −0.16% and end-to-end rate +0.51%
across four measured pairs.

For 512-token inputs and 128 output tokens, six paired bursts gave
+0.17% aggregate throughput at four streams and −1.01% at eight.
With fixed request order and matching slots across one, four and
eight streams, all 3,584 greedy and 3,584 sampled token IDs matched.
Independent bursts could return different text.

Separate CUDA traces showed no direct packing for these short bursts
at either concurrency. With the four-token checkpoint tail, the largest
steady microbatch had 2,032 tokens at four streams and 1,968 at eight.
Both sizes fall below the 2,044-token minimum. We repeated the
eight-stream test with one binary, comparing the default with
`LLAMA_LOCALAI_DIRECT_PACK=0`. We randomized the order across six
launch pairs, with each mode first three times. After seven warmups
per launch, the 36 paired bursts showed median changes of +0.06% in
aggregate throughput, +0.01% in decode and −0.15% in first-token
latency. The earlier drop did not repeat.

### RTX 5090 Q5_K down projection

On discrete SM120 with 170 streaming multiprocessors only, one thread
block handles both Q5_K blocks in a row of 512 weights. The kernel
reuses the 64-column routing map. It uses 32-column arithmetic for tiles
with at most 32 active columns. Both variants require 128 rows, 256
threads and enough shared memory. Other configurations use the existing
down projection. The same 0114 switch disables both optimizations.

We compared this kernel with direct packing in LocalAI `eddf425eef` on
the same RTX 5090 and mixed GGUF as above. Four launch pairs ran three
measured requests per length after warmup. We replaced one pair because
the control read from disk on both attempts. At 4K and 16K, median paired
prefill improved by 0.75% and 1.39%. First-token latency fell by 0.51%
and 1.44%. Decode changed by +0.09% and +0.27%. All 32 single-stream
response hashes matched including warmups. Separate traces showed that
the 312 down projection launches at 16K took 91.1 ms before and 77.0 ms
after the change.

With 512-token inputs, aggregate throughput changed by +1.12% at four
streams and +1.32% at eight over six paired bursts each. These short
controls do not establish a kernel benefit. Across one, four and eight
streams, all 3,584 ordered greedy and 3,584 ordered sampled token IDs
matched. Independent concurrent requests could produce different text.

### RTX PRO 6000 Blackwell Server Edition measurements for 0114

We tested a discrete SM120 GPU with 188 streaming multiprocessors using
CUDA 13.2, llama.cpp `467be7e230` and the RTX 5090 settings above.
We compared the selector from LocalAI `eddf425eef` with a build that
also accepts 188 SMs. Both used the same Q5_K down kernel.

Four launch pairs gave 12 paired measurements per prompt length.
Prefill improved in 7 of 12 pairs at 4,096 tokens and all 12 at
16,384 tokens. The table gives median paired changes for 128 output
tokens. All 32 single-stream response hashes matched, including warmups.

| Prompt tokens | Prefill change | First token latency change | Decode change | End-to-end output rate change |
| ---: | ---: | ---: | ---: | ---: |
| 4,096 | +0.85% | −1.02% | +0.09% | +0.60% |
| 16,384 | +1.94% | −1.02% | −0.12% | +0.56% |

With 512 output tokens after a 4,096-token prompt, four measured
pairs gave +1.26% prefill, −0.17% decode and −0.10% end-to-end rate.
All six response hashes matched, including warmups.

All eight operator cases passed in both switch modes. Separate CUDA
profiles confirmed 78 direct launches per 4,096-token prompt and 312
per 16,384-token prompt. Neither build launched the direct kernel in
the four- or eight-stream profiles with 512-token inputs. Across six
paired bursts per stream count, aggregate output changed by −0.22%
at four streams and +0.16% at eight. First-token latency changed by
+1.87% and −0.45%, respectively.

With matching slots and fixed input order across one, four and eight
streams, all 3,584 greedy and 3,584 sampled token IDs matched. With
independent requests, 13 of 32 texts matched at four streams and 10
of 64 at eight, including the standard warmup.

The guest reported PID 1 once per CUDA process. We verified this with
one and two test processes. The monitor required an idle GPU before
each launch and checked that a single GPU process row corresponded
to an open GPU device in the workload's process tree. Timed requests
recorded no server disk reads or swap.

## Rules for 0115 (Sophon Realtime v2)

This patch adapts the [Sophon runtime changes](https://huggingface.co/adventists-ai/Sophon-Realtime-v2-29B-GGUF/blob/1e638bc95868c1a267dda6e6da1fc9edfb650420/patches/llama.cpp-sophon.patch)
for preconverted GGUF files. Keep the Apache 2.0 license in
`patches/0115-LICENSE` with the patch. The backend uses the existing
`prepare.sh` patch loop. The patched mtmd header defines
`MTMD_LOCALAI_SOPHON` so unpatched forks can omit the extension.

- DuplexJev uses a Qwen3-ASR encoder with a stacked projector. Require both
  RMSNorm tensors on that path. Ordinary Qwen3-ASR still requires both biases.
- Only DuplexJev completion tasks add checkpoints around audio and before
  the reasoning tail. Preserve the score boundary and paged prefill limits.
- Sophon-TTS-Flash r15 identifies itself as `Talker`. Check for the
  `chelsie` and `brand_en` codec tokens before enabling named voices.
  Each request owns its voice. Stream the first eight frames, then ten
  at a time. Flush any remainder when generation ends. Other Qwen3-TTS
  requests keep the full decoder window.

After `prepare.sh`, run this check from the backend directory.

```sh
c++ -std=c++17 -Illama.cpp/include -Illama.cpp/ggml/include \
    -Illama.cpp/tools/mtmd tests/sophon.cpp -o llama.cpp/sophon-test
llama.cpp/sophon-test
```

## Rules for 0116 and 0117 (the rest of the hyper-connection chain)

0097 left three passes over the residual streams of a qwen4exp prompt. Per
ubatch of 2048 tokens a stream is 67 MB, and each pass runs at about 240 GB/s
on GB10, close to what the memory gives, so only fewer bytes help.

- Before: `DSV4_HC_POST` writes the new stream; the 0097 kernel reads it for
  the row scale and writes q8_1; the gate matmul writes the gate G (4 streams
  of `n_embd` floats per token); `DSV4_HC_PRE` reads G, the stream and `w`.
- 0116 runs the `DSV4_HC_POST` arithmetic (`p = scale_out * sigmoid(scale_in *
  raw)`, `x = bv * p; x += rv`) in the quantise kernel of 0097, so the stream is
  not read again. The kernel writes the stream, the row scales and the q8_1
  blocks into buffers of the CUDA context. The `RMS_NORM` and `MUL` nodes after
  the post are skipped as in 0097.
- 0117 quantises the input of the gate matmul, skips the matmul, and the
  `DSV4_HC_PRE` kernel computes G with dp4a. A block of 256 threads takes 32
  values of the row and 32 tokens of the four streams. Each output is the sum
  over the 8 blocks of 32, in ascending order, of `float(int dot) * dA * dB`,
  as in the MMQ kernel; integer dot products are exact, so G has the same bits.
  It needs a Q8_0 weight of 256 columns, four streams, a gate that nothing else
  reads, a matmul that would take the MMQ path, and no weight scale. Otherwise
  the matmul runs.

Both follow the policy of 0097: on for GB10 and Thor unless
`LLAMA_LOCALAI_HC_NORM=0` or `localai_hc_norm:false`. `LLAMA_LOCALAI_HC_POST=0`
and `LLAMA_LOCALAI_HC_GATE=0` turn each one off for A/B tests. They have no
model option (the test of `patches.go` lists them as not switches). Decode is
not changed. The kernels repeat the arithmetic of `quantize_mmq_q8_1`, of the
MMQ Q8_0 dot product and of `dsv4_hc_pre`; when a pin bump changes one of
them, change the copy too, or `HC_POST_NORM_EXACT` and `HC_NORM_MIX_EXACT`
fail.

### Profile before the change (GB10, 16K prompt, 6.0 s)

Kernel time per prompt from `nsys`, `llama-bench -ub 2048`, master with 0097,
0109 and 0114. Kernel sum 5.95 s, wall 6.04 s.

| Group | ms | Share |
|---|---|---|
| Q5_K and Q6_K matmuls (experts and dense) | 2418 | 40.7% |
| Q8_0 matmuls (mix down and up, shared expert) | 475 | 8.0% |
| `DSV4_HC_PRE` | 398 | 6.7% |
| `DSV4_HC_POST` | 395 | 6.6% |
| attention | 385 | 6.5% |
| elementwise | 360 | 6.1% |
| q8_1 quantisation | 305 | 5.1% |
| GDN recurrence | 267 | 4.5% |
| MoE reduction and routing | 237 | 4.0% |
| norm and quantise of 0097 | 232 | 3.9% |
| `RMS_NORM` | 171 | 2.9% |
| SSM convolution | 144 | 2.4% |
| other matmul, copies | 160 | 2.6% |

The 4K prompt has the same shares (hc chain 6.9% + 6.9% + 4.0%). Host gaps
are 1.5% (16K) and 1.7% (4K). The hc passes and the mix matmuls are 25% of the
prompt.

### Measurements on GB10 (0116 and 0117 on, against both off)

`llama-bench -ub 2048`, 3 repeats per round, 3 rounds, arms alternated, tokens
per second, median of the 3 rounds (range of the round medians):

| Test | Off | On | Change |
|---|---|---|---|
| pp1024 | 2681 | 2684 | +0.1% (see below) |
| pp4096 | 2765 | 3016 | +9.1% |
| pp16384 | 2695 | 2924 | +8.5% |
| tg128 | 66.27 | 66.39 | +0.2%, noise |
| 8 streams of 4.6K tokens, `-np 8` | 2339 | 2479 | +6.0% |
| 1 stream of 3.9K tokens | 2344 | 2508 | +7.0% |

The numbers are from the final code (run after the review fixes). Neither patch
fuses while a CUDA graph is being captured, and `llama-bench` repeats pp1024
with the same graph, so pp1024 runs unfused there. An earlier run of the code
that still fused during capture gave +4.5% at pp1024 (2697 to 2820), +7.7% at
pp4096 and +8.2% at pp16384. A server rarely repeats a prompt graph.

### Measurements on Thor (0116 and 0117 on, against both off)

Same method and the same build as the GB10 table (graph capture rule
included), 3 rounds of 3 repeats, arms alternated, median of the 3 rounds:

| Test | Off | On | Change |
|---|---|---|---|
| pp1024 | 1351 | 1357 | +0.4% (unfused under graph capture) |
| pp4096 | 1538 | 1612 | +4.8% |
| pp16384 | 1492 | 1557 | +4.3% |
| tg128 | 58.00 | 58.07 | +0.1%, noise |
| 8 streams of 4.6K tokens, `-np 8` | 1361 | 1412 | +3.7% |
| 1 stream of 3.9K tokens | 1419 | 1478 | +4.2% |

The gain at 4K and 16K stays above 2% on Thor with the capture rule, so the
default stays on for Thor. Server text, token counts and top 3 log
probabilities of the 5 prompts below are equal on Thor, and the logit files of
`llama-perplexity` (two runs off, one on) are byte-identical on Thor too.

0116 alone (first A/B, same method): +1.9% at 18K tokens in the server, +2.6% at
pp4096 and +2.2% to +2.5% at pp16384, nothing at pp1024 (within noise). 0117
brings the rest.

### Exactness

- `HC_POST_NORM_EXACT` (32, 257, 2048 tokens), `HC_NORM_MIX_EXACT` (32, 257,
  2048), `HC_POST_NORM`, `HC_NORM_MIX` and `DSV4_HC_POST` pass with each switch
  on and off, on GB10 and Thor. The `EXACT` cases build a fused and an unfused
  copy in one graph and fail on any value that differs.
- Server, greedy, 5 prompts of 982, 2632, 4635, 10613 and 18457 tokens: text,
  token counts and the top 3 log probabilities are equal with the switches on
  and off.
- `llama-perplexity --kl-divergence`, 4 chunks of 2048 tokens: the logit files
  of two runs with the switches off and one with them on are byte-identical.

The cases are in `patches/tests/0116-cuda-hc-post-norm-fusion-tests.diff`.

```sh
patch -d llama.cpp -p1 --fuzz=0 < patches/tests/0097-cuda-hc-norm-fusion-tests.diff
patch -d llama.cpp -p1 --fuzz=0 < patches/tests/0116-cuda-hc-post-norm-fusion-tests.diff
cd llama.cpp && cmake -B build -DGGML_CUDA=ON && cmake --build build --target test-backend-ops
LLAMA_LOCALAI_HC_NORM=1 LLAMA_LOCALAI_HC_POST=1 LLAMA_LOCALAI_HC_GATE=1 build/bin/test-backend-ops test -o HC_POST_NORM_EXACT
```

`LLAMA_LOCALAI_HC_NORM=1` is needed on a card other than GB10 and Thor: without it the
tests run the unfused path and pass for the wrong reason. Run each case once with the
three variables at `1` and once at `0`.

### Left over

After this, `DSV4_HC_PRE` reads the stream once, and the post kernel reads and
writes it once. The Q8_0 down-inject matmul (106 ms) still reads the
normalised input as q8_1. The gate kernel is not tuned past a first tile
(32 values by 32 tokens); a larger tile is untried.

### Safety rules

- Neither patch fuses while a CUDA graph is being captured: both persistent
  buffers (`hc_post_*`, `hc_gate_q8`) are only grown outside capture, so a
  captured graph never holds a pointer that a later prompt frees.
- A weight with `extra` set (a tensor that a backend splits across devices) is not
  fused. This pin has no CUDA row-split buffer; the shape checks also reject
  tensors that tensor parallelism splits.
- The fused norm runs only for a float4 count per row (`n_embd / 4`) of 128,
  256, 512 or 1024, or a multiple of 512 above 1024. Other widths (for example
  `n_embd` 640, 1152 or 1536) gave different bits from the unfused nodes in the
  op tests, with 0097 alone, so they run unfused. Qwen4 (2048) is not affected.
- The op tests also run `n_embd` 512, 1024, 4096, 6144, 8192 and 10240 (fused)
  and 640, 1152 and 1184 (refused, same bits), and 1, 33 and 1000 tokens.

## Rules for 0118 (skip the read-ahead hints of a table that is in memory)

`llama_prefetch_rows` hints the system about the rows of a large table that
the CPU will read next (the per-layer token embeddings, 11.5 GB for
Qwen4-35B-A3B, kept in the page cache). Each row is one
`madvise(MADV_WILLNEED)` call. Qwen4 reads 64 rows for every token, so the
calls cost about 0.2 ms per token, and they run before the first GPU kernel
of the step can start.

- `llama_table_resident` measures the residency with `mincore()` over the
  whole table on the first call and again every 8192 calls. A call is one
  ubatch, so one token when decoding (about 40 s at 200 tokens per second),
  not one row. At 99.9% or more pages in memory the hints are skipped. One
  check costs about 14 ms per GiB of table (about 160 ms for the 11.5 GB of
  Qwen4-35B-A3B), paid on the first token and then every 8192 ubatches, on
  the server thread. A table that is less resident (a
  cold start, a page cache that was dropped, a model larger than the memory)
  keeps its hints, so the first tokens after a restart behave as before.
- The gate is the measured residency, not the card or the model. It applies
  to every caller of `llama_prefetch_rows`.
- If the system evicts pages between two checks, the next reads of those
  rows fault one page at a time until the next check (at most 8192 calls).
- The output is unchanged: the patch only drops a hint.
- Linux only (`__linux__`). macOS and Windows keep the hints.
- The state is one entry per table, keyed by address and size. A freed model leaves its entry behind, so the map is cleared above 16 entries.
- `LLAMA_LOCALAI_SKIP_PREFETCH=0` always issues the hints.

### Measured on an RTX PRO 6000

Only Qwen4-35B-A3B was measured: on an RTX PRO 6000 (gain) and on GB10 and
Thor (no change, see below). Gemma 4, DeepSeek 4.1 and Hy V4 use the same
function and were not run, and neither were the RTX 5090, AMD or Apple. The saved time is host time (64 system calls per
token), so the gain should be general. It should be larger in relative terms
on a slow host CPU (the Jetson cores) and on a fast decode step, and smaller
on a slow step.

RTX PRO 6000 Blackwell Server Edition (188 SMs, sm_120), Qwen4-35B-A3B APEX
I-Balanced v2, `llama-server` with `-np 8 -fa on --kv-unified`, no drafting,
greedy (`temperature 0`, `top_k 1`), 3 prompts of 128 tokens per cell, 4
repeats with the arm order rotated, medians of the repeat means (tokens per
second). Per stream is the mean of the decode speeds of the streams.

| Streams | Without 0118 | With 0118 | Change (per stream) | Change (aggregate) |
|---|---|---|---|---|
| 1 | 194.2 | 204.0 | +5.0% | +4.9% |
| 4 | 120.8 | 132.6 | +9.8% | +8.1% |
| 8 | 94.0 | 103.5 | +10.1% | +8.0% |

The four repeats of each cell do not overlap between the arms. At one
stream all outputs (4 repeats, 3 prompts, 4 arms) are token for token the
same as without the patch. At 4 and 8 streams the request order changes
between runs, so outputs are compared only at one stream, as in the checks
for 0108.

A later check of the switch on the final series (0001 to 0118 applied in order
at the pin, 0 failures; `LLAMA_LOCALAI_SKIP_PREFETCH` on against `0`, same
binary, 3 alternated repeats on a shared box): per stream +7.4% at 1 stream,
+11.5% at 4 and +6.0% at 8 (medians), the one-stream outputs token for token
the same. One repeat showed only +1.5% at 1 stream (another job was on the
host), so read the first table for the size of the gain.

### GB10 and Thor: the skip never runs

Same model and harness, `llama-server` built from the series 0001 to 0118
with one extra log line in the check (sm_121 on GB10, sm_110 on Thor), 3
alternated repeats of the switch on against `LLAMA_LOCALAI_SKIP_PREFETCH=0`,
per-stream decode (tokens per second, medians):

| Card | 1 stream (on / off) | 4 streams | 8 streams |
|---|---|---|---|
| GB10 | 63.2 / 63.5 (-0.4%) | 37.1 / 37.7 (-1.7%) | 28.5 / 28.4 (+0.5%) |
| Thor | 57.7 / 57.5 (+0.2%) | 30.2 / 30.0 (+0.6%) | 20.3 / 20.3 (+0.3%) |

The one-stream outputs are token for token the same. The residency check
never ran on either card: the six server logs of each card hold no line from
the check (neither a residency figure nor a failed `mincore`), so
`llama_prefetch_rows` was never reached or returned before the check (probably
the table is not in a host buffer there; the cause was not looked up). The patch is a no-op on GB10 and
Thor, and the differences above are run-to-run noise between two identical code
paths (the -1.7% at 4 streams on GB10 included). Nothing is slower. Its default
stays on, and acts only where `mincore()` reports the table resident. It was
not measured whether the cost of one check (about 14 ms per GiB) matters on a
unified-memory card, because it is never paid there. The 5090, AMD and Apple
were not measured.

Where the time goes (CUPTI trace of one stream, 100 steady decode steps,
2,046 kernels per step): about 1.0 ms of each 5.8 ms step is a host gap
between the last kernel of one token and the first of the next. About 0.2 ms
of it is the hints of this patch (the gain of 5% at one stream, about 0.25 ms of 5.2 ms, is a little more than that, from an earlier GPU start) and about 0.4 ms is sampling.

## Measured and not carried (RTX PRO 6000, one-row greedy IDs, December 2026)

- Taking the greedy token ID on the GPU for one row (0108 with the
  `rows >= 4` and `n_outputs >= 4` bounds lowered to 1; the reductions
  already work for one row, only the three bounds change). Outputs are
  identical (all one-stream outputs). Speed, same setup and repeats as for
  0118, per stream: 1 stream +1.0%, 4 streams +1.0%, 8 streams +0.6%.
  Together with 0118 it adds +1.9% at one stream. This is below the 2% in
  two settings of the carry rule, so it stays out. The host argmax costs
  less on the critical path than a timer around the sampling call suggested.
  For any later test: a request with `ignore_eos` carries a logit bias,
  which turns off the fast sampling shortcut of 0021 and with it 0108, so
  such a request never reaches this path.

## Rules for 0120 (L2 prefetch of the routed expert rows)

Status: carried, on by default on GB10 only, by the owner's decision of
2026-12-15. The carry rule (at least 2% in at least 2 independent settings, no
cell worse than noise) is not strictly met: on GB10 the one-stream gain shows
twice (llama-bench and server) but is one mechanism, the rest is flat, and
Thor loses, so it is off there and everywhere else.

What it does. In `mul_mat_vec_q`, `mul_mat_vec_q_moe` and the grouped kernel of
0016, after the expert id is read, the threads of the block issue one
`prefetch.global.L2` per 128 bytes for the rows of the block (and the fused gate
rows), then the unchanged K loop runs. The expert is unknown before the PDL
wait, so 0014 cannot do this. The bit rides in `localai_pdl_stage` (bit 2); the
early launch trigger of 0014 tests only bits 0 and 1. The idea comes from the
expert kernels of another engine, which prefetch their rows ahead of the K
loop. Upstream already prefetches inside the K loop on GB10 (`mmvq_should_prefetch`);
0120 adds the whole rows up front. Thor has no upstream prefetch.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| E1 | `localai_expert_pf_mmvq` in `mul_mat_vec_q`, `mul_mat_vec_q_moe` (`mmvq.cu`) | The prefetch before the K loop. |
| E2 | `localai_expert_pf_mmvq` in `localai_mul_mat_vec_q_moe_group` | The same for the grouped kernel. |
| E3 | `localai_expert_pf_bits` in `ggml_cuda_mul_mat_vec_q` | Sets the bit for MUL_MAT_ID launches when the switch is on. |
| E5 | `localai_expert_pf` in `localai-patch-report.cu` | 0090 reports on, off or not used per device. |
| E4 | `LOCALAI_PDL_STAGE_X \| LOCALAI_PDL_STAGE_GATE` in `localai_pdl_stage_trigger` | The trigger tests bits 0 and 1 only. |

Switch: `LLAMA_LOCALAI_EXPERT_PF` (read once) and the model option
`localai_expert_pf`. Unset: on for compute capability 12.1 (GB10), off elsewhere.
0 runs the upstream code, 1 turns it on for every NVIDIA GPU.

Measured with the same binary, switch alternated, 3 rounds, Qwen4-35B-A3B
(mostly Q5_K experts), medians (min to max):

| Setting | GB10 off | GB10 on | change | Thor off | Thor on | change |
|---|---|---|---|---|---|---|
| llama-bench tg128 (t/s) | 67.61 | 69.18 | +2.3% | 58.81 | 58.20 | -1.0% |
| server decode, 1 stream | 63.45 (63.0 to 64.0) | 64.90 (64.3 to 65.9) | +2.3% | 57.63 (56.9 to 57.9) | 57.17 (56.7 to 57.8) | -0.8% |
| server decode, 4 streams (aggregate) | 142.59 | 142.33 | -0.2% | 116.59 | 114.01 | -2.2% |
| server decode, 8 streams (aggregate) | 194.89 | 195.02 | +0.1% | 151.15 | 148.66 | -1.7% |
| MTP drafting, 1 stream | 105.43 (101.1 to 109.0) | 106.60 (96.2 to 107.4) | +1.1%, inside noise | 81.34 | 79.31 | -2.5% |

Final code (GB10 default gated on compute capability 12.1), medians of 3
rounds, switch unset against `=1` against `=0`, alternated:

| Check | GB10 `=0` | GB10 `=1` | GB10 unset | Thor `=0` | Thor unset |
|---|---|---|---|---|---|
| llama-bench tg128 (t/s) | 67.38 | 68.96 | 68.93 | 58.63 | 58.83 (+0.3%, noise) |
| server decode, 1 stream (t/s) | 63.91 | 65.07 | 64.67 | | |
| patch report (0090) | off | on | on | | |

Unset equals `=1` on GB10 (tg128 +2.3% over `=0`; the one-stream server run has
a spread of several percent, unset +1.2%). The 5-prompt greedy decode with top-3
logprobs is identical for unset, `=0` and `=1` on GB10. On Thor unset runs at the
speed of `=0`, so the automatic choice is off there.

Exactness (earlier runs): 5-prompt greedy decode with top-3 logprobs identical,
switch on and off, on GB10 and Thor. `test-backend-ops -o MUL_MAT_ID` passes on
Thor with the switch on and off. At 4 and 8 streams the server text differs
between runs with the switch off too (batch composition), so text there proves
nothing. Not measured: `ncu` is not permitted on these boxes, so there is no
DRAM throughput figure; the headroom estimate (routed experts at about half of
the 235 GB/s the output head reaches) comes from nsys kernel times, which
include PDL overlap. Checked on the series 0001 to 0121 built together
(sm_110a and sm_121a): the patch report shows the switch on for GB10 and off
for Thor when unset, and `LLAMA_LOCALAI_EXPERT_PF=1` turns it on for Thor;
`patch_switches_test`, `patch_report_test` and `draft_policy_test` pass;
`test-backend-ops` MUL_MAT_ID and MUL_MAT pass with the switch unset, off and on.
Not verified: a `grpc-server` build.

## Rules for 0121 (MoE token range of few-row MMQ and the full-MMQ tile)

Scope: the CUDA backend. New file `ggml/src/ggml-cuda/localai-moe-group-range.cuh`
(the switch and two small rules), a hook in `mmq-few.cu` (the largest token
count of `MUL_MAT_ID` for few-row MMQ), a hook in `mmq.cu` (the tile width) and
the id quantizer of few-row MMQ in `quantize.cu`. The idea of sizing the group
of tokens of an expert kernel to the real routing comes from the public Strata
engine (MIT; commits 7d635fe05 and 5281882cf); no code was copied.

What upstream does at the pin for `MUL_MAT_ID`:

- 2 to 24 tokens (9 to 24 on GPUs other than GB10): few-row MMQ, one block per
  expert and group of 8 of its tokens.
- More tokens: full MMQ. Its tile width is the smallest one that holds the mean
  rows per expert (`tokens * used / experts`), which is 8 for up to 128 tokens of
  a 256 expert, 8 used model.

Real routing is far from the mean. Rows per expert of Qwen4-35B-A3B (APEX
I-Balanced v2, Q5_K and Q6_K experts, documentation text, `llama-perplexity`
with `-ub` 16 to 128, counts over all layers and batches):

| Tokens | Experts with no row | Of the active experts: 1 row | 2 to 4 | 5 to 8 | 9 to 16 | more than 16 | Most rows of one expert |
|---|---|---|---|---|---|---|---|
| 16 | 84% / 79% | 43% / 49% | 36% / 39% | 13% / 9% | 8% / 3% | 0% | 16 |
| 32 | 78% / 71% | 36% / 38% | 35% / 40% | 14% / 13% | 9% / 7% | 6% / 2% | 32 |
| 64 | 71% / 62% | 30% / 30% | 32% / 36% | 15% / 17% | 11% / 11% | 11% / 6% | 64 |
| 128 | 63% / 53% | 25% / 23% | 30% / 31% | 16% / 18% | 13% / 15% | 17% / 13% | 128 |

(Q5_K / Q6_K.) The test with a uniform draw of experts has 3 to 4 times more
active experts, so it hides the hot ones. The op tests below use a skewed draw
where expert `e` has weight `(e + 1)^-s`; `s` = 1.6 and 2.0 match the numbers of
active experts above (40, 74 and 96 at 16, 64 and 128 tokens for Q5_K).

With the switch on:

- few-row MMQ takes `MUL_MAT_ID` up to 64 tokens. Its id quantizer kept one bit
  per token in one 32 bit word per expert; it now keeps one word per 32 tokens
  and takes up to 128 tokens. Up to 32 tokens it builds the same pairs as before.
- full MMQ takes `MUL_MAT_ID` with 24 to 128 tokens with a 16 column tile. This
  only reaches the types that few-row MMQ does not take (NVFP4 on Thor) and
  batches of 65 to 128 tokens.

The tile width does not change any bit of the result (checked: hashes of the
outputs are equal for 8, 16, 32 and 64 column tiles above 24 tokens). Few-row MMQ
and full MMQ round differently, so a `MUL_MAT_ID` with 25 to 64 tokens gives
different last bits than before, the same kind of difference that upstream
already has between 8 and 9 tokens. Batches of 8 to 24 tokens and of 96 or more
tokens are bit-identical to the old result. Verify rounds of a speculative drafter
are not exact between two builds in any case.

`LLAMA_LOCALAI_MOE_GROUPS`, read once: `0` the upstream choice, `1` on for every
NVIDIA GPU with MMQ, unset on for NVIDIA Thor (cc 11.0) only. The model option
`localai_moe_groups` (a bool, `true` writes `1`, `false` writes `0`) sets it, and the
editor says that it changes the output in the last bits. The patch report of 0090
says on, off or not used per device: on or off for an NVIDIA GPU as the rule above
decides, not used for any other GPU. GB10 stays on the upstream choice because
it measured within noise there.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| M1 | `localai_moe_groups_few_max_tokens` in `ggml_cuda_should_use_mmq_few` (`mmq-few.cu`) | Raises the largest token count of few-row MMQ for `MUL_MAT_ID` from 24 to 64; the shared memory check now counts one word per 32 tokens. |
| M2 | `localai_moe_groups_tile` in `ggml_cuda_mul_mat_q` (`mmq.cu`) | Sets the tile width of a `MUL_MAT_ID` with 24 to 128 tokens to 16 when the type has that tile and it fits. |
| M3 | `ntok_of`, `rank` in `quantize_mmq_few_id_q8_1` (`quantize.cu`) | One word of token bits per 32 tokens (up to 128), the number of pairs and the rank of a token count over all words. |
| M4 | `localai_moe_groups` in `localai-patch-report.cu` | 0090 reports on, off or not used per device. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_should_use_mmq_few()` is the only place that sends a `MUL_MAT_ID`
   to few-row MMQ, and `ggml_cuda_mul_mat_id` and `fusion.cu` both call it.
2. The pairs of the id quantizer are `(expert, up to MMQ_FEW_NCOLS tokens)` in
   token order, and `npairs_max` in `ggml_cuda_mul_mat_q_few` covers
   `ceil(rows / 8)` pairs for every expert with `n_tokens` up to 128.
3. `mul_mat_q_case` takes the tile width `J_best` from the caller, and the tile
   specification of the id helper is built with the same `J_best`.

Tests: apply `patches/tests/0121-moe-groups-tests.diff` to the patched source
and build the `test-moe-groups` target. `test-moe-groups hash` prints one hash
per case (4 types, 12 token counts from 8 to 128, three routing skews, gate/up
and down shapes of a 256 expert, 8 used model, with skipped slots). Run it
with `LLAMA_LOCALAI_MOE_GROUPS` at `0` and `1` and compare. `test-moe-groups perf`
prints the median time per matmul of a graph of 10 repeats.

### Op time on Thor (final patch, 0 against 1)

Time of gate, up and down of one layer, summed over 16, 24, 32, 48, 64, 96 and
128 tokens, median of 25 runs, change with the switch on:

| Routing | Q5_K | Q6_K | Q8_0 | NVFP4 |
|---|---|---|---|---|
| uniform | -7% | -5% | -3% | +9% |
| skew 1.6 | -15% | -15% | -10% | -9% |
| skew 2.0 | -17% | -19% | -12% | -13% |

By token count (skew 1.6 and 2.0 together): 16 to 24 tokens 0%; 32 to 64 tokens
-23% (Q5_K), -27% (Q6_K), -11% (Q8_0), -8% (NVFP4); 96 to 128 tokens -13%, -12%,
-13%, -15%. With uniform routing a 16 column tile loses for NVFP4, so the rule
depends on routing like the one measured above.

### Thor, end to end (switch 0 against 1)

`llama-bench -fa 1 -ub 2048`, 3 rounds of 3 repeats, arms alternated, tokens per
second, median of the rounds: pp1024 1349.6 / 1354.3 (+0.3%), pp4096 1611.4 /
1610.2 (-0.1%), tg128 57.9 / 57.9 (0.0%). A first version of the tile rule that
also covered batches of 1024 or more tokens lost 8% (pp1024) and 19% (pp4096);
the rule stops at 128 tokens for that reason.

`llama-server`, 16 slots, greedy, Qwen4-35B-A3B APEX I-Balanced v2, one request
per stream, 256 tokens, 3 rounds alternated, tokens per second summed over the
streams, median of the rounds (change of the 3 paired rounds):

| Drafter | Streams | Prose | Code |
|---|---|---|---|
| DFlash2, 16 drafts | 8 | 147 / 159, +8.2% (+6%, +3%, +8%) | 176 / 216, +22.2% (+21%, -2%, +23%) |
| DFlash2, 16 drafts | 16 | 203 / 214, +5.5% (+3%, +7%, +3%) | 244 / 265, +8.6% (+9%, +9%, +6%) |
| MTP, 6 drafts | 8 | 151 / 155, +2.3% (+2%, +13%, +2%) | 192 / 235, +22.3% (+13%, +36%, -8%) |
| MTP, 6 drafts | 16 | 214 / 219, +2.4% (+1%, +6%, +1%) | 249 / 266, +7.1% (+3%, +9%, +7%) |

The 8 stream code cells spread by 12% to 37% between rounds (the
generated text differs, so the lengths differ); the -2% and -8% rounds lie in
that spread.

Server output with the switch at 0 and 1 (one slot, greedy, 24 tokens, top three
log probabilities, five prompts of 1.0K to 18K tokens): the text and the top
three agree for the four prompts of 1.0K to 10.6K tokens; the 18.5K token prompt
differs, its last chunk of 41 tokens runs few-row MMQ with the switch on.

### GB10 (not carried as a default)

The same op test, switch 0 against 1 forced, skew 1.6 and 2.0 together, 16 to 128
tokens: Q5_K -1%, Q6_K -2%, Q8_0 +3%, NVFP4 +1% (the few-row range alone: Q8_0 +12%
at 32 to 64 tokens). `llama-bench` with the switch forced on: pp1024 +0.7% and
+0.1%, pp4096 +0.7% and +0.4%, tg128 0.0% to +0.1% (2 rounds). The default stays the upstream choice;
GB10 reads a 16 column tile 3% to 5% faster at 96 to 128 tokens for Q5_K, Q6_K and
Q8_0, which does not pay for a second rule. No stream test was run on GB10.

### Measured and not carried

On Thor, op level, skew 1.6 and 2.0 together, change against the upstream choice
for 16 to 128 tokens (a lower number is faster):

| Variant | Q5_K | Q6_K | Q8_0 | NVFP4 |
|---|---|---|---|---|
| few-row MMQ up to 64 tokens, tile unchanged | -10% | -11% | -3% | 0% |
| few-row MMQ up to 128 tokens, tile unchanged | -11% | -15% | +1% | 0% |
| few-row MMQ up to 96 tokens, tile 16 above | -17% | -19% | -7% | -10% |
| few-row MMQ up to 64 tokens, tile 16 above (carried) | -16% | -17% | -10% | -10% |
| few-row MMQ up to 96 tokens, tile 24 above | -17% | -19% | -9% | +20% |
| few-row MMQ up to 96 tokens, tile 32 above | -15% | -15% | -6% | +24% |
| full MMQ only, tile 16 from 16 tokens | -2% | -1% | -3% | -10% |
| full MMQ only, tile 32 from 16 tokens | +10% | +11% | -2% | +28% |
| full MMQ only, tile 64 from 16 tokens | +32% | +41% | +16% | +59% |
| full MMQ only, no few-row MMQ at all, tile 8 | +5% | +7% | +6% | 0% |

Few-row MMQ up to 128 tokens is slower than the 16 column tile for hot experts
(Q8_0 +11% at 96 to 128 tokens). Tile 24 and 32 lose for NVFP4. A bigger tile loses
below 96 tokens because most experts hold one or two rows.

## Rules for 0122 (int8 W8A8 for the dense projections of a prompt batch)

Status: carried, on by default on NVIDIA Thor, GB10 and the RTX 5090 (compute capability
11.0, 12.1 and 12.0), off elsewhere, by a decision of 2026-12-16: a change of the numerical
output is allowed behind a switch, and the default is on only where the speed is
measured. It changes the output; the numbers are below, next to the same numbers for 0015.

Scope: the CUDA backend. New files `ggml/src/ggml-cuda/localai-int8-dense.cuh` (the
kernels and the hook) and `localai-int8-dense-policy.cuh` (the switch, so that the patch
report can include it without the kernels), three hooks in `ggml-cuda.cu` and one in
`localai-patch-report.cu`. HIP and MUSA compile a stub. The idea (an int8 W8A8 GEMM with
per-row weight scales and per-token activation scales for the dense projections) comes
from the public Basalt and NInfer engines; the kernel is our own.

What it does. MMQ unpacks the K-quant or Q8_0 weights on the fly and multiplies them with
an activation that it quantizes to Q8_1 (one scale per 32 values). On Thor and GB10 that
runs at 40 to 60 TOPS of int8. With the switch on, a `MUL_MAT` runs a plain int8 GEMM
(`mma.sync` m16n8k32 s8, `ldmatrix` with a swizzle, a 4 stage `cp.async` pipeline, 128x128x64
or 128x64x64 tiles, exact int32 sums over all of K, one float scale per weight row and one
per token) when all of these hold:

- the tensor name is `attn_qkv_gate`, `attn_q`, `attn_output` or `ssm_out` of block 8 or
  later (`LOCALAI_INT8_DENSE_FIRST_LAYER`; `LLAMA_LOCALAI_INT8_DENSE_FIRST` overrides it);
- the weight is a whole tensor (no view) of type Q5_K, Q6_K or Q8_0, contiguous, with
  K a multiple of 64 and N a multiple of 128; src1 and dst are F32;
- src1 has 128 or more columns (prompt batches; decode and drafting keep MMVQ and few-row MMQ);
- the int8 rows are built, or can be built now (see below).

The int8 rows are built the first time a weight is used: the weight is dequantized to F32
into the pool and each row is rounded to int8 with its own scale. They are kept in a table
keyed by the device pointer of the weight, built outside CUDA graph capture (a matmul
whose rows are not built stays on MMQ while a graph is captured; a prompt of two or three
ubatches builds them all on the way) and freed when the backend buffer that holds the
weight is freed (`localai_int8_dense_forget` in the buffer free hook). A budget of 3 GiB
for the rows and a check of 1 GiB of free device memory stop the build; what is left stays
on MMQ. On the mixed APEX file of Qwen4-35B-A3B the rows of the four classes from block 8
take about 1.1 GiB.

Switch: `LLAMA_LOCALAI_INT8_DENSE` (read once) and the model option `localai_int8_dense`
(`true` writes `1`, `false` writes `0`). Unset: on for compute capability 11.0 (Thor) and
12.1 (GB10), off elsewhere. `0` runs MMQ everywhere (the old output). `1` runs it on every
NVIDIA GPU from compute capability 8.0, which is not measured. The patch report of 0090
says on, off or not used per device. `LLAMA_LOCALAI_INT8_DENSE_FIRST` has no model option.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| I1 | `localai_int8_dense_mul_mat` in `ggml_cuda_mul_mat` (`ggml-cuda.cu`) | The hook, after the FWHT hook and before the scale fold: the rules above, the build, the launch. |
| I2 | `localai_int8_dense_forget` in `ggml_backend_cuda_buffer_free_buffer` | Frees the int8 rows of the weights inside a freed buffer. |
| I3 | `localai_int8_dense` in `localai-patch-report.cu` | 0090 reports on, off or not used per device. |
| I4 | `localai-int8-dense-policy.cuh` | The switch and the first block. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_mul_mat` is the one place where a dense `MUL_MAT` of a weight tensor runs, and
   the weight tensor keeps its name from the GGUF (`blk.N.attn_qkv_gate.weight`, ...). A
   model that names these tensors differently does not use the path.
2. A weight stays at the same device address while its buffer lives (the table is keyed by
   the address).
3. `ggml_get_to_fp32_cuda` has a converter for Q5_K, Q6_K and Q8_0.
4. The fusion of a `MUL_MAT` with its following nodes does not take these four classes
   before `ggml_cuda_mul_mat` is reached (checked on Qwen4-35B-A3B: the kernel is used in
   every ubatch of the prompt).

### Numerical output

Qwen4-35B-A3B, APEX I-Balanced v2 (Q6_K, Q5_K, Q8_0 dense and expert weights), llama-perplexity,
8 chunks of 2048 tokens, ub 2048, KL divergence against the same run with the switch off,
the output head exact. The same test with 0015, which also changes the output (switch on
against off, the same ub 4 on Thor), is the yardstick:

| Change | Mean KLD | Top-1 same | PPL change | 99.9% KLD |
|---|---|---|---|---|
| 0015 on against off, Thor, ub 4 (4 chunks) | 0.0119 | 95.9% | +0.13% | 0.39 |
| exact ub 4 against exact ub 2048, Thor (no switch, only the batch shape) | 0.0123 | 96.3% | +0.18% | 0.45 |
| 0122 from block 8 (default), four classes, Thor | 0.0129 | 96.2% | +0.51% | 0.67 |
| 0122 from block 11, four classes, Thor (the build that the other tests ran on) | 0.0109 | 96.6% | +0.32% | 0.54 |
| 0122 from block 8 (default), four classes, GB10 | 0.0118 | 96.0% | +0.16% | 0.48 |
| 0122 from block 11, four classes, GB10 | 0.0112 | 96.3% | +0.31% | 0.43 |
| 0015 on against off, GB10, ub 2 (4 chunks) | 0.0130 | 95.9% | -0.21% | 0.56 |
| exact ub 2 against exact ub 2048, GB10 (batch shape only) | 0.0122 | 95.8% | -0.06% | 0.40 |
| same run, switch off against off | 0.0000 | 100% | 0 | 0 |

The model is sensitive: a change of the kernel or of the batch shape alone moves the
distribution by about 0.012. 0122 from block 8 is at that level (0.9 to 1.1 times the 0015 figure). Over every layer and
class (without the head) it is 0.0198 (top-1 95.4%), 1.7 times the yardstick; quantizing
the head too adds 0.0014. Greedy text, five prompts of 600 to 60,000 characters, 48 tokens,
temperature 0: different from the exact run in 4 of 5 prompts on Thor (block 11 build; not run on GB10) (the texts stay coherent and branch after 10 to 30 tokens). 0015 changed 5 of 8 requests
of the same model (see its rules).

`test-int8-dense` (in `patches/tests/0122-int8-dense-tests.diff`) multiplies random Q6_K,
Q8_0 and Q5_K weights with an F32 input that has outlier channels (x30) and compares with a
double precision product of the dequantized weights: relative RMS error 0.012 with MMQ, 0.048
to 0.054 with the int8 path, and 0.012 again for a tensor below block 8, another tensor
name, and fewer than 128 columns (the cases that must stay on MMQ).

### Speed (llama-bench -p N, -ub 2048, -fa 1, f16 KV, 3 repetitions, alternated, medians)

| Card | Prompt | MMQ (switch 0) | int8 (unset) | Wall change |
|---|---|---|---|---|
| Thor | 4096 | 1,609 t/s (2.55 s) | 1,815 t/s (2.26 s) | -11.4% (+12.8% t/s) |
| Thor | 16384 | 1,551 t/s (10.56 s) | 1,749 t/s (9.37 s) | -11.3% (+12.8% t/s) |
| GB10 | 4096 (block 11) | 3,017 t/s (1.36 s) | 3,209 t/s (1.28 s) | -6.0% (+6.4% t/s) |
| GB10 | 16384 (block 11) | 2,947 t/s (5.56 s); 2,931 t/s (5.59 s) in the second run | 3,106 t/s (5.28 s) | -5.1% to -5.7% |
| GB10 | 16384, block 8 (default) | 5.60 s and 5.59 s | 5.25 s | -6.1% |
| GB10 | 16384, block 5 | | 5.22 s (KLD 0.0152) | -6.7% |
| GB10 | 16384, block 0 | | 5.17 s (KLD 0.0191) | -7.7% |
| Thor | 16384, block 8 (default) | 10.55 s | 9.24 s | -12.4% |

Spread between repetitions under 1% in every cell. A 256 token batch on Thor, +6% with a
spread of 4%. Decode and batches under 128 columns run the code they ran before. Where the
speed comes from, Thor, wall of the 16384 prompt, one subset at a time (spike with a switch per
class and block range; `qkv` is `attn_qkv_gate`):

| Subset | Wall saved | Share of the full gain | KLD |
|---|---|---|---|
| all four classes, from block 0 | 1.62 s | 96% | 0.0183 |
| from block 5 | 1.43 s | 85% | 0.0148 |
| from block 8 | 1.31 s | 78% | 0.0129 |
| **from block 8 (carried)** | **1.31 s** | **78%** | **0.0129** |
| from block 11 | 1.15 s | 71% | 0.0109 |
| from block 14 | 1.04 s | 62% | 0.0089 |
| `qkv` alone, from block 14 | 0.61 s | 36% | 0.0060 |
| `shexp` gate and up, down, `attn_k`, `attn_v` | 0.00 to 0.04 s | | 0.0001 to 0.0116 |

The classes `attn_k`, `attn_v` and the shared expert add error and no speed, so they stay on MMQ.
The error grows with the number of layers on the int8 path, so the cut is by block.

### Measured and not carried

- Finer scales (Thor, all classes without the head, KLD against exact; op time of `attn_qkv_gate`
  2048x12288 at 2048 tokens with its activation quantize, MMQ 5.74 ms, row and token scales 1.62 ms):
  weights in groups of 128, 64, 32 columns and one scale per token: KLD 0.0165, 0.0166, 0.0169 at
  2.86, 3.11, 4.69 ms; one scale per weight row and activations in groups of 128, 64, 32: 0.0172, 0.0170,
  0.0159 at 2.79, 2.89, 4.21 ms; both in groups of 32, 64, 128: 0.0128, 0.0128, 0.0140 at 4.70, 2.99,
  2.65 ms. Against 0.0198 for rows and tokens, a finer scale costs 1.7 to 2.9 times the op time and
  does not beat the cut by block (0.0109 at 71% of the gain, 0.0129 at 78%). The kernel keeps one float accumulator per
  output next to the int32 one for these. Not carried.
- The output head (`output.weight`, Q6_K 248,320 rows): KLD 0.0014 alone, and it runs only for the last
  token of a prompt, so there is nothing to gain. Excluded.
- Quantizing every layer of the four classes: 1.62 s saved, KLD 0.0183, 1.5 times the yardstick, 4 of 5
  texts differ as in the carried subset. The owner can set `LLAMA_LOCALAI_INT8_DENSE_FIRST=0`.
- Fusing the per-token quantize into the producing norm (spike, op level: 62% to 81% less time for the
  pair at 2048 K): needs the hc kernels of 0097 and 0116 to write int8; not done.
- A mostly NVFP4 file of the same model (NVFP4 experts, Q8_0 dense projections): not measured. The dense projections are about a fifth of its 16K prompt time, so the expected gain is of the size seen on the APEX file.

Not measured: other GPUs (Orin, RTX, Mac, AMD), other models (a model with other dense
tensors, or fewer blocks, may want another first block), a draft model or multi-stream
server with this path on, `ncu` (not permitted on Thor).

## Rules for 0124 (the hyper-connection fusions on AMD RDNA3.5)

Status: carried for AMD Strix Halo (RDNA3.5, gfx1151), 0097 and 0116 only. The
carry rule (at least 2% in at least 2 settings, no cell worse than noise, same
bits) is met. 0117 is not carried on AMD (see "Measured and not carried").

The CUDA sources of 0097, 0116 and 0117 are the ones ggml's HIP build compiles.
What kept them off on HIP:

- the matchers (`localai_hc_norm_match`, `localai_hc_gate_match`,
  `localai_hc_gate_reserve`, `ggml_cuda_try_fuse_hc_post_norm`) returned
  early in a `GGML_USE_HIP || GGML_USE_MUSA` block, and two of them also tested
  `GGML_CUDA_CC_IS_NVIDIA(cc)`;
- the CUDA graph capture query (`cudaStreamIsCapturing`) is not mapped by the HIP
  vendor header, so the code did not compile once the block was gone.

Nothing else needed a port. The kernels use dp4a (`ggml_cuda_dp4a`, which is
`__builtin_amdgcn_sdot4` on RDNA), shared memory, `__shfl_xor` with 32 lanes
(RDNA3.5 runs wave32, `WARP_SIZE` is 32) and the q8_1 block layout of the MMQ
path, which `ggml_cuda_should_use_mmq` picks for Q8_0 on RDNA3.5. 0124 lets the
matchers run on HIP and on an RDNA3.5 device (`localai_hc_norm_supported()`),
wraps the capture query for HIP, and makes the policy:

- `LLAMA_LOCALAI_HC_NORM` unset: on for GB10, Thor and RDNA3.5; `0` off; `1` on for
  every NVIDIA GPU and RDNA3.5. 0116 follows it (`LLAMA_LOCALAI_HC_POST`).
- 0117 (`LLAMA_LOCALAI_HC_GATE`): unset follows the norm switch on NVIDIA and is off
  on AMD; `1` forces it on RDNA3.5, `0` turns it off everywhere.

The MUSA build keeps the matchers off.

### Exactness

Built for gfx1151 with ROCm 7.2.4 on the series 0001 to 0121 and 0124 at the pin.
`test-backend-ops` on the Radeon 8060S (the cases of
`patches/tests/0097-cuda-hc-norm-fusion-tests.diff` and
`patches/tests/0116-cuda-hc-post-norm-fusion-tests.diff`, `-o 'HC_NORM_MIX|HC_POST_NORM'`):
40 of 40 pass with the default policy and with `LLAMA_LOCALAI_HC_NORM=1
LLAMA_LOCALAI_HC_GATE=1` (the `*_EXACT` cases compare a fused and an unfused copy of
the mix in one graph and fail on any differing value, at 32, 257, 1000 and 2048 tokens
and with `n_embd` from 512 to 10240). A server run of the 35B-A3B model with a prompt of
4096 and one of 16384 token IDs, 16 generated tokens and the top 5 log probabilities
of each, gave the same text and the same probabilities, character for character, with
the default policy (0097 and 0116), with all three fusions forced on, and with
the fusions off.

### Measurements (Strix Halo, Radeon 8060S, HIP, ROCm 7.2.4)

Qwen4-35B-A3B APEX I-Balanced v2, `llama-server -fa on --kv-unified -b 2048 -ub 2048
-np 8`, prompts of random token IDs (`cache_prompt` off), one server per arm and
round, 5 rounds with the arm order alternated, tokens per second, median of the 5
rounds (range). "Fused" is 0097 and 0116 (`LLAMA_LOCALAI_HC_GATE=0` in 3 rounds, the
new default in 2 rounds, the same code path); "off" is `LLAMA_LOCALAI_HC_NORM=0`.

| Setting | Off | Fused | Change |
|---|---|---|---|
| 1 stream, 512 tokens | 1034 (836 to 1047) | 1038 (917 to 1074) | +0.4%, noise |
| 1 stream, 4096 tokens | 1077 (1054 to 1198) | 1227 (1085 to 1279) | +13.9%, ranges overlap |
| 1 stream, 16384 tokens | 1101 (1094 to 1102) | 1157 (1152 to 1158) | +5.1% |
| 1 stream, decode 128 | 48.7 | 48.7 | +0.1%, noise |
| 8 streams, 512 tokens each | 1128 (1080 to 1129) | 1191 (1173 to 1192) | +5.6% |
| 8 streams, 4096 tokens each | 983 (918 to 984) | 1026 (1024 to 1029) | +4.4% |
| 8 streams, decode 128 (sum) | 150.2 | 149.7 | -0.3%, noise |

Three settings are above 2% with ranges that do not overlap, no cell is worse than
noise, decode does not change. The 4096 token one-stream cell varies by 12% from round
to round on this box (the baseline moves as much as the gain), so its median is not used
as a claim.

With 0117 added (`LLAMA_LOCALAI_HC_GATE=1`, one round, same method), prompt reading
was slower than off: 1 stream 512 tokens -7%, 4096 -5%, 16384 -12%, 8 streams of 512
tokens -11%, of 4096 tokens -10%; decode +0.2% and +5% (one round, noise). 0097 alone
(`LLAMA_LOCALAI_HC_POST=0 LLAMA_LOCALAI_HC_GATE=0`, 3 rounds) gave +2.0%, +3.8%,
+3.3%, +3.4% and +2.8% at the same prompt settings, so 0116 adds a little at 16K.

### Profile

The share of the hyper-connection ops in a Strix prompt was not measured with a
kernel profile: `rocprofv3 --kernel-trace` with `llama-bench` did not get past model
load in 15 minutes. The A/B above is the evidence. On GB10 the chain (`DSV4_HC_PRE`,
`DSV4_HC_POST`, norm and quantisation) is 25% of the 16K prompt; on Strix, where the
matmuls take most of the time, the saving is 4% to 6%.

### Tests

The tests of 0097 and 0116 are the ones that cover this patch. Build them with the
HIP backend: apply `patches/tests/0097-cuda-hc-norm-fusion-tests.diff` and then
`patches/tests/0116-cuda-hc-post-norm-fusion-tests.diff` to the patched source and run
`test-backend-ops test -o 'HC_NORM_MIX|HC_POST_NORM'`.

## Rules for 0125 (fused prompt glue kernels of qwen4exp)

Scope: the CUDA backend. New files `ggml/src/ggml-cuda/localai-glue.cu` (the
fused kernel and the two fusion entry points) and `localai-glue.cuh` (the
switch and the declarations); hooks in `fusion.cu` (the two entry points),
`mmq.cu` (the q8_1 image that a producer wrote, and the kept image) and
`ggml-cuda.cu` (the buffer of the kept image); one entry in the patch report.
The idea that the producer of a matmul input writes the quantised rows of the
next matmul comes from Basalt (github.com/jesdga95/basalt, MIT, commit
275110cdb, v0.8.0) and NInfer (Apache-2.0). No code was copied.

A 40 layer qwen4exp model spends about 1.5 s of a 16K prompt in small kernels
that read and write the full activation. With the switch on:

- The closing norm of a GDN layer (`RMS_NORM`, `MUL` by the weight, `SIGMOID`,
  `MUL` by the gate) and the q8_1 quantiser of the `MUL_MAT` after it run in one
  kernel, one warp per 128 values. The `MUL_MAT` takes the blocks as they are.
- The output gate of a full-attention layer (`CONT` of the gate half, `SIGMOID`,
  `MUL`, `MUL_MAT`) does the same.
- The q8_1 image of an F32 input of an MMQ matmul stays in a buffer of the
  backend context for the next matmul that reads the same tensor.

The arithmetic is that of the unfused kernels, expression by expression, so the
result is bit-identical: the logits of the perplexity tool and the greedy text of
prompts of 4096 to 16384 tokens are the same with the switch off and on. The
fusions run only for batches of 32 tokens or more, for a quantised weight with
the D4 or DS4 q8_1 layout that takes the MMQ path, and when nothing else reads
the intermediate results. The kept image is not used while a CUDA graph is
captured, and it is dropped at the start of each graph evaluation.

`LLAMA_LOCALAI_GLUE`, read once: `0` the upstream nodes, `1` on for every NVIDIA
GPU, unset on for NVIDIA GB10 (cc 12.1), the RTX 5090 (cc 12.0) and Jetson Thor (cc 11.0 with a GPU that
shares the CPU memory). The model option `localai_glue` (a bool, `true` writes
`1`, `false` writes `0`) sets it, and the editor says that the result does not
change. The patch report of 0090 says on, off or not used per device: on or off
for an NVIDIA GPU as the rule above decides, not used for any other GPU.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| G1 | `ggml_cuda_try_fuse_gdn_close` in `ggml_cuda_try_fuse` (`fusion.cu`) | At an `RMS_NORM`: checks the five nodes and the readers, runs the fused kernel and the matmul. |
| G2 | `ggml_cuda_try_fuse_attn_gate` in `ggml_cuda_try_fuse` (`fusion.cu`) | At a `CONT`: the same for the output gate of a full-attention layer. |
| G3 | `glue_q8`, `keep_q8` in `ggml_cuda_mul_mat_q` (`mmq.cu`) | Takes the blocks of a producer kernel, or keeps and reuses the image of the last matmul input. |
| G4 | `q8_keep` in `ggml_backend_cuda_context` (`common.cuh`, `ggml-cuda.cu`) | The kept buffer, freed with the context, marked invalid at each graph evaluation. |
| G5 | `localai_glue` in `localai-patch-report.cu` | 0090 reports on, off or not used per device. |

Upstream invariants it relies on. Check them after a bump:

1. `ggml_cuda_try_fuse()` sees the nodes of a graph in order and a fusion may
   return the number of nodes it ran.
2. `ggml_cuda_mul_mat_q` quantises `src1` itself, with the same layout
   (`mmq_get_q8_1_ds_layout`) for the weight types that take the fused paths, and
   the q8_1 blocks of a row are laid out as `quantize_mmq_q8_1` writes them.
3. The unfused kernels (`rms_norm_f32`, the sigmoid of `unary.cu`, the product of
   `binbcast.cu`, `quantize_mmq_q8_1`) keep their expressions. If one changes,
   the fused kernel must change with it, or the output is no longer identical.

Tests: apply `patches/tests/0125-glue-fusions-tests.diff` to the patched source
and build `test-backend-ops`. It adds the cases `GLUE_GDN_CLOSE`,
`GLUE_ATTN_GATE` and `GLUE_Q8_REUSE`, each with an `_EXACT` form that runs two
copies of the graph, the second with an extra reader of the intermediate result
so that it cannot be fused, and compares the two bit for bit. Run it with
`LLAMA_LOCALAI_GLUE` at `0` and `1`. `LLAMA_LOCALAI_GLUE_TRACE` prints a count of
the fusions that ran.

### Prompt processing, switch 0 against 1

| Test | GB10 | Thor |
|---|---|---|
| prompt of 16K tokens | +6.1% (2922 to 3100 tok/s) | +3.6% (1557 to 1613 tok/s) |
| prompt of 4096 tokens | not measured | +3.6% |
| 8 concurrent prompts of 16K tokens | +4.5% | +3.6% |
| decode | within 0.2% | within 0.2% |

### Measured and not carried

- SwiGLU to down-projection quantise epilogue for the experts (the activation
  writes the q8_1 rows of the down matmul): estimated 1.2% to 1.6%, not built.
- Shared-expert sigmoid, multiply and add fusion (lane J): measured 0.7% to 1.2%,
  not carried.
- Indexer pool operations: under 0.15% of the prompt, not worth a kernel.
- The weighted reduction of the MoE output is bound by memory bandwidth and
  cannot be fused exactly into the down matmul, so it was not built.

## Rules for the ggml extension and `localai.hc.pre` (`ggml-ext/`)

Scope: a new directory of our own source files, `backend/cpp/llama-cpp/ggml-ext/`, and
the first operation in it. The older fusions (0097, 0116, 0117, 0125) look for their
nodes in the graph after the model builder made it. The extension does the opposite: the
model builder emits one fused node (`GGML_OP_CUSTOM` with no function and the id
`localai.hc.pre`, which upstream dispatches by string id) and the backends run it. See
`ggml-ext/README.md` for the layout, and `ggml-ext/hooks/hooks.sh` for the table of hook
lines. The idea of fusing the norm, the low-rank gate and the stream mix of a
hyper-connection layer comes from Basalt (github.com/jesdga95/basalt, MIT, v0.8.0). No
code was copied (`THIRD_PARTY_NOTICES.md`).

What the node does, per prompt batch of 32 tokens or more: one kernel computes the norm of
the streams and writes the q8_1 image of the matmul input; the matmuls of the down and
inject weights read that image (the `glue_q8` hook of 0125 in `mmq.cu`, no new hook);
one kernel scales and applies the silu; the gate is the integer kernel of 0117 for a Q8_0
`w_up` of 256 columns and 4 streams, and the upstream matmul for any other type; the last
kernel mixes the streams. The output is one F32 tensor that holds the mixed stream and
the inject weights, which the builder reads as two views.

The builder emits the node only when: the switch is not off; the batch has 32 tokens or
more; the context uses the fused hyper-connection op (`cparams.fused_dsv4_hc_pre`, the
op the node stands for; when it is off the upstream graph keeps its other rounding); the weights have no scale, adapter, Hadamard fold or precision hint; the layer is on
a CUDA device that answers yes to `ggml_backend_localai_ext_allowed` for the real shapes
and types; and the layout is split, or `LLAMA_LOCALAI_EXT_IMPL=hc.pre:new` asks for the
merged layout. Otherwise it returns before it creates a node, and the graph is the
upstream graph (by construction: no `ggml` call comes before the last check; the logits of the switch-off run are bit-equal to the build without the extension). The widths follow 0097: the
float4 count of the norm row is 128, 256, 512 or 1024, or a multiple of 512 above 1024.

`LLAMA_LOCALAI_EXT_HC_PRE`, read once: `0` the upstream nodes, `1` on for every NVIDIA
GPU, unset on for NVIDIA GB10 (cc 12.1) and Jetson Thor (cc 11.0 with a GPU that shares
the CPU memory). The model option `localai_ext_hc_pre` writes it. `LLAMA_LOCALAI_EXT_TRACE=1`
prints one line per run and the reason each layer did not take the node (without the trace, the
first reason only).
`LLAMA_LOCALAI_EXT_IMPL=hc.pre:new` or `:old` is a development selector.

| Hook | Anchor (grep) | What it does |
|---|---|---|
| H1 | `LOCALAI_EXT_CUDA_OP_ENTRIES` in `internal-ops.cu` | The CUDA table of internal ops gets the entry. |
| H2 | `LOCALAI_EXT_CPU_OP_ENTRIES` in `ggml-cpu/ops.cpp` | The CPU table gets the reference. |
| H3 | `localai_ext_build_hc_pre` in `build_hc_mix` (`models/qwen4exp.cpp`) | The builder asks for the node. |
| H4 | `localai_ext_build_hc_post`, `localai_ext_rows_f32` (`models/qwen4exp.cpp`), `localai_ext_build_sm_read` and `localai_ext_build_sm_write` (`models/nemochonk.cpp`) | The 16-bit rows: the stream ops and a cast in front of every upstream reader of the residual. |
| H5 | `ggml_backend_localai_ext_allowed` and `localai_ext_cuda_buffer_device` in `ggml-cuda.cu`; `localai_ext_hc_pre`, `localai_ext_hc_gate_mma`, `localai_ext_hc_post`, `localai_ext_rows16`, `localai_ext_moe_fp4`, `localai_ext_ffn_post`, `localai_ext_moe_few`, `localai_ext_hc_few` and `localai_ext_hc_few_pair` (one hook line), and `localai_ext_hc_gate_tile` (a second hook line, after `bool first = true;`) in `localai-patch-report.cu` | The answer of the backend (the device of the node is the device of its weight buffer, in the scheduler's `supports_op` as in the builder's question), and the row of the patch report. |
| H6 | `localai_ext_register_tests` in `tests/test-backend-ops.cpp`, `localai_ext_register_perf` in `tests/test-backend-ops/other.cpp`, `localai_ext_register_perf_tests` in `tests/test-backend-ops/fusion.cpp` | The test cases and the perf cases (test builds only). |
| H7 | `localai_ext_cuda_forget` in the buffer free of `ggml-cuda.cu`, next to the line of 0122 | The weight planes of `localai.moe.fp4` are freed with the buffer of the weights. |
| H8 | `localai_ext_build_moe_fp4` in `build_moe_ffn` (`llama-graph.cpp`) | The builder asks for the node `localai.moe.few` (steps of 1 to 8 tokens) and then for `localai.moe.fp4`, before the expert weights enter the upstream chain. |
| H9 | `localai_ext_build_moe_sum` in `build_moe_ffn` (`llama-graph.cpp`), after the `MUL` by the routing weights | The builder asks for `localai.moe.sum` before the views and adds of the weighted sum enter the graph. |
| H10 | `localai_ext_build_ffn_post` in `build_hc_combine` (`models/qwen4exp.cpp`), before H4 | The builder asks for `localai.ffn.post` for the update after the feed-forward block. |
| H11 | `ctx.glue_q8` in `ggml_cuda_mul_mat_q_few` (`mmq-few.cu`), before the allocation of the q8_1 image of a plain `MUL_MAT` | Few-row MMQ of a Q8_0 weight reads the image that `localai.hc.few` wrote, when the glue fields of 0125 name its src1 (a tensor of the adapter, never a graph tensor). |
| H12 | `localai_ext_build_gdn` in `build_layer_attn_linear` (`models/qwen4exp.cpp`), after the views of the conv and state rows of the layer | A prompt batch of a GDN layer of Qwen4 runs `localai.gdn` from the raw qkv rows to the core output; the gated norm and the output projection after it are the upstream nodes. |
| H13 | `localai_ext_build_qsa_pick` in `build_qsa_mask` (`models/qwen4exp.cpp`), after `n_sel_rows` | The builder asks for `localai.qsa.pick` and `localai.qsa.mask` before the upstream top-k and row lists enter the graph. |
| H14 | `localai_ext_build_qsa_score` in `build_qsa_mask` (`models/qwen4exp.cpp`), after `indexer_score` | The builder asks for `localai.qsa.score` in place of the lightning indexer node of a prompt batch. |
| H15 | `localai_ext_cuda_qsa_kv_max` in `launch_fattn` (`fattn-common.cuh`), before the mask scan; its declarations after `#include "mma.cuh"` | Flash attention over row lists with a `localai.qsa.mask` that has the flag copies `KV_max` from the pick buffer and does not scan the mask. |
| H16 | `localai_ext_build_moe_down` in the expert lambda of `build_moe_ffn` (`llama-graph.cpp`), after the down `MUL_MAT_ID`; `localai_ext_moe_down_quantize` in the `MUL_MAT_ID` branch of `ggml_cuda_mul_mat_q` (`mmq.cu`), before the quantise of the gathered src1, and its declaration after `#include "mmid.cuh"` | The builder asks for `localai.moe.down` in place of the down product and the squared ReLU of a block without a gate. While the node runs its product, the quantise of the input applies the activation (`localai.moe.down`); for any other input the hook returns false and the upstream quantise runs. |

`ggml-ext/hooks/apply-hooks.sh` inserts the lines and `check-hooks.sh` checks that each is present once, next to
its anchor, and that the lines of `build_hc_mix` the node reproduces are unchanged; both
fail with the file and the anchor when a pin bump moves one. `ggml-ext/hooks/test-hooks.sh TREE` is the negative
test (a moved anchor, a missing hook line and a changed arithmetic line must fail). `prepare.sh` runs
`apply-hooks.sh` and `check-hooks.sh` for every build that has the patch series, and logs the skip for a build
without it (a fork tree).

Upstream invariants it relies on. Check them after a bump (`check-hooks.sh` tests the
symbols and the arithmetic lines of 1 and 3):

1. `GGML_OP_CUSTOM` with `fun == NULL` is dispatched by id, on the CPU in `ops.cpp` and on
   CUDA in `internal-ops.cu`, and `op_params` from `GGML_INTERNAL_OP_PARAMS` on are free.
2. `ggml_cuda_mul_mat_q` takes the q8_1 image of `src1` from `ctx.glue_q8` when
   `ctx.glue_src1 == src1` (0125). The prefill framework (0134) looks up its own image
   (`localai_pf_image_lookup`) before it uses `glue_q8`; that registry keys on graph tensors on the
   heap, and the adapter's stack tensor never matches a key. If 0134 changes the lookup, the adapter
   changes with it.
3. `quantize_mmq_q8_1`, `rms_norm_f32`, `ggml_scale` and `ggml_silu` keep their expressions.
4. `ggml_cuda_mul_mat` picks the MMQ path for the weight and the batch (`mul_mat_takes_mmq`
   in the adapter mirrors the checks).

Tests: `apply-hooks.sh --tests` puts `tests/localai-ext-test-cases.inc` into
`tests/test-backend-ops/` and includes it from `other.cpp` (the file layout since
llama.cpp #35075; run it after the diffs of `patches/tests/`). It adds `LOCALAI_HC_PRE` (against the CPU reference, NMSE) and
`LOCALAI_HC_PRE_EXACT` (the node and the upstream nodes in one graph, with a second reader
of the norm output so that 0097 leaves the upstream copy alone; every bit must be equal).
Cases: merged and split, 32 to 4096 tokens, Q8_0, Q5_0, Q5_K, Q4_K, Q6_K and IQ4_NL
weights, widths 512 to 8192, 2 and 4 streams, 256 and 512 low-rank rows.

### Public NVFP4 file (split layout), prompt of 4096 and 16384 tokens, switch off against auto

Measured on the series with the prefill framework (0134, 0135, 0139) in place. Three alternated rounds,
the first of three passes of each run dropped as warm-up, mean of the other two (tokens per second). `base`
is the build without the extension.

| Device | Prompt | base | switch off | switch on (auto) | Change |
|---|---|---|---|---|---|
| GB10 | 4096 | 2941 to 2956 | 2949 to 2951 | 3487 to 3529 | +18.2% to +19.6%, faster in every round |
| GB10 | 16384 | 2890 to 2904 | 2894 to 2904 | 3444 to 3486 | +18.6% to +20.4%, faster in every round |
| Thor | 4096 | 1562 to 1566 | 1563 to 1565 | 1648 to 1650 | +5.3% to +5.5%, faster in every round |
| Thor | 16384 | 1532 to 1535 | 1532 | 1613 to 1615 | +5.3% to +5.4%, faster in every round |

The same run with the prefill framework off (`LLAMA_LOCALAI_PREFILL_FUSION=0`, both builds) gives +18.0% to
+20.0% on GB10 and +5.2% to +5.5% on Thor: the node and the framework do not take from each other (the
framework itself adds about 0.5% on `base` here; the adapter's image is never one of its keys). The switch off run equals `base`
within noise on both devices. The logits of a 4096 token prompt (a hash of 64 rows of the logits) and the 32
greedy tokens after it are the same for `base`, switch off, auto, on, the prefill framework off, on GB10 and on
Thor. With the switch on the node runs 160 times in a 4096 token prompt (2 ubatches, 40 layers, 2 mixes), and
0 times with it off. `test-backend-ops` `LOCALAI_HC_PRE` (8 cases) and `LOCALAI_HC_PRE_EXACT` (38 cases) pass
on both devices, and so do `HC_NORM_MIX`, `HC_NORM_MIX_EXACT`, `HC_POST_NORM_EXACT`, `RMS_NORM`,
`PF_RMS_MUL_Q8`, `PF_RMS_MUL_Q8_EXACT`, `PF_SHEXP_TAIL` and `PF_SHEXP_TAIL_EXACT`.

### Why the public file gains more than the merged file

0097, 0116 and 0117 accept one matmul reader of the norm output, so none of them fires on
the split layout: the public file ran the whole chain as separate kernels. The node removes
those kernels. The `w_up` of the public file is Q8_0, so the 0117 gate kernel is the one that
runs there; the upstream matmul is the gate path only for other weight types (tested).

### Merged layout (APEX I-Balanced file), `LLAMA_LOCALAI_EXT_IMPL=hc.pre:new` against the old path

The logits hash and the greedy text are equal. The new node is slower on both devices, in every round. Thor: 1788 against
1883 tokens per second at 4096 tokens (-5.1%) and 1740 against 1834 at 16384 tokens (-5.1%).
GB10: 3134 to 3151 against 3251 to 3261 at 4096 tokens (-3.1% to -3.8%) and 3103 to 3134
against 3203 to 3210 at 16384 tokens (-2.2% to -3.3%). The cause (not traced) is that the node has no fused residual update with the next norm of
0116. So the merged layout keeps the old path unless `hc.pre:new` is set. It moves to the
node when the residual update (`hc.post`) is a node too.

### Not verified here

HIP and Metal run no node (syntax check of the CUDA file on HIP only). The CPU reference is
tested only through the NMSE case on the CUDA test run. CUDA graphs capture the node as one
kernel sequence; no test with `GGML_CUDA_GRAPHS` unset. Multi-GPU: the builder asks the device of the
layer and the scheduler asks the device of the weight buffer, so the two agree; a split of the layers over
GPUs of different architectures with the switch forced on (`=1`) is not tested. Bit-equality with the
matmul path was measured on GB10 and Jetson Thor. On other NVIDIA GPUs (`=1`) the file compiles for sm_80
and sm_86 and runs the same integer kernels, but equality with that arch's MMQ path was not measured.
A model with NVFP4 mix weights does not take the node (the builder gives its matmul a precision hint).
The node takes its working buffers (the q8_1 image, the raw and low-rank rows, and for a gate that is not
the kernel one an F32 buffer of `hc * n_embd * tokens`) from the CUDA pool at run time. They are not part of
the compute buffer that the memory fit estimates; they replace the norm output of the upstream graph,
which is of the same size or larger.

### The gate on the int8 tensor cores (`localai_ext_hc_gate_mma`)

Scope: `ggml-ext/cuda/localai-ext-hc.cu` (the kernel `localai_ext_hc_gate_pre_mma` and its choice), one
line in the adapter (`mma.cuh`, `has_int8_mma`), the switch in `ggml-ext/core/localai-ext-switches.h`, and
the second report row in the hook line of `localai-patch-report.cu`. No patch of the series changes.

What it does. The gate of the node is `MUL_MAT(w_up, silu(lo))` for a Q8_0 `w_up` of 256 columns: 8 blocks
of 32 values for each of the `4 * n_embd` weight rows, against the q8_1 image of the 256 low-rank values of
each token. The kernel of 0117 (`localai_ext_hc_gate_pre`) computes each block dot product with 8 `dp4a`
instructions per (row, token) and loads its 128 weight rows again for every 32 tokens. The tensor-core
kernel does one `mma.sync` m16n8k32 (s8, s8, s32) per block for 16 rows and 8 tokens, from a zero
accumulator, and keeps the 128 weight rows of a block of the grid in shared memory for up to 256 tokens
(8 steps of 32 tokens). A warp holds one group of 16 values of the row and one group of 8 tokens; a thread
holds 2 values, 2 tokens and the 4 streams, which is what the mix after the gate needs.

Why the bits are equal. An MMA of one Q8_0 block against one q8_1 block, from zero, is the int32 dot
product of the block, the same value as the 8 `dp4a` of the other kernel and as the MMA of the upstream MMQ
kernel (`ggml_cuda_mmq_vec_dot_q8_0_q8_1_mma`). The float part is the same expression in both kernels, in
the same block order: `sum += dot * d_w * d_y` for block 0 to 7, then the sigmoid, the stream
(`scale * x * w`) and the sum over the streams, copied from `localai_ext_hc_gate_pre`. Keep the two kernels
equal when one changes.

`LLAMA_LOCALAI_EXT_HC_GATE_MMA`, read once: `0` the dp4a kernel, `1` the tensor-core kernel on every NVIDIA
GPU whose build has an arch from Ampere (sm_80) on, unset the tensor-core kernel on Jetson Thor for a
batch of 1,024 tokens or more (`EXT_HCM_AUTO_MIN_T`) and the dp4a kernel for a smaller batch and on every
other GPU, GB10 included (the dp4a kernel measured faster on GB10, see below). The two kernels give the
same bits, so the choice for each device and batch changes no output. The report row gives the state of
the device (`on` on Thor, `off` on GB10), not of a batch. The model option `localai_ext_hc_gate_mma` writes it. A build for an older arch only (sm_75 and
below) compiles the kernel to no code and always takes the dp4a kernel; the report row says `not_used`
there. The switch does nothing when the node does not run (`localai_ext_hc_pre` off, a discrete GPU with the
switches unset, a gate weight that is not Q8_0 of 256 columns, the merged layout without `hc.pre:new`).
The gate kernel of 0117 for the merged layout (`localai-hc-norm.cu`) is not changed and stays on dp4a.
`LLAMA_LOCALAI_EXT_TRACE=1` prints `gate=kernel mma` for a run of the tensor-core kernel.

The kernel uses 48,640 bytes of static shared memory (the limit without an opt-in is 48 KiB): the weight
and input rows are 68 ints apart (64 + 4) so that the 8 rows of one tile load fall on 32 different banks,
and they are one `int4` array so that every row starts on 16 bytes (`ldmatrix`). It is launched with a
block of 32 x 8 threads because the tile helpers of `mma.cuh` take the lane from `threadIdx.x`.
`check-hooks.sh` tests the lines of `mma.cuh` it relies on (the A, B and C tile layouts, the two loads and
the instruction).

Tests: `LOCALAI_HC_PRE` and `LOCALAI_HC_PRE_EXACT` with `LLAMA_LOCALAI_EXT_HC_GATE_MMA=0` and `=1`
(test-backend-ops reads the switch once per process, so run it twice). The exact cases compare the node
with the upstream nodes, so each kernel is checked against the upstream matmul, not against the other
kernel. Added token counts around the step of 32 and the block of 256 tokens (63 to 289, 511, 513, 2047)
and 8192.

Measured on a Jetson Thor (sm_110a, CUDA 13.0), Qwen4 experimental Q8_0, one slot, prompts of 512, 4,096
and 16,384 tokens, 16 greedy tokens, 6 server starts for each side in turn, 2 requests for each cell and
start. Prompt time of the server, mean of 12 requests:

| prompt | dp4a gate | tensor-core gate | change |
|---|---|---|---|
| 512 | 519.2 ms | 523.0 ms | -0.7% |
| 4,096 | 2,536.0 ms (1,615 tok/s) | 2,469.9 ms (1,658 tok/s) | +2.7% |
| 16,384 | 10,274.5 ms (1,595 tok/s) | 10,003.3 ms (1,638 tok/s) | +2.7% |

At 4,096 and 16,384 tokens every request of the tensor-core side is faster than every request of the dp4a
side (the two ranges do not touch; the spread inside a side is 0.5% or less). At 512 tokens the result is
mixed: the second request of each start is 1.8% faster (509 against 518 ms), the first request is 3.2%
slower (537 against 521 ms), in all 6 starts. The kernel is not slower at that size (see the op times
below), so the cause of the slow first request is not known. For this reason the automatic mode keeps the
dp4a kernel below 1,024 tokens in a batch; the prompts of 4,096 and 16,384 tokens run batches of 2,048
tokens. The table compares `=0` with the tensor-core kernel for every batch (`=1`). Examine the 512-token
result before the limit is lowered.

The gate kernel with a sync around it, 4,096-token prompt on the Thor: 200 ms with dp4a and 133 ms with the
tensor cores, of a prompt time near 2,537 ms. Thus the gate kernel is about 8% of the prompt time and the
tensor cores remove one third of it. A run with the products removed (the output is then wrong) is 18%
faster than dp4a; that number is an upper limit for all work on this kernel and not a goal, because it also
removes the loads of the weights and of the input. The tensor-core kernel is now bound by those loads and
by the float part, not by the products.

Gate op alone on a Jetson AGX Orin (sm_87), minimum of 6 runs, in ms:

| tokens | dp4a | tensor cores | no products |
|---|---|---|---|
| 64 | 0.28 | 0.21 | 0.09 |
| 511 | 1.71 | 1.04 | 0.39 |
| 2,048 | 6.63 | 3.84 | 1.43 |
| 4,096 | 13.30 | 7.67 | 2.81 |

Exact results: on the Orin, `LOCALAI_HC_PRE` 8 of 8 and `LOCALAI_HC_PRE_EXACT` 68 of 68 with the switch
`0` and `1` (the tensor-core kernel ran in 56 of the exact cases); on the Thor, before the cases at 1,023,
1,024 and 1,025 tokens were added, 8 of 8 and 62 of 62 with the switch `0` and `1`. On the Thor the logits
file that `llama-perplexity --kl-divergence-base` writes (2 chunks of 4,096 tokens) has the same SHA-256
with the switch `0` and `1`, and the 16 greedy tokens of each request are the same text for the two sides
in all cells. The trace of one server run shows the tensor-core kernel in all 237 runs of the node.

Measured on a GB10 (sm_121a, GPU clock capped at 2,418 MHz, so the absolute times are above those of a
stock machine), same model and prompts, 3 server starts for each side in turn, 2 requests for each cell
and start. Prompt time of the server, mean of 6 requests:

| prompt | dp4a gate | tensor-core gate | change |
|---|---|---|---|
| 512 | 247.2 ms | 246.7 ms | +0.2% |
| 4,096 | 1,212.8 ms | 1,235.8 ms | -1.9% |
| 16,384 | 4,867.4 ms | 4,950.5 ms | -1.7% |

At 4,096 and 16,384 tokens every request of the dp4a side is faster than every request of the tensor-core
side. The gate kernel with a sync around it, summed over one run: 801 ms with dp4a, 995 ms with the tensor
cores. So on GB10 the dp4a kernel is the faster one and the automatic mode keeps it; the reason for the
difference from Thor is not known (the kernel was tuned on sm_87 and sm_110a only). `LOCALAI_HC_PRE` 8 of 8
and `LOCALAI_HC_PRE_EXACT` 68 of 68 on GB10 with the switch `0`, `1` and unset, and the greedy text of
each request is the same for the two sides.

Not measured: a discrete GPU. There the node `localai_ext_hc_pre` is off when the switches are unset, so
this kernel does not run and the path of today is kept. `=1` there is for measurement only.

### The pipelined gate kernel (`localai_ext_hc_gate_tile`)

Scope: the new files `ggml-ext/cuda/localai-ext-hc-gate-tile.cu` and `.cuh` (the kernel
`localai_ext_hc_gate_tile_kernel` and its choice), the switch in `ggml-ext/core/localai-ext-switches.h`, the
call in `localai_ext_hc_pre_run` (`localai-ext-hc.cu`), one include in the adapter (`cp-async.cuh`), the
declaration of the report state in `include/localai-ext.h`, and one report hook line. No patch of the series
changes. The idea of a gate and mix kernel that keeps its weight tile and streams the tokens through it, with the
next tokens loaded while the current ones are computed, comes from Basalt v0.11.0 (MIT, `gr_up_mix`); no code of
it is used.

What it does. The tensor-core kernel of `localai_ext_hc_gate_mma` keeps the 128 weight rows of a block of the grid
in shared memory for 256 tokens, but reads the q8_1 image of each step of 32 tokens, and in the mix the streams
`x` and their row scales, from global memory, and waits for them. The pipelined kernel copies the image, the 32
values of the 4 streams and the row scales of the next step into a second shared-memory buffer with `cp.async`
while the tensor cores work on the current step, so the step reads only shared memory. The weight rows come in
16-byte loads through a staging area (when the rows are 16-byte aligned; else in 2-byte loads, as before), the
scales of the weight blocks are stored so that a thread reads those of its two rows in four `float4` loads, and the
rows of `x` in shared memory are padded (132 floats, 136 halves per token) so that the four tokens a warp reads at
once fall in other banks. Dynamic shared memory: 94,720 bytes for F32 streams and 78,336 bytes for 16-bit streams
(`localai_ext_rows16`); a GPU with less shared memory per block keeps the other kernels.

Why the bits are equal. Each MMA is one Q8_0 block against one q8_1 block from a zero accumulator, as in the
kernel of `localai_ext_hc_gate_mma`. For each (stream, value, token) the float sum takes the blocks 0 to 7 in order
with the expression `sum += dot * d_w * d_y`; the sigmoid, the stream (`scale * x * w`) and the sum over the
streams follow in the order of `localai_ext_hc_gate_pre`. Only the place where the operands are read from changes.
Keep the three kernels equal when one changes.

`LLAMA_LOCALAI_EXT_HC_GATE_TILE`, read once: `0` the kernel that `localai_ext_hc_gate_mma` chooses, `1` the
pipelined kernel for every batch on every NVIDIA GPU whose build has an arch from Ampere (sm_80) on and that has
the shared memory, unset the pipelined kernel on Jetson Thor and GB10 for a batch of 256 tokens or more
(`EXT_HCT_AUTO_MIN_T`), and the other kernels for a smaller batch and on every other GPU. The discrete GPUs are not
measured, so they keep the other kernels when the switch is unset. The kernels give the same bits, so
the choice changes no output. The report row gives the state of the device (`on` on Thor and GB10, `off` on other NVIDIA
GPUs with int8 tensor cores, `not_used` elsewhere). The switch does nothing when the node does not run or its gate
is not the integer kernel (`localai_ext_hc_pre` off, a discrete GPU with the switches unset, a gate weight that is
not Q8_0 of 256 columns, other than 4 streams). `LLAMA_LOCALAI_EXT_TRACE=1` prints `gate=kernel tile` for a run of
the pipelined kernel.

Tests: `LOCALAI_HC_PRE`, `LOCALAI_HC_PRE_EXACT` and `LOCALAI_HC_PRE_ROWS16` with
`LLAMA_LOCALAI_EXT_HC_GATE_TILE=0` and `=1` (test-backend-ops reads the switch once per process, so run it twice).
The exact cases compare the node with the upstream nodes; the cases of 257 tokens and more check a step and a
segment that are not full. All pass on a Jetson Thor (sm_110a); with the switch at `1` the trace shows the
pipelined kernel in 56 of the 68 runs of the node in the exact cases and 10 of the 12 with 16-bit rows (the other
runs have a gate weight that the integer kernel does not take).

Measured on a Jetson Thor (sm_110a, CUDA 13.0), Qwen4-35B-A3B NVFP4 (the public file; `localai_ext_rows16` on, its
default there). The node alone (test-backend-ops perf, 2,048 tokens, 3 rounds): 1,579 us with the kernel of
`localai_ext_hc_gate_mma` and 1,417 us with the pipelined one for 16-bit streams (-10.3%), 1,736 us and 1,499 us for
F32 streams (-13.6%). The server, one slot, prompts of 512, 4,096 and 16,384 tokens, 16 greedy tokens, 2 server
starts for each side in turn, 2 requests for each cell and start; prompt time, mean of 4 requests:

| prompt | switch off | switch on | change |
|---|---|---|---|
| 512 | 500.7 ms | 485.9 ms | +3.1% |
| 4,096 | 2,317.7 ms | 2,292.0 ms | +1.1% |
| 16,384 | 9,330.0 ms | 9,232.5 ms | +1.1% |

Every request of the switch on is faster than every request of the switch off in the three cells. The logits of
the three prompts have the same hash with the switch on and off. NemoChonk Nano, which has no `localai.hc.pre`,
does not change (within 0.05%).

Measured on a GB10 (sm_121a, CUDA 13.0, SM clock capped near 2,190 MHz), the same model and method; the kernel of
`localai_ext_hc_gate_mma` is the dp4a one there. The node alone: 987 us and 828 us for 16-bit streams (-16.1%), 1,146
us and 1,135 us for F32 streams (-1.0%). The server:

| prompt | switch off | switch on | change |
|---|---|---|---|
| 512 | 239.3 ms | 236.4 ms | +1.2% |
| 4,096 | 1,146.4 ms | 1,121.1 ms | +2.3% |
| 16,384 | 4,577.1 ms | 4,469.0 ms | +2.4% |

At 4,096 and 16,384 tokens every request of the switch on is faster than every request of the switch off; at 512
tokens the ranges overlap and no request of the switch on is slower than the slowest of the switch off. The logits
of the three prompts have the same hash with the switch on and off, and test-backend-ops passes the exact cases.

### The stream update `localai.hc.post` and the 16-bit rows (`localai_ext_hc_post`, `localai_ext_rows16`)

Scope: `ggml-ext/` only (no patch of the series changes): the row format `ggml-ext/cuda/localai-ext-rows16.cuh`,
the kernels `ggml-ext/cuda/localai-ext-rows16.cu`, the CPU references `ggml-ext/cpu/localai-ext-cpu-rows16.cpp`,
the model builder part `ggml-ext/builder/localai-ext-rows16.cpp`, two switches in
`ggml-ext/core/localai-ext-switches.h`, two report rows, and hook lines in `src/models/qwen4exp.cpp` and
`src/models/nemochonk.cpp` (H4).

Two steps with two switches, because one of them keeps the bits and the other does not.

**`localai.hc.post` (exact).** The update of the hyper-connection streams after a block of qwen4exp is
`out = x * (2 * sigmoid(inject)) + residual` for each of the 4 streams. Upstream runs it as the fused node
`DSV4_HC_POST` with one thread for each output value. The extension node has the same expression in the same
order (the sigmoid is `1 / (1 + expf(-v))` as in the upstream kernel, then the scale, then one multiply and one
add that the compiler contracts in the two kernels alike), with one thread for four values of a row of `x`
and all streams: it reads `x` once for the 4 streams and uses 16-byte loads and stores. The output has the
bits of the upstream node: `LOCALAI_HC_POST_EXACT` compares the two bit by bit. The builder emits the node only
where the mix of that half layer is a `localai.hc.pre` node (the public NVFP4 split layout), for a batch of 32
tokens or more, with `fused_dsv4_hc_post` on.

`LLAMA_LOCALAI_EXT_HC_POST`, read once: `0` the upstream nodes, `1` the node on every NVIDIA GPU where
`localai.hc.pre` runs, unset the node on Jetson Thor only (measured below). The model option
`localai_ext_hc_post` writes it. `LLAMA_LOCALAI_EXT_TRACE=1` prints `hc.post fired` for each run.

**16-bit rows (numerics, automatic on the measured device).** A row tensor that one extension op writes and
another reads can be F32 or IEEE half precision. A kernel is a template on the element type of its rows and uses the loads and the
epilogue of `localai-ext-rows16.cuh` (`get`, `get4`, `put`, `put4`): with F32 they are the plain loads and
stores, with half they are the hardware conversions. The epilogue rounds to nearest and saturates at 65504
(the largest half), so a large value does not become an infinity. The format and the helpers know no model;
only the wiring is per architecture:

- qwen4exp: `localai.hc.post` writes the streams as half and `localai.hc.pre` (variant 1) and the next
  `localai.hc.post` read them. This needs `localai.hc.post`; with `LLAMA_LOCALAI_EXT_HC_POST=0` the switch does
  nothing for this model.
- nemochonk: `localai.sm.read` (the weighted sum of the streams in front of a sublayer, F32 out) and
  `localai.sm.write` (the mix of the streams plus the update of the sublayer). These two replace `MUL_MAT`
  and `ADD` nodes of upstream by one kernel each, with another order of the sums, so they belong to this
  switch also when their rows are F32.

Every upstream reader of the streams (the first layer input, the per-layer token embedding, the crop of the
last token, a control vector, the head) gets an F32 cast in front (`localai_ext_rows_f32`), which is no node
when the rows are F32. A 16-bit tensor is never an output of the graph; a node with F32 rows can be one (llama
marks the last streams as outputs after the backend took the node, and the kernel accepts that mark for F32). A graph where the backend does not take a node keeps the upstream nodes and F32 rows
(the builder asks the backend with a prototype node before it emits one).

`LLAMA_LOCALAI_EXT_ROWS16`, read once: `0` off (F32 rows; with `localai.hc.post` this is the output of the
upstream graph, bit for bit), unset or `1` on for Jetson Thor and NVIDIA GB10 (the devices where speed and output change are
measured; every other GPU keeps F32 rows also at `1`), `2` on for every NVIDIA GPU (measurement only, not
written by an option). The model option `localai_ext_rows16` writes `0` or `1`; the Maximum level of the
prompts row lists it. `LLAMA_LOCALAI_EXT_ROWS16_F32=1` is a development selector: the same nodes with F32 rows, to separate
the gain of the nodes from the gain of the bytes.

Why the output changes. Each stream value is rounded to 11 significant bits 80 times (qwen4exp) on its way
through the layers. Values above 65504 would saturate; the largest stream value seen on the two models is far
below that (the study of the rounding found no overflow). The KL numbers are below.

Tests (`test-backend-ops`, CUDA): `LOCALAI_HC_POST` (every pair of row types against the CPU reference,
token counts around the kernel block, saturation), `LOCALAI_HC_POST_EXACT` (F32 node against
`DSV4_HC_POST` and the sigmoid, bit by bit), `LOCALAI_HC_PRE_ROWS16` (the mix with half rows),
`LOCALAI_SM_READ` and `LOCALAI_SM_WRITE` (2 to 4 streams, every pair of row types), and the `_UP` cases
(the upstream nodes of the same graphs, as reference for the perf mode).

One node alone on a Jetson AGX Orin (sm_87), batch of 2,048 tokens, in ms:

| node | upstream | F32 rows | half in or out | half in and out |
|---|---|---|---|---|
| `localai.hc.pre` (qwen4exp mix) | - | 2.84 | 2.78 | - |
| `localai.hc.post` (qwen4exp update) | 1.47 | 0.79 | 0.61 | 0.45 |
| `localai.sm.read` (nemochonk) | - | 0.58 | 0.33 | - |
| `localai.sm.write` (nemochonk) | - | 1.09 | - | 0.53 |

So the mix alone does not gain from the smaller rows (it is bound by its integer products and its float part),
and half of the gain of the update is the kernel with four values per thread, which keeps the bits. That is why
the update is a step of its own. In a whole prompt the half rows gain more than these op times say, because the
streams are 4 times the size of an activation and leave the cache between the ops (see the GB10 numbers).

Measured on a Jetson Thor (sm_110a, CUDA 13.0), one slot, prompts of 4,096 and 16,384 tokens, 16 greedy
tokens, 4 server starts for each arm in turn, 2 requests for each cell and start. Prompt time of the server,
mean of 8 requests, and the change against the upstream nodes.

Qwen4-35B-A3B (public NVFP4 file):

| prompt | upstream nodes | `localai.hc.post`, F32 rows | 16-bit rows |
|---|---|---|---|
| 4,096 | 2,470.6 ms | 2,385.7 ms (+3.6%) | 2,320.4 ms (+6.5%) |
| 16,384 | 9,992.0 ms | 9,671.0 ms (+3.3%) | 9,399.6 ms (+6.3%) |

The 16-bit rows are 2.8% (4K) and 2.9% (16K) faster than the F32 node.

NemoChonk Nano (95B), where the F32 column is the stream nodes with F32 rows (the development selector):

| prompt | upstream nodes | stream nodes, F32 rows | 16-bit rows |
|---|---|---|---|
| 4,096 | 5,562.6 ms | 5,418.4 ms (+2.7%) | 5,325.8 ms (+4.4%) |
| 16,384 | 22,598.2 ms | 22,032.7 ms (+2.6%) | 21,654.8 ms (+4.4%) |

In every cell the ranges of the three arms do not touch: every request of an arm to the right is faster than
every request of the arm to its left.

Exactness of `localai.hc.post` with F32 rows, on the Thor: the log-probabilities (40 candidates, 8 steps) of
5 prompts of 512 to 16,384 tokens have the same hash for the build of the series before this change, for this
build with the node, and for this build with `LLAMA_LOCALAI_EXT_HC_POST=0`, on both models. The
`llama-perplexity --kl-divergence` statistics of the node against the upstream nodes are those of a second run
of the upstream nodes (mean KLD 0.000000 at 4K and 16K).

Change of the output with the 16-bit rows, on the Thor: `llama-perplexity --kl-divergence` on the wikitext-2
test text, 8 chunks of 4,096 and 4 chunks of 16,384 tokens, against the logits of the same build with F32 rows
and the upstream nodes. The budget column is the change that the series already accepts on this device for the
same text (a physical batch of 1,024 in place of 2,048 tokens).

| model, context | mean KLD | 99.9% KLD | same top token | budget: mean KLD, same top token |
|---|---|---|---|---|
| Qwen4-35B-A3B, 4K | 0.0199 (rounded 0.020) | 0.713 | 94.0% | 0.0209, 94.1% |
| Qwen4-35B-A3B, 16K | 0.0171 (rounded 0.017) | 0.543 | 94.8% | 0.0169, 94.9% |
| NemoChonk Nano, 4K | 0.0022 | 0.073 | 98.0% | 0.0021, 97.9% |
| NemoChonk Nano, 16K | 0.0020 | 0.050 | 98.1% | 0.0020, 98.1% |

NemoChonk Nano with the stream nodes and F32 rows: 0.0021 (4K) and 0.0020 (16K), so there the change is the
order of the sums of the nodes and the half rows add 0.0001 or less. Perplexity moves by 0.2% or less in every
cell, inside its error. No NaN.

Greedy replies on the Thor: 16 windows of the wikitext-2 test text as prompts of 3,808 and 16,000 tokens, 256 reply tokens,
compared with the reply of the same build with F32 rows and the upstream nodes. Number of leading tokens that are equal:

| model, prompt | 16-bit rows: mean, median | stream nodes with F32 rows: mean, median |
|---|---|---|
| Qwen4-35B-A3B, 4K | 27.3, 20 | 256, 256 (`localai.hc.post`, 16 of 16 replies identical) |
| Qwen4-35B-A3B, 16K | 19.0, 8 | see the note on CUDA graphs |
| NemoChonk Nano, 4K | 69.2, 22.5 | 57.4, 22 |
| NemoChonk Nano, 16K | 65.9, 44 | 40.7, 25 |

A second run of the upstream nodes gives 16 of 16 identical replies in every cell.

Note on CUDA graphs and prompts of 16,000 tokens (not a property of this change, found while it was measured).
With Qwen4-35B-A3B on the Thor, `llama-server` does not always give the same output for the same prompt of
16,000 tokens. This is so also with the build of the series before this change, and with this build and both
switches at `0`: sent 4 times to one server, a prompt gave one set of log-probabilities twice and then another
set twice (the first token of the reply already differs: in one prompt the 3 most likely tokens move by 0.04 to
0.13 in log-probability), and the second state reads the prompt 1.5% to 2% slower. `GGML_CUDA_DISABLE_GRAPHS=1`
removes it: 4 of 4 equal, and 8 of 8 greedy replies of 256 tokens equal between `localai.hc.post` and the upstream
nodes. The state changes with the time between requests, so two builds of different speed meet it at different
requests: in a run of 16 requests one after the other, `localai.hc.post` with F32 rows gave 10 of 16 replies
identical to the upstream nodes, and the 6 others were the requests in the second state. In a first pair of
servers that got the same requests in the same order, the node and the upstream nodes had equal hashes at every
position, in both states (2 windows, prompts of 1,664 to 16,384 tokens, a last batch that is not full included).
In a second pair one position differed, and there the upstream nodes differed from their own first run too. The Qwen4 16K row of the 16-bit rows contains
this effect too.

The default. The 16-bit rows are automatic (on when the variable is unset) on Jetson Thor and on NVIDIA GB10
because, on each of the two devices, on both models and at 4K and 16K, the change of the output is at the level
of a change the series already accepts on that device (the table above for the Thor, the tables below for
GB10), every request is faster, and no cell is slower. `LLAMA_LOCALAI_EXT_ROWS16=0` gives the F32 rows.

Measured on a GB10 (sm_121a, GPU clock capped at 2,418 MHz, so the absolute times are above those of a stock
machine), Qwen4-35B-A3B, 3 server starts for each arm in turn, 2 requests for each cell and start, the nodes
forced on (`LLAMA_LOCALAI_EXT_HC_POST=1`, `LLAMA_LOCALAI_EXT_ROWS16=2`). Mean of 6 requests:

| prompt | upstream nodes | `localai.hc.post`, F32 rows | 16-bit rows |
|---|---|---|---|
| 4,096 | 1,226.6 ms | 1,230.8 ms (-0.3%) | 1,151.6 ms (+6.5%) |
| 16,384 | 4,896.0 ms | 4,904.4 ms (-0.2%) | 4,584.8 ms (+6.8%) |

On GB10 the F32 node gains nothing (the ranges of the first two arms overlap), so `localai.hc.post` with F32
rows is not automatic there: with `LLAMA_LOCALAI_EXT_ROWS16=0` GB10 runs the upstream stream update, as before
this change. With the 16-bit rows the node runs, because it is the node that writes them.

GB10 with the defaults of the device, a second measurement (GPU clock 2,184 to 2,190 MHz under load, where the
device reports a maximum of 3,003 MHz: the clock is capped, so the absolute times are above those of a stock
machine). Two arms of one build, no other variable set: `LLAMA_LOCALAI_EXT_ROWS16=0` (what GB10 ran before this
change) and the 16-bit rows. Speed, 3 server starts for each arm in turn, 2 requests for each cell and start,
mean of 6 requests:

| model, prompt | F32 rows (`0`) | 16-bit rows | per round |
|---|---|---|---|
| Qwen4-35B-A3B, 4,096 | 1,228.0 ms | 1,155.0 ms (+6.3%) | +6.2%, +6.6%, +6.2% |
| Qwen4-35B-A3B, 16,384 | 4,901.2 ms | 4,605.3 ms (+6.4%) | +6.4%, +6.7%, +6.2% |
| NemoChonk Nano, 4K | 2,854.7 ms | 2,618.4 ms (+9.0%) | +9.3%, +9.1%, +8.7% |
| NemoChonk Nano, 16K | 11,431.0 ms | 10,459.7 ms (+9.3%) | +9.2%, +9.4%, +9.3% |

In every cell the ranges do not touch: every request with the 16-bit rows is faster than every request without.

Change of the output on GB10: `llama-perplexity --kl-divergence`, the text and the chunks of the Thor table,
against the logits of the arm at `0`. The budget is measured in the same job in the same way: the arm at `0`
with a physical batch of 1,024 in place of 2,048 tokens, the change that the series already accepts. Each
number is given with its standard error.

| model, context | 16-bit rows: mean KLD | 99.9% KLD | same top token | budget: mean KLD | 99.9% KLD | same top token |
|---|---|---|---|---|---|---|
| Qwen4-35B-A3B, 4K | 0.0711 ± 0.0015 (rounded 0.071) | 2.52 | 89.16% ± 0.24 (rounded 89.2%) | 0.0709 ± 0.0015 | 2.32 | 88.72% ± 0.25 |
| Qwen4-35B-A3B, 16K | 0.0597 ± 0.0009 (rounded 0.060) | 2.13 | 90.52% ± 0.16 (rounded 90.5%) | 0.0599 ± 0.0009 | 2.07 | 90.46% ± 0.16 |
| NemoChonk Nano, 4K | 0.0360 ± 0.0007 (rounded 0.036) | 1.05 | 92.41% ± 0.21 (rounded 92.4%) | 0.0370 ± 0.0008 | 1.15 | 92.47% ± 0.21 |
| NemoChonk Nano, 16K | 0.0321 ± 0.0005 (rounded 0.032) | 1.15 | 93.34% ± 0.14 (rounded 93.3%) | 0.0315 ± 0.0005 | 1.05 | 93.10% ± 0.14 |

A second run of the arm at `0` gives a mean KLD of 0.000000 and the same top token at 100.00% (Qwen4-35B-A3B)
and 99.99% (NemoChonk Nano), so the numbers are not run-to-run noise. No NaN. The 16-bit rows and the budget
are equal inside their standard errors in every cell, with either one ahead: the mean KLD is above the budget
by 0.0002 and 0.0006 in two cells and below it by 0.0003 and 0.0009 in the two others, and the same top token
is higher in three cells and 0.06 points lower in one. So the rule "at or under the budget", read by the
letter, is not met for the mean KLD in 2 of the 4 cells (0.0711 against 0.0709, 0.0321 against 0.0315) and for
the same top token in 1 (92.41% against 92.47%); each of these differences is inside the standard errors. This
is the relation that the Thor table shows, and on that ground GB10 is an automatic device. Both changes are larger on GB10 than on the Thor in absolute terms, the
budget included, so each device is compared with its own budget. A first short check on GB10 (2 chunks of
2,048 tokens) gave a mean KLD of 0.077; it had no budget arm and is replaced by this table.

Greedy replies on GB10: the prompts of the Thor table, CUDA graphs disabled in every arm
(`GGML_CUDA_DISABLE_GRAPHS=1`, see the note on CUDA graphs), compared with the reply of the arm at `0`. Number
of leading tokens that are equal, mean and median of 16 prompts:

| model, prompt | 16-bit rows | budget (batch of 1,024) | prompts where the 16-bit rows stay equal longer, shorter |
|---|---|---|---|
| Qwen4-35B-A3B, 4K | 11.9, 9 | 12.8, 8 | 5, 3 |
| Qwen4-35B-A3B, 16K | 17.2, 15 | 28.6, 9.5 (one reply of 256 identical) | 7, 5 |
| NemoChonk Nano, 4K | 30.2, 30 | 31.8, 17 | 4, 3 |
| NemoChonk Nano, 16K | 19.9, 11 | 31.9, 30.5 | 4, 6 |

A second run of the arm at `0` gives 16 of 16 identical replies in every cell. A greedy reply leaves the reply
of the arm at `0` after some tens of tokens with either change. The mean is 1 to 12 tokens lower with the 16-bit
rows, the median is higher in three cells and lower in one, and prompt by prompt the 16-bit rows stay equal
longer than the budget in 20 cases and shorter in 17: with 16 prompts for each cell the two are not apart.
Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switches unset both steps are off
there, and the rows also at `1` (the device test is Jetson Thor or GB10), so the upstream nodes and F32 rows are kept.
`LLAMA_LOCALAI_EXT_HC_POST=1` and `LLAMA_LOCALAI_EXT_ROWS16=2` run them there for a measurement, and only where
`localai.hc.pre` runs (`LLAMA_LOCALAI_EXT_HC_PRE=1` on a discrete GPU). To add a device, measure
it and add it to `localai_ext_hc_post_auto_device` or `localai_ext_rows16_auto_device`.

Not done: the activation rows of the expert path and of the dense layers stay F32. They are inputs and outputs
of upstream matmul kernels, which would need a half input and output path of their own.

## Rules for `localai.moe.fp4` (the routed experts on the FP4 tensor cores, `localai_ext_moe_fp4`)

Scope: `ggml-ext/cuda/localai-ext-moe-fp4.cu` (the node, the quantise kernels, the weight planes),
`ggml-ext/cuda/localai-ext-moe-fp4-tma.cuh` (the tensor-core kernel and the route sort, adapted from NInfer,
Apache-2.0, see `THIRD_PARTY_NOTICES.md` and `ggml-ext/cuda/localai-ext-moe-fp4.LICENSE`),
`ggml-ext/core/localai-ext-moe-layout.h`, the CPU reference `ggml-ext/cpu/localai-ext-cpu-moe.cpp`, the builder
`ggml-ext/builder/localai-ext-moe.cpp` and the hooks H7 and H8. No patch of the series changes.

What it replaces. For a prompt batch, `build_moe_ffn` makes three `MUL_MAT_ID` nodes (gate, up, down) with
the SiLU, the product and the weighted sum between them. The node does the same arithmetic in one pass:

1. Route: three small kernels count the tokens of each expert, give each expert a range of a packed
   assignment list and write the jobs (an expert and up to 128 of its tokens). No host round trip and no
   atomic counter: the place of an assignment in the list is its rank among the assignments of its expert,
   so the list is the same in every run.
2. Quantise the input once per token with the rule of the upstream quantiser (`quantize.cu`): a scale per
   column from the largest value and a search of 5 scale codes per block of 16 values.
3. Gate and up in one kernel: a producer warp loads weight codes, weight scales and activation codes with
   TMA into a ring of shared-memory stages, the consumer warps run `mma.sync` m16n8k64 on e2m1 codes with
   their scales. The epilogue computes `silu(gate) * up` and quantises it for the down product.
4. That intermediate quantiser is in the epilogue of the gate kernel. The four lanes that hold a block of 16
   values of a column search its scale code with the rule of step 2 (5 codes, least squared error). No
   block of the kernel sees a whole column, so the scale of a column is a power of two: each piece of 32
   values takes the smallest power of two that holds its largest value, and a pass over the scale bytes
   moves every piece to the largest exponent of its column (exact for a power of two; a block more than
   2^14 below the largest of its column loses digits, as with one scale from the start). One coefficient
   per assignment holds the routing weight, the column scale and the weight scale.
   `LLAMA_LOCALAI_EXT_MOE_FP4_FUSE=0` (measurement only) writes FP32 columns and quantises them in a pass
   of its own with the column scale of step 2.
5. Down: the same kernel, its epilogue adds `coefficient * sum` into the output row of the token. Where
   the feed-forward size is a multiple of 512 it takes a tile of 256 values per step whose tasks go over
   all the jobs for one tile of 64 output rows, then the next 64 rows: the part of the output that is
   written stays small. `LLAMA_LOCALAI_EXT_MOE_FP4_ROWS=0` (measurement only) keeps the first tile (128
   values per step, the tasks go over the rows of one job first). Both give the same bits.

The order of the adds. Several experts of a token add into one output row from different blocks, in an
order that is not fixed. Each term is first rounded to a multiple of a power of two chosen per token from a
bound of its terms (the bound times 2^-22). Sums of multiples of one step below 2^24 steps are exact in
FP32, so the sum does not depend on the order. `LOCALAI_MOE_FP4_SAME` checks equal bits of two nodes in one
graph, also with the routing and the input of a model (ids with a skewed distribution, input with a heavy
tail). In the model, 3 runs of 2 chunks of 4,096 tokens wrote the same file of logits (same hash; the
perplexity tool stores them as 16-bit values, and a change of the last digits of the node moves that
file, see the measurements). `LLAMA_LOCALAI_EXT_MOE_FP4_STEP_BITS` (measurement only, 8 to 22) sets the
exponent of the step. An earlier tree, whose route kernel took an atomic counter, wrote two different files in two runs:
the packed order of the assignments then changed between runs. Which step turned another packed order into
other bits was not isolated; the fixed order removes the difference.

Weight planes and memory. TMA needs rows whose stride is a multiple of 16 bytes; a GGUF NVFP4 row is a
list of 36-byte blocks, so the kernel cannot read it in place. The node builds, once per layer and on the
device, a plane of codes and a plane of scales for gate with up and for down, keyed by the data pointers
of the weights and freed with their buffer (H7). The GGUF tensors stay: every batch under 256 tokens and
every decode step uses them. Cost: 432 MiB per layer for 256 experts of 2048 x 512, 17,280 MiB (16.9 GiB)
for the 40 layers of Qwen4-35B-A3B (the used memory of the server process grew by 16,937 MiB). The builder
passes the free memory of the device and the number of layers. The first layer is taken only when the
planes of all the layers fit with 2 GiB to spare and, with the switch at `1`, need at most half of the free
memory; a later layer when its planes fit with 1 GiB to spare. A model gets the node in every layer or in
none. The memory estimate that runs before the load (the fit probe) does not count the planes.

Shapes. Nothing is compiled for one model: width and feed-forward size multiples of 256, 32 to 1024
experts in multiples of 32, top-k up to 64, three NVFP4 tensors, split SwiGLU, no bias, no LoRA on the
expert weights. An input scale tensor of the weights is accepted and not used, as in the CUDA matmuls of
the pin. Any other layer, a batch under 256 tokens (`LLAMA_LOCALAI_EXT_MOE_FP4_MIN_T`, for tuning) and
`GGML_CUDA_MMQ_PREC=q8` keep the upstream nodes. The kernel needs compute capability 12.0 or 12.1; a build
for another arch compiles it to nothing and the report row says `not_used`.

`LLAMA_LOCALAI_EXT_MOE_FP4`, read once: unset or `0` the upstream nodes, `1` the node on NVIDIA GB10 under
the memory rule above. Off by default because the output moves by more than the accepted change of a
default path (the figures below); the Maximum level of the prompt row of the model editor writes `1`.
Discrete GPUs (RTX 50 series, RTX PRO Blackwell) are not measured and keep the upstream nodes with `1`;
`2`, for measurement only, runs the node on every GPU with compute capability 12.0 or 12.1 where the
planes fit, without the half-of-memory rule.
The model option `localai_ext_moe_fp4` writes it. `LLAMA_LOCALAI_EXT_TRACE=1` prints one line per run and
the reason a layer did not take the node, `=2` the time of each stage with a sync around it.

### Measurements (GB10, clocks capped by the operator, so the absolute times are below a stock DGX Spark)

The GPU clock under load was 2190 MHz of 3003 MHz in every run below. The runs were made when the switch
values had another meaning: `1` in the tables is the node without the half-of-memory rule (`2` now), and
the memory cases ran with the rule (`1` now). The kernels are the same.

Qwen4-35B-A3B, public NVFP4 file, ubatch 2048, f16 KV cache, 2 alternated rounds, 2 passes each
(n = 4), time to read the prompt, median (min to max). The last column is the node with the first down
tile and the quantiser pass of its own (`_ROWS=0`, `_FUSE=0`):

| Prompt tokens | Switch `0` | Switch `1` | Change | First tile, own quantiser pass |
|---|---|---|---|---|
| 512 | 248.1 ms (245.9 to 256.0) | 228.0 ms (226.5 to 235.2) | -8.1% | 230.8 ms (228.7 to 231.8) |
| 2,048 | 625.9 ms (622.3 to 629.1) | 539.4 ms (527.5 to 545.1) | -13.8% | 569.1 ms (566.3 to 575.0) |
| 4,096 | 1220.9 ms (1214.5 to 1229.5) | 1046.2 ms (1035.0 to 1059.1) | -14.3% | 1110.0 ms (1105.6 to 1122.0) |
| 16,384 | 4887.1 ms (4883.1 to 4899.4) | 4177.4 ms (4138.5 to 4207.9) | -14.5% | 4449.7 ms (4417.0 to 4477.6) |

The node was faster than the upstream nodes in every pass of every round and cell (16 of
16). One node call for 2,048 tokens takes 2.45 to 2.55 ms in the model (route 0.04 to 0.14, input
quantiser 0.09, gate and up with the intermediate quantiser 1.48, scale pass 0.04, down 0.79 ms, timed
with a sync per stage; about 208 of 256 experts are active), 795 ms for the 312 calls of a prompt of
16,384 tokens. The prompt times give 2.2 ms less per call than the upstream nodes: the node is about 1.8
times as fast as the nodes it replaces.

The op alone (`test-backend-ops perf`, every expert active, ms per call):

| Tokens | Upstream nodes | Node | Node, own quantiser pass | Node, first down tile | Upstream / node |
|---|---|---|---|---|---|
| 512 | 2.99 | 2.23 | 2.33 | | 1.34 |
| 2,048 | 5.11 | 2.80 | 3.14 | 3.32 | 1.83 |
| 4,096 | 8.67 | 3.93 | 4.57 | 5.20 | 2.21 |
| 8,192 | 15.28 | 7.04 | 8.27 | 9.27 | 2.17 |
| 16,384 | 30.33 | 14.65 | 16.40 | 18.18 | 2.07 |

What bounds it. A call with 64 tokens takes 1.89 ms (gate 1.28, down 0.54): it reads the 375 MiB of the
222 active experts and computes next to nothing, which is 208 GB/s of the 273 GB/s the memory of the
machine can give. That stream of weights is 70% of a call with 2,048 tokens (2.70 ms: gate 1.57, down
0.84, input quantiser 0.21). Every ubatch reads all the weights of a layer again, so the cost per token
falls with the ubatch until the adds of the down kernel take over (16,384 tokens: 13.76 ms, of which
down 7.10, gate 4.59, input quantiser 1.74). The performance counters of the GPU could not be read on the
test machine (no permission for a profiler), so the bytes and the use of the tensor pipe are not
measured; the numbers above are stage times.

Ubatch. With `n_ubatch` 4096 a prompt of 16,384 tokens is read in 3897.4 ms with the node and 4668.9 ms
without (4,096 tokens: 972.3 and 1164.3 ms): 20% less than the upstream nodes at 2048. With 8192 it takes
4223.6 ms and with 16384 4691.1 ms: the rest of the engine gets slower (the upstream nodes: 4984.4 and
5305.6 ms). This entry does not change the ubatch; the prompt chunk (`localai_prompt_chunk`) takes 4096 by itself when the node is asked for on GB10 (rules for the prompt chunk).

Perplexity tool, wikitext-2 test, 8 chunks of 4,096 and 3 chunks of 16,384 tokens. The reference has 8-bit
activations in every quantised matmul (`GGML_CUDA_MMQ_PREC=q8`, the node off):

| Context | Compared | Mean KLD | Median KLD | Same top token | PPL |
|---|---|---|---|---|---|
| 4,096 | switch `0` against the reference | 0.053226 +- 0.001070 | 0.020687 | 90.749 +- 0.226% | 6.5723 (reference 6.5431) |
| 4,096 | switch `1` against the reference | 0.054145 +- 0.001155 | 0.020405 | 90.431 +- 0.230% | 6.5864 |
| 4,096 | switch `1` against switch `0` | 0.072061 +- 0.001532 | 0.027852 | 89.356 +- 0.241% | |
| 4,096 | `_FUSE=0` against switch `0` | 0.070642 +- 0.001515 | 0.026889 | 89.216 +- 0.242% | 6.5740 |
| 16,384 | switch `0` against the reference | 0.046939 +- 0.000863 | 0.017624 | 91.499 +- 0.178% | 5.8716 (reference 5.8525) |
| 16,384 | switch `1` against the reference | 0.046072 +- 0.000829 | 0.017707 | 91.596 +- 0.177% | 5.8649 |
| 16,384 | switch `1` against switch `0` | 0.061101 +- 0.001040 | 0.023157 | 90.392 +- 0.188% | |
| 16,384 | `_FUSE=0` against switch `0` | 0.061443 +- 0.001070 | 0.023263 | 90.306 +- 0.189% | 5.8853 |

The node is as close to the 8-bit reference as the upstream nodes (0.05 at both contexts for both, to two
digits; the differences are within the error of the mean). The two FP4 paths differ from each other by
0.072 and 0.061 (same top token at 89.4% and 90.4% of positions). The accepted change of a default path in this series is what a
change of the ubatch gives, 0.040 and 0.053 (rules for 0146); the node is above it, so it is off by default. The cause is
not a larger error of the node but the sensitivity of the model to the last digits of the expert output: on 2 chunks of 4,096
tokens, the node against itself with the quantiser pass of its own gives 0.072, the upstream nodes
against the node 0.074, and an earlier tree of the node against itself with a quantum of 2^-21 in place
of 2^-22 gave 0.072. Per layer the error is measured by `LOCALAI_MOE_FP4_ERR`
below. Switch `0` against itself: maximum KLD 0.000058 and 0.000067, and the node against itself 0.000056
(the files of logits are equal; the tool stores 16-bit values, which is where that maximum comes from).

Op tests on GB10 (`test-backend-ops`): `LOCALAI_MOE_FP4` 17/17 against the CPU reference, with the
quantiser in the gate kernel and with the pass of its own; `LOCALAI_MOE_FP4_SAME` 4/4;
`LOCALAI_MOE_FP4_ROWS` 6/6 (the two down tiles give the same bits); `LOCALAI_MOE_FP4_ERR` 4/4. The NMSE
against the unquantised value is 0.0240388 for the node and 0.0238874 for the upstream nodes (300 tokens,
ratio 1.0063), 1.0057 at 1,024 tokens and 1.0024 with the routing of a model (2,048 tokens: 0.0203539 and
0.0203049); with the quantiser pass of its own the ratio is 1.0000. On sm_87 the node is refused and the
upstream nodes run.

Memory at a real load. With 58,392 MiB free at the first prompt batch the 40 layers got their planes
(17,280 MiB) and the server used 16,937 MiB more than with switch `0`. With 36,967 MiB free the planes
still need less than half and were built. With 27,113 MiB free they need more than half (the rule asks
for 34,560 MiB): no layer got planes, the node did not run and the output was that of switch `0` (KLD
0.000000 on 2 chunks of 2,048 tokens).

Memory pressure, not explained. A third run of 3 rounds gave the times of the table in its first round.
During rounds 2 and 3 another process on the machine wrote about 137 GB to disk: the page cache grew to
53 to 77 GiB and the free memory with the node loaded fell to 3 to 22 GiB. The node then took 0.3 to 1.7 s
more per prompt (512 tokens: 1135.3 and 1146.4 ms), while the upstream nodes, with 17 GiB more free
memory, kept their times. This was not reproduced under control. Leave the switch off on a machine that
is short of free memory.

### Not verified, and what did not ship

- No discrete GPU with compute capability 12.0 was measured. The node stays off there unless the switch
  is `1`.
- NemoChonk was not measured.
- The weights are read once per ubatch and layer. An engine that reads them once per 8,192 tokens and
  keeps 8-bit activations with plain stores does the same span in less than half the time; the ubatch
  numbers above show what a longer ubatch gives here today.
- The second copy of the weights stays. The TMA kernel cannot read the 36-byte blocks of the file in
  place, and the decode kernels read only that layout.

## Rules for `localai.ffn.post` and `localai.moe.sum` (the end of the feed-forward block, `localai_ext_ffn_post`)

Scope: `ggml-ext/core/localai-ext-ffn-post.h` (the names, the flags, the switch, the constructors),
`ggml-ext/cuda/localai-ext-ffn-post.cu` (the kernels), the CPU references `ggml-ext/cpu/localai-ext-cpu-sum-post.cpp`,
the builder `ggml-ext/builder/localai-ext-ffn-post.cpp`, the test cases `ggml-ext/tests/localai-ext-ffn-post-cases.inc`
and the hooks H9 and H10. No patch of the series changes.

What it replaces. After the down product of the routed experts, a prompt batch of qwen4exp runs three steps, and
each writes a tensor that the next one reads once:

1. the weighted sum of the experts in `build_moe_ffn` (the `MUL`, `VIEW` and `ADD` nodes that the upstream
   `moe_weighted_reduction` kernel fuses): `sum = (x[0]*w[0]) + (x[1]*w[1]) + ...`;
2. the shared-expert tail of `build_layer_ffn` (`SIGMOID`, `MUL`, `ADD`, the family `shexp_tail` of 0139):
   `block = sum + shexp*sigmoid(g)`;
3. the stream update of `build_hc_combine` (`localai.hc.post`): `out[h] = block*(2*sigmoid(inject[h])) + residual[h]`.

`build_moe_ffn` returns a `localai.moe.sum` node in place of the nodes of step 1 (hook H9, before they enter the
graph). `build_hc_combine` then finds `block = ADD(sum, MUL(shexp, SIGMOID(g)))` and emits one `localai.ffn.post`
node in place of steps 2 and 3 (hook H10). When the sum is a `localai.moe.sum` node, `localai.ffn.post` reads its
inputs (the reduce form) and that node is not in the graph; when the sum is the output of `localai.moe.fp4`, it
reads that output (the sum form). The builder calls `localai_ext_build_hc_post` first and takes its decision (the
row type, the cast of the residual); a layer where `localai.hc.post` is not emitted keeps the upstream nodes, and
a layer where the device refuses `localai.ffn.post` keeps `localai.hc.post`.

Bytes per layer for a prompt batch of 2,048 tokens of Qwen4-35B-A3B (width 2,048, 8 experts, 4 streams in 16-bit
rows): the three steps move 285 MB, the reduce form 218 MB. With `localai.moe.fp4` the two steps move 134 MB, the
sum form 101 MB.

Exactness: EXACT. Each value is computed with the expressions of the upstream kernels in their order: the sum
as `moe_weighted_reduction` (the products of the first expert, then `sum += (x*scale)*w`), the tail with
`__fadd_rn(sum, __fmul_rn(shexp, s))` and `s = 1/(1 + expf(-g))` as 0139, the update as `localai.hc.post`
(16-bit rows rounded by the same writer). `LOCALAI_FFN_POST_EXACT` puts the node and the upstream nodes in one
graph, both forms, every pair of row types, 32 to 2,048 tokens and 2 to 15 experts, and requires the same bits;
`LOCALAI_MOE_SUM_EXACT` does the same for `localai.moe.sum`. The text of every prompt cell below is the same
with the switch at `0` and at `1`. `check-hooks.sh` checks the upstream lines of the three steps.

Switch: `LLAMA_LOCALAI_EXT_FFN_POST`, `localai_ext_ffn_post`. Unset: on for Jetson Thor and NVIDIA GB10
(`localai_ext_ffn_post_auto_device`). `1`: every NVIDIA GPU where `localai.hc.post` runs. `0`: the upstream nodes.

Measured. `test-backend-ops perf`, one layer of a batch of 2,048 tokens, 16-bit rows (the upstream nodes against
the node):

| device | reduce form | sum form |
|---|---|---|
| Jetson Thor | 1,155 to 886 us | 549 to 427 us |
| NVIDIA GB10 | 1,270 to 958 us | 612 to 458 us |

Prompt time of Qwen4-35B-A3B NVFP4, median of 2 rounds in alternated order, 2 requests per round, batch and
ubatch 2,048 (switch `0` against `1`):

| device, path | 512 | 4,096 | 16,384 |
|---|---|---|---|
| Jetson Thor, default path (reduce form) | 502.8 to 500.0 ms (-0.56%) | 2,316.9 to 2,295.8 ms (-0.91%) | 9,335.9 to 9,245.9 ms (-0.96%) |
| NVIDIA GB10, default path (reduce form) | 238.8 to 237.0 ms (-0.75%) | 1,154.3 to 1,133.0 ms (-1.85%) | 4,597.3 to 4,493.4 ms (-2.26%) |
| NVIDIA GB10, with `localai_ext_moe_fp4` (sum form) | 218.6 to 218.4 ms (-0.09%) | 973.9 to 960.7 ms (-1.35%) | 3,870.3 to 3,811.1 ms (-1.53%) |

At 4K and 16K the ranges of the two arms do not overlap on Jetson Thor.
The same holds on NVIDIA GB10 on both paths (SM clock at its cap of about 2,190 MHz during the rounds). At 512 tokens the ranges overlap on both devices.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switch unset the node is off there, and
`localai.hc.post` itself is not emitted there with its switches unset, so the upstream graph is kept. To add a
device, measure it and add it to `localai_ext_ffn_post_auto_device`.

Not done: the shared expert is still its own matmul chain (Q8_0 weights in the public file), and the weights of
the routed experts are still read once per ubatch and layer; the expert phase of a 16K prompt is mostly that
weight traffic.

## Rules for `localai.moe.few` (the routed experts of a short step, `localai_ext_moe_few`)

Scope: `ggml-ext/core/localai-ext-moe-few.h` (the name, the flags, the switch, the constructor),
`ggml-ext/cuda/localai-ext-moe-few.cu` (the kernels), the CPU reference `ggml-ext/cpu/localai-ext-cpu-moe-few.cpp`,
the builder `localai_ext_build_moe_few` in `ggml-ext/builder/localai-ext-moe.cpp` (called first in hook H8), the test
cases in `ggml-ext/tests/localai-ext-test-cases.inc` and one entry in the report line of hook H5. No patch of the
series changes.

Idea: one kernel that reads the rows of an expert once for all the tokens of a short step that use it, with the
conversion of the activations in it, comes from Basalt (MIT, https://github.com/jesdga95/basalt, v0.11.0, its
few-token expert path). An idea only, no code of it. Basalt uses 16-bit activations and tensor cores; this node keeps
the Q8_1 activations and the integer dot products of the upstream mat-vec, so it keeps the bits.

What it replaces. For a step of 1 to 8 tokens of a layer whose routed experts are NVFP4 with their scales (the public
NVFP4 file of Qwen4-35B-A3B), the upstream CUDA graph of the experts is five kernels: the input to Q8_1, the
gate/up/SwiGLU mat-vec (`mul_mat_vec_q` with the fused gate for one token, `mul_mat_vec_q_moe` for 2 to 8 tokens),
the hidden values to Q8_1, the down mat-vec with the scale, and the weighted sum (`moe_weighted_reduction`). The node
is three kernels:

1. a prologue: the input of every token to Q8_1, and in its first block the list of the distinct experts of the step
   and of the slots of each (shared-memory atomics; the order does not change a value);
2. gate_up: a CUDA block takes 8 hidden rows of one distinct expert; each lane decodes its NVFP4 weights once (the
   table lookups and the scales of `vec_dot_nvfp4_q8_1`) and computes the row for every slot of that expert with only
   the integer dot products; the last block of a group of 32 rows converts the hidden values of each slot to Q8_1;
3. down: a half warp per row of the result (a hidden row of 512 values is 8 NVFP4 blocks); for each distinct expert
   it decodes the weights once and computes the products of its slots, then adds the products of a token in slot
   order with the router weights.

The kernels are launched with programmatic dependent launch; down reads the list of the experts and starts the L2
reads of its weight rows before it waits for gate_up (gate_up triggers the launch of down only after its own wait for
the prologue, so the list is complete).

Exactness: EXACT. Each value has the expressions of the upstream kernels for one token in their order: the lane
order of the one-warp mat-vec (0149, which has the bits of the upstream geometry for rows of up to 2,048 values), the
sum of each loop trip of `vec_dot_nvfp4_q8_1` from zero and the butterfly of `warp_reduce_sum`, the epilogue of the
mat-vec (scale, a zero bias, SiLU of the gate), `quantize_q8_1` for both conversions, and the expressions of
`moe_weighted_reduction`. A half warp of the down kernel holds what lanes 0 to 15 of the upstream warp hold; the upper
lanes hold `+0.0f`, so the first step of the butterfly is `x + 0.0f`. For 2 to 8 tokens `mul_mat_vec_q_moe` has the
same lane order, so the node has the bits of the upstream graph there too, and a token has the same bits in a step of
1 token and in a verification step. From 9 tokens the upstream graph takes MMQ, which adds in another order; the node
would change those bits and was not faster there (Jetson Thor, 16 tokens: 0.9% faster), so the builder keeps the
upstream nodes from 9 tokens on (`LOCALAI_EXT_MOE_FEW_MAX_BUILD_TOKENS`). Tests: `LOCALAI_MOE_FEW_EXACT` puts the node
and the upstream nodes in one graph (1, 2, 4 and 8 tokens, shared and spread experts, skipped slots, three shapes) and
requires the same bits; `LOCALAI_MOE_FEW_ROWS` requires that a step of T tokens (2 to 16) has the bits of T steps of
one token; `LOCALAI_MOE_FEW` compares the node with the CPU reference. All pass on Jetson Thor (sm_110a) and NVIDIA
GB10 (sm_121a). On the model, the hash of the logits of the one-token reference and the greedy tokens are the same with
the switch at `0` and at `1`, and the mean KL and the top token of each verification row are the same, on both devices.

The builder keeps the upstream nodes for: a layer that is not plain (bias, merged gate_up, clamp, expert norm, MoE
cache), an activation that is not SwiGLU, weights that are not NVFP4, partial scales, more than 15 experts per token
(the bound of the upstream fusion of the weighted sum), rows longer than 2,048 values or not a multiple of 64, an
adapter, a Hadamard fold, a precision hint for the activations, an architecture whose down product rescales its
activations (`llm_arch_mmid_down_bf16`), a CPU layer and a device that refuses the node. The node is generic in the
model family through its parameters (the activation, the shapes); a family with another activation adds it to the
parameters and to the kernels.

Switch: `LLAMA_LOCALAI_EXT_MOE_FEW`, `localai_ext_moe_few`. Unset: on for Jetson Thor
(`localai_ext_moe_few_auto_device`). `1`: every NVIDIA GPU. `0`: the upstream nodes.

Measured. Qwen4-35B-A3B NVFP4, a harness that decodes a prompt and then runs verification steps of W tokens (the
greedy continuation, 4 prompts, 48 steps per W and prompt on Jetson Thor in 2 rounds, 128 steps in 3 rounds on NVIDIA
GB10), median time of a step, switch `0` against `1`. The 16-token column is a control: both arms run the upstream
nodes there, so its difference is the noise of the run.

| device, run | 1 token | 2 tokens | 4 tokens | 8 tokens | 16 tokens (control) |
|---|---|---|---|---|---|
| Jetson Thor, run 1 | 20.38 to 19.06 ms (6.9% faster) | 23.30 to 22.93 ms (1.6%) | 35.96 to 34.36 ms (4.7%) | 49.26 to 42.66 ms (15.5%) | before the 8-token cap |
| Jetson Thor, run 2 (programmatic launch) | 21.32 to 18.67 ms (14.2%) | 25.27 to 22.40 ms (12.8%) | 37.18 to 33.77 ms (10.1%) | 50.85 to 42.49 ms (19.7%) | 61.44 to 59.15 ms (3.9%) |
| NVIDIA GB10 (programmatic launch) | 16.63 to 16.45 ms (1.1%) | 19.77 to 19.66 ms (0.5%) | 23.88 to 23.88 ms (0.0%) | 29.92 to 29.57 ms (1.2%) | 39.37 to 39.13 ms (0.6%) |

On Jetson Thor the step is faster with every token count in both runs; run 2 has a slow control, so its gains are
about 4 points too high, and run 1 (without the programmatic launch, which made the node about 1% to 2% faster again)
is the lower bound. On NVIDIA GB10 (SM clock at its cap of about 2,190 MHz) the gains are inside the noise of the
control, so the switch stays off there when unset. The text is the same with the switch at `0` and at `1` on both
devices (hash of the one-token logits, greedy tokens, mean KL and top token of every verification row).

Kernel time of the routed experts per layer and step on Jetson Thor (CUDA graphs traced per node, run 1), upstream
gate/up + down against the node's gate_up + down (the conversions to Q8_1 and the weighted sum are not counted):

| tokens | upstream | node | byte floor (distinct experts x 1.77 MB at 273 GB/s) |
|---|---|---|---|
| 1 | 58.3 + 79.3 = 137.6 us | 57.0 + 46.2 = 103.2 us | 8 experts, 52 us |
| 2 | 101.6 + 87.1 = 188.7 us | 98.0 + 79.7 = 177.7 us | 12.6 experts, 82 us |
| 4 | 160.5 + 171.4 = 331.9 us | 153.5 + 128.3 = 281.8 us | 19.7 experts, 128 us |
| 8 | 285.6 + 342.1 = 627.7 us | 257.8 + 206.7 = 464.5 us | 30.4 experts, 197 us |

Kernels per decoded token: 2,333 to 2,253 (two fewer per MoE layer); per verification step of 2 to 8 tokens: 2,454
to 2,374.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switch unset the node is off there, so the
upstream graph is kept. To add a device, measure it and add it to `localai_ext_moe_few_auto_device`.

Not done: on Jetson Thor the node is at about twice the byte floor at 1 token. On NVIDIA GB10 both kernels of the
node take about the time of the upstream ones (gate/up 48.4 against 49.7 us at 1 token, down 29.8 against 30.4 us),
gate/up at about 80% and down at about 65% of a 245 GB/s read of the distinct experts, so the node is not faster there.

## Rules for `localai.hc.few` (the hyper-connection mix of a short step, `localai_ext_hc_few`)

Scope: `ggml-ext/core/localai-ext-hc-few.h` (the name, the switch, the constructor, which shares the sources, the
parameters and the packed result of `localai.hc.pre` through `localai_ext_hc_mix_new`), `ggml-ext/cuda/localai-ext-hc-few.cu`
(the kernels), the CPU reference of `localai.hc.pre` (the same function, a second table entry), the builder
`localai_ext_build_hc_few` in `ggml-ext/builder/localai-ext-hc.cpp` (called by `localai_ext_build_hc_pre` for a batch of
fewer than 32 tokens, hook H3), five helpers of the adapter (`mul_mat_path`, `mul_mat_image_bytes`,
`mul_mat_image_quantize`, `mul_mat_image_run`, `mul_mat_plain`), one hook line in `mmq-few.cu` (H11), the test cases in
`ggml-ext/tests/localai-ext-test-cases.inc` and one entry in the report line of hook H5. No patch of the series changes.

Idea: one quantised image of the input for every projection that reads it, and the gate and the stream mix in the
epilogue of the gate product, come from Basalt (MIT, https://github.com/jesdga95/basalt, v0.11.0, its fused
hyper-connection path). An idea only, no code of it. Basalt computes the mix with its own kernels and 16-bit values;
this node keeps the upstream kernels and their arithmetic, so it keeps the bits.

What it replaces. For a step of 1 to 16 tokens, the upstream CUDA graph of one mix of the split layout is eleven
kernels: the fused `RMS_NORM` and `MUL`, `quantize_q8_1` (or the few-row MMQ quantiser) and the matmul of `hc_down`,
`SCALE`, `SILU`, the quantiser and the matmul of `hc_up`, `DSV4_HC_PRE` with the sigmoid gate, the quantiser and the
matmul of `hc_inject`, and `SCALE`. Qwen4-35B-A3B has 81 mixes per step. The node is:

1. the norm kernel (the float4 path of `rms_norm_f32` with the `MUL`, the block size `rms_norm_f32_dispatch` picks for the
   row); where the down and inject matmuls take the mat-vec, the same kernel writes their q8_1 rows (the expressions of the
   q8_1 conversion of `[TAG_CONVERT_SCRATCH]` in `norm.cu`, which has the bits of `quantize_q8_1`);
2. where they take few-row MMQ (Q8_0 weights): `quantize_mmq_few_q8_1`, once;
3. the upstream matmul of `hc_down` and of `hc_inject` on that one image: the mat-vec through the convert scratch of its
   src1 (the path a fused norm uses), few-row MMQ through the glue fields of 0125 (hook H11);
4. up to 8 tokens, for a Q8_0 `hc_up` of 256 columns and 4 streams where the upstream matmul is the mat-vec: one gate kernel
   (8 warps, one value of the stream row per warp) that computes `SCALE` and `SILU` of the low-rank rows, their q8_1
   blocks, the dot products of `hc_up` with the lane order of the mat-vec (the term of lane l is block l/4, ints 2(l%4)
   and 2(l%4)+1, added to zero, then the XOR butterfly of `warp_reduce_sum`; for 256 columns the other warps of the
   upstream block have no work and add zeros), the sigmoid and the mean of `DSV4_HC_PRE`, and the `SCALE` of the inject
   rows. The gate never goes to memory. Otherwise: one kernel for the two `SCALE`s and the `SILU`, the upstream matmul of
   `hc_up` (mat-vec, few-row MMQ or MMQ, as `ggml_cuda_mul_mat` picks it) and one kernel for `DSV4_HC_PRE`.

So a mix is four kernels up to 8 tokens with the mat-vec, five with few-row MMQ, and six from 9 tokens on.

Exactness: EXACT. The matmul kernels of `hc_down`, `hc_inject` and (above 8 tokens) `hc_up` are the upstream kernels; the
other values have the expressions of the upstream kernels they stand for, in the same order. The output has the bits of
the upstream nodes at every width from 1 to 16 tokens. A token does not have the same bits in a step of 1 token and in a
verification step, as in the upstream graph (the mat-vec and few-row MMQ add in different orders); the node changes
none of that. Tests: `LOCALAI_HC_FEW_EXACT` puts the node and the upstream nodes in one graph and requires the same bits
(1 to 16 tokens with the shapes of the model; 1, 4 and 9 tokens with 512, 1024 and 4096 wide streams, 2 streams, 512
low-rank rows, and Q5_K and Q6_K `hc_up` weights, which take the upstream gate path); `LOCALAI_HC_FEW` compares the node
with the CPU reference (1 to 16 tokens). All pass on Jetson Thor (sm_110a) and NVIDIA GB10 (sm_121a). On the model, the
hash of the logits of the one-token reference, the greedy tokens and the hash of the logits of every verification row
at every width are the same with the switch at `0` and at `1`, on both devices.

The builder keeps the upstream nodes for: the merged layout, 16-bit rows, more than 16 tokens (a prompt batch of 32 tokens
or more takes `localai.hc.pre`), a context without the fused hyper-connection op, an adapter, a Hadamard fold, a scale or
a precision hint on a weight, an NVFP4 weight, a CPU layer, and a device that refuses the node. The device refuses it
when the matmuls of `hc_down` and `hc_inject` would not take the same kernel, when that kernel is neither the mat-vec nor
few-row MMQ of Q8_0, or when `hc_up` would take a kernel the adapter does not run (cuBLAS, the float kernels).

Switch: `LLAMA_LOCALAI_EXT_HC_FEW`, `localai_ext_hc_few`. Unset: on for NVIDIA GB10 and Jetson Thor
(`localai_ext_hc_few_auto_device`). `1`: every NVIDIA GPU. `0`: the upstream nodes.

Measured. Qwen4-35B-A3B NVFP4, the harness that decodes a prompt and then runs verification steps of W tokens (the
greedy continuation, 4 prompts; 96 steps per W and prompt in 3 rounds on Jetson Thor, 128 steps in 3 rounds on NVIDIA
GB10 with the SM clock at its cap of 2,190 MHz), mean over the prompts of the median time of a step, switch `0`
against `1`. On GB10 the first prompt of the switch-off pass was slow at every width (a warm-up of the job, the clock was
at its cap), so the GB10 row is the mean of the other three prompts.

| device | 1 token | 2 tokens | 4 tokens | 8 tokens | 16 tokens |
|---|---|---|---|---|---|
| Jetson Thor | 18.67 to 18.22 ms (2.4% faster) | 22.03 to 21.32 ms (3.2%) | 32.59 to 29.00 ms (11.0%) | 41.90 to 40.95 ms (2.3%) | 57.57 to 57.27 ms (0.5%) |
| NVIDIA GB10 | 16.62 to 16.14 ms (2.9% faster) | 19.71 to 18.85 ms (4.4%) | 23.61 to 22.97 ms (2.7%) | 29.78 to 29.21 ms (1.9%) | 38.69 to 38.69 ms (0.0%) |

Jetson Thor at 3 and 9 tokens: 25.38 to 24.56 ms (3.2% faster) and 45.15 to 44.98 ms (0.4%). From 9 tokens the gate takes
the upstream matmul, so the node saves only the second quantiser and the small kernels there.

Kernels per step on NVIDIA GB10 (CUDA graphs traced per node, one prompt): 2,333 to 1,852 for one token, 2,454 to 1,973
for 2 tokens, 2,494 to 2,093 for 4 and 8 tokens, 2,655 to 2,494 for 16 tokens.

Served (NVIDIA GB10, the grpc-server with 8 slots and MTP drafting as LocalAI sets it by default, 256 greedy tokens per request, 2 bursts in each of 2 rounds per arm, SM clock 2,190 MHz): 1 stream 112.0 to 114.2 tok/s per stream (2.0% faster, every burst faster), 4 streams 187.1 to 188.5 tok/s in all (0.7% faster), 8 streams 204.3 to 208.2 tok/s in all (1.9% faster; one of four bursts 0.9% slower). The text of one stream is the same with the switch off and on; with 4 or 8 streams the text of some streams changes from one burst to the next with the switch off too (the batches the server forms differ), so it is not a measure of the node.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switch unset the node is off there, so the
upstream graph is kept. To add a device, measure it and add it to `localai_ext_hc_few_auto_device`.

The pair (`localai_ext_hc_few_pair`, patch 0341). Where `hc_down` and `hc_inject` take few-row MMQ, one launch of
`ggml_cuda_mul_mat_q_few_pair` runs both on the one image: the 16 blocks of the 256 down rows and one block of the 4
inject rows, which used to be a launch of its own (one block, 35 KB, about 6 us, 80 a step) while the down launch left
most SMs idle. The node writes the down rows and then the inject rows of each token to one buffer (column stride 260), and
the gate, scale and SiLU kernels read it with that stride. A block has the rows of one matrix; the tile of a row does not
depend on the number of rows in the launch (32-row tiles start at 2 x the SMs x 16 rows, the dense flags of 0155 only
prefetch), so each row has the bits of the launch of its own weight. The mat-vec widths keep two launches. Switch:
`LLAMA_LOCALAI_EXT_HC_FEW_PAIR`, `localai_ext_hc_few_pair`; unset: on for NVIDIA GPUs that share memory with the CPU, at
compute capability 11.0 or newer (`localai_dev::auto_ext_hc_few_pair` in `device_rules.h`, asked by
`localai_ext_hc_few_pair_on`), `1` every NVIDIA GPU that runs the node, `0` two launches. Until the second Thor
measurement below it was on for GB10 only.

Measured (the same harness, `localai.hc.few` on, switch of the pair `0` against `1`; the op tests above pass with the
pair on both devices, and the hashes of every row at every width are the same with the pair off and on):

| device | 1 token | 2 tokens | 4 tokens | 8 tokens | 16 tokens |
|---|---|---|---|---|---|
| NVIDIA GB10 (SM 2,190 MHz) | 16.17 to 16.16 ms (same) | 18.89 to 18.91 ms (same) | 22.97 to 22.60 ms (1.6% faster) | 29.58 to 29.09 ms (1.7%) | 39.04 to 38.45 ms (1.5%) |
| Jetson Thor | 18.19 to 18.21 ms (same) | 21.33 to 21.35 ms (same) | 27.00 to 27.24 ms (0.9% slower) | 40.82 to 40.38 ms (1.1% faster) | 57.01 to 56.67 ms (0.6%) |

On GB10 every prompt was faster at 4, 8 and 16 tokens. On Thor 9 tokens went from 45.03 to 44.23 ms (1.8% faster); at 4
tokens three of four prompts were 1.7% to 1.8% faster and one was 8.6% slower, the same one-prompt outlier as in the
first Thor run of the node. Kernels per step on GB10: 2,093 to 2,013 at 4 and 8 tokens, 2,494 to 2,414 at 16.

Measured again on Jetson Thor, after `localai_ext_hc_few_tr` (the gate kernel with its sums reduced together) became
Automatic there. The same harness, Automatic for every other switch, the pair unset (off on Thor then) against `1`. Two
prompts (a document and a conversation), two jobs, one pass of each arm per job: 48 steps per width and prompt in the
first job, 96 in the second. Steps of S sequences with one token each run all S replies in one batch. Median time of a
step; nvidia-smi reports no SM clock on Thor.

| cell | first job | second job |
|---|---|---|
| 4 tokens, document | 30.84 to 29.97 ms (2.8% faster) | 26.44 to 25.75 ms (2.6% faster) |
| 4 tokens, conversation | 30.58 to 29.82 ms (2.5% faster) | 26.20 to 25.61 ms (2.3% faster) |
| 16 tokens, document | 60.64 to 59.88 ms (1.3% faster) | not run |
| 16 tokens, conversation | 57.90 to 57.37 ms (0.9% faster) | not run |
| 4 replies of 1 token | 30.08 to 29.36 ms (2.4% faster) | 29.87 to 29.38 ms (1.6% faster) |
| 8 replies of 1 token | not run | 43.09 to 42.63 ms (1.1% faster) |

Every cell was faster, and the hash of the logits of every row was the same with the pair off and on at every width.
The one-prompt outlier of the first measurement did not come back in these two prompts; the two other prompts of that
measurement were not run again. So Automatic now admits Jetson Thor. Discrete GPUs: not measured, outside the rule.

Served (NVIDIA GB10, the same grpc-server setup as above, `localai.hc.few` on, the pair off against on): 1 stream 113.4 to 114.2 tok/s per stream (0.7% faster, every burst faster), 4 streams 187.2 to 188.4 tok/s in all (0.6% faster, one of four bursts 0.1% slower), 8 streams 205.7 to 207.1 tok/s in all (0.7% faster, one of four bursts 2.6% slower).

Not done: above 8 tokens the gate still goes to memory, and the mat-vec widths (1 and 2 tokens) keep two launches:
there the block shape of the mat-vec of each weight follows its row count (Jetson Thor, patch 0026), so one launch would
need a kernel of its own.

## Rules for `localai.gdn` (the prompt chain of a gated delta net layer, `localai_ext_gdn`)

Scope: `ggml-ext/core/localai-ext-gdn.h` (the name, the switch, the constructor), `ggml-ext/cuda/localai-ext-gdn.cu` (the
checks, the device choice and the launch), the CPU reference `ggml-ext/cpu/localai-ext-cpu-gdn.cpp`, the builder
`localai_ext_build_gdn` in `ggml-ext/builder/localai-ext-gdn.cpp` (hook H12 in `build_layer_attn_linear` of qwen4exp), three
includes of the adapter (`localai-gdn-mma.cuh`, `localai-gdn-ninfer.cuh`, `localai-ssm-conv-policy.cuh`), the test cases in
`ggml-ext/tests/localai-ext-gdn-cases.inc` and one entry in the report line of hook H5. The kernels are in 0128
(`chain_prepare_kernel` and `localai_gdn_ninfer_chain_launch` in `localai-gdn-ninfer.cu`), next to the kernels they share
code with; the chain changes nothing of the paths of 0128 and 0320.

Idea: the convolution, the norm of q and k and the prepare packets of a gated delta net layer in one kernel, with no F32
rows between them, come from Basalt (MIT, https://github.com/jesdga95/basalt, v0.11.0, its prompt kernels for GDN
layers). An idea only, no code of it. Basalt computes the chain from 16-bit rows with its own arithmetic; this node keeps
the arithmetic of the kernels of the series, so it keeps the bits.

What it replaces. For a prompt batch of a GDN layer of Qwen4 the CUDA graph runs, after the qkvz projection: the
convolution with its window and store (`CONCAT`, the store `CPY`, `SSM_CONV` and `SILU`, fused by 0109), the two L2
norms of q and k (`RMS_NORM` with `SCALE`, one kernel each) and `GATED_DELTA_NET` (the prepare kernel and the recurrence
of 0128), then the copy of the new state into its cell. That is five kernels that write the F32 output of the
convolution (32 KB per token), the normalised q and k (16 KB) and the state twice. The node is two kernels:

1. `chain_prepare_kernel`, one block per q/k head, chunk of 16 tokens and sequence: it reads the raw rows of the chunk and
   the three before it (the window from the state for the first chunk) of the q head, the k head and the two value heads
   of that q/k head, computes the convolution and the SiLU with the expressions of 0109, the norm of q and k with the
   expressions of `rms_norm_f32` (32 threads, the float4 path, `scale` then the factor of `SCALE`), packs q and k to BF16
   as the prepare kernel of 0128 does and runs its gate, Gram and solve part (the same device function), and writes the
   value rows rounded to BF16 with the instruction the producer warp of the recurrence uses. Chunk 0 also stores the new
   window (the last three raw columns). A warp holds 8 rows of one head in registers (a lane holds 4 channels, the
   lane layout of the float4 path of `rms_norm_f32`), so the norm of a row is the same warp sum;
2. the recurrence of 0128, which reads the BF16 value rows (a template parameter; the F32 path is unchanged), and writes
   the core output and the new state straight into the state cell of the cache.

Exactness: EXACT where the upstream graph runs the kernels of 0109 and 0128 (the automatic choice requires both, the
prompt batch in the range of 0109 and the fused cache layout of the model). Tests: `LOCALAI_GDN_EXACT` puts the node
and the upstream nodes (with the store first, so that 0109 takes them) in one graph and requires the same bits for the
core output, the new window and the new state (512 to 4096 tokens, 1 to 4 sequences, the rows of the model inside the
qkvz rows and plain rows); `LOCALAI_GDN` compares the node with the CPU reference. On Jetson Thor: `LOCALAI_GDN_EXACT` 10/10, `LOCALAI_GDN` 3/3,
and with `LLAMA_LOCALAI_GDN_NINFER=0` the exact cases fail as they must (the reference graph then runs other kernels).
`GATED_DELTA_NET` 109/109, `SSM_CONV` 77/77, `GDN_CLOSE_SPLIT` 7/7 and `GLUE_GDN_CLOSE_EXACT` 7/7 still pass.

The builder keeps the upstream nodes for: no memory, rollback snapshots of the recurrent rows, a batch that replays
pending tokens (below), a batch outside 512 to 16384 tokens or more than 4 sequences, another head layout (NemoChonk, 0320, and every model
other than qwen4exp), an adapter, a CPU layer, and a device that refuses the node. The device refuses it below sm_90,
without code built for sm_90 or newer, on a GPU that is not NVIDIA, and, with the switch unset, where 0109 or 0128 is off
or `GGML_CUDA_DISABLE_FUSION` is set.

Switch: `LLAMA_LOCALAI_EXT_GDN`, `localai_ext_gdn`. Unset: on for NVIDIA GB10 and Jetson Thor while 0109 and 0128 are on
there (`localai_ext_gdn_auto_device`). `1`: every NVIDIA GPU of compute capability 9.0 or newer. `0`: the upstream nodes.

Measured. Jetson Thor, Qwen4 35B-A3B NVFP4, one slot, microbatch 2,048 unless noted, two alternated rounds:

| | node off | node on | |
|---|---|---|---|
| prompt of 512 tokens | 452.7 ms | 453.5 ms | the same within noise |
| prompt of 4K tokens | 2115.9 ms | 2078.8 ms | 1.8% faster |
| prompt of 16K tokens | 8561.7 ms | 8408.2 ms | 1.8% faster |
| GDN chain of a 16K prompt, microbatch 4,096 (conv, norms, prepare, recurrence, close) | 482 ms | 343 ms | 29% less |
| the same at microbatch 2,048 | 442 ms | 323 ms | 27% less |

Every round was faster at 4K and 16K. Logits and greedy text are the same with the node off and on at 4K and 16K (Qwen4)
and NemoChonk gives the same hashes as the build without the node (the node is not built there). Decode is not touched:
the node needs 512 tokens or more, so a reply step keeps the upstream graph. In `test-backend-ops` the node takes 1.20 ms
for 4,096 tokens and 0.61 ms for 2,048 tokens of one layer on Jetson Thor.

NVIDIA GB10 (DGX Spark, GPU clock capped at 2,190 MHz, so absolute times are above those of a stock unit), the same model,
one slot, three alternated rounds:

| | node off | node on | |
|---|---|---|---|
| prompt of 4K tokens, microbatch 2,048 | 1026.0 ms | 974.6 ms | 5.0% faster |
| prompt of 16K tokens, microbatch 2,048 | 4024.3 ms | 3833.3 ms | 4.7% faster |
| prompt of 4K tokens, microbatch 4,096 | 967.1 ms | 917.4 ms | 5.1% faster |
| prompt of 16K tokens, microbatch 4,096 | 3834.2 ms | 3661.4 ms | 4.5% faster |

Every round was faster at 4K and 16K, and the logits and greedy text are the same with the node off and on. A prompt of
512 tokens is the same within noise at microbatch 2,048 (212.9 and 213.0 ms); at microbatch 4,096 one round of 220.1 ms
puts the mean at 216.4 against 213.2 ms. The GDN chain of a 16K prompt (the same kernels as above; nsys, scaled from
36,864 tokens) goes from 441.8 to 268.0 ms at microbatch 4,096 and from 425.1 to 261.0 ms at microbatch 2,048 (39% less).
In `test-backend-ops` the node takes 0.60 ms for 4,096 tokens and 0.31 ms for 2,048 tokens of one layer on GB10;
`LOCALAI_GDN_EXACT` 10/10, `LOCALAI_GDN` 3/3, `GATED_DELTA_NET` 109/109 and `SSM_CONV` 77/77 pass there.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switch unset the node is off there, so the
upstream graph is kept. To add a device, measure it against the upstream graph and add it to
`localai_ext_gdn_auto_device`.

Not done: the output of the core goes to memory in F32 for the gated norm (`localai_gdn_close_i8` of 0327 computes its
int8 scale over all 32 heads of a token, so it cannot run inside a per-head recurrence); the qkvz rows are F32 (their
writer is the int8 projection of 0146).

Measured and not carried: token slices of the node (an idea of Basalt, MIT, https://github.com/jesdga95/basalt; no code
of it). The node would run its prepare kernel and the recurrence on slices of 128 to 2,048 tokens, sized from the L2
size of the device, so that the BF16 packets, the gates and the value rows of a slice (about 20 KB per token) stay in the
L2 cache between the two kernels. The window and the state pass from slice to slice through the cells, so the output
had the same bits as one call in every case of the exactness test (8 cases from 517 to 4,099 tokens, slices of 128 to
1,024, tails shorter than a slice; Jetson Thor and GB10). The speed did not change. `test-backend-ops`, one layer, one
sequence, two rounds; a trace confirmed that the slices ran:

| | one call | slices of 128 | slices of 256 | slices of 384 | slices of 512 | slices of 2,048 |
|---|---|---|---|---|---|---|
| Jetson Thor (32 MiB L2), 4,096 tokens | 1,187 us | 1,189 us | 1,187 us | 1,186 us | 1,189 us | 1,188 us |
| GB10 (24 MiB L2, clock capped at 2,190 MHz), 4,096 tokens | 584 us | 587 us | 585 us | 582 us | 584 us | 588 us |

The differences are within noise, far below the 15% gain required before adding a switch. The recurrence launches 64 blocks whatever the token count, and
each block runs its chunks one after the other, so it is bound by that serial loop and not by the reads of the packets;
the node already keeps the F32 output of the convolution and the norms out of memory, which is where an unfused chain
would gain from slices.

### In a context with a drafter (`localai_ext_gdn_replay`)

A context that takes back drafted tokens by replay (`cparams.rs_replay`, the target context of every drafter of a Qwen4
model) keeps, for a batch of 2 to `n_rs_seq + 1` tokens, the inputs of the batch as pending rows, and the next batch first
replays the ones `seq_rm` kept (`build_conv_state_replay` and `build_recurrent_attn_replay` in `delta-net-base.cpp`). Its
conv history is `[channels, 3 + n_rs_seq + 1]`, channels first: the window, then the pending columns. `localai.gdn` reads
and writes a window of `[3, channels]`, so the builder refused the whole context and every prompt with a drafter loaded
ran the separate kernels: on GB10 a 16K prompt took 250 to 290 ms more in the target graph with MTP loaded (a trace showed
`prefill_hist`, `prepare_kernel`, two `rms_norm` and the recurrence in place of `chain_prepare_kernel`).

For a batch where no sequence replays a kept token (`get_rs_rep` is 0 for each) and that is longer than `n_rs_seq + 1`
tokens (it is not kept), the replay graph computes the window from the first three history columns (`rep_cols` is
`n_rep + c`), runs the delta rule with no replayed token, commits the last three raw columns into those columns and the
final state into the state row; the pending input rows it writes are not read again (`rs_pend` becomes 0 for such a
batch). The builder then emits the node with:

- the window: the first three columns of the gathered history, permuted to `[3, channels]` and made contiguous;
- the new window: written by the node into a contiguous scratch copy, which nothing reads;
- the commit: the last three columns of the raw qkv rows copied into the first three history columns of the cells. The
  copy is built from a concat of the window columns and those three columns, so it comes after the read of the history,
  and the window is put in the graph first;
- the state: read and written as without a drafter (one state plane in a replay context).

The convolution of the replay graph (`prefill_hist` of 0140) has the arithmetic of the prefill kernel of 0109. With no
replayed token the replay path of `GATED_DELTA_NET` copies the state and runs the chunked kernels in place, the kernels
of 0128 where 0128 is on, so the values are the values of the node (EXACT where `localai.gdn` runs by default, because
0128 is on there). A GPU where 0128 is off and `LLAMA_LOCALAI_EXT_GDN=1` forces the node runs other chunked kernels in
the separate path, so there the switch changes the bits of a prompt longer than one microbatch, as the node already
does without a drafter. A graph built this
way has no replay node, so a guard input (`localai_ext_gdn_replay_guard`) refuses its reuse for a batch that replays
tokens. The reserve graph (a full context replays nothing) may take the node while a later long batch that replays
tokens takes the replay graph; the scheduler then plans that graph again, which costs time only.

The builder reads the memory context through `llama-memory-recurrent.h` and `llama-memory-hybrid.h`, the only upstream
headers besides its adapter; `check-hooks.sh` allows them for this file only and pins the members it reads.

Switch: `LLAMA_LOCALAI_EXT_GDN_REPLAY`, `localai_ext_gdn_replay`. Unset or `1`: on wherever `localai.gdn` runs. `0`: the
separate kernels in a replay context, as before.

Measured with MTP loaded (table in the rules for 0350): a 16K prompt took 4103 ms, not 4320 ms, on GB10 (clock
capped at about 2,190 MHz) and 8835 ms, not 8998 ms, on Jetson Thor; 4K prompts took 45 ms and 23 ms less; 512 tokens
are the same within noise. Same greedy text, drafts and cell hashes with the switch off and on.

## Rules for the linked stream update (`localai.hc.post` and `localai.ffn.post` that prepare the next mix, `localai_ext_hc_link`)

Scope: `ggml-ext/core/localai-ext-hc-link.h` (the flags, the switches, the buffer layout, the constructor),
`ggml-ext/cuda/localai-ext-hc-link.cu` (the checks, the device choice and the kernel), the builder
`ggml-ext/builder/localai-ext-hc-link.cpp`, the test cases `ggml-ext/tests/localai-ext-hc-link-cases.inc` and one entry
in the report line of hook H5. Small changes in the files of the nodes it links: the checks and the dispatch of
`localai.hc.post` (`localai-ext-rows16.cu`) and `localai.ffn.post` (`localai-ext-ffn-post.cu`), the check and the run of
`localai.hc.pre` (`localai-ext-hc.cu`, which reads the linked buffer and skips its quantise kernel), the builders of the
three nodes, and the CPU reference of `localai.ffn.post`, which now reads the expert scale only when its flag is set
(a linked node has more sources). No patch of the series changes.

Idea: Basalt (MIT, https://github.com/jesdga95/basalt, v0.11.0) writes the input of the next hyper-connection mix in
the epilogue of the step that updates the streams. An idea only, no code of it. Basalt keeps its own arithmetic; this
node keeps the arithmetic of the kernels of the series, so it keeps the bits.

What it replaces. A half layer of qwen4exp ends with the stream update (`localai.hc.post`, or `localai.ffn.post` after
the feed-forward block), which writes the four 16-bit streams of each token. The next `localai.hc.pre` then reads the
streams again in `localai_ext_hc_quantize`: the RMS norm of each stream row, the product with the norm weight, the q8_1
image that its down and inject products read, and the row scales. The linked node does that work in the kernel of the
update, on the values it holds in registers, and writes the image and the scales next to the streams. The next mix
takes the update node as an extra source (`src[5]`, flag `LOCALAI_EXT_HC_PRE_LINKED`) and skips its quantise kernel.

Ownership. The linked node is one 1D tensor of the row type that the allocator owns, with the streams at offset 0, the
image at the next 256 bytes and the row scales after it (`localai_ext_link_layout`). The model sees a 3D view at offset
0; the next mix reads the rest through its extra source, so the allocator keeps the buffer until the mix ran. Nothing
else holds a pointer into it.

Exactness: EXACT. One block per token with `n_embd/4` threads, the expressions of the update kernel and of
`localai_ext_hc_quantize` in the same order, the block sum in the shape of `block_reduce` (one barrier for the four row
sums), the column count as a value read at run time (as in the quantise kernel, so fast math does not fold it), and the
16-bit stream rounded before the norm reads it back. Tests: `LOCALAI_HC_LINK_EXACT` puts the linked graph and the plain
graph in one run and requires the same bits for the streams and the output of the next mix (2,048 and 4,096 tokens,
the three forms: `localai.hc.post`, `localai.ffn.post` with the sum and with the reduce form, F32 and F16 rows);
`LOCALAI_HC_LINK` compares with the CPU reference. On Jetson Thor:
`LOCALAI_HC_LINK_EXACT` 33/33 (also with the gate tile off, with the MMA gate on and off, and with 1,024 tokens per block of
the gate tile), `LOCALAI_HC_LINK` 12/12; `LOCALAI_HC_PRE_EXACT` 68/68, `LOCALAI_HC_PRE` 8/8, `LOCALAI_HC_PRE_ROWS16` 12/12,
`LOCALAI_HC_POST` 19/19, `LOCALAI_HC_POST_EXACT` 5/5, `LOCALAI_FFN_POST` 36/36 and `LOCALAI_FFN_POST_EXACT` 36/36 still pass.

The builder keeps the plain update for: a next layer that is not a `localai.hc.pre` node (the last layer, a PLE layer,
a tap, a control vector), weights of another type or layout, a device that refuses the node, and the switch at `0`.
The device refuses it on a GPU that is not NVIDIA and, with the switch unset, below compute capability 11.0 or on a GPU
with its own memory. HIP and MUSA builds have no update nodes, so the link is not built there.

Switch: `LLAMA_LOCALAI_EXT_HC_LINK`, `localai_ext_hc_link`. Unset: on for NVIDIA GPUs that share memory with the CPU,
compute capability 11.0 or newer (`auto_ext_hc_link`). `1`: every NVIDIA GPU. `0`: the quantise kernel stays in the mix.

Measured. Jetson Thor, Qwen4 35B-A3B NVFP4, one slot, microbatch 4,096 unless noted, two alternated rounds:

| | link off | link on | |
|---|---|---|---|
| prompt of 512 tokens | 455.1 ms | 448.5 ms | 1.5% faster |
| prompt of 4K tokens | 1865.0 ms | 1815.9 ms | 2.6% faster |
| prompt of 16K tokens | 7502.6 ms | 7368.5 ms | 1.8% faster |
| prompt of 512 tokens, microbatch 2,048 | 456.4 ms | 450.1 ms | 1.4% faster |
| prompt of 4K tokens, microbatch 2,048 | 2083.6 ms | 2046.6 ms | 1.8% faster |
| prompt of 16K tokens, microbatch 2,048 | 8419.5 ms | 8281.4 ms | 1.6% faster |

Every round was faster, and the logits and greedy text are the same with the link off and on at 4K and 16K, at both
microbatch sizes. In an nsys trace of the speed run at microbatch 4,096 (one 16K and one 4K prompt and the warm-up), the
kernels of the stream update and of the quantise step take 959.6 ms with the link against 1,325.2 ms without it (28%
less): the quantise kernel (483.5 ms) is gone, and the update kernels take 959.6 ms against 841.7 ms. The total kernel
time is 2.0% less. At microbatch 2,048 the same kernels take 938.1 ms against 1,279.5 ms (27% less) and the total is
1.6% less. Decode is not touched: `localai.hc.pre` needs 32 tokens or more, so a reply step keeps its graph.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. With the switch unset the link is off there. To add a
device, measure it against the plain update and widen `auto_ext_hc_link`.

`LLAMA_LOCALAI_EXT_HC_LINK_INJECT=1` (no model option) is a numerics test: the linked node also computes the four inject
rows of the next mix in F32, from the normalised values before the 8-bit rounding, so the next mix skips its inject
product. The output changes (its own logits and text hashes). On Jetson Thor it is 0.4% faster than the link at 4K and
0.7% at 16K (1808.2 and 7314.7 ms). Against the exact build its KLD is 0.0134 at 4K and 0.0152 at 16K, and the top token
is the same for 96.1% and 96.4% of the tokens; that error comes on top of the error of the quantised file. For a gain
under 1% it stays off.

Not done: the down and inject products of the mix still read the image in two MMQ launches (a single pass over the
image would save most of their time, but its summation order differs from stream-k, so it changes bits);
the gate tile could write the q8_1 blocks of the mixed rows that the block input quantisers read again.

Measured and not carried: token slices of the linked pair (an idea of Basalt, MIT, https://github.com/jesdga95/basalt;
no code of it). The linked update and `localai.hc.pre` would run on slices of 512 to 640 tokens, sized so that the
streams, the image, the low-rank rows and the three weights of a slice stay in the L2 cache between the two nodes. The
update is deferred into the mix, which runs the update kernel, the two MMQ products, the low-rank step and the gate slice
by slice on one scratch of a slice. Stop rule first: the linked pair on its own (`LOCALAI_HC_LINK_PERF`,
`test-backend-ops`, 16-bit rows, `n_embd` 2,048, four streams, `localai.hc.post`) takes, per token:

| tokens of the call | Jetson Thor (32 MiB L2) | NVIDIA GB10 (24 MiB L2, clock capped at 2,190 MHz) |
|---|---|---|
| 512 | 0.96 us | 0.59 us |
| 640 | 0.92 us | 0.58 us |
| 4,096 | 0.74 us | 0.53 us |

A call of the size of a slice costs more per token than a call of the whole batch, not less (15% less was required before building the slices), and
`localai.ffn.post` (forms 1 and 2) shows the same order. A prototype of the sliced node points the same way: 4,096
tokens took 2.42 ms in slices of 512 or 640 tokens on GB10 against 2.18 ms for the linked pair in one call (11% slower),
and 3.76 ms in slices of 640 on Thor against 3.00 ms (25% slower). The prototype did not yet give the bits of one call,
so these times only show the direction. The two MMQ products and the gate run below their full width on a slice, and
that costs more than the reads of the streams that the slices save. Not carried.

## Rules for `localai.qsa.pick` and `localai.qsa.mask` (the block selection of a Qwen4 prompt, `localai_ext_qsa_pick`)

Scope: `ggml-ext/core/localai-ext-qsa.h` (the names, the parameters, the layout of the pick buffer, the constructors),
`ggml-ext/cuda/localai-ext-qsa.cu` (the kernels), `ggml-ext/cpu/localai-ext-cpu-qsa.cpp` (the CPU reference), the builder
`localai_ext_build_qsa_pick` in `ggml-ext/builder/localai-ext-qsa.cpp` (hook H13 in `build_qsa_mask` of
`models/qwen4exp.cpp`), the test cases in `ggml-ext/tests/localai-ext-qsa-cases.inc` and one line of the patch report.
No patch of the series changes.

Idea: each row of block scores read once and selected in shared memory, and the kept blocks emitted in block order through
a mark per block, come from Basalt (MIT, https://github.com/jesdga95/basalt, v0.11.0, its per-partition select and union
kernels). An idea only, no code of it.

What it replaces. For a prompt batch the sparse attention of Qwen4 (QSA) keeps, for every token, the 512 best blocks of 4
cells by the lightning indexer score, and lists them per group of 8 tokens for `ggml_flash_attn_ext_rows`. The upstream
graph is `ggml_top_k` (on CUDA the radix select: an init kernel, four histogram and select passes and a gather, each pass
reads the whole score matrix) and two `ggml_internal_top_k_rows` nodes: the I32 cell lists and the F16 mask of each row
over its group's list. Each of them marks the picks of a group again. The node `localai.qsa.pick` is one kernel, one block
of 512 threads per group: each row of the group is read once into shared memory as ordered keys, an exact radix select
of 8 bits a pass finds the 512th largest key, the keys above it and the first ties at it in column order mark the row's
bit of their block; the marked blocks are then listed in block order with their cells, the own cells of each row follow,
then the padding. The buffer holds the lists and one byte per entry (the rows that see it).
`localai.qsa.mask` expands the bytes to the F16 mask. The lists are a view of the buffer, so flash attention reads them
as before.

Exactness: EXACT. The selected set is the one of the upstream radix select: every key above the threshold, then of the
keys equal to it the lowest columns (scores tie often, at 0 when every head is negative). The lists and the masks list
the picks in block order, as the upstream kernels do, so they do not depend on the order of the top-k output. The node
refuses the shapes where upstream CUDA does not take the radix select (512 blocks or fewer with fewer picks than blocks,
1024 or fewer with as many rows as streaming multiprocessors or fewer, 2 rows or fewer), so its ties are always the
upstream ones. Test: `LOCALAI_QSA_PICK_EXACT` puts the two nodes and the three upstream nodes in one graph and requires
the same bits for the lists and the masks, and the same values as the CPU reference (coarse scores with many ties, a
causal mask, 300 to 16,384 blocks, 64 to 1,024 tokens, a last group that is not full, 64 picks, groups of 4).

Switch: `LLAMA_LOCALAI_EXT_QSA_PICK`, `localai_ext_qsa_pick`. Unset: the rule `auto_ext_qsa_pick` of `device_rules.h`, NVIDIA GPUs that share memory with
the CPU at compute capability 11.0 or newer (measured on GB10 and Jetson Thor). `1`: every
NVIDIA GPU. `0`: the upstream nodes.

Measured: Qwen4 35B-A3B NVFP4, one slot, prompts of 4K and 16K tokens, three runs each, median; DGX Spark with the SM
clock held at 2,190 MHz, and Jetson Thor. The node alone, at the shapes of the last microbatch of a 16K prompt (4,096
blocks, 4,096 tokens): 1.27 ms instead of 3.65 ms for the three upstream nodes on DGX Spark (65% less time), 1.99 ms
instead of 4.69 ms on Jetson Thor (58% less). A 16K prompt at a microbatch of 4,096: 3,630 ms instead of 3,692 ms on DGX
Spark (1.7% less time), 7,446 ms instead of 7,510 ms on Jetson Thor (0.8% less); at microbatches of 2,048 and 8,192 on DGX
Spark 1.0% less time each. A 4K prompt changes by less than the spread between runs (about 1.5%). Decode at 1, 4 and 8
streams does not use the nodes and stays within the spread (59.6, 35.9 and 25.5 tok/s per stream before, 59.9, 37.6 and
25.1 after, on DGX Spark). The greedy text of the 4K and the 16K prompt is the same as with the switch at 0 on both
devices, at every microbatch.

Discrete GPUs (RTX 5090, RTX PRO 6000 and others): not measured. The rule does not admit them, so with the switch unset the
upstream graph is kept.

Models: qwen4exp only (the builder hook is in `build_qsa_mask`). DeepSeek V3.2 and V4, NemoChonk and the other models
with a lightning indexer keep `ggml_top_k` and their own selection: the node is not in their graph.

## Rules for `localai.qsa.score` (the block scores of a Qwen4 prompt, `localai_ext_qsa_score`)

Scope: the name and the constructor in `ggml-ext/core/localai-ext-qsa.h`, `ggml-ext/cuda/localai-ext-qsa-score.cu` (the
kernel), the CPU reference in `ggml-ext/cpu/localai-ext-cpu-qsa.cpp`, the builder `localai_ext_build_qsa_score` in
`ggml-ext/builder/localai-ext-qsa.cpp` (hook H14 in `build_qsa_mask` of `models/qwen4exp.cpp`), the test cases in
`ggml-ext/tests/localai-ext-qsa-cases.inc` and one line of the patch report. No patch of the series changes.

Idea: skipping the scores that the causal mask hides, so that the score of a prompt batch costs its visible part, comes
from Basalt (MIT, https://github.com/jesdga95/basalt, v0.11.0, its windowed block scores). An idea only, no code of it.
Basalt scores in BF16 on tensor cores; this node keeps the float arithmetic of the upstream kernel, so it keeps the bits.

What it replaces. For a prompt batch of 8 tokens or more, `ggml_lightning_indexer` with 4 heads of 128 runs the tile
kernel of `lightning-indexer.cu`: a block of 256 threads scores 64 blocks against 8 tokens, each thread 2 blocks of one
token, so a thread reads 6 values of shared memory for 16 products, and it scores every block against every token, the
blocks that the causal mask hides too. `localai.qsa.score` scores 128 blocks against 32 tokens per block of 256 threads:
each thread holds 4 blocks of 4 tokens for the 4 heads in registers, so it reads 24 values of shared memory for 256
products, and the tokens of a warp are the same, so the query reads are broadcasts. The block first reads its tile of the
mask; when all of it is -inf it writes -inf and stops.

Exactness: EXACT. Every score has the expressions of the tile kernel in their order: the keys rounded to half, the
products of each head summed over the 128 dimensions with one `fmaf` per element in the order of the dimensions, the
rectified heads weighted and summed in head order, the mask added last. A score of a masked tile is -inf, which the
upstream kernel also writes when the inputs are finite (with a NaN input upstream writes NaN; neither is a pick). Test:
`LOCALAI_QSA_SCORE_EXACT` (1 to 4,096 blocks, 8 to 512 tokens, F32 and F16 keys, a causal mask) puts the node and the
upstream node in one graph and requires the same bits, and the CPU reference gives the same values.

Switch: `LLAMA_LOCALAI_EXT_QSA_SCORE`, `localai_ext_qsa_score`. Unset: the rule `auto_ext_qsa_score` of `device_rules.h`, NVIDIA GPUs that share memory with
the CPU at compute capability 11.0 or newer (measured on GB10 and Jetson Thor). `1`: every
NVIDIA GPU. `0`: the upstream kernel.

Measured as for `localai_ext_qsa_pick`, with it on. The node at the shapes of the last microbatch of a 16K prompt (4,096
blocks, 4,096 tokens): 1.29 ms instead of 2.65 ms on DGX Spark (51% less time), 4.37 ms instead of 5.89 ms on Jetson Thor
(26% less). A 16K prompt at a microbatch of 4,096: 3,595 ms instead of 3,630 ms with `localai_ext_qsa_pick` alone on DGX
Spark (1.0% less time), 7,409 ms instead of 7,446 ms on Jetson Thor (0.5% less); at 2,048 and 8,192 on DGX Spark 1.0% less
time each. A 4K prompt and decode stay within the spread between runs. The greedy text is the same as upstream on both
devices, at every microbatch.

Discrete GPUs: not measured; with the switch unset the node is off there.

Models: qwen4exp only. The 4-head tile kernel also serves other models with a 4-head indexer; they keep it, because the
builder hook is in the graph of qwen4exp. Decode and the verification of drafted tokens (row lists of 1 token) keep the
upstream kernels.

## Rules for the kv_max of `localai.qsa.mask` (`localai_ext_qsa_kv_max`)

Scope: the flag `LOCALAI_EXT_QSA_TRIM` of `localai.qsa.mask` (`ggml-ext/core/localai-ext-qsa.h`), its kernel and two
functions in `ggml-ext/cuda/localai-ext-qsa.cu`, the builder (`localai_ext_build_qsa_pick`), two hook lines in
`ggml-cuda/fattn-common.cuh` (H15), the test cases in `ggml-ext/tests/localai-ext-qsa-cases.inc` and one line of the
patch report. No patch of the series changes.

What it replaces. Before the attention over the row lists, `launch_fattn` scans the whole F16 mask of every group from
the end to find the last tile of 256 entries that a row sees (`flash_attn_mask_to_KV_max`); the kernel then stops there.
The lists are padded to 18,432 entries (8 rows of 512 picks of 4 cells, plus the own cells), and the groups use a few
thousand, so the scan reads mostly -inf. `localai.qsa.pick` now also writes the value into its buffer, one per row: one past the last entry that a row
of the group sees, rounded up to the tile. With the switch on, `launch_fattn` copies the values from the pick buffer into
`KV_max` (one per tile of queries) and does not scan, and the mask kernel writes the entries past the value of the group
as -inf without reading the list bytes.

The mask past `KV_max` must still be written. With a multi-stage pipeline (`nstages > 1`), a stream-k range of a tile
that lies wholly past `KV_max` still runs one K/V block, and that block reads the mask: upstream it is all -inf and adds
nothing. A first version left that part of the mask unwritten; the test below failed on Jetson Thor, and the greedy text
of Qwen4 changed there.

Exactness: EXACT. `KV_max` is the value the scan finds (the same tile, the same rounding), so the attention reads the same
tiles, and the mask has the same values. Test: `LOCALAI_QSA_KV_MAX_EXACT` runs
`ggml_flash_attn_ext_rows` with head size 256, 16 query heads over 2 KV heads, on the mask with the flag and on the upstream
mask in one graph and requires the same bits (600 to 4,096 blocks, 64 to 512 tokens).

Switch: `LLAMA_LOCALAI_EXT_QSA_KV_MAX`, `localai_ext_qsa_kv_max`; it applies where `localai.qsa.pick` runs. Unset: the rule
`auto_ext_qsa_kv_max` of `device_rules.h`, NVIDIA GPUs that share memory with
the CPU at compute capability 11.0 or newer (measured on GB10 and Jetson Thor). `1`: every NVIDIA GPU. `0`: the whole mask and the scan.

Measured as for `localai_ext_qsa_pick`, with it and `localai_ext_qsa_score` on. A 16K prompt on DGX Spark: 3,581 ms
instead of 3,595 ms at a microbatch of 4,096 (0.4% less time), 3,763 ms instead of 3,777 ms at 2,048 (0.4% less), 3,542 ms
instead of 3,576 ms at 8,192 (1.0% less); on Jetson Thor 7,391 ms instead of 7,409 ms (0.2% less). With the three switches
on, a 16K prompt takes 110 ms less than upstream on DGX Spark at a microbatch of 4,096 (3.0% less time) and 118 ms less
on Jetson Thor (1.6% less). A 4K prompt and decode stay within the spread between runs. The greedy text is the same as
upstream on both devices, at every microbatch.

Discrete GPUs: not measured; the switch applies only where `localai.qsa.pick` runs, which is off there when unset.

Models: qwen4exp only.

## Rules for `localai.moe.down` (the activation of the experts in the down product, `localai_ext_moe_down`)

Scope: the operation `localai.moe.down` (`ggml-ext/core/localai-ext-moe-down.h`), its CUDA code
(`ggml-ext/cuda/localai-ext-moe-down.cu`), its CPU reference (`ggml-ext/cpu/localai-ext-cpu-moe-down.cpp`), the builder
`localai_ext_build_moe_down` (`ggml-ext/builder/localai-ext-moe.cpp`), three hook lines (H16: one in `llama-graph.cpp`,
two in `ggml-cuda/mmq.cu`), the test cases in `ggml-ext/tests/localai-ext-moe-down-cases.inc`, one line of the patch
report and the rule `auto_ext_moe_down` of `device_rules.h`. No patch of the series changes.

What it replaces. In a block whose experts have no gate and a squared ReLU (`LLM_FFN_RELU_SQR` in `build_moe_ffn`;
NemoChonk Nano soft-caps it: `relu(16 tanh(x/16))^2`), a prompt batch computes the up product of the experts (F32
`[n_ff, k, T]`), then the activation as its own kernel (the fused kernel of 0154, or the five upstream nodes), then the
down `MUL_MAT_ID`, whose MMQ path quantises the activated rows to the q8_1 tiles (or the FP4 tiles of the native FP4
product on Blackwell). With `n_ff` 4,096 and `k` 10 the hidden rows are 160 KiB per token in F32, and the activation
reads and writes them once more. On Jetson Thor the activation kernel took 775 ms of the 15.5 s of kernel time of a
16K prompt at a microbatch of 2,048.

`localai.moe.down` stands for the activation and the down `MUL_MAT_ID`. Its forward runs `ggml_cuda_mul_mat_q` with the
up product as src1 and marks that src1 for the thread. The hook in `mmq.cu`, before the quantise of the gathered src1
of `MUL_MAT_ID`, asks `localai_ext_moe_down_quantize` first: for the marked src1 it runs a copy of `quantize_mmq_q8_1`
(the three ds layouts) or of `quantize_mmq_mxfp4` that applies the activation to each value as it loads it. Everything
else (the routing helper, the tiles, the product kernels, the narrow tails of 0106) is the upstream code. The weighted
sum of the experts after the node is unchanged, and its upstream fusion still applies.

The builder takes the node only when the block has nothing the node leaves out: no expert cache slots, no rescale of
the activations (`use_amax`), no gate, no LoRA, no Hadamard fold, no weight or input scale on the `MUL_MAT_ID`, more than
8 tokens, and a backend that answers yes for a prototype (the product takes MMQ there, with q8_1 tiles or the MXFP4 FP4
tiles; the NVFP4 FP4 tiles and the scatter quantiser of a broadcast src1 are refused). The forward checks the same
again and stops with an error if the product took a quantise path the node does not have.

Exactness: EXACT. The activation has the float expressions of the upstream kernels in their order (`scale * x + 0`,
`tanhf`, `cap * t + 0`, `fmaxf(x, 0)`, `x * x`, as in 0154), and the quantisers have the expressions of the upstream
kernels; `check-hooks.sh` checks the upstream lines they copy. Tests: `LOCALAI_MOE_DOWN_EXACT` puts the node and the
upstream nodes (the soft-capped or plain squared ReLU and `ggml_mul_mat_id`) in one graph and requires the same bits:
MXFP4 at 64 to 512 tokens, both activations, NemoChonk shapes, a view of the top-k ids, and Q4_0, Q8_0, Q4_K and Q2_K
(the three q8_1 layouts). All pass on Jetson Thor (q8_1 tiles) and DGX Spark (native FP4 tiles for MXFP4).
`LOCALAI_MOE_DOWN` compares the node with the CPU reference, which does not quantise the activated values (NMSE below
2e-2); it passes on DGX Spark. The greedy text and the top-5 logprobs of a 4K and a 16K prompt of NemoChonk Nano have
the same hashes with the switch on and off, at microbatches of 2,048, 4,096 and 8,192, on both devices.

Switch: `LLAMA_LOCALAI_EXT_MOE_DOWN`, `localai_ext_moe_down`. Unset: the rule `auto_ext_moe_down` of `device_rules.h`,
NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (measured on GB10 and Jetson Thor). `1`:
every NVIDIA GPU where the product takes MMQ. `0`: the upstream nodes.

Measured with NemoChonk Nano 95B-A7B (MXFP4 experts), one llama-server per arm and microbatch, two rounds in alternating
order, two requests per cell. DGX Spark, SM clock held at 2,190 MHz (the maximum is 3,003 MHz): a 16K prompt took
7,846 ms instead of 8,441 ms at a microbatch of 2,048 (7.0% less time), 7,302 ms instead of 7,911 ms at 4,096 (7.7% less)
and 7,610 ms instead of 8,179 ms at 8,192 (7.0% less); a 4K prompt 1,946 ms instead of 2,095 ms at 2,048 (7.1% less) and
1,808 ms instead of 1,958 ms at 4,096 (7.7% less); a 512-token prompt 401 ms instead of 421 ms (4.8% less). At 4K and
16K every request with the switch on was faster than every request with it off, at every microbatch. Decoding does not run the node (8 tokens or less) and
stayed at 40.3 to 40.6 tok/s in both arms. Jetson Thor (the driver does not report clocks), three rounds in alternating order: a 16K prompt took 14,815 ms instead of 15,428 ms at a microbatch of 2,048 (4.0% less time) and 13,271 ms instead of 13,874 ms at 4,096 (4.4% less); a 4K prompt 3,605 ms instead of 3,759 ms at 2,048 (4.1% less) and 3,205 ms instead of 3,357 ms at 4,096 (4.5% less); a 512-token prompt 760 ms instead of 780 ms (2.5% less). Every round was faster in every prompt cell, and every request with the switch on was faster than every request with it off. Decoding stayed at 34.3 to 35.0 tok/s in both arms.

Discrete GPUs: not measured; off when unset (the rule needs a GPU that shares memory with the CPU). With `1` the node
runs on any NVIDIA GPU where the product takes MMQ.

Models: any MoE block with a squared ReLU and no gate; measured on nemochonk.

## Rules for 0128 (NInfer chunked GDN kernels for prompts)

Scope: the CUDA backend. New files `ggml/src/ggml-cuda/localai-gdn-ninfer.cu` and
`localai-gdn-ninfer.cuh` (the kernels, the switch and the host code), the
Apache-2.0 text `localai-gdn-ninfer.LICENSE`, a new path in
`select_gdn_mma_path` in `gated-delta-net-mma.cu`, and one line of the patch
report. The code is adapted from NInfer (Apache-2.0, commit 10fed7e83b7c); the
header of the `.cu` file lists every change and `THIRD_PARTY_NOTICES.md` names
the source. The idea of folding the convolution into the kernels that read the
qkv rows comes from Basalt (MIT, commits 1d0cc4655, 37e5d720a, 0a68123e6, which
are themselves adapted from NInfer); it is not implemented here.

What the three implementations do:

| | Recurrence | Inputs | Convolution |
|---|---|---|---|
| 0107 (upstream kernel) | one fused kernel per head and value stripe; q, k, state split into BF16 high and low parts, 3 MMAs per product | FP32 | separate pass (0109 fuses the state copy and SiLU) |
| NInfer | a prepare kernel writes the Gram, solve and gate matrices of each 16-token chunk once per q/k head; a recurrence kernel with one producer warp and consumer warps streams the chunks through an mbarrier ring, each consumer holds the state of 8 value columns in MMA accumulators | BF16 | separate kernel |
| Basalt | the NInfer design, plus the 4-tap convolution and SiLU computed inside the prepare kernel (q/k) and by the consumers (values); qkv written as BF16 by the projection | BF16 | folded into the readers |
| 0128 | the NInfer design with FP32 inputs and outputs, read in place with the strides of the op | FP32 q, k, v, g, beta; BF16 packets and value tile | unchanged (0109) |

Use rules:

- The path runs when the switch is on, `LLAMA_LOCALAI_GDN_MMA` is neither `0` nor `none`, the
  device has compute capability 8.0 or higher, there are 16 q/k heads and 32
  value heads of 128 columns, at least 64 tokens per sequence, q, k and v are
  16-byte aligned with strides that are multiples of 4 floats, and the op is not
  KDA and not a replay. Anything else runs the 0107 kernels or the
  autoregressive kernel.
- Head order: NInfer pairs value head `j` with q/k head `j / group` (interleaved).
  ggml pairs value head `h` with q/k head `h % H_k` (tiled). The kernels keep
  NInfer's internal order `j` for their packets and address g, beta, v, output and
  the state with `h = (j % group) * H_k + j / group`. The cases of
  `test-backend-ops` with `v_repeat=2`, `permuted`, `n_seqs=2` and a partial last
  chunk cover this.
- The workspace (the q/k packets and the control packets, 26 MB at 2048 tokens)
  is a per-device, per-stream buffer that grows on demand. The kernels also run
  while a CUDA graph is captured (see "CUDA graph capture" below): a buffer that
  a captured graph can hold is never freed, a larger one replaces it and the old
  one is kept. Only when the allocation fails does the call run the 0107 kernels.
- On a pin update, compare `chunk_recurrence.cuh` and `chunk_prepare.cuh` of
  NInfer with the file, and `ggml_cuda_gdn_mma_args` with the fields the file
  reads.

Tests: apply `patches/tests/0128-gdn-ninfer-tests.diff` to the patched source
(it relaxes the NMSE limit of the cases that take this path while the switch is
on) and run `test-backend-ops test -b CUDA0 -o GATED_DELTA_NET` with
`LLAMA_LOCALAI_GDN_NINFER` at `0` and `1`. At `0`, all cases pass at the default
limit of 1e-7. At `1`, the cases with 16 heads, 128 columns and `v_repeat=2` have
an NMSE of 8.4e-6 to 1.0e-5 against the CPU, on both GB10 and Thor, and the error
does not grow from 256 to 2048 tokens. The C++ switch and report tests
(`patch_switches_test`, `patch_report_test`) were compiled and run on Thor.

### Output

The kernels round q, k and the value tile to BF16 for the tensor cores and keep
the state in FP32, as NInfer does. Greedy replies can differ. Thor, Qwen4-35B-A3B
APEX I-Balanced v2, `llama-perplexity` with the switch at 1 against the saved
logits of the switch at 0 (same text; switch 0 against switch 0 is identical):

| Context | Chunks | Perplexity, 0 to 1 | Mean KLD | 99th percentile KLD | Same top token | RMS change of p |
|---|---|---|---|---|---|---|
| 4,096 | 2 | 3.8453 to 3.8538 (+0.22% ± 0.19%) | 0.0064 | 0.081 | 98.3% | 2.3% |
| 16,384 | 1 | 2.4771 to 2.4717 (−0.22% ± 0.24%) | 0.0138 | 0.222 | 96.3% | 3.6% |

Greedy, 32 tokens, five prompts of about 4K tokens and five of about 16K
(`llama-server`, one slot, top-3 log probabilities): the replies were identical
for 1 of 10 prompts; the first different token was at position 0 to 25. The
prompts start in the middle of a text, so the next token is often a near tie.
Switch 0 repeated against switch 0 gave identical replies for all 10. These
samples do not establish equal quality.

### CUDA graph capture

Until 2026-12-25 the call returned without the kernels while a CUDA graph was captured,
and the 0107 kernels ran in that graph. The two sets of kernels differ in the last bits,
so one server gave two results for one prompt: the first with the direct run, the second
after ggml-cuda had captured the graph of a ubatch (the second or third time the same
ubatch shape came, which with 0022 is every ubatch smaller than `n_ubatch`). Seen on
Thor with Qwen4-35B-A3B and a prompt of 16,000 tokens (ubatches of 2048, 1664 and 2044
tokens): from the third request the top 3 log probabilities moved by 0.04 to 0.13 and
the prompt took 1.3% longer, because the two short ubatches ran the 0107 kernels.

Now the kernels run in the captured graph too. A captured graph keeps the pointer of the
workspace, so a workspace that a graph can hold is not freed when a larger one is needed:
it is kept, and the new one is at least twice as large (all kept buffers of a stream
together are smaller than the live one, 26 MB at 2048 tokens).

Thor, `llama-server`, one slot, `-b 2048 -ub 2048`, temperature 0, the same prompt
repeated, a hash of the top 40 log probabilities of 8 tokens per request (the GPU clock
is not reported by the driver on this device; the devfreq limits were recorded):

| Build | Requests of 16,000 tokens | Different results | Prompt time, median |
|---|---|---|---|
| before, CUDA graphs on (4 server starts) | 13 + 3 x 5 | 2 in every start | 9,587 ms direct, 9,709 ms after capture |
| before, `GGML_CUDA_DISABLE_GRAPHS=1` | 13 | 1 | 9,539 ms |
| before, `LLAMA_LOCALAI_GDN_NINFER=0`, graphs on and off | 13 + 5 | 1 | 10,048 ms |
| before, `LLAMA_LOCALAI_GRAPH_ARENAS=0` | 5 | 1 | 9,553 ms |
| after, graphs on (2 server starts) | 13 + 5 | 1, equal to graphs off | 9,584 ms |
| upstream at the same pin, no patches, graphs on and off | 13 + 13 | 1 | 13,458 ms |

A prompt of one ubatch of 1,664 tokens gave, after capture, exactly the result of
`LLAMA_LOCALAI_GDN_NINFER=0`. Switching off the row-scale fusions (0097, 0116, 0117), the
glue fusions, the prefill framework, the extension node, PDL or the graph chunks one at
a time did not remove the second result. A sequence that captures a graph with a small
workspace, grows the workspace with longer prompts and then replays the first graph
(1,664, 16,000, 1,664, 3,808 tokens) gave the results of the run without graphs in every
request, in two server starts.

`llama-perplexity` on Thor against the saved logits of a run without CUDA graphs (same
build, same switches). It repeats the ubatch shapes of a chunk in the next chunk, so
before this change every chunk after the first ran in captured graphs at 4,096 tokens:

| Context, chunks | Arm | Mean KLD | Same top token | Perplexity ratio |
|---|---|---|---|---|
| 4,096, 8 | before, graphs on | 0.0185 | 95.0% | 1.0021 ± 0.0019 |
| 4,096, 8 | after, graphs on | 0.0000 | 100.0% | 1.0012 ± 0.0005 (a second run without graphs gives the same) |
| 4,096, 8 | `LLAMA_LOCALAI_GDN_NINFER=0`, graphs off | 0.0211 | 94.2% | 1.0023 ± 0.0020 |
| 16,384, 4 | before and after, graphs on | 0.0000 | 99.99% | 1.0008 ± 0.0002 |
| 16,384, 4 | `LLAMA_LOCALAI_GDN_NINFER=0`, graphs off | 0.0170 | 94.9% | 0.9995 ± 0.0013 |

The two results of one prompt were therefore as far apart as the switch itself, with no
difference in perplexity outside the error. A quality or speed figure taken before this
change with repeated shapes (`llama-perplexity` with several chunks of 4,096 tokens,
`llama-bench` repeats) ran the 0107 kernels from the second repeat.

Not measured: GB10 and the RTX 5090, where the switch is also on by default and the
same code ran.

### Speed

Op, `test-backend-ops perf` (median of 3 alternated rounds, 16 q/k heads, 32 value
heads, 1 sequence), switch 0 to 1, microseconds:

| Tokens | Thor | GB10 |
|---|---|---|
| 2,048 | 3,033 to 2,005 (−33.9%) | 1,132 to 1,014 (−10.5%) |
| 4,096 | 6,028 to 3,968 (−34.2%) | 2,241 to 2,011 (−10.3%) |
| 8,192 | 12,003 to 7,899 (−34.2%) | 4,488 to 4,047 (−9.8%) |
| 16,384 | 24,024 to 15,915 (−33.8%) | 8,910 to 7,828 (−12.2%) |

Each call reads and writes about 100 MB of FP32 at 2,048 tokens. We think this
memory traffic limits the gain on GB10; we did not profile it. NInfer's 440 µs at
2,048 tokens uses BF16 inputs and outputs.

`llama-bench` (`-fa 1 -b 2048 -ub 2048`, f16 KV, 3 repeats per launch, 3 launches
per arm, order alternated), median tokens per second:

| Card | pp4096, 0 to 1 | pp16384, 0 to 1 | tg128, 0 to 1 |
|---|---|---|---|
| Thor | 1,613.8 to 1,696.3 (+5.1%) | 1,557.9 to 1,636.3 (+5.0%) | 59.7 to 59.8 (+0.2%, noise) |
| GB10 | 3,008.5 to 3,060.4 (+1.7%) | 2,912.0 to 2,966.9 (+1.9%) | 68.3 to 68.2 (noise) |

`llama-server` on Thor, one slot and eight slots with prompts of about 4K tokens
sent at once, three alternated rounds each: one stream +5.3%, eight streams +4.2%
(prompt tokens per second); decode of 128 tokens after a short prompt, one stream
and eight streams, within noise (75.0 to 75.7 against 75.4 to 76.1, and 176.5 to
177.7 against 177.3 to 178.2 tokens per second).

The gate (at least 2% in at least 2 settings, no cell worse than noise) passes on
Thor in all four prompt settings. On GB10 the gain (+1.7% at 4,096 tokens, +1.9%
at 16,384) is below the usual 2% bar, but every round of every setting was
faster and decode was flat. It is kept on by
default on GB10 as well. Automatic therefore runs it on GB10 and Thor.
`LLAMA_LOCALAI_GDN_NINFER=1` runs it on other NVIDIA GPUs of compute capability
8.0 or higher.

### Measured and not carried

- **The convolution kernel of NInfer.** Its 142 µs at 1,024 tokens and 8,192
  channels is a BF16 figure (33 MB moved). Our 0109 kernel moves F32 and reaches
  589 µs for 2,048 tokens, 228 GB/s on GB10, which is the memory limit. A faster
  standalone conv needs BF16 activations. Not ported.
- **Folding the convolution into the GDN readers (Basalt's idea).** In our graph
  the convolution, SiLU and the q/k L2 norm sit between the projection and the GDN
  op. Folding them needs a fused op or a graph-fusion hook like
  `ggml_cuda_try_fuse_ssm_conv_state`. It would remove one memory pass per layer.
  We did not build it or measure its gain.

## Measured and not carried (stable CUDA graph of drafted rounds, December 2026)

Question: how often does the drafted decode loop rebuild its graph, and does
keeping the graph (and with it the CUDA graph) across rounds give 2% or more?
Pin 467be7e230 with the series to 0121, Qwen4-35B-A3B APEX I-Balanced v2,
`llama-server -np 8 -c 65536 -b 2048 -ub 2048 -fa on --kv-unified`, greedy, 256
tokens, MTP and DFlash2 with `spec_auto`, 1 and 8 streams, prose and code. A local
counter in `ggml_backend_cuda_graph_compute` and in `process_ubatch` (not shipped)
counted, per step, graph reuse, rebuilds and their reason, eager runs, captures,
instantiations and updates.

What a rebuild costs (Thor): the first call after a rebuild runs without a CUDA
graph (about 12 ms of host time for the 6,700 nodes), the next one is captured
(about 10 ms with the GPU idle) and instantiated again (1 to 4 ms); a full
`cudaGraphExecUpdate` mostly fails and instantiates. A replay costs under 1 ms.

Where the rebuilds come from, graphs of the target context (rebuilt / ubatches):

| Case | Rebuilt | Reason |
|---|---|---|
| DFlash2, 1 and 8 streams | 6% to 25% (399 of 1,564 in one cell) | the drafter chunks of 4 to 64 tokens have fewer outputs than tokens and share the main scheduler, where one graph stays allocated, so alternating shapes rebuild each other |
| MTP, 1 stream | 10% to 16% | same, in the drafter context (1 to 8 tokens) |
| MTP, 8 streams | 24% to 42% of the target graphs, 33% to 65% of the drafter graphs | the set of sequences in the round changes the recurrent state layout (`head`, `n_rs`, in place or gather) and the KV view, so `can_reuse` of the hybrid memory input fails; the layouts are too many to keep |

Variants tested (patch 0124 and a variant that also keeps one arena per input
layout; env switch bit mask, medians of 3 alternated rounds, change on against
off, spread in brackets):

| Variant | DFlash2 Thor | DFlash2 GB10 | MTP Thor | MTP GB10 |
|---|---|---|---|---|
| small partial-output ubatch arena (up to 64 tokens), MTP drafter excluded (0124) | 1 stream prose +3.6%, 8 streams code +4.6% (on 174 to 208, off 167 to 173), other two cells within 0.4% | 8 streams prose +3.3%, 8 streams code -3.9% (off 296 to 340, on 316 to 330), 1 stream +1.0% and -0.1% | 8 streams prose -4.4% (off 107 to 111, on 103 to 108), others within 0.7% | 8 streams code -2.1%, others within 1.1% |
| same, MTP drafter included | not run | not run | 8 streams code -6% | not run |
| same, plus one arena per input layout | 8 streams code +19% in 2 of 3 rounds, others within 2.2% | 1 stream code +2.7%, 8 streams code +4.8%, 1 stream prose +0.1% | 8 streams code -4.2%, others +0.3% to +1.9% | 1 stream -3.2% to -4.7%, 8 streams code -2.7%, 8 streams prose +4.6% |
| one arena per input layout alone | not run | not run | within 1% | not run |

Rebuilds of the DFlash2 verify graph fall by 75% to 95% (Thor, 399 to 57, 175 to
49 and 98 to 25 per cell), but the speed change is inside the spread of the cells
(3% to 5%, and GB10 DFlash2 8 streams code alternates between 296 and 340 tokens/s
with the switch off). The rule needs 2% in at least 2 settings with no cell worse
than noise, and GB10 is the baseline: one DFlash2 cell gains 3.3%, one loses 3.9%
and MTP loses 2.1% in one cell. Not carried. The patch and its switch
(`localai_stable_graph`) are on the branch `lane-stable-graph-wip` of the lane.

Exactness: plain greedy decode, 5 sequential and 8 parallel requests of 96 tokens,
text and top 3 log probabilities equal with the switch off (twice) and on (twice).
Drafted decode is not repeatable on this pin even with the switch off, so it cannot
prove anything.

What would pay: a graph whose key does not depend on the set of sequences in the
round (the recurrent range `head` and `n_rs`, the KV view), so that the 8 stream
MTP loop keeps one CUDA graph. That changes the graph itself, not how long it is
kept, and costs a state gather over the full range (about 0.5 GB per step at 8
sequences on this model), so it is not a small change.

## Measured (first-token latency, 512-token prompt, December 2026)

The idle prompt save is carried (rules below). The other numbers of the
same work follow.

Other numbers from the same work (DGX Spark, 20 requests, median first token):
`llama-server` drafting off 332 ms, stock llama.cpp 340 ms, LocalAI with
`spec_mode:off` 338 ms, LocalAI auto 368 ms, `llama-server` MTP 361 ms. The GPU
kernels of the 508-token pass sum to about 266 ms. A 29 ms gap with an idle GPU
sits between that pass and the 4-token tail pass: the host copy of the 63 MiB
context checkpoint (`update_tgt` resizes and zero-fills a fresh vector).

## Rules for 0138 (idle prompt save)

Scope: `tools/server/server-context.cpp`. A function that reads
`LLAMA_LOCALAI_IDLE_SAVE` once, a member `idle_saved_at` of `server_slot`, and one
loop in the idle branch of `update_slots()`, next to the write-behind of the disk
prompt cache. The loop calls `slot.prompt_save()` for each idle slot that holds
tokens and that was not offered to the cache since it last ended a request
(`t_last_used`), then `prompt_cache->update()`. The save at task start finds the
prompt in the cache and skips it. Nothing else changes: the same state goes to
the same cache, only earlier, while the server waits for work.

- A request that arrives while the save runs waits for it, at most the 28 ms it
  would have paid at task start, and not more than once per finished request.
- The loop runs only when the RAM prompt cache exists (`prompt_cache` is set).
- On a pin update, check that `prompt_save()` and `server_slot::t_last_used`
  keep their meaning, and that the idle branch still runs once per idle
  transition.

Tests: `bash tests/idle-save.sh llama-server model.gguf` runs the server with the
switch at `0` and at `1` over the same 12 requests (6 prompts twice, greedy) and
fails unless the replies are byte-identical. It needs a model and runs on any
backend.

### Measurements

DGX Spark (GB10), Qwen4 35B-A3B APEX I-Balanced v2, 512-token prompts that are not
in the cache, 20 requests per cell, median first token in ms, three rounds with
the two switch values alternated (switch 0, then 1, per arm and round):

| Arm | Switch 0 (r1 / r2 / r3) | Switch 1 (r1 / r2 / r3) |
|---|---|---|
| `llama-server`, drafting off | 333.6 / 334.2 / 333.2 | 307.6 / 309.9 / 305.6 |
| LocalAI, `spec_mode:off` | 338.1 / 337.8 / 337.0 | 313.0 / 310.5 / 310.0 |
| LocalAI, auto drafting (MTP) | 366.1 / 368.5 / 367.3 | 335.9 / 336.7 / 335.8 |

Faster in all nine pairs, by 24 to 32 ms (7% to 8%); the spread inside a column
is 1 to 3 ms. Jetson Thor, `llama-server` drafting off, 12 requests per arm:
538.7 to 525.0, 538.7 to 523.0 and 537.1 to 524.7 ms (12 to 16 ms faster). Thor
with LocalAI auto drafting is flat: 557.7 to 557.7, 555.7 to 562.0 and 559.1 to
558.9 ms.

Output: with drafting off (`llama-server` and LocalAI `spec_mode:off`) the SHA of
each of the 20 replies is the same with the switch at 0 and 1, in all three rounds
(each of the six runs gives the same 20 hashes). With auto drafting the replies of
three requests change from run to run, with the switch at 0 as well as at 1, so
the switch does not cause it.

## Rules for 0145 (huge pages for the host buffer of a state save)

- Scope: `llama_context::state_get_data` and `state_seq_get_data` (host path only; the on-device path is not touched), in `src/llama-context.cpp`, with the helper `src/localai-hugepages.h`. The call is made on the destination of a save before the first write. Spans under 4 MiB are left alone, and the range is cut inward to whole pages, so no byte outside the buffer is touched.
- It is a hint. A kernel with huge pages set to `never`, a refusal and a non-Linux host (`__linux__` and `MADV_HUGEPAGE` guard it, so MinGW and macOS compile it out) all take the upstream path.
- Free huge pages first. The free memory is read from `/proc/buddyinfo` before every hint (the huge page size is `transparent_hugepage/hpage_pmd_size`, 2 MiB when the kernel does not say). The hint is given only when the free blocks of the huge page size and larger, less the buffer, are at least 1 GiB and at least a quarter of all free memory. Two reasons. With `defrag` at `madvise` or `defer+madvise` a fault in a `MADV_HUGEPAGE` region that finds no free huge page runs memory compaction in the faulting thread; on a host with little free memory nearly every such compaction fails, and each save takes many times longer than with 4 KiB pages. And the kernel compacts in the background when less than about a tenth of the free memory is in huge blocks, until a fifth is (`vm.compaction_proactiveness` 20, the default); saves that fault huge pages during that time are slower too. The quarter keeps the hints above that level; with a higher `vm.compaction_proactiveness` the share is that value plus 5 points. An unreadable `/proc/buddyinfo` gives no hint. Measured below on an AMD integrated GPU with 30 GiB of RAM. Do not remove this check and do not lower the two limits without a measurement on a host whose free memory is fragmented.
- Exactness: it changes the memory backing of the destination only. Checkpoint hash, full-state hash, logits hash before and after a restore, and the hash of a second save after the restore are equal with the switch at 0 and 1, at 4,096 and 16,384 tokens on NVIDIA GB10 and Jetson Thor. The replies and the cache token counts of 14 requests in each of 3 rounds do not differ.
- Switch: `LLAMA_LOCALAI_CKPT_HUGEPAGES=0` or `off` turns it off. Unset or `auto` gives the hint when free huge pages exist (the rule above). Any other value, such as `1`, gives the hint always, as the patch did before the rule: use it only for A/B tests. On by default, because it is exact and measured faster. There is no model option; the name is in `notSwitches` of `patches_test.go`. Tests: `tests/ckpt-hugepages.sh` (replies) and `tests/ckpt-hugepages-policy.sh` (the rule, needs only a C++17 compiler, run after `prepare.sh`).
- Do not add a persistent pinned staging buffer in front of this (measured, below), and do not drop the second save: the two saves of a request are the upstream design (the offsets `4 + n_ubatch` and `4` from the end of the prompt) and hold different states.
- Interplay: the prompt cache (`--cache-ram`), paged serving and the idle save of 0138 all reach the same two functions, so they gain too; 0140 (rollback layout) is not involved.
- Numbering: 0145. The pin lane uses 0141 and 0144, and the N1 branch will use 0146 and 0147; gaps are fine. The patch touches `src/llama-context.cpp` only, near the includes and in the two save functions.

### Measured (December 2026, pin `80ca635e1`, public NVFP4 Qwen4-35B-A3B file, LocalAI-like flags: unified KV, `--cache-ram 4096`, idle save, 32 checkpoints of at least 256 tokens)

Upstream makes 2 checkpoint saves per request. On GB10 each one takes 24 ms (63 MiB), the idle save 62 ms (164 MiB) at 4,096 tokens and 154 ms (464 MiB) at 16,384, and a restore 8.3 ms. With the hint: 7.6, 20, 62 and 7.3 ms. A bare process with a fresh buffer: 23.5 ms, 9.55 ms with the hint, 8 ms with a reused buffer. On Jetson Thor (huge pages already `always`) the saves take 7.35 ms with and without the hint (3.3 ms with a reused buffer is the most any buffer trick can give there).

Median server prompt time, `prompt_ms`, three alternated rounds on GB10, upstream then hint, change per round:

| Scenario | Round 1 | Round 2 | Round 3 | Change % |
|---|---|---|---|---|
| No reuse, 4,096 | 1201.7 / 1170.6 | 1203.3 / 1183.5 | 1204.2 / 1178.9 | -2.6, -1.6, -2.1 |
| No reuse, 16,384 | 4437.6 / 4384.4 | 4437.9 / 4441.6 | 4454.4 / 4439.8 | -1.2, +0.1, -0.3 |
| Reuse 4,096, first request | 1176.1 / 1126.6 | 1166.4 / 1150.1 | 1170.3 / 1145.5 | -4.2, -1.4, -2.1 |
| Reuse 4,096, second (restore) | 156.1 / 130.9 | 159.8 / 129.1 | 160.9 / 127.8 | -16.1, -19.2, -20.6 |
| Reuse 4,096, third (restore) | 112.0 / 81.0 | 105.6 / 92.4 | 110.2 / 83.0 | -27.7, -12.5, -24.6 |
| Reuse 16,384, first request | 4443.9 / 4384.5 | 4435.9 / 4467.7 | 4459.1 / 4441.0 | -1.3, +0.7, -0.4 |
| Reuse 16,384, second (restore) | 159.3 / 126.0 | 152.2 / 126.3 | 155.6 / 127.1 | -20.9, -17.0, -18.3 |
| Reuse 16,384, third (restore) | 59.8 / 45.0 | 58.5 / 43.5 | 59.4 / 44.8 | -24.8, -25.6, -24.7 |

Six of the eight cells are faster in every round. In the other two one round is not (no reuse 16,384 round 2 +0.1%, reuse 16,384 first request round 2 +0.7%), both inside the noise of a 4.4 s prompt. The reply text of all 14 labels and the token counts do not differ.

Jetson Thor, same three rounds, 14 labels: neutral. No-reuse prompts change by -0.3 to +0.2%, first requests by -0.5 to +0.3%; the restore requests (140 to 250 ms) swing from -3.1% to +9.1% in both directions, which is the noise of that size on this device (the first run of the arms, before the final build, swung the same way). The replies, token counts and hashes are identical. The hint is not faster on Thor, so on Thor the patch is a no-op that costs one `madvise` call per save.

Not carried: a persistent pinned staging buffer (`cudaHostAlloc`, copy per chunk, then `memcpy` to the checkpoint). On Thor it was exact and 1 to 7% faster on restores, but only 0.15% per request. On GB10 it was slower in the server (checkpoint save 33.5 ms against 24.3 ms, because the `memcpy` takes the page faults the registration had taken; no-reuse +1.8% and +1.3% at 4,096 tokens, +0.9% and +0.3% at 16,384, restore requests +7 to +20%). The same huge-page hint placed inside `batch-copy.cu`, after the save has started to write, did not help on GB10 (23.5 ms against 23.2 ms); so the hint goes before the first byte is written (the cause was not isolated further). This closes the "pinned staging was not tried" line of the previous section.

### Measured: the hint without free huge pages (December 2026, AMD Strix Halo, Radeon 8060S, gfx1151, HIP, 30 GiB of host RAM)

The first version of this patch gave the hint always. On this host it made the first token of Qwen4-35B-A3B later than stock `llama-server` of the same pin: 8 slots, unified KV, `--cache-ram` 8192, requests one right after the other, 4 prompts of 512 tokens together (D4) and one prompt of 4,096 tokens (P4096). The host had 9 GiB of free memory when the server started, and only 2.2 GiB of it in free blocks of 2 MiB or more. The warm-up requests and the first cells used those blocks. From then on each save ran failed compactions: `compact_stall` grew by 400 to 700 in one cell and `thp_fault_fallback` by 120 to 230, against 0 with `LLAMA_LOCALAI_CKPT_HUGEPAGES=0` and 18 in a whole stock run. The verbose server log shows where the time went: a prompt-cache save of 146 MiB took 170 to 375 ms (stock 75 ms), a save of 166 MiB 270 to 440 ms (stock 23 ms), and a 63 MiB context checkpoint 40 to 470 ms (stock 9 to 17 ms). The idle save of 0138 runs when a request ends, so the next request waited for it.

Median time to first token in ms, one server per value, the same sequence of 17 cells (3 x P512, 3 x D2, 3 x D4, 3 x P4096, 3 x D4, 2 x P4096), `cache_prompt` off. Two servers per column; the stock and auto columns are from one run, always and off from the runs before it on the same host:

| Cell | stock | hint always (old) | hint off | hint auto (this rule) |
|---|---|---|---|---|
| D4 after D4 (n=4) | 1989 / 1967 | 3560 / 3170 | 1868 / 1803 | 1784 / 1788 |
| P4096 after D4 (n=2) | 3599 / 3603 | 4669 / 4774 | 3414 / 3345 | 3344 / 3373 |
| P4096 after P4096 (n=3) | 3352 / 3323 | 3901 / 3956 | 3139 / 3123 | 3126 / 3131 |

With the rule the hint was given while the free huge pages were over 1 GiB and a quarter of the free memory, and not after that: no compaction stall and no background compaction in any cell, and the same times as with the hint off (within 1%). With `cache_prompt` on (one server each): first requests of D4 1802 / 1795 ms with the rule, 1912 / 1916 stock; the first P4096 3402 against 3667; with the hint always the repeated P4096 after D4, a cache hit, took 1135 ms against 372 with the rule and 376 stock. The hint itself gains nothing on this host (HIP copies the state without `cudaHostRegister`), so the rule only removes the loss here. A pause of 3 s between requests hides the wait for the idle save but not the slow checkpoints (P4096 prompt time 3569 ms with the hint always, 3104 ms off).

Why a share of the free memory and not only the 1 GiB reserve: Llama 3.1 8B (Q3_K_M) on the same host, 16 GiB free and 1.5 GiB of it in huge blocks. With only the reserve the hint was given, the kernel began to compact in the background (4 million pages scanned in a cell, no stall), and the prompt time of two D4 cells rose from 1650 ms to 1882 and 2210 ms. With the quarter no hint was given in that state, nothing was compacted, and D4 after D4 was 2251 / 2245 ms against 2282 / 2308 for stock. A second run with the hint always showed the same once more: the free huge blocks fell under a tenth of the free memory, the kernel compacted, and one D4 cell took 2745 ms against 2200. The cost of the quarter: when the hint is not given, the first token of one 512-token prompt of this model is about 20 ms later (458 to 470 ms against 439 to 446 with the hint; stock 436 to 450).

## Measured and not carried (host registration of the batched state copy, December 2026)

`ggml_cuda_batch_copy_mapping` (`ggml-cuda/batch-copy.cu`, upstream) registers the
host range of each batched state copy with `cudaHostRegister` and releases it
after. An nsys trace of a 512-token prompt on DGX Spark and Jetson Thor shows
that call at 20.6 ms (24.5 ms with MTP) inside the prompt checkpoint, with the GPU
idle, in front of every first token. One call per save: `llama_io_write_host`
makes one `ggml_backend_tensor_get_n` call over a 63 to 76 MiB span, and most of
its reads are over 128 KiB, so they take the `cudaMemcpyAsync` path, not the
kernel.

Tried: when the device reports `cudaDevAttrPageableMemoryAccess` and
`cudaDevAttrPageableMemoryAccessUsesHostPageTables` (both set on GB10 and Thor),
use the host pointer as it is and register nothing. A standalone test of a 64 MiB
copy favours it: register, kernel and unregister take 8.8 ms (GB10) and 3.0 ms
(Thor); the direct kernel takes 0.7 ms; a pinned staging buffer plus `memcpy`
takes 4.7 ms and 4.0 ms. In the server it is slower, in every cell. Median first
token, 512-token prompt, 20 requests per cell, registration (old) then direct
(new):

| Device, arm | Rounds | Registered | Direct |
|---|---|---|---|
| GB10, `llama-server` drafting off | 3 | 307.0 / 307.4 / 308.1 | 314.4 / 324.8 / 317.2 |
| GB10, LocalAI `spec_mode:off` | 3 | 311.7 / 313.1 / 314.0 | 321.5 / 319.2 / 319.9 |
| GB10, LocalAI auto drafting | 3 | 337.4 / 338.6 / 338.4 | 344.4 / 340.9 / 346.4 |
| Thor, `llama-server` drafting off | 1 | 523.7 | 530.8 |
| Thor, LocalAI `spec_mode:off` | 1 | 529.9 | 533.3 |
| Thor, LocalAI auto drafting | 1 | 540.4 | 552.9 |

The direct copy is 2 to 17 ms slower in all 12 pairs, with the same reply hashes
(LocalAI auto drafting on GB10 differs between runs, as without the change). The
20 ms in the server is not the registration call alone: the same call takes 2.2 ms
(Thor) and 5 to 8 ms (GB10) in a bare process with a fresh 64 MiB vector. Not
carried. Pinned staging was tried later and not carried either, and what removes
the cost is 0145 (see Rules for 0145).

## Rules for 0140 (CUDA convolution during prefill, rollback layout)

With drafting on, the recurrent layers of Qwen4 keep the last convolution
columns of every ubatch for rollback (`rs_replay`). The graph for that layout is
GET_ROWS of the history, CONCAT with the projection, a store of the last columns,
TRANSPOSE, CONT, SSM_CONV and SILU. `ggml_cuda_try_fuse_ssm_conv_hist` fused it
only for 32 tokens or fewer. Patch 0140 adds the long case. It reuses the tile
kernel of 0109 (`localai_ssm_conv::prefill_hist`): tile 0 reads the three window
columns from the history rows named by the column index tensor, later tiles read
them from the projection, and the last `n_dst` projection columns are stored back
into the history in place. The tap order and the sum order are those of 0109, so
the output is identical.

- The same shape limits as 0109 apply (512 to 2,048 tokens per sequence, one to
  four sequences, 8,192 channels, float32, weights 16-byte aligned), plus
  `1 <= n_dst <= tokens` and a history with one row per channel.
- `LLAMA_LOCALAI_SSM_CONV_PREFILL=0` turns off both layouts. `LLAMA_LOCALAI_SSM_CONV_HIST=0`
  turns off only this one (default on). It is a backend-only A/B switch, listed in
  `notSwitches`, with no model option.
- Without drafting the layout is the one of 0109 and nothing changes.
- On a pin update, check that `ggml_cuda_try_fuse_ssm_conv_hist` still matches the
  graph of `build_conv_state_replay` and that the history is still written in place.

After `prepare.sh`, apply the cases of 0109 and then the cases of 0140.

```sh
patch -d llama.cpp -p1 < patches/tests/0109-ssm-conv-prefill.diff
patch -d llama.cpp -p1 < patches/tests/0140-ssm-conv-hist-tests.diff
```

Run `test-backend-ops test -b CUDA0 -o SSM_CONV_STATE` with
`LLAMA_LOCALAI_SSM_CONV_HIST` set to `0` and `1`. The four new cases (2,048 tokens,
the 2,044-token tail with a 12,288 stride, four sequences and three sequences)
use `replay=1`. The kernel trace must show `prefill_hist` for them and `concat_cont`
plus `ssm_conv_long_token` with the switch at `0`.

### Measurements for 0140

Qwen4 35B-A3B NVFP4, MTP head in the text file, one slot, 2,048-token ubatches,
greedy. Three rounds, arms alternated inside each round, the same binary, one
fresh server per arm. Prompt rate is the median change of prompts at 4,096 and
16,384 tokens. Short decode is the mean of five short prompts, long decode the
mean of four prompts of 4,096 and 16,384 tokens that quote their context.

| GPU | Drafting | 4,096 tokens | 16,384 tokens | Short decode | Long decode | Rounds faster |
| --- | --- | ---: | ---: | ---: | ---: | --- |
| NVIDIA GB10 | `n2` fixed | +5.47% | +5.76% | −0.30% | +0.04% | 3 of 3 |
| NVIDIA GB10 | auto | +5.74% | +5.68% | −0.36% | +0.13% | 3 of 3 |
| Jetson Thor | `n2` fixed | +4.33% | +4.19% | +0.50% | −0.14% | 3 of 3 |
| Jetson Thor | auto | +4.41% | +4.17% | −0.43% | +0.22% | 3 of 3 |

With fixed drafting every text, and every draft and accepted count, is identical with and
without the switch (GB10 round 3 of the switch-off arm drafted 665 tokens instead of 615
with the same text and one 5% slower decode in the baseline; the other rounds are within
1%). Automatic drafting on GB10 does not repeat between runs, with or without the
change, so its texts are not compared. Prompt rate without drafting, for scale:
GB10 2,964 and 3,126, Thor 1,600 and 1,664 tokens per second. With drafting and
without 0140 GB10 drops to 2,648 and 2,726 (−10.7% and −12.8%), with 0140 to
2,788 and 2,873 (−5.9% and −8.1%). Thor drops 8.6% and 10.0% without 0140, 4.8%
and 6.2% with it. The generated text with drafting off matches the text of the
unmodified build.

Kernel time of one 16,384-token prompt on Jetson Thor (Nsight Systems): drafting
off 9,917 ms in 25,020 launches; drafting on 10,858 ms in 28,007; drafting on with
0140 10,404 ms in 27,287. The `concat_cont` kernels of drafting on cost 324 ms, the
`ssm_conv_long_token` kernels 164 ms and the transposes 155 ms; with 0140 they cost
33, 0 and 10 ms. The compile for
SM80 and SM86 passes with CUDA 12.6 and 13.0, and a syntax check with HIP passes.
After the pin moved to `80ca635e1`, three more alternating rounds on NVIDIA GB10
with fixed drafting gave +5.05% at 4,096 tokens and +5.59% at 16,384 (every round
faster), decode −0.71% and +0.52% (noise), identical texts and draft counts.

## MTP prompt window (measured, not carried)

With MTP the head runs a prompt pass over every target ubatch (about 4% of a
16,384-token prompt: `mul_mat_q` +222 ms and `flash_attn_ext` +63 ms on Jetson Thor).
An exact way to cut it is to run the head only on the last K positions of the
prompt: the target verifies every draft token, so the text cannot change, and a
sequence that restarts after a gap is already a supported state (`spec_fill_gaps`).
A patch added `LLAMA_LOCALAI_MTP_PROMPT_WINDOW=K` (positions before `n_prompt - K` are
skipped and the draft memory of the sequence is cleared). It cut the prompt cost but
it also lowered acceptance on prompts that quote their context, because the head
no longer sees the early part of the prompt:

| Device | Window | 16,384-token prompt rate | Long decode | Accepted of drafted |
| --- | ---: | ---: | ---: | --- |
| NVIDIA GB10 (3 rounds, auto) | off | 2,873 | 75.0 | 448 of 541 |
| NVIDIA GB10 (3 rounds, auto) | 1,024 | 2,999 (+4.4%) | 67.7 (−9.7%) | 356 of 471 |
| Jetson Thor (1 round) | off | 1,500 | 59.9 | 410 of 507 |
| Jetson Thor (1 round) | 1,024 | 1,575 (+5.0%) | 55.2 (−7.8%) | 350 of 456 |

Short prompts lose nothing. The loss is in the decode of long prompts, which breaks the rule
that decode must not get worse. Not carried. Other options that were measured or
costed: a window of 256 on Jetson Thor (the same prompt gain, a similar loss of acceptance); skipping the tap
outputs of the target in the window (about 0.4%, and it needs a new graph input, not
worth it); deferring the head's prompt KV to the first decode step (the same compute,
later). What is left of the cost of MTP after 0140 is the head's own pass
(about 4%) and about 230 ms of idle gaps in the 16,384-token prompt, from a host
synchronisation that reads the pending row of each ubatch (`cudaStreamSynchronize`
113 calls against 45 without drafting). A device-to-device copy of that row would
remove the gaps. That is not implemented.
## Rules for 0134 and 0135 (the prefill framework)

Scope: the CUDA backend. 0134 is the framework, 0135 its self-test family.
Later fusions are new files on top of 0134 and do not touch upstream files.

### What runs where

- New files: `localai-pf.cuh` (API version 1), `localai-pf-state.cuh`,
  `localai-pf-registry.cu` (registry, switches, report), `localai-pf-image.cu`
  (activation images, MMQ reader checks, the `MUL_MAT_ID` gather).
- A family is one file, `localai-pf-fam-<name>.cu`, with a function
  `localai_pf_family_<name>()` that calls `localai_pf_register`. LocalAI builds
  ggml-cuda as a static library, which drops an object file that nothing
  references, so `prepare.sh` writes `localai-pf-families.inc` with one
  `LOCALAI_PF_FAMILY(<name>)` line per family file, and the registry calls each.
- A family names its anchor op (the first node of the run; not `MUL` or `GLU`,
  whose `extra` upstream's convert scratch uses), its exactness class
  (`EXACT`, `SHAPE` or `NUMERICS`), its switch, a priority and the GPUs it runs
  on, and gives a `match` and a `launch` function.
- A provider computes a whole `MUL_MAT`, `MUL_MAT_ID` or `GATED_DELTA_NET`.

### Hooks

All are marked `LocalAI 0134`. The upstream-file diff is 30 lines (limit 60):

| File | Hook |
|---|---|
| `common.cuh` | one forward declaration and one pointer in `ggml_backend_cuda_context` |
| `fusion.cu` | include, one call at the top of `ggml_cuda_try_fuse` |
| `ggml-cuda.cu` | include; `graph_optimize` plans images; the end of `graph_compute` drops them; the destructor frees the state; providers at the top of `ggml_cuda_mul_mat`, `ggml_cuda_mul_mat_id` and the `GATED_DELTA_NET` case; proc address `ggml_backend_localai_pf_report` |
| `mmq.cu` | include; the dense path takes the image instead of quantizing src1; the `MUL_MAT_ID` path gathers its rows from the image |
| `tests/test-backend-ops.cpp` (test diff) | include `localai-pf-tests.inc`, add its cases |

### The activation image

- `graph_optimize` matches each family that is on and reserves the image with
  the scheduler's `add_scratch` (as upstream's convert scratch of #34122), live
  from the producer to its last reader. The scratch is linked from the anchor
  node's `extra`, because the scheduler computes a view of the original graph,
  not the copy that holds the scratch node.
- A graph computed without `graph_optimize` (test-backend-ops) takes its images
  from the CUDA pool, freed at the end of `graph_compute`.
- A reader takes an image only when it is in the same `graph_compute` call, on
  stream 0, the same data pointer, shape and format (q8_1 MMQ with the ds layout
  of the reader's weight type). In every other case it quantizes as upstream.
- The format values (`1<<16` plus the ds layout) are those of upstream #34719.

### Switches

- `LLAMA_LOCALAI_PREFILL_FUSION` (model option `localai_prefill_fusion`), read
  once: `0` all `EXACT` families off, `1` all on, unset (or `auto`) the families
  marked for auto, on NVIDIA GB10 and Thor only.
- `LLAMA_LOCALAI_PF_<NAME>=0` or `=1` turns one family off or on, for A/B runs.
  It has no model option.
- A `NUMERICS` family (its output can differ from the unfused path) is never
  covered by `localai_prefill_fusion`. The change that adds it adds its own
  variable and model option, with the default on only where it measured
  faster, and a row in this file that says that it changes output.
- `LLAMA_LOCALAI_PF_TRACE=1` logs each fire and each image read.
- The patch report has a `localai_prefill_fusion` row per device: `not_used`
  when no exact family runs on the device, else `on` or `off`, with the families
  that are on and off and their planned and fired counts.

### Upstream #34719

ggml-org/llama.cpp#34719 (open, MIT) writes MMQ images from the fused gate/up
GLU. It does not apply to the pin: its base is 24 commits later and contains
#34513, which moved the MMQ code to `mm.cu`, `mmq-config.cuh` and
`quantize-types.cuh` (10 of 11 hunks in `mmq.cuh` and 4 of 7 in `mmq.cu` fail).
0134 is not a backport of it. It uses the same format codes, so once the pin
contains #34719 the dense lookup and the gather can move onto upstream's lookup
and the hook in `mmq.cu` shrinks.

### Tests

- `PF_RMS_MUL_Q8`: the family against the CPU (dense readers, `MUL_MAT_ID`
  readers, the three ds layouts, a case too small to fire).
- `PF_RMS_MUL_Q8_EXACT`: one graph with the fused copy and an unfused copy (a
  `SCALE` by 1 in front of the readers stops the match); both halves of the CUDA
  output must be equal bit by bit.
- `pf-check.sh` checks a pin bump: the series applies without fuzz, each hook is
  there once, the CUDA build passes and the `PF_` cases pass with the switch at
  `0` and `1`.

### Recipes

`prefill_recipes.h` lists per model architecture the families that should fire
and a chunk hint. After a load `grpc-server.cpp` compares the report of the
framework with the recipe of the model's architecture and logs a warning (and
puts it in `engine_defaults`) when a listed family planned nothing. The list is
empty for now; the changes that add families fill it.

## Rules for 0146 (int8 W8A8 for more dense projections of a prompt batch)

Status: carried, one switch, automatic when unset: on for Jetson Thor and GB10, off on every
other GPU. It changes the output, so by the decision of 2026-12-16 it is behind a switch, and
the Maximum level of Faster prompts turns it on. From 2026-12-25 it is also the Auto default on
Jetson Thor and GB10, the two devices where its change of the output was measured inside the
floor below (a step of the Maximum level may be on by default where it was measured at the
floor). Every other GPU, discrete cards such as the RTX 5090 included, keeps MMQ unless the
switch is set to 1, because none was measured. The figures below are for one model
(Qwen4-35B-A3B, public NVFP4 file) on two devices.

Scope: the CUDA backend, `localai-int8-dense.cuh` and `localai-int8-dense-policy.cuh` of
0122 and one line in `localai-patch-report.cu`. HIP and MUSA compile the stub of 0122.

Why. 0122 runs `attn_qkv_gate`, `attn_q`, `attn_output` and `ssm_out` as an int8 GEMM. A
GGUF that keeps the attention input projections as two tensors (`attn_qkv` and `attn_gate`;
the public NVFP4 file of Qwen4-35B-A3B does) and every shared expert projection stayed on
MMQ, at 22 to 59 TOP/s against 127 TOP/s for the int8 GEMM of 0122 on `ssm_out` and
`attn_output` (16K prompt, NVIDIA GB10).

Switch. `LLAMA_LOCALAI_INT8_DENSE_WIDE`, read once. Unset: `1` on Jetson Thor (compute
capability 11.0) and GB10 (12.1), off elsewhere. `0`: off. `1`: the groups below that measured
within the limit. Any other number is a bit mask, for tests only:
2 attention (`attn_qkv`, `attn_gate`, `attn_k`, `attn_v`, indexer `q_proj` and `k_proj`),
4 shared expert, 8 the hyper-connection matrices (down and up), 16 blocks below block
8 for every group that is on. `1` is 2 and 4. `LLAMA_LOCALAI_INT8_DENSE=0` runs MMQ everywhere
and wins over this switch. The patch report of 0090 says `localai_int8_dense_wide` on, off or
not used.

Quality, `llama-perplexity` on a 400 kB markdown text, 3 chunks of 4096 and 1 chunk of 16384
tokens, ub 2048, the default stack (0122 on, 0146 off) as the reference. Mean KL and top-1
agreement. NVIDIA GB10:

| Change against the reference | KL 4K | Top-1 4K | KL 16K | Top-1 16K |
|---|---|---|---|---|
| same binary again | 0.0167 | 97.30% | 0.0000 | 100.00% |
| ub 1024 instead of 2048, no switch (the floor) | 0.0401 | 92.98% | 0.0535 | 93.25% |
| `LLAMA_LOCALAI_INT8_DENSE=0` (0122 off) | 0.0382 | 93.50% | 0.0498 | 93.44% |
| **0146 on (`=1`, masks 2 and 4)** | **0.0390** | **93.44%** | **0.0528** | **93.43%** |
| 0146 on, 0147 quantiser, share and tile off | 0.0390 | 93.44% | 0.0528 | 93.43% |

The arm that writes the reference logits differs from every later run at 4K (the first row;
all later runs agree with each other bit for bit, and the 16K row is exactly 0). Any change of
rounding size gives a mean KL of 0.038 to 0.040 at 4K and 0.050 to 0.054 at 16K on this
text, so the floor is the arm "ub 1024" (0.040 and 0.053). 0146 on is 0.039 and 0.053: inside
the floor. The criterion was a mean KL no more than 0.01 above the floor. The earlier group
test (before the rebase onto 0139 and 0140) put the hyper-connection group and the blocks
below 8 above the others (mean KL 0.051 and 0.065 for all groups) without a faster 16K
prompt, so they are not part of `1`. Perplexity differs by less than 0.5% from the
reference in every arm. Jetson Thor, same text:

| Change against the reference | KL 4K | Top-1 4K | KL 16K | Top-1 16K |
|---|---|---|---|---|
| `LLAMA_LOCALAI_INT8_DENSE=0` (0122 off) | 0.0112 | 96.26% | 0.0128 | 96.62% |
| **0146 on (`=1`)** | **0.0128** | **95.52%** | **0.0131** | **96.47%** |

A test with random data (`test-int8-dense`) gives a relative RMS error of 0.012 for MMQ and 0.05
for the int8 path on the shapes of the model.

Speed, `llama-server`, one prompt, `n_predict` 1, three rounds with the arms in turn (tok/s,
median of the rounds; the first 4K request of every arm is not counted, it builds the int8 rows).
NVIDIA GB10:

| Arm | 4096 tokens | 16384 tokens |
|---|---|---|
| 0146 off (default) | 3505 | 3775 |
| `LLAMA_LOCALAI_INT8_DENSE=0` | 3458 (-1.3%) | 3702 (-1.9%) |
| **0146 on (with 0147)** | **3664 (+4.5%)** | **3927 (+4.0%)** |
| 0146 on, 0147 quantiser, share and tile off | 3625 (+3.4%) | 3840 (+1.7%) |

Every round with 0146 on was faster than the same round of the default (4K +3.8% to +5.2%,
16K +4.0% to +4.5%). The run of the default twice gives 3505 and 3499 at 4K and 3775 and
3766 at 16K. Jetson Thor:

| Arm | 4096 tokens | 16384 tokens |
|---|---|---|
| 0146 off (default) | 1629 | 1764 |
| `LLAMA_LOCALAI_INT8_DENSE=0` | 1592 (-2.2%) | 1720 (-2.5%) |
| **0146 on (with 0147)** | **1715 (+5.3%)** | **1864 (+5.7%)** |
| 0146 on, 0147 quantiser, share and tile off | 1722 (+5.7%) | 1861 (+5.5%) |

Speed on the stack of 2026-12-25 (0320, 0322 and 0327 in the series), Jetson Thor, `llama-server -ub 2048
-fa on`, prompt processing in ms, mean of 2 rounds with the arms alternated (round 1 / round 2):

| Prompt tokens | 0146 off | 0146 on |
|---:|---|---|
| 512 | 500.7 (498.7 / 502.6) | 477.8 (472.6 / 482.9), -4.6% |
| 4096 | 2317.9 (2320.8 / 2315.0) | 2188.9 (2185.2 / 2192.6), -5.6% |
| 16384 | 9336.8 (9338.7 / 9334.9) | 8845.4 (8860.1 / 8830.8), -5.3% |

Every round with 0146 on was faster. Quality on the same stack, Jetson Thor, the text and chunks
above, against the output with 0146 off (mean KL and top-1):

| Change against the reference | KL 4K | Top-1 4K | KL 16K | Top-1 16K |
|---|---|---|---|---|
| Qwen4-35B-A3B, ub 1024 instead of 2048 (the floor) | 0.0241 | 96.09% | 0.0157 | 96.69% |
| **Qwen4-35B-A3B, 0146 on** | **0.0245** | **96.04%** | **0.0162** | **96.61%** |
| NemoChonk Nano, ub 1024 instead of 2048 (the floor) | 0.0041 | 98.22% | 0.0029 | 98.40% |
| **NemoChonk Nano, 0146 on (the shared expert)** | **0.0054** | **98.05%** | **0.0039** | **98.08%** |

Both are within 0.01 of the floor, the criterion above. 0327 on top of 0146 gives the same
numbers bit for bit. On Qwen4-35B-A3B the greedy replies (16 tokens) of the 4K and the 16K prompt differ
with 0146 on and off.

NemoChonk Nano on the same device and harness (its shared expert takes the int8 path; 0327 does
not act on this model and is on in the second column):

| Prompt tokens | 0146 off | 0146 on |
|---:|---|---|
| 512 | 853.2 (850.9 / 855.6) | 778.8 (775.0 / 782.7), -8.7% |
| 4096 | 4292.8 (4296.3 / 4289.4) | 3790.3 (3797.4 / 3783.2), -11.7% |
| 16384 | 17421.0 (17430.8 / 17411.1) | 15450.8 (15468.8 / 15432.8), -11.3% |

Every round was faster. The greedy reply of the 4K prompt (16 tokens) is the same with 0146 on
and off; the one of the 16K prompt differs.

GB10 (DGX Spark) on the same stack, with the capped clocks (2184 to 2190 MHz under load), 0327 on
in both columns (prompt ms, mean of 2 alternated rounds):

| Prompt tokens | Qwen4, 0146 off | Qwen4, 0146 on | NemoChonk Nano, 0146 off | NemoChonk Nano, 0146 on |
|---:|---|---|---|---|
| 512 | 228.6 (227.9 / 229.3) | 221.1 (216.3 / 225.9), -3.3% | 441.8 (438.6 / 444.9) | 416.3 (414.8 / 417.9), -5.8% |
| 4096 | 1127.9 (1130.0 / 1125.8) | 1087.1 (1091.4 / 1082.7), -3.6% | 2308.3 (2319.0 / 2297.6) | 2112.2 (2130.4 / 2094.0), -8.5% |
| 16384 | 4419.6 (4431.3 / 4407.9) | 4244.0 (4242.1 / 4245.8), -4.0% | 9143.9 (9134.7 / 9153.1) | 8414.4 (8427.4 / 8401.4), -8.0% |

Every round was faster. Quality on GB10 against the output with 0146 off:

| Change against the reference | KL 4K | Top-1 4K | KL 16K | Top-1 16K |
|---|---|---|---|---|
| Qwen4-35B-A3B, ub 1024 (the floor) | 0.0918 | 92.53% | 0.0612 | 93.48% |
| **Qwen4-35B-A3B, 0146 on** | **0.0965** | **92.09%** | **0.0559** | **94.07%** |
| NemoChonk Nano, ub 1024 (the floor) | 0.0869 | 92.04% | 0.0502 | 94.18% |
| **NemoChonk Nano, 0146 on** | **0.0840** | **92.84%** | **0.0493** | **94.05%** |

Within 0.01 of the floor at every point; the floor on GB10 is higher than on Thor.

Upstream invariants. The class of a matmul is read from the name of its weight tensor; a
GGUF that merges or renames the tensors changes the class, and a name that matches no class
stays on MMQ.

Tests: apply `patches/tests/0146-int8-dense-wide-tests.diff` and build `test-int8-dense`. It has
cases for each name above. Run it with `LLAMA_LOCALAI_INT8_DENSE_WIDE` at `0`, `1` and `30`
(20 of 20 cases pass at each value on GB10 and on Thor); the cases that must stay on MMQ stay at
an error of 0.012. `LLAMA_LOCALAI_TEST_BENCH=1` prints the time and TOPS of the model-size cases.

## Rules for 0147 (faster launch path of the int8 dense projections)

Status: carried, on, no editor switch, no change of the output. Three changes of the code of 0122 and 0146:
a warp quantises one token with the row in registers (K of 256 to 4096; the block kernel stays
for other K), the int8 image of an activation is kept for the next matmul that reads the same
tensor on the same stream and is dropped at the start of every graph (`localai_int8_dense_graph_begin`
in `ggml-cuda.cu`, next to the reset of 0125), and the token tile is 64 for every batch. The
int32 sums do not depend on the tile and the quantiser has the same expressions, so the bytes are
the same. The image is not reused while a stream is captured.

Why it is on. The test of 2026-12-19 on the tree with 0139 and 0140: with the three test
switches off (`LLAMA_LOCALAI_INT8_DENSE_QUANT=0`, `_SHARE=0`, `_BN=128`) the mean KL, perplexity
and top-1 agreement of every arm are the same to the last printed digit as with them on, on GB10 and
on Thor, at 4K and at 16K. With 0146 on, GB10 reads 4096 tokens 1.1% faster and 16,384 tokens
2.3% faster (every round faster: 4K +0.6%, +1.7% and +1.1%; 16K +2.3%, +2.5% and +2.2%). With 0146
off, where only the four tensors of 0122 use the path, the difference is inside the noise of
the run (4K between -0.3% and +0.1%, 16K +0.1% to +0.3%). On Jetson Thor the difference is inside
the noise (4K -0.4%, 16K +0.2%).

Micro-benchmark, T=2048, GB10, TOPS with the quantiser included:

| Shape | MMQ | tile 128 | tile 64 |
|---|---|---|---|
| attn_qkv 2048x8192 | 59.0 | 85.3 | 93.7 |
| attn_gate 2048x4096 | 52.4 | 74.1 | 80.1 |
| ffn_up_shexp | 25.8 | 36.3 | 38.8 |
| ffn_down_shexp | 28.9 | 36.2 | 37.6 |
| ssm_out 4096x2048 | 69 | 69 | 72.5 |
| attn_k | 27.6 | 42.2 | 44.8 |

Tile 64 gives two blocks per SM and removes the wave loss of 128 columns on 48 SMs.

## Rules for 0149 (one warp per row for the NVFP4 experts of one token)

Status: carried, automatic when unset (on for GB10 and Jetson Thor), editor switch
`localai_nvfp4_mmvq_geom` in the row "Faster replies", no change of the output.

What it does. For one token, the NVFP4 expert matmul (`mul_mat_vec_q` with `ids`, `ncols_dst` 1,
the fused gate/up path included) ran with a block of 2 or 4 warps per group of rows. On the public
NVFP4 file of Qwen4-35B-A3B (256 experts, top 8, gate and up 2048 by 512, down 512 by 2048) that
reached 139 GB/s of a bound near 245 GB/s on Jetson Thor. The new geometry is one warp per row
(template parameters `localai_nwarps` 1 and `localai_rows` 1 of 0026, header
`localai-mmvq-nvfp4-geom.cuh`). Lane l of the warp reads block l/2 + 16n in trip n. That is the
block that lane l of warp n reads in the single trip of the upstream kernel, so the partial sums
reach the final sum in the same order, ((w0 + w1) + w2) + w3, and the idle warps of the upstream
kernel only add zeros. This holds only where the upstream kernel covers the row in one trip, so the
new geometry is used for rows of 2048 columns or less (32 NVFP4 blocks); longer rows, other types,
the dense matvec and `ncols_dst` above 1 keep the upstream launch. Prefetch, PDL and the fusion
of gate, up and SwiGLU are the same code.

Where it runs. Unset: GB10 (compute capability 12.1) and integrated Jetson Thor (11.0) only. The
RTX 5090 (12.0) matches neither, so it keeps the upstream geometry; `=1` forces the new one there
for a test. Other GPUs were not measured and keep the upstream geometry.

Exactness.

- `test-backend-ops -o MUL_MAT_ID` with the added cases (`patches/tests/0149-nvfp4-mmvq-geom-tests.diff`:
  NVFP4 with m 512 and k 2048, m 2048 and k 512, m 333 and k 1024, k 4096 for the long-row
  fallback, and a strided view; with and without skip and the two scale granularities) passes 1716 of 1716 on GB10 and on
  Thor, with `=0` and with the default.
- Logits hash of a greedy decode of 3 prompts, 256 tokens each, every step hashed: GB10
  `f8cb5950449de7d6`, Thor `d9274ebcb4210c7d`, the same with `=0` and with the default, twice each.
- Greedy text of 5 prompts, 256 tokens, one stream: the same with the switch off and on in every
  round on Thor, with and without a fixed draft depth of 3 (draft count and accepted count equal).
  The adaptive MTP controller times itself, so its text differs between two runs of the same
  geometry; it is not a test.

Speed, real server, 5 prompts of 256 tokens, 1 stream, tok/s, 3 rounds, off and on alternated
(plain = no drafting):

| Arm | Thor, round 1 / 2 / 3 | GB10, round 1 / 2 / 3 |
|---|---|---|
| plain, off | 40.1 / 39.9 / 39.9 | 57.5 / 57.2 / 57.6 |
| plain, on | 47.8 / 47.8 / 47.8 | 60.0 / 59.6 / 59.6 |
| plain, change | +19.1% / +19.8% / +19.9% | +4.2% / +4.2% / +3.4% |
| MTP controller, change | +8.3% / +2.4% / +4.8% | +4.8% / +4.5% / +3.2% |
| MTP fixed depth 3, change | +0.3% / +0.4% / +0.1% | +0.9% / -10.1% / +9.3% |

Every plain and controller round was faster on both machines. The fixed-depth cell on GB10 is noise: its own off arm moved from 91.3 to 90.7 to 83.5
between rounds, because the acceptance of a prompt changes with the text the run lands on (the
logits are exact, the hash test above). On Thor it is flat. Two streams in one
server (aggregate tok/s) are inside the noise: Thor plain +0.5%, -0.4%, +0.1%, GB10 plain +0.1%,
-1.3%, -1.1% (the off arm itself moved 91.4 to 93.8). The p99 gap between two tokens of one
stream, plain: Thor 33.0 to 29.1, 28.7 and 28.3 ms, GB10 23.1 to 24.8, 23.0 to 27.3 and 22.9 to
23.5 ms (the p50 gap fell 17.2 to 16.5 ms on GB10 and 24.9 to 20.8 ms on Thor).

Kernel time (nsys, 3 prompts, 38,414 launches of the NVFP4 expert kernel, 480 decode steps):

| Device | Old geometry | One warp per row | Saved per launch | Saved per token |
|---|---|---|---|---|
| Thor | 119.8 us (4600 ms) | 66.9 us (2570 ms) | 52.8 us | 4.2 ms |
| GB10 | 50.7 us (1948 ms) | 38.4 us (1475 ms) | 12.3 us | 1.0 ms |

Every other kernel has the same launch count and time in both traces.

Measured and not carried.

- The dense NVFP4 matvec: the dense matvecs of the public file are Q8_0, so there is nothing to
  measure. The launcher only takes the `ids` path.
- Rows longer than 2048 columns: the bit-equal argument does not hold (the upstream kernel takes
  more than one trip), so they keep the upstream launch.
- Other GPUs (RTX 5090, Jetson Orin, AMD): not measured. They keep the upstream geometry unless the
  switch is forced on.

Tests: apply `patches/tests/0149-nvfp4-mmvq-geom-tests.diff` and run
`test-backend-ops -o MUL_MAT_ID` with `LLAMA_LOCALAI_NVFP4_MMVQ_GEOM=1` and `=0`.

## Rules for 0150 (experimental GB10 MXFP4 expert decoding)

The opt-in path in `mmvq.cu` handles unfused F32 results of one-token
`MUL_MAT_ID` on GB10. It reads 10 selected experts from 512. UP shares
one activation across the slots (768 → 4096, two rows per block, three
warps per row). DOWN uses one activation per slot (4096 → 768, one row
per block, eight warps). Both use the existing Q8_1 scratch buffer.
One lane reads four bytes of packed weights. Recheck the Q8_1 stride,
negative IDs, PDL wait and fusion guards when updating llama.cpp.
This path bypasses the generic kernel's expert prefetch. Different
floating-point reductions can change logits and greedy output.

Compile `patches/tests/0150-mxfp4-gb10.cpp` with C++17 and
`-Illama.cpp/ggml/src/ggml-cuda` after preparation. Run the binary
without arguments with the variable unset and at 0, and with one
argument at 1. Apply `patches/tests/0150-mxfp4-gb10.diff` with
`patch -p1` in the patched source tree before building
`test-backend-ops`. On GB10 run `test-backend-ops -b CUDA0 -o MUL_MAT_ID`
in separate processes with the variable at 0 and 1. Confirm the
`localai_mxfp4_gb10` kernels in a CUDA Graph node trace. The device
report indicates eligibility, not a count of launches.

For an A/B run, reload NemoChonk Nano I-Quality between settings. Use
one stream, disabled drafting and expert prefetch, the same prompt and
sampling settings, and 256 generated tokens. Alternate settings and
compare median decode rates outside the profiler after warmup. Compare
logits and greedy outputs as well. The standalone benchmark matched
compact and indexed results on 28 layers with synthetic activations.
Logit differences against the standard kernel remain unmeasured.

Unset `LLAMA_LOCALAI_MXFP4_GB10` before testing model options. To restore
the generic kernel, set `localai_mxfp4_gb10:false` and reload. An explicit
environment value takes precedence, so deployments that set it to 1
must change it to 0 and restart the backend.

## Rules for 0240 (CUDA convolution during prefill, long ubatches)

0109 and 0140 took 512 to 2,048 tokens per sequence, the size of the default ubatch. A longer ubatch (the
larger ubatch of a user) ran the unfused graph. The tile kernel does not depend on the batch length: every tile
reads its three window columns from the projection, only tile 0 touches the state or the history, and the grid
is one block row per 16 tokens. Patch 0240 raises the upper limit of `eligible` and `eligible_hist` to 16,384
tokens for CUDA. The HIP limit (gfx1151, 2,048) is not changed: it was not measured. The tap order and the sum
order are those of 0109, so the output is identical to the unfused graph.

- All other limits of 0109 and 0140 stay (512 tokens or more, one to four sequences, 8,192 channels, float32,
  weights 16-byte aligned).
- The same switches turn it off: `LLAMA_LOCALAI_SSM_CONV_PREFILL=0` and `LLAMA_LOCALAI_SSM_CONV_HIST=0`.
- On a pin update, check that the tile kernel still has no limit on the batch length.

After `prepare.sh`, apply the cases of 0109, 0140 and 0240:

```sh
patch -d llama.cpp -p1 < patches/tests/0109-ssm-conv-prefill.diff
patch -d llama.cpp -p1 < patches/tests/0140-ssm-conv-hist-tests.diff
patch -d llama.cpp -p1 < patches/tests/0240-ssm-conv-prefill-long-tests.diff
```

Run `test-backend-ops test -b CUDA0 -o SSM_CONV_STATE`. The five new cases (4,096 and 8,192 tokens, with and
without history, a 4,093-token tail with a 12,288 stride, two sequences) must show `prefill` or `prefill_hist` in
the kernel trace.

### Measurements for 0240

Qwen4 35B-A3B NVFP4, one slot, greedy, NVIDIA GB10 (power- and clock-capped), the same job and clock state for
every arm, arms alternated inside each round, three rounds. Prompt tokens per second, medians. At 2,048 tokens
the patch changes nothing (3,365 against 3,377 on the 16K prompt, inside the spread of 3,359 to 3,378). The
rows below are for a longer ubatch.

| Ubatch | 4,096 tokens | 16,384 tokens | Text equal |
| --- | ---: | ---: | --- |
| 2,048, without the patch | 3,372 | 3,365 | yes |
| 4,096, with the patch | 3,563 (+5.7%) | 3,561 (+5.8%) | yes |
| 8,192, with the patch | 3,581 (+6.2%) | 3,326 (−1.2%) | yes |

On Jetson Thor (same method, ubatch 4,096 against 2,048 of the same build; 4K and 16K prompts):

| Build | 4,096 tokens | 16,384 tokens |
| --- | ---: | ---: |
| master, ubatch 4,096 | 1,722 (+6.9%) | 1,709 (+7.5%) |
| with the patch, ubatch 4,096 | 1,771 (+9.9%) | 1,757 (+10.6%) |

(master at 2,048: 1,611 and 1,589; the patch at 2,048: 1,611 and 1,588). Three rounds, every round faster, the text equal.

Exactness. `llama-perplexity` on the public text, the patched build against the unpatched build at ubatch 4,096 and
8,192, contexts 4,096 and 16,384, on Jetson Thor: mean KL 0, top-1 100%. The largest single KL (5.6e-5 to 6.6e-5) is
the rounding floor of the stored reference logits: the unpatched build against itself gives the same four values. The
cases of `test-backend-ops -o SSM_CONV_STATE` pass on Thor with the fused convolution and the history layout on and off.

At 8,192 the 16K prompt loses because two kernels of the Gated Delta Net run their slow fallback when the graph
is captured (+305 ms), and the int8 dense matmul, the activation quantiser and the expert id sort grow with the
batch (about 270 ms together). Block table of the 16K and 4K prompts together (nsys, ms): at 2,048 the
convolution and its copy take 187, at 4,096 without the patch 515, with the patch 189.

## Rules for 0152 (NVFP4 keeps the upstream MMQ tile for MUL_MAT_ID)

Scope: the CUDA backend. `localai_moe_groups_tile` in
`ggml/src/ggml-cuda/localai-moe-group-range.cuh` takes the type of src0 and
returns 0 (upstream tile) for NVFP4; the hook in `mmq.cu` passes `src0->type`.

- Why: 0121 sends a `MUL_MAT_ID` of 24 to 128 tokens to a tile of 16 columns.
  For NVFP4 experts with real routing it lost against the upstream tile:
  Qwen4-35B-A3B NVFP4 on Jetson Thor, 8 streams of MTP drafting (24 to 40
  verify tokens a step), 150 tok/s against 177 for stock llama.cpp and 170 for
  the same build with `localai_moe_groups:false`. With the type excluded it is
  179 (-1% of stock, one round). Plain decoding with 32 streams (`-np 32`, 32 tokens a step) lost 14% the same way (162.6 ms a step against 140.0 for stock); with the exclusion it is at stock (139.1 ms). Few-row MMQ (up to 64 tokens) is not taken by NVFP4 and is
  unchanged, so no other path changes.
- The tile width only changes how the columns of a block are grouped; the sum
  of each output element is the same, so the output is bit-identical to 0121.
- The other types keep the 16 column tile where it was measured. A type is
  added to the exclusion only with a measurement on the real model.
- Measured and not carried: a larger token range for the NVFP4 exclusion
  (above 128 tokens the tile is not used at all).

## Rules for 0153 (weight staging of 0014 only for steps of up to 4 columns)

Scope: the CUDA backend, `localai_pdl_stage_cols` in
`ggml/src/ggml-cuda/localai-pdl-stage.cuh` and its use in `mmvq.cu`, where
`localai_pdl_stage` is set. The early trigger of 0014 is not changed.

- Why: with 5 to 8 columns every weight row is read for several tokens, so the
  staged read only adds requests. Plain decoding with 8 streams of Qwen4-35B-A3B
  NVFP4 on Jetson Thor was 1.2% to 2% below stock llama.cpp with the staging and
  0.7% below without it; 1 to 4 streams are unchanged with the cap.
- The limit is 4 columns. `LLAMA_LOCALAI_PDL_STAGE_MAX_COLS` (read once)
  changes it for A/B tests; 0 removes it. There is no model option: the existing
  `localai_pdl_stage` still turns the whole staging off.
- The arithmetic and the summation order are unchanged: bit-identical.
## Rules for 0220 (greedy token IDs on the device for 1 to 8 rows)

Scope: `src/llama-ext.h`, `src/llama-context.cpp`, `tools/server/server-context.cpp` and
`ggml/src/ggml-cuda/ggml-cuda.cu`. Four numbers change from 0108: the lowest row count (4 to 1),
the compute capability test (8.0 and 12.0 only, to 8.0 and above), and the same bound in the
server and in the context.

- Every other condition of 0108 holds: a greedy chain that qualifies for 0021, a vocabulary of
  248,320 tokens, one CUDA GPU, no sampler on the backend, no probabilities, no grammar, no logit
  bias, no embeddings, and no drafting unless the drafter pauses. A tie for first place, a
  non-finite winner or a NaN restores the full transfer.
- The host path stays the fallback. `LLAMA_LOCALAI_FAST_SAMPLE=0` turns 0021, 0108 and 0220 off.
- A request that runs on the backend sampler (`backend_sampling`) does not use this path. Which of
  the two is faster at one to three streams has to be measured per device. The server policy in
  `backend_sampling.h` picks the backend sampler for a greedy request while at most 8 requests run.
- Run `bash tests/greedy-rows.sh llama.cpp sm_121` (or `sm_80`, `sm_110`, `sm_120`) after
  `prepare.sh`. It now tests 1 to 8 rows against the CPU argmax of 0021.

## Defaults that apply on unified-memory GPUs only

The defaults of this series were measured on the GB10 and Thor. A discrete card (RTX 5090, RTX PRO 6000, A100,
H100) has no measurement yet, so `params_parse` in `grpc-server.cpp` keeps the stock behaviour there. It sets a
variable only when the caller did not set it, and `localai_gpu_unified_memory()` is true for the GB10 and for a
load of integrated GPU devices only (Thor, Jetson).

- Implicit GPU sampling of a greedy request (`backend_sampling` unset): off on a discrete card. The option
  values `auto` and `on` still turn it on.
- 0220: `LLAMA_LOCALAI_GREEDY_ROWS_MIN=4`, the range of 0108 (the device token IDs for 4 to 8 rows). Note that 0220
  also widened the compute capability test from 8.0 and 12.0 to 8.0 and above; a discrete card of 8.6, 8.9 or 9.0
  now takes the 4 to 8 row path of 0108 (same kernels, `greedy-rows.sh` checks them against the CPU argmax).
- 0231: `LLAMA_LOCALAI_SYNC_ONCE=0`, a wait in every output getter as upstream.
- 0153: `LLAMA_LOCALAI_PDL_STAGE_MAX_COLS=0`, no cap on the staging.
- 0250: `LLAMA_LOCALAI_RESULT_BATCH=0`, each result is sent at once. 0253: `LLAMA_LOCALAI_KPOOL_REUSE=0`, new pool
  state vectors for every batch. Both are host-only and on in the library; they are measured on GB10 and Thor.
- 0251 (yield park) is off in the library and set on for unified-memory loads only. 0252 is a counter, off by default.
  0350 (the MTP catch-up graph) is off in the library and set on for a load of NVIDIA GPUs that share the CPU
  memory, 11.0 or newer, or of AMD GPUs that share the CPU memory (`auto_mtp_prompt_lite`).
  The hc gate kernel (`localai_ext_hc_gate_mma`) is automatic on Thor only for batches of 1024 tokens or more.
  The stream update node (`localai_ext_hc_post`) is automatic on Thor only. The 16-bit rows (`localai_ext_rows16`)
  are automatic on Thor and GB10; a discrete card keeps the upstream nodes and F32 streams.
- Unchanged on a discrete card, because they are correctness fixes or move toward stock: 0152 (NVFP4 keeps the
  upstream tile), 0232 (argmax lowest index on a tie), the typical-p of 0 fix, the host sampler for a model that
  drafts, 0119 (ternary q8_1 loads under PDL), 0240 (fused convolution for ubatches above 2,048: only a larger
  ubatch than the default reaches it) and the GB10-only MTP length 3.
- To lift the gate for a card, measure it against stock and move that card into `localai_gpu_unified_memory()`
  or set the variables.

## Rules for 0230 (host stage counters)

Scope: `tools/server/server-context.cpp`, `src/llama-context.cpp` and the header `hostprof.h`, which
`prepare.sh` copies into `tools/server` and `src`.

- Off by default. The hooks read `LLAMA_LOCALAI_HOSTPROF` once and branch on it. Nothing the model
  returns depends on them.
- The server loop and the library keep separate state (a shared library hides the library copy from
  the server), so a run prints `hostprof` lines (server loop) and `ctxprof` lines (context).
  Draft contexts also print `ctxprof` lines; read plain decode runs only.
- Times are microseconds from `ggml_time_us()`. The `rej=` fields count the steps where the device
  token IDs of 0108 and 0220 were refused: 1 drafting active, 2 rows out of range, 3 embeddings,
  4 slot state or request kind, 5 sampler chain cannot take an ID, 6 backend sampling on, 7 other.
- 0252 adds the `ctxsub` line. Its marks are laps inside the `ctxprof` stages: `checks` to
  `pre_ubatch` are parts of `prep`, `kv_apply` to `kpool_state` parts of `apply`, `arena`, `reuse`
  and `rebuild` parts of `graph`. `compute_rebuild` is the launch time of the calls that rebuilt the
  graph, divided by all calls of the line, so the cost of the rebuilds can be read apart from the
  cost of a reused graph.

## Rules for 0231 (one synchronization per decode in the output getters)

Scope: `src/llama-context.cpp` and `src/llama-context.h`.

- The flag is set at the end of `synchronize()` and cleared at the start of every graph compute, so
  it is true only when nothing the context queued is still running. The public `llama_synchronize()`
  is unchanged and always waits.
- Only the getters use the flag. A getter called after a decode and before any `llama_synchronize()`
  still waits, once.
- `LLAMA_LOCALAI_SYNC_ONCE=0` gives the upstream behaviour. The variable is in `notSwitches` of the
  Go test: it has no model option.
- Measure: greedy text equal with the variable at 0 and 1; per-stream tokens per second at 4 and 8
  streams with the host sampler (`backend_sampling:off`), where the getters run for every slot.

## Rules for 0250 (the results of one step in one hand-over)

Scope: `tools/server/server-queue.h`, `tools/server/server-queue.cpp` and one line of
`update_slots()` in `tools/server/server-context.cpp`.

- Only the thread of `update_slots()` calls `hold()` and `release()`, around `post_decode()`. The
  hold ends when `post_decode()` returns or throws, so a result is never kept across a decode.
- `send()` keeps a result only when a reader waits for its ID, as before; `release()` checks the
  ID again, so a reader that left in between takes nothing. `remove_waiting_task_id()` and
  `terminate()` also clear the kept results.
- Results sent outside `post_decode()` (errors of a failed decode, task answers, the results of
  `pre_decode()`) go out at once, as upstream sends them.
- `release()` notifies after it frees the lock, so a reader that wakes does not block on it.
- Measure with the stage counters of 0230: `send` per step, at 1, 4 and 8 streams, and the text of
  each stream with the variable at 0 and unset.

## Rules for 0251 (no wait for a queue worker that holds no task)

Scope: `tools/server/server-queue.h` and `tools/server/server-queue.cpp`.

- Off in the library; `grpc-server.cpp` sets the variable to 1 for a unified-memory load (`localai_gpu_unified_memory()`), unless the caller or the model option set it. Every rule below describes the switch on; off, the code is the upstream hand-over.
- `worker.parked` is true only while the worker waits inside its yield loop with the queue lock
  released by the wait. It is read and written under `mutex_tasks`.
- End of a yield: the loop thread clears `yielding`, notifies, and waits for `!busy` only when the
  worker is not parked. A worker that runs a task is waited for, as upstream does, so no task of
  the worker thread overlaps the work of the loop thread.
- A parked worker that wakes and sees the yield over clears `busy` under the same lock and leaves
  the yield loop. If the next yield starts first, it sets `yielding` again and the same worker
  serves it; it is notified when a task waits in the queue.
- The worker takes only the task types upstream lets it take during a yield. A task it declines
  goes back to the queue at the end of the yield, in order.
- `yield_to_queue()` cannot be nested: the assert stays in both branches.
- Measure with the stage counters of 0230: `other` per step (it holds the end of the yield), and a
  stress run that polls `/metrics` and `/slots` while requests start, run and are cancelled.

## Rules for 0253 (the work vectors of the indexer pool state stay between decodes)

Scope: `src/llama-memory-hybrid-idx.h` and `src/llama-memory-hybrid-idx.cpp`.

- The vectors and the generation move as one set: a batch context takes them from the memory object
  when it builds its first pool state and gives them back in its destructor. An entry is read only
  through a comparison with the current generation, and the generation of a set never goes back, so
  an entry of an older ubatch never counts.
- A second context that lives at the same time finds empty vectors, which fit any generation. The
  set that is given back last stays.
- The context made for the graph reserve keeps its own state and gives nothing back.
- Every scalar of the pool state is written again for each ubatch. Only the two vectors and the
  generation go from one decode to the next.
- Measure with the stage counters of 0230 and 0252: `kpool_state` per call, and the text of each
  stream with the variable at 0 and unset.

### 0250, 0251 and 0253 together

GB10 (clocks capped at 1482 of 3003 MHz), Qwen4-35B-A3B NVFP4, context 98304, eight slots, no
drafting, greedy requests of 320 tokens without `ignore_eos`, three alternated rounds. `off` is all
three variables at 0, `0250+0253` is the default of a load without 0251, `all` adds 0251, which is
the default on GB10 and Thor:

| Streams | Host time per step: off | 0250+0253 | all | Step: off | 0250+0253 | all | Tokens per second, all against off, per round |
|---|---|---|---|---|---|---|---|
| 1 | 555-574 us | 463-529 us | 115-130 us | 17.43 ms | 17.34 ms | 16.94 ms | +3.1%, +2.8%, +3.3% |
| 4 | 610-736 us | 528-632 us | 148-154 us | 28.49 ms | 28.41 ms | 27.95 ms | +2.7%, +1.6%, +2.0% |
| 8 | 850-874 us | 602-623 us | 219-223 us | 40.00 ms | 39.61 ms | 39.40 ms | +2.2%, +1.4%, +1.8% |

Host time is the gap between two decode calls plus the prepare, apply, inputs and tail stages of
the call. The graph stage is left out: it holds the rebuild that a longer context needs.

- 0250+0253 against off, per round: -0.0%, +0.2%, +1.3% with one stream, +0.8%, +0.4%, +0.2% with
  four, +1.3%, +0.6%, +1.3% with eight. 0251 against 0250+0253: +1.9% to +3.1% with one stream,
  +1.2% to +2.0% with four, +0.5% to +0.8% with eight.
- NemoChonk Nano 95B-A7B on GB10, one stream, two rounds: 0251 gives +2.0% and +2.2%; 0250 alone is
  within the noise (-0.3%, -0.4%), and 0253 does not act on that model. Its requests stop at their
  own end of text at different lengths with four and eight streams, so those cells are not measured.
- Thor, same model as above, two rounds, all three on against off: host time 355-409 us to 232-246 us
  with one stream, 595-646 us to 394-397 us with four, 939-945 us to 504-538 us with eight; tokens
  per second -0.1% and +0.9%, +0.4% and +0.7%, +0.8% and +0.9%.
- One stream gives the same text with every setting of the three switches, on both models. With
  four and eight streams the text of a stream depends on the step at which the other streams join,
  also between two runs of the same setting, so that harness cannot show the multi-stream case; the
  patches do not touch the numbers a graph computes.
- Not measured: discrete cards (0251 stays off there; 0250 and 0253 are the same host code and each
  switch restores the upstream path), Metal, CPU loads.

## Rules for 0310 (n_kv and k-pool pads by sequence count)

Cause (Qwen4 NVFP4, 8 streams, 512-token prompts, 128 tokens, greedy, `llama-server -np 8 -kvu`). With the upstream pads the stats of ggml-cuda show 29 or 30 replays, then a new graph, one direct step and one capture step, every 32 steps. `get_n_kv` (256 cells) and `get_n_kpool` (64 pools of 4 cells) both cross a pad every 32 steps at 8 streams. Padding only `n_kv` (and the fused KV rows) left the spacing at 32 on Thor and on GB10.

Measured with the final patch, same binary, `LLAMA_LOCALAI_KV_PAD=0` against the default, `llama-server -np 8 -kvu`, Qwen4-35B-A3B NVFP4, 512-token prompts, 128 tokens, greedy, 3 alternated rounds of 3 sets (median; the steady step is the median gap of the last-starting stream while all streams generate):

| device | streams | steady step | p99 gap | outliers per 128 | tokens per second |
|---|---|---|---|---|---|
| Jetson Thor | 1 | 20.3 / 20.2 ms | 30.7 / 31.2 ms | 2.0 / 2.0 | 49.2 / 49.3 |
| Jetson Thor | 4 | 35.3 / 35.3 ms | 46.4 / 36.3 ms | 3.0 / 1.0 | 112.1 / 112.7 |
| Jetson Thor | 8 | 51.5 / 51.4 ms | 60.6 / 52.3 ms | 3.1 / 0.0 | 154.1 / 155.0 |
| GB10 | 1 | 16.7 / 16.6 ms | 28.9 / 29.1 ms | 3.0 / 3.0 | 59.3 / 59.1 |
| GB10 | 4 | 27.0 / 27.3 ms | 34.4 / 31.7 ms | 3.0 / 2.0 | 146.6 / 145.7 |
| GB10 | 8 | 37.8 / 37.5 ms | 44.2 / 42.2 ms | 3.0 / 0.0 | 210.7 / 213.3 |

(upstream pads / this patch.) On the GB10 the 4-stream steady step is 1% slower and the rate 0.6% lower with the patch, inside the spread of the runs (26.8-27.7 ms); the p99 gap is lower. Graph captures in an 8-stream run of 542 calls on Thor: 25 with the upstream pads, 10 with the patch. Output: one stream gives the same text and the same top-5 log-probabilities with the patch as with the upstream pads (two prompts, both devices). At 8 streams the text differs from run to run even with the same switch (batch timing), so equality at 8 streams is not shown. The GB10 clocks were not recorded during the runs (idle snapshots only), so its absolute numbers are not comparable with earlier runs.

Not measured: a discrete GPU, Metal, CPU loads (the backend keeps the upstream pads there), NemoChonk (the model download failed on the test device, so whether it rebuilds every 32 steps is not checked), other sparse-attention models, more than 8 streams, sampling with a temperature above 0. A model with no indexer gets the `n_kv` pad only.

## Rules for 0154 (the clamped squared ReLU in one kernel)

Status: carried, automatic when unset (on for GB10 and Jetson Thor), editor switch `localai_softcap_relu_sqr` in the
row "Faster prompts", no change of the output.

What it does. The expert layers of the Nemotron and NemoChonk families run `relu(tanh(x/c)*c)^2`
as five graph nodes: `SCALE`, `TANH`, `SCALE`, `RELU`, `SQR`. The CUDA backend fused the first three
into the softcap kernel and the last two into the relu_sqr kernel, so the activation of every
MoE layer was read and written twice. `ggml_cuda_can_fuse` in `fusion.cu` now matches all five
nodes, and `softcap_relu_sqr_f32` in `softcap.cu` runs `tanhf(scale*x)*cap`, `fmaxf(v, 0)` and
`r*r` in one pass. These are the float operations of the two older kernels in the same order, and
no multiply-add can be contracted across them, so the result is bit-identical. The match needs F32
nodes, contiguous tensors, a bias of 0 on both scale nodes and no reader of an inner value
(`ggml_can_fuse_subgraph`); any other graph runs the two older fusions as before. The kernel
follows the PDL order of the older softcap kernel (launch the next grid, then wait for the
previous one before the first read).

Where it runs. Unset: GB10 (compute capability 12.1) and integrated Jetson Thor (11.0) only, the
two machines where it was measured. `=1` runs it on every NVIDIA GPU, `=0` runs the two older
fusions. The RTX 5090 and RTX PRO 6000 were not measured, so they keep the older fusions unless
the switch is on; the fusion removes one read, one write and one launch per layer, so it should
not lose there, and a measurement on a discrete card can move the default to every NVIDIA GPU.
`LLAMA_LOCALAI_SOFTCAP_RELU_SQR_TRACE=1` prints one line per fused node when a graph is built
(tests only; it is not an editor switch).

Exactness.

- `test-backend-ops -o SOFTCAP_RELU_SQR` (7 cases from `patches/tests/0154-softcap-relu-sqr-tests.diff`:
  five F32 shapes, F16 and a second reader of the capped value, which keep the older fusions) passes
  7 of 7 on Jetson Thor with the switch at 0 and at 1; `-o SOFTCAP` 1 of 1 and `-o RELU_SQR` 4 of 4.
- The bit harness (`patches/tests/0154-softcap-relu-sqr-bits.cpp`: the fused graph against the same
  five operations run one per graph, 7 shapes, 4 caps, 4 kinds of values with -0, 1e-30 and 1e30)
  reports 0 differences in 112 cases on Thor, with the node traced (160 fused nodes) and with the switch at 0.
- NemoChonk Nano 95B-A7B, greedy text of 5 prompts (192 tokens), switch off and on: identical (the fusion
  traced 720 times in the server of the on arm). Mean KLD of two logit runs (2 chunks of 4096): 0.000000,
  top token the same at 100%, the same figures as two runs with the switch off (the 0.000039 p99 is
  noise of the reference run itself).

Speed (`llama-bench -fa 1 -b 2048 -ub 2048`, NemoChonk Nano 95B-A7B I-Quality file, switch off and
on alternated, tok/s):

Jetson Thor, `llama-bench -fa 1 -b 2048 -ub 2048 -r 2`, 3 rounds, switch off and on alternated, tok/s per round:

| Cell | off | on | change |
|---|---|---|---|
| pp512 | 560.1 / 560.7 / 559.5 | 574.2 / 573.3 / 574.6 | +2.5% |
| pp4096 | 754.4 / 754.0 / 754.1 | 780.1 / 779.9 / 779.4 | +3.4% |
| pp16384 | 723.7 / 722.8 / 724.3 | 745.5 / 745.5 / 745.6 | +3.0% |
| tg128 | 35.9 / 35.8 / 35.9 | 36.0 / 35.7 / 35.8 | -0.3% (noise) |

DGX Spark (GB10, clocks capped, so absolute numbers are below a stock machine), same command, 3 rounds:

| Cell | off | on | change |
|---|---|---|---|
| pp512 | 1180.5 / 1177.7 / 1181.1 | 1243.7 / 1240.3 / 1243.8 | +5.4% |
| pp4096 | 1402.4 / 1398.7 / 1401.1 | 1492.6 / 1488.5 / 1489.8 | +6.3% |
| pp16384 | 1351.1 / 1347.4 / 1347.5 | 1435.3 / 1431.0 / 1432.2 | +6.3% |
| tg128 | 40.9 / 41.1 / 40.9 | 41.2 / 41.1 / 41.2 | +0.7% |

Every prompt round is faster on both machines.

Measured and not carried.

- Quantising in the same kernel (the relu_sqr output goes straight into the q8_1 image of the
  down projection): about 3% more by the layer profile, needs one layout per weight type. Not
  built.
- Other GPUs (RTX 5090, RTX PRO 6000, AMD): not measured. The fusion removes memory traffic and
  one launch per layer, so it should be neutral or faster; the switch is the way to compare.

Tests: apply `patches/tests/0154-softcap-relu-sqr-tests.diff` and run
`test-backend-ops test -b CUDA0 -o SOFTCAP_RELU_SQR` (the case compares the GPU with the CPU
backend, within the usual error). Build `patches/tests/0154-softcap-relu-sqr-bits.cpp` against the
built libraries (the first lines give the command) and run it with `LLAMA_LOCALAI_SOFTCAP_RELU_SQR_TRACE=1`;
it compares the fused graph with the same operations run one per graph, bit for bit, and prints
"0 differ".

## Rules for 0155 (L2 prefetch of few-row MMQ on Jetson Thor)

Status: carried, on when unset on Jetson Thor, editor switch `localai_mmq_few_dense` in the row
"Faster replies", no change of the output.

What it does. Few-row MMQ (`mmq-few.cu`) already reads each src0 row once for all src1 columns,
through 16 byte `cp.async` copies into a shared memory ring. On GB10 the kernel first prefetches
the src0 rows of its CUDA block into L2 in address order; upstream compiles that block into the
GB10 device code only (`__CUDA_ARCH__ == GGML_CUDA_CC_GB10`). The patch compiles it into the Thor
(sm_110) device code too and runs it there when the kernel flag `LOCALAI_MMQ_FEW_DENSE_PF` is set
(`localai-mmq-few-dense.cuh`, one more kernel argument). The stage copies, the int8 products and
the order of the sums are the same code, so the result is bit-identical.

Where it runs. Thor with its own device code, `MUL_MAT` (not `MUL_MAT_ID`), the mode where the
warps split K (rows of 2048 values or more), src0 of 6 MiB or more, and:

- Q8_0 with one or two groups of 8 columns (up to 16 columns);
- Q6_K with one group (up to 8 columns) and rows of up to 4096 values.

These are the cells that measured faster. The other cells measured slower or the same with the
prefetch and keep the upstream code: Q6_K with 9 to 24 columns (-8.1% to +5.1% by shape), Q8_0
with 24 columns (-6.3% to +17.3% by shape), src0 below 6 MiB (-17.7% to +6.5% by shape), and a
Q6_K row of 12288 values (-1% to -2.5%, an earlier run). GB10 keeps its upstream prefetch;
every other GPU, the RTX 5090 included, does not have the prefetch in its device code and is not
changed at any setting.

Measurements, Jetson Thor, pin `a1798caa4`, peak read bandwidth 252 GB/s. A harness runs one
`MUL_MAT` over many copies of the weight (more than the 32 MB L2), so every read is cold as in a
model; time over the byte floor (bytes of the weight / peak bandwidth), median of 6 rounds
(3 rounds for the output matrix and for 16 columns), off and on in separate processes. Shapes are
the dense weights of Qwen4-35B-A3B and NemoChonk Nano 95B-A7B (row length x rows):

| Type | Row x rows | MiB | 4 columns | 8 columns | 16 columns |
|---|---|---|---|---|---|
| Q8_0 | 2048 x 12288 | 25.5 | 1.17 -> 1.03 (+12.9%) | 1.17 -> 1.04 (+12.4%) | 1.18 -> 1.08 (+9.6%) |
| Q8_0 | 2048 x 8192 | 17.0 | 1.19 -> 1.05 (+12.6%) | 1.20 -> 1.06 (+13.4%) | 1.21 -> 1.13 (+7.1%) |
| Q8_0 | 2048 x 4096 | 8.5 | 1.30 -> 1.19 (+9.7%) | 1.28 -> 1.18 (+8.8%) | 1.32 -> 1.28 (+3.6%) |
| Q8_0 | 4096 x 2048 | 8.5 | 1.31 -> 1.23 (+6.5%) | 1.30 -> 1.23 (+6.3%) | 1.36 -> 1.35 (+0.6%) |
| Q8_0 | 3072 x 9216 | 28.7 | 1.16 -> 1.06 (+9.7%) | 1.16 -> 1.05 (+10.4%) | 1.18 -> 1.08 (+9.1%) |
| Q8_0 | 3072 x 4608 | 14.3 | 1.20 -> 1.13 (+7.0%) | 1.20 -> 1.12 (+7.1%) | 1.23 -> 1.18 (+5.2%) |
| Q8_0 | 3072 x 3072 | 9.6 | 1.26 -> 1.20 (+5.4%) | 1.25 -> 1.19 (+5.2%) | 1.31 -> 1.28 (+2.9%) |
| Q8_0 | 4096 x 3072 | 12.8 | 1.23 -> 1.13 (+8.5%) | 1.23 -> 1.13 (+8.6%) | 1.27 -> 1.22 (+4.6%) |
| Q8_0 | 3072 x 12288 | 38.2 | 1.14 -> 1.04 (+10.0%) | 1.15 -> 1.04 (+10.9%) | 1.16 -> 1.06 (+9.5%) |
| Q8_0 | 12288 x 3072 | 38.2 | 1.19 -> 1.12 (+6.8%) | 1.21 -> 1.11 (+9.0%) | 1.23 -> 1.16 (+6.3%) |
| Q8_0 | 3072 x 262144 (output) | 816.0 | 1.14 -> 0.98 (+15.7%) | 1.14 -> 0.99 (+15.7%) | 1.12 -> 0.98 (+14.0%) |
| Q6_K | 2048 x 12288 | 19.7 | 1.17 -> 1.06 (+9.8%) | 1.19 -> 1.07 (+10.7%) | upstream |
| Q6_K | 2048 x 4096 | 6.6 | 1.35 -> 1.25 (+8.3%) | 1.35 -> 1.25 (+8.1%) | upstream |
| Q6_K | 4096 x 2048 | 6.6 | 1.37 -> 1.36 (+1.1%) | 1.37 -> 1.35 (+1.9%) | upstream |
| Q6_K | 3072 x 9216 | 22.1 | 1.17 -> 1.06 (+10.0%) | 1.19 -> 1.07 (+11.5%) | upstream |
| Q6_K | 3072 x 4608 | 11.1 | 1.25 -> 1.16 (+7.7%) | 1.25 -> 1.16 (+8.0%) | upstream |
| Q6_K | 3072 x 3072 | 7.4 | 1.32 -> 1.28 (+3.4%) | 1.33 -> 1.27 (+4.4%) | upstream |
| Q6_K | 4096 x 3072 | 9.8 | 1.27 -> 1.21 (+5.4%) | 1.27 -> 1.21 (+4.8%) | upstream |
| Q6_K | 3072 x 12288 | 29.5 | 1.15 -> 1.06 (+8.7%) | 1.18 -> 1.06 (+10.8%) | upstream |
| Q6_K | 3072 x 262144 (output) | 630.0 | 1.11 -> 0.98 (+14.0%) | 1.12 -> 0.98 (+13.7%) | upstream |

Every cell with 4 to 8 columns was faster in every round, except Q6_K 4096 x 2048 with 4 columns
(5 of 6 rounds). With 1 to 3 columns the kernel is MMVQ and nothing changes.

Exactness. The harness hashes the result of every cell: all 440 cells (22 shapes, 2 types,
1 to 24 columns) have the same hash with the switch at `0` and unset, in every round.
`test-backend-ops -o MUL_MAT` on Thor: the same 2903 cases pass with `0` and unset, then the run
stops with a CUDA "misaligned address" error in an F32 case (`m=128,n=128,k=128`, a batch stride
of 1 mod 4). The series without 0155 and 0156 stops at the same case with the same count, so the
error is not from these patches. MTP drafting on Qwen4-35B-A3B (public NVFP4 file, one stream,
4 prompts of 256 tokens): the same text with `0` and unset in both rounds.

Real models, Thor, tok/s. These runs used a wider rule (the prefetch for every dense Q8_0 row and
every Q6_K row of up to 4096 values, at 4 to 24 columns); the rule was then cut to the cells of
the table above, and that final rule has no model run of its own.

| Model, streams | Off, rounds | Prefetch, rounds | Change |
|---|---|---|---|
| NemoChonk Nano I-Quality, 4 | 88.54 / 88.85 / 88.60 | 91.47 / 91.38 / 91.51 | +3.3% / +2.8% / +3.3% |
| NemoChonk Nano I-Quality, 8 | 117.35 / 117.57 / 117.20 | 119.91 / 119.51 / 119.77 | +2.2% / +1.7% / +2.2% |
| NemoChonk Nano I-Quality, 16 | 181.73 / 181.78 / 181.50 | 182.50 / 182.90 / 183.02 | +0.4% / +0.6% / +0.8% |
| Qwen4-35B-A3B NVFP4, 4 | 112.25 / 111.67 | 114.48 / 113.88 | +2.0% / +2.0% |
| Qwen4-35B-A3B NVFP4, 8 | 148.31 / 149.87 | 151.37 / 151.87 | +2.1% / +1.3% |
| Qwen4-35B-A3B NVFP4, 16 | 209.79 / 212.72 | 214.54 / 214.68 | +2.3% / +0.9% |

NemoChonk: `llama-batched-bench`, 128 prompt and 96 generated tokens per stream. Qwen4:
`llama-server`, 16 slots, 128 tokens per stream. 1 and 2 streams were within 0.9% in both
directions (the kernel is not used there). MTP drafting on Qwen4, one stream: the generation time
of the 4 prompts fell from 12532 and 12531 ms to 12384 and 12346 ms.

`test-backend-ops perf` is not a measure for this patch: it repeats one matrix, which stays in the
32 MB L2 of Thor, and there the prefetch costs 4% to 10%. A model reads every weight cold.

Tests: apply `patches/tests/0155-mmq-few-dense-tests.diff` (perf cases with the shapes above) and
run `test-backend-ops -o MUL_MAT` with `LLAMA_LOCALAI_MMQ_FEW_DENSE=0` and unset.

## Rules for 0156 (few-row MMQ for dense matmuls with short rows)

Status: carried, editor switch `localai_mmq_few_short` in the row "Faster replies". Unset
(Automatic): on for Jetson Thor, off for GB10. Set to 1: Thor and GB10. It changes the last bits
of the output.

What it does. Few-row MMQ has two modes. In the first, its 4 warps split K, so upstream refuses a
`MUL_MAT` with fewer than 8 units of 256 values per row (K below 2048): such rows run on MMVQ with
up to 8 columns and on MMQ above. In the second mode each warp takes its own 16 rows; upstream
uses it for the short rows of `MUL_MAT_ID`. The patch opens the second mode for `MUL_MAT`
(`mmq_few_ksplit()` and the gate in `ggml_cuda_should_use_mmq_few()`, header
`localai-mmq-few-short.cuh`) for Q8_0 and Q6_K rows of 256 to 1792 values that are a multiple of
256 values and of the ring stage of the kernel. A Q8_0 row of 256 or 768 values does not fit the
stage with up to 16 columns and keeps the upstream kernel.

Where it runs, from the measurements: Thor from 4 columns (MMVQ is faster with 2 and 3), GB10
from 9 columns (with 4 to 8 columns MMVQ on GB10 is as fast or faster on most shapes), both up to
24 columns. Each needs its own device code in the build. Every other GPU, the RTX 5090 included,
keeps the upstream kernels at any setting: few-row kernels behave differently on discrete cards
and none was measured.

Default. On Thor the matmuls and the models were faster in every round (tables below), so unset
runs it. On GB10 the matmuls were faster in every round, but the models ran the same within the
noise, so GB10 runs it only when the switch is set to 1.

Output. Few-row MMQ and MMQ multiply the same int8 values and add the float terms in another
order: the largest relative difference of a result was 3.1e-07 (9 to 24 columns). MMVQ multiplies
the float src1 values, so against MMVQ the largest relative difference was 2.9e-04 (4 to 8
columns, Thor only). Both are inside the `test-backend-ops` tolerance: the 98 added cases
(`patches/tests/0156-mmq-few-short-tests.diff`: K 256 to 1536, 2 to 24 columns, partial tiles,
broadcast batches, a BF16 result) pass on Thor and on GB10 with the switch on and off. A greedy
reply can differ from the reply with the switch off: on Qwen4-35B-A3B 3 of 4 MTP prompts gave
another text, as with any change of the batch shape.

Kernel, Jetson Thor (same harness as 0155; time over the byte floor, upstream -> patch, median of
3 rounds, every cell faster in every round):

| Type | Row x rows | 4 columns | 8 columns | 9 columns | 16 columns | 24 columns |
|---|---|---|---|---|---|---|
| Q8_0 | 512 x 2048 | 3.34 -> 2.19 (+53%) | 3.65 -> 2.08 (+75%) | 3.65 -> 2.18 (+66%) | 3.71 -> 2.27 (+64%) | 4.01 -> 2.36 (+70%) |
| Q8_0 | 1536 x 3072 | 1.57 -> 1.34 (+17%) | 2.00 -> 1.33 (+50%) | 2.08 -> 1.56 (+33%) | 2.10 -> 1.57 (+34%) | 2.20 -> 1.77 (+25%) |
| Q6_K | 512 x 2048 | 6.38 -> 2.79 (+127%) | 6.85 -> 2.83 (+140%) | 4.89 -> 3.06 (+61%) | 4.84 -> 3.11 (+56%) | 5.31 -> 3.50 (+52%) |
| Q6_K | 256 x 8192 | 11.10 -> 1.80 (+516%) | 12.21 -> 1.85 (+562%) | 3.72 -> 2.39 (+56%) | 3.85 -> 2.49 (+55%) | 4.25 -> 2.83 (+50%) |
| Q6_K | 1536 x 3072 | 2.51 -> 1.58 (+58%) | 3.50 -> 1.60 (+119%) | 2.79 -> 2.04 (+37%) | 2.82 -> 2.06 (+37%) | 2.87 -> 2.27 (+26%) |
| Q6_K | 768 x 3072 | 4.48 -> 1.97 (+128%) | 4.44 -> 1.95 (+127%) | 3.27 -> 2.49 (+31%) | 3.32 -> 2.54 (+31%) | 3.56 -> 2.98 (+19%) |

These weights are small (1 to 5 MB), so the floor is a loose bound for them. Over the cells where
the kernel changes on Thor, the matmul is 17% to 560% faster.

Kernel, GB10 (application clock 2418 MHz of 3003 MHz: this machine is clock capped, so absolute
times are below a stock DGX Spark; peak read bandwidth 242 GB/s; switch set to 1 against 0, median
of 3 rounds, every cell faster in every round). With up to 8 columns nothing changes on GB10.

| Type | Row x rows | 9 columns | 12 columns | 16 columns | 24 columns |
|---|---|---|---|---|---|
| Q8_0 | 512 x 2048 | 4.05 -> 1.76 (+130%) | 4.07 -> 1.80 (+126%) | 4.09 -> 1.83 (+123%) | 4.24 -> 2.17 (+95%) |
| Q8_0 | 1536 x 3072 | 1.91 -> 1.33 (+44%) | 1.91 -> 1.37 (+40%) | 1.92 -> 1.33 (+45%) | 1.98 -> 1.42 (+39%) |
| Q6_K | 512 x 2048 | 5.19 -> 2.21 (+135%) | 5.20 -> 2.24 (+132%) | 5.21 -> 2.26 (+131%) | 5.34 -> 2.72 (+96%) |
| Q6_K | 256 x 8192 | 3.35 -> 1.71 (+96%) | 3.43 -> 1.78 (+93%) | 3.49 -> 1.85 (+88%) | 3.80 -> 2.16 (+76%) |
| Q6_K | 1536 x 3072 | 2.30 -> 1.55 (+48%) | 2.29 -> 1.55 (+48%) | 2.31 -> 1.56 (+48%) | 2.41 -> 1.68 (+44%) |
| Q6_K | 768 x 3072 | 3.23 -> 1.85 (+75%) | 3.25 -> 1.83 (+78%) | 3.28 -> 1.87 (+75%) | 3.45 -> 2.12 (+63%) |

Q8_0 256 x 8192 and 768 x 3072 change with 24 columns only (+77% and +66%). The other 414 cells
of the harness run the same kernel and have the same result hash with 0 and 1.

Real models, Jetson Thor, tok/s, 0155 on in both arms:

| Model, streams | Off, rounds | On, rounds | Change |
|---|---|---|---|
| NemoChonk Nano I-Quality, 4 | 91.47 / 91.38 / 91.51 | 92.24 / 92.56 / 92.16 | +0.8% / +1.3% / +0.7% |
| NemoChonk Nano I-Quality, 8 | 119.91 / 119.51 / 119.77 | 121.39 / 121.75 / 121.42 | +1.2% / +1.9% / +1.4% |
| NemoChonk Nano I-Quality, 12 | 160.50 / 160.50 / 160.62 | 161.26 / 160.86 / 160.88 | +0.5% / +0.2% / +0.2% |
| NemoChonk Nano I-Quality, 16 | 182.50 / 182.90 / 183.02 | 183.89 / 183.45 / 183.48 | +0.8% / +0.3% / +0.3% |
| Qwen4-35B-A3B NVFP4, 4 | 114.48 / 113.88 | 115.27 / 114.56 | +0.7% / +0.6% |
| Qwen4-35B-A3B NVFP4, 8 | 151.37 / 151.87 | 152.44 / 152.40 | +0.7% / +0.3% |
| Qwen4-35B-A3B NVFP4, 12 | 190.10 / 190.09 | 191.11 / 191.40 | +0.5% / +0.7% |
| Qwen4-35B-A3B NVFP4, 16 | 214.54 / 214.68 | 216.86 / 214.89 | +1.1% / +0.1% |

With 1 stream the decode step has 1 column and runs the same kernels in both arms: NemoChonk
34.49 / 34.81 / 34.58 against 34.60 / 34.25 / 34.65, Qwen4 50.04 / 50.17 against 49.94 / 49.38
(noise in both directions). MTP drafting on Qwen4, one stream, verify batches of up to 7 rows: the
generation time of the 4 prompts was 12384 and 12346 ms off and 12208 and 12175 ms on; three of
the four texts differ, so this is not a like-for-like time.

Real models, GB10 (same clock cap), tok/s, switch 0 against 1:

| Model, streams | Off, rounds | On, rounds | Change |
|---|---|---|---|
| NemoChonk Nano I-Quality, 8 | 165.04 / 164.93 / 164.62 | 165.13 / 164.99 / 164.66 | +0.1% / +0.0% / +0.0% |
| NemoChonk Nano I-Quality, 12 | 206.63 / 206.56 / 206.11 | 206.77 / 206.83 / 206.78 | +0.1% / +0.1% / +0.3% |
| NemoChonk Nano I-Quality, 16 | 241.85 / 241.74 / 241.23 | 242.03 / 242.07 / 241.76 | +0.1% / +0.1% / +0.2% |
| Qwen4-35B-A3B NVFP4, 8 | 207.61 / 207.33 | 207.44 / 207.63 | -0.1% / +0.1% |
| Qwen4-35B-A3B NVFP4, 12 | 243.36 / 246.36 | 246.83 / 244.95 | +1.4% / -0.6% |
| Qwen4-35B-A3B NVFP4, 16 | 278.55 / 281.13 | 281.40 / 281.52 | +1.0% / +0.1% |
| Qwen4-35B-A3B NVFP4, MTP controller, 1 | 111.03 / 106.25 | 110.97 / 107.07 | -0.1% / +0.8% |
| Qwen4-35B-A3B NVFP4, MTP fixed depth 16, 1 | 65.82 / 66.72 | 66.90 / 67.00 | +1.6% / +0.4% |

With 8 streams and with the MTP controller (verify batches of up to 7 rows) the decode step has
fewer than 9 columns and GB10 runs the same kernels in both arms; the MTP controller gave the
same text in three of the four runs. With 12 and 16 streams and with the fixed draft depth of 16
the kernel changes: NemoChonk is faster in every round by 0.1% to 0.3%, Qwen4 moves in both
directions by more than that between rounds of one arm, and the fixed-depth text differs between
the arms. That is not a gain in every round, so GB10 stays off when the switch is unset.
`test-backend-ops -o MUL_MAT` on GB10 stops at the same F32 case as on Thor (2903 cases pass with
the switch unset, 0 and 1; the 223 added cases of 0155 and 0156 pass).

Tests: apply `patches/tests/0156-mmq-few-short-tests.diff` and run `test-backend-ops -o MUL_MAT`
with `LLAMA_LOCALAI_MMQ_FEW_SHORT=0`, unset and `=1`.

## Rules for 0311 (wide MTP drafts: a ceiling of 16 and a floor arm)

Scope. The patch is the hook in `server-context.cpp` that reads `LLAMA_LOCALAI_MTP_WIDE` and sets `mode_params::floor_len` to 2. The floor arm is in `draft_policy.h` (arm 3, a draft of `floor_len` tokens; `uncut_step()` tells the hook of 0017 to set `p_min` 0 for the step) and the ceiling is in `serving_policy.h`. The floor arm exists only for a drafter that needs plain steps after a rest (native MTP), at one stream, with a ceiling of 4 or more and a floor below half the ceiling. At a bump, keep the hook next to `mp.wake` in the block that builds `spec_policy`.

Why both parts. Per-step times on NVIDIA Thor (Qwen4-35B-A3B NVFP4, before 0155 and 0156): a plain step 20.3 ms, a verify step with 2 rows 27.3 ms, 3 rows 34.3 ms, 4 rows 43.4 ms, 7 rows 65 ms, 9 rows 71 ms, 17 rows 112 ms. On lists and series a draft of 6 is accepted in full (5.9 of 5.9 draft rows), so the ceiling binds. A ceiling of 16 alone made the short arm 8 tokens, which lost on prose (-4.0%, -4.1% and -6.5% in three runs, every round below the default in each). Short fixed drafts without the confidence cut were the fastest settings on prose. The floor arm gives the controller such a setting.

Measured on NVIDIA Thor with the series through 0310 (0155 and 0156 on), same binary, Qwen4-35B-A3B NVFP4 with its MTP head, ten prompts of six kinds, 256 tokens each, greedy, one stream, 3 alternated rounds, median tokens per second, ratio against the default (ceiling 6, three arms) in the same round. A star: faster in every round. A minus: slower in every round.

| setting | JSON | code | table | list | series | prose | all |
|---|---|---|---|---|---|---|---|
| default | 83.5 | 88.3 | 97.5 | 107.7 | 103.0 | 58.2 | 89.3 |
| wide (16 and floor 2) | 94.9 (+13.8%*) | 105.6 (+17.7%*) | 99.6 (+2.2%*) | 127.7 (+18.5%*) | 120.1 (+16.5%*) | 59.4 (+2.1%) | 100.7 (+12.8%*) |
| 16 and floor 1 | +12.2%* | +18.5%* | +1.7%* | +18.0%* | +22.3%* | -2.1%- | +11.4%* |
| 12 and floor 1 | +3.9%* | +8.7%* | +8.0%* | +25.8%* | +18.0%* | -2.4%- | +9.5%* |
| 8 and floor 1 | -3.2%- | +8.2%* | -2.6%- | +13.5%* | +17.2%* | -4.0%- | +4.7%* |
| default, 0155 and 0156 off | -3.9%- | -2.7%- | -1.8% | -1.9%- | +0.5%* | -8.1%- | -2.9%- |
| no drafting | 49.0 | 49.2 | 49.4 | 49.0 | 49.5 | 49.2 | 49.2 |

The floor of 2 is the only setting with no cell below the default. With a floor of one token, prose was 2.1% slower in every round here and 5.1% slower in a run before it on the same series; on the series before 0155 and 0156 the same setting was 4.3% faster on prose and 12.9% faster over all prompts. The row "0155 and 0156 off" shows the cause: those two patches make the short verify steps of the default cheaper, which raised its prose rate by 8%, so the floor arm has less to win there. Measure again when a patch changes the cost of a verify step of 2 to 4 rows. The floor arm with the ceiling of 6 was not a gain (all prompts -0.6%, tables -6.3%, before 0155), so the two parts ship as one switch. A ceiling of 32 was slower than 16. The device reports no GPU clock values; its devfreq files were recorded with the run.

Rejected: keeping the first draft token whatever its confidence, with the cut from the second token on (ceiling 16: prose -8.7% in every round; ceiling 6: all prompts +0.3%); a lookup window as long as the ceiling (within 0.5%); 16 replay sequences of memory (-0.4%).

NemoChonk Nano 95B-A7B with its separate MTP draft file, NVIDIA Thor, the same prompts and method, before 0155 and 0156. Wide drafts lose in every round, so the backend default does not cover a load with a draft model file:

| setting | JSON | code | table | list | series | prose | all |
|---|---|---|---|---|---|---|---|
| default | 51.8 | 61.4 | 52.8 | 60.3 | 56.8 | 42.9 | 55.0 |
| 16 and floor 1 | -7.7% | -15.5% | -3.2% | -14.1% | -0.9% | -4.4% | -8.5% |
| ceiling 16, no floor | -3.2% | -1.4% | -4.5% | -4.3% | +1.7% | -6.2% | -2.5% |
| no drafting | 35.6 | 35.7 | 35.5 | 35.6 | 35.7 | 35.8 | 35.6 |

On this model a draft of the default is short (3.0 draft rows a step, 2.4 accepted), so the ceiling of 6 does not bind, and the controller picks the floor arm where it is the slower choice. The prediction of the floor arm for a separate draft model is not corrected in this patch, and a floor of 2 is not measured on this model. With the backend default (no draft model file allowed) the model ran the same as with the switch off (-0.7%, two equal configurations).

Timing of plain decoding with the floor arm. Before its first choice the controller times every arm in two windows of 16 steps. A window of plain decoding rests the drafter, so it costs 16 plain steps and a wake of 32. With the floor arm, plain decoding gets one window (`warmup_windows` in `draft_policy.h`); a load without the floor arm keeps two. Cause: on a new server the second plain window fell across the end of the first request and into the second, which then started with 37 plain steps. That request (a JSON transform of 256 tokens) ran at 84.2 tokens per second against 94.7 for the default of 6, 9.3% slower in every round, while the default of 6 pays the same window inside its first request. With one window the same request has no plain step and runs at 113.7 (+21.7% in every round), and the first pass over the ten prompts is 14.4% to 16.0% faster than the default of 6 (11.8%, 10.7% and 12.3% before); tables are 1.2% slower in every round, no other cell is slower. The variable `LLAMA_LOCALAI_SPEC_FLOOR=2` and the floor that the patch sets gave the same step trace, so the two paths are one.

A second pass over the same prompts in the same server (the controller has chosen its arms; 3 rounds, same binary) gained less and varied before the paired probes of 0019: all prompts +2.6% to +10.9% against the default of 6, and single cells moved between rounds of the same setting (tables 93 to 118 tokens per second against 116, code edits 108 to 136 against 117). The cause was not the choice of the drafting arms. The MTP drafter ran in one of two speeds, 1.1 to 1.3 ms or 2.7 to 3.3 ms for each drafted token, and every cell followed it: the draft vocabulary guard of 0019 chose the full head of 248,320 tokens on most replies, because its windows of 48 steps compared the heads on different replies (rules for 0018 and 0019). CUDA graphs, host sampling and the graph arenas were measured and are not the cause. With the wide drafts the guard now compares the heads in paired probes. Thor, Qwen4-35B-A3B NVFP4, ten prompts of 256 tokens, two passes per server, 3 alternated rounds, ratio to `LLAMA_LOCALAI_MTP_WIDE=0` (the default of 6), `*` = faster in every round:

| setting | JSON gen | JSON xform | code gen | code edit | table | list copy | list gen | series count | series mult | prose | all, per round |
|---|---|---|---|---|---|---|---|---|---|---|---|
| before, second pass | -1.7% | +33.7%* | -4.0% | -3.2% | -15.7% | +13.2%* | +6.9%* | +17.6%* | +8.2%* | -2.3% | +9.0, +2.5, +2.7 |
| paired probes, second pass | +9.9%* | +57.5%* | +14.6%* | +17.2%* | +4.1% | +21.8%* | +42.2%* | +47.0%* | +9.5%* | +3.4%* | +23.5, +16.9, +16.5 |
| before, first pass | +24.4%* | +21.8%* | +14.1%* | +18.0%* | -0.0% | +29.8%* | +27.1%* | +31.1%* | +1.6% | +6.3%* | +14.0, +15.5, +16.3 |
| paired probes, first pass | +33.2%* | +35.9%* | +26.3%* | +20.0%* | +12.9%* | +35.2%* | +70.3%* | +82.3%* | +38.3%* | +25.7%* | +32.9, +34.2, +34.3 |

Second pass, tokens per second over all prompts: 123.8, 123.6, 123.1 with paired probes, 109.3, 108.4, 108.6 before, 100.3, 105.7, 105.7 for the default of 6. One cell is below the default of 6 in one round (table 113 against 116 in round 3). The greedy text equals plain decoding on 16 of 20 replies for every setting, as before. Still open: at the end of a reply the cap on the draft shortens the long arms, so the controller moves to the floor arm, and the next reply decides between 16 and 8 again; on tables an arm of 8 can be faster than 16.

GB10 (clocks capped below the stock values during the run, before 0155): a ceiling of 16 without the floor arm was equal over all prompts (-0.2%; lists +13.5%, series +6.7%, code -9.8%, tables -8.0%, JSON -3.1%), a ceiling of 8 was 4.2% slower in every round and 32 was 3.3% slower. Wide with the floor arm is not measured there. The GB10 keeps the ceiling of 6.

Output. Every draft token is verified by the model, and a token is kept only when it is the token the model samples. Greedy replies with drafting on are not bit-equal to replies with drafting off on this model, with or without this patch: in the run above the default differed from plain decoding on 2 of the ten prompts and wide on 3 (a different batch shape changes the last bits, and a near tie flips).

Steady state: with the paired probes of 0019, the wide default is 16% to 24% faster than the default of 6 in a second pass over the ten prompts, and 33% to 34% faster in the first pass (table above).

Not measured: a discrete GPU (the backend keeps the ceiling of 6 there; by the code, 6 and 16 rows use the same few-row kernels, and the logits copied per step grow with the rows), Metal, CPU loads, more than one stream (the floor arm is off there and the paused-drafting rules of 0017 are unchanged), sampling with a temperature above 0.

## Rules for the prompt chunk (`localai_prompt_chunk`, `prompt_chunk.h`)

Status: measured on GB10 and Thor; automatic on GB10 with the `localai.moe.fp4` node since 2026-12-25, and automatic for Qwen4 and NemoChonk on NVIDIA GPUs that share memory with the CPU since 2026-12-30, with one slot, and since 2026-12-31 also with several slots under the step limit (all below). The switch and its plumbing are in; the chunk size is 4096 (8192 is slower on GB10 for a
16K prompt, see 0240). The discrete-GPU check is a script (`discrete-chunk.sh`) the owner schedules; it has not run.

Why. A prompt is read in micro-batches (`-ub`, 2048 on GB10 and Thor by default). Every micro-batch reads all
the weights again. On the public NVFP4 file of Qwen4-35B-A3B the 256 experts of one layer are 400 MB, so at 2048
tokens the experts of the 40 layers are read from memory 8 times for a 16K prompt: about 59 ms of reading per
micro-batch at the 273 GB/s of GB10, 470 ms for the prompt, against a measured expert block of 690 ms
(before 0150). At 8192 tokens the reads fall to 2, at 16384 to 1. The expert graph of lane WX in a harness
(per layer, 16384 tokens, gate/up plus down, ms): ub 2048 34.0, ub 4096 27.8 (24.0 with 0150), ub 8192 23.8 (19.1),
ub 16384 23.3 (17.4).

What it does. Before the memory fit, `params_parse` raises `n_batch` and `n_ubatch` to the chunk when the switch is
on, LocalAI chose the batch (`BatchManaged`), the micro-batch equals the batch, the model has GPU layers and is no
embedding model, and the context is larger than the batch. The chunk is capped by the context. The paged serving
budget (adaptive) still gives a prompt the whole batch only while at most one stream decodes, so the longer
chunk does not lengthen the gap between the tokens of streams that decode.

Output. Changing the batch size changes the rounding of the kernels. `llama-perplexity` on the public text
(400 kB markdown), GB10, the reference is ubatch 2048 (the reference of 1024 is the floor of a change of the batch size):

| Context | Ubatch | Mean KL | 99% KL | Top-1 |
| --- | ---: | ---: | ---: | ---: |
| 4,096 | 1024 | 0.0401 | 0.503 | 93.0% |
| 4,096 | 4096 | 0.0418 | 0.525 | 93.2% |
| 4,096 | 8192 | 0.0447 | 0.610 | 92.9% |
| 16,384 | 1024 | 0.0535 | 0.972 | 93.2% |
| 16,384 | 4096 | 0.0596 | 1.069 | 93.1% |
| 16,384 | 8192 | 0.0552 | 0.968 | 92.8% |

The 4096 chunk (mean KL 0.042 at 4K and 0.060 at 16K, rounded) is in the range of a change of 2048 to 1024.

Speed (prompt tokens per second, medians of three rounds, one job per GPU, arms alternated, patch 0240 in the build; GB10
power- and clock-capped):

| GPU | 4,096 tokens | 16,384 tokens |
| --- | ---: | ---: |
| GB10 | +5.7% | +5.8% |
| Jetson Thor | +9.9% | +10.6% |

The chunk size is 4096. 8192 reads a 16K prompt 1.2% slower than 4096 on GB10 and was not carried.

### Automatic with `localai.moe.fp4` (GB10)

Why. The `localai.moe.fp4` node reads every expert weight of a layer once per micro-batch, as the upstream
nodes do. At 2048 tokens a 16K prompt reads the experts 8 times; the gate and up product runs at about 195 GB/s
of the 273 GB/s of GB10, so the reads alone take about 530 ms of the prompt. At 4096 tokens they are read 4
times. The op test of the node (`LOCALAI_MOE_FP4_PERF`, every expert active, stage times with a sync per
stage, ms per call): 2048 tokens gate 1.55, down 0.84, input quantiser 0.21, total 2.68; 4096 tokens gate 1.82,
down 1.27, input quantiser 0.43, total 3.61, which is 33% less per token. The down product (FP32 adds) is also
cheaper per token in one call of 4096 tokens (1.27 ms) than in two of 2048 (1.68 ms).

Rule. With `LLAMA_LOCALAI_PROMPT_CHUNK` unset, `params_parse` turns the chunk on when the variable of the node
asks for it (`1`, `true`, or `2`), every GPU of the load is a GB10, the model file (every shard) has NVFP4
`*_exps` tensors, and the free memory of the GPU before the load holds the model, twice the bytes of those
tensors and 4 GiB (`prompt_chunk_moe_fp4_expected`; the node takes its copy of the experts only when it needs
at most half of the free memory), and the server has one slot: `n_parallel` is 1 after paged serving chose
the slot count (owner decision 2026-12-26). The rule is decided at load, not on the requests that run: a
rule on the active requests would race with requests that arrive, and a longer chunk lengthens the gap
between the tokens of other streams. Paged serving gives a model without an explicit `parallel` 8 slots, so
on a default load the rule needs `parallel: 1` (or paged serving off); servers with several slots are left
to the adaptive prefill budget. `1` or a size keep the chunk for any slot count. The same conditions as for `1` follow (a batch LocalAI chose, a GPU model,
no embedding model, a context above the batch). The log line says which facts decided it, and the patch report
row says `on` with the detail `moe_fp4`. `0` keeps 2048; discrete GPUs, Thor and every load without the node
keep 2048. The rule is a forecast made before the load: when the node does not take its copy after all (less
free memory than the forecast, other processes), the chunk stays at 4096, which is the measured chunk of `1`
above.

Speed. GB10, Qwen4-35B-A3B public NVFP4 file, `llama-server -np 1` with `-b` and `-ub` set to the arm (the same
sizes the rule sets), `LLAMA_LOCALAI_EXT_MOE_FP4=1`, f16 KV cache, context 20,480, 2 alternated rounds of 2
requests (n = 4), time to read the prompt, median (min to max). SM clock 2184 to 2190 MHz under load (maximum
3003 MHz; the clocks of this machine are capped, so the absolute times are above those of a stock DGX Spark).

| Prompt tokens | Node, 2048 | Node, 4096 | Change | Node off, 2048 | Node off, 4096 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 512 | 216.6 (215.2 to 217.3) | 219.4 (214.7 to 232.3) | +1.3% (inside the noise) | 234.9 | 233.9 |
| 4,096 | 938.9 (931.9 to 941.3) | 874.2 (857.2 to 877.3) | -6.9% | 1127.5 | 1060.5 |
| 16,384 | 3712.0 (3700.8 to 3739.9) | 3490.6 (3480.1 to 3493.8) | -6.0% | 4464.8 | 4265.9 |

At 4K and 16K the ranges do not overlap. A 512-token prompt fits in one micro-batch of either size, so it runs
the same work. Decode (128 tokens after a 512-token prompt, n = 4): 56.0 tokens per second for both (55.9 to
56.3 and 55.6 to 56.4), the same text. The used memory of the machine with the server loaded grew by about
410 MiB at 4096 (the compute buffer).

Output. `llama-perplexity`, wikitext-2 test, 8 chunks of 4,096 and 3 chunks of 16,384 tokens, the node on. The
reference has 8-bit activations in every quantised matmul (`GGML_CUDA_MMQ_PREC=q8`, the node off, ubatch 2048):

| Context | Compared | Mean KLD | Same top token | PPL |
| --- | --- | ---: | ---: | ---: |
| 4,096 | node 2048 against the reference | 0.053320 +- 0.001069 | 90.810 +- 0.226% | 6.5675 (reference 6.5357) |
| 4,096 | node 4096 against the reference | 0.053229 +- 0.001044 | 90.614 +- 0.228% | 6.5897 |
| 4,096 | node 1024 against the reference | 0.051828 +- 0.001024 | 90.883 +- 0.225% | 6.5507 |
| 4,096 | node 4096 against node 2048 | 0.070604 +- 0.001412 | 89.265 +- 0.242% | |
| 4,096 | node 1024 against node 2048 | 0.071327 +- 0.001398 | 89.002 +- 0.244% | |
| 16,384 | node 2048 against the reference | 0.046400 +- 0.000770 | 91.564 +- 0.177% | 5.8761 (reference 5.8581) |
| 16,384 | node 4096 against the reference | 0.048220 +- 0.000927 | 91.242 +- 0.180% | 5.8869 |
| 16,384 | node 1024 against the reference | 0.047564 +- 0.000832 | 91.450 +- 0.178% | 5.8787 |
| 16,384 | node 4096 against node 2048 | 0.062480 +- 0.001103 | 89.936 +- 0.192% | |
| 16,384 | node 1024 against node 2048 | 0.061948 +- 0.001011 | 90.046 +- 0.191% | |

The 4096 chunk is as close to the reference as 2048 and 1024 (0.053 at 4K, 0.046 to 0.048 at 16K). Against
the 2048 output it moves by 0.071 and 0.062 (rounded), the same as a change from 2048 to 1024 with the node
(0.071 and 0.062): with the node, a change of the micro-batch moves the output as far as the node itself does
(rules of `localai.moe.fp4`), because the model is sensitive to the last digits of the expert output.

Not measured: discrete GPUs with compute capability 12.0 (the rule keeps 2048 there), NemoChonk (its experts
are MXFP4, so the rule does not fire), a load whose memory forecast is wrong, and the rule through the real
backend on GB10 (the rule is unit tested, the backend built and its tests ran on a Jetson board; the speed comes from
`llama-server` with the sizes the rule sets).

Tests: `prompt_chunk_test` (unit test of the decision and of the rule), `patch_switches_test`, `patch_report_test`.

### Automatic with one slot (shared-memory NVIDIA, measured architectures, 2026-12-30)

Why. The chunk was measured to win on GB10 and Thor without the `localai.moe.fp4` node too (the tables above; with the
node off, 1127.5 ms to 1060.5 ms at 4K on GB10), but Automatic used it only with the node. With
several slots a wide chunk makes the decoding streams wait, so the rule kept the one-slot condition until the step limit was measured (next but one section: since 2026-12-31 it is `one slot or step limit`).

Rule. With `LLAMA_LOCALAI_PROMPT_CHUNK` unset and the node rule not met, `params_parse` turns the chunk on when the
server has one slot (`n_parallel` 1 after paged serving chose the slot count) or, since 2026-12-31, several slots with
`localai_prompt_chunk_slots` on (see the last section), LocalAI chose the batch, the batch is 2048 (a batch of 512 that LocalAI chose because the
compute buffer of a large context would not fit stays), the micro-batch equals the batch, the model has GPU layers
and is no embedding model, every GPU of the load is NVIDIA, shares memory with the CPU and has compute capability
11.0 or newer (`auto_prompt_chunk_one_slot`, a device property, no card list), and the `general.architecture` key
of the model file is one where the chunk was measured: `qwen4exp` and `nemochonk` (`prompt_chunk_arch_measured`).
Other architectures keep 2048 until they are measured. The log line names the architecture, and the patch report
row says `on` with the detail `one_slot`. Paged serving gives a model without an explicit `parallel` 8 slots, so a
default load needs `parallel: 1` (or paged serving off) for this rule.

Speed. One slot, the backend (`grpc-server`, batch chosen by LocalAI, 2048), context 32,768, no drafting, the
chunk set with `localai_prompt_chunk:true` (the sizes the rule sets), f16 KV cache, 2 measured requests per cell
after one dropped, ms to read the prompt, median (min to max). GB10: 3 alternated rounds (n = 6, NemoChonk n = 8),
SM clock 2184 to 2190 MHz under load (maximum 3003 MHz; the clocks of this machine are capped, so the absolute
times are above those of a stock DGX Spark). Thor: 2 alternated rounds (n = 4).

| GPU | Model | Prompt | Automatic | Chunk 4096 | Change |
| --- | --- | ---: | ---: | ---: | ---: |
| GB10 | Qwen4-35B-A3B NVFP4 | 512 | 230.7 (229.8 to 233.1) | 231.8 (229.3 to 234.9) | inside the noise |
| GB10 | Qwen4-35B-A3B NVFP4 | 4,096 | 957.9 (952.7 to 960.7) | 895.7 (891.9 to 900.9) | 6.5% faster |
| GB10 | Qwen4-35B-A3B NVFP4 | 16,384 | 3702.0 (3690.5 to 3732.1) | 3512.7 (3505.4 to 3526.2) | 5.1% faster |
| GB10 | NemoChonk Nano | 4,096 | 1943.6 (1930.5 to 1953.5) | 1795.5 (1789.4 to 1808.4) | 7.6% faster |
| GB10 | NemoChonk Nano | 16,384 | 7831.5 (7801.6 to 7873.0) | 7161.3 (7142.3 to 7168.7) | 8.6% faster |
| Thor | Qwen4-35B-A3B NVFP4 | 4,096 | 2045.1 (2043.5 to 2046.3) | 1806.5 (1794.0 to 1814.9) | 11.7% faster |
| Thor | Qwen4-35B-A3B NVFP4 | 16,384 | 8169.2 (8165.6 to 8176.3) | 7248.8 (7233.4 to 7257.8) | 11.3% faster |
| Thor | NemoChonk Nano | 4,096 | 3582.7 (3573.4 to 3608.4) | 3202.0 (3195.7 to 3209.0) | 10.6% faster |
| Thor | NemoChonk Nano | 16,384 | 14777.0 (14751.6 to 14808.3) | 13134.9 (13129.3 to 13141.2) | 11.1% faster |

At 4K and 16K the ranges do not overlap. Decode (128 tokens after a 512-token prompt) is the same: 16.1 ms per
token on GB10 and 18.2 ms on Thor for Qwen4, 23.8 to 23.9 ms on GB10 and 28.1 to 28.2 ms on Thor for NemoChonk.

Output. `llama-perplexity`, wikitext-2 test, 8 chunks of 4,096 and 3 chunks of 16,384 tokens, f16 KV cache. On
Thor the reference is the exact path (`LLAMA_LOCALAI_INT8_DENSE_WIDE=0`, `LLAMA_LOCALAI_EXT_ROWS16=0`, ubatch
2048), and the chunk is compared alone (the same path at 4096) and with Automatic; on GB10 the reference is
Automatic at 2048. "Budget" is the change of the micro-batch from 2048 to 1024 on the same path.

| GPU | Model | Context | Chunk 4096 | Budget (1024) | Automatic | Automatic + chunk |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Thor | Qwen4-35B-A3B | 4,096 | 0.0206, 94.3% | 0.0202, 94.3% | 0.0217, 93.9% | 0.0217, 93.9% |
| Thor | Qwen4-35B-A3B | 16,384 | 0.0182, 94.6% | 0.0183, 94.7% | 0.0199, 94.5% | 0.0197, 94.4% |
| Thor | NemoChonk Nano | 4,096 | 0.0022, 97.9% | 0.0023, 97.7% | | |
| Thor | NemoChonk Nano | 16,384 | 0.0023, 98.0% | 0.0021, 98.1% | | |
| GB10 | Qwen4-35B-A3B | 4,096 | 0.0716, 89.0% | 0.0724, 88.7% | | |
| GB10 | Qwen4-35B-A3B | 16,384 | 0.0620, 90.2% | 0.0624, 90.2% | | |
| GB10 | NemoChonk Nano | 4,096 | 0.0374, 92.5% | 0.0387, 92.3% | | |
| GB10 | NemoChonk Nano | 16,384 | 0.0335, 92.8% | 0.0338, 92.9% | | |

Mean KLD and the share of positions with the same top token. The chunk moves the output as far as the change
from 2048 to 1024, on both GPUs and both models. Greedy replies (Thor, Qwen4-35B-A3B, 8 prompts, 256 tokens, CUDA
graphs off): the exact path gives the same 256 tokens in two builds; against it the chunk keeps 15.4 tokens on
average at 4K (median 16.5) and 14.1 at 16K (median 8), the 2048-to-1024 change 25.6 (median 19) and 21.5 (median
17.5). Both fork on the same prompts, near the same tokens; one long reply of the 1024 arm (86 tokens) lifts its
mean at 4K.

Not measured: other architectures (they keep 2048), loads with several slots (excluded by the rule), and the
greedy replies of NemoChonk with the chunk (the job ran out of time). Discrete GPUs: the rule does not fire on
them; on an RTX 5090 (Qwen4-35B-A3B NVFP4, one slot, 4 alternated rounds) the backend with the rule and the
backend without it read prompts of 512, 4K and 16K tokens in 62.4 and 60.6 ms, 283.5 and 283.1 ms, 1010.7 and
1015.0 ms, and decode at 4.62 and 4.61 ms per token (inside the noise), and the patch report says the chunk is off.

Tests: `prompt_chunk_test` (the rule of the device class with one slot and with the step limit, the batch of 512, the architectures), `device_rules_test` (the
row of `auto_prompt_chunk_one_slot`).

### Several slots: `localai_prompt_chunk_slots` (2026-12-27)

Paged serving gives 8 slots to a model that does not set parallel, so the one-slot rule above never fired on a
default load, and an explicit chunk (On, the Maximum level) ran 4096-token steps next to decoding slots. With one
slot decoding, the adaptive budget gives the whole step to the prompt, so that slot waited for a 4096-token step.

What it does. The server loop limits each step (`serving_policy::step_batch_limit`, hook in 0002): when no slot adds a
decode token to the step, the step may hold the whole chunk; when one or more do, it holds at most the batch of the
load before the chunk (`common_params::prefill_step_cap`, 2048). The budget then works inside that limit, so a step
next to decoding slots is the step of a load without the chunk. The signal is the list of decoding slots that the
loop already builds; nothing else is tracked. With the limit, the Automatic rule of the chunk (node on GB10, NVFP4
experts, free memory) also applies with several slots. `LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS=0` gives the earlier
behaviour exactly (no limit, both Automatic rules need one slot). Discrete GPUs: the node does not run there and the Maximum
class does not admit them, so only a chunk the user sets reaches them, and the limit brings its steps next to
decoding slots back to 2048.

Thor (Qwen4-35B-A3B NVFP4, the default load through the backend: batch chosen by LocalAI, 8 slots, MTP; the chunk set
with `LLAMA_LOCALAI_PROMPT_CHUNK=1` because the node does not run on Thor; 2 alternated rounds, ms, median (min-max)):

| case | default load, no chunk | chunk, limit on | chunk, limit off (earlier behaviour) | chunk, one slot |
|---|---|---|---|---|
| 16K prompt alone | 9,220.0 (9,208.6-9,222.9) | 8,221.3 (8,209.7-8,229.0) | 8,231.7 (8,216.1-8,242.2) | 8,237.4 (8,224.7-8,262.7) |
| 16K prompt, 1 slot decoding | 9,737.6 | 9,828.1 | 8,576.1 | |
| longest gap of the decoding slot | 1,211.4 | 1,263.9 | 2,119.1 | |
| p99 gap of the decoding slot | 1,176.7 | 1,171.7 | 218.9 | |
| 16K prompt, 3 slots decoding | 14,694.6 | 14,712.3 | 14,679.6 | |
| 16K prompt, 7 slots decoding | 24,630.6 | 24,736.1 | 24,860.0 | |
| decode tok/s per slot, 3 / 7 slots decoding | 15.7 / 10.2 | 15.3 / 10.0 | 16.0 / 9.9 | |

Alone, the 8-slot load is as fast as one slot and 10.8% faster than the default load. With one slot decoding, the
limit keeps its longest gap near the default load (the last step is about 45 ms longer: the near-end checkpoint
split follows `n_ubatch`, 4096) where the earlier behaviour gave 2.1 s gaps. With 3 and 7 slots decoding the budget
already holds the prompt below 2048 tokens per step, so the three arms run the same steps; their spread (up to 2.5% on
tok/s) is the noise. GB10 numbers with the node: pending.

### The rule of the device class with several slots (2026-12-31)

Rule. `one_slot_rule && (n_parallel == 1 || step_cap)` in `prompt_chunk_target`: the Automatic rule of the device class and
the measured architectures (`qwen4exp`, `nemochonk`) now also admits a load with several slots while
`localai_prompt_chunk_slots` is on (the default), so a default load with the 8 slots of paged serving gets the 4096 chunk.
The other conditions are unchanged (a batch of 2048 that LocalAI chose, no `ubatch` set by the user, shared-memory NVIDIA
at compute capability 11.0 or newer, a GPU model, no embedding model). The step limit (`prompt_chunk_step_cap`, the same
one the node rule uses) holds a step to the batch of 2048 while a slot decodes and gives the whole chunk to a step where no
slot does. No new switch; `LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS=0` brings the one-slot condition back.

Measured (lane MS8, follow-up r2; the tree of the one-slot rule, arms: chunk off, chunk with the step limit; GB10 6 reps per
arm per cell, 4 boots ABBA, SM clock 2,184 MHz; Thor 2 to 4 reps per arm, 4 boots, fewer repetitions per cell). The gap is the
gap between consecutive messages of one decoding stream while a prompt arrives:

| 16K prompt arriving next to | longest gap, chunk against off | p99 gap | prompt first token |
|---|---|---|---|
| 1 decoder | GB10 0.2% longer, Thor 1.5% shorter | within 1.5% | GB10 0.7% longer, Thor 0.5% shorter |
| 2 decoders | same | same | 0.0% (GB10), 0.3% longer (Thor) |
| 4 decoders | same | same | 0.1% longer (GB10 and Thor) |
| 7 decoders (all 8 slots busy) | same (GB10), 0.7% longer (Thor) | within 1.5% | GB10 0.4% longer, Thor 1.1% longer |
| 4K prompt, 2 decoders | same | same | GB10 0.5% longer, Thor 1.2% longer |

So the step limit leaves the decoders' gaps where they were (the largest difference is 1.5%, inside the spread of the off
arm) and costs a prompt that arrives next to them 0% to 1.2% more time. With nobody decoding the first token of one prompt
is 6.9% (4K) and 6.3% (16K) shorter on GB10 and 11.0% and 11.6% shorter on Thor (the first sections of this part).

Cost, said plainly. Eight 4K prompts that arrive at once with no slot decoding (the limit never engages: the step is the
wide chunk): the whole batch is done 15.2% sooner on GB10 (10.9 s to 9.3 s) and 29.3% sooner on Thor (24.1 s to 17.1 s);
the mean first token is 6.2% later on GB10 and 11.5% earlier on Thor; **the earliest first token is later**: 51% later on
GB10 (5.2 s to 7.9 s) and 28% later on Thor (11.9 s to 15.2 s), because the off arm serves the prompts in two waves and the
chunk serves all eight together. The output change is the one of the one-slot rule (the same kernels, the same chunk).

## Rules for 0320 (the NInfer GDN kernels for more head layouts)

Status: carried, editor switch `localai_gdn_heads` in the row "Faster prompts"; it takes part in Maximum. Unset
(Automatic): on for Jetson Thor and GB10, off elsewhere. Every other GPU, discrete cards such as the RTX 5090 included, keeps the upstream path unless the switch is set to 1, because none was measured on a discrete card. Set to 1: every NVIDIA GPU where 0128 runs. It acts only
where 0128 runs (`localai_gdn_ninfer_enabled()`), so `localai_gdn_ninfer:false` turns it off too. It changes the last
bits of the output.

What it does. 0128 takes 16 q/k heads with 32 value heads and 0107 takes 16 q/k heads with 16, 32, 48 or 64 value
heads; every other layout ran the kernel that goes one token at a time (NemoChonk Nano: 24 q/k heads and 24 value
heads), and the padded value heads of NemoChonk Nano (64 live columns of 128) run through it too. The chunked kernels of 0128 do not depend on the head counts. `select_gdn_mma_path()` sends a layout with whole
q/k head groups (`H % H_k == 0`, up to 256 value heads, 64 tokens or more, F32 inputs, 16-byte aligned q, k and v) to
them (header `localai-gdn-heads.cuh`, hook in `gated-delta-net-mma.cu`). The layouts of 0107 and 0128 keep their
kernels.

Output. q, k and the value tile are BF16 in the tensor cores, as in 0128, so the output differs in the last bits and a
greedy reply can differ. Against the kernel that goes one token at a time (`LLAMA_LOCALAI_GDN_HEADS=0`): mean KL
0.0040 at a 4K and 0.0028 at a 16K context, the same top token at 98.39% and 98.30% of positions, perplexity ratio 1.0007 and 0.9997 (`llama-perplexity --kl-divergence`, NemoChonk Nano, 2 chunks at 4K and 1 chunk at 16K).

Speed, Jetson Thor, NemoChonk Nano (Mistral 5 Nano GGUF), `llama-server -ub 2048 -fa on`: prompt processing in ms, mean of 2 rounds with the arms alternated (round 1 / round 2). The other switches of this series are off.

| Prompt tokens | all off | 0320 on |
|---:|---|---|
| 512 | 973.6 (972.2 / 975.0) | 883.6 (886.5 / 880.6), -9.2% |
| 4096 | 5220.1 (5234.8 / 5205.5) | 4554.7 (4560.5 / 4548.8), -12.7% |
| 16384 | 21071.0 (21088.1 / 21053.9) | 18451.3 (18470.6 / 18432.1), -12.4% |

Every round was faster.

Speed, GB10 (DGX Spark), same model and harness. The clocks were capped (the SM clock was 2184 to 2190 MHz under load, the maximum is 3003 MHz), so the absolute times are below a stock GB10.

| Prompt tokens | all off | 0320 on |
|---:|---|---|
| 512 | 494.9 (491.7 / 498.1) | 456.7 (450.3 / 463.2), -7.7% |
| 4096 | 2687.3 (2703.0 / 2671.5) | 2460.9 (2456.3 / 2465.5), -8.4% |
| 16384 | 10553.9 (10514.4 / 10593.5) | 9762.5 (9721.2 / 9803.7), -7.5% |

Every round was faster. The KL figures above were measured on Jetson Thor only.

Tests: apply `patches/tests/0320-gdn-heads-tests.diff` and run `test-backend-ops -o GATED_DELTA_NET`
with `LLAMA_LOCALAI_GDN_HEADS=0`, unset and `=1`. The 5 added cases of `test_gated_delta_net` use 24 and 8 heads
(whole chunks, tails, two sequences, grouped value heads) and `test_gdn_padded_v` adds 4 cases with padded value heads (24 heads with 64 live columns, 16 with 96, 4 with 16); the tests, the replay case included, allow a normalised error of 5e-5 where the chunked
kernels run. Also `patch_switches_test` and `patch_report_test`. `LLAMA_LOCALAI_GDN_HEADS_TRACE` prints the layouts the
switch takes.

## Rules for 0322 (the recurrent convolution reads q, k and v in place)

Status: carried, editor switch `localai_qkv_conv` in the row "Faster prompts"; it does not take part in Maximum. Unset
(Automatic): on for Jetson Thor and GB10, off elsewhere. Every other GPU, discrete cards such as the RTX 5090 included, keeps the upstream path unless the switch is set to 1, because none was measured on a discrete card. Set to 1: every CUDA GPU. The output is bit-identical.

What it does. When the input of the convolution of a recurrent layer is a `CONCAT` of two or three projections
(NemoChonk Nano: q, k and v), the `CONCAT` nodes copy all projections once more. The new kernel reads each projection
where it is and does the conv state window, the store of the last columns, the convolution and the SiLU, with the
arithmetic of `ssm_conv_state_f32`. `graph_optimize` moves the `CONCAT` nodes in front of the conv state and keeps the
projections allocated until the SiLU (`localai_qkv_conv::mode()` alone decides this, so the node order does not depend
on the device test). It acts on prompt batches of 64 tokens or more; shorter ones keep the upstream kernels. Headers
`localai-qkv-conv.cuh` and `localai-qkv-conv-policy.cuh`.

Output. The arithmetic is that of the existing kernel, so the output is bit-identical. The logits hash of the first 16 tokens at 4K and at 16K is the same with the switch on and off.

Speed, Jetson Thor, NemoChonk Nano (Mistral 5 Nano GGUF), `llama-server -ub 2048 -fa on`: prompt processing in ms, mean of 2 rounds with the arms alternated (round 1 / round 2). 0322 is added to 0320 (on in both columns); the other switches of this series are off.

| Prompt tokens | all off | 0320 on | 0320 and 0322 on |
|---:|---|---|---|
| 512 | 973.6 (972.2 / 975.0) | 883.6 (886.5 / 880.6), -9.2% | 853.5 (851.6 / 855.4), -3.4% against 0320 alone, -12.3% against all off |
| 4096 | 5220.1 (5234.8 / 5205.5) | 4554.7 (4560.5 / 4548.8), -12.7% | 4282.9 (4290.5 / 4275.3), -6.0% against 0320 alone, -18.0% against all off |
| 16384 | 21071.0 (21088.1 / 21053.9) | 18451.3 (18470.6 / 18432.1), -12.4% | 17362.1 (17386.6 / 17337.6), -5.9% against 0320 alone, -17.6% against all off |

Every round was faster in both steps.

Speed, GB10 (DGX Spark), same model and harness, with the same capped clocks (2184 to 2190 MHz under load, maximum 3003 MHz; the absolute times are below a stock GB10).

| Prompt tokens | all off | 0320 on | 0320 and 0322 on |
|---:|---|---|---|
| 512 | 494.9 (491.7 / 498.1) | 456.7 (450.3 / 463.2), -7.7% | 445.4 (440.7 / 450.1), -2.5% against 0320 alone, -10.0% against all off |
| 4096 | 2687.3 (2703.0 / 2671.5) | 2460.9 (2456.3 / 2465.5), -8.4% | 2342.9 (2332.9 / 2352.9), -4.8% against 0320 alone, -12.8% against all off |
| 16384 | 10553.9 (10514.4 / 10593.5) | 9762.5 (9721.2 / 9803.7), -7.5% | 9261.9 (9193.4 / 9330.5), -5.1% against 0320 alone, -12.2% against all off |

Every round was faster in both steps. On GB10 too the logits hash of the first 16 tokens at 4K and at 16K is the same with the switch on and off.

Tests: apply `patches/tests/0322-qkv-conv-tests.diff` and run `test-backend-ops` (the fusion cases) with
`LLAMA_LOCALAI_QKV_CONV=0`, unset and `=1`. `test_qkv_conv` adds 5 cases: two and three projections, tails, two and
three sequences, and a batch too short to fuse. `LLAMA_LOCALAI_QKV_CONV_TRACE` prints the runs.

## Rules for 0327 (the GDN close of a separate attn_gate, also into the int8 path)

Status: carried, editor switch `localai_gdn_close_split` in the row "Faster prompts"; it does not take part in Maximum.
Unset (Automatic): on for Jetson Thor and GB10, off elsewhere. Every other GPU, discrete cards such as the RTX 5090
included, keeps the separate nodes unless the switch is set to 1, because none was measured. Set to 1: every NVIDIA GPU
where 0125 runs. The output is bit-identical. It needs 0125 (`LLAMA_LOCALAI_GLUE`) on for the device.

Why. 0125 fuses the close of a gated delta net layer (`RMS_NORM`, `MUL` by the norm weight, `SIGMOID` of the gate z,
`MUL`, then the `MUL_MAT` of `ssm_out`) into the q8_1 quantizer of MMQ, but only when nothing else is between the nodes.
A file that keeps the gate projection as a tensor of its own (`attn_gate`; the public NVFP4 file of Qwen4-35B-A3B does)
puts that `MUL_MAT` between the norm and the `SIGMOID`, so the close never fused on that file. From block 8 on `ssm_out`
also takes the int8 GEMM of 0122, which 0125 does not feed.

What it does. `graph_optimize` moves the `RMS_NORM` and its `MUL` to just in front of the `SIGMOID` when the nodes between
them are only the gate `MUL_MAT` and views, and none of them reads the norm (`localai-gdn-close-order.cuh`). The fusion of
0125 then matches. When `ssm_out` takes the int8 path of 0122, a new kernel (`localai-gdn-close-i8.cuh`) does the norm,
the weight, the gate and the per-token int8 quantization of 0147 in one pass (one warp per token) and writes the int8
image and the scales that the int8 GEMM reads; an optional producer argument of `localai_int8_dense_mul_mat` takes it.
Otherwise the q8_1 quantizer of 0125 runs. A file with one merged qkvz tensor is not changed: its z is a slice of that
matmul, and 0125 handles it as before.

Output. Both kernels repeat the arithmetic of the unfused nodes (the same sum, scale, sigmoid and rounding), so the
output is bit-identical. The logits hash of the first 16 tokens at 4K and at 16K is the same with the switch on and off, with `localai_int8_dense_wide` off and on (Jetson Thor).

Speed. Jetson Thor, Qwen4-35B-A3B (public NVFP4 file), `llama-server -ub 2048 -fa on`: prompt processing in ms,
mean of 2 rounds with the arms alternated (round 1 / round 2). The other switches are at their defaults; the last two
columns also have `LLAMA_LOCALAI_INT8_DENSE_WIDE=1` (0146).

| Prompt tokens | 0327 off | 0327 on | 0146 on, 0327 off | 0146 and 0327 on |
|---:|---|---|---|---|
| 512 | 500.7 (498.7 / 502.6) | 495.3 (495.2 / 495.4), -1.1% | 477.8 (472.6 / 482.9) | 476.5 (473.6 / 479.5), -0.3% |
| 4096 | 2317.9 (2320.8 / 2315.0) | 2287.9 (2282.7 / 2293.1), -1.3% | 2188.9 (2185.2 / 2192.6) | 2163.3 (2164.4 / 2162.2), -1.2% |
| 16384 | 9336.8 (9338.7 / 9334.9) | 9231.7 (9228.0 / 9235.3), -1.1% | 8845.4 (8860.1 / 8830.8) | 8756.0 (8759.9 / 8752.1), -1.0% |

Every round with 0327 on was faster than the same round with it off, except the first 512-token round with 0146 on
(473.6 against 472.6 ms). It acts on the 30 gated delta net layers of this model.

GB10 (DGX Spark), same model and harness, with the capped clocks (2184 to 2190 MHz under load):

| Prompt tokens | 0327 off | 0327 on | 0146 on, 0327 off | 0146 and 0327 on |
|---:|---|---|---|---|
| 512 | 235.7 (227.4 / 244.0) | 228.6 (227.9 / 229.3), -3.0% | 227.2 (227.5 / 226.9) | 221.1 (216.3 / 225.9), -2.7% |
| 4096 | 1152.9 (1144.9 / 1160.9) | 1127.9 (1130.0 / 1125.8), -2.2% | 1106.2 (1099.4 / 1112.9) | 1087.1 (1091.4 / 1082.7), -1.7% |
| 16384 | 4567.6 (4555.1 / 4580.1) | 4419.6 (4431.3 / 4407.9), -3.2% | 4361.3 (4346.9 / 4375.7) | 4244.0 (4242.1 / 4245.8), -2.7% |

Every round was faster except the first 512-token round with 0146 off (227.9 against 227.4 ms). The logits hash
is the same with the switch on and off. On NemoChonk Nano 0327 does not act (same hash). Measured with an nsys trace at 16K
on Thor: without 0327 the close is three kernels per layer (norm, gate and the quantizer of the next matmul).

Tests: apply `patches/tests/0327-gdn-close-split-tests.diff` and run `test-backend-ops -o GDN_CLOSE_SPLIT` with
`LLAMA_LOCALAI_GDN_CLOSE_SPLIT` unset and `=1`, and with `LLAMA_LOCALAI_INT8_DENSE=0` for the q8_1 path (7 of 7 pass at each
on Jetson Thor). With `=0` both copies get the extra reader, because 0125 alone fuses the first copy onto MMQ while
the int8 path takes the second. `test_gdn_close_split` builds the graph in the node order of a
separate `attn_gate` and compares two copies of it bit for bit, the second with a reader of the norm that blocks the move;
7 cases: Q8_0, Q6_K and Q5_K weights, 8 to 32 heads, two sequences, tails, and a batch too short for the int8 path.
`LLAMA_LOCALAI_GLUE_TRACE=1` prints `gdn_close int8` for each close that feeds the int8 GEMM.

## Rules for 0342 (token bands of the int8 dense GEMM)

Status: carried, editor switch `localai_int8_dense_band` in the row "Faster prompts"; it does not take part in Maximum.
Unset (Automatic) and set to 1: on for every NVIDIA GPU where the int8 GEMM of 0122 runs. Set to 0: off, the grid keeps
the order of 0122. The output is bit-identical. `LLAMA_LOCALAI_INT8_DENSE_BAND_KB` sets the image size of one band in KiB
instead of a third of L2, and the bands then start above that size (tests).

Why. The grid of `li8d_gemm` (0122, with the 64-token tile of 0147) runs the token tiles of one weight tile one after the
other, so each weight tile of 128 rows reads the whole int8 image of the activation (tokens x K bytes) again. While the
image stays in the L2 cache these reads hit L2. When it does not, every weight tile reads it from memory again. On GB10
(24 MiB of L2) the image of a batch of 8192 tokens is 16 MiB at K 2048 and 32 MiB at K 4096, and the GEMM of the
attention projections of Qwen4-35B-A3B (public NVFP4 file, int8 path from block 8 on) became 1.6 to 2.8 times slower per
token than at a batch of 4096 tokens. In an nsys trace of a 16K-token prompt, ms per call, `-ub 4096` / `-ub 8192`: attn_qkv
1.16 / 3.93, attn_gate 0.61 / 2.03, ssm_out 0.59 / 3.15, attn_output 0.54 / 3.01. The quantizers and the projections with
a small N (attn_k, attn_v) do not change. It is a cache effect of the block order, not a threshold of the kernel.

What it does. `localai_int8_dense_band_tiles()` (`localai-int8-dense-policy.cuh`) reads `cudaDevAttrL2CacheSize` once
per device and takes a third of it as the budget of one band. When the image of the batch is larger than 0.55 of L2, the
token tiles are split into the fewest bands of equal size whose image fits in the budget, and the block index is
remapped: a band walks every weight tile, then the next band starts. A band of one third leaves room in L2 for the weight
tiles and the output. When the image is not larger than 0.55 of L2, when L2 is not known or when the switch is 0, there is
one band: the order of 0122. Only the order of the blocks changes; every block computes the same tile with the same int32
sums and scales.

Why 0.55 of L2. Below it the stock order still keeps the image in L2 next to the weight tiles, and two bands read every
weight tile twice. GB10, `test-int8-dense-band`, best of a process, median of 3 processes, ms, bands off / on (bands of a
third of L2), the image as a share of L2:

| Case | Tokens | Image / L2 | Off | On |
|---|---:|---:|---|---|
| attn_qkv (N 8192, K 2048) | 4100 | 0.34 | 1.367 | 1.475, 7.9% slower |
| attn_qkv | 4608 | 0.38 | 1.458 | 1.544, 5.9% slower |
| attn_qkv | 5120 | 0.42 | 1.640 | 1.700, 3.7% slower |
| attn_qkv | 6144 | 0.50 | 2.218 | 2.500, 12.7% slower |
| attn_qkv | 7168 | 0.58 | 3.230 | 2.276, 29.5% faster |
| attn_qkv | 8192 | 0.67 | 3.584 | 2.653, 26.0% faster |
| attn_q (N 8192, K 2048) | 6144 | 0.50 | 2.186 | 2.504, 14.5% slower |
| attn_q | 7168 | 0.58 | 3.145 | 2.279, 27.6% faster |
| attn_gate (N 4096, K 2048) | 6144 | 0.50 | 1.244 | 1.404, 12.9% slower |
| attn_gate | 7168 | 0.58 | 1.709 | 1.348, 21.1% faster |
| ssm_out (N 2048, K 4096) | 4100 | 0.68 | 0.976 | 0.958, 1.8% faster |
| ssm_out | 5120 | 0.83 | 1.641 | 1.177, 28.3% faster |
| attn_output (N 2048, K 4096) | 4352 | 0.71 | 1.074 | 1.009, 6.1% faster |
| attn_output | 6144 | 1.00 | 2.609 | 1.423, 45.4% faster |

Every K 2048 case from 0.34 to 0.50 of L2 is slower in bands (3.7% to 14.5%), every case from 0.58 on is faster.

Output. Bit-identical. `test-int8-dense-band` prints an FNV hash of the output of 7 shapes of Qwen4-35B-A3B at 2048 to
16384 tokens: the hash is the same with the switch off, on, and with bands of 3000 to 16384 KiB (Jetson Thor).
`test-int8-dense` passes with `LLAMA_LOCALAI_INT8_DENSE_BAND_KB=64` (many small bands) and with the switch off. On the
model, the hash of 32 greedy tokens with the top-5 logprobs at 4K and 16K is the same with the switch off and on, at
`-ub 2048`, 4096, 8192 and 16384 (GB10) and at `-ub 8192` (Jetson Thor).

Speed. GB10 (DGX Spark), Qwen4-35B-A3B (public NVFP4 file), `localai_ext_moe_fp4` on, one slot, `-fa on`, the other
switches at their defaults, capped clocks (2190 MHz under load). Prompt processing in ms, median of 6 runs (2 rounds of 3,
the arms alternated), min-max in brackets:

| `-ub` | Prompt tokens | 0342 off | 0342 on |
|---:|---:|---|---|
| 4096 | 4096 | 841.4 (810.7-853.5) | 840.8 (805.3-1101.2), same |
| 4096 | 16384 | 3282.2 (3246.4-3297.2) | 3255.3 (3225.9-3288.0), 0.8% faster (noise level) |
| 8192 | 4096 | 834.6 (830.4-850.5) | 843.4 (833.5-878.2), 1.1% slower (noise level, a 4K prompt is one batch with no bands) |
| 8192 | 16384 | 3559.5 (3493.2-3596.0) | 3344.5 (3241.6-3351.5), 6.0% faster |
| 16384 | 4096 | 836.5 (826.3-1110.3) | 840.8 (834.5-879.0), same |
| 16384 | 16384 | 4045.5 (3980.3-4061.6) | 3507.7 (3428.1-3601.8), 13.3% faster |

With bands of 16 MiB (`LLAMA_LOCALAI_INT8_DENSE_BAND_KB=16384`, two thirds of L2) the 16K prompt at `-ub 8192` took
3446.2 ms, 3.2% faster than off: a third of L2 is the better budget. A third round at `-ub 8192` (3 runs per arm) gave
3565.3 / 3334.1 ms for the 16K prompt, 6.5% faster. In the trace at `-ub 8192` the GEMM per call drops to
the cost per token of `-ub 4096`: attn_qkv 2.34 ms, attn_gate 1.20, ssm_out 1.21, attn_output 1.17; all int8 GEMMs of the
16K prompt take 319.6 ms instead of 584.6 ms (339.0 ms at `-ub 4096`). Wider prompt batches no longer lose speed in the
int8 GEMM; with 0342 on, a 16K prompt at `-ub 8192` is still 2.7% slower than at `-ub 4096`, because other kernels grow
with the batch (the shared expert leaves the int8 path at 8192 tokens, the MMQ of blocks 0 to 7, the indexer and top-k).

At the default batch of 2048 tokens no image is larger than 8 MiB, and the bands start above 13.2 MiB on GB10, so they never run there;
the same holds for Jetson Thor (32 MiB of L2) and for discrete cards with more L2. Default width, `-ub 2048`, 8 slots,
the same model on GB10, off / on, median of 9 runs (3 rounds of 3): 220.0 / 218.6 ms at 512 tokens, 1027.1 / 1030.6 ms at
4K, 4056.4 / 4061.3 ms at 16K. This is an A/A measure, because the bands do not run: the spread is noise.

Kernel time, Jetson Thor, `test-int8-dense-band`, Q8_0 weights, best of a process, median of 3 processes, ms, off / on:
attn_qkv (N 8192, K 2048) 16.061 / 10.013 at 16384 tokens and 5.540 / 5.043 at 8192; ssm_out (N 2048, K 4096) 8.145 / 6.139
at 16384 and 4.158 / 3.341 at 8192; attn_output 8.101 / 6.045 and 3.955 / 3.202. At 2048 and 4096 tokens the shapes are within
the noise of the timer.
GB10, the same test and method: attn_qkv 10.561 / 5.306 at 16384 tokens and 2.911 / 2.646 at 8192; attn_gate 7.399 / 3.091
and 2.331 / 1.555; attn_q 13.990 / 5.316 and 4.160 / 2.663; ssm_out 7.282 / 3.647 and 3.744 / 1.874; attn_output 7.720 / 3.706
and 3.729 / 1.869. At 2048 and 4096 tokens the cases are within 4% either way (attn_k at 2048 tokens, 0.111 / 0.102 ms, within 9%), as
are the arms that run the same launch.

The prompt times and the GB10 kernel times above were measured with the bands starting at a third of L2. The start of 0.55
of L2 gives the same launches at these batch sizes (every image is either 8 MiB or less, or 16 MiB or more); it only
changes batches with images between 8 and 13.2 MiB on GB10, the slower cases of the table above. On Jetson Thor (32 MiB of
L2) the start is 17.6 MiB, so a batch of 8192 tokens at K 2048 (16 MiB) keeps the order of 0122 there.

Discrete GPUs. The bands are on by default there too, because they are bit-identical and only act on an image larger
than 0.55 of L2: on an RTX 5090 (96 MiB of L2) that is more than about 27000 tokens of K 2048 or 13500 tokens of K 4096, so
the default batch never reaches it. A discrete card was not measured; a check of `-ub 2048` and `-ub 8192` against
`LLAMA_LOCALAI_INT8_DENSE_BAND=0` is planned after landing.

Follow-ups (not in this patch): the same band order for the MMQ of blocks 0 to 7, which shows the same growth (attn_output
1.05 to 3.16 ms per call from `-ub 4096` to 8192), and keeping the gate and up projections of the shared expert on the int8
path at 8192 tokens.

Tests: apply `patches/tests/0342-int8-dense-band-tests.diff` and run `test-int8-dense-band [reps] [tokens...]` with
`LLAMA_LOCALAI_INT8_DENSE_BAND=0` and unset: the hashes must be the same. `LLAMA_LOCALAI_INT8_DENSE_BAND_KB` forces small bands.

## Rules for the temperature chain (`localai_gpu_sample_temp`, `backend_sampling.h`)

The backend sampler of upstream llama.cpp runs the chain of a request on the GPU
(`backend_sampling:on`). Before this switch LocalAI used it only for greedy
requests. A request with a temperature above 0 paid, on every step, a copy of
the logits row to the host and a sampler chain there. With four requests the
host work was 2.9 ms of a 36 ms step on Jetson Thor (one request: 0.7 ms of
20 ms); the device chain costs 0.01 to 0.03 ms. The switch lets the plain chain
use the device. It needs no patch of llama.cpp.

- A request takes the device chain when its sampler chain is temperature, top-k,
  top-p and min-p with a draw from what is left, a fixed temperature above 0
  (no dynamic temperature), and it has no penalty, DRY, XTC, typical-p, Mirostat,
  top-n-sigma, adaptive-p, logit bias, grammar, reasoning budget or token
  probabilities. Anything else keeps the host chain. At most 8 requests may run
  at once (`greedy_max_slots` applies to the greedy chain, `temperature_max_slots`
  to this one); above that the host chain runs, as for a greedy request.
- Auto: on for a GPU that shares memory with the CPU (GB10, Thor) when the
  model does not draft; off for other GPUs and for a model that drafts (the
  greedy default has the same limit, see `backend_sampling_default_allowed`).
  `LLAMA_LOCALAI_GPU_SAMPLE_TEMP=0` (`localai_gpu_sample_temp:false`) turns it
  off; `=1` (`localai_gpu_sample_temp:true`) turns it on for every GPU and for a
  model that drafts. An explicit `backend_sampling:on` or `off` of the model
  wins over the switch.
- It changes the output only in the seeded draw: the host and the device draw
  from the same random sequence, but the device adds the probabilities in
  another order, and with min-p alone it keeps the candidates in vocabulary
  order. The distribution is the same (see the check below). The Quality note of
  the switch says so; the Maximum level does not turn it on, because Auto
  already does where it was measured.
- A chain without top-k and with top-p makes the device sort the whole
  vocabulary on every token. It was still faster than the host (below), so it
  runs on the device too.
- Not measured: a model that is not Qwen4 or NemoChonk, a discrete GPU (it stays
  off, as for stock llama.cpp, unless the switch is set), more than 8 requests
  at once, the fork builds (they use the same code).

Measured on Jetson Thor (Qwen4-35B-A3B NVFP4, 384 new tokens per request, one
request and four requests in parallel, 16 requests per cell, runs interleaved,
fresh server for every run). Speed is decode tokens per second per request.

| Chain | Host chain | Greedy on the device only (before) | With the switch |
|---|---|---|---|
| 1 request, temperature 0 | 47.50 | 48.80 | 48.92 |
| 1 request, T 1.0, top-k 40, top-p 0.95 | 47.35 | 47.42 | 48.75 |
| 1 request, T 1.0, top-p 0.95, no top-k | 37.66 | 37.64 | 41.45 (1 round of 8) |
| 4 requests, temperature 0 | 26.63 | 28.64 | 28.64 |
| 4 requests, T 1.0, top-k 40, top-p 0.95 | 26.49 | 26.46 | 28.38 |
| 4 requests, T 1.0, top-p 0.95, no top-k | 17.29 | 17.24 | 20.22 (1 round of 8) |

- The gap between temperature 1.0 and temperature 0 with the greedy-only
  default was 2.9 percent (one request) and 7.6 percent (four requests) slower;
  with the switch it is 0.4 and 0.7 percent slower, within the noise. Against
  the host chain the T 1.0 chain is 3 percent faster (one request) and 7 percent
  faster (four requests). On GB10 the same: one request 61.22 against 59.65
  (2.6 percent faster), four requests 36.62 against 34.26 (6.9 percent faster).
- Without top-k the chain is still 15 percent (one request) and 29 percent (four
  requests) slower than temperature 0, because of the full-vocabulary sort of
  top-p on the device; it was 23 and 40 percent slower on the host.
- With MTP drafting (forced with the switch set to 1, Thor, 24 requests per
  cell, 3 rounds, no crash or abort): T 1.0 with one request 68.15 against 66.27
  on the host chain (2.8 percent faster), with four requests 34.19 against 31.69
  (7.9 percent faster). The gap between T 1.0 and T 0 with drafting is mostly the
  lower draft acceptance at T 1.0 (the host chain: 10 percent slower), so the
  switch closes part of it. It stays off by default for a model that drafts
  until the greedy default for drafting models is settled.

Quality check (Thor, 1000 seeds, first token of a fixed prompt, host chain
against the device chain): with top-k 40 and top-p 0.95 the same seed gave the
same token in 1000 of 1000 draws and the histograms are identical (20 distinct
tokens). Without top-k, same token in 186 of 200 draws, histograms identical
for the 8 tokens with 5 or more draws. With min-p 0.5 alone, same token in 8 of
200 draws but the histograms agree (chi-square 2.0 on 2 degrees of freedom).
Greedy, top-k 1, temperature 0.1 and top-p 0.01 give the same token as the host
chain in every draw. A request with a penalty, a grammar or a logit bias takes
the host chain (unit test `backend_sampling_test`).

## Rules for 0349 (penalties by the tokens of the window)

Status: carried, no switch. It is a complexity fix of the host penalty sampler, with the same output as before, so there is
nothing to compare against and nothing to turn off.

- `llama_sampler_penalties_apply` looked up every candidate in `token_count`, an `unordered_map` of the window: one hash
  lookup per candidate, 248,320 of them per row on Qwen4. On Jetson Thor the host chain took 4.3 ms per row and step
  before the patch and 0.7 ms after it (6 times less); with 4 rows the chain took 16.9 ms and 2.9 ms per step.
  Decode speed with a presence penalty of 1.5 and a window of 64 tokens, mean tokens per second of one request, 8
  requests per cell, the same model and prompts, the build of master against the build with the patch:

  | Request | Streams | Master | With 0349 | Difference |
  |---|---|---|---|---|
  | greedy, presence 1.5 | 1 | 43.96 | 52.72 | 20% faster |
  | greedy, presence 1.5 | 4 | 21.09 | 30.11 | 43% faster |
  | T 0.7, top-k 20, top-p 0.8, presence 1.5 | 1 | 44.07 | 52.70 | 20% faster |
  | T 0.7, top-k 20, top-p 0.8, presence 1.5 | 4 | 20.98 | 30.21 | 44% faster |

  Qwen4-35B-A3B NVFP4, 512-token prompts, 64 new tokens. The run to run difference of two identical builds was 0.1% at
  1 stream and 1.5% at 4 streams in the same job. The driver of the Thor reports no clock figures; the board drew
  about 25 W during decode. Greedy replies without a penalty are untouched by the patch.

  NVIDIA GB10 (clocks 2190 MHz during the runs, the same cells and model): the host chain took 2.7 ms per row and
  step before the patch and 0.5 ms after it; with 4 rows 10.6 ms and 2.0 ms. Presence 1.5: 51.89 to 58.88 tokens per
  second with one request (13% faster) and 26.25 to 34.59 with four (32% faster); with temperature 0.7 and top-k 20:
  51.86 to 58.76 (13% faster) and 26.37 to 34.57 (31% faster). Two builds with the same code differed by 0.1% (one
  request) and 0.3% (four). The replies of one request were the same text in 8 of 8 requests on both devices.
- The window holds at most `penalty_last_n` distinct tokens. When the candidates are the whole vocabulary in order
  (`size == n_vocab`, and for every token of the window `data[token].id == token`, which holds when the penalties come
  first in the chain and the list was built from the logits row), the patch visits the tokens of the window and indexes
  the candidate. Each token gets the same operations as before (`penalize`, one function for both paths), so the logits
  are bit-identical. Any other list (filtered, sorted, another size) takes the earlier loop.
- Discrete GPUs: the patch changes only host code, runs the same operations on the same values, and does nothing for a
  request without a penalty. It cannot make a discrete card slower or change its output, so it has no Automatic rule
  and no device exception.
- No switch, by the precedent of the other host fixes with the same output (0232, 0332): there is nothing to compare
  against, and turning it off would only bring back the slow loop.
- Every request with a penalty and a repeat window runs this, on every backend, whether the penalty runs on the host or
  not: a model that drafts, a window above 1024 tokens or a chain the backend sampler does not run keep the host chain
  and get the fix.

## Rules for penalties on the backend (`localai_gpu_sample_penalty`, `backend_sampling.h`)

What it does. A greedy or temperature chain with a repeat, frequency or presence penalty and a window of 1 to 1024
tokens used to keep the host chain, so every step copied the logits row of the whole vocabulary to the host and ran
the penalty and the pick there. Several model families send a presence penalty by default, so this is a common request.
With the switch on, the backend sampler of upstream llama.cpp (the `penalties` sampler, which takes the window as inputs
of the step) applies the penalty and picks the token. The host still counts the window tokens, so the state is the
same. The chain stays on the host for DRY, XTC, typical-p, Mirostat, top-n-sigma, adaptive-p, a logit bias, token
probabilities, a grammar, a window of 0 or above 1024 tokens (or -1), more than 8 requests at once and a model that
drafts (the penalty sampler refuses a batch with several output rows per request).

Rules.
- Auto: on when every GPU of the load shares its memory with the CPU (`load_shares_cpu_memory`), the same rule as
  `localai_gpu_sample_temp`; `LLAMA_LOCALAI_GPU_SAMPLE_PENALTY=1` turns it on for every GPU and `=0` turns it off. It
  is off on a card with its own memory, where this switch was not measured.
- A presence or frequency penalty gives the host token (the device adds the same terms). A repeat penalty multiplies
  by the inverse where the host divides, so a near tie can break the other way, rarely. Seeded draws change like the
  temperature chain (the device adds in another order; the distribution is the same).
- Do not widen the window limit or the 8-request limit without a measurement. A larger window costs a larger input
  per step.

Measured (NVIDIA GB10, clocks 2190 MHz during the runs, Qwen4-35B-A3B NVFP4, 512-token prompts, 64 new tokens, mean
tokens per second of one request, 8 requests per cell, both arms with the host loop of 0349, so the difference is what
the switch adds on top of 0349):

| Request | Streams | Host chain | Device chain | Difference |
|---|---|---|---|---|
| greedy, presence 1.5, window 64 | 1 | 58.88 | 60.37 | 2.5% faster |
| greedy, presence 1.5, window 64 | 4 | 34.59 | 37.07 | 7.2% faster |
| T 0.7, top-k 20, top-p 0.8, presence 1.5 | 1 | 58.76 | 61.66 | 4.9% faster |
| T 0.7, top-k 20, top-p 0.8, presence 1.5 | 4 | 34.57 | 37.59 | 8.7% faster |

Plain greedy without a penalty is 61.94 tokens per second at 1 stream and 37.34 at 4 streams on the same server, so the
device chain is within 3% of a request with no penalty. The host work per step, from `LLAMA_LOCALAI_HOSTPROF`: the host
chain took 0.5 ms per row at 1 stream and 2.0 ms per step with 4 rows; the device chain takes 0.007 ms and 0.02 ms.
With the host loop of master (before 0349) the same switch was 16% and 41% faster at 1 and 4 streams (51.89 to 60.37 and
26.25 to 37.07). At 1 stream the replies of the 8 requests were the same text with the switch on and off (8 of 8, for
greedy and for temperature 0.7 with a seed).

Measured (Jetson Thor, the same cells and builds):

| Request | Streams | Host chain | Device chain | Difference |
|---|---|---|---|---|
| greedy, presence 1.5, window 64 | 1 | 52.72 | 54.41 | 3.2% faster |
| greedy, presence 1.5, window 64 | 4 | 30.11 | 32.96 | 9.5% faster |
| T 0.7, top-k 20, top-p 0.8, presence 1.5 | 1 | 52.70 | 54.37 | 3.2% faster |
| T 0.7, top-k 20, top-p 0.8, presence 1.5 | 4 | 30.21 | 32.69 | 8.2% faster |

Plain greedy with no penalty on that build: 54.80 and 33.20. The host work per step with the device chain is 0.1 ms
at 1 stream and 0.12 ms with 4 rows, against 0.8 ms and 2.9 ms on the host chain. A repeat penalty 1.1 with a frequency
penalty 0.2 (window 64) gave the same: 52.74 to 54.59 (3.5% faster) at 1 stream and 30.27 to 33.27 (9.9% faster) at 4. Two
builds with the same code differed by 0.3% and 1.9% in these cells.

Equality. Replies of 4 streams are not a valid check: two runs of one build gave the same text in 1 of 8 replies at 4
streams on the Jetson Thor (MTP drafting, same code), because the order of the sums follows the batch composition. The 1
stream cells are the check. With the switch on and off the 8 replies of each cell were the same text, for presence
1.5 and for temperature 0.7 with a seed on both devices, and for repeat 1.1 with frequency 0.2 on the Thor.

## Rules for 0328 to 0339 (the 1-bit and ternary Bonsai models)

Status: carried. They replace what the PrismML llama.cpp fork was needed for: loading every weight type of the Bonsai
files and running it at the speed of the fork. The fork's speculative decoding, KV cache and prefill options are not
carried. One editor switch, `localai_q1_mmvq` (0333), in the row "Faster replies"; it does not take part in Maximum.

The types. Three types hold ternary weights and one holds 1-bit weights:

| Type | Block | Where it comes from |
|---|---|---|
| Q2_0 | 64 weights, 18 bytes: a scale and 2-bit codes | upstream |
| PQ2_0 (id 142) | 128 weights, 34 bytes: a scale and 2-bit codes | the PrismML fork; not in upstream |
| PTQ1_0 (id 143) | 128 weights, 28 bytes: base-3 digits, five per byte, and a scale | upstream; CUDA kernels with 0328, Metal kernels with 0335 |
| Q1_0 | 128 weights, 18 bytes: a scale and one bit per weight | upstream |

0331, the load plan. A tensor is converted only when its scales and codes fit the other type, so no value changes. The
plan looks at the devices of the load and at `n_gpu_layers`, not at every GPU of the machine: with
`n_gpu_layers` 0 the weights stay in PQ2_0, which 0332 repacks for the CPU. A converted file is read without mmap. The first
ternary files (Ternary Bonsai 8B and 27B) store PQ2_0 blocks under the id of Q2_0. `gguf_init` recognizes them by their
tensor offsets, which fit only the size of PQ2_0. The fork itself rejects these files. Upstream may give id 142 to
another type: check it at every bump.

0333 and 0334, the CUDA kernel. With one column the kernel issues the loads of 4 weight blocks and of the activations first
and computes after that (0334). It does not prefetch weight rows before the PDL wait, as 0014 does for the generic
kernel, because that made these models slower. On Jetson Thor, decode of 128 tokens in tok/s:

| Model | PrismML fork | With the prefetch of 0014 | Without it | Without it, loads up front (0334) |
|---|---|---|---|---|
| Bonsai 2 9B, PTQ1_0 | 99.6 to 101.7 | 94.9 | 98.8 | 101.3 |
| Bonsai 2 27B, PTQ1_0 | 36.3 to 36.4 | 32.1 | 34.1 | 34.7 to 34.9 |
| Bonsai 8B, Q1_0 | 108.5 to 109.6 | 97.2 | 102.5 | 103.2 |

These figures are from development builds, before the last fix of 0333: a fused norm also wrote a q8_1 copy of its output,
and a matmul that found the copy ran on the generic kernel. The figures of the final series are in the next table.

The final series on Jetson Thor (GPU at 1386 MHz), prompt of 512 and decode of 128 tokens in tok/s:

| Model | Fork | This series |
|---|---|---|
| Bonsai 2 2B, PQ2_0 | 5182.6, 206.0 | 7160.9, 290.3 |
| Bonsai 2 2B, PTQ1_0 | 5243.3, 223.1 | 7219.5, 291.0 |
| Bonsai 2 2B, Q2_0 | 5098.1, 202.1 | 7141.1, 287.5 |
| Bonsai 2 9B, PQ2_0 | 1276.1, 69.0 | 1809.4, 103.4 |
| Bonsai 2 9B, PTQ1_0 | 1278.3, 101.2 | 1805.7, 103.2 |
| Bonsai 2 9B, Q2_0 | 1268.4, 78.9 | 1809.4, 103.2 |
| Bonsai 2 27B, PTQ1_0 | 395.0, 36.4 | 523.3, 35.7 |
| Swift Bonsai 2, PQ2_0 (27B) | 391.3, 21.3 | 523.7, 35.6 |
| Bonsai 2 27B abliterated, PQ2_0 | 392.2, 21.3 | 451.3, 20.3 |
| Bonsai 2 27B CRACK, PQ2_0 | 392.0, 21.2 | 523.2, 35.7 |
| Ternary Bonsai 2.5 27B, Q2_0 | 394.5, 25.2 | 524.8, 35.4 |
| Bonsai 8B, Q1_0 | 1517.3, 109.6 | 1552.0, 150.7 |
| Bonsai 27B, Q1_0 | 417.3, 35.2 | 455.4, 47.9 |
| Ternary Bonsai 8B, PQ2_0 | 1476.6, 68.4 | 1815.4, 114.7 |
| Ternary Bonsai 8B, Q2_0 | 1470.2, 80.0 | 1804.4, 112.7 |
| Ternary Bonsai 8B, the first file | does not load | 1809.8, 114.1 |
| Ternary Bonsai 27B, PQ2_0 | 405.8, 21.5 | 515.4, 36.0 |
| Ternary Bonsai 27B, Q2_0 | 407.1, 25.7 | 515.2, 35.9 |
| Ternary Bonsai 27B, the first file | does not load | 515.4, 36.1 |

The two lowest ratios are decode of the 27B: 0.979 for PTQ1_0 and 0.957 for the abliterated
PQ2_0 file. That file runs as Q2_0 on NVIDIA GPUs because its edit wrote the fourth 2-bit code in 400 of its 402 tensors, about one weight
in a thousand, and PTQ1_0 has no digit for it.

Output. Against the logits of the PrismML fork on the same text, Jetson Thor: mean KL 0.00015 on Bonsai 2 2B, 0.0003 on
Bonsai 2 9B, 0.0001 on every 27B file, 0.0002 on Bonsai 8B 1-bit and Ternary Bonsai 8B; the same top token at 99.2% or more.

CPU (0329, 0330 and 0332). `llama-bench` without a GPU, prompt of 128 tokens and decode of 32 tokens in tok/s, fork to this series:

| Model | AVX-512 VNNI, 16 threads (Ryzen AI MAX+ 395) | AVX2, 8 threads (Ryzen 7 7735U) |
|---|---|---|
| Bonsai 2 2B, PQ2_0 | 779.9 to 1527.5, 114.7 to 131.2 | 104.8 to 176.9, 27.6 to 29.7 |
| Bonsai 2 2B, PTQ1_0 | 284.8 to 1495.1, 108.3 to 130.1 | 41.3 to 148.5, 20.6 to 29.5 |
| Bonsai 2 2B, Q2_0 | 296.3 to 1515.8, 100.8 to 129.8 | 58.1 to 168.7, 25.4 to 31.5 |
| Bonsai 8B, Q1_0 | 163.1 to 468.5, 72.0 to 69.4 | 23.3 to 29.2, 14.0 to 14.7 |

Arm (Jetson Thor CPU, 8 threads), prompt of 128 and decode of 64 tokens: 196.4 to 208.0 and 74.4 to 76.8 for Bonsai 2 2B PQ2_0,
62.5 to 205.0 and 21.2 to 76.5 for PTQ1_0, 45.7 to 204.4 and 29.5 to 76.7 for Q2_0; decode of 32 tokens for Bonsai 8B Q1_0:
47.1 to 47.7 and 15.5 to 15.8.

AMD (Radeon 8060S, gfx1151, ROCm; the generic kernels, no patch of ours), prompt of 512 and decode of 64 tokens: 4378.9 to
4587.7 and 224.5 to 217.8 for Bonsai 2 2B PQ2_0, 3113.6 to 3195.7 and 238.1 to 241.9 for PTQ1_0, 4431.9 to 4712.1 and 217.9 to
218.0 for Q2_0, 1372.7 to 1375.1 and 127.9 to 125.6 for Bonsai 8B Q1_0.

Vulkan (Radeon 8060S, RADV of Mesa 25.2.8; the generic kernels, no patch of ours; 0331 keeps every ternary file as Q2_0). The GPU
clock was not fixed. All files load and generate. Prompt of 512 and decode of 64 tokens in tok/s:

| Model | Fork | This series |
|---|---|---|
| Bonsai 2 2B, PQ2_0 | 4274.2, 221.6 | 4637.9, 242.0 |
| Bonsai 2 2B, PTQ1_0 | 3538.7, 241.0 | 4739.8, 242.8 |
| Bonsai 2 2B, Q2_0 | 4289.0, 214.3 | 4727.4, 240.9 |
| Bonsai 2 9B, PQ2_0 | 971.3, 69.6 | 1015.3, 72.7 |
| Bonsai 2 9B, PTQ1_0 | 777.8, 78.0 | 996.7, 72.8 |
| Bonsai 2 9B, Q2_0 | 970.3, 67.0 | 1012.8, 72.3 |
| Bonsai 2 27B, PTQ1_0 | 232.3, 26.7 | 300.3, 25.2 |
| Swift Bonsai 2, PQ2_0 (27B) | 298.9, 24.1 | 303.9, 25.2 |
| Bonsai 2 27B abliterated, PQ2_0 | 298.9, 24.0 | 302.3, 25.3 |
| Bonsai 2 27B CRACK, PQ2_0 | 297.6, 24.0 | 299.6, 25.2 |
| Ternary Bonsai 2.5 27B, Q2_0 | 297.7, 23.2 | 296.9, 25.1 |
| Bonsai 8B, Q1_0 | 1112.2, 112.9 | 1143.0, 121.2 |
| Bonsai 27B, Q1_0 | 305.9, 31.9 | 308.1, 34.1 |
| Ternary Bonsai 8B, PQ2_0 | 1090.1, 89.5 | 1093.4, 91.0 |
| Ternary Bonsai 8B, Q2_0 | 1099.5, 85.5 | 1103.2, 90.6 |
| Ternary Bonsai 8B, the first file | does not load | 1088.9, 90.9 |
| Ternary Bonsai 27B, PQ2_0 | 312.6, 25.4 | 316.2, 25.9 |
| Ternary Bonsai 27B, Q2_0 | 312.9, 24.6 | 310.4, 25.9 |
| Ternary Bonsai 27B, the first file | does not load | 326.5, 26.0 |

Decode of the two larger PTQ1_0 files is 0.93 (9B) and 0.94 (27B) of the fork, which has Vulkan kernels for PTQ1_0. The mean KL
against the fork's Vulkan build is 0.0006 to 0.0012, with the same top token at 98.0% or more.

0336 to 0339, the prompt path. The fork has a group of prompt kernels that it turns on for the NVIDIA GB10 and
for most discrete GPUs. Without them the series reached only 81% of its prompt speed on Bonsai 2 27B and 87% on Bonsai 8B 1-bit there.
These patches keep every bit of the output: the mean KL between the switches on and off is 0 on Bonsai 2 9B, for a
prompt batch and one token at a time, and on Bonsai 8B Q1_0 and Ternary Bonsai 8B for a prompt batch.

- 0336 is a matmul kernel for a tile of 128 columns of PTQ1_0. It applies to every PTQ1_0 matmul of a large prompt batch,
  because these do not take part in the fused gate and up kernel.
- 0337 is a family of the framework of 0134, `hadamard_q8`. A tensor that only the matmuls read is never written as F32. In
  decode it writes the planar columns of the kernel of 0328, so a decode step also saves these launches. Without
  space for the image the separate kernels run.
- 0338 exists only in code compiled for sm_121. The object code of the Q1_0, Q2_0 and Q4_K matmuls for sm_80 and sm_120 is the
  same with and without 0336 to 0338.
- 0339 is a family of the framework of 0134, `glu_q8`, for the models without a rotation. It covers the SwiGLU and the matmul that
  reads it, only for the weight types whose gate and up matmuls are not fused with the GLU.

What each part gives, tokens per second for a prompt of 512 and 2048 tokens and for decode of 128:

| Bonsai 2, PTQ1_0 | GB10, 27B | Jetson Thor, 9B |
|---|---|---|
| Fork, its defaults | 1225.0, 1233.4, 37.0 | 1274.9, 1278.8, 100.9 |
| Fork, prompt kernels forced on | the default | 1557.1, 1564.2, 100.5 |
| `LLAMA_LOCALAI_PREFILL_FUSION=0` | 1128.1, 1146.3, 34.8 | 1637.1, 1656.3, 101.5 |
| `LLAMA_LOCALAI_PTQ1_J128=0` | 1169.6, 1176.5, 35.5 | 1527.3, 1527.7, 103.3 |
| Both on | 1383.4, 1386.6, 35.5 | 1808.5, 1811.0, 103.8 |

Both GPUs ran below their highest clock: the GB10 at 2190 MHz (a power cap), Jetson Thor at 1386 MHz.

The final series on the GB10 (GPU at 2190 MHz, below its highest clock), prompt of 512, prompt of 2048 and decode of 128 tokens in
tok/s. "Aborts" is an assertion of the fork's CUDA memory pool, with the fork's default switches:

| Model | Fork | This series |
|---|---|---|
| Bonsai 2 2B, PQ2_0 | aborts | 14096.4, 14756.4, 358.7 |
| Bonsai 2 2B, PTQ1_0 | 13251.0, 13744.6, 372.8 | 14557.7, 15228.4, 365.2 |
| Bonsai 2 2B, Q2_0 | 10821.6, 11349.4, 289.4 | 14416.1, 14970.9, 362.7 |
| Bonsai 2 9B, PQ2_0 | aborts | 4376.7, 4483.6, 105.9 |
| Bonsai 2 9B, PTQ1_0 | 3493.7, 3574.1, 109.2 | 4369.8, 4498.3, 106.5 |
| Bonsai 2 9B, Q2_0 | 2905.1, 2982.8, 88.6 | 4382.7, 4499.9, 106.4 |
| Bonsai 2 27B, PTQ1_0 | 1226.8, 1231.5, 37.1 | 1383.5, 1391.6, 35.4 |
| Swift Bonsai 2, PQ2_0 (27B) | aborts | 1385.9, 1387.0, 35.5 |
| Bonsai 2 27B abliterated, PQ2_0 | aborts | 1221.1, 1220.7, 30.5 |
| Bonsai 2 27B CRACK, PQ2_0 | aborts | 1389.4, 1381.0, 35.5 |
| Ternary Bonsai 2.5 27B, Q2_0 | 981.1, 981.8, 29.4 | 1387.1, 1396.7, 35.1 |
| Bonsai 8B, Q1_0 | 4291.1, 4380.2, 166.7 | 4211.1, 4339.4, 172.1 |
| Bonsai 27B, Q1_0 | 1173.2, 1178.6, 51.9 | 1266.9, 1316.9, 50.6 |
| Ternary Bonsai 8B, PQ2_0 | aborts | 4485.3, 4562.9, 120.2 |
| Ternary Bonsai 8B, Q2_0 | 4014.8, 4028.7, 99.0 | 4428.9, 4560.5, 119.9 |
| Ternary Bonsai 8B, the first file | does not load | 4502.6, 4574.3, 120.0 |
| Ternary Bonsai 27B, PQ2_0 | aborts | 1360.1, 1402.5, 35.8 |
| Ternary Bonsai 27B, Q2_0 | 1088.7, 1101.6, 30.3 | 1354.8, 1401.3, 35.8 |
| Ternary Bonsai 27B, the first file | does not load | 1359.0, 1394.5, 35.9 |

The lowest ratios are decode of Bonsai 2 27B PTQ1_0 (0.954) and the short prompt of Bonsai 8B Q1_0 (0.981). Without 0339 that
prompt ran at 0.92 of the fork: 0339 adds 4.8% to it, and 2.6% on Jetson Thor.

Metal (0335). One Apple M4, prompt of 512 and decode of 64 tokens in tok/s:

| Model | Fork | Before 0335 | With 0335 |
|---|---|---|---|
| Bonsai 2 2B, PQ2_0 | 1025.7, 126.8 | 1006.3, 119.1 | 1006.2, 124.9 |
| Bonsai 2 2B, PTQ1_0 | 893.4, 140.3 | 1005.5, 119.3 | 879.0, 141.4 |
| Bonsai 2 2B, Q2_0 | 1025.0, 116.4 | 1006.0, 117.0 | 1006.0, 124.6 |
| Bonsai 2 9B, PQ2_0 | 220.2, 36.8 | | 217.6, 36.2 |
| Bonsai 2 9B, PTQ1_0 | 189.9, 42.6 | | 187.8, 43.3 |
| Bonsai 2 9B, Q2_0 | 220.3, 34.4 | | 217.5, 36.3 |
| Ternary Bonsai 8B, PQ2_0 | 233.8, 42.7 | | 234.0, 42.1 |
| Ternary Bonsai 8B, Q2_0 | 233.8, 39.8 | | 233.9, 42.1 |
| Bonsai 8B, Q1_0 (no patch of ours) | 248.8, 66.8 | | 248.9, 69.8 |

A PTQ1_0 file keeps its type because decode gains 18% for 13% of the prompt speed; the prompt then equals the fork's. The
mean KL against the fork is zero on Metal, with the same top token everywhere. The 27B files were not run on Metal.

Not measured: Vulkan and discrete NVIDIA GPUs. On those Q2_0 and Q1_0 run on the kernels of the backend. SYCL compiles with
oneAPI 2025.3. No Intel GPU was at hand; on the OpenCL CPU device the small Q2_0 and Q1_0 matmuls pass, and larger ones stop
in the CPU runtime, also for Q4_0, so no model ran there.

Tests: apply `patches/tests/0328-ptq1_0-tests.diff` and `patches/tests/0331-ternary-tests.diff`,
`0336-ptq1_0-prefill-tests.diff` and `0337-prefill-families-tests.diff` (after the test diffs of 0134 and 0139). `-o PF_HADAMARD_Q8`,
`-o PF_HADAMARD_Q8_EXACT`, `-o PF_GLU_Q8` and `-o PF_GLU_Q8_EXACT` with `LLAMA_LOCALAI_PREFILL_FUSION=0` and `=1`. `test-backend-ops -o MUL_MAT`,
`-o MUL_MAT_ID` and `-o GET_ROWS` with `LLAMA_LOCALAI_Q1_MMVQ` unset, `=0` and `=1`. On Jetson Thor `-o MUL_MAT` stops at a BF16
case with "misaligned address", with and without these patches, after every case of the types above has passed. `test-ptq1_0-element-map` checks the
order of the digits, and `test-localai-ternary` the conversions and the repacked rows against the scalar code.

## Rules for 0343 (NemoChonk indexed Flash Attention)

The indexer masks every position outside a query's top-k list. The original
causal mask can remove more positions. This makes 2048 an upper bound on
finite entries per query for the tested indexer. Keep the hint at zero for
training, gathered KV rows, other indexer widths, missing indices, other
architectures and disabled Flash Attention. Drop the patch when the pin
passes the bound itself. Recheck both fused and unfused mask construction
if either changes.

After `prepare.sh`, run from this directory:

```sh
c++ -std=c++17 -Illama.cpp/src -Illama.cpp/include -Illama.cpp/ggml/include \
    patches/tests/0343-nemochonk-sparse-fa.cpp -o ./nemochonk-bound
./nemochonk-bound
grep -A2 "const int64_t n_kv_max = llama_nemochonk_kv_bound(" llama.cpp/src/llama-graph.cpp |
    grep -F "build_attn_mha(q, k, v, kq_mask, kv_rows, kq_b, nullptr, sinks, v_mla, n_kv_max,"
```

On CUDA, run `test-backend-ops test -b CUDA0 -o FLASH_ATTN_EXT -p 'n_kv_max=2048'`
from the pin's test build. Check that sparse cases run and pass the backend's
numerical comparison. Sparse reductions can change floating-point results.

### Reproduce the progressive decode measurement

Use two otherwise identical builds of the pinned llama-server, before and
after 0343. Start a fresh dedicated server for each run. The benchmark owns
slot 0 and a full sweep can take an hour. Use the same NemoChonk Nano
95B-A7B APEX-I-Quality GGUF and Preview MTP sidecar for both builds.

```sh
GGML_CUDA_GRAPH_CHUNK_SIZE=512 LLAMA_LOCALAI_MMVQ_GEOM=0 \
LLAMA_LOCALAI_MMQ_FEW_START=1 LLAMA_LOCALAI_MXFP4_GB10=0 \
"$SERVER" -m "$MODEL" --host 127.0.0.1 --port 18081 -ngl 999 -fa on -lm mmap \
    -c 1048576 -b 512 -ub 512 -np 1 -t 20 --fit off --no-context-shift \
    --cache-ram 0 --timeout 21600 --spec-type draft-mtp --spec-draft-model "$MTP" \
    --spec-draft-ngl 999 --spec-draft-n-max 1 --spec-draft-vocab 32768 \
    --no-spec-auto --verbosity 4
```

Run `python3 bench/nemochonk.py run > before.json` in another terminal.
Repeat with the patched server and `after.json`, then run
`python3 bench/nemochonk.py compare before.json after.json`. The columns
give prompt depth, baseline and patched decode tokens/s and relative change.
Each step includes the previous response. The comparison stops on a change
in prompt hash, cached length or generated IDs. Both runs must propose drafts at every depth.

In one historical GB10 sweep per build, decode at 1,048,064 prompt tokens
went from 14.35 to 24.66 tokens/s with 38 of 88 drafts accepted in both.
At 4096 tokens it went from 41.00 to 39.93. All 11 sets of 128 generated
IDs matched. Draft counts or acceptances differed at five depths.
These are single observations with MTP enabled. Repeat in alternating
order to estimate variability.

## Rules for 0346 (GB10 Lightning Indexer prefill)

On GB10, a 512-token batch with four 128-dimensional heads, FP16 keys
and at least 16384 KV positions scores 16 tokens per block. The gate
uses tensor shape, so it applies to any model with those inputs.
One warp per token keeps the key lanes unchanged. Staging two heads per
pass keeps the query tile the same size as eight tokens with four heads.
Decode batches of one or two tokens keep their existing dispatch, including
the small-tile policy in 0096. Drop 0346 when the pin covers this shape.

After preparing llama.cpp, check the selection rules from this directory.
Apply the optional numerical cases once before building test-backend-ops.

```sh
c++ -std=c++17 -Illama.cpp/ggml/src/ggml-cuda -fsyntax-only patches/tests/0346-cuda-gb10-indexer-prefill.cpp
patch -d llama.cpp -p1 < patches/tests/0346-indexer-prefill.diff
```

On GB10, run the rebuilt test binary and check that all three cases run
and pass, including the partial final key tile at 16401.

```sh
test-backend-ops test -b CUDA0 -o LIGHTNING_INDEXER -p 'nh=4,kv=(16383|16384|16401),nb=512,ns=1,nm=1,type_K=f16'
```

For the end-to-end comparison, use the progressive benchmark in 0343 with
0343 enabled in both builds. Vary only 0346. Before each server starts,
record MemAvailable from /proc/meminfo. Sample it and the server PID's
GPU memory (nvidia-smi) every 500 ms through the sweep. Use timestamps
from the server log to report the largest drop from the initial
MemAvailable and the peak sampled GPU memory for each request separately.
On GB10 these counters overlap, and sampling can miss brief peaks.

Compare per-request prompt times (`pp_s` in the JSON) and decode rates
at 786432 and 1048064 tokens. Check prompt hashes, cache reuse and
generated IDs at every depth with the benchmark's compare command.

## Rules for 0347 (GB10 radix Top-K)

For a 512-row FP32 matrix on GB10 with 16,384 through 1,048,576 columns
and k = 2,048, limit each radix chunk to 128 rows and 22 MiB of scores.
The four radix passes revisit those scores. The budget limits how much
input a chunk reads per pass. The full input tensor stays allocated.
The histogram limit still applies if it permits fewer rows.

This applies to any model with that shape. Each row keeps the same
radix selection and tie handling. Recheck the budget if upstream changes
the number of passes or the score type. Drop the patch when upstream
provides equivalent chunking.

After preparing llama.cpp, run the host checks from this directory.
Apply the optional test diff once before rebuilding test-backend-ops.

```sh
c++ -std=c++17 -Illama.cpp/ggml/src/ggml-cuda -fsyntax-only patches/tests/0347-cuda-gb10-top-k.cpp
patch -d llama.cpp -p1 < patches/tests/0347-top-k.diff
```

On GB10, check that all three cases run and pass.

```sh
test-backend-ops test -b CUDA0 -o TOP_K -p 'ne=\[(16383|16384|65537),512,1,1\],k=2048,'
```

The first two widths straddle the lower bound. At 65,537 columns the
budget permits 87 rows, leaving a final group of 77 rows. That case
includes ties at the selection threshold.

For the progressive benchmark in 0343, vary only 0347. Before sending
the first request to each server, start a separate sampler and keep it
running through the last response.

```sh
nvidia-smi --query-compute-apps=pid,used_gpu_memory --format=csv,noheader,nounits -lms 500
```

Record the maximum MiB for each server PID. Sampling can miss transient
peaks. Compare cumulative prefill time, prompt hashes, cache counts and
generated IDs across the two sweeps.

## Rules for 0344 and 0345 (the prompt sweep of DeepSeek V4.1, and its read-ahead)

Why. DeepSeek V4.1 reads its compressed K/V from source layers; the last one is layer 20 of 40. The layers after it
matter only for the attention window before the last token of a `llama_decode` call, and `models/deepseek41.cpp`
skips them for every micro-batch of the call that has no such token. The server gave one micro-batch per call, so
every micro-batch ran 19 more layers for 128 rows, and read their experts from the disk.

What it does. `common_init_result` raises `n_batch` after the memory fit (`localai_prompt_sweep::batch_size`):
16384 tokens, capped by the context, a multiple of `n_ubatch`, never below the batch that was set. `n_outputs_max`
stays at the old batch, so the output buffer does not grow. `params.n_batch` keeps the short size, and the server
uses it when more than one slot has a task (`step_batch`).

### Invariants

- Only `deepseek41` with `moe_cache_size > 0`, no embeddings, and no draft or MTP context (it follows the target one
  micro-batch at a time).
- The checkpoint cuts near the end of a prompt use the short batch, so the last micro-batches have the same sizes
  with and without the long call. With the cut at the long batch it moved by 4 tokens, the micro-batch before it had
  2048 tokens and not 2044, and 3 of 9 greedy answers of the real model changed on CUDA. The cause is not proven.
  Rounding that depends on the micro-batch size fits: a 14-layer test model shows no difference on Metal, and at most
  3e-13 (NMSE) on CUDA. With the cut at the short batch the test model gives the same logits, bit for bit.
- A cut that falls less than 256 tokens after a micro-batch boundary (a user message near the end of a chat) can
  still see other rows than with one micro-batch per call. This is the batch size dependence that upstream documents
  in `llm_graph_input_dsv41::set_input`.
- One call cannot be interrupted: a cancel, a progress line or a new request waits for it.

0345 changes which experts 0084 reads ahead, not what they hold. A layer counts its reads in a moving average (256
for an expert that every micro-batch reads); experts below 32 are not read ahead, so neither are the ones the device
tier holds. `follows` keeps the layer that came next the last time, but only when the jump goes back: after layer 20
of a skipping micro-batch the first layer is next, not layer 21.

### Measured

DGX Spark (GB10, clocks capped, so the absolute numbers are below a stock machine), DeepSeek V4.1 Flash 1214 in
IQ2_XXS, 64 GiB MoE cache, context 131072, one request at a time, prompt cache cold. Tokens per second, off -> on
for both patches together. The 123,433-token prompt ran 1 time per load, the 4,967-token prompt 1 to 3 times.

| `n_ubatch` | loads off / on | 123,433 tokens | 4,967 tokens | generation | read from disk, 123k prompt |
|---|---|---|---|---|---|
| 2048 (default) | 2 / 2 | 253 -> 350 | 192 -> 215 | 13.5 -> 13.6 | 1571 -> 1100 GiB |
| 4096 (`localai_prompt_chunk`) | 1 / 2 | 382 -> 461 | 250 -> 253 | 13.2 -> 13.2 | 855 -> 652 GiB |

- Greedy text is the same in all 21 requests of each on/off pair, and the top logits of 48 tokens after a
  19,801-token prompt are equal, bit for bit.
- In an earlier run, 0345 on top of 0344 gave 347 -> 350 at 2048 (one load each, inside the noise). It raises the
  share of experts that the read-ahead had ready.
- `LLAMA_LOCALAI_MOE_PREFETCH_MIB=1536` (384 by default) with micro-batches of 4096 read the long prompt at 502, not
  461, but the first 4,967-token prompt after the load at 184, not 216. One run; not a default. At 2048 it gave
  nothing.
- 32768 tokens per call were about 5% faster, but one call then takes over a minute. 8192-token micro-batches were
  not run: the estimate leaves too little free memory on 128 GB.
- Not measured: a GPU with its own memory, more than one request at a time, other DeepSeek V4.1 weights.

## Rules for 0348 (GGUF files of the ds4 engine)

[ds4](https://github.com/antirez/ds4) writes `general.architecture = deepseek41` like llama.cpp, but another layout:

| | ds4 file | llama.cpp file |
|---|---|---|
| Hyperparameters | names of the Hugging Face config (`deepseek41.num_hidden_layers`) | `deepseek41.block_count` |
| Engram tables | `blk.N.engram_embd.weight`, I8 `[264, rows]`, one per Engram layer | `per_layer_token_embd.weight`, one for all layers |
| Engram gate | `engram_q_norm` and `engram_k_norm` | `engram_gate`, their product |
| Added tokens | type normal | control and user defined |
| Chat template | none | in the file |

A file is a ds4 file when it has `deepseek41.engram.encoding`. The code is in headers next to this file, which `prepare.sh`
copies to `src/` and `common/`:

| File | What it does |
|---|---|
| `ds4_gguf.h` | `adapt()` adds the llama.cpp keys to the metadata in memory, sets the types of the added tokens and adds the chat template when the file has none. It throws when a key is missing or the encoding is not `e4m3_e8m0_32_row264`. |
| `ds4_engram_row.h` | Decodes one row: 256 E4M3 codes, then a power of two for each 32 codes, rounded to BF16 as ds4 does. |
| `ds4_chat_template.h` | The chat template of the model, verbatim. |

Rules:

- Every reader that opens a GGUF without the model loader and reads a `deepseek41` key must call `ds4_gguf::try_adapt()` after the
  GGUF init. The patch does it in `common_get_gguf_info`, the layer count of the memory fit and the expert facts of the MoE
  streaming fit. When a bump adds a reader, add the call.
- Each layer has its own table, so `adapt()` writes head offsets that start at 0 in every layer. Do not index a llama.cpp table
  with them.
- The tables are created with `TENSOR_READ_LAZY` and are never copied to RAM in full: `engram_metadata.h` marks them
  (`layer_tables`) and the resident placement skips them. The gather is a `ggml_custom_4d` op, so it runs on the CPU. `set_input`
  starts the read of all rows of a batch before the gather, as for `per_layer_token_embd`.
- ds4 stops on a code or a scale that is not a number. Here such a value becomes NaN.
- When upstream reads these files itself, drop the patch and the three headers.

Tests: `ds4_engram_row_test.cpp` compares the decode with the one of ds4 for all 65,536 pairs of code and scale
(`run-unit-tests.sh` and ctest). `ds4_gguf_check` (ctest) checks the metadata. With two arguments, a ds4 file and a llama.cpp
file of the same model, it lists the keys that differ. Against a llama.cpp conversion of DeepSeek V4.1 Flash 1214 these are
`ple.head_offsets` (see above), `attention.compress_ratios` (40 entries and not 43: the MTP layers are left out),
`add_bos_token` (the file's own value is kept), `padding_token_id` and `clean_spaces` (not in the file, the defaults apply) and
the text of the chat template. `engram_metadata_check` covers the size of the tables.

## Rules for 0350 (the MTP catch-up ubatch runs only what the cells need)

A model with an MTP head drafts with a second context on the same weights (`LLAMA_CONTEXT_TYPE_MTP`, graph type
`LLM_GRAPH_TYPE_DECODER_MTP`). While the target reads a prompt, and after each check of drafted tokens, that context
decodes the same tokens with no output row (`n_outputs == 0`): the catch-up. Only its K/V cells and, for a model with
an indexer, its indexer cells are read later, by the draft steps. The catch-up ran the whole block: the query, the
attention, the feed-forward network with its experts, the norm and the head.

### Invariants

- The prune runs after `set_outputs`, in `llama_model::build_graph`, and only for the graph type and context type of
  the MTP draft context, with no output row and no embedding read-out (`embeddings`, unmasked `embeddings_nextn`,
  `embeddings_nextn_dev`, `embeddings_layer_inp`). A draft step has output rows and keeps the whole graph.
- A node writes memory when its result is a view of a tensor that has a buffer at build time and does not hold
  weights: the copies and `set_rows` into the K/V, the indexer cells and any recurrent state. A reverse sweep over
  the nodes, which are in topological order, keeps every node such a write depends on. Every other node becomes
  `GGML_OP_NONE` in place, so the nodes keep their order and their use counts, the scheduler and the backends pick
  the same kernels for the kept nodes, and the cells get the same bits. A graph with no memory write is left as is.
  For Qwen4 35B-A3B a catch-up runs 60 of 209 nodes (4 memory writes).
- Graph reuse compares `n_outputs`, so a pruned graph is never reused for a draft step, and the reverse.
- The wait for the target rows of `ctx_state_src` (the event `ev_h_nextn_written`, or a full synchronize) moves from
  the start of `decode` to `process_ubatch`, right before `graph_compute`. The graph of the catch-up is built while
  the target decode still runs; nothing reads the rows before the compute.
- The prune does not look at the architecture: every model whose MTP block builds with `LLM_GRAPH_TYPE_DECODER_MTP`
  (Qwen4, NemoChonk, Nemotron-H MoE, GLM DSA and others) takes it. Measured on Qwen4 only. A separate draft model and
  n-gram drafting are not touched.

### Switch

`LLAMA_LOCALAI_MTP_PROMPT_LITE`, `localai_mtp_prompt_lite`. Off in the library. Automatic when unset:
`grpc-server.cpp` sets it to 1 for a load whose GPUs are all NVIDIA GPUs that share the CPU memory, compute
capability 11.0 or newer, or AMD GPUs that share the CPU memory (`auto_mtp_prompt_lite` in `device_rules.h`). `1` turns it on everywhere, `0` keeps the whole
block and the early wait. `LLAMA_LOCALAI_MTP_PROMPT_LITE_PARTS` (`graph`, `wait`, or both) is a development selector
for A/B tests of one part; it is not a switch of the table.

### Measured

Qwen4 35B-A3B NVFP4 with its MTP head, one request, `parallel:8`, microbatch 2,048, prompt cache off, greedy. Each
number is the median first-token time of 2 prompts per round, after a warm pass over the same prompts.

DGX Spark (GB10, GPU clock capped at 2,184 to 2,190 MHz during the run, so absolute times are above those of a stock
unit) and Jetson Thor, 2 alternated rounds, 4 samples per cell. "m0": MTP with both `localai_ext_gdn_replay` and 0350
off; "gdn replay": `localai_ext_gdn_replay` on; "both": both on; "no drafter": the same load without MTP.

| prompt | device | no drafter | m0 | gdn replay | 0350 only | both |
|---|---|---|---|---|---|---|
| 512 tokens | GB10 | 237.0 ms | 243.5 ms | 243.9 ms | 238.6 ms | 238.7 ms |
| 4K tokens | GB10 | 981.4 ms | 1084.3 ms | 1039.3 ms | 1062.2 ms | 1017.8 ms |
| 16K tokens | GB10 | 3737.9 ms | 4320.5 ms | 4103.4 ms | 4188.4 ms | 3962.1 ms |
| 512 tokens | Thor | 470.5 ms | 484.2 ms | 481.8 ms | 482.4 ms | 480.6 ms |
| 4K tokens | Thor | 2066.1 ms | 2208.8 ms | 2186.2 ms | 2165.2 ms | 2136.0 ms |
| 16K tokens | Thor | 8215.1 ms | 8997.7 ms | 8835.2 ms | 8756.2 ms | 8599.2 ms |

- With both switches on, the MTP head costs 224 ms at 16K on GB10, not 583 ms (358 ms less), and 384 ms on Thor, not
  783 ms (399 ms less). 0350 on top of the gdn replay was faster in every round at 4K and 16K on both devices, and faster or the same at 512.
- An nsys trace of one 16K prompt on GB10: the stream of the MTP context takes 64 ms with 0350, not 216 ms; the target
  stream takes 3,621 ms with the gdn replay, not 3,820 ms (3,554 ms without a drafter). The GPU idle time stays about
  260 ms with or without the deferred wait (144 ms without a drafter), so the wait alone is inside the noise.
- Greedy text, draft lines and the hash of the MTP cells and of the last target row are the same with both switches
  off and on, at 512, 4K and 16K tokens (2 prompts each), on GB10 and on Thor, and in an off-off control run.
  Decode speed is the same within 3%, in both directions.

RTX 5090 (one card, max SM clock 3,105 MHz, 575 W, CUDA 13.2; `localai.gdn` does not run on a discrete card by
default), 4 alternated rounds, 8 samples per cell:

| prompt | MTP, whole block | 0350 on | |
|---|---|---|---|
| 512 tokens | 75.1 ms | 76.6 ms | 1.5 ms slower, 3 of 4 rounds slower |
| 4K tokens | 311.2 ms | 311.3 ms | the same |
| 16K tokens | 1186.1 ms | 1165.1 ms | 21 ms (about 1.8%) faster, every round |

On this card the MTP block of a 16K prompt costs about 160 ms in all (1023 ms without the drafter), and a 512-token
prompt was a little slower, so Automatic keeps the switch off on a discrete card.

Exactness: with the adaptive prefill budget off (`prefill_budget:0`; it sizes the ubatches by measured time, so two
runs of one arm split differently), the RTX 5090 gave the same greedy text (128 tokens), the same draft acceptance
lines and the same hash of the MTP K/V cells and of the last target row after each prompt, at 512, 4K and 16K tokens
(2 prompts each), with the switch off and on, and in an off-off control run.

## Rules for 0352 (the int8 dense rows count the memory that the kernel gives back)

The int8 dense path (0122, 0146, 0147) builds the int8 rows of a weight at its first use, and only when the device
has the bytes of the rows plus 1 GiB free. If the check fails, the weight runs on MMQ and the check runs again at the
next call. Before 0352 the check read `cudaMemGetInfo` alone and wrote no message.

- On a GPU that shares the memory of the CPU, the free value of the driver can leave the file cache out. The memory
  report of the backend already reads `MemAvailable` of `/proc/meminfo` for such a device; the check now does the
  same and takes the larger of the two values. A device with its own memory keeps the value of the driver, so nothing
  changes there. The rule and the parser of `/proc/meminfo` are pure functions in `device_rules.h`
  (`free_memory_for_allocation`, `meminfo_available_bytes`) with cases in `device_rules_test.cpp`. As upstream does,
  a host with huge pages reserved keeps the value of the driver.
- The first failed check writes one warning that names the weight and the two sizes. Later failures are silent.
- `LLAMA_LOCALAI_INT8_DENSE_FREE=driver` restores the old reading. It is for tests and has no model option: 0352
  corrects an existing switch and adds no behaviour to choose.
- The output changes only on a run where the old check failed: there the weights that stayed on MMQ now take the
  int8 path that `int8_dense` selects. Which blocks took the int8 path depended on the state of the file cache
  before 0352, so two runs of one build could give different bits.

How it was found, GB10 (12.1, SM clocks capped near 2,190 MHz), Qwen4 35B-A3B NVFP4, a 16,384-token prompt, in a
process that started after about 70 GB of files were written and read on the same machine. An nsys trace with a
range per graph node showed the int8 kernel in blocks 8 to 22 and MMQ in blocks 23 to 39, with about 0.5 GiB of the
3 GiB budget in use. Time per call in that trace, 4,096 tokens:

| weight | int8 | MMQ |
|---|---|---|
| `attn_qkv` (GDN) | 1.15 ms | 2.22 ms |
| `attn_gate` (GDN) | 0.58 ms | 1.15 ms |
| `ssm_out` (GDN) | 0.58 ms | 1.06 ms |
| `attn_q` | 1.08 ms | 2.18 ms |
| `attn_output` | 0.56 ms | 1.06 ms |

The calls that stayed on MMQ cost about 158 ms of that 2,995 ms prompt (5.3%). This is a number of the trace and of
that memory state, not an A/B result: a run with a small file cache loses nothing.

Check on Jetson Thor (11.0), same model, Maximum level, one round, mean of 2 prompts after a warm-up. The file cache
was filled until `MemFree` was under 600 MiB before the first prompt:

| prompt | small file cache | full file cache, 0352 | full file cache, old reading |
|---|---|---|---|
| 512 tokens | 481.0 ms | 494.5 ms | 491.1 ms |
| 4K tokens | 1850.0 ms | 1848.9 ms | 1844.3 ms |
| 16K tokens | 7286.2 ms | 7312.4 ms | 7317.0 ms |

On Thor the driver counts the file cache as free: the old reading built every row and the three arms are the same
within 0.5%. So 0352 changes nothing there. The A/B on a GB10 with a full file cache (old reading against 0352) is
not measured yet.

## Rules for 0353 (the in-place convolution of 0322 with a drafter loaded)

Status: carried, editor switch `localai_qkv_conv_replay` in the row "Faster prompts"; it does not take part in Maximum.
Unset: on wherever 0322 runs (`localai_qkv_conv::enabled(id)`), so Automatic follows the rule of 0322: NVIDIA GPUs that
share memory with the CPU, compute capability 8.0 or newer. A discrete card keeps the upstream path unless
`LLAMA_LOCALAI_QKV_CONV=1` turns 0322 on there. `LLAMA_LOCALAI_QKV_CONV_REPLAY=0` turns only this graph off;
`LLAMA_LOCALAI_QKV_CONV=0` turns both off. The output is bit-identical.

Why. A context that can take back drafted tokens (a drafter is loaded: MTP, a draft model or n-gram drafting) keeps
rollback snapshots, and the model builder then makes the conv state of a recurrent layer with
`build_conv_state_replay`: the state is a history, `GET_ROWS` takes the window columns from it, and the store writes
the last columns back. The run of nodes is

    [CONCAT], CONCAT, RESHAPE, GET_ROWS, CONCAT, VIEW, RESHAPE, VIEW, CPY, TRANSPOSE, CONT, SSM_CONV, SILU

and not the run that 0322 matches, so a NemoChonk Nano prompt with a draft model kept the `CONCAT` copies of the q, k
and v projections (`concat_cont`) and the upstream kernel of the history (`ssm_conv_state_f32`). In a trace of one
prompt of 16K tokens on GB10 the convolution, the pads and the copies of the 32 recurrent layers took 1,066 ms with
the draft model and 549 ms without it.

What it does. `graph_optimize` moves the `CONCAT` nodes of the projections and their `RESHAPE` in front of the
`GET_ROWS` (the upstream gather has already put the `GET_ROWS`, the `CONCAT` with the window and the store in front of
the `TRANSPOSE`), and keeps the projections allocated until the SiLU (`localai_qkv_conv::replay_gather()` asks the two
switches alone, so the node order does not depend on the device test). The kernel of 0322 is now a template: with a
history it reads the three window columns through the column indices of `GET_ROWS` and writes the store with the
strides of the history; without one it is the kernel of 0322, unchanged. A thread owns one channel of one tile of
tokens and reads its window before it stores, so the store may be the history itself. The checks are those of
`ggml_cuda_try_fuse_ssm_conv_hist`, and three more: the batch has 64 tokens or more, the store keeps exactly the last
window (a prompt batch keeps no token pending) and the store is the memory of the history. A batch that fails a check,
a decode step and a batch with pending tokens keep the upstream kernels.

Output. The arithmetic is that of `ssm_conv_state_f32`, so the output is bit-identical. The text of a greedy 64-token
reply after a 512-token prompt was the same with the switch off and on in both rounds, and the same as the build
without this patch.

Speed, GB10 (DGX Spark), NemoChonk Nano (Mistral 5 Nano GGUF, MXFP4 experts) with its MTP draft file, the gRPC server
with the default load (8 slots, micro-batch 2,048, every Automatic switch), time to the first token in ms, 4 samples
per cell in 2 rounds with the arms alternated. The clocks were capped (2,184 to 2,190 MHz under load, maximum 3,003
MHz), so the absolute times are below a stock GB10.

| Prompt tokens | switch off | switch on | |
|---:|---|---|---|
| 512 | 453 (450 to 455) | 435 (428 to 438) | 3.9% shorter |
| 4,096 | 2,143 (2,139 to 2,153) | 2,009 (1,997 to 2,013) | 6.2% shorter |
| 16,384 | 8,656 (8,641 to 8,667) | 8,108 (8,097 to 8,118) | 6.3% shorter |

The switch was faster in every round at every length (16K: 6.2% and 6.4%; 4K: 6.2% and 6.6%; 512: 5.3% and 2.9%), and
with the switch off the times are those of the build without this patch (within 0.4%). The same load without a draft
model takes 7,843 ms at 16K tokens (7,865 ms without this patch: no change): the draft model now costs 265 ms of a 16K
prompt, not 813 ms.

Discrete cards: the switch acts only where 0322 runs, and Automatic keeps 0322 off on a discrete card, so an RTX 5090
or an RTX PRO 6000 runs the upstream path as before. Not measured there.

Other NVIDIA devices that share memory with the CPU (the Jetson class) take the rule of 0322 too. The kernel compiles
for them, but the tests and the speed were measured on the GB10 only.

Tests: apply `patches/tests/0322-qkv-conv-tests.diff` and `patches/tests/0353-qkv-conv-replay-tests.diff` and run
`test-backend-ops` (`-o QKV_CONV_REPLAY`, `-o QKV_CONV` and `-o SSM_CONV_STATE`) with
`LLAMA_LOCALAI_QKV_CONV_REPLAY` unset and `=0`. `test_qkv_conv_replay` adds 5 cases on the graph of
`build_conv_state_replay`: two and three projections, the widths of NemoChonk Nano, two and three sequences, a tail
tile, and a batch too short to fuse. `LLAMA_LOCALAI_QKV_CONV_TRACE` prints the runs ("localai qkv conv replay").
Also `patch_switches_test` and `patch_report_test`.

## Rules for 0354 (dropped)

The pin carries #35989 (`3c13a6e30951f860e91391cc898ed1407daa3c73`). The patch and its test overlay were dropped at the bump to `a83f1919f`; the lines they added are identical to the added lines of that commit. The rules that stood here (no switch, discrete GPUs, what the pin gained) moved to upstream with the commit.

## Rules for 0363 (no MMVQ group where our mat-vec launch acts)

- **Why.** After the bump to `a83f1919f` decode on Jetson Thor was 4.6 percent slower (0.9 ms per token) in our tree, while stock llama.cpp was not slower. The Thor runs with the MMVQ group off (a source switch at the first line of `ggml_cuda_mul_mat_vec_q_group_supported`) gave the speed of the old pin again; the other candidate (the skinny kernels of `c75707e2f`) gave nothing, and switching off our extension ops did not help either.
- **Rule.** The group and its reorder pass are off on a device where our mat-vec path acts, by a property of the device and the existing switches, no list of cards: (1) `localai_mmvq_geom_enabled()` is true, the rule of 0026 (Thor by default, every NVIDIA device with `LLAMA_LOCALAI_MMVQ_GEOM=1`); or (2) the device is NVIDIA Hopper or newer (compute capability 9.0 and above, built with programmatic dependent launch) and `LLAMA_LOCALAI_PDL_STAGE` is not 0, that is where 0014 stages the weight rows. The group launch has neither the geometry nor the staging.
- **Override.** `LLAMA_LOCALAI_MMVQ_GEOM=0` gives the upstream rule back: the group is on wherever upstream has it (every NVIDIA device from Volta except compute capability 12.1). `LLAMA_LOCALAI_PDL_STAGE=0` does the same where 0026 does not act (the staging is off, so the group bypasses nothing). A later A/B on a discrete card can use either to widen the rule. No new switch and no new row in the switch table: the two existing switches carry it.
- **Where it acts.** Thor (rule 1 and 2) and every discrete card of Hopper or newer: RTX 5090, RTX PRO 6000, H100 and the like (rule 2). On those cards the mat-vecs now run as in the old pin (group off). **Not measured on a discrete card**: the group may be a gain there, and that gain is forgone until a 5090 or PRO 6000 A/B shows it. The old pin did not have the group, so this keeps the old behaviour for those matrices. GB10 (compute capability 12.1): upstream has the group off already, nothing changes. Cards older than Hopper (Ampere, Ada) run upstream's group: 0014 and 0026 do not act there.
- **Bits.** Where the rule acts, the launch is the one of the old pin, so the output is the output of the old pin. Elsewhere nothing changes.
- **Drop** when the group launch takes the geometry and the staging of 0026 and 0014, or when upstream drops the group.

## Rules for 0356 (log-probabilities of the top tokens only)

- `get_token_probabilities()` filled a candidate array of the whole vocabulary for every token of a reply with
  log-probabilities, sorted its head, took the exponential of every logit and divided every entry by the sum. The
  reply reads the `n_probs` most likely tokens and the probability of the sampled one. With the 248,000 tokens of
  Qwen4 this took about 3.8 ms per row and step on the host of a Jetson Thor while the GPU waited (a trace of the
  server loop: 3.77 ms per round with one request, 29.7 ms with eight).
- Exact path, always on: the same fill, partial sort, maximum and sum of exponentials in the same order, into an
  array kept between calls, and only the entries the reply reads are divided. Every value is the one upstream
  returns: the text and the log-probabilities of every reply with one request were the same as master, in 4 of 4
  requests in each of two rounds.
- One-pass path, `localai_fast_logprobs` (`LLAMA_LOCALAI_FAST_LOGPROBS=1`): the `n_probs` largest logits by the
  top-k scan of 0021, in the order of upstream's partial sort (ties included), and the sum of the exponentials in one
  pass with a vector exponential on aarch64 (the polynomial of ggml's `ggml_v_expf`) or a scalar loop with a double
  sum elsewhere. A probability differs from upstream's by the rounding of a float sum over the whole row: up to
  about 2e-3 of its value with Qwen4 on Thor (5e-4 on random rows). In the measured Qwen4 replies the one-pass
  values were lower than the exact path's by 0.0008 (median) to 0.0019. Whether they are nearer to the true value was
  not measured on real rows, and this series does not claim it. `localai_fast_logprobs` off restores the exact path.
  Tokens and their order do not change. It takes the exact path on a
  NaN, a row without a finite maximum, a row of backend sampler candidates and `n_probs` above 64. Without backend
  candidates `llama_get_sampled_candidates_ith()` returns the IDs of the whole vocabulary, not `nullptr`, so the test
  for a full row is "no backend sampled logits and one entry per token of the vocabulary".
- Microbenchmark, one row of 248,320 logits, top 5: Jetson AGX Orin (Cortex-A78AE) upstream 1.9 to 2.2 ms, exact
  1.58 ms, one pass 0.47 ms; x86 (Ryzen) upstream 1.3 to 1.4 ms, exact 1.0 ms, one pass 0.81 ms.
- Jetson Thor, Qwen4-35B-A3B NVFP4, 512-token prompts, 256 new tokens, greedy with `logprobs` (mean tokens per second
  of one request; 4 requests at one stream, 8 and 16 at four and eight streams; two rounds of each build):

| streams | master | exact path (switch off) | one pass (switch on) |
|---|---|---|---|
| 1 | 43.29 tok/s | 45.26 tok/s, 4.6% faster | 51.25 tok/s, 18.4% faster |
| 4 | 20.70 tok/s | 22.70 tok/s, 9.7% faster | 28.47 tok/s, 37.5% faster |
| 8 | 12.81 tok/s | 14.09 tok/s, 10.0% faster | 18.99 tok/s, 48.2% faster |

  Master and the exact path ran one round in this job (master gave 43.21 and 43.31 tok/s at one stream in an
  earlier job), the one-pass path two (51.34 and 51.16 at one stream, 28.37 and 28.57 at four, 18.91 and 19.07 at
  eight). Both columns of the series include 0358, which with `ignore_eos` takes the sampler of these rows from
  0.76 to 0.19 ms per round at one stream. Host time of the log-probabilities per round: 3.85 ms on master, 3.36 ms
  exact, 1.07 ms one pass at one stream; 29.08, 26.32 and 8.49 ms at eight. The exact path gave the same text and
  log-probabilities as master in 4 of 4 requests; the one-pass path the same text, tokens and top-token lists, with
  log-probabilities lower by 0.0008 (median) to 0.0019. With
  drafting and log-probabilities the one-pass path gave 71.07, 33.13 and 21.29 tok/s at one, four and eight
  streams (master 56.45, 23.08 and 14.97 in the earlier job).

- Automatic: on for a load whose GPUs share the memory of the CPU (`auto_fast_logprobs`, the load rule of
  `grpc-server.cpp`), where it was measured. A discrete card and a CPU load keep the exact path: the host work is
  the same on any GPU, but the change of the last digits was not measured against a discrete card's users, and the
  x86 scalar path saves less (about 40% of the host time). It does nothing for a reply without log-probabilities.
- Drop this patch when the server computes the log-probabilities without the full candidate array.

## Rules for 0357 (no scheduler reserve for a sampler chain that fits)

- The server sets a new backend sampler chain for every request, and `set_sampler()` asked for a scheduler reserve
  each time. On Jetson Thor with Qwen4 every greedy request sampled on the backend paid one reserve of 14 to 20 ms
  before its first token (the trace of the server counted 4 reserves for 4 requests).
- The reserve sizes the scheduler from `graph_max_nodes()`, which counts the backend nodes of each sampler, so the
  chains fit when each one has no more nodes than a different chain that the last reserve counted.
  `sched_reserve()` records the node counts of the chains it counts (largest first), and `set_sampler()` asks for a
  reserve only when the current chains do not fit them, and not when a sampler is removed. The scheduler still grows
  a compute buffer that turns out too small.
- The check does not look at the sequence. The first version of this patch skipped the reserve only for a sequence
  that the last reserve counted, but the server gives a request the slot used least recently, so with several slots
  the sequence was new on almost every request and the reserve still ran before the first token (Jetson Thor, Qwen4,
  8 slots: 26 to 30 ms per request at 512 and 4,096 prompt tokens, in the hostprof lap of `sched_reserve`).
- A new chain can get the address of a freed one, and graph reuse compares sampler pointers. Upstream resets the
  previous graph; with the graph arenas of this series `set_sampler()` calls `gf_res_invalidate()`, so no graph of
  any arena is reused after a new chain. That is one graph build per arena and request, where the reserve rebuilt
  them all as well.
- Same graph, same buffers big enough, same output: no switch. A host-side change that only removes work, so it
  cannot make a discrete card slower; upstream measured it on an RTX 5090 (one reserve of 27 ms per request, 99 ms
  to 71 ms per short request).

- Jetson Thor, Qwen4-35B-A3B NVFP4, 512-token prompts, two rounds of each build: the greedy arm counted 19
  reserves on master and 7 with this patch (28 requests). Time to first token with one request 497.4 ms on master
  and 488.1 ms with the patch (1.9% less), with four 1287.5 and 1262.5 ms (1.9% less), with eight 2448.9 and
  2430.1 ms (0.8% less). Decode speed did not change: 54.63 and 54.84 tok/s greedy, 54.68 and 54.52 tok/s sampled
  (temperature 0.7, top-k 20, top-p 0.8) at one stream; the replies at one stream were the same as master's.

- Drop this patch when the pin contains ggml-org/llama.cpp#35544.

## Rules for 0358 (fast sampling with a logit bias)

- The argmax and top-k shortcuts of 0021 gave up on any logit bias. A request with `ignore_eos` has one (a ban of
  every end-of-generation token), and so do `ban_scripts`, a `logit_bias_file` and a vocabulary with suppress
  tokens. Such a request filled a candidate array of the whole vocabulary for every row and ran the chain on it:
  about 0.75 ms per row on the host of a Jetson Thor with Qwen4, for every row a drafting model checks (2.9 rows per
  round with one request, 19 with eight). A request without a bias already took the shortcut.
- The logit bias sampler is the head of the chain, and on a fresh candidate array it adds each bias to the logit of
  its token in list order (the request's biases, then the suppress tokens). The shortcuts read a copy of the row
  (kept per thread) with the same additions in the same order: the values the next sampler sees. The argmax takes any
  bias. After the top-k prefix the rest of the chain runs from its head and adds the bias to the selection a second
  time, so the top-k prefix takes only a bias that bans tokens (`-INFINITY` a second time leaves it as it is).
- A check against upstream's steps (fill, bias in list order, partial sort) on 400 rows of 248,320 coarse logits
  (many ties) with bans, finite biases, repeated tokens, tokens out of the row and suppress tokens: the same token in
  374 argmax samples and the same 40 candidates and logits in 200 top-k samples; the other rows took the upstream
  code (a tie at the maximum).

- Jetson Thor, Qwen4-35B-A3B NVFP4 with its MTP head drafting (the default policy), greedy, `ignore_eos`, two rounds
  of each build: one stream 73.62 tok/s on master and 77.66 tok/s with the patch (5.5% faster), four streams 34.73
  and 37.72 tok/s (8.6% faster), eight streams 23.07 and 25.19 tok/s (9.2% faster); every round of the patch was
  faster than every round of master. The target's sampler took 0.74 ms per verify row on master and 0.30 ms with the
  patch (the copy of the row is most of what is left); per round at eight streams 16.02 ms on master and 5.91 ms.
  Sampled drafting (temperature 0.7, seeded, one round): 73.60 to 78.06 tok/s at one stream (6.1% faster), 32.67 to
  35.90 at four (9.9% faster), 22.05 to 24.62 at eight (11.7% faster). Without drafting, nothing changes (backend
  sampling takes those rows). Drafted replies are not the same from run to run on master either (0 of 4 the same
  between two master rounds), so the check of the token is the row check above.

- The switch of 0021 covers it: `LLAMA_LOCALAI_FAST_SAMPLE=0` runs the upstream code for every token. Host-side, the
  same token, less work: no device rule and no discrete-GPU exception.

## Rules for 0360 (prompt buffer reuse)

Keep the reuse check after the duplicate and size checks in
`server_prompt_cache::alloc`. Count checkpoints in the capacity decision.
Only storage survives eviction. The incoming prompt supplies all metadata
and checkpoints. On a pin update verify that `server_slot::prompt_save`
still fills both buffers before any reader can see them and removes the
last entry on either short export. A disk writer can retain references
to evicted storage, so keep disk-backed caches on the existing path.

Run `ctest -R prompt_cache_disk_check --output-on-failure` in the backend
test build. The check observes both allocations through weak references
so it can distinguish reuse from a fresh allocation at the same address.

## Rules for 0361 (the prompt lane, prototype)

Status: prototype, off by default on every device class. The switch is the model option `localai_prompt_lane` (true
writes `LLAMA_LOCALAI_PROMPT_LANE=1`) or the variable itself (only the exact value `1`), read once at model load. The
device rule `auto_prompt_lane` (device_rules.h) is off for a load whose GPUs share the memory of the CPU and for a
load of GPUs with their own memory, and `device_rules_test` pins it off on every class; it is in no speed row and
not in Maximum, only in the list of single switches. Unset or `0`, the server takes the same code paths as without
the patch: the lane is not created, every hook checks for it first, and ggml-cuda creates its streams as upstream
does. The one change that applies without the switch is the int8 part below. `LLAMA_LOCALAI_PROMPT_LANE_MIN`,
`_SHARE` and `_BUF_MIB` stay variables, for tuning.

What it does:

- At load, with the switch on, the server creates a second context on the model of the serving context: one sequence,
  `n_ctx` the slot context, the batch and micro-batch of the serving context, one output. It is not created (a warning
  says why) with one slot, a multimodal model, a draft model or MTP head (they read the prompt batches of the serving
  context), an encoder-decoder, embedding, decision or audio model, LoRA adapters or control vectors, the MoE cache or
  the KV offload, or a memory without sequence removal. A worker thread owns every `llama_decode` on it.
- Admission (`prompt_lane::admit`): when a slot starts a prompt and the lane is idle, one or more other slots generate, the
  part to read is at least `LLAMA_LOCALAI_PROMPT_LANE_MIN` tokens (default 4096), nothing is reused (`n_past` 0 after the
  prefix, checkpoint and slot-attach logic), the prompt is text only, the task is a plain completion (not a child or a
  parent, no shared prefix, no split point for a donor) and no LoRA is involved. Otherwise the normal path. A long prompt
  that the rule keeps on the normal path gets a warning with the reason.
- The worker reads `[0, n_prompt - tail)` into sequence 0, positions from 0, in the steps that the normal path takes for
  that prompt read alone (`prompt_lane::plan_read`, below), and checks a stop flag between chunks. The serving thread
  sets the flag when the request leaves the slot (cancel, release, preemption,
  shutdown). The slot adds nothing to the batch meanwhile and is never a victim of `paged_preempt_pass`; with paged
  serving its cells were already counted at admission, because its prompt is still pending.
- Context checkpoints. When the memory of the model cannot be rolled back partially (`FULL` or `RS` memory, or SWA, with
  `n_ctx_checkpoints` above 0), the normal path cuts the read of a prompt and makes a checkpoint before the step that
  starts at the cut: at user message starts (the last one always, the others when the slot has no checkpoint or they
  are more than `checkpoint_min_step` past the newest one), at the first near-end stop `n - min(n_batch, n_batch
  option, 4 + n_ubatch)` when that step ends within `n_ubatch` of the end (with paged serving or a prefill budget,
  `serving_policy::near_end_checkpoint` decides), and 4 tokens before the end. `prompt_lane::plan_read` follows the
  prompt loop of `update_slots` step by step for a slot that reads alone and returns the start of every step and the
  steps that checkpoint; at admission the serving thread gives it the user message starts of the task, the newest
  checkpoint the slot holds and the options. The worker cuts its chunks at those starts, and before a chunk that the
  plan marks, and at the end of its read, it takes the checkpoint with the call and the flags of `create_checkpoint`
  (`llama_state_seq_get_data_ext`, `LLAMA_STATE_SEQ_FLAGS_PARTIAL_ONLY`) after `llama_synchronize`, with `pos_min` and
  `pos_max` of its sequence. At the hand-over the serving thread registers them in order through `create_checkpoint`
  (an optional argument takes the data of the lane): same fields, `id_task` of the task, the same thinning and
  eviction when the list is longer than `n_ctx_checkpoints`, the same trace line with "in the prompt lane". The data
  is the same bytes as a checkpoint of the serving context, except the source sequence id in the header of the state,
  which a host restore reads and ignores; a checkpoint written from sequence 0 of the lane restores into the sequence
  of the slot (`llama_state_seq_set_data_ext` with the destination sequence id).
- Tail (`prompt_lane::tail_tokens`): 1 token when the model needs no context checkpoints, otherwise
  `min(n_batch, n_batch option, 4)` tokens. The lane takes the checkpoint at `n - 4`, where its read ends; the step of
  the serving context that starts there makes no second one (`lane_took_checkpoint`: the slot holds a checkpoint of
  this task at that position, made in the lane). A user message start inside the tail is checkpointed by the serving
  context as before.
- A prompt keeps the normal path (verdict `PLAN`, with a warning) when the lane cannot end its read where the normal
  path makes its last checkpoint, or when the step batch differs from the batch of the lane (a prompt sweep, 0344).
  The think tail of the multimodal thinker is not followed: such a model has no lane. The plan is that of a prompt
  read alone; a prompt read in shared steps beside decoding slots takes the same cuts, but a step that the batch or
  the prefill budget ends near the end of the prompt can move the near-end checkpoint of the normal path there.
- Hand-over in two parts. The lane worker copies the sequence state into a host buffer after the read
  (`llama_state_seq_get_data_ext`). The buffer is reserved when the lane is created, a quarter more than the lane's
  memory and at most `LLAMA_LOCALAI_PROMPT_LANE_BUF_MIB` (default 1024 MiB, 0: no reserve), kept between reads, and
  grown once by a longer prompt. It is host memory of the first GPU device, discrete or integrated, that has a host
  buffer type (pinned memory); otherwise plain memory, touched at the reserve. The worker reports, then clears the lane
  memory. The serving thread, at the start
  of a step, only restores the state into the slot's sequence (`llama_state_seq_set_data_ext`); the tokens go into the
  slot's prompt as if decoded there. If the restore fails (no room in the serving context) the slot's cells are removed
  and the prompt is read on the normal path.
- Pacing: while the lane reads, a step with only decode tokens starts at least `median / share` after the previous one,
  `median` the step time of the last 32 such steps with the lane idle, `share` from `LLAMA_LOCALAI_PROMPT_LANE_SHARE`
  (default 0.45; 1 or more: no pacing). With nothing to decode the loop waits up to 20 ms for the lane instead of spinning.
- CUDA, with the switch on: every stream that ggml-cuda creates gets the greatest priority, except on a thread that marked
  itself with the proc address `ggml_backend_localai_prompt_lane_thread` of the CUDA registry (the lane worker, and the
  serving thread while it creates, copies out of, clears or frees the lane context). A default stream has the lowest
  priority, so the lane runs at the lowest and the serving context first. Not compiled for HIP and MUSA.
- int8 dense (0122), not behind the switch: the lookup, the build and the publication of a weight's int8 image are one
  critical section, and the entry is published after `cudaStreamSynchronize` of the builder's stream. Before, a second
  context on another stream could take an image whose conversion was only queued, and two misses could both build one.
  For one context the only change is a wait once per weight.

Log lines: `prompt lane: created` (sizes) at load, `reading N of M prompt tokens in the lane (tail K, C chunks, P
checkpoints, ...)`, `read N tokens in T ms (C chunks)`, `handed over N tokens (S MiB) and P checkpoints in T ms, state
copied by the lane in U ms`, a warning on each fallback.

Measured on a GPU that shares memory with the CPU (clocks capped below the stock maximum), Qwen4-35B-A3B NVFP4, the
default load (batch 2048, paged serving, 8 slots), three replies decoding while a 16K-token prompt is read, 3 rounds of
2 runs, the lane with its checkpoints and the 4-token tail: without the lane the prompt took 5,831 ms and the replies
decoded at 4.9 of 41.8 tok/s per stream (12 percent of their speed alone), longest gap 248 ms. With the lane at the
default share 0.45 the prompt took 5,995 ms (3 percent longer, worst run 4.9), the replies 18.3 of 41.2 tok/s (44
percent), longest gap 101 ms; at share 0.5, 6,451 ms (11 percent longer), 20.4 of 41.4 tok/s (49 percent), longest gap
102 ms. The two checkpoints and the state (463.8 MiB) moved in about 22 ms on the serving thread.

On a GPU with its own memory (32 GB), same model and load, 3 rounds of 2 runs: with the switch off the reply to a fixed
greedy request, the memory in use and the times equal the build without this patch. With the switch on the GPU holds
2,304 MiB more (the second context and its compute buffer), a prompt read alone takes the same time (1,015 against
1,024 ms), and beside three replies the prompt took 1,332 ms against 1,684 ms (21 percent shorter), the replies kept
66.7 of 149.4 tok/s (45 percent) against 17.1 of 150.8 (11 percent), longest gap 34 ms against 80 ms.

On a second, slower GPU that shares memory with the CPU, 2 rounds of 2 runs: prompt 12,615 ms against 12,456 ms (1
percent longer), replies 15.2 of 34.4 tok/s (44 percent) against 2.3 (7 percent), 99th percentile gap 82 ms against
520 ms. The longest gap was 107 to 538 ms against 527 ms: single stalls remain there in some runs, and their cause is
not found.

Tests: `prompt_lane_test.cpp` (run-unit-tests.sh and ctest) covers the switch values, the admission rule, the tail, the
pacing and the checkpoint plan against hand-worked cases (no checkpoints, one user message, several closer and farther
than the minimum step, a user start at, after and inside the near-end window, prompts shorter than the offsets, a small
batch, a checkpoint the slot holds, a read that does not end at a step). Checked on CPU with LFM2-350M (a hybrid
model whose memory needs checkpoints), 4 slots, one decoding stream and a 4282-token chat of three user messages,
n_ubatch 2048 and 512: the lane made the same 5 checkpoints as the normal path in a fresh server with the switch
off (positions, `pos_min`, `pos_max`, sizes and the hash of the data identical), and a follow-up with another last
message restored the checkpoint at the last user message start and read 289 tokens in both. Earlier, on CPU with a
135M Q8_0 model, 4 slots and 3 decoding streams: the lane reads, hands over and stops on cancel; an alone prompt, a
reused prefix and a second long prompt take the normal path. The CPU kernels are
not batch invariant, so a greedy reply can change with how the tokens were batched, with or without the lane. With
the batches aligned (a prompt of 8 whole chunks plus 1, its reply decoded alone) the reply is identical to the reply
with the switch off; the state that the hand-over copies is byte-identical to the state of the normal read. The CUDA
lines are not compiled yet.


## Rules for 0365 (pinned state arena)

Status: on by Automatic where the device rule `auto_state_arena` (device_rules.h) holds: every CUDA device is an NVIDIA
GPU that shares the memory of the CPU, compute capability 11.0 or newer. The switch is the model option
`localai_state_arena` or `LLAMA_LOCALAI_STATE_ARENA` (unset or `auto`: the rule; `0`, `off`, `false`: off; any other
value: on for every NVIDIA GPU), read once at load. `LLAMA_LOCALAI_STATE_ARENA_MIB` sets the size, for tests.

What it does:

- The batched state read of upstream (`ggml_cuda_copy_tensor_n`, batch-copy.cu) registers the host span of every copy
  with `cudaHostRegister` and unregisters it after the copy. On a GPU that shares the memory of the CPU this
  registration is most of the cost of a state save: about 0.09 ms per MB on Jetson Thor (44 ms for the 486 MB save of a
  16K Qwen4-35B-A3B prompt, 6 to 7 ms for each 66 MB checkpoint), with the slot loop waiting.
- With the switch on, the server reserves one host region after the RAM prompt cache is sized
  (`grpc-server.cpp: reserve_state_arena`), and ggml-cuda registers it once with the flags of the batched copy
  (`localai-state-arena.cu`). The allocator of `common_state_data` (`common_state_allocator`, common.h) takes a block of
  the region for a buffer of 1 MiB or more: context checkpoints, prompt-cache saves (also the idle save of 0138) and
  the buffers a restore reads. For a span inside the region the batched copy takes the device pointer and registers
  nothing. A freed buffer returns its block; the next save reuses it.
- The same bytes are copied with the same kernel or DMA split, so a state that is saved and restored is
  bit-identical. A buffer under 1 MiB, or one that does not fit, takes the heap and the registration per copy, as
  upstream.
- libcommon does not link ggml-cuda: grpc-server gets the arena functions from the CUDA registry with
  `ggml_backend_reg_get_proc_address` and hands them to common with `common_state_arena_attach`.

Size (`prompt_cache_policy::state_arena_bytes`): the RAM prompt cache limit plus a quarter of it (at least 512 MiB)
for checkpoints and the save in flight; at most an eighth of the host memory and half of the memory available after
the load; no arena under 256 MiB or when the memory is unknown. The prompt cache would take that memory as it fills;
the arena pins it at load. On Thor (125 GB, cache 7340 MiB) it is 9176 MiB, reserved in about 0.5 s. A failed `mmap`
or `cudaHostRegister` logs a warning and the process runs as upstream.

Lifetime: the region lives for the process. LocalAI stops the process to unload a model; `ctx_server` is a local of
`main()`, so every state buffer is freed before static destructors, and the arena object is not destroyed. A mutex
guards the block maps; `localai_state_arena_contains` reads two atomics and takes no lock (the disk writer thread of
the prompt cache frees buffers too).

Discrete cards are outside the rule. There the state is in card memory and the copy is a PCIe DMA either way, and the
region would take host RAM for the life of the process; it was not measured on such a card. Before a default there:
the same sequence on an RTX 5090 or RTX PRO 6000, arena forced on against off, and a default only if the wait after a
long prompt shrinks and no cell is slower. HIP and MUSA: stubs (`not_used`), the batched copy is not built there.

Measured on Jetson Thor (driver 595.78, no clock cap), Qwen4-35B-A3B NVFP4, 8 slots, Maximum prompts, ctx 98304,
batch 2048, two jobs: the wait of a 16K request sent right after a finished 16K request (release of the slot to
selection of the next task) is 58.4 ms off (58.6, 57.7, 58.0, 59.1) and 20.4 ms on (20.3, 20.6, 20.3, 20.5), 65%
shorter; the idle save inside it is 58 ms off and 11 ms on, with 0 registrations on (36 of 36 arena allocations fit).
The client first token of that request is 7320 ms off and 7295 ms on (0.35% faster). Each checkpoint takes about
6.4 ms less. Requests at 512 and 4096 tokens that find the server idle do not change (within noise). With the page
cache filled to under 1 GiB free before the load, the arena is reserved in 2.3 s instead of 0.5 s (the kernel
reclaims page cache to pin it; the size does not shrink, because page cache counts as available) and the wait is
21.5 ms, without an out-of-memory kill. With `LLAMA_LOCALAI_STATE_ARENA_MIB=300` the 16K state takes the heap and the
wait is 59.2 ms, the same as off. The output of 2 greedy replies and 3 restored prompts is the same in every arm.

Measured on DGX Spark (GB10, driver 580.173.02, no clock cap; SM at 2184 to 2190 MHz under load), the same model and
load, switch off, on, off, on: the wait after a finished 16K request is 159.2 ms off (159.2, 168.9, 156.7, 152.1) and
17.9 ms on (19.9, 20.1, 15.7, 15.7), 89% shorter (the registration there is 0.3 ms per MB: 138 to 155 ms for the 16K
save). The client first token of that request is 3008 ms off and 2823 ms on (6.2% faster). Requests that find the
server idle are faster too: 512 tokens 236 ms to 209 ms (11%), 4096 tokens 758 ms to 732 ms (3.4%); the timed
checkpoint spans inside the prompts are shorter too (median 252 ms to 227 ms). The arena is 5.9 GB there. The
output is the same in every arm.
## Rules for 0366 (the attention gate in the quantizer of attn_output, and the q pad in the rope)

Status: carried, editor switch `localai_attn_glue` in the row "Faster prompts"; it does not take part in Maximum.
Unset (Automatic): on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (the rule
`auto_attn_glue` of `device_rules.h`: Jetson Thor and GB10), off elsewhere. Discrete cards such as the RTX 5090 keep the
separate nodes unless the switch is set, because none was measured. Values: `1` both parts on every NVIDIA GPU, `2` the
gate only, `3` the pad only, `0` both off and the upstream node order. The output is bit-identical.

Why. A full attention layer of Qwen4 packs q and the output gate per head in one projection. The gate is a strided view of
it, and `SIGMOID` and `MUL` run as the fused gated unary kernel of upstream, which writes the gated tensor to memory; the
`attn_output` matmul then reads it again to quantize it. With the selected attention (`ggml_flash_attn_ext_rows`, the QSA
patches) the query also goes through `ggml_pad` to whole groups of 8 tokens, a full copy of q, even when no row is added.
An nsys trace of a 16K prompt on GB10 gives about 21 ms to each of the two copies.

What it does. `localai-attn-gate.cuh`: the fusion hook anchors on the `SIGMOID`, finds the `MUL` by the attention output
and the `MUL_MAT` of `attn_output` (views and a contiguous `RESHAPE` between them), and runs one kernel, one warp per token,
that computes `sigmoid(z) * x` with the arithmetic of the unfused nodes and writes the per-token int8 image and scales of
the int8 GEMM of 0122 (through the producer argument of `localai_int8_dense_mul_mat`, 0327), or the q8_1 input of MMQ
when the int8 path does not take the matmul. It needs a head size that is a multiple of 128, rows of the gate aligned to
16 bytes, one reader of each node, and 32 tokens or more. `localai-attn-pad.cuh`: `qwen4exp.cpp` builds the pad of q right
after its rope, so the nodes are `RMS_NORM`, `MUL`, `ROPE`, `PAD`; the hook checks that the pad only adds rows at the end
of dim 2 and that the rope has no other reader, then calls the fused `RMS_NORM`, `MUL` and `ROPE` of upstream with the
pad as the output tensor (the same strides) and clears the added rows. With the switch at `0` the graph keeps the upstream
order. Nothing changes for a file or a model without these nodes.

Output. Both kernels repeat the arithmetic of the unfused nodes, so the output is bit-identical. The greedy text and the top-5
log-probabilities of 24 tokens after each prompt of 512, 4K and 16K tokens are the same with the switch at 0, 1, 2 and 3
(Jetson Thor, 9 prompts, 2 rounds).

Speed. Jetson Thor, Qwen4-35B-A3B (public NVFP4 file), the LocalAI gRPC server with one slot, Automatic plus
`localai_prompt_chunk` (batch and micro-batch 4096): time to the first token in ms, median of 4 (2 prompts in each of 2
rounds, the arms alternated), mean of each round in brackets.

| Prompt tokens | 0366 off (`0`) | both (`1`) | gate only (`2`) | pad only (`3`) |
|---:|---|---|---|---|
| 512 | 456 (457 / 456) | 457 (457 / 458), +0.2% | 457 (455 / 459), +0.2% | 464 (460 / 470), +1.7% |
| 4096 | 1840 (1842 / 1836) | 1818 (1802 / 1830), -1.2% | 1824 (1837 / 1817), -0.8% | 1819 (1829 / 1806), -1.2% |
| 16384 | 7331 (7317 / 7333) | 7265 (7263 / 7275), -0.9% | 7293 (7289 / 7296), -0.5% | 7297 (7297 / 7288), -0.5% |

With both parts on, every round of 4K and 16K was faster than the same round with the switch off. At 512 tokens the
differences are inside the spread of the requests (450 to 479 ms); the pad adds no row there.

GB10, first job (previous llama.cpp pin). 4 boots in the order off, on, on, off, 2 measured prompts each; the 4K median was
1.3% slower (round 1 0.8% slower, a gap smaller than the 15 ms spread) and 16K 1.8% faster, so Automatic stayed off there
until the next job.

GB10, second job (this pin, `a83f1919fa`). 8 boots in the order off, on, on, off, off, on, on, off (4 per arm), the SM clock
capped near 2,184 MHz of 3,003. The text and the top-5 log-probabilities are equal over 13 prompts in all 8 boots. The op tests
(pad 7 of 7, gate 8 of 8, also on the q8_1 path) pass bit for bit on sm_121. Time to the first token in ms, mean of each boot
(4K: 6 measured prompts per boot):

| Prompt tokens | off, rounds 1 to 4 | on, rounds 1 to 4 | on against off, per round | median of all requests |
|---:|---|---|---|---|
| 512 | 203, 203, 204, 203 | 201, 202, 203, 203 | 1.0%, 0.5%, 0.5% faster, equal | 0.2% faster, flat |
| 4096 | 925, 915, 914, 913 | 904, 912, 910, 907 | 2.3%, 0.3%, 0.4%, 0.7% faster | 1.4% faster |
| 16384 | 3,522, 3,481, 3,527, 3,474 | 3,451, 3,472, 3,468, 3,477 | 2.0%, 0.3%, 1.7% faster, 0.09% slower | 0.7% faster; mean of the boots 1.0% faster |

At 4K every round is faster and every boot with the switch on is below every boot with it off. At 16K the fourth round is 3 ms
slower, inside the 53 ms spread of the off boots; over both GB10 jobs 16K is faster in 5 of 6 rounds and no round is worse
than 0.1%. The output is bit-identical, so Automatic runs it on GB10 as on Thor.

Tests: apply `patches/tests/0366-attn-glue-tests.diff` and run `test-backend-ops -o LOCALAI_ATTN_PAD` and
`-o LOCALAI_ATTN_GATE` with `LLAMA_LOCALAI_ATTN_GLUE` unset and `=1`, and the gate with `LLAMA_LOCALAI_INT8_DENSE=0`
for the q8_1 path. Each case builds the graph twice and compares the two copies bit for bit; the second copy has an extra
reader of the intermediate tensor, which blocks the fusion. Pad: IMROPE and NEOX, 8 to 16 heads, 8 to 4092 tokens, with
and without added rows. Gate: Q8_0, Q6_K, Q5_K and Q4_K weights, head sizes 128 and 256, 8 to 32 heads, 16 to 4092
tokens (16 is below the minimum and stays unfused). `LLAMA_LOCALAI_GLUE_TRACE=1` prints `attn pad fused` and
`attn gate fused` with the path (int8 or q8_1).

Discrete GPUs. The rule leaves both parts off there. The only change on such a card is the node order of the q pad when
the variable is unset, with the same nodes and values. Before the rule admits a discrete card, a prompt run with the
switch at `0` and `1` on that card must be faster in every round and give the same hashes.

Credit: the trace comparison with Basalt (MIT), which has no gate pass and no q pad in its attention, showed the cost of
these two copies. No code was taken from it.

## Rules for 0367 (the device picks the token of each verify row)

Status: carried, editor switch `localai_verify_ids` in the row "Faster replies"; it does not take part in Maximum.
Unset (Automatic): on for the NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer, Jetson Thor and
GB10 (the rule `auto_verify_ids` of `device_rules.h`, the same class as 0366), off elsewhere (see "GB10" below). Discrete cards
keep the host argmax unless the switch is set, because none was measured. Values: `1` on for every
NVIDIA GPU of compute capability 8.0 or newer, `0` the host argmax. The output is bit-identical.

Why. A verify step of the server decodes the last token and the draft tokens of each reply (3 rows for a draft of 2, 24 rows
for 8 replies). The host then takes the argmax of the 248,320 logits of each row, one row after the other, and the GPU idles
until it is done: on Jetson Thor 5.3 ms per step of 8 replies (hostprof `post`), 0.2 ms per row, against 0.08 ms per row on
GB10. 0108 and 0220 already pick the ID of a row on the device for plain greedy decode; they stop at 8 rows of independent
sequences and at a context without a drafter.

What it does. `llama_greedy_rows` gets a `verify` flag and room for 64 IDs. With the flag, `llama_context::decode` takes
the device pick for 1 to 64 ordered rows of one micro-batch (several rows may belong to one sequence), also when the context
extracts the hidden states of the drafter (those leave the device by their own copy, not through the logits). The reduction
is that of 0108 and leaves a row with a tie, a NaN or an infinity at -1, so one such row restores the transfer of the logits
and the host sampler. `common_sampler_sample_and_accept_n` takes an array with the ID of each row and calls
`common_sampler_sample` with it, so the check of the draft tokens, the sampler state and the accepted tokens are those of the
host path. The server (`verify_ids_rows_ok`) asks for the IDs only when the batch is whole (no sub-batch), every row belongs
to a reply in the generating state with a sampler that `common_sampler_can_take_id` accepts (temperature 0, no grammar, no
token probabilities, no backend sampling, no logit bias) and, when it has a draft, a sequence of rows in order with no replay
after a restored checkpoint, no rejection test and no synthetic acceptance. Any other batch runs as before.

Output. The kernel picks a token only when its logit is the one unique finite maximum of the row, the same condition as the
host argmax of 0021; the other cases use the host path. `LLAMA_LOCALAI_VERIFY_IDS_CHECK=1` reads the logits of each verify
step too and compares every row with a host argmax: 18,001 rows of 8-reply and 1-reply steps on Jetson Thor and 18,000 on GB10, 0 differ.
Two boots of the same model do not give the same text for every prompt even with the switch at 0 (the draft length follows the
timing of the steps, and few-row kernels can round a near tie differently for another draft length), so the check of the
rows is the proof; the texts of the two arms differ about as often as the texts of two boots of one arm.

Speed. Jetson Thor, Qwen4-35B-A3B (public NVFP4 file with the MTP head), the LocalAI gRPC server with 8 slots, MTP drafting,
greedy, 4 boots in the order off, on, on, off, decode tok/s per reply (mean of 3 groups of prompts, the same groups in every
boot), means of the two boots of an arm:

| Cell | off | on | on against off | per group |
|---|---:|---:|---|---|
| 8 replies, structured text | 27.3 | 28.8 | 5.5% faster | 5.7% / 5.0% / 5.6% faster |
| 8 replies, documents | 24.8 | 26.3 | 5.7% faster | 7.2% / 1.8% / 8.3% faster |
| 1 reply, structured text | 96.1 | 99.9 | 4.0% faster | 11.5% faster / 1.4% slower / 1.6% slower |
| 1 reply, documents | 80.6 | 81.8 | 1.5% faster | 0.9% / 1.0% / 2.7% faster |

Each of the two pairs (off then on, on then off) was faster for 8 replies: 6.7% and 4.2% on structured text, 6.4% and 5.0% on
documents. The single-reply structured text varies between boots by more than the gap (the first group read 117 to 154 tok/s
in different boots as the draft length moved), so only the documents cell is a result at one reply. The host profile
(`LLAMA_LOCALAI_HOSTPROF=1`) agrees: in the step of 24 rows the host part after the decode fell from 5.3 ms to 0.5 ms, and
in the step of 3 rows from 0.7 ms to 0.08 ms; in these two step sizes 32 of 32 steps of each profile line took the IDs.

GB10, same file, server and prompt groups (2 boots per arm in the order off, on, on, off, decode tok/s per reply, mean of the 3
groups, means of the two boots of an arm). The host argmax costs 0.08 ms per row there against 0.2 ms on Thor.

| Cell | off | on | on against off | per group |
|---|---:|---:|---|---|
| 8 replies, structured text | 40.2 | 41.7 | 3.7% faster | 4.4% / 3.6% / 3.2% faster |
| 8 replies, documents | 37.0 | 37.8 | 2.3% faster | 6.0% / 0.5% / 0.8% faster |
| 1 reply, structured text | 122.2 | 124.1 | 1.5% faster | 1.8% / 1.7% / 1.1% faster |
| 1 reply, documents | 110.2 | 111.8 | 1.4% faster | 1.6% / 1.0% / 1.6% faster |

Every group of every cell was faster and no cell was slower. The host profile agrees: in the step of 24 rows the host part after
the decode fell from 1.9 ms to 0.2 ms, in the step of 3 rows from 0.31 ms to 0.04 ms. The text of the 24 sequential prompts is
equal in the two arms (24 of 24) and the row check compared 18,000 rows with 0 differences. This met the condition that
widened the rule to the measured unified-memory class: faster in every round, no cell slower beyond the spread between boots,
no difference in the rows check.

Discrete GPUs. The rule leaves the switch off there; the host path is unchanged. Before the rule admits a discrete card, a
decode run with the switch at `0` and `1` on that card must be faster in every round.

Tests: `bash tests/greedy-rows.sh llama.cpp sm_121a` (sm_110a on Thor; passes for 1 to 64 rows on both) runs the production reduction against the host argmax for 1 to 64 rows
with ties, NaNs, infinities and signed zeros (the script took the reduction from a range of `ggml-cuda.cu` that no longer
compiled; the range now starts at `struct maximum`). `device_rules_test` has the row of the rule.

## Rules for 0368 (exact verify)

Status: carried, opt in, off by default on every device. The switch is the model option `localai_exact_verify` (`true` writes
`LLAMA_LOCALAI_EXACT_VERIFY=1`) or the variable itself. It has no row of the quick setup, so it is in the Advanced fold of the
editor only, and it does not take part in Maximum or in Automatic: no device rule turns it on.

What it gives. Each row of a small batch (2 to 64 rows) gets the same bits as the same token decoded alone, such as the
verify rows of speculative decoding (MTP, DFlash2). With one reply at a time a greedy reply with a drafter is then the same
as without one.

What it does not give. Several replies decoded at once are not made exact. With the unified KV cache (the default)
the keys of a reply sit at other cells than when it decodes alone, and the split of the attention sums follows the
cells; on the server a step can also mix prompt rows with decode rows and pass the 64-row limit. A probe with one KV
stream per reply and decode rows only gave 768 of 768 rows exact for four replies, but the server at eight replies
with `kv_unified:false` gave 4 to 8 of 24 replies equal, the same as without the switch.

How. A product of 2 to 64 rows runs the kernel that one row gets, with the one-row geometry: MMVQ on chunks of 8, 4,
2 and 1 columns with the warps of the one-column launch, MMVF on chunks of up to 8 columns, every other kernel one
column at a time. MUL_MAT_ID runs one token at a time. Flash attention runs one launch per row and stream, and the
vector kernel of one row splits the keys into a fixed number of blocks, so a row that sees more masked keys adds up
the same sums. The sparse attention of Qwen4 keeps one key list per token. The CUDA graph fusions are off (several
fused nodes, such as a mat-vec with its GLU, run only for one row). Row sums and means use one block size at every
row count. The LocalAI fusions that start at a row count (glue, hc norm, prefill families, int8 dense) skip 2 to 64
rows, and the few-token ggml-ext nodes (hc.few, moe.few, head screen, q8 few) do not run. The last layer runs on every
row of a prompt also without a drafter, as with one, so the first token is the same.

Measured. Jetson Thor, Qwen4-35B-A3B NVFP4, 24 prompts x 128 tokens, greedy. A probe compared each row of batches of
2, 4, 8, 16 and 17 rows with the same token decoded alone: 576 of 576 rows bit-identical at each size (without the
switch: no row bit-identical from 2 rows up). Server, one reply at a time: plain, MTP and DFlash2 gave the same 24 of 24 replies,
and two server starts gave the same replies (without the switch plain and MTP agreed on 6 of 24, and MTP replies
changed from start to start, because the draft length follows time). GB10 (an earlier build without the row-sum
fix, which does not change the speed): plain and MTP 24 of 24.

Cost. Decode tokens per second per reply, switch off and on, two starts per arm in ABBA order:

| | Jetson Thor | NVIDIA GB10 |
|---|---|---|
| MTP, one reply | 73-115 -> 43-66 (38% to 43% slower) | 89-132 -> 68-101 (23% to 24% slower) |
| MTP, eight replies | 24-29 -> 9.5-13 (55% to 61% slower) | 33-41 -> 16-20 (52% slower) |
| no drafter, one reply | 54.9 -> 44.0 (20% slower) | 62.0 -> 55.0 (11% slower) |
| no drafter, eight replies | 23.4 -> 13.0 (44% slower) | 27.2 -> 18.1 (33% slower) |
| DFlash2, one reply (Thor) | 66-125 -> 38-68 (40% to 48% slower) | not measured |

The experts read one token at a time dominate the cost at eight replies; the chunked dense products and the graph
fusions that are off dominate at one reply. A prompt (more than 64 rows) keeps the usual kernels.
## Rules for 0375 (the grouped expert mat-vec needs shared experts)

Status: carried, fixes the default of 0016; no new switch. The editor switch `localai_moe_group_small` and the variable
`LLAMA_LOCALAI_MOE_GROUP_SMALL` are those of 0016.
Unset (Automatic): the grouped kernel of 0016 runs for MXFP4 and Q5_0 on GB10 (unchanged) and only when the window shares experts.
`1`: the grouped kernel for every supported type on every GPU (unchanged, the shape rule does not apply). `0`: the upstream kernel.

Why. 0016 gives each expert of a 2 to 8 token window one read for all the tokens routed to it. That saves bytes only when tokens
meet in an expert. The kernel runs one block of one warp per (token, slot) entry, and the first entry of an expert does all the
dots of that expert, so it fills the GPU worse than the upstream kernel (one block per slot, one warp per token). With 512 experts and
10 used, 4 tokens pick 40 entries over about 38 distinct experts.

Rule. `reuse = n / (E * (1 - (1 - 1/E)^n))`, the expected number of entries per distinct expert for `n` = tokens times used experts
over `E` experts with uniform routing; `E` is the expert count of the matrix (`ne02`, passed from the `mmvq.cu` hook). The grouped
kernel runs when `reuse` is at least 1.15. It reads no ids and keys on the shape, not the model: 512 experts with 10 used gives 1.02
to 1.08 at 2 to 8 tokens (off), 256 with 8 used 1.03 to 1.13 (off), 128 with 4 used 1.03 to 1.13 (off), 128 with 8 used 1.06 to 1.27
(on from 5 tokens), 32 with 4 used 1.12 at 2 tokens (off) and 1.18 to 1.57 at 3 to 8 tokens (on), 64 with 8 used 1.12 at 2 tokens (off)
and 1.19 to 1.58 at 3 to 8 tokens (on).

Measured (GB10, MXFP4, `MUL_MAT_ID` of up and down, median of 20 graph runs, per call): 512 experts with 10 used, grouped against upstream at
2, 3, 4, 5, 6 tokens, up projection: 9.8, 15.3, 33.3, 43.7, 53.0 percent longer; down projection level to 4.5 percent longer. 32 experts with 4 used: up projection
level at 2 to 3 tokens and 4.9 to 19.8 percent shorter at 4 to 8 tokens. The rule picks the upstream kernel for the first and
the grouped kernel for the second.

Known and not changed here: with MXFP4 at 64 and 128 experts and 8 used the down projection is slower with the grouped kernel
from 4 tokens on (14 to 57 percent at 5 to 7 tokens) while the rule takes it from 3 tokens (64) and 5 tokens (128) while the up projection is level; the shape rule cannot tell those from the
32-expert shape, and the default of 0016 already took them on GB10. A rule on the projection or the number of used experts needs a
model-level run first.

Tests: `device_rules_test` and `patch_switches_test` are unchanged (no new switch, no new device rule).

## Rules for 0390 (the device picks the verify tokens with layer taps)

Status: carried, editor switch `localai_verify_ids_taps` in the row "Faster replies"; it does not take part in Maximum.
Unset (Automatic): on for the NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer, Jetson Thor and
GB10 (the rule `auto_verify_ids_taps` of `device_rules.h`, the same class as 0367), off elsewhere. It acts only where
`localai_verify_ids` (0367) is on. Values: `1` on wherever 0367 is on, `0` the host argmax in the steps with layer taps.
The output is bit-identical.

Why. A block drafter of the DFlash family (DFlash, DFlash2, DSpark) reads the inputs of some target layers, so the context
of the target sets `cparams.embeddings_layer_inp`. 0367 kept the host path in every step with such taps. A verify step of
one reply with a draft of 3 then copied 4 rows of 248,320 logits to the host and took the argmax of each row while the GPU
waited: on Jetson Thor the host part after the decode was 0.74 ms per step (hostprof `post`), on GB10 the copy of 8 rows is
7.9 MB (0.15 ms) plus 0.08 ms per row of argmax.

What it does. The condition of `llama_context::decode` that takes the device pick of 0367 also accepts a step with layer
taps when the rows are verify rows (`greedy->verify`) and `llama_greedy_rows_verify_taps_enabled()` is true. The layer
inputs leave the device by their own copy, as the hidden states of an MTP drafter do under 0367, so the drafter reads the
same values. The conditions of the server for the rows and the sampler are those of 0367, and a row with a tie, a NaN or an
infinity still restores the logits and the host sampler. Plain steps with layer taps (8 replies without drafts) keep the
host argmax; they are not verify steps.

Output. `LLAMA_LOCALAI_VERIFY_IDS_CHECK=1` with the switch on compared 4,002 verify rows of DFlash2 steps on Jetson Thor
and 6,003 on GB10 with a host argmax: 0 differ.

Speed. Jetson Thor, Qwen4-35B-A3B (public NVFP4 file), the BF16 DFlash2 drafter, the LocalAI gRPC server with 8 slots,
context 98,304, ubatch 2,048, greedy; 2 boots per arm in the order off, on, on, off; decode tok/s per reply (mean of the
replies of a group, mean of 3 groups of prompts, the same groups in every boot), means of the two boots of an arm. Plain
decode and MTP ran with the switch at `0` and unset as controls: 0390 does not act there, so their differences show the
spread between boots. Thor reports no SM clock; the graphics clock was 873 to 1,260 MHz before each boot and 1,314 to
1,386 MHz after it, at 26 to 29 W.

| Cell | off | on | on against off | the two pairs |
|---|---:|---:|---|---|
| DFlash2, 8 replies, structured text | 26.5 | 28.6 | 7.9% faster | 10.1% / 5.7% faster |
| DFlash2, 8 replies, documents | 22.1 | 22.8 | 3.4% faster | 4.5% / 2.3% faster |
| DFlash2, 1 reply, conversation | 70.3 | 71.5 | 1.8% faster | 2.4% / 1.1% faster |
| DFlash2, 1 reply, documents | 78.1 | 79.2 | 1.4% faster | 2.6% / 0.2% faster |
| DFlash2, 1 reply, structured text | 111.3 | 109.8 | 1.4% slower | 2.3% / 0.3% slower |
| plain decode (control), 4 cells | | | 0.7% slower to 1.2% faster | |
| MTP (control), 2 cells | | | 0.4% slower, 1.9% faster | |

The two cells of 8 replies are faster beyond the spread of the controls. The single-reply cells are inside it. In the
single-reply structured text all of the loss is in the first group of prompts: the adaptive draft length chose shorter
windows in the boots with the switch on (mean length 5.8 and 6.0 against 7.6 and 6.6), and the second and third groups were
faster in both pairs. The 0367 measurements show the same variance of that group between boots. The host profile agrees
with the cells: in the verify step of 4 rows the host part after the decode fell from 0.74 ms to 0.09 to 0.11 ms.

GB10, same file, drafter, server options and cells, 3 boots per arm in the order off, on, on, off, off, on, SM clock 2,184 to
2,190 MHz in every boot; means of the three boots of an arm. The MTP control arms did not run (time limit of the job).

| Cell | off | on | on against off | the three pairs |
|---|---:|---:|---|---|
| DFlash2, 8 replies, structured text | 39.2 | 41.2 | 5.0% faster | 9.0% faster / 5.9% slower / 13.0% faster |
| DFlash2, 8 replies, documents | 33.0 | 33.7 | 2.0% faster | 0.2% slower / 0.6% faster / 5.5% faster |
| DFlash2, 1 reply, conversation | 79.0 | 80.3 | 1.6% faster | 1.7% / 1.4% / 1.7% faster |
| DFlash2, 1 reply, documents | 93.8 | 95.9 | 2.2% faster | 2.2% / 1.5% / 2.9% faster |
| DFlash2, 1 reply, structured text | 131.5 | 139.1 | 5.7% faster | 5.3% / 6.6% / 5.3% faster |
| plain decode (control), 4 cells | | | equal to 0.1% faster | |

Every cell is faster on the mean, and every boot with the switch on beat every boot with it off in the single-reply cells.
The cells of 8 replies vary between boots by more than the gain. The single-reply structured text, 1.4% slower on Thor, is
5.7% faster on GB10. In the verify step of 4 rows the host part after the decode fell from 0.40 ms to 0.05 ms. The rows
check compared 6,003 verify rows: 0 differ.

Discrete GPUs. The rule leaves the switch off there; the host path is unchanged. Before the rule admits a discrete card, a
DFlash2 decode run with the switch at `0` and `1` on that card must be faster in every round.

Tests: `device_rules_test` has the row of the rule and `patch_switches_test` the row of the variable.

## Rules for 0376 (BF16 qkv rows of the gated delta net layers)

Status: carried, off by default, Maximum level of the prompts row on the measured class (NVIDIA with shared memory). Switch
`LLAMA_LOCALAI_GDN_QKV_BF16`, read once by the CUDA backend: unset or `0` off, `1` on. The model option `localai_gdn_qkv_bf16`
writes it. The model builder reads no variable: it offers the backend a prototype node with BF16 rows, and the backend accepts it
only while the switch is on.

What. The qkv projection of a gated delta net layer writes 8192 values per token, and `localai.gdn` (the GDN chain of 0128 as one
node of the ggml extension) reads them once, in `chain_prepare_kernel`. In F32 the rows cost 32 KB per token written by the int8
GEMM and 32 KB read by the chain, which is byte-bound. Basalt keeps these rows in BF16 (an idea only, no code of it).

How. `li8d_gemm` takes the output type as a template argument; the F32 launches are unchanged. `localai_int8_dense_mul_mat` takes an
optional BF16 tensor and writes the round to nearest of each F32 value there. `localai_int8_dense_try_fuse_cast` (called from
`ggml_cuda_try_fuse` for a `MUL_MAT`) runs a matmul and the cast to BF16 that follows it as one launch, when the matmul has no other
reader, the int8 path takes its weight, and no other path of `ggml_cuda_mul_mat` would run first (a hyper-connection norm, a scale, a
provider); else it runs nothing and the two nodes run as before. The checks of the weight and of the switches of 0122 and 0146 move into
`localai_int8_dense_takes`, so that the CUDA side of `localai.gdn` can ask them (`localai_int8_dense_takes_on`, through the adapter of
the extension) when the model builder offers BF16 rows: the builder emits the cast only when the backend accepts the prototype node
with BF16 rows, and keeps the F32 rows otherwise. In a context with a drafter (the replay path of
`localai.gdn`) the three columns that go into the conv history are cast back to F32 (the BF16 values, exactly).

Numerics. The rows are rounded to BF16 before the convolution, the norms and the packets. The conv window stored in the cache holds
the BF16 values. KLD against the exact path (`LOCALAI_GDN_EXACT` kernels), Qwen4-35B-A3B, two texts, F32 rows (the switch off)
against BF16 rows (on); the relative bar is 5% of the KLD with the switch off and 0.5 points of top-1:

| Device, text, context | KLD off | KLD on | top-1 off | top-1 on |
|---|---|---|---|---|
| GB10, prose, 4K | 0.0685 | 0.0685 | 89.5% | 89.7% |
| GB10, prose, 16K | 0.0628 | 0.0610 | 90.1% | 90.2% |
| GB10, code, 4K | 0.0242 | 0.0238 | 95.18% | 95.45% |
| GB10, code, 16K | 0.0204 | 0.0206 | 96.15% | 96.05% |
| Thor, prose, 4K | 0.0199 | 0.0198 | 94.28% | 94.61% |
| Thor, prose, 16K | 0.0183 | 0.0180 | 94.70% | 94.54% |
| Thor, code, 4K | 0.0079 | 0.0080 | 97.34% | 97.41% |
| Thor, code, 16K | 0.0070 | 0.0070 | 97.57% | 97.53% |

The largest KLD change is 1.2% higher (Thor, code, 4K), the largest top-1 change 0.27 points; every cell is inside the bar.

Discrete GPUs: no Maximum rule admits them and the switch is off when unset, so they keep the F32 rows unless the variable or the
option turns it on. Not measured on a discrete card.

NemoChonk: its GDP blocks do not run `localai.gdn`, so the switch has no effect there.

Measured. Kernels, one call, T = 4096 tokens: on GB10 (2,184 to 2,190 MHz) `chain_prepare_kernel` takes 26% to 30% less time with
BF16 rows (1018 us to 714 to 723 us) and the qkv int8 GEMM with the staged BF16 stores 8.4% to 11.5% less; direct BF16 stores gave
only 2.5% to 5.6%, so the patch stages the tile through shared memory. On Jetson Thor the chain takes 2.7% less and the GEMM 5.0%
less. End to end, Qwen4-35B-A3B NVFP4 at the Maximum level, 8 slots, two boots per arm in ABBA order, first token of one stream:

| Device | 512 | 4096 | 16,384 |
|---|---|---|---|
| GB10, off | 193.8 ms | 705.5 ms | 2769.2 ms |
| GB10, on | 193.4 ms (0.2% shorter) | 692.5 ms (1.9% shorter) | 2730.0 ms (1.4% shorter) |
| Thor, off | 449.5 ms | 1784.0 ms | 7201.3 ms |
| Thor, on | 449.0 ms (level) | 1783.7 ms (level) | 7199.0 ms (level) |

At 4096 and 16,384 tokens each GB10 boot with the switch on was faster than each boot with it off; the spread between boots of
one arm was 1.1% or less. Decode at 1 and 8 streams (no MTP) is level on both devices (from 0.3% slower to 0.5% faster). Thor gains
nothing because its kernels here are not limited by memory bandwidth; the rule admits it anyway (the class is the GPUs that share
memory with the CPU, and Thor is level, not slower).

## Rules for 0377 (the weighted sum of the routed experts, blocks of one token together)

Status: carried, LocalAI kernel, no upstream PR. New switch `localai_moe_reduce_order`, variable `LLAMA_LOCALAI_MOE_REDUCE_ORDER`,
read once per process. Unset (Automatic): the rule `auto_moe_reduce_order` of `device_rules.h`, an AMD GPU of the RDNA3.5 family
(`cc` 0x1150 to 0x116f) that shares the memory of the CPU. `0`: the upstream grid on every GPU. `1`: the new grid on every GPU.
The patch report row is `localai_moe_reduce_order` with `on` or `off` for each device.

Why. `moe_weighted_reduction` (the fusion of the expert `MUL`, the views and the `ADD` chain after the down projection of the routed
experts) reads `k` expert rows of `n_embd` floats per token and writes one row. Upstream launches grid `(tokens, n_embd / 256)`: the
blocks that are in flight together are 256-column slices of many tokens, at a token stride of `k * n_embd * 4` bytes and a row stride of
`n_embd * 4` bytes. With Qwen4-35B-A3B (`n_embd` 2048, 8 used experts) both strides are powers of two (8 KiB and 64 KiB). On a
Radeon 8060S (gfx1151, Strix Halo, LPDDR5X) the kernel read about 55 GB/s of the about 240 GB/s the GPU reads elsewhere: 2.72 ms per
2048-token batch, 80 calls and about 8 percent of the GPU time of a 4096-token prompt. With NemoChonk Nano (768-wide rows, 3 KiB stride)
the same kernel took 0.32 ms per batch, so the slow case is the power-of-two stride, not the kernel body.

Change. `localai-moe-reduce-order.cuh` has a copy of the upstream kernel body with the token in `blockIdx.y` and the column block in
`blockIdx.x`. The hook at the start of `launch_moe_weighted_reduction` launches it when the switch is on for the current device and the
batch has 1 to 65535 tokens (the limit of `gridDim.y`); otherwise the upstream launch runs. Each output value sums the same terms in the
same order, so the output is bit-identical.

Measured (a Strix Halo APU, Radeon 8060S gfx1151, ROCm 7.2, Qwen4-35B-A3B UD-Q4_K_XL, `-fa 1 -b 2048 -ub 2048`, llama-bench 3 repetitions
per process, the arms in ABBA order, two jobs with 4 and 2 processes per arm, 6 per arm in all, one build). The kernel time from
per-launch GPU events: 435.4 ms for 160 calls with `0`, 115.2 ms with the switch unset. Throughput in tokens per second, mean of the
6 processes per arm (range):

| Test | `0` (upstream grid) | unset (Automatic) | Change |
|---|---|---|---|
| pp4096 | 1451.9 (1448.0 to 1455.1) | 1527.0 (1522.3 to 1532.7) | 5.2% faster |
| pp512 | 1345.5 (1333.2 to 1352.8) | 1395.0 (1381.1 to 1401.7) | 3.7% faster |
| pp4096 at depth 4096 | 1342.8 (1341.5 to 1344.6) | 1406.6 (1404.6 to 1409.2) | 4.8% faster |
| pp512 at depth 4096 | 1254.8 (1253.1 to 1258.6) | 1292.6 (1288.2 to 1296.4) | 3.0% faster |
| tg64 | 45.78 (45.71 to 45.81) | 45.79 (45.75 to 45.83) | level |
| tg64 at depth 4096 | 44.14 (44.14 to 44.15) | 44.14 (44.12 to 44.16) | level |

Every process of the new grid was faster than every process of the upstream grid on all four prompt tests. The GPU clock, sampled every
10 s while the GPU was busy, was 2.25 to 2.89 GHz (median 2.56 GHz) in both jobs and both arms; edge temperature at most 64 C. NemoChonk Nano (Q6_K), same setup,
2 processes per arm: pp512 795.2 and 793.9, pp4096 922.1 and 921.6, tg32 33.68 and 33.69 tokens per second (upstream grid, new grid):
level, within the spread of one arm.

Output: `llama-perplexity` with `--kl-divergence-base` (context 2048, batch 2048, the Markdown files of the llama.cpp tree as the
text) wrote the same logits file, byte for byte, with `0` and with the switch unset: Qwen4-35B-A3B (508 MB, PPL 4.4116 both) and
NemoChonk Nano (536 MB, PPL 4.6595 both).

Not covered: discrete AMD cards (none measured; outside the rule), NVIDIA (outside the rule; `1` was compiled for every CUDA
architecture of the build and is not measured there), and RDNA3.5 parts with less bandwidth (the rule admits them; the cause, a
power-of-two stride, does not depend on the part).

Tests: `device_rules_test` has a row for the new rule and checks that it is on only for the Strix Halo class and off for every NVIDIA
class, the discrete AMD class, Apple and the CPU. `patch_switches.h` and `patch_report.h` list the new switch, and `patch_switches_test` checks it.

## Rules for the MXFP4 form of `localai.moe.fp4` (`localai_ext_moe_mxfp4`)

Scope: the node `localai.moe.fp4` for a block whose routed experts are MXFP4, with no gate, a squared ReLU (soft-capped or
not) and nothing else in the block (NemoChonk Nano). The builder, the weight planes and the kernels are those of the
sections above and of `ggml-ext/` (`localai_ext_build_moe_mxfp4`, `localai-ext-moe-layout.h`); this section lists the switch and
what the user sees. No patch of the series changes.

1. Weights. Each MXFP4 block becomes a power-of-two E4M3 scale and one factor per matrix, so the weights are read exactly. The
   node keeps this second copy of the expert weights in its own layout, about as large as the expert weights (1,728 MiB per
   layer, 48.4 GB for the 28 MoE layers of NemoChonk Nano).
2. Activations. They are quantised to NVFP4 (blocks of 16 values), so the logits change slightly. The switch is in the
   "changes the output" lists of the model editor.
3. Where it runs. Prompt batches of 256 tokens or more, on every GPU that has the FP4 tensor-core instruction (sm_120a and
   sm_121a builds, compute capability 12.0 and 12.1). A decode step and a short batch keep the upstream `MUL_MAT_ID` path.
4. Memory rule. All the MXFP4 layers take the copy or none does. At the first layer the free memory must hold the copy of
   all the layers and 12 GiB more; else the switch is off for that load, a log line gives the sizes and the report row says
   `off (memory)`. The margin is measured: on GB10 with the default server load of NemoChonk Nano (8 slots), 15.4 GB were free
   after the copy and the lowest free memory during 16K prompts and 8 streams was 8.1 GB, so the server took 7.3 GB after
   the copy; 4 GiB more is for other processes. With the copy, the automatic RAM prompt cache is smaller (1,394 MiB, its
   floor, in place of 5,473 MiB) and so is the state arena (1,906 MiB in place of 6,842 MiB). A program that allocates
   much more after the first batch is not covered: `llama-perplexity` at 16K tokens keeps the logits of a chunk (8.6 GB) and
   does not fit next to the copy on GB10. `LLAMA_LOCALAI_EXT_MOE_MXFP4=2`, for measurement only, takes the copy layer by
   layer while 8 GiB stay free.
5. Down kernel. `LLAMA_LOCALAI_EXT_MOE_MXFP4_DOWN`, read once, selects the tile of the down product: `0` the rows tile
   (row-major over the jobs, 256 rows), `1` the jobs tile of the NVFP4 form, `2` (unset) the 256-row tile in job order, `3`
   and `4` 128-row tiles with 128 features. The terms of the down product are rounded to a quantum of the token before the
   atomic adds, so the tile does not change the sums: the greedy text was the same with all five tiles, and the KLD of
   tile `2` against tile `0` at 4K tokens was 0.000000 (same top token 99.95%).

`LLAMA_LOCALAI_EXT_MOE_MXFP4`, read once: `0` the upstream nodes; unset, Automatic: the node under the memory rule on the
devices of `localai_dev::auto_ext_moe_mxfp4` (`device_rules.h`: NVIDIA, shares the memory of the CPU, compute capability
12.0 or newer, the FP4 instruction in the build); `1` the node under the memory rule on every GPU with the FP4
instruction; `2` the measurement rule. The output changes at the accepted level (the figures below), so Automatic may turn
it on; the Maximum level does not list it. The model option `localai_ext_moe_mxfp4` writes `0` or `1`.

Discrete cards. Automatic does not run the node on a GPU with its own memory: the node was not measured on one, and for
NemoChonk Nano the weights (53 GB) and the copy (48.4 GB) do not fit in the memory of one card (32 GB or 96 GB), so the
memory rule would keep it off there too. `1` on a discrete card runs it only where the memory rule admits the copy. The report row
(`localai_ext_cuda_moe_mxfp4_switch_state`, detail `localai_ext_cuda_moe_mxfp4_switch_detail`) says `on`, `off`,
`off (memory)` or `not_used`.

Down tiles (GB10, NemoChonk Nano, one layer and a batch of 2,048 tokens, median of 336 calls, trace level 2 with a
synchronisation after each step; the upstream path takes 12.3 ms for the up product and 1.8 ms for the down product):

| Tile | Up | Down | Node | First token, 16K, under trace |
|---|---|---|---|---|
| `0` rows | 5.76 ms | 6.50 ms | 12.83 ms | 7.41 s |
| `1` jobs | 5.72 ms | 4.19 ms | 10.46 ms | 6.88 s |
| `2` s256 | 5.77 ms | 3.87 ms | 10.20 ms | 6.82 s |
| `3` f128 | 5.77 ms | 4.04 ms | 10.35 ms | 6.86 s |
| `4` f128w8 | 5.76 ms | 4.11 ms | 10.36 ms | 6.88 s |

The rows tile reads the input of each job once per row tile (about 500 MB more than the 805 MB of weights per call); the
job-order tiles keep it in L2.

Measurements (GB10, NemoChonk Nano, 8 slots, tile `2`, two loads per setting in the order `1`, default, default, `1`, two
warm rounds each, mean of the four; clocks capped near 2,190 MHz). Every warm round of `1` was faster than every warm
round of the default:

| Cell | Default | `1` | Time |
|---|---|---|---|
| First token, 512 tokens | 0.400 s | 0.363 s | 9% shorter |
| First token, 4K tokens | 1.935 s | 1.662 s | 14% shorter |
| First token, 16K tokens | 7.875 s | 6.790 s | 14% shorter |
| Decode, 1 stream | 40.6 to 40.8 tok/s | 40.6 to 40.8 tok/s | level |
| Decode, 8 streams | 17.6 to 17.9 tok/s | 17.5 to 18.1 tok/s | level |

Quality against an exact reference (GB10, 3 chunks per text; 4K with the rows tile, which has the same sums as tile `2`;
16K with tile `2` and a `llama-perplexity` that scores each batch as it is decoded, so that it fits next to the copy; that
build gives the same statistics as the stock one, and its default-level figures at 16K are those of the stock build):

| Text, context | KLD default | KLD `1` | Relative | Same top token default | `1` |
|---|---|---|---|---|---|
| Prose, 4K | 0.03724 | 0.03787 | +1.7% | 92.36% | 92.04% |
| Prose, 16K | 0.033473 | 0.034811 | +4.0% | 92.858% | 92.732% |
| Code, 4K | 0.01648 | 0.01571 | -4.6% | 96.04% | 96.19% |
| Code, 16K | 0.013700 | 0.013810 | +0.8% | 96.618% | 96.732% |

Every cell is within 5% of the default-level KLD and within 0.5 points of its same-top-token rate. With the copy,
`llama-perplexity` at 16K kept 8.2 GB free at its lowest. The op test (`LOCALAI_MOE_MXFP4`, 15 cases, and
`LOCALAI_MOE_MXFP4_SAME`) passes against the CPU reference with every tile.
