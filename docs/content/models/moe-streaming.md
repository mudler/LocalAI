+++
disableToc = false
title = "MoE Streaming"
weight = 102
description = "Run a llama.cpp mixture-of-experts model that is larger than the memory: the experts stay in the model file, and two caches hold the experts in use."
keywords = ["moe","mixture of experts","streaming","moe cache","fit_stream","llama.cpp","ssd","memory budget"]
+++

A mixture-of-experts (MoE) model has many expert weights. For each token, the
router uses only a few of them. MoE streaming uses this to run a MoE model
that does not fit in the memory of the machine. The experts stay in the model
file on the disk. The `llama-cpp` backend reads only the experts that the
router selects, and two caches keep the experts in use close to the GPU.

MoE streaming is part of the `llama-cpp` backend. It needs a GPU (CUDA, Metal,
Vulkan or ROCm). It only reads the model file and never writes to the disk.

## The tiers

The experts move through three tiers. The lowest tier is the model file. The
highest tier is in GPU memory.

```text
 +--------------------------------------------------------------+
 | GPU memory: device tier of the MoE cache                     |
 |   (moe_cache_mib)  experts that the GPU computes with        |
 +--------------------------------------------------------------+
        ^ upload on a miss                  ^ upload for one prompt batch
        |                                   |
 +-----------------------------+   +------------------------------+
 | RAM: host tier of the       |   | Prompt reader                |
 | MoE cache (pinned memory)   |   |   several threads read each  |
 |   (moe_cache_host_mib)      |   |   expert once per batch into |
 +-----------------------------+   |   two staging buffers        |
        ^ read on a miss           +------------------------------+
        |                                   ^
 +--------------------------------------------------------------+
 | Disk: the GGUF model file. The experts are not loaded at     |
 | start; the backend reads them when the router selects them.  |
 +--------------------------------------------------------------+
```

Generation of one token at a time (a batch of 32 tokens or fewer) uses the
caches:

1. The router selects the experts of the token.
2. When an expert is in the device tier, the GPU uses it directly.
3. When it is not, the backend looks in the host tier.
4. When the host tier does not have it either, a pool of threads reads it from
   the model file into the host tier.
5. The backend uploads the expert from the host tier into the device tier.

Prompt processing (a batch of more than 32 tokens) does not use the caches.
The prompt reader reads each expert that the batch needs once, with several
threads, and uploads it to the GPU for that batch only. A larger batch reads
the experts fewer times, so the backend uses batches of up to 4096 tokens when
it streams a model.

The weights that are not experts, for example the attention layers, load as
usual. The GPU keeps them in its memory when they fit.

## When it helps

- A MoE model is larger than the RAM of the machine.
- A MoE model is larger than the memory budget, for example the memory limit
  of a container.
- Long prompts on a streamed MoE model. The prompt reader makes prompt
  processing several times faster than reading the experts from the mapped
  file one page at a time.

When the model fits in memory, MoE streaming does not run and the model loads
as usual. This holds for a GPU with its own memory, and for an integrated GPU
that has a memory of its own: for example a Vulkan APU whose BIOS gives the GPU
a large dedicated part (a carve-out), where the device reports more memory than
the operating system sees as RAM. `fit_stream` handles such a GPU like a
discrete card: a model that fits its memory is not streamed, `fit_stream: off`
does not refuse it, and the RAM does not limit the device tier. An integrated
GPU that takes its memory out of the RAM (Apple silicon, NVIDIA Jetson and
GB10, an APU that maps the RAM through GTT) is checked against the RAM, because
the weights on the GPU use that RAM too. LocalAI tells the two apart by
comparing the memory that the device reports with the RAM of the machine (the
larger of `MemTotal` in `/proc/meminfo` and `sysinfo`, so that a container limit
shown by lxcfs does not count): more than a quarter above it means a memory of
its own. A small
carve-out (under about a third of the RAM) is not detected and counts as
shared.

