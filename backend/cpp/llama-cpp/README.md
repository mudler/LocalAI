<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="logo/oh-my-llama-cpp-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="logo/oh-my-llama-cpp-light.svg">
    <img alt="oh-my-llama.cpp" src="logo/oh-my-llama-cpp-light.svg" width="480">
  </picture>
</h1>

oh-my-llama.cpp is the llama.cpp backend of [LocalAI](https://github.com/mudler/LocalAI). It is [llama.cpp](https://github.com/ggml-org/llama.cpp) with a set of patches that make it faster and better at serving models. Its backend id stays `llama-cpp`.

The patches stay close to upstream. The build takes one pinned llama.cpp commit (`LLAMA_VERSION` in the [Makefile](Makefile)), applies the patches in order, and stops if one does not apply. LocalAI moves the pin forward as llama.cpp moves.

llama.cpp is the base, and it does the heavy lifting of running models. On top of it, a large part of the work here is LocalAI's own: kernels for CUDA, ROCm, Metal and CPU, changes to serving, memory and caching, and a [ggml extension](ggml-ext/README.md). The rest are backports of upstream pull requests that the pinned commit does not contain yet, and ideas or ports from other projects. Each backport names its authors in the patch header. [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) credits the other projects.

## What you get

Most speed changes apply to particular hardware and model types. Do not expect every item on every machine.

**Faster prompt processing**

- Faster kernels for long prompts, mostly on NVIDIA GPUs, with some for AMD.
- Longer prompt chunks in some setups, so that a MoE model reads its expert weights fewer times.

**Faster generation**

- Faster single-token kernels, including for mixture-of-experts (MoE) models.
- Drafting from the text itself when a model has no draft model and no MTP head. The model checks every drafted token, so the output is the same. On an NVIDIA GB10 with Qwen3-8B and one stream, answers that repeat their input (code edits, quotes) ran 2.7x to 5.4x faster. Other text ran within 1% of the speed without drafting.

**Serving many users**

- Paged serving: requests share one pool of KV cache memory. A new request waits for room, and a full pool pauses a request instead of failing the batch.
- A prefill budget that limits how much of a long prompt is read between output tokens, so other chats keep streaming.

**Models bigger than memory**

- MoE streaming: the expert weights stay in the model file, and the backend reads the ones that the router selects. It needs a GPU, and it runs only when the model does not fit. Disk speed matters.

**Prompt cache**

- A disk prompt cache that survives a model reload, so a long shared document is not always read again. The cache files contain readable prompt tokens. See [Disk prompt cache](../../../docs/content/models/disk-prompt-cache.md).
- A RAM prompt cache that is sized from the free memory after the model loads.

**Fitting the model**

- An extended memory fit that decides what goes to GPU memory, RAM and disk, and reports what it decided.

**Other**

- Tool-call grammars can run on llguidance.
- Support for some model formats ahead of upstream, such as the ternary weights of the Bonsai models.

**Hardware.** llama.cpp's backends stay available. LocalAI's own speed work is mostly on CUDA, measured on machines such as the NVIDIA GB10 and Jetson Thor. There are also patches for AMD ROCm (including RDNA3.5), Apple Metal, and x86 and Arm CPUs.

For usage, see [Serving models with llama.cpp](../../../docs/content/models/engines/llama-cpp-patches.md) and [MoE streaming](../../../docs/content/models/moe-streaming.md).

## Defaults, Maximum, and turning things off

Each speed switch has one of three defaults:

- **On**: the patch runs wherever its code applies.
- **Automatic**: the patch runs only on the hardware or model types where it measured faster.
- **Off**: you turn it on yourself.

In the model editor, the **Faster prompts** and **Faster replies** rows have three levels:

| Level | Effect |
|---|---|
| **Off** | Every switch of the row is off. |
| **Automatic** | Each switch follows its own default. This is what you get if you set nothing. |
| **Maximum** | Also turns on steps that change the output slightly. The row shows what was measured. |

Exact output is not the line between Automatic and Maximum. Some switches that are on or automatic can also change the last bits of a result. The editor tags each switch **Exact output** or **Changes output**.

To turn off one switch, set its option in the model file:

```yaml
options:
  - localai_ngram_auto:false
```

Each switch also has an `LLAMA_LOCALAI_*` environment variable, which takes precedence over the model option. **Use plain upstream llama.cpp** in the editor sets every speed row to Off. It does not remove the patches from the build, and not every patch has a switch. Features such as paged serving (`paged_kv`), streaming (`fit_stream`), and the prompt cache (`cache_ram`) have their own options.

The full list is in [LocalAI speed patches](../../../docs/content/models/engine-settings.md#localai-speed-patches).

## Why the patches exist

llama.cpp is a great project. It [accepts AI-assisted code](https://github.com/ggml-org/llama.cpp/blob/master/AGENTS.md), and it holds the contributor responsible for every line. It asks contributors to disclose AI use, to keep pull requests small, and to defend the design without the assistant. Maintainers review each change. See also its [contributing guide](https://github.com/ggml-org/llama.cpp/blob/master/CONTRIBUTING.md). That care is a good thing, and it takes time.

Much of the work in this directory is developed with AI assistance, and it has not had upstream review. Carrying it here as patches lets us test it on real models and hardware first. You can try changes that upstream does not have. Steps that trade exact output for speed wait behind **Maximum** or a switch of their own.

What proves to work is a candidate for upstream, sent by a person who has reviewed it and follows upstream's rules.

## Our patches and our ggml extension

Most patches are our own: CUDA, ROCm, Metal and CPU kernels, server changes, and serving policies. The others are backports and ports. [PATCHES.md](PATCHES.md) describes each patch, its switch, and its limits.

Newer fused operations are not patches. They live as separate source files in [ggml-ext/](ggml-ext/README.md). A short list of hook lines connects them to llama.cpp, and a script checks that each line is still in the right place. When the extension does not take a node, the model builds the normal upstream graph.

## Next: a model-specific prefill path

**This is at design stage. Nothing is built.**

Today, each patch or fused operation speeds up one step of the generic ggml graph. That approach has a ceiling. The design plans the prompt pass at layer level, on top of the extension:

- The whole prompt chunk goes through the experts in one pass, so their weights are read once.
- The normal graph stays for token generation, and as the fallback.
- Work starts with Qwen4, then NemoChonk, then DeepSeek.
- Each stage has its own switch and a quality check.
- A stage must not make any case slower than stock llama.cpp.

As the path lands, it is meant to replace the older per-operation patches. That also makes it cheaper to follow upstream.

## Build

From the root of the LocalAI repository:

```sh
make backends/llama-cpp
```

To use the backend without building it, see [Backends](../../../docs/content/models/backends.md).
