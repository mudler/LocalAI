+++
title = "Serving models with llama.cpp"
description = "Keep concurrent chats responsive, reuse long prompts after a reload and stream expert weights from disk."
weight = 25
devbuild = "feature"
+++

## Keep replies streaming when a long prompt arrives

Suppose one user submits a long document while others are already receiving replies. LocalAI’s `llama-cpp` backend limits how much of the document it processes between batches of output tokens. This helps keep the gap between tokens short for the chats already in progress.

With [paged serving]({{% relref "/models/capabilities/text/text-generation#paged-serving" %}}), concurrent requests share a pool of memory for the model’s key and value (KV) cache. New requests wait until there’s room. If the pool fills during generation, the backend can pause a request and rebuild its state later. The paused request takes extra time to resume, but the others can keep generating without the entire batch failing. Paged serving is on by default for compatible configurations.

## Ask several questions about the same document

Put the document before each question so the prompts start with the same tokens. The [disk prompt cache]({{% relref "/models/disk-prompt-cache" %}}) can restore the model’s state for that shared prefix even after the model unloads and reloads. On a cache hit, the model skips the work of processing the shared prefix again, which can shorten the wait for the first token.

By default, the backend considers saving prompts of at least 1,024 tokens once it has seen the prefix in two requests. It needs writable local storage and skips a restore if it expects recomputing the prefix to be faster. Cache files contain readable prompt tokens. Zero-retention requests stay out of the disk cache.

## Run a mixture-of-experts model larger than memory

A mixture-of-experts (MoE) model uses only some of its experts for each token. On a supported GPU, [MoE streaming]({{% relref "/models/moe-streaming" %}}) lets you keep the expert weights in the model file on an SSD. The backend reads the experts it needs and caches them in RAM and GPU memory.

With `fit_stream` set to its default of `auto`, the backend selects streaming when the model exceeds the memory budget. If the model fits, it can stay in memory. When an expert is missing from both caches, the GPU may have to wait for the SSD, so disk speed matters.

For the implementation details behind these features, see the [llama.cpp backend notes (PATCHES.md)](https://github.com/mudler/LocalAI/blob/master/backend/cpp/llama-cpp/PATCHES.md).