## Turn it on or off

MoE streaming is on by default. It runs only when
[`fit_stream`]({{%relref "/models/model-configuration#gpu-auto-fit-mode" %}})
decides that a model does not fit and streams it.

| Setting | Where | Values | Default | What it does |
|---|---|---|---|---|
| `fit_stream` | model option, or `LOCALAI_FIT_STREAM` for the whole instance | `auto`, `on`, `off` | `auto` | `auto` streams a model that does not fit. `on` always streams. `off` refuses to load a model that does not fit. |
| `localai_moe_stream` | model option, or `LLAMA_LOCALAI_MOE_STREAM` | `true`, `false` | `true` | The MoE streaming engine: the prompt reader, and the tier sizes that `fit_stream` picks. `false` streams the whole model file through the memory mapping, as before. |
| `localai_moe_prefetch` | model option, or `LLAMA_LOCALAI_MOE_PREFETCH` | `true`, `false` | auto | While one layer reads a prompt, read the experts of the next layer that it used most. `fit_stream` takes the 384 MiB it uses from the device tier. Auto reads ahead when the disk can do it in the time the layer computes; `false` reads each expert when the layer needs it. |
| `localai_moe_cache_preload` | model option, or `LLAMA_LOCALAI_MOE_CACHE_PRELOAD` | `true`, `false` | on | At load, one batch of 512 tokens counts the experts each layer uses and copies the most used ones into the device tier, so the first prompts find them there. About 3 s more load time; `false` leaves the device tier empty at load. |
| `localai_prompt_sweep` | model option, or `LLAMA_LOCALAI_PROMPT_SWEEP` | `true`, `false` | on | For DeepSeek V4.1 with a MoE cache: one call of the prompt reader takes 16384 tokens in the same micro-batches, so the layers that only the end of a call needs run once per call. On a DGX Spark a 123,000-token prompt went from 253 to 350 tokens per second, with the same output. While one request reads its prompt alone, a new request or a cancel waits for the call to end (about 47 s there); with several requests at work the calls stay short. `false` reads one micro-batch per call. |
| `LLAMA_LOCALAI_MOE_STREAM_DIRECT` | environment variable of the backend | `auto`, `on`, `off` | `auto` | How the prompt reader reads a streamed model. `auto` uses the page cache when the free memory holds the model file and direct I/O when it does not. `on` always uses direct I/O. `off` always uses the page cache. |
| `moe_cache_mib` | model option | MiB | unset | Size of the device tier. When it is unset, `gpu_layers` is on auto and `fit_stream` leaves experts in host memory, `fit_stream` reserves a cache of a quarter of the host weights, at most 4 GiB, in steps of 256 MiB. It halves the size, up to twice, when that does not fit, and reserves none when no size fits. A number sets the size. `0` is the same as unset on this path: only `fit_stream:off` stops the automatic cache. |
| `moe_cache_host_mib` | model option | MiB | set by `fit_stream` | Size of the host tier. When you set it, `fit_stream` does not size the tiers. The backend ignores it when there is no device tier (`moe_cache_mib` is 0) and the memory fit is off. |
| `moe_cache_cpu_share` | model option | 0 to 1 | `0` | Once the device tier is full, the share of cache misses that the CPU computes from the host experts, instead of uploading them to the GPU. It can help when the CPU reads the host experts faster than the GPU gets them: fast RAM, PCIe 4, or experts that are not pinned. It is not verified together with the host tier. |
| `no_host` | model option | `true`, `false` | `false` | Keep the weights in pageable memory, not in the pinned host buffer of the GPU. `fit_stream` sets it by itself when it streams the experts from the file, whatever this option says. |

To turn MoE streaming off for one model, add the option to the model YAML:

```yaml
options:
  - localai_moe_stream:false
```

To refuse a model that does not fit, instead of streaming it from the disk:

```yaml
options:
  - fit_stream:off
```

