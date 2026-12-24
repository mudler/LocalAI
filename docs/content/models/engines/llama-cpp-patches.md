+++
disableToc = false
title = "Serving models with llama.cpp"
description = "Keep concurrent chats responsive, reuse long prompts after a reload and stream expert weights from disk."
keywords = ["llama.cpp", "paged serving", "prompt cache", "moe streaming", "patches", "kv cache"]
weight = 25
devbuild = "feature"
+++

The `llama-cpp` backend builds a pinned llama.cpp commit and applies the patch series in `backend/cpp/llama-cpp/patches/` before it compiles (`prepare.sh` does this). Three of those features change how you serve models. This page shows when to use each one.

| You want to | Feature | On by default | Details |
|---|---|---|---|
| Keep replies streaming while someone submits a long prompt | Paged serving and the prefill budget | Yes | [Keep replies streaming](#keep-replies-streaming-when-a-long-prompt-arrives) |
| Ask several questions about the same long document | Disk prompt cache | Yes, when the backend has a writable local directory | [Ask several questions](#ask-several-questions-about-the-same-document) |
| Run a mixture-of-experts model that is larger than memory | MoE streaming | Yes, but it only runs when the model does not fit | [Run a mixture-of-experts model](#run-a-mixture-of-experts-model-larger-than-memory) |

## Keep replies streaming when a long prompt arrives

Suppose one user submits a long document while others are already receiving replies. The `llama-cpp` backend limits how much of the document it reads between batches of output tokens, so the gap between tokens stays short for the chats in progress.

With [paged serving]({{% relref "/models/capabilities/text/text-generation#paged-serving" %}}), concurrent requests share a pool of memory for the model's key and value (KV) cache:

- New requests wait until the pool has room.
- If the pool fills during generation, the backend pauses a request and rebuilds its state later.
- The paused request takes longer to finish, but the other requests keep generating and the batch does not fail.

Paged serving is on by default.

### Settings

Set these as model options. The [text generation page]({{% relref "/models/capabilities/text/text-generation" %}}) lists every paged serving option.

| Option | Default | What it does |
|---|---|---|
| `paged_kv` | `true` | Turns paged serving on or off. |
| `prefill_budget` | `auto` with paged serving | Prompt tokens read per step while other requests generate. `0` turns it off. |
| `prefill_long` | `1024` | Only prompts longer than this many tokens are held back by the budget. |
| `paged_preempt` | `true` | Pauses a request when the pool runs out and resumes it later. |

**Tip:** if nobody chats while long prompts are read and you only care about throughput, set `prefill_budget:0`.

## Ask several questions about the same document

Put the document before each question, so the prompts start with the same tokens. The [disk prompt cache]({{% relref "/models/disk-prompt-cache" %}}) can then restore the model's state for that shared start, even after the model unloads and reloads. On a cache hit the model skips the work of reading the shared start again, which can shorten the wait for the first token.

The backend writes a prompt to disk only when all of these are true:

- The prompt has at least 1,024 tokens.
- The backend has seen the start of the prompt in at least two requests.
- The request may keep content. Zero-retention requests stay out of the disk cache.
- The disk has room.

The backend needs a writable local directory. It skips a restore when it expects that computing the prompt again is faster than reading it from disk.

**Note:** cache files contain readable prompt tokens. Each user has a separate cache unless you turn on the shared cache. See [Isolation per user]({{% relref "/models/disk-prompt-cache#isolation-per-user" %}}).

## Run a mixture-of-experts model larger than memory

A mixture-of-experts (MoE) model uses only some of its experts for each token. On a supported GPU, [MoE streaming]({{% relref "/models/moe-streaming" %}}) lets you keep the expert weights in the model file on an SSD. The backend reads the experts it needs and caches them in RAM and in GPU memory.

With `fit_stream` set to its default of `auto`:

- The backend streams the experts when the model exceeds the memory budget.
- A model that fits stays in memory.

When an expert is in neither cache, the GPU may wait for the SSD, so disk speed matters.

## How the features map to patches

| Feature | Patches |
|---|---|
| Paged serving, prefill budget, admission order | `0002-paged-serving`, `0004-paged-admission-order` |
| Disk prompt cache | `0007-prompt-cache-disk-localai` (on top of the disk cache in llama.cpp), `0100-prompt-cache-disk-async-read` |
| MoE streaming and `fit_stream` | `0061-fit-auto`, `0080-moe-cache-disk-host` to `0084-moe-stream-prompt-prefetch`, and the later MoE streaming patches |

## Upgrading the pinned llama.cpp commit

`prepare.sh` applies every `patches/*.patch` file to the llama.cpp checkout, in name order. A patch that does not apply stops the build, so a version bump fails on its pull request. When you change `LLAMA_VERSION` in the backend `Makefile`:

1. Rebuild the backend and fix any patch that no longer applies.
2. Drop a backported patch once the new pin contains its upstream pull request.
3. Read the rules section of each changed patch in `PATCHES.md`.

For the full patch list, the runtime switches and the rules for each patch, see the [llama.cpp patch notes (PATCHES.md)](https://github.com/mudler/LocalAI/blob/master/backend/cpp/llama-cpp/PATCHES.md).