The other environment variables of the engine (`LLAMA_LOCALAI_MOE_STREAM_*`)
are for tests and tuning. See the patch notes of the backend
(`backend/cpp/llama-cpp/PATCHES.md`).

## Memory budget and fit_stream

`fit_stream` compares the memory that the model needs with the memory budget.
The budget is the available memory of the system and the memory limit of the
container, less 2 GiB. When the model needs more, `fit_stream` streams it.
With MoE streaming on, it then does these steps:

1. It keeps the experts in the model file.
2. When `moe_cache_mib` is unset, it reserves the device tier (see the table
   above) and fits the model again with that cache set, so the fit keeps fewer
   experts on the GPU to make room for it.
3. It turns the host tier on and sizes the tiers. The host tier goes on only
   with a GPU backend, a device tier, and no RPC device, draft model or MTP
   model.
4. It raises the prompt batch to 4096 tokens, never above the context size
   and never below the batch that is set.
5. When the tiers do not leave room for that batch, it makes the device tier
   smaller, and then the batch. A size that you set with `moe_cache_mib` does
   not change in these steps: only the batch gets smaller.

On Apple silicon the device tier can give up to 1 GiB before the batch gets
smaller, because there the batch counts more than the tier for prompts. On a
16 GB Mac mini this made prompts 1.55x to 1.6x faster (batch 2048 instead of
512) and generation 2% to 6% slower, with less memory. When the memory is so
low that the batch would still be 512, the tier keeps its size. Set
`LLAMA_LOCALAI_MOE_STREAM_UBATCH_FIRST=off` in the environment of the backend
to turn this off, or `on` to use it on other GPUs too.

The tier sizes depend on the kind of memory:

- **A GPU that shares the memory with the CPU** (NVIDIA DGX Spark, NVIDIA
  Jetson Thor, Apple silicon). One pool feeds both tiers, and the host tier
  holds a second copy of what the device tier holds. So the host tier gets the
  smallest size that one 32-token batch needs, and the device tier gets the
  rest of the budget. The weights that are not experts stay in the mapped
  file, and only the host tier is pinned.
- **A GPU with its own memory.** The host tier gets the RAM that is left, up
  to all the experts, and the device tier gets the GPU memory that is left.
  The weights in host memory load as before, and the RAM check counts them.
  This case is not measured on a discrete GPU.

When `fit_stream` streams a model on Linux, the prompt reader chooses between
the page cache and direct I/O once per model file, at its first large read.
It uses the page cache when the free memory can hold the model file, the files
it already read through the page cache, and 4 GiB more. The memory budget of
`fit_stream` does not count the page cache, because the kernel can take it
back. Otherwise it uses direct I/O, so it does not fill the page cache. On
macOS it always uses direct I/O, because it has no figure for the free memory.
`LLAMA_LOCALAI_MOE_STREAM_DIRECT` sets the choice by hand. The backend log
gives the choice in a `localai_moe_stream: reading` line.

The prompt reader takes only the experts that are in the model file, which
needs the host tier. Every other upload to the device tier goes through the
reader of llama.cpp itself (`moe_cache_reader`). That reader has its own rule:
it uses 8 threads and direct I/O when the experts that are mapped and not
pinned are more than 1.2 times the available memory. This rule is separate
from the page cache rule above. `LLAMA_MOE_CACHE_DIRECT_IO` forces it, and
LocalAI has no model option for it.

On a DGX Spark with a 47 GB model, a 24 GiB budget and about 90 GiB free, the
page cache made the first prompts 1.4x to 1.5x faster than direct I/O, and
1.6x to 2.4x faster when the model was already in the page cache. With 12 GiB
free, direct I/O was faster.

After a load, [`GET /system`]({{%relref "/reference/system-info#memory-fit" %}})
shows the decision of the fit. `moe_cache_host_mib` and `n_ubatch` show the
host tier and the prompt batch that it picked.

## Measured results

The model is a 47 GB MoE model (IQ3_XXS). On the Mac mini it is a 66 GB
version of the same model (Q2_0). The table shows prompt processing speed in
tokens per second for a 6000-token document and a 4000-token prompt, as the
median of 3 runs. The tiers are set by hand: a 12 GiB device tier and a 1 GiB
host tier (4 GiB device tier on the Mac mini). The page cache holds the model
file, except in the direct I/O column.

| Hardware | Experts on the CPU, from the mapped file | Streaming, engine off | Streaming, engine on | Engine on, direct I/O |
|---|---|---|---|---|
| NVIDIA DGX Spark (GB10) | 495 / 476 | 159 / 333 | 805 / 819 | 450 / 478 |
| NVIDIA Jetson AGX Thor | 227 / 218 | 261 / 344 | 519 / 528 | 333 / 346 |
| Apple Mac mini, M4, 16 GB | - | 6.2 / 6.2 | 74.7 / 67.3 | - |

The streaming columns use a prompt batch of 4096 tokens. On the Mac mini, the
"engine off" figure is the earlier streaming setup with a batch of 512 tokens.

- With the engine on and off, the model gives the same text.
- The engine does not change the speed of generation: 21.6 to 23.5 tokens per
  second on the DGX Spark.
- The direct I/O column reads past the page cache. It shows the speed from a
  disk that does not have the model in the page cache.

When `fit_stream` picks the tiers by itself under a small budget, the tiers can
be smaller than in this table, and the speed is lower.

The read-ahead of the next layer (`localai_moe_prefetch`) adds to this. On the
Mac mini, with the same memory and a prompt batch of 1024 tokens, prompts ran
at 71.0 / 70.6 tokens per second with it (a 3712 MiB device tier and 384 MiB
for the read-ahead) and at 61.8 / 58.6 without it (a 4096 MiB device tier).
With a prompt batch of 4096 tokens: 83.8 / 83.9 against 76.0 / 74.2. With
direct I/O it was 1.09x to 1.10x faster on the DGX Spark and 1.14x to 1.19x
on the Jetson AGX Thor, and 1.11x to 1.16x under `fit_stream` with a 24 GiB
budget on both. With the model in the page cache it was 0.99x to 1.06x.
Generation ran within 2% of the speed without it, and the text was the same.

The device tier starts empty, so without a fill the first short prompts read
almost every expert they use from the model file. The fill at load
(`localai_moe_cache_preload`) puts the experts that one batch of 512 tokens
uses most into the device tier. On the DGX Spark, under `fit_stream` with a
31 GiB budget and the model in the page cache, the first short prompt answered
in 0.72 s instead of 2.15 s, and the first 6000-token prompt in 6.6 s instead
of 7.8 s. The load took 3 s longer. Later prompts and generation did not
change, and the text was the same.

Under `fit_stream` the read-ahead does not add memory: the 384 MiB come out
of the device tier. On the DGX Spark and the Thor they are pinned host
memory, so the process RSS grows by 0.4 GiB while the GPU memory drops by the
same amount. With a size set by hand (`moe_cache_mib`), the 384 MiB come on top,
and `fit_stream` turns the read-ahead off when they do not fit.

## Limits

- MoE streaming needs a GPU. On a host without a GPU, `fit_stream` streams the
  whole model file through the memory mapping.
- `fit_stream` does not turn on the host tier for a model with an RPC
  device, a draft model or MTP. Such a model streams through the memory
  mapping.
- Generation reads the missing experts when it needs them, and waits for the
  read. Only prompts read the experts of the next layer ahead, and only the
  ones that the layer used most in earlier prompt batches: the router of the
  next layer has not run yet.
- An expert can be in the host tier and the device tier at the same time.
- The Metal backend uses the same code as the other GPUs. It has no special
  read path.
- The speed depends on the disk. Use a fast local NVMe disk. A network disk is
  much slower.
