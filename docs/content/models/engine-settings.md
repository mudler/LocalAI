+++
disableToc = false
title = "Engine runtime settings"
weight = 95
description = "Runtime settings of an inference engine on a model: how LocalAI maps them to YAML keys, how an engine registers, how to add one, and the llama.cpp settings."
keywords = ["engine settings", "runtime tuning", "llama.cpp", "llama-server", "options", "ngl", "flash attention", "kv cache", "override tensor", "moe"]
+++

An inference engine has its own runtime settings: the context size, the GPU
offload, the KV cache type, and many more. LocalAI keeps them in the model's
YAML file, as YAML keys or as entries of the `options` list. The model editor
has a **Runtime tuning** section that shows the settings of the model's engine
as fields, so you do not have to know which key or option holds each one.

This page explains how the settings are described, how an engine registers,
and how to add an engine. Then it lists the settings of llama.cpp, the first
engine.

## How it works

Each engine is one description in Go, in the package `pkg/enginesettings`. The
description is the only place that knows the settings of the engine. The model
editor, the API and the LocalAI Assistant read it, so they always agree.

An engine description has these parts:

| Part | What it is |
|---|---|
| ID and name | A stable id, for example `llama-cpp`, used in the API routes, and a display name, for example `llama.cpp`. |
| Backends | The model backend names the engine serves: exact names, families (a name and its hardware builds, such as `cuda12-llama-cpp`), names to exclude, and whether a model with no backend uses this engine. |
| Flag table | One row per setting: a key, where the value goes (a YAML key or an `options` entry), the option name and its aliases, the command-line spellings, the type, the allowed values, the limits, the default, a doc line and the editor group. A string setting that otherwise takes a whole number can list named values (`named`, for example `auto` and `0` shown as Off): the editor shows them as choices next to a Fixed choice with a number box. Optional: `Env`, the environment variable the backend sets from a LocalAI-only option, and `Hardware`, the hardware the setting changes (the editor shows it as a tag beside the label). |
| Groups | The editor sections, in the order the editor draws them. |
| Combined controls | Optional. One control that writes several settings, such as a load mode that writes `mmap`, `mmlock` and `direct_io`. |
| Presets | Optional. Whole-setup starting points. A preset marked as a profile is one of a set of exclusive setups over the same keys; the editor shows the profiles of each `Set` as one choice and reads the current one back from the file. A profile of the `drafting` set names a
drafting mode (`DraftMode`), which the editor writes through the `drafting`
capability before the settings. A profile can give other values per memory kind (`Memory`: unified, discrete, system), with a floor on the memory size and `Tight` values for when the estimate does not fit. A `null` value in a preset unsets the key. A profile can also remove `options` entries that another part of LocalAI writes (`Clears`, names from `ReservedOptions`); it is current only while none of them is in the file. |
| Memory | Optional. What each memory kind means, the kind to assume when the host is unknown, the share of memory an estimate may take, and advice for a control per kind (for example the load mode on unified memory). |
| Estimate | Optional. Maps the fields of `POST /api/models/vram-estimate` (`context_size`, `gpu_layers`, `cache_type_k`, `cache_type_v`, `batch`, `ubatch`) to flag keys, so the editor can show what a setup costs in memory. |
| Capabilities | Optional features. `command-line`: the engine reads a pasted command and writes the command of a config. `tensor-placement`: the engine builds and reads an `options` entry that keeps MoE expert tensors on the CPU. `drafting`: the engine describes its speculative decoding as a few modes, each with the drafting kinds it reads back, the fields it shows and the values it writes, plus an optional draft length choice (`Length`) drawn under every mode except Off: an enum setting, its value for automatic and for off, and an older bool setting that it replaces. |

The editor draws the fields, groups, combined controls and presets from the
schema of the engine. It shows the command preview and the paste box only for
an engine with `command-line`, the placement control only for an engine
with `tensor-placement`, and the Drafting section only for an engine with
`drafting`. The editor has no code for a specific engine.

The editor finds the engine of a model from its `backend` key, with
`GET /api/engines?backend=<name>`. A model whose backend no engine serves has
no **Runtime tuning** section. You can still set every option in the YAML tab.

## Add an engine

To add the runtime settings of another engine:

1. Create a package under `pkg/enginesettings/`, for example
   `pkg/enginesettings/myengine`, with a function `Engine()` that returns an
   `*enginesettings.Engine`.
2. Set the id, the display name and the `Backends` match. Use the backend names
   of the gallery.
3. Write the flag table. Each row needs a unique key, a target (`config` with a
   YAML path, or `option` with an option name), a type, a doc line and a group
   from the `Groups` list. Add the command-line spellings if the engine has a
   command line.
4. Optional: add combined controls, presets and `ReservedOptions` (option names
   that another part of LocalAI writes).
5. Optional: set `Command` for the `command-line` capability. Give the binary
   name, the flags that LocalAI sets itself (`Ignored`), and handlers for flags
   that do not map to one key (`Special`).
6. Optional: set `Placement` for the `tensor-placement` capability.
7. Register the engine in `pkg/enginesettings/builtin`. The registry validates
   the description at start-up, so a broken table fails early.
8. Write Ginkgo tests for the table: parse and build round trips, the backend
   match, and the presets.
9. Add translations for new group, field, preset and profile labels under
   `engineSettings` in the `modelEditor` namespace of the React UI (profiles
   go under `engineSettings.profiles`, with an optional `note`, `bestFor`,
   `short` for the label of the choice, and `memory.<kind>` for the note of a
   memory kind; memory kinds and advice go under `engineSettings.memory`).
   A translated field hint goes under `engineSettings.fieldHints`, and a line
   under a group title under `engineSettings.groupLeads`. Without a
   translation, the editor shows the name or the English text of the schema.
10. Document the settings in a section of this page.

Other engines, such as vLLM, can be added this way. Today only llama.cpp is
registered.

## llama.cpp

The engine id is `llama-cpp`. It serves the `llama-cpp` backend, every
hardware build of it, and models with no backend. It has the `command-line`
and `tensor-placement` capabilities. A model that uses it runs `llama-server`
settings that you write in its YAML file.

### Where each flag goes

| `llama-server` flag | Model YAML |
|---|---|
| `-m`, `--model` | `parameters.model` |
| `-c`, `--ctx-size` | `context_size` |
| `-ngl`, `--gpu-layers` | `gpu_layers` |
| `-t`, `--threads` | `threads` |
| `-b`, `--batch-size` | `parameters.batch` |
| `-fa`, `--flash-attn on\|off\|auto` | `flash_attention` |
| `-ctk`, `--cache-type-k` | `cache_type_k` |
| `-ctv`, `--cache-type-v` | `cache_type_v` |
| `--mmap`, `--no-mmap`, `--mlock` | `mmap`, `mmlock` |
| `--temp`, `--top-p`, `--top-k`, `--min-p` | `parameters.temperature`, `parameters.top_p`, `parameters.top_k`, `parameters.min_p` |
| `--jinja`, `--no-jinja` | `options: [use_jinja:true]` |
| `-np`, `--parallel` | `options: [parallel:N]` |
| `-ub`, `--ubatch-size` | `options: [ubatch:N]` |
| `-tb`, `--threads-batch` | `options: [threads_batch:N]` |
| `-fit on\|off` | `options: [fit:off]` |
| `--no-op-offload` | `options: [no_op_offload]` |
| `-dio`, `--direct-io` | `options: [direct_io:true]` |
| `-ot`, `--override-tensor` | `options: ['-ot:<pattern>=<buffer>']` |

Some settings are read by the llama.cpp backend of LocalAI and have no
`llama-server` flag. The flag table marks them as LocalAI only: they have a
field, but no command-line spelling, and the command preview leaves them out
with a warning.

| Setting | Model YAML |
|---|---|
| Paged serving | `options: [paged_kv:true]` (also read as `paged_serving`) |
| Pause on a full cache | `options: [paged_preempt:false]` |
| Keep other chats responsive while long prompts are read | Default (no entry), On or Off: `options: [prefill_budget:auto]` or `prefill_budget:0`. While it is on, the tokens per step box writes `prefill_budget:N` (also read as `max_prefill_tokens`) |
| KV pool tokens | `options: [kv_pool_tokens:N]` |
| Output reserve | `options: [kv_output_reserve:N]` (default 256) |
| GPU sampling | no entry (default), `options: [backend_sampling:off]`, `backend_sampling:auto` or `backend_sampling:on` |
| GPU sampling minimum slots | `options: [backend_sampling_min_slots:N]` (default 16) |
| GPU sampling, most slots for a greedy request | `options: [backend_sampling_greedy_max_slots:N]` (default 8) |
| Grammar engine | `options: [grammar_engine:auto]`, `gbnf` or `llguidance` (default auto; `llguidance` also covers the tool-call grammars of the chat template) |
| Recurrent state snapshots | `options: [n_rs_seq:N]` (also read as `rs_seq`) |
| Disk streaming | `options: [fit_stream:off]` (`auto`, `on` or `off`; the default is `auto`, and the default of the whole instance is the environment variable `LOCALAI_FIT_STREAM`) |

A backend build without these features ignores the options.

**Bundled engram placement.** With automatic memory fitting and `fit_stream:auto`, the llama.cpp backend checks the bundled `per_layer_token_embd.weight` across the GGUF shards before loading weights. The loader must mark the table for lazy reading; a tensor name alone is not enough. This includes Qwen4, DeepSeek 4.1, Gemma 4 and HY-V4-Flash models with a per-layer table. If keeping the table resident is the only obstacle at the requested context, the loader can map it on the CPU and read rows on demand. The log gives the stored table size in bytes and distinguishes `file-backed` (a fit intervention) from `loader-default`: upstream lazy mode already maps marked tables larger than 4 GiB on supported systems, even with ample memory.

This policy uses the existing host reserve (2 GiB), cgroup-v2 headroom where available, and the per-device fit targets. It is not a hard RAM cap: the OS decides which mapped pages stay resident. A draft model or MTP context is counted with the target, and so is a device that reports no mmap support (an integrated GPU): the table sits in a CPU buffer, so the device capability does not matter. Missing estimates, an explicit replacement shard, a matching placement rule, or incompatible load settings leave the existing fit path in control. A matching GPU placement rule takes precedence even when upstream lazy mode would normally map the table on CPU. An explicit CPU placement can still use lazy mmap. No different quantization or separate table file is needed.

**GPU sampling** is one choice in the Speed group:

| Choice | Model YAML | What it does |
|---|---|---|
| **Default** | no entry | A greedy request (temperature 0, or top-k 1) with no grammar, logit bias, penalty or reasoning budget is sampled on the GPU while at most 8 requests run, on a unified-memory GPU (GB10, Thor). Every other request, and every request on a discrete GPU, is sampled on the CPU. |
| **Off** | `backend_sampling:off` | Tokens are always sampled on the CPU. |
| **Auto** | `backend_sampling:auto` | Use GPU sampling when the model runs on a GPU with several parallel requests and the request does not need grammar or logprobs. |
| **On** | `backend_sampling:on` | Sample tokens on the GPU. Faster with many parallel requests. Turned off automatically for requests that use a grammar, a reasoning budget or logprobs. |

Any other flag works too. Write it in `options` with a leading dash and put a
colon between the flag and its value, for example `--rope-freq-base:10000`.
LocalAI passes the entry to the `llama-server` parser as it is.

Sampling values go in `parameters`, not in raw flags. A request that sets its
own `temperature`, `top_p`, `top_k` or `min_p` replaces the value of a raw flag.

#### Load mode

`--load-mode` is a combination of three settings. LocalAI derives it:

| `--load-mode` | Model YAML |
|---|---|
| `none` | `mmap: false` (with no `mmlock` and no `direct_io`) |
| `mmap` | `mmap: true` |
| `mlock` | `mmap: false` and `mmlock: true` |
| `mmap_mlock` | `mmap: true` and `mmlock: true` |
| `direct_io` | `options: [direct_io:true]` |

`--load-mode auto` has no LocalAI equivalent. The paste flow leaves the keys
unset and shows a warning.

### Example

This command:

```bash
llama-server -m Inkling-2-Mini-UD-Q3_K_XL.gguf --jinja --ctx-size 18000 --parallel 1 \
  --cache-type-k q8_0 --cache-type-v q8_0 --temp 1.0 --top-p 1.0 --top-k 0 --min-p 0.0 \
  -ub 64 -ngl 99 -fit off -fa on -t 6 -tb 12 --no-op-offload --load-mode none \
  -ot "blk\.([0-6]|1[89]|2[0-3])\.ffn_.*_exps.*=CPU"
```

is this model file:

```yaml
name: inkling-2-mini
backend: llama-cpp
parameters:
  model: Inkling-2-Mini-UD-Q3_K_XL.gguf
  temperature: 1.0
  top_p: 1.0
  top_k: 0
  min_p: 0.0
context_size: 18000
threads: 6
gpu_layers: 99
flash_attention: "on"
cache_type_k: q8_0
cache_type_v: q8_0
mmap: false
options:
  - use_jinja:true
  - parallel:1
  - ubatch:64
  - threads_batch:12
  - fit:off
  - no_op_offload
  - '-ot:blk\.([0-6]|1[89]|2[0-3])\.ffn_.*_exps.*=CPU'
```

### The Runtime tuning section

Open a model in the model editor (**Models**, then **Edit** on the model). When
the model's backend is `llama-cpp` (or a build of it, or no backend at all),
the **Interactive** tab has a **Runtime tuning** section with the badge
`llama.cpp`. When Runtime tuning provides context size and GPU layers, edit
them there. The VRAM estimate appears beside context size when available.
If the engine schema fails to load, the standard fields remain available.

- **Context size.** The first control of the section. Press a preset (**2K** to
  **1M**) or type a number of tokens in the box. **Default** removes
  `context_size` from the file, so LocalAI chooses the size.

- **Quick setup.** Choices at the top of the section: the **Behavior**
  (Balanced, Speedy, Long contexts, Many chats or **Custom**, see
  [Behavior](#behavior)), the **Placement**
  (**Auto (recommended)** or **Custom**), the **Batch** (Balanced, Long prompts
  or **Custom**), the **Concurrency** (Default, 2, 4, 8, 16, 32+ streams or
  **Custom**), the **Prompt cache** (Off, Automatic, Large or **Custom**) and
  the **Speed** rows (see [Speed rows](#speed-rows)), with the
  **Drafting** (Off, Automatic, Chat, Code or MTP, see
  [Drafting setups](#drafting-setups)) under **Faster replies**. The chosen setup has one line that says what it is for.
  **Custom** under **Concurrency** shows a box for the number of slots: a whole
  number from 1 to 256, applied with Enter or when the box loses focus, undone
  with Escape. Another number is never changed to fit; the box says why it is
  refused. The values written are those of the largest choice at or below the
  number (the slots, paged serving, and GPU sampling and no drafting from 16
  slots), with the number as the slots. A file with 2, 4, 8, 16 or 32 slots and
  the values of that choice shows the choice; any other number shows **Custom**
  with the number, and no slots at all is **Default**. **Default** already
  picks 2 slots on a GPU with 4 to 8 GiB and 4 slots on one with 8 to 32 GiB;
  the 2 and 4 choices also turn paged serving on.
  Each other setup shows how much more (+) or less (−) memory it needs than
  the current values; a setup with about the same memory shows no figure. The
  figure is an estimate of the KV cache and the compute buffers, beside the
  weights, from the model file. **Memory now** shows the current KV cache and
  compute buffer sizes. **Compare setups** opens a table with what each setup
  changes and who it suits. Nothing changes until you pick a setup.

  ![The Quick setup on a discrete 24 GB GPU: Balanced and 16 streams are chosen; Long prompts shows +256 MB and 32+ streams −960 MB, for its 8-bit KV cache.](../../images/engine-settings/quick-setup.png)

  **Memory type.** The values of a setup depend on how the GPU reaches its
  memory. LocalAI detects it and says so in one line next to the Quick setup
  title, and you can pick another type in the list next to it (the browser
  keeps your choice):

  - **Unified memory**: the GPU shares the system memory. DGX Spark (GB10),
    Jetson and Thor, Apple silicon, AMD APUs such as Strix Halo, and Intel
    integrated GPUs. More slots fit. The prompt cache and the context
    checkpoints use the same memory as the model.
  - **Discrete GPU**: the GPU has its own memory. The slots are capped by the
    VRAM estimate, 32 streams use an 8-bit KV cache, and the prompt cache stays
    in system memory.
  - **No GPU**: the model runs on the CPU. The caches are kept small, and
    32 streams are not offered.

  LocalAI reads the type from the GPU it detects: the name (GB10, Thor, Orin,
  Radeon 8060S, an Intel iGPU and so on), the driver (an AMD APU whose GTT
  pool is much larger than its memory carve-out), or an L4T install. A discrete
  GPU wins over an integrated one. In distributed mode the models run on the
  worker nodes, so the editor reads nothing of the server you are connected
  to: no type, no memory size and no system memory. The discrete rules apply
  and no size is checked; pick the type of the nodes in the list. When nothing
  is detected, the discrete rules apply too.

  | Setup | Unified memory | Discrete GPU | No GPU |
  |---|---|---|---|
  | **Auto (recommended)** | Removes `gpu_layers`, the tensor placement (`-ot` and its other names), `n_cpu_ffn`, `moe_cache_cpu_share`, `moe_cache_host_mib`, `fit`, and the MoE entries of the Placement section (`cpu_moe`, `n_cpu_moe`, `moe_cache_mib`). llama.cpp's fitting then decides, when the model loads, how many layers go to the GPU and which MoE experts stay in system memory. | Same. | Same. |
  | **Balanced** | Removes `parameters.batch` and `ubatch`. | Same. | Same. |
  | **Long prompts** | `parameters.batch: 2048`, `ubatch:2048`. | `parameters.batch: 2048`, `ubatch:1024` (the compute buffer must fit one card). | `parameters.batch: 2048`, `ubatch:512`. |
  | **Default** | Removes `parallel`, `paged_kv`, `paged_preempt`, and what a stream setup wrote. | Same. | Same. |
  | **2 streams** | `parallel:2`, `paged_kv:true`, `paged_preempt:true`. From 16 GB. | `parallel:2`, `paged_kv:true`, `paged_preempt:true`. From 8 GB. | As unified memory. From 16 GB. |
  | **4 streams** | `parallel:4`, `paged_kv:true`, `paged_preempt:true`. From 16 GB. | `parallel:4`, `paged_kv:true`, `paged_preempt:true`. From 8 GB. | As unified memory. From 16 GB. |
  | **8 streams** | `parallel:8`, `paged_kv:true`, `paged_preempt:true`. From 16 GB. | `parallel:8`, `paged_kv:true`, `paged_preempt:true`. From 8 GB. | As unified memory. From 16 GB. |
  | **16 streams** | 8 streams with `parallel:16`, `backend_sampling:on`, `spec_type:none` and no draft model. From 16 GB. | Same. From 8 GB. | As unified memory, without GPU sampling. From 16 GB. |
  | **32+ streams** | `parallel:32`, `backend_sampling:on`, drafting off, f16 KV cache; `cache_type_k`/`cache_type_v: q8_0` and flash attention only when the f16 cache does not fit. From 16 GB. | `parallel:32`, `backend_sampling:on`, drafting off, `q8_0` K and V cache, flash attention on. From 8 GB. | Not offered. |
| **Prompt cache: Off** | `cache_ram:0`: no prompt cache, and no disk tier. | Same. | Same. |
| **Prompt cache: Automatic** | Removes `cache_ram`: the backend sizes the cache from the free memory after the load, at most 8192 MiB (see [Server-side prompt cache]({{%relref "/models/capabilities/text/text-generation#server-side-prompt-cache-repeated-system-prompts" %}})). | Same. | Same. |
| **Prompt cache: Large** | `cache_ram:16384`, with a disk write queue of 8 GiB. Asks for 64 GB of system memory. | Same, in system memory, whatever the GPU memory. | As unified memory. |

  With less system memory than 64 GB, **Large** stays selectable and says how
  much it asks for and how much this machine has; in distributed mode it says
  nothing, since the cache is on a worker.

  The stream setups do not write `cache_ram`: the **Prompt cache** choice owns
  it. A file saved with the `cache_ram:4096` that the stream setups wrote
  before shows its stream setup and **Custom** for the prompt cache; pick
  **Automatic** to remove it. The memory figure of a prompt cache choice is the
  change of the cache size. The size of **Automatic** is the one the loaded
  model reports. Before the model is loaded it counts as 8192 MiB, the most
  the backend picks, and the figure is an estimate.

  A stream setup is also refused when its estimate needs more than 90% of the
  memory and more than the current values. The slots share one KV cache, so
  more streams need about the same memory; each stream gets a smaller part of
  the context, and each row says how many tokens. The slot floors and the cache
  bounds are conservative placeholders until the measurements of paged serving
  on more hardware are in.

  On unified memory, a load mode that maps the model (`mmap`, `mmap + mlock`)
  shows a warning with a button to use **Default (auto)**: llama.cpp then skips
  mmap on CUDA, ROCm and Vulkan integrated GPUs, where a mapped model is held
  twice while it is copied to the GPU.

  **Auto** is the placement of a model that sets none of these. Setting any of
  them, in a field, in the tensor placement block, in the Placement section or
  with a preset such as **Big MoE on a small GPU**, shows **Custom**: you place
  the model by hand.

  Placement, batch, concurrency and drafting setups touch different settings,
  so one does not undo the other. Within one choice, a switch removes only what the previous setup
  wrote: a flash attention value that you set stays. The choice shows the
  setup the file holds. A file with any other value of these settings shows
  **Custom**. **Custom** changes nothing: set the fields yourself. The section
  lists the settings a setup changed, with **Undo**.
- **Fields.** Every option the llama.cpp backend of LocalAI reads has a field,
  in the groups Memory, Speed, Concurrent serving,
  Sampling defaults and Chat template, and in the Drafting section below. Rarely used or risky options
  are in a group that starts closed, **Advanced llama.cpp options** (for example
  `context_shift`, `cont_batching` and `kv_unified`, which turn paged serving
  off). A file that uses another name of an option (an alias such as
  `unified_kv` or `max_prefill_tokens`) shows in the field of that option; an
  edit writes the main name in its place. A test reads the option names that
  `backend/cpp/llama-cpp/grpc-server.cpp` parses and fails when one has no
  field, so a new option is not missed. The full list with defaults is in
  [Model configuration]({{%relref "/models/model-configuration" %}}). Each field shows the first
  sentence of the server's description; **More** shows the rest. Turn on **Show llama.cpp flags** in the section head to see the
  `llama-server` flag of each field; the browser keeps the choice. An empty field, or **Default**, keeps the
  setting out of the file. A value that does not fit the type or the range is
  marked, and **Save** stays off until you correct it.
- **Drafting (speculative decoding).** See [Drafting](#drafting).
- **LocalAI speed switches.** Folded under **Advanced: individual switches**,
  one switch for each speed patch of LocalAI's llama.cpp that can be turned off,
  grouped by speed row. See [LocalAI speed patches](#localai-speed-patches).
- **Load mode.** One choice for `mmap`, `mmlock` and `direct_io`, as in the
  load mode table.
- **Tensor placement.** Off by default. See [Tensor placement](#tensor-placement).
- **Start from a setup.** Three presets fill several fields at once: **Big MoE
  on a small GPU** (all layers on the GPU, experts on the CPU, 8-bit KV cache),
  **Max context** (128K context, flash attention, 8-bit KV cache) and **Low
  VRAM** (4K context, 4-bit KV cache, a small micro-batch). The section lists
  each setting it changed, with **Undo**. A setting you edit after the preset
  keeps your value when you undo. Turning every LocalAI speed patch off is the
  **Use plain upstream llama.cpp** link of the **Speed** rows, not a preset.
- **Command preview.** The `llama-server` command that matches the form, with a
  **Copy** button. It follows your edits.
- **Advanced options.** The other entries of `options`, one per row. An entry
  that a field above sets is refused here, so no setting is written twice.

The section edits the same file as the YAML tab. Nothing is written until you
press **Save**, and a YAML save shows in the section.

### Drafting

Drafting lets a fast guesser propose the next tokens, and the model checks
them all in one step. When the guesses are right, answers come faster. The
text is the same as without drafting, apart from small numeric differences:
a step that checks several tokens does not compute exactly the same numbers
as a step of one token, so a few tokens can change where two tokens are almost
equally likely. The text is exactly the same only with exact rows in a small
batch (`localai_exact_verify`, off by default), which makes decoding slower.
The **Drafting** section of Runtime tuning sets it up with one choice, so you
do not need the llama.cpp flags.

![The Drafting section with Draft model picked: qwen3-0.6b is the draft, the compatibility line says the vocabularies match, the memory line says it adds about 920 MB, and the fields for draft tokens, the acceptance threshold and the stream limit follow.](../../images/engine-settings/drafting.png)

| Mode | What it writes | When to use it |
|---|---|---|
| **Off** | Removes `draft_model` and the drafting fields, and writes `options: [spec_type:none]`. | No drafting at all, for example for speed comparisons or many parallel requests. |
| **Automatic** (default) | Removes `spec_type`, `draft_model` and the drafting fields. | Normal chat. The backend can draft from the text by itself and stops where that does not pay; see `localai_ngram_auto` below. A model with an MTP head has no Automatic choice: with no `spec_type` it shows **MTP**, on by default. |
| **N-gram** | `options: [spec_type:ngram-mod]` | Output that repeats its input, such as code edits or long quotes. It needs no extra model and no extra memory. On normal chat it gains little and can cost a few percent. |
| **Draft model** | `draft_model: <file of the model you pick>`. llama.cpp reads the kind from the draft file. | A small model of the same family, for example a 0.6B or 1B model for a large model of the same series. It loads beside the model and uses its own memory. |
| **MTP** | `options: [spec_type:draft-mtp]` | Only for a model whose file has a multi-token prediction head. LocalAI turns MTP on for such a model when the file sets no `spec_type`, and the section shows it as on by default. |

Each mode shows only the fields that matter for it: the fewest and most draft
tokens (`spec_ngram_mod_n_min` and `spec_ngram_mod_n_max` for N-gram,
`spec_n_min` and `spec_n_max` for a draft model), the acceptance threshold
(`spec_p_min`) and **Pause drafting above N streams** (`spec_max_streams`, 0
never pauses; on Automatic it defaults to 0 for every drafter,
since Automatic already decides per number of streams; the text
drafter that LocalAI adds on its own to a mixture-of-experts model defaults
to 1; on Adaptive and Fixed it defaults to 4). On Automatic, the field shows the value the loaded
model reports. To pause drafting above a number of requests, type it here. To stop drafting, choose **Off**. A file with `spec_type:none`
shows as **Off**, and a file with no `spec_type` and no draft model as
**Automatic** (or **MTP**). The other drafting options are under **More
drafting options**.

**Draft vocabulary** (`spec_vocab_trim`) shows under MTP. The head that drafts
scores every token of the vocabulary for each drafted token, which on a model
with a vocabulary of about 250,000 tokens is the largest weight a drafting step
reads. With **Auto** (the default) it scores a shortlist of the common tokens
instead, an eighth of the vocabulary, and the server keeps whichever of the
shortlist and the full vocabulary is faster for the text it is generating: it
measures both in alternating windows of steps, so a conversation in a language
the shortlist does not cover goes back to the full vocabulary. **Off** scores
every token; a size (16384 to 65536) fixes the shortlist. The model still
checks every drafted token over the whole vocabulary, so the answers do not
change; only the number of accepted drafts, and so the speed, can.

**Draft length** (`spec_mode`) shows under every mode except Off. It has
three choices:

| Choice | What it writes | What llama.cpp does |
|---|---|---|
| **Automatic** (default) | Nothing. | It chooses among plain decoding, drafts of the limit and drafts of half the limit, and keeps the fastest for the current load. It measures the step time of each choice and the acceptance of the current requests while it serves. In plain decoding the drafter rests; an MTP, EAGLE3 or DFlash drafter reads 32 batches before it drafts again. With one request at a time, a new request starts such a drafter with drafts and needs no wait, so it is judged on its own text. |
| **Adaptive** | `spec_mode:adaptive` | It always drafts, and picks each draft length up to the most draft tokens. |
| **Fixed** | `spec_mode:fixed` | It always drafts the most draft tokens, as upstream llama.cpp does. |

The speed of Automatic is measured while serving, so this page gives no
numbers for it.

When the model does not set `spec_n_max`, Automatic picks the limit: 16 for a
draft model, 6 for MTP (with `spec_p_min` 0.75), and 16 for DFlash-family
drafters, but never more than their block size minus 1. N-gram drafting keeps
its own limits. With several requests, MTP and the DFlash-family drafters draft a fixed short length (3, or your `spec_n_max`; a model that sets `spec_p_min` above 0 keeps MTP at one stream; MTP on an AMD Strix Halo (Radeon 8060S) with the Vulkan backend pauses above two streams, where drafting measured below plain decoding; `spec_max_streams` changes both) and keep
doing so only while the measured step time with drafts beats the step time without them; otherwise
they decode plain and test again after a growing wait.

On NVIDIA Jetson Thor the default for a draft model (not EAGLE3) is Fixed, with
llama.cpp's limit of 3 draft tokens and the pause above 4 requests. With
Qwen3-8B and a Qwen3-0.6B draft model, Automatic was 14% to 27% slower there
at 1, 2 and 4 requests and about as fast at 8. The editor then shows
**Automatic: fixed length**. MTP and the other drafters keep Automatic on Thor.
Choose a length in the editor, or set `spec_mode`, to change it.

On the NVIDIA GB10 (the DGX Spark family) and NVIDIA Thor, the default for a
model whose only drafter is its own MTP head is Automatic with one request (on
the GB10, fixed drafts there too when the head is inside the model file: see
below), and
2 fixed draft tokens (with `spec_p_min` 0) from two requests at the same time.
With Qwen4-35B-A3B on the GB10, this default was 3% to 9% faster than Automatic
with 2 requests and 1% to 5% faster with 4 (about 3% of noise per measurement),
and the same with 1 request. Always drafting 2 tokens, including with 1 request,
was slower than Automatic on some prompts. After a rest at one request, the
drafter needs 32 plain steps before it drafts again. A model that sets `spec_mode:auto`
(or passes `--spec-auto`) keeps Automatic at every number of requests, and a
`spec_n_max` that the model sets is the length from two requests. The environment
variable `LLAMA_LOCALAI_MTP_FIXED` of the backend changes the rule: `0` keeps
Automatic everywhere, `1` makes Fixed with 2 draft tokens apply at every number
of requests, on any device.

On the GB10, a model whose MTP head is inside the model file also drafts 3
fixed tokens with 1 request (with `spec_p_min` 0, no rests of the drafter), and
the draft vocabulary guard compares the shortlist and the full vocabulary on the
same replies. With Qwen4-35B-A3B NVFP4 this was 8% to 42% faster with 1 request
(documents 22%, conversation 42%, structured text 11%, prose 8%), between 3%
slower and 7% faster at 4 and 8 requests, and steadier from one run to the next. The backend
environment variables `LLAMA_LOCALAI_SPEC_MULTI_STREAMS=2` and
`LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=0` give back the earlier behavior. A
`spec_n_max` that the model sets keeps the earlier behavior too. DFlash2 and the other
drafters are not changed. Automatic is also what runs `LLAMA_LOCALAI_MTP_LOOKUP`,
so the lookup is off with `LLAMA_LOCALAI_MTP_FIXED=1`.

With several requests, Automatic times steps with drafts against plain steps. A loss that is inside
the error of that timing now keeps the plain hold at 32 steps, and the hold ends when half of the
requests are new. Before, each loss doubled the hold, up to 512 steps, and the hold went on into
the next requests. The acceptance gate of one request (`localai_dflash_one_stream`,
`localai_draft_accept_gate`) now also checks the first 48 drafts of a new request, and closes
when they accept too few. Before, the gate kept the memory of the earlier requests, so documents
after structured text drafted too many tokens. A closed gate also opens on the first 24 or 48 drafts
of a new request when they accept enough, so structured requests after other text draft long earlier.
The backend environment variables
`LLAMA_LOCALAI_SPEC_MULTI_HOLD_FIX=0`, `LLAMA_LOCALAI_SPEC_GATE_FORGET=0` and
`LLAMA_LOCALAI_SPEC_GATE_FRESH_OPEN=0` give back the earlier behavior. The model verifies every draft token, so these rules change
only which steps draft. That can change a few tokens through the small numeric differences described at the start of this section.

In Automatic, an MTP draft has at most 6 tokens. On Jetson Thor, for a
model with the MTP head in its own file, the limit is 16, and text that
accepts few draft tokens gets drafts of two tokens (`localai_mtp_wide`, in
the switch table below). A model with a separate MTP draft file keeps 6. Set `localai_mtp_wide:false`
to get the limit of 6 there, or `localai_mtp_wide:true` to try the wide
drafts on other hardware. The environment variable
`LLAMA_LOCALAI_MTP_CEILING` of the backend sets another limit from 1 to 32.
A `spec_n_max` that the model sets still wins.

After the model loads, the editor shows what llama.cpp reported, for example
**Automatic: up to 6 tokens**. Before the model loads, it asks you to load it.
The report is the decision at load time. The choice between drafting and plain
decoding changes with the load, and only the backend log shows it (lines that
start with `spec_auto: chose`).

When the file sets a choice, the editor offers **Back to Automatic**, which
removes `spec_mode` and `spec_adaptive`. The older option `spec_adaptive` still
works: `true` reads as Adaptive and `false` as Fixed. `spec_mode` wins when the
file has both. A change in the editor writes `spec_mode` and removes
`spec_adaptive`.

`spec_mode:off` turns drafting off even when a drafter is set. The editor shows
such a file as the **Off** mode.

For **Draft model**, pick one of the installed models that llama.cpp runs.
Models of the same family as this one come first. The section then shows:

- **Compatibility.** The vocabulary sizes of both models. llama.cpp refuses a
  draft whose vocabulary differs by more than 128 tokens, so the model would
  not load.
- **Memory.** The memory the draft model adds, from the VRAM estimate of the
  draft model at the context size of this model: its weights and its KV cache.

A file with a `spec_type` that no mode covers (for example two kinds) is kept
as it is, with a note, until you pick a mode. The old option names
(`draft_max`, `draft_min`, `draft_p_min`, `speculative_type`) show in the same
fields.

`spec_max_streams` is read by builds with paged serving. Other builds ignore
it.

#### Drafting setups

The **Drafting** choice of the Quick setup picks a mode with the settings that
suit one kind of use. The choice shows the setup the file holds, and
**Custom** for anything else.

| Setup | What it writes | Best for |
|---|---|---|
| **Off** | The Off mode. | Many parallel requests, and speed comparisons. |
| **Automatic** | The Automatic mode with the draft length on Automatic. Not offered for a model with an MTP head. | Normal chat. |
| **Chat: draft model** | The Draft model mode with the draft length on Automatic. You pick the draft model in the Drafting section, which asks for it. | Chat and prose. |
| **Code editing: n-gram** | `spec_type:ngram-mod` and `spec_mode:fixed`. | Code edits and other output that repeats its input. |
| **MTP** | The MTP mode with its values. Offered only for a model with an MTP head. | Models with an MTP head: no second model to load. |

A setup removes the settings that the previous drafting setup wrote and the
new one does not list, as the other Quick setup choices do.

### Behavior

The **Behavior** choice is the first of the Quick setup. A behavior picks one
choice in several of the sets below, so you choose by what you want instead of
by setting. It has no values of its own: picking it writes the same settings as
picking each of its choices, and the sets below then show them.

| Behavior | Batch | Concurrency | Prompt cache | Faster prompts, Faster replies | Context size |
|---|---|---|---|---|---|
| **Balanced** | Balanced | Default | Automatic | Automatic | not changed |
| **Speedy** | Balanced | Default | Automatic | Maximum | not changed |
| **Long contexts** | Long prompts | Default | Large | Automatic | the model's trained context, at most 128K tokens |
| **Many chats** | Balanced | 8 streams | Large | Automatic | not changed |

Each behavior shows how much more or less memory it needs than the current
values, the estimate of the batch, slots and context plus the change of the
prompt cache. A behavior is refused when one of its choices is (for example
**Many chats** on a GPU too small for 8 streams). A speed row that does not
apply to the model is skipped. When the file holds every choice of a behavior,
the choice shows that behavior; otherwise it shows **Custom**, which changes
nothing. A behavior without a context size removes a context size that
**Long contexts** wrote.

**Long contexts** reads the trained context of the model from the memory
estimate. The estimate gives it only when the server that serves the page can
read the model file. In a cluster where the model file is only on a worker,
the estimate does not give it. Then **Long contexts** can still be picked: it
writes its choices, does not change the context size, and its row says so. The
backend then uses the context size of the file, or its own default when the
file has none. Set a larger context size by hand if you need it. While the
trained context is not known, a file with the choices of **Long contexts**
shows **Long contexts**, whatever its context size.

### Speed rows

The **Speed** block of the Quick setup has one row for each outcome. A row has
three levels: **Off** writes every switch of the row as `false`, so the row runs
the upstream llama.cpp code. **Automatic** writes nothing: each switch does what
its own default says for the hardware. **Maximum** is on **Faster prompts** and
**Faster replies** only. It writes one option for the row,
`localai_maximum_prompts:true` or `localai_maximum_replies:true`, and leaves the
switches of the row unset. A row whose switches are set in another mix reads
**Custom**, and picking a level replaces them. Each row shows one line of what
is active. When the model is loaded, the line counts the steps that are on for
its GPU.

When the model loads, the backend reads the option of Maximum and turns on the
Maximum steps of the row. These steps change the output slightly. The backend
turns on a step only when every GPU of the load is in the device class where
that step was measured. Today that class is NVIDIA GPUs that share memory with
the CPU, at compute capability 11.0 or newer: Jetson Thor and DGX Spark (GB10).
Two replies steps, `mmvq_geom` and `moe_groups`, use the class of their Automatic
rule, which is Jetson Thor only. On other devices Maximum turns nothing on, and the row works as on
**Automatic**. A step that the model file or an `LLAMA_LOCALAI_*` variable sets
keeps that value. The load report gives a step that Maximum turned on the
origin `maximum`.

Maximum shows one line with the measured difference. When the model is loaded,
the line also says how many of the Maximum steps apply on its device, for
example "Maximum: 10 of 10 steps apply on this device." On a device of no
measured class it says 0. On DGX Spark the replies row counts 2 of 4, because
`mmvq_geom` and `moe_groups` stay off there.

Older model files wrote Maximum as each Maximum switch set to `true`. Such a
file still reads **Maximum**, and it keeps its values until you pick another
level. These values turn the steps on for every device. Picking a level writes
the new form.

| Row | Switches (`localai_` options) |
|---|---|
| **Faster prompts** | `mmq_stream_k_order`, `fa_ncols2`, `mmq_fused_iq`, `gdn_mma`, `gdn_ninfer`, `gdn_heads`, `qkv_conv`, `qkv_conv_replay`, `gdn_close_split`, `attn_glue`, `int8_dense`, `int8_dense_wide`, `int8_dense_band`, `int8_dense_tma`, `ext_hc_post`, `ext_ffn_post`, `ext_rows16`, `mmq_group`, `ssm_conv_prefill`, `hc_norm`, `direct_pack`, `glue`, `ext_qsa_pick`, `ext_qsa_score`, `ext_qsa_kv_max`, `ext_moe_down`, `softcap_relu_sqr`, `prompt_chunk`, `prompt_chunk_slots`, `mtp_prompt_lite`, `mtp_prompt_tail`, `state_arena`, `ext_moe_fp4`, `ext_moe_mxfp4`, `ext_gdn`, `ext_gdn_replay` |
| **Faster replies** | `mmq_few_start`, `moe_group_small`, `mmvq_geom`, `li_small_tile`, `moe_groups`, `fa_q4_0_rows`, `pdl_stage`, `fast_sample`, `graph_arenas`, `split_gate`, `small_k_inclusive`, `ngram_auto`, `mtp_lookup`, `expert_pf`, `nvfp4_mmvq_geom`, `ext_moe_few`, `ext_hc_few`, `q1_mmvq`, `ext_hc_few_pair`, `ext_q8_few`, `ext_hc_few_tr`, `ext_moe_half`, `ext_moe_tiles`, `ext_head_screen`, `ext_head_sketch`, `verify_ids`, `verify_ids_taps`, `result_batch`, `yield_park`, `kpool_reuse`, `kv_pad`, `fast_logprobs`, `mtp_wide`, `mmq_few_dense`, `mmq_few_short`, `mtp_one_stream`, `mtp_vocab_paired`, `mtp_len_tune`, `draft_window_price`, `draft_accept_gate`, `dflash_one_stream`, `draft_quant`, `gpu_sample_temp`, `gpu_sample_penalty` |
| **Larger than memory** (only for a model that streams from disk) | `moe_stream`, `moe_prefetch`, `moe_cache_preload`, `prompt_sweep` |

**Maximum** can turn on `gdn_ninfer`, `gdn_heads`, `int8_dense`, `int8_dense_wide`, `ext_rows16`, `prompt_chunk`, `ext_moe_fp4`, `gdn_qkv_bf16`, `gdn_z_bf16` and `int8_dense_early` for prompts, and
`mmvq_geom`, `li_small_tile`, `moe_groups` and `ext_head_sketch` for replies, on the devices where
they were measured. `mmvq_geom` and `moe_groups` follow their Automatic rule: they are
on for Maximum on Jetson Thor only, because on DGX Spark (GB10) `mmvq_geom` made plain
decode 2% to 4% slower and `moe_groups` was within noise. The options of Maximum are not switches: the editor shows
them only as the Maximum level of their row. The switches for one
kind of hardware (`mxfp4_gb10`, `drop_page_cache` and the RDNA3.5 and Metal ones) and the
prompt lane prototype (`prompt_lane`) and the opt-in exact verify (`exact_verify`) are only in the Advanced fold. **Use plain upstream llama.cpp** sets every row to Off. The
fold **Advanced: individual switches** lists every switch, grouped by row, each
tagged **Exact output** or **Changes output** with the measured line.

### LocalAI speed patches

LocalAI builds llama.cpp with some patches of its own
(`backend/cpp/llama-cpp/PATCHES.md`). A patch that can be turned off has a
switch in the **LocalAI speed patches** group. A switch works only on the
hardware of the table below: elsewhere it does nothing, so a Metal switch has
no effect on CUDA, and a ROCm switch has no effect on any other GPU.

You do not have to set anything: turn a switch off only to compare speeds or
to track down a problem. While the model is loaded, the group shows what
llama.cpp detected (for example "Detected: NVIDIA GB10, shared memory
(sm_121)") and the first choice of each switch says what happens on that
hardware:

| Choice reads | Meaning |
|---|---|
| **Automatic: on for this GPU** | No switch is set, and the patch runs for this load. |
| **Automatic: off for this GPU** | No switch is set, and the upstream code runs. |
| **Automatic: on for MXFP4, Q5_0** | The patch runs only for experts of these weight types. |
| **Automatic: not used here** | This hardware has nothing that the patch changes. |
| **Automatic: not used with mmap** | The model file is memory-mapped (`mmap`), so there is no extra copy to free. The switch frees memory only when the model is read into memory. |
| **Automatic** | The model set the switch when it loaded, so the load did not report what Automatic does. |
| **Maximum: on for this hardware** | No switch is set, and the Maximum level of its row turned the patch on for this device. |

The words come from `loaded_models[].engine_defaults` in
[`GET /system`]({{%relref "/reference/system-info" %}}). When the model is not
loaded, the group asks you to load it. Then, and when the backend reports
nothing, the first choice shows the default of the patch, for example
**Default (On)**, and each switch shows the hardware it applies to. After you
save a model, the editor reads the report again every 2 seconds until the
reloaded model reports something new: for up to a minute, or, when the model
was loaded and goes away to reload, for up to 5 minutes from then.

Each switch has a short description of what you get and when to turn it off.
**More** shows the technical details, the same as in the table below.

The switches are folded. With a report, the switches for the detected hardware
come first, and the others are under **Not used on this hardware** (**Not used
here** when one of them is ruled out by the load mode). The list
opens by itself when the model sets some switches one by one, or when the server
environment sets one.

The first choice keeps the option out of the file and the patch default applies;
**On** and **Off** write the option. A switch that you set shows **Back to
Automatic**, which removes the option. A switch that an `LLAMA_LOCALAI_*`
variable sets is locked: the model option cannot override the environment. Turn
on **Show llama.cpp flags** to see the option name and the environment variable
of each switch.

You do not have to choose. The **Speed** rows of the Quick setup are the short
way to the same switches. See [Speed rows](#speed-rows).

Picking **Automatic** on a row after **Off** removes the switch options of the
row from the model file again and keeps every other option. The section lists
the settings the row changed, with **Undo**.

| Switch | Option | Environment variable | Default | Hardware | What it does |
|---|---|---|---|---|---|
| Quicker reading of long prompts | `localai_mmq_stream_k_order` | `LLAMA_LOCALAI_MMQ_STREAM_K_ORDER` | auto | NVIDIA CUDA | Prompt processing: when a quantized matmul has more tiles than GPU blocks, the column tiles are walked outermost, so blocks that read the same weight rows share them in L2. Backport of an open llama.cpp pull request. Auto runs it only on GB10, where prompt processing was 2% to 13% faster at micro-batch 256 and 512. On runs it on every NVIDIA GPU, where published runs on discrete cards show losses. Off runs the upstream code. Results differ slightly between the two orders. |
| Quicker prompt reading for some model designs | `localai_fa_ncols2` | `LLAMA_LOCALAI_FA_NCOLS2` | auto | NVIDIA CUDA | Prompt processing from 32 tokens up for models whose attention head groups pad badly (5 or 6 query heads per KV head, for example): flash attention picks the tile width with the least padding. Backport of an open llama.cpp pull request. Auto runs it only on GB10, where Qwen3-14B prompt processing was 11% to 13% faster. On runs it on every NVIDIA GPU, where its author reports some batch sizes and masks at about half speed on a discrete card. Off runs the upstream code. |
| Faster replies on newer NVIDIA GPUs | `localai_pdl_stage` | `LLAMA_LOCALAI_PDL_STAGE` | on | NVIDIA CUDA, Hopper and newer | The quantized mat-vec kernel prefetches its weights into L2 before it waits for the previous kernel. Decode 3% to 14% faster on GB10 and about 6% on Thor, with identical results. |
| Faster replies with a few requests at once | `localai_mmq_few_start` | `LLAMA_LOCALAI_MMQ_FEW_START` | on | NVIDIA GB10 and Thor | With 2 to 8 tokens in a step (decoding sequences or a verify window), quantized matmuls move from the mat-vec kernel to the few-row MMQ kernel at the column count that measured fastest on each GPU. GB10: Qwen3-8B and Llama-3.1-8B Q4_K_M decoded 4% faster with 2 streams. Thor: 12% faster with 2 streams and 28% with 3. |
| Faster mixture-of-experts models under load | `localai_moe_group_small` | `LLAMA_LOCALAI_MOE_GROUP_SMALL` | auto | NVIDIA CUDA | MoE models with 2 to 8 tokens in a step: each expert is read once for all the tokens routed to it. Auto runs it only for MXFP4 and Q5_0 experts on GB10, where gpt-oss-20b decoded 6.5% to 12.3% faster with 4 to 8 streams. On runs it for every supported type on every GPU, which was slower on Thor. Off runs the upstream code. |
| Free the extra copy of the model in memory | `localai_drop_page_cache` | `LLAMA_LOCALAI_DROP_PAGE_CACHE` | on | Linux, GPU that shares memory with the CPU | On a GPU that shares memory with the CPU, a model that is read from its file leaves a second copy of the weights in the page cache. This drops that copy while the model loads, so the weights take their memory once and a bigger model or context fits. Speed does not change. Loading the same model again reads the file from disk. |
| Faster choice of each next word | `localai_fast_sample` | `LLAMA_LOCALAI_FAST_SAMPLE` | on | Every backend | Sampling takes the largest logits straight from the output row instead of building and sorting a candidate list over the whole vocabulary. The sampled tokens are the same. Decode 2.7% to 3.8% faster on GB10 with Qwen3-8B at 1 and 8 streams; on Thor the change is within noise. |
| Less preparation work between words | `localai_graph_arenas` | `LLAMA_LOCALAI_GRAPH_ARENAS` | on | Every backend | Decode and speculative verify steps keep the graph of each batch shape instead of rebuilding it whenever the number of streams or drafted tokens changes. Backport of an open llama.cpp pull request. With a draft model, decode 5% to 8% faster on GB10 with Qwen3-8B; plain and MTP decode unchanged or faster. |
| Separate gate reads for short rows (no effect any more) | `localai_split_gate` | `LLAMA_LOCALAI_SPLIT_GATE` | auto | NVIDIA CUDA and AMD ROCm (not RDNA) | No effect: llama.cpp now always reads the gate weights of short rows in a separate loop, on every GPU that takes the short-row mat-vec kernel. The option stays so that model files that set it keep loading; Automatic, On and Off do the same. |
| Faster replies from more small models | `localai_small_k_inclusive` | `LLAMA_LOCALAI_SMALL_K_INCLUSIVE` | auto | NVIDIA CUDA and AMD ROCm (not RDNA); Automatic: Jetson Thor only | Decode of models whose rows are exactly at the short-row limit (2048 values for Q4_K, for example): they also take the short-row mat-vec kernel. From an earlier revision of an open llama.cpp pull request, with identical results. Upstream llama.cpp does this on every GPU. Auto runs it only on Jetson Thor, where Qwen2.5-3B Q4_K_M decoded 18% faster and OLMoE 7% faster, or 22% and 18% together with the gate weight loop; other GPUs use the shorter limit. On runs it on every GPU that has this kernel, as upstream does: on GB10 it was 1% to 3% slower, on an RTX 5090 up to 2.5% faster. Off uses the shorter limit on every GPU. |
| Faster decoding of mixture-of-experts models | `localai_mmvq_geom` | `LLAMA_LOCALAI_MMVQ_GEOM` | auto | NVIDIA CUDA; Automatic: Jetson Thor only | Launch geometry of the mat-vec kernel for single-token decode matmuls of mixture-of-experts models with Q5_K, Q6_K and Q8_0 weights: a block of 1 or 2 warps on 4 rows instead of 4 warps on one row, for one token of an expert matmul and for 1 to 3 columns of the other matmuls. Auto runs it only on Jetson Thor, where decode of a 35B-A3B model with 3B active parameters was 5% to 8% faster, a window of 2 or 3 tokens 7% to 9% faster in llama-bench, and decode with MTP up to 1% faster. On GB10 it was measured and is not on by default: forced on, plain decode is slower. On runs it on every NVIDIA GPU. Off (0) runs the upstream geometry. The sum of a row is added in another order, so plain decode can differ from the upstream result in the last bits; MTP output was identical. |
| Faster decoding of several Qwen4 requests | `localai_li_small_tile` | `LLAMA_LOCALAI_LI_SMALL_TILE` | auto | NVIDIA CUDA and AMD ROCm; Automatic: NVIDIA with shared memory, 11.0 or newer | Decode of several sequences and speculative verify of models with a 4-head block selection indexer (Qwen4): for 2 to 7 tokens the indexer reads the keys once for several tokens instead of once per token. From an open llama.cpp pull request. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; it was measured on DGX Spark (GB10) and Jetson Thor. On Thor, a 35B-A3B model with 3B active parameters decoding 4 or 6 sequences was 3% to 5% faster at a 32K context and 11% faster with 4 sequences at 100K; one stream with MTP gained up to 2%. On GB10, 6 sequences were 5% faster at 32K and 34% faster at 100K, and 4 sequences 18% faster at 100K. On runs it on every GPU. Off runs the upstream code. Prompt processing does not change. |
| Faster prompt reading of Qwen4 | `localai_hc_norm` | `LLAMA_LOCALAI_HC_NORM` | auto | NVIDIA CUDA and AMD ROCm, RDNA3.5; Automatic: NVIDIA with shared memory, 11.0 or newer, and RDNA3.5 | Prompt reading of models with hyper-connection residual streams (Qwen4): the norm in front of each mix does not write its normalised stream. The matmul quantises its input straight from the raw stream and the mix computes the norm again, so each mix moves less memory. The output is bit-identical to the upstream nodes. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, and on AMD RDNA3.5; it was measured on DGX Spark (GB10), Jetson Thor and AMD Strix Halo. With a 35B-A3B model, GB10 read prompts of 4K, 16K and 100K tokens 4% to 5% faster, Thor prompts of 4K and 16K tokens about 2% faster, and Strix Halo prompts of 16K tokens 5% faster and 8 streams of 512 and 4K tokens 4% to 6% faster (with the residual-update fusion that follows it). On runs it on every NVIDIA GPU and on RDNA3.5. Off runs the upstream code. Decode and prompts below 32 tokens do not change. |
| Quicker prompt reading for Q6_K models on AMD | `localai_rdna35_q6k_mmq` | `LLAMA_LOCALAI_RDNA35_Q6K_MMQ` | on | AMD ROCm, RDNA3.5 | Q6_K weights with 257 to 512 prompt tokens use the quantized matmul kernel instead of a dequantize and a hipBLAS matmul, for the weight shapes where it measured faster (rows of a multiple of 2048 values, 3072 or more rows). Prompt processing 8.7% to 10.1% faster for a Q6_K 8B model on Strix Halo. The output can differ slightly, in the last bits, so a greedy text can diverge after some tens of tokens. Off runs the upstream code. |
| Quicker prompt reading for more models on AMD | `localai_rdna35_fa_wmma_nogqa` | `LLAMA_LOCALAI_RDNA35_FA_WMMA_NOGQA` | on | AMD ROCm, RDNA3.5 | Models without grouped-query attention, such as OLMoE, run prompt attention on the WMMA flash attention kernel. Prompt processing 2% to 6% faster for OLMoE on Strix Halo. |
| Quicker prompt reading for mixture-of-experts models on AMD | `localai_moe_reduce_order` | `LLAMA_LOCALAI_MOE_REDUCE_ORDER` | auto | AMD ROCm and NVIDIA CUDA; Automatic: AMD RDNA3.5 with shared memory | Prompt processing of mixture-of-experts models on AMD RDNA3.5 GPUs that share memory with the CPU. The kernel that adds the outputs of the routed experts of a token, each scaled by its router weight, runs the blocks of one token next to each other, so the blocks that run at the same time read whole expert rows. In the upstream order they read 1 KiB of many rows at power-of-two strides, and with Qwen4 the kernel used only a quarter of the memory bandwidth. Each output value has the same terms in the same order: the output is bit-identical. On Strix Halo (Radeon 8060S, Qwen4-35B-A3B UD-Q4_K_XL) the kernel took 0.7 ms per batch of 2048 tokens, not 2.7 ms; prompts of 4K tokens ran 5.2% faster and prompts of 512 tokens 3.7% faster, faster in every round. Replies did not change, and NemoChonk Nano (narrower rows) did not change. Auto runs it on AMD RDNA3.5 GPUs that share memory with the CPU. Discrete GPUs and NVIDIA GPUs keep the upstream order unless it is on, because none was measured. On runs it on every GPU. Off keeps the upstream order. |
| Faster mixture-of-experts models with many requests | `localai_metal_moe_fewrow` | `LLAMA_LOCALAI_METAL_MOE_FEWROW` | on | Apple Metal | MoE models with Q8_0 experts: 8 to 31 tokens routed to the same expert share one read of its weights. OLMoE decoded 1.5 to 1.7x faster at 8 to 16 sequences. |
| Faster replies in long chats | `localai_metal_fa_gqa` | `LLAMA_LOCALAI_METAL_FA_GQA` | on | Apple Metal | Decode attention reads each K/V element once for all query heads of a GQA group, from a KV of 4096 tokens. Up to 1.10x faster at a 32K context. |
| Faster prompts for models too big for memory | `localai_moe_stream` | `LLAMA_LOCALAI_MOE_STREAM` | on | Any GPU, for mixture-of-experts models that run partly from disk | When a MoE model does not fit in memory, its experts stay in the model file and the MoE cache holds the ones in use; prompts read each expert once per 4096 tokens with several threads instead of one page fault at a time. On GB10 prompts ran 1.6x to 1.7x faster than experts on the CPU from the mapping and 2.5x to 5x faster than off, with the same output and half the peak RAM. Off streams the whole mapping as before. See [MoE streaming]({{%relref "/models/moe-streaming" %}}). |
| Read the next experts of a model too big for memory early | `localai_moe_prefetch` | `LLAMA_LOCALAI_MOE_PREFETCH` | auto | Any GPU, for mixture-of-experts models that run partly from disk | While one layer of a streamed MoE model reads a prompt, the experts of the next layer that it used most are read from the disk, as many as the disk reads in that time, into 384 MiB of host memory taken from the device tier. On GB10, Jetson Thor and a 16 GB Apple M4, prompts read from the disk or under the memory fit ran 1.09x to 1.20x faster, and 0.99x to 1.06x with the model in the page cache, with the same output and decode within 2%. Auto reads ahead when the timing pays and the device tier has room; true reads ahead always; false reads each expert when the layer needs it. |
| Fill the MoE cache when the model loads | `localai_moe_cache_preload` | `LLAMA_LOCALAI_MOE_CACHE_PRELOAD` | on | Any GPU, for mixture-of-experts models with a MoE cache | When a model uses a MoE cache, one prompt-size batch at load counts the experts each layer uses and copies the most used ones into the cache on the device, so the first prompts do not read them from the model file. On GB10, with a 47 GB MoE model streamed under a 31 GiB budget, the first short prompt answered in 0.72 s instead of 2.15 s and the first 6K-token prompt in 6.6 s instead of 7.8 s, for 3 s more load time, with the same output; later prompts and decode did not change. Off leaves the cache empty at load. |
| Skip layers that most of a long prompt does not need | `localai_prompt_sweep` | `LLAMA_LOCALAI_PROMPT_SWEEP` | on | Any GPU, for DeepSeek V4.1 models with a MoE cache | DeepSeek V4.1 needs its last layers only near the end of each call that reads a prompt. A call now takes 16384 prompt tokens in the same micro-batches, so these layers run once per call and read fewer experts from the disk. On GB10 with a 64 GiB MoE cache, a 123,000-token prompt went from 253 to 350 tokens per second and a 5,000-token prompt ran 1.12x faster, with the same output. A request that arrives while another one reads its prompt waits for the call to end. Off reads one micro-batch per call. |
| Quicker prompt reading for more mixture-of-experts models on NVIDIA | `localai_mmq_fused_iq` | `LLAMA_LOCALAI_MMQ_FUSED_IQ` | on | NVIDIA CUDA, Turing and newer | Prompt processing of mixture-of-experts models with IQ2_XXS, IQ2_XS, IQ2_S, IQ3_XXS or IQ3_S experts: the gate and up matmuls and the GLU of a layer run as one kernel, which upstream llama.cpp does for Q4_K, Q5_K, Q6_K, Q8_0, IQ4_XS and NVFP4 only. The activations are quantized and the experts sorted once instead of twice, and the GLU kernel is gone. On GB10, Qwen3.8 Flash-Next IQ3_XXS read prompts of 3.9K and 5.8K tokens 2.5% to 2.8% faster at a ubatch of 2048 and 4.0% to 4.8% faster at 4096; decode and prompts of a model streamed from disk did not change. Each value is summed in one block, as in the upstream fused kernel, so the last digits can differ from the unfused path (the same size as changing the ubatch). Off runs the upstream path. |
| Faster long-context decoding with a q4_0 cache on NVIDIA | `localai_fa_q4_0_rows` | `LLAMA_LOCALAI_FA_Q4_0_ROWS` | on | NVIDIA CUDA | Decode of models that read only some cells of a long context (the sparse attention layers of Qwen4) with a q4_0 K/V cache: only the cells they need are converted to f16 and the sparse MMA kernel runs, where the dense kernel read every cell. Backport of an open llama.cpp pull request. On GB10, Qwen3.8 Flash-Next IQ3_XXS decoded 10% faster at a 32K context and 21% faster at 64K; short contexts did not change. It is a different kernel from the dense one, so a long greedy answer can diverge after a few dozen words. Off runs the upstream path. |
| Draft from the text when there is no draft model | `localai_ngram_auto` | `LLAMA_LOCALAI_NGRAM_AUTO` | on | Every backend, for models with no draft model and no MTP | With no draft model and no MTP, the server drafts from the text itself: it copies what followed the last time the current words appeared, and the model checks every drafted token, so the text is the same as without drafting, apart from small numeric differences between batched and single-row steps, which can change a few tokens where two tokens are almost equally likely. It is exactly the same only with localai_exact_verify on, which makes decoding slower. It times what drafting costs and stops it where it does not pay, so models that run partly from disk lose nothing. On GB10 with Qwen3-8B at 1 stream, answers that repeat their input (code edits, quotes) ran 2.7x to 5.4x faster; other text ran within 1% of the speed without it. A mixture-of-experts model drafts only while one request generates (`spec_max_streams` changes that); one that streams its experts from disk gets this drafter only with a single slot. A model with `spec_type:none` never gets this drafter, also with this switch on. Off keeps upstream behaviour: no drafting without a draft model. |
| Reuse repeated text with MTP | `localai_mtp_lookup` | `LLAMA_LOCALAI_MTP_LOOKUP` | on | Every backend with native MTP | With one slot and automatic MTP, try copying a continuation after 64 generated tokens match the prompt. The model verifies every proposal. Resume MTP if copying saves no time. A fixed draft length or confidence threshold disables lookup. |
| Use smaller tiles for expert tails | `localai_mmq_group` | `LLAMA_LOCALAI_MMQ_GROUP` | auto | NVIDIA CUDA | Process the last rows of a prompt with smaller tiles for eligible experts. Auto selects supported shapes on SM80 or integrated NVIDIA GPUs with compute capability 11.0 or later. On also tries other compatible NVIDIA GPUs and shapes. |
| Tensor cores for gated delta nets | `localai_gdn_mma` | `LLAMA_LOCALAI_GDN_MMA` | auto | NVIDIA CUDA | Auto also permits the tensor core kernel on SM80, Jetson AGX Orin and Thor. Off keeps the upstream choice: the kernel runs only where upstream runs it. Results can differ even with greedy decoding. |
| Process SSM convolutions in one pass | `localai_ssm_conv_prefill` | `LLAMA_LOCALAI_SSM_CONV_PREFILL` | on | NVIDIA CUDA, SM80, SM120, SM121 and integrated SM110, or AMD ROCm gfx1151 | Read the prompt and convolution state in one pass for eligible state space models. This applies to batches of 512 to 2,048 tokens per sequence on SM80, SM120, SM121 and integrated SM110 GPUs. On AMD gfx1151, batches must contain 128 to 2,048 tokens per sequence. Off keeps the upstream implementation. |
| Pack expert activations directly | `localai_direct_pack` | `LLAMA_LOCALAI_DIRECT_PACK` | on | One visible CUDA device, GB10 or discrete SM120 with 170 or 188 SMs | Pack SwiGLU output directly into Q8_1 for the Q5_K down projection. Use one visible GB10 or a discrete SM120 GPU with 170 or 188 streaming multiprocessors, such as the RTX 5090 or RTX PRO 6000 Blackwell Server Edition. On SM120, leave GGML_CUDA_ENABLE_UNIFIED_MEMORY unset. This requires native NVFP4 gate and up projections, 8 of 256 experts and a microbatch of 2,044 or 2,048 tokens. Off runs the packing step separately. |
| Faster decoding of mixture-of-experts models with expert read-ahead | `localai_expert_pf` | `LLAMA_LOCALAI_EXPERT_PF` | auto | NVIDIA CUDA | Decode of mixture-of-experts models: once a mat-vec block knows its expert, it asks for all the weight rows of that expert into the L2 cache before it reads them, so the loop does not wait for each step. The output is bit-identical. Auto runs it only on DGX Spark (GB10), where a 35B-A3B model with 3B active parameters decoded one stream 2.3% faster and four and eight streams were unchanged; on Jetson Thor it was 0.8% to 2.5% slower. On runs it on every NVIDIA GPU. Off runs the upstream code. |
| Faster many-stream decoding of mixture-of-experts models | `localai_moe_groups` | `LLAMA_LOCALAI_MOE_GROUPS` | auto | NVIDIA CUDA | Mixture-of-experts models with 25 to 128 tokens in one batch (many streams decoding or drafting at once, verify rounds of a draft model, short prompt chunks): the few-row quantized matmul takes up to 64 tokens instead of 24, and the full one uses a 16 column tile instead of 8. This changes the numerical output slightly, in the last bits, for batches of 25 to 64 tokens. Auto runs it only on Jetson Thor, where decode and drafting with 8 and 16 streams were 2% to 22% faster and prompts and one-stream decode were unchanged; on DGX Spark (GB10) it was within noise. On runs it on every NVIDIA GPU. Off runs the upstream choice and keeps the old output. |
| Faster reading of long prompts with int8 tensor cores | `localai_int8_dense` | `LLAMA_LOCALAI_INT8_DENSE` | auto | NVIDIA CUDA | Prompt batches of 128 tokens or more: the attention, state space and output projections from layer 8 on run as an int8 matrix multiplication instead of the quantized one. The int8 rows are built from the weights when first used and take about 1 GiB of GPU memory. This changes the numerical output: on Qwen4-35B-A3B the mean KL divergence to the old output is 0.012, about the size of the change that the few-row MMQ start of patch 0015 makes, and the top token stays the same at 96 of 100 positions. Auto runs it on Jetson Thor and DGX Spark (GB10), where a prompt of 16,384 tokens was read 12% and 6% faster. Discrete GPUs of compute capability 12.0 (RTX 5090, RTX PRO 6000) keep MMQ unless it is on: on an RTX 5090 the output moved by a mean KL divergence of 0.062 (4K) and 0.058 (16K) against stock llama.cpp, past the accepted floor, and with localai_gdn_ninfer on it added no speed. On runs it on every NVIDIA GPU from Ampere on, which was not measured on other cards. Off keeps the quantized matmul and the old output. |
| Faster prompt processing of Qwen4 models | `localai_glue` | `LLAMA_LOCALAI_GLUE` | auto | NVIDIA CUDA | Prompt processing of Qwen4 (qwen4exp) models: the closing norm of a gated delta net layer, the output gate of a full attention layer and the q8_1 quantiser of the matmul after each of them run in one kernel, and the q8_1 image of a matmul input is kept for the next matmul that reads the same tensor. The result does not change: the output is bit-identical. Auto runs it on DGX Spark (GB10), Jetson Thor and discrete GPUs of compute capability 12.0 (measured on the RTX 5090; the RTX PRO 6000 has the same compute capability), where prompt processing was about 3% to 6% faster (a 16K prompt: GB10 +6.1%, Thor +3.6%, RTX 5090 +3.6%) and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the upstream nodes. |
| Faster prompts for gated delta net models | `localai_gdn_ninfer` | `LLAMA_LOCALAI_GDN_NINFER` | auto | NVIDIA CUDA | Prompt processing of models with gated delta net layers (16 query/key heads and 32 value heads, as in Qwen3.5 and Qwen4 35B-A3B): a chunked kernel adapted from NInfer keeps the state in registers and streams the chunks through a producer warp. It rounds q, k and the value tile to BF16 for the tensor cores, so the output changes slightly, in the last bits, and a greedy reply can differ. Auto runs it on DGX Spark (GB10) and Jetson Thor, where prompts of 4K and 16K tokens were 1.7% to 1.9% faster on GB10 and about 5% faster on Thor, and decode was unchanged. Discrete GPUs of compute capability 12.0 (RTX 5090, RTX PRO 6000) keep the upstream kernels unless it is on: on an RTX 5090 the first token came 15% (4K) and 7% (16K) sooner, but the output moved by a mean KL divergence of 0.068 and 0.060 against stock llama.cpp, past the accepted floor. On runs it on every NVIDIA GPU with compute capability 8.0 or higher. Off runs the upstream kernels and keeps the old output. |
| Faster prompts for gated delta net models with other head counts | `localai_gdn_heads` | `LLAMA_LOCALAI_GDN_HEADS` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt processing of models with gated delta net layers that do not have 16 query/key heads and 32 value heads, for example 24 and 24 (NemoChonk Nano): these ran the kernel that goes one token at a time, and the chunked kernels adapted from NInfer now run these layouts too. The padded value heads of NemoChonk Nano (64 live columns of 128) run through it too. The chunked kernels round q, k and the value tile to BF16 for the tensor cores, so the output changes slightly, in the last bits, and a greedy reply can differ. It acts only where the chunked kernels of the switch for Qwen3.5 and Qwen4 models run. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; on the measured devices prompts of 512, 4K and 16K tokens ran 9.2%, 12.7% and 12.4% faster on Jetson Thor and 7.7%, 8.4% and 7.5% faster on GB10 (NemoChonk Nano; the GB10 clocks were capped, so its absolute times are below a stock GB10). Discrete GPUs, the RTX 5090 included, keep the upstream path unless it is on, because none was measured. On runs it on every GPU where those kernels run. Off keeps the kernel that goes one token at a time for these layouts. |
| Faster prompts for models with a concatenated convolution input | `localai_qkv_conv` | `LLAMA_LOCALAI_QKV_CONV` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Prompt processing, batches of 64 tokens or more, of models whose recurrent layers feed the short convolution with the concatenation of the query, key and value projections (NemoChonk Nano): the convolution reads each projection where it is instead of a concatenated copy, and one kernel also writes the convolution state. The arithmetic is the same: the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer; on the measured devices, on top of the switch for other head layouts, prompts of 512, 4K and 16K tokens ran 3.4%, 6.0% and 5.9% faster on Jetson Thor and 2.5%, 4.8% and 5.1% faster on GB10 (NemoChonk Nano; the GB10 clocks were capped, so its absolute times are below a stock GB10). Discrete GPUs, the RTX 5090 included, keep the upstream path unless it is on, because none was measured. On runs it on every NVIDIA GPU. Off copies the projections into one tensor first, as before. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Drafter loaded: prompts keep the in-place convolution | `localai_qkv_conv_replay` | `LLAMA_LOCALAI_QKV_CONV_REPLAY` | on | Where localai_qkv_conv runs | Prompt speed, with a drafter loaded (MTP, a draft model or n-gram drafting), of models whose recurrent layers feed the short convolution with the concatenation of the query, key and value projections (NemoChonk Nano). A context that can take back drafted tokens keeps the state of the convolution as a history, and localai_qkv_conv did not run on that graph, so every prompt copied the projections into one tensor first. Now a prompt batch of 64 tokens or more reads each projection where it is, takes the window of the convolution from the history and writes its new columns back there, in one kernel. The arithmetic is the same: the output is bit-identical. It acts only where localai_qkv_conv runs. Off copies the projections first in such a context, as before. |
| Faster prompts for Qwen4 files with a separate gate projection | `localai_gdn_close_split` | `LLAMA_LOCALAI_GDN_CLOSE_SPLIT` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt processing of Qwen4 (qwen4exp) models whose file keeps the gate projection of the gated delta net layers as a tensor of its own (attn_gate, as the public NVFP4 file of Qwen4-35B-A3B does): the closing norm and the output gate of each such layer run in one kernel with the quantizer of the next matrix multiplication, as localai_glue does for a file with one merged projection, also when that multiplication takes the int8 path of localai_int8_dense. The arithmetic is the same: the output is bit-identical. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file) prompts of 512, 4K and 16K tokens ran 1.1%, 1.3% and 1.1% faster, and 0.3%, 1.2% and 1.0% faster with localai_int8_dense_wide on; on DGX Spark (GB10) prompts of 4K and 16K tokens ran 2.2% and 3.2% faster. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. Discrete GPUs, the RTX 5090 included, keep the separate nodes unless it is on, because none was measured. On runs it on every NVIDIA GPU where localai_glue runs. Off keeps the separate nodes. No effect when localai_glue is off. |
| Faster prompts for the attention layers of Qwen4 | `localai_attn_glue` | `LLAMA_LOCALAI_ATTN_GLUE` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt processing of models with a sigmoid output gate on the attention (Qwen4, qwen4exp). In each full attention layer the gate runs in the kernel that quantizes the input of the output projection (attn_output), also when that projection takes the int8 path of localai_int8_dense. With the selected attention of localai_ext_qsa_pick, the query norm and the rotary embedding also write the query straight into the padded buffer that the attention reads, so the copy of the query is gone. The arithmetic is the same: the output is bit-identical. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file, prompt chunk at 4096) prompts of 4K and 16K tokens ran 1.2% and 0.9% faster, faster in every round; prompts of 512 tokens did not change. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. Discrete GPUs, the RTX 5090 included, keep the separate nodes unless it is on, because none was measured. On runs it on every NVIDIA GPU. Off keeps the separate nodes. The variable also takes 2 (the gate only) and 3 (the query buffer only). |
| Fused prompt kernels | `localai_prefill_fusion` | `LLAMA_LOCALAI_PREFILL_FUSION` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Prompt processing on NVIDIA GPUs: a framework in the CUDA backend lets one kernel do the work of several graph nodes and write the quantized input of the next matrix multiplication directly, so the separate quantize pass is skipped. This option covers only the fusions whose output is bit-identical to the unfused path; a fusion that changes the numbers gets its own option. Auto runs the exact fusions that are marked for it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer; they were measured on DGX Spark (GB10) and Jetson Thor. These are the shared-expert tail of mixture-of-experts models (sigmoid gate, multiply and add in one kernel), which was 0.2% to 0.8% faster on prompts of 4K and 16K tokens in every round on GB10 and Thor, and two fusions for models with 1-bit and ternary weights (the Bonsai models): the Hadamard rotation of Bonsai 2 and the SwiGLU of the models without a rotation. Prompts of 512 tokens ran 23% faster with Bonsai 2 27B on GB10 and 10% faster with Bonsai 2 9B on Thor. A self-test fusion (RMS norm and multiply writing the quantized input of the next matrix multiplication) runs only when the option is on. Off runs the upstream code. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Faster prompts of Qwen4 models with split mix weights | `localai_ext_hc_pre` | `LLAMA_LOCALAI_EXT_HC_PRE` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Prompt reading of Qwen4 models whose hyper-connection mix stores its down and inject weights as two tensors (the layout of the public NVFP4 file): the norm, both matmuls, the gate and the stream mix run as one operation that the model graph builder emits, so the mix reads the stream once. The output is bit-identical to the upstream nodes. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices, DGX Spark (GB10) and Jetson Thor, prompts of 4K and 16K tokens were 19% and 5% faster and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the upstream nodes. Files that keep the down and inject weights in one tensor are not changed by this switch: they keep the fusion of the hc_norm switch. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Qwen4 mix gate on tensor cores | `localai_ext_hc_gate_mma` | `LLAMA_LOCALAI_EXT_HC_GATE_MMA` | auto | NVIDIA CUDA | Prompt reading of Qwen4 models, inside the mix operation of localai_ext_hc_pre: the integer dot products of the gate (a Q8_0 weight of 256 columns) run on the int8 tensor cores instead of dp4a instructions, and the kernel reads each group of weight rows once for up to 256 tokens. Both kernels add the same integer block sums in the same order, so the output is bit-identical. Auto runs it on Jetson Thor for prompt batches of 1024 tokens or more, where prompts of 4K and 16K tokens were read 2.7% faster; smaller batches keep the dp4a kernel. DGX Spark (GB10) keeps the dp4a kernel, which measured 1.7% to 1.9% faster there. On runs it for every batch on every NVIDIA GPU with int8 tensor cores (Ampere or newer) where the mix operation runs. Off keeps the dp4a kernel. No effect when localai_ext_hc_pre is off. |
| Pipelined Qwen4 gate kernel | `localai_ext_hc_gate_tile` | `LLAMA_LOCALAI_EXT_HC_GATE_TILE` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Prompt reading of Qwen4 models, inside the mix operation of localai_ext_hc_pre: the gate product and the stream mix run in one tensor-core kernel that keeps its weight rows in shared memory and copies the next 32 tokens (their low-rank input, the streams and their row scales) into shared memory while the tensor cores work on the current ones. It computes the same int32 block sums and the same float expressions in the same order as the kernel of localai_ext_hc_gate_mma, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer (measured on Jetson Thor and NVIDIA GB10) for prompt batches of 256 tokens or more, where it takes the place of the kernel that localai_ext_hc_gate_mma chooses. On Qwen4-35B-A3B prompts of 512, 4K and 16K tokens were read 3.1%, 1.1% and 1.1% faster on Jetson Thor and 1.2%, 2.3% and 2.4% faster on GB10. The other GPUs keep the kernel that localai_ext_hc_gate_mma chooses. On runs it for every batch on every NVIDIA GPU with int8 tensor cores (Ampere or newer) and enough shared memory, where the mix operation runs. Off keeps the kernel of localai_ext_hc_gate_mma. No effect when localai_ext_hc_pre is off. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Faster prompts of NVFP4 expert models on FP4 tensor cores | `localai_ext_moe_fp4` | `LLAMA_LOCALAI_EXT_MOE_FP4` | off | NVIDIA CUDA | Prompt reading of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), for prompt batches of 256 tokens or more: one operation runs the gate, up and down products of the routed experts of a layer on the FP4 tensor cores, with a kernel that streams the weights into shared memory while the tensor cores work (adapted from NInfer, Apache-2.0), where three expert matrix multiplications ran before, each with its own sort and quantization. The activations are quantized by the same rule as before, but the sums are made in another order, so the output changes: on Qwen4-35B-A3B the mean KL divergence to the default output is 0.072 at a 4K and 0.061 at a 16K context, the same top token at 89.4% and 90.4% of positions. Against a reference with 8-bit activations it is as close as the default path: 0.05 at 4K and 0.05 at 16K for both. It keeps a second copy of the expert weights on the GPU, in the layout the kernel reads: 432 MiB per layer, 16.9 GiB for Qwen4-35B-A3B. A prompt of 4096 tokens was read in 14.3% less time and one of 16,384 tokens in 14.5% less time on DGX Spark (GB10), in every round. Off by default; On runs it on DGX Spark when that copy needs at most half of the free memory, and other GPUs keep the default path. |
| Faster prompts of MXFP4 expert models on FP4 tensor cores | `localai_ext_moe_mxfp4` | `LLAMA_LOCALAI_EXT_MOE_MXFP4` | auto | NVIDIA CUDA, FP4 tensor cores (compute capability 12.0 and 12.1); Automatic: NVIDIA with shared memory, 12.0 or newer, when the copy fits | Prompt reading of mixture-of-experts models whose routed experts are stored as MXFP4 and have no gate, with a squared ReLU (soft-capped or not), for example NemoChonk Nano, for prompt batches of 256 tokens or more: the routed experts of the batch run in the localai.moe.fp4 node on the FP4 tensor cores, in place of the upstream MUL_MAT_ID path. The node keeps a second copy of the expert weights in its own layout, about as large as the expert weights (about 50 GB for NemoChonk Nano). The weights are read exactly: each MXFP4 block becomes a power-of-two E4M3 scale and one factor per matrix. The activations are quantized to NVFP4 (blocks of 16 values), so the logits change slightly. Auto runs it on NVIDIA GPUs that share the memory of the CPU, compute capability 12.0 or newer with the FP4 tensor-core instruction (DGX Spark), when, after the load, the free memory holds the copy of all the expert layers and 12 GiB more; otherwise it stays off, with a log line and the report row off (memory). Discrete cards are outside the Automatic rule. On applies the same memory rule on every GPU that has the FP4 tensor-core instruction. Off runs the upstream path. With the copy the automatic RAM prompt cache is smaller (NemoChonk Nano on GB10: 1.4 GB in place of 5.5 GB). Measured on NemoChonk Nano on GB10 (two loads per setting): prompts of 512, 4K and 16K tokens were read 9%, 14% and 14% faster and decode speed did not change. Against an exact reference the KLD was 1.7% (4K) and 4.0% (16K) higher than the default on prose, and 4.6% lower (4K) and 0.8% higher (16K) on code. |
| Qwen4 stream update as one operation | `localai_ext_hc_post` | `LLAMA_LOCALAI_EXT_HC_POST` | auto | NVIDIA CUDA | Prompt reading of Qwen4 models whose mix runs as the operation of localai_ext_hc_pre (the public NVFP4 file): the update of the residual streams after each block runs as one operation that the model graph builder emits, and its kernel handles four values per thread where the upstream kernel handles one. It computes the expression of the upstream kernel, so the output is bit-identical. Auto runs it on Jetson Thor, where prompts of 4K and 16K tokens were read 3.6% and 3.3% faster. On runs it on every NVIDIA GPU where localai_ext_hc_pre runs. Off runs the upstream nodes. |
| Qwen4 end of the feed-forward block as one operation | `localai_ext_ffn_post` | `LLAMA_LOCALAI_EXT_FFN_POST` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Prompt reading of Qwen4 models where localai_ext_hc_post runs (the public NVFP4 file), batches of 32 tokens or more: the weighted sum of the routed experts, the gate of the shared expert and the update of the residual streams after the feed-forward block run as one operation, so the sum and the output of the block are no longer written to memory and read again. With localai_ext_moe_fp4 the expert operation makes the sum and this operation does the rest. It computes the expressions of the upstream kernels in the same order, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On Jetson Thor prompts of 4K and 16K tokens were read 0.9% and 1.0% faster, and on NVIDIA GB10 1.8% and 2.3% faster. On runs it on every NVIDIA GPU where localai_ext_hc_post runs. Off runs the upstream nodes. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Wider int8 matrix multiplication for prompts | `localai_int8_dense_wide` | `LLAMA_LOCALAI_INT8_DENSE_WIDE` | auto | NVIDIA CUDA | Prompt batches of 128 tokens or more: the attention input projections (attn_qkv, attn_gate, attn_k, attn_v and the indexer projections) and the shared expert from layer 8 on run as the int8 matrix multiplication of localai_int8_dense, where the quantized one ran before. A model whose file keeps attn_qkv and attn_gate as separate tensors, such as the public NVFP4 file of Qwen4-35B-A3B, gains the most. This changes the numerical output: on Qwen4-35B-A3B the mean KL divergence to the default output is 0.039 at a 4K and 0.053 at a 16K context, the same top token at 93.4% and 93.4% of positions, which is as much as a change of the batch size alone gives on the same text (0.040 and 0.053). A prompt of 4096 tokens was read 4.5% faster and one of 16,384 tokens 4.0% faster on DGX Spark (GB10). Auto runs it on Jetson Thor and DGX Spark (GB10), both with unified memory, where it was measured. Every other GPU, the RTX 5090 included, keeps the quantized matrix multiplication unless it is on, because none was measured. On runs it on every NVIDIA GPU from Ampere on. Off keeps the quantized matrix multiplication. Needs localai_int8_dense to be on or Auto for the GPU. |
| Token bands for the int8 matrix multiplication of wide prompt batches | `localai_int8_dense_band` | `LLAMA_LOCALAI_INT8_DENSE_BAND` | auto | NVIDIA CUDA | Prompt batches wider than the default where the int8 matrix multiplication of localai_int8_dense runs: the tokens are taken in bands whose int8 image fits in a third of the L2 cache of the GPU, read from the device, so that each weight tile reads the activation from L2 and not from memory. Wider prompt batches (for example -ub 8192) no longer lose speed: on DGX Spark (GB10, Qwen4-35B-A3B, public NVFP4 file, one slot) a 16K-token prompt read with -ub 8192 took 3344.5 ms instead of 3559.5 ms (6.0% faster) and with -ub 16384 3507.7 ms instead of 4045.5 ms (13.3% faster). At the default batch of 2048 tokens the image fits in L2 and nothing changes. Every tile is computed with the same sums, so the output is bit-identical. Auto runs it on every NVIDIA GPU where the int8 path runs; Off keeps the upstream order of the tiles. |
| 16-bit residual streams for prompts | `localai_ext_rows16` | `LLAMA_LOCALAI_EXT_ROWS16` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt reading of Qwen4 models (the public NVFP4 file, where localai_ext_hc_pre and localai_ext_hc_post run) and of NemoChonk models, batches of 32 tokens or more: the residual streams between the layers are stored in half precision (16 bits) and no longer in 32 bits, so the operations that read and write them move half the bytes. Each value is rounded to the nearest half-precision number. This changes the numerical output: the mean KL divergence to the output with 32-bit streams is 0.020 at a 4K and 0.017 at a 16K context on Qwen4-35B-A3B, the same top token at 94.0% and 94.8% of positions, and 0.0022 and 0.0020, 98.0% and 98.1% on NemoChonk Nano. On Jetson Thor prompts of 4K and 16K tokens were read 2.8% and 2.9% faster on Qwen4 and 4.4% and 4.4% faster on NemoChonk Nano. On NVIDIA GB10 the same figures are 0.071 and 0.060, 89.2% and 90.5% on Qwen4-35B-A3B and 0.036 and 0.032, 92.4% and 93.3% on NemoChonk Nano, and prompts of 4K and 16K tokens were read 6.3% and 6.4% faster on Qwen4 and 9.0% and 9.3% faster on NemoChonk Nano. Auto and On run it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; on the measured devices, Jetson Thor and NVIDIA GB10, this change is at the level of the output changes already accepted. Other GPUs keep the 32-bit streams. Off keeps the 32-bit streams and the exact output. |
| Faster replies of NVFP4 expert models | `localai_nvfp4_mmvq_geom` | `LLAMA_LOCALAI_NVFP4_MMVQ_GEOM` | auto | NVIDIA CUDA | Reply speed of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), one token at a time: one warp reads one row of an expert matrix, where the upstream kernel lets two or four warps share a block of rows, so the weight reads come closer to the memory bandwidth. The sum of every row is added in the same order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on DGX Spark (GB10) and Jetson Thor, where decode with one stream was 3% to 4% faster on GB10 and 19% faster on Thor without a draft model, in every round, and 3% to 5% (GB10) and 2% to 8% (Thor) faster with MTP drafting. Rows longer than 2048 columns keep the upstream kernel. On runs it on every NVIDIA GPU. Off runs the upstream kernel. The RTX 5090 keeps the upstream kernel unless the option is on. |
| Faster short steps of NVFP4 expert models | `localai_ext_moe_few` | `LLAMA_LOCALAI_EXT_MOE_FEW` | auto | NVIDIA CUDA | Reply speed of mixture-of-experts models whose experts are stored as NVFP4 (the public NVFP4 file of Qwen4-35B-A3B), for steps of 1 to 8 tokens (one token of a reply, or the check of up to 7 drafted tokens): the routed experts of a layer run as one operation of three kernels where the upstream graph runs five, and the weights of an expert are read and decoded once for all the tokens of the step that use it. Each value keeps the sums of the upstream kernels in their order, so the output is bit-identical (same logits and same greedy text on Jetson Thor and DGX Spark). Auto runs it on Jetson Thor, where a step was 7% faster with 1 token, 2% with 2, 5% with 4 and 15% with 8 tokens. Steps of 9 tokens or more keep the upstream kernels. On runs it on every NVIDIA GPU. Off runs the upstream kernels. DGX Spark and the RTX 5090 keep the upstream kernels unless the option is on. |
| Faster short steps of Qwen4 | `localai_ext_hc_few` | `LLAMA_LOCALAI_EXT_HC_FEW` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Reply speed of Qwen4 models whose hyper-connection mix stores its down and inject weights as two tensors (the layout of the public NVFP4 file), for steps of 1 to 16 tokens (one token of a reply, or the check of up to 15 drafted tokens): the norm, the down and inject matmuls, the gate and the stream mix run as one operation of four to six kernels where the upstream graph runs eleven, the normalised stream is quantised once for both matmuls, and up to 8 tokens the gate and the mix run in one kernel. Each value keeps the sums of the upstream kernels in their order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices a step was 3% faster with 1 token, 4% with 2, 3% with 4 and 2% with 8 tokens on DGX Spark, and 2% to 11% faster on Thor; steps of 9 to 16 tokens were as fast as before. On runs it on every NVIDIA GPU. Off runs the upstream kernels. Discrete GPUs, the RTX 5090 included, keep the upstream kernels unless the option is on. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Faster long prompts of Qwen4 | `localai_ext_gdn` | `LLAMA_LOCALAI_EXT_GDN` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of Qwen4 models in their linear attention layers, for batches of 512 to 16,384 tokens and up to 4 sequences: the convolution of the q, k and v channels, the SiLU, the norm of q and k and the preparation of the chunks of the delta rule run as one kernel, and the recurrence reads the values as BF16, the precision it already used, instead of F32. Each value keeps the expression and the order of the kernels it replaces, so the output is bit-identical (same logits and same greedy text on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, while the prefill convolution and the NInfer delta rule are on: on Jetson Thor the chain takes 343 ms instead of 482 ms of a 16K prompt at a microbatch of 4,096, and a prompt of 4K or 16K tokens is 1.8% faster. On runs it on every NVIDIA GPU from Hopper on. Off runs the separate kernels. Discrete GPUs keep the separate kernels unless the option is on, because none was measured. |
| Drafter loaded: prompts keep the fused linear-attention chain | `localai_ext_gdn_replay` | `LLAMA_LOCALAI_EXT_GDN_REPLAY` | on | Where localai_ext_gdn runs | Prompt speed of Qwen4 models with a drafter loaded (MTP, a draft model or n-gram drafting). A context that can take back drafted tokens keeps the inputs of short batches so that it can replay them, and localai_ext_gdn did not run in such a context, so every prompt took the separate kernels. Now a prompt batch that replays no kept token, and is too long to be kept itself, runs localai.gdn as it does without a drafter: the window of the convolution is read from the history of the context and its new columns are written back there. The values are the same, so the output does not change. It acts only where localai_ext_gdn runs. Off runs the separate kernels in such a context, as before. |
| Faster long prompts of NemoChonk | `localai_ext_gdp` | `LLAMA_LOCALAI_EXT_GDP` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of NemoChonk models (Mistral 5 Nano) in their GDP layers (24 heads, three steps per token, 64 value columns), for batches of 512 to 16,384 tokens and up to 4 sequences: the convolution of the q, k and v projections with its window, the SiLU, the norm of q and k, the padding of q, of the gate and of the values to the square state, and the preparation of the chunks of the delta rule run as one kernel; the recurrence reads the 64 live value columns as BF16, the precision it already used, and writes only the live columns of the last step. Each value keeps the expression and the order of the kernels it replaces, so the output is bit-identical (the op test on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer, while the in-place convolution, the NInfer delta rule and its head layouts are on: on Jetson Thor the chain of one layer takes 6.9 ms instead of 15.9 ms at a microbatch of 4,096, and a prompt of 4K tokens is 6.9% faster, one of 16K tokens 6.2% faster; on DGX Spark (GB10) a prompt of 4K tokens is 13.1% faster, one of 16K tokens 12.9% faster. On runs it on every NVIDIA GPU from Hopper on. Off runs the separate kernels. |
| BF16 qkv rows of the linear attention layers | `localai_gdn_qkv_bf16` | `LLAMA_LOCALAI_GDN_QKV_BF16` | off | NVIDIA CUDA | Prompt reading of Qwen4 models (qwen4exp) where localai_ext_gdn runs: the int8 matrix multiplication of localai_int8_dense_wide writes the q, k and v rows of each gated delta net layer as BF16 (16 bits) instead of F32, and the chain of localai_ext_gdn reads them, so these rows move half the bytes. Each value is rounded to the nearest BF16 number before the convolution. This changes the numerical output. Only layers whose qkv projection takes the int8 path use it (from block 8 on); the other layers keep F32 rows. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU, where it was measured. Discrete GPUs keep the F32 rows unless it is on, because none was measured. On runs it wherever localai_ext_gdn and the int8 path run. Off keeps the F32 rows. |
| BF16 gate z of the linear attention layers | `localai_gdn_z_bf16` | `LLAMA_LOCALAI_GDN_Z_BF16` | off | NVIDIA CUDA | Prompt reading of Qwen4 models (qwen4exp) where localai_gdn_close_split runs the closing norm of a gated delta net layer into the int8 matrix multiplication of localai_int8_dense: the int8 matrix multiplication of the gate z writes it as BF16 (16 bits) instead of F32, and the closing norm reads those values, so the gate moves half the bytes. Each gate value is rounded to the nearest BF16 number before the sigmoid. This changes the numerical output. Only gates whose closing norm and matrix multiplications take the int8 path use it; the other layers keep F32 gates. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU, where it was measured. Discrete GPUs keep the F32 gates unless it is on, because none was measured. On runs it wherever localai_gdn_close_split and the int8 path run. Off keeps the F32 gates. |
| TMA loads for the int8 matrix multiplication of prompts | `localai_int8_dense_tma` | `LLAMA_LOCALAI_INT8_DENSE_TMA` | auto | NVIDIA CUDA, compute capability 9.0 or newer; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt reading on NVIDIA GPUs of compute capability 9.0 or newer: the int8 matrix multiplication of localai_int8_dense and localai_int8_dense_wide loads its tiles with the Tensor Memory Accelerator (TMA) instead of 16-byte copies from each thread. One producer warp asks for a whole tile of 128 tokens and 128 or 256 weight rows into a ring of stages, 8 consumer warps run the int8 sums, and one block per SM walks the output tiles, so each byte copied feeds more sums. The int32 sums and the output expression are those of the kernel it replaces, so the output is bit-identical: an F32 result has the same bits and a BF16 result is the same round to nearest. It runs where the int8 path runs, when K and N are multiples of 128; the other matrix multiplications keep the old kernel. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (Jetson Thor, DGX Spark), where it was measured: on Jetson Thor a prompt of 4K tokens is 2.4% faster and one of 16K tokens 2.1% faster. Discrete GPUs, the RTX 5090 included, keep the cp.async kernel unless it is on, because none was measured. On runs it on every NVIDIA GPU of compute capability 9.0 or newer. Off keeps the cp.async kernel. |
| int8 projections from the first block | `localai_int8_dense_early` | `LLAMA_LOCALAI_INT8_DENSE_EARLY` | off | NVIDIA CUDA, compute capability 8.0 or newer | Prompt reading on NVIDIA GPUs where localai_int8_dense or localai_int8_dense_wide runs: the int8 matrix multiplication also takes the dense projections of the first 8 blocks, which otherwise stay on MMQ. On Qwen4-35B-A3B this makes the first token of a 4K and of a 16K prompt about 3% sooner on GB10 and on Jetson Thor. This changes the numerical output: see the quality note. Off by default. The Maximum level of the prompts row turns it on for NVIDIA GPUs that share memory with the CPU at compute capability 12.0 or newer (GB10), where it was measured. Jetson Thor keeps it off, because MTP speculative decoding was slower there with it. Discrete GPUs keep the first 8 blocks on MMQ unless it is on, because none was measured. |
| Top-K of the indexer in chunks sized to the L2 cache | `localai_top_k_chunk` | `LLAMA_LOCALAI_TOP_K_CHUNK` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer | Prompt reading of models with a sparse-attention indexer that keeps the top 2,048 keys per token (NemoChonk Nano, DeepSeek V4.1): the radix Top-K of the indexer scores runs on groups of rows whose scores fit in two thirds of the L2 cache, at most 512 rows, so its four passes and the gather read the scores from the L2 instead of memory. Tables of fewer than 4,096 columns keep the upstream groups. Each row keeps the same selection and tie rule, so the output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 12.0 or newer (DGX Spark, GB10): with the prompt chunk of 4,096 tokens, a NemoChonk prompt of 16K tokens is 1.4% faster there. Jetson Thor keeps the upstream groups, because the grouped op was slower there at most shapes. Discrete GPUs keep the upstream groups unless it is on, because none was measured. On runs it on every GPU. Off keeps the upstream groups. |
| Qwen4 prompts: the stream update prepares the next mix | `localai_ext_hc_link` | `LLAMA_LOCALAI_EXT_HC_LINK` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of Qwen4 models where localai_ext_hc_pre runs, for batches of 32 tokens or more: the step that writes the hyper-connection streams after a block (localai_ext_hc_post or localai_ext_ffn_post) also computes the norm and the 8-bit copy of the streams that the next mix reads, so the next mix does not read the streams again. The output is bit-identical. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer: on Jetson Thor a prompt of 4K tokens is 2.6% faster and one of 16K tokens 1.8% faster. On runs it on every NVIDIA GPU. Off keeps the norm in the next mix. Discrete GPUs keep it off unless the option is on, because none was measured. |
| Faster replies of 1-bit models on NVIDIA integrated GPUs | `localai_q1_mmvq` | `LLAMA_LOCALAI_Q1_MMVQ` | auto | NVIDIA CUDA | Reply speed of models whose weights are stored as Q1_0, one bit per weight (the 1-bit Bonsai models), with up to 8 tokens in one step: the matrix-vector products run on the kernel of the packed ternary type PTQ1_0, which reads each block of activations once for several rows. The integer sums are the same, but the partial sums of a row are added in another order, so the last bits of the output differ. Auto runs it on NVIDIA GPUs with unified memory (Jetson, DGX Spark). On runs it on every NVIDIA GPU from Turing on. Off runs the upstream kernel. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured. |
| Faster short steps of Qwen4: one launch for the stream mix | `localai_ext_hc_few_pair` | `LLAMA_LOCALAI_EXT_HC_FEW_PAIR` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed of Qwen4 models with localai_ext_hc_few, for steps of 3 tokens or more (the check of drafted tokens, or several replies in one step): the down and inject matmuls of the hyper-connection mix run as one launch on the same quantised input, where they ran as two, so the small inject matmul runs on SMs the down matmul leaves idle. Each row keeps the sums of its own matmul kernel, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). On DGX Spark a step of 4, 8 and 16 tokens was 1.6%, 1.7% and 1.5% faster, in every prompt. On Jetson Thor, with localai_ext_hc_few_tr on, a step of 4 tokens was 2.3% to 2.8% faster and a step of 16 tokens 0.9% to 1.3% faster, and steps of 4 and 8 replies were 1.6% to 2.4% and 1.1% faster, in every prompt and every run. Steps of 1 and 2 tokens do not change. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU. Off keeps two launches. Discrete GPUs keep two launches unless the option is on, because none was measured. |
| Faster prompts of Qwen4: block selection | `localai_ext_qsa_pick` | `LLAMA_LOCALAI_EXT_QSA_PICK` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of Qwen4 models (the sparse attention over blocks of the cache): for each group of 8 prompt tokens one kernel finds the 512 best blocks of every token, lists them in block order and marks the tokens that see each block, where the upstream graph runs a top-k of six kernels over the whole score matrix and two list kernels. The selected blocks are the same, ties included, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 1.7% less time on DGX Spark and 0.8% less on Jetson Thor (microbatch 4,096). On runs it on every NVIDIA GPU. Off runs the upstream kernels. Discrete GPUs keep the upstream kernels unless the option is on, because none was measured. |
| Faster prompts of Qwen4: block scores | `localai_ext_qsa_score` | `LLAMA_LOCALAI_EXT_QSA_SCORE` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of Qwen4 models: the scores of the blocks of the cache for a prompt batch (the lightning indexer, 4 heads) run on a kernel that computes 128 blocks against 32 tokens per CUDA block and skips the tiles that the causal mask hides, where the upstream kernel computes 64 blocks against 8 tokens and every tile. Each score keeps the float operations of the upstream kernel in their order, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 1.0% less time on DGX Spark and 0.5% less on Jetson Thor than with localai_ext_qsa_pick alone (microbatch 4,096). On runs it on every NVIDIA GPU. Off runs the upstream kernel. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured. |
| Faster prompts of Qwen4: end of the block mask | `localai_ext_qsa_kv_max` | `LLAMA_LOCALAI_EXT_QSA_KV_MAX` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of Qwen4 models with localai_ext_qsa_pick: the attention over the selected blocks takes the end of each list from the selection, where it scanned the whole mask, most of which is padding, to find it, and the mask past that end is filled without reading the selection. The mask has the same values and the attention reads the same blocks, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 0.4% less time at a microbatch of 4,096 and 1.0% less at 8,192 on DGX Spark, and 0.2% less on Jetson Thor, than with localai_ext_qsa_pick and localai_ext_qsa_score. On runs it on every NVIDIA GPU that runs localai_ext_qsa_pick. Off scans the whole mask. Discrete GPUs scan the whole mask unless the option is on, because none was measured. |
| Faster short steps: one quantised copy of each layer input | `localai_ext_q8_few` | `LLAMA_LOCALAI_EXT_Q8_FEW` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed for steps of 1 to 16 tokens (one token of a reply, or the check of up to 15 drafted tokens): the matrix-vector and few-row matrix kernels quantise their input to 8 bits before each matmul, so an input that several matmuls read (the layer input of Qwen4 feeds up to eight projections) was quantised once per matmul. Now the first matmul keeps its quantised copy and the next matmuls of the same step read it. They read the bits that their own quantiser would write, so the output is bit-identical (same logits and same greedy text). On Jetson Thor, with localai_ext_hc_few_tr on, a step of 1 to 8 tokens was up to 0.8% faster and no step was slower in two rounds. Automatic runs it on NVIDIA GPUs that share memory with the CPU (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU. Off quantises the input for each matmul. Discrete GPUs keep the upstream path unless the option is on, because none was measured. |
| Faster short steps of Qwen4: fewer shuffles in the stream gate | `localai_ext_hc_few_tr` | `LLAMA_LOCALAI_EXT_HC_FEW_TR` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed of Qwen4 models with localai_ext_hc_few, for steps of 1 to 8 tokens: the gate kernel of the hyper-connection mix adds 4 dot products per token over the 32 lanes of a warp, and it added them one after the other with 5 shuffles each (80 shuffles for 4 tokens). Now it adds them together, each lane passing half of its values on at each step (16 shuffles for 4 tokens). Each sum is still made of the same additions in the same order, so the output is bit-identical (same logits and same greedy text). On Jetson Thor a step of 8 tokens was 4.4% to 4.9% faster and a step of 4 tokens 1.7% to 3.6% faster. With localai_ext_q8_few, 8 served streams on DGX Spark went from 182.4 to 185.4 tok/s in all (1.7% faster) and one stream from 61.8 to 62.0 tok/s. Automatic runs it on NVIDIA GPUs that share memory with the CPU (DGX Spark, Jetson Thor). On runs it on every NVIDIA GPU that runs localai_ext_hc_few. Off adds the sums one after the other. Discrete GPUs keep the older kernel unless the option is on, because none was measured. |
| Faster prompts of squared-ReLU experts: activation in the quantiser | `localai_ext_moe_down` | `LLAMA_LOCALAI_EXT_MOE_DOWN` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed of mixture-of-experts models whose experts have no gate and a squared ReLU, soft-capped or not (NemoChonk Nano): the activation of the experts ran as its own pass over the hidden rows, and the down product then read them again to quantise them. Now the quantiser of the down product applies the activation as it reads the up product, so the hidden rows are read once and never written. The product is the upstream code with the same tiles, and the activation and the quantiser keep the float operations of the upstream kernels, so the output is bit-identical (same logits and same greedy text on DGX Spark and Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor): a prompt of 16K tokens takes 7.0% less time on DGX Spark at a microbatch of 2,048 and 7.7% less at 4,096, and 4.0% less on Jetson Thor at 2,048. On runs it on every NVIDIA GPU. Off runs the activation as its own kernel. Discrete GPUs keep the upstream path unless the option is on, because none was measured. |
| Faster expert steps of 2 to 8 tokens: half a warp per short row | `localai_ext_moe_half` | `LLAMA_LOCALAI_EXT_MOE_HALF` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed of mixture-of-experts models for steps of 2 to 8 tokens (the check of drafted tokens, or a few replies at once): the expert matrix-vector kernel gives each row a warp of 32 lanes, and for a matrix with short rows (the down projection of the Qwen4 experts, 512 values a row) half of the lanes only added zeros. Now each half of a warp takes its own rows, 4 rows a block. Each result is the sum of the same products in the same order, so the output is bit-identical (same logits and same greedy text). On DGX Spark (SM clock 2,190 MHz), in two rounds, a step of 2 tokens was 1.0% to 1.6% faster, 4 tokens 1.8% to 2.2% faster, 8 tokens 4.1% to 4.6% faster, and 2 sequences of 4 tokens 2.1% to 2.5% faster; a step of 1 token or of more than 8 tokens runs other kernels and is unchanged. On Jetson Thor with localai_ext_moe_few off (the expert path of DGX Spark), a step of 2 tokens was 6.2% faster, 4 tokens 8.6% faster and 8 tokens 13% faster in two rounds, and 4 replies of one token each 9% faster. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer; where localai_ext_moe_few takes the experts (Jetson Thor) it has nothing to do. On runs it on every NVIDIA GPU. Off gives each row a whole warp. Discrete GPUs keep the upstream kernel unless the option is on, because none was measured. |
| Faster expert steps of 9 to 32 tokens: only the expert tiles in use | `localai_ext_moe_tiles` | `LLAMA_LOCALAI_EXT_MOE_TILES` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 12.0 or newer | Reply speed of mixture-of-experts models with NVFP4 experts for steps of 9 to 32 tokens (the check of drafted tokens for several replies at once): the expert matmul started one block for each possible tile of each token and expert pair, and with few tokens most of these blocks found no expert and stopped. Now a fixed number of blocks stays on the GPU for the whole product and takes only the tiles of the experts in use; a block copies the weights of a tile without waiting for each load, and asks the cache for the weights it reads next. Each tile runs the same operations on the same values in the same order, so the output is bit-identical (same logits on DGX Spark and on an RTX 5090). On DGX Spark (SM clock 2,197 MHz), a step of 12 to 32 tokens was 4.6% to 8.3% faster in two rounds; with drafted tokens, in three rounds, 4 streams were 3.5% to 8.8% faster and 8 streams 4.1% to 7.5% faster, and one stream, which runs other kernels, was unchanged. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 12.0 or newer (measured on DGX Spark). On runs it on every NVIDIA GPU. Off keeps the upstream launch. Discrete GPUs keep the upstream launch unless the option is on: on an RTX 5090 it measured 0.5% to 2.4% slower. The first GB10 numbers were measured with the kernel parameters set at run time, before the final version with fixed constants. The landed code (`d43e23cac8`) was then checked on a GB10 with one job: 30 of 30 logit hashes equal with the switch on and off, and drafted decode 3.2% to 12.9% faster at 4 streams and 3.3% to 9.8% faster at 8 streams in every round. One stream was within noise (the docs prompt read 5.1% and 1.7% slower in two of three rounds and equal in the third). The final code also ran on an RTX 5090 (equal hashes, op tests pass). |
| Faster greedy replies: screen the output head | `localai_ext_head_screen` | `LLAMA_LOCALAI_EXT_HEAD_SCREEN` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed of greedy replies on models whose output head is stored as Q8_0 (Qwen4), for steps of 1 to 3 tokens whose logits only feed the token pick of the GPU (no sampler reads them, no drafter loaded): the head reads a 5-bit copy of its weights made from the Q8_0 values at load, keeps only the rows that can hold the largest value, and computes those rows exactly; the other rows are minus infinity. The picked token does not change. The copy takes 350 MB of GPU memory for the head of Qwen4-35B-A3B. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on Jetson Thor). On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the full head. The full head also runs when memory is short and in every step that needs the logits. |
| Faster greedy replies: screen the output head for 2 to 8 rows | `localai_ext_head_screen_rows` | `LLAMA_LOCALAI_EXT_HEAD_SCREEN_ROWS` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | The output head screen also for steps of 2 to 8 rows: several greedy requests decoding together and the verify rows of speculative decoding (MTP). A tensor-core screen bounds every logit and only the rows that can be the largest are computed in full, with the sums of the upstream kernel, so the greedy tokens are the same (bit-identical). Greedy requests then keep the device greedy pick instead of backend sampling. At load each step width is timed on the GPU: a width whose screen is not clearly faster than the full head keeps the full head. Needs localai_ext_head_screen. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (the same rule as localai_ext_head_screen). On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the full head for these steps. Discrete cards keep the upstream path unless the option is on. |
| 2-bit sketch of the output head | `localai_ext_head_sketch` | `LLAMA_LOCALAI_EXT_HEAD_SKETCH` | off | NVIDIA CUDA and AMD ROCm (32-lane waves) | Reply speed of greedy replies at steps of 1 token with the output head screen (localai_ext_head_screen): the screen reads a 2-bit sketch of the head in place of its 5-bit copy (each row rotated by a fixed random rotation, two bits per value: 129 MB for the head of Qwen4-35B-A3B, 203 MB for NemoChonk Nano), and only the rows that can hold the largest value are computed exactly. The bound of the sketch is a probabilistic bound, not a proof: it holds except with a probability of about 2^-45 per token, so in very rare steps the picked token can differ from the full head. On Jetson Thor the screen of one token took 0.65 ms in place of 1.55 ms for Qwen4-35B-A3B and 0.98 ms in place of 2.33 ms for NemoChonk Nano. Off by default. The Maximum level of the replies row turns it on for NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer. On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Needs localai_ext_head_screen. On an AMD GPU with 32-lane waves that shares memory with the CPU (Strix Halo) there is no 5-bit copy: the sketch takes the place of the mat-vec of the full head for a reply that runs alone, and localai_ext_head_screen only has to stay not off. On Strix Halo the head of one token took 0.87 ms in place of 2.32 ms for Qwen4-35B-A3B and 1.42 ms in place of 3.68 ms for NemoChonk Nano. The Maximum level of the replies row turns it on there too. The idea is from the head sketch of gufo (MIT); no code of it is used. |
| Faster drafted replies: token pick on the GPU | `localai_verify_ids` | `LLAMA_LOCALAI_VERIFY_IDS` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed of greedy replies with speculative decoding (a drafter such as MTP, or n-gram drafting) on models with a vocabulary of 248,320 tokens (Qwen4). A verify step decodes the last token and the draft tokens of each reply (3 rows for a draft of 2), and the host then looks for the largest of the 248,320 logits of each row, one row after the other, while the GPU waits. With this switch on, the GPU picks the token of each row (up to 64 rows per step) and only the token numbers go back to the host. A row whose largest logit is tied, not a number or infinite goes back to the host sampler, so the accepted tokens are the same: the output is bit-identical. A reply with a grammar, token probabilities, a temperature, a penalty or a logit bias keeps the host pick, and so does a step that holds such a reply. On Jetson Thor (Qwen4-35B-A3B, public NVFP4 file, MTP, two boots per arm) 8 replies at once decoded 5.5% and 5.7% faster on two kinds of prompts (28.8 and 26.3 tok/s per reply, from 27.3 and 24.8), faster in every group; one reply decoded 1.5% faster on one kind and within the spread between boots on the other. On GB10 (same file and setup) 8 replies at once decoded 3.7% and 2.3% faster (41.7 and 37.8 tok/s per reply, from 40.2 and 37.0), faster in every group, and one reply decoded 1.5% and 1.4% faster. Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (Jetson Thor, GB10). Discrete GPUs keep the host pick unless it is on, because none was measured. On runs it on every NVIDIA GPU of compute capability 8.0 or newer. Off keeps the host pick. |
| Faster block-drafter replies: token pick on the GPU | `localai_verify_ids_taps` | `LLAMA_LOCALAI_VERIFY_IDS_TAPS` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Reply speed of greedy replies with a block drafter of the DFlash family (DFlash, DFlash2, DSpark) on models with a vocabulary of 248,320 tokens (Qwen4). Such a drafter reads the inputs of some target layers, and the token pick on the GPU of localai_verify_ids skipped those verify steps: the logits of every row went to the host (7.9 MB for 8 rows) and the host looked for the largest logit of each row while the GPU waited. With this switch the GPU picks the token of each verify row in those steps too. The output does not change: a row with a tie, a NaN or an infinity goes to the host sampler, as before. It needs localai_verify_ids on. Automatic: on for NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer (Jetson Thor, GB10), off elsewhere; true turns it on wherever localai_verify_ids is on, false keeps the host pick in those steps. |
| Faster prompts of Nemotron and NemoChonk models | `localai_softcap_relu_sqr` | `LLAMA_LOCALAI_SOFTCAP_RELU_SQR` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 8.0 or newer | Prompt processing of Nemotron and NemoChonk models, whose expert layers use a clamped squared ReLU: the five graph nodes (scale, tanh, scale, relu, square) run as one kernel, so the activation is read and written once instead of twice. The same float operations run in the same order, so the output is bit-identical (the same greedy text and the same logits on Jetson Thor). Auto runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 8.0 or newer. On the measured devices, DGX Spark (GB10) and Jetson Thor, prompts of 512, 4,096 and 16,384 tokens of NemoChonk Nano 95B-A7B were 5.4% to 6.3% faster on GB10 and 2.5% to 3.4% faster on Thor, in every round, and decode was unchanged. On runs it on every NVIDIA GPU. Off runs the two older fusions. On Jetson Orin the output was checked with op tests; its speed was not measured. |
| Experimental single-token MXFP4 experts for NemoChonk Nano 95B-A7B. Can change generated text. | `localai_mxfp4_gb10` | `LLAMA_LOCALAI_MXFP4_GB10` | off | NVIDIA GB10 | Uses a dedicated CUDA kernel for unfused 768 → 4096 and 4096 → 768 projections with 10 of 512 experts. |
| Hand the words of one step to all requests together | `localai_result_batch` | `LLAMA_LOCALAI_RESULT_BATCH` | on | Every backend | The tokens that one decode step makes for the running requests reach the response streams together: one lock and one wake-up per step, where upstream takes the lock and wakes every waiting stream once for each request. The tokens and their order are the same. Off sends each token at once, as upstream does. |
| No wait for an idle helper thread between words | `localai_yield_park` | `LLAMA_LOCALAI_YIELD_PARK` | auto | GPU that shares memory with the CPU | A decode step runs while a helper thread answers metrics and slot queries. When the step ends and the helper holds no task, the server starts the next step without waking the helper and waiting for its answer. The queries are answered as before and the output is the same. On by default when every GPU of the load shares its memory with the CPU. It was measured on DGX Spark and Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere, which keeps the upstream hand-over. |
| No per-step work list for the whole context on Qwen4 models | `localai_kpool_reuse` | `LLAMA_LOCALAI_KPOOL_REUSE` | on | Every backend | Models with a pooled indexer (Qwen4): each decode step built its list of the pools to compute again in new vectors with one entry for every cell of the context, and cleared them. The server now keeps these vectors from one step to the next. The pools that a step computes are the same, so the output is the same. Off allocates and clears the vectors in every step, as before. |
| Fewer slow steps with several parallel requests | `localai_kv_pad` | `LLAMA_LOCALAI_KV_PAD` | on | Every backend | With several parallel requests, the window that each step attends over is rounded up to a multiple of 256 cells, and the pool list of a Qwen4 indexer to 64 pools. Eight requests cross one of these roundings every 32 steps, and the server then builds the step again and runs it once without its captured graph: a step of +40 ms on a 55 ms step. The roundings now grow with the number of parallel requests (up to 2048 cells), so this happens about every 128 steps. The padded cells are masked, so the output is the same. One request keeps the upstream rounding. On by default on a GPU that shares its memory with the CPU (DGX Spark, Jetson Thor), where it was measured; every other load keeps the upstream rounding until it is measured there. Off uses the upstream rounding. |
| Shorter prompts with an MTP drafter: the drafter fills only its cache | `localai_mtp_prompt_lite` | `LLAMA_LOCALAI_MTP_PROMPT_LITE` | auto | Every backend; Automatic: NVIDIA or AMD with shared memory, NVIDIA 11.0 or newer | Models with a multi-token prediction (MTP) drafter: while the model reads a prompt, and after each check of drafted tokens, the drafter runs its block over the same tokens only to fill its own key, value and indexer cache, which its next drafts read. It ran the whole block, with the attention, the feed-forward network and its experts, and nothing read the result. Now it computes only what the cache needs, and it prepares this step while the model still reads the prompt. The cache holds the same values, so the drafts and the output are the same. Automatic turns it on when every GPU of the load is an NVIDIA GPU that shares its memory with the CPU, compute capability 11.0 or newer (measured on DGX Spark and Jetson Thor), or an AMD GPU that shares its memory with the CPU (a Strix Halo: the first token 1% to 2% sooner, the same decode speed, 2 rounds). On a GPU with its own memory the block costs little and a short prompt was a little slower, so Automatic keeps it off there. Off runs the whole block, as before. |
| Faster log-probabilities | `localai_fast_logprobs` | `LLAMA_LOCALAI_FAST_LOGPROBS` | auto | Every backend; Automatic: GPU that shares memory with the CPU | Replies that return log-probabilities (logprobs, top_logprobs): for every token the server built a candidate list of the whole vocabulary, took the exponential of every logit and divided every entry, about 3.8 ms per request and step on the CPU of a Jetson Thor with a 248,000-token vocabulary while the GPU waited. Now it selects the requested top tokens in one scan of the row and adds the exponentials with a vector exponential. On a Jetson Thor with Qwen4-35B-A3B, greedy replies with log-probabilities were 18% faster with one request and 48% faster with eight at once. The tokens and their order are the same; the probabilities differ in the last digits (about 2e-3 of their value at most with Qwen4) because the sum is taken in another order. In the measured replies they were lower than the exact path's by up to about 0.002. A request without log-probabilities does not change. Without the switch the server uses the exact path, which computes the same values as upstream with less work. On by default when every GPU of the load shares its memory with the CPU, where it was measured; a GPU with its own memory and a CPU load keep the exact path until they are measured. Off uses the exact path. |
| Shorter long prompts with an MTP drafter: the drafter reads only the end of the prompt | `localai_mtp_prompt_tail` | `LLAMA_LOCALAI_MTP_PROMPT_TAIL` | off | Every backend; off by default | Models with a multi-token prediction (MTP) drafter. While the model reads a long prompt, the drafter reads only the last 4096 tokens of it instead of every token, so a long prompt starts the reply sooner. The model still reads every token and checks every drafted token, so the text is the same as without this switch, apart from small numeric differences between batched and single-row steps, which can change a few tokens where two tokens are almost equally likely. It is exactly the same only with localai_exact_verify on, which makes decoding slower. Only the drafts can change: after a long prompt, drafted decoding can accept fewer tokens. A prompt with images is read whole. Off makes the drafter read every token, as before. |
| Faster prompt state saves: one pinned host buffer | `localai_state_arena` | `LLAMA_LOCALAI_STATE_ARENA` | auto | NVIDIA CUDA; Automatic: NVIDIA with shared memory, 11.0 or newer | Prompt speed on NVIDIA GPUs: the state copies of a prompt (the context checkpoints inside a long prompt, the save of a finished prompt to the RAM prompt cache and the restore of a cached prompt) use one block of host memory that is registered with the GPU once, at load, instead of registering the buffer of every copy again while the GPU waits. On a Jetson Thor with Qwen4-35B-A3B and 8 slots, the wait of a request that comes right after a finished 16K-token prompt went from 58 ms to 20 ms (the save of that prompt from 58 ms to 11 ms), and each checkpoint takes about 6 ms less. On that Thor, requests that find the server idle do not change. On a DGX Spark (GB10) the same wait went from 159 ms to 18 ms, that 16K request answered 6% sooner, and requests of 512 and 4096 tokens answered 3% to 11% sooner. The copies move the same bytes, so the output does not change. The block is the size of the RAM prompt cache plus a quarter (at least 512 MiB), at most an eighth of the host memory and half of the memory that is free after the load, and the system cannot page it out (about 9 GB on that Thor, pinned at load in about half a second). A copy that does not fit uses the previous path. Automatic runs it on NVIDIA GPUs that share memory with the CPU, at compute capability 11.0 or newer (measured on Jetson Thor and DGX Spark). On runs it on every NVIDIA GPU, also on a card with its own memory, where it was not measured. Off registers every copy, as upstream. |
| Longer MTP drafts | `localai_mtp_wide` | `LLAMA_LOCALAI_MTP_WIDE` | auto | Every backend with native MTP | Models with a multi-token prediction (MTP) head in Automatic drafting, one request at a time: a draft has up to 16 tokens instead of 6, and text that accepts few draft tokens gets drafts of two tokens instead of a rest of the drafter. The model verifies every draft token. Qwen4-35B-A3B on Jetson Thor replied 16% to 24% faster over ten prompts in a server that had already answered them once (lists 22% to 42%, series 10% to 47%, JSON 10% to 58%, code 15% to 17%, tables 4%, prose 3%), and 33% faster in the first pass. With this switch the draft vocabulary guard (`spec_vocab_trim:auto`) compares the shortlist and the full head on the same replies; `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED=0` turns that off. On a DGX Spark a draft limit of 16 was not faster, and a model with a separate MTP draft file (NemoChonk) was slower with wide drafts, so Automatic turns this on only on Jetson Thor for an MTP head inside the model file. A draft length the model sets wins. |
| Faster replies with several sequences | `localai_mmq_few_dense` | `LLAMA_LOCALAI_MMQ_FEW_DENSE` | on | NVIDIA Thor | Reply speed on Jetson Thor with 4 to 16 sequences or verify tokens in one step, for dense (not expert) weights stored as Q8_0 or Q6_K: the few-row matrix multiplication first prefetches the weight rows of its block into the cache in address order, which the upstream kernel does on DGX Spark (GB10) only. The sums and their order do not change, so the output is bit-identical. On Jetson Thor these matrix products ran 1% to 16% faster with 4 to 8 sequences. It runs for weights of 6 MiB or more: Q8_0 with up to 16 sequences, Q6_K with up to 8 sequences and rows of up to 4096 values; the other shapes measured slower or the same and keep the upstream code. Off runs the upstream kernel. Other GPUs, DGX Spark and the RTX 5090 included, are not changed. |
| Faster short-row matrix products with several tokens | `localai_mmq_few_short` | `LLAMA_LOCALAI_MMQ_FEW_SHORT` | auto | NVIDIA GB10 and Thor | Reply and prompt speed with several tokens in one step (decoding sequences, the verify batch of a draft, a small prompt chunk), for dense (not expert) weights stored as Q8_0 or Q6_K whose rows are shorter than 2048 values, such as the output projection of an attention block with a narrow inner width or the down projection of a shared expert: these rows run on the few-row matrix multiplication, where the mat-vec kernel (up to 8 tokens) and the batch kernel (9 to 24 tokens) ran before. Jetson Thor: from 4 tokens, where these matrix products ran 17% to 560% faster and models decoded up to 1.9% faster with 4 to 16 sequences; Automatic runs it there. DGX Spark (GB10): from 9 tokens, where these matrix products ran 39% to 135% faster but models ran the same within the noise, so it runs there only when the option is on. The kernels round differently, so the last bits of the output can differ. Off runs the upstream kernels. Other GPUs, the RTX 5090 included, are not changed. Not bit-identical: against the default kernels the largest relative difference of a matrix product was 2.9e-04 with 4 to 8 columns and 3.1e-07 with 9 to 24 columns; a greedy reply can differ. |
| Longer prompt chunks | `localai_prompt_chunk` | `LLAMA_LOCALAI_PROMPT_CHUNK` | auto | GPU | Prompt reading of a model on a GPU, when the batch size is the one LocalAI picked (not one you set): the batch and the micro-batch grow from 2048 to 4096 tokens, so a prompt is read in fewer chunks and a mixture-of-experts model reads its expert weights fewer times. This changes the numerical output: the kernels sum in another order for another batch size, so the last bits differ, as for any change of the batch size. The compute buffer grows with the chunk, and the memory fit counts it. A model with a batch or micro-batch of your own, an embedding model and a model on the CPU keep their sizes. Automatic turns it on on DGX Spark (GB10) for a model with one parallel slot (parallel 1) when localai_ext_moe_fp4 is on, the experts are NVFP4 and the free memory holds the second copy of the experts that this operation keeps: it reads every expert weight once per micro-batch, and with it prompts of 4K and 16K tokens of Qwen4-35B-A3B were read 6.9% and 6.0% faster. Automatic also turns it on for a model with the batch of 2048 that LocalAI picks, on NVIDIA GPUs that share memory with the CPU at compute capability 11.0 or newer, when the architecture of the model is one where it was measured (Qwen4 and NemoChonk): on DGX Spark (GB10) prompts of 4K and 16K tokens were read 6.5% and 5.1% faster on Qwen4-35B-A3B and 7.6% and 8.6% faster on NemoChonk Nano, and on Jetson Thor 11.7% and 11.3% faster on Qwen4-35B-A3B and 10.6% and 11.1% faster on NemoChonk Nano. T On sets the longer chunk on every GPU and for any number of slots, and with several slots it runs only in steps where no slot decodes while localai_prompt_chunk_slots is on. |
| Longer prompt chunks with several slots | `localai_prompt_chunk_slots` | `LLAMA_LOCALAI_PROMPT_CHUNK_SLOTS` | auto | GPU | Prompt chunk of a load with several parallel slots (paged serving gives 8 to a model that does not set parallel). The longer prompt chunk of localai_prompt_chunk runs only in steps where no slot decodes. While one or more slots decode, a step holds at most the batch the load had before the chunk (2048 tokens), so the gap between the tokens of the decoding slots stays as it is without the chunk. Automatic is on: the Automatic rule of localai_prompt_chunk (localai_ext_moe_fp4 on DGX Spark, NVFP4 experts, enough free memory) then also applies to loads with several slots, and an explicit chunk (localai_prompt_chunk on, or the Maximum level) is held back in steps with decoding slots. Off keeps the earlier behaviour: Automatic needs one slot, and an explicit chunk runs in every step. No effect when localai_prompt_chunk gives no longer chunk. |
| One-stream drafting with an MTP head | `localai_mtp_one_stream` | `LLAMA_LOCALAI_SPEC_MULTI_STREAMS` | auto | DGX Spark (GB10) and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file | A model with a multi-token prediction (MTP) head inside its file, one request at a time: the drafter drafts a fixed 3 tokens at every step and does not rest, as it already does for several requests, where before it timed three drafting arms and rested between them. The model verifies every draft token. Qwen4-35B-A3B NVFP4 on a DGX Spark, one request: documents 22%, conversation 42%, structured text 11% and prose 8% faster, and the speed varies 0.5% from round to round instead of up to 25%. With 4 and 8 requests the speed is between 3% lower and 7% higher. Automatic turns it on on a GB10 and on an AMD GPU that shares memory with the CPU (a Strix Halo), for a model with its MTP head inside the file and no draft length set; discrete GPUs, Jetson Thor and block drafters keep their defaults. On a Strix Halo (AMD, shared memory) with Qwen4-35B-A3B IQ2_XS, one request, three 512-token prompts, 2 rounds: documents 92.1 tokens per second against 76.5 for the earlier Automatic mode (20% faster; stock llama.cpp MTP with 2 drafted tokens 84.9 and with 3 tokens 91.0, measured in another run), structured text 100.3 against 98.9 (1% faster; stock 87.3 and 87.5), 4 requests 8% faster in total. false goes back to the earlier behaviour (the variable is then 2). |
| Paired probes for the draft vocabulary of an MTP head | `localai_mtp_vocab_paired` | `LLAMA_LOCALAI_SPEC_VOCAB_PAIRED` | auto | DGX Spark (GB10), Jetson Thor and AMD GPU that shares memory with the CPU, a model with its MTP head inside the file (GB10 and Jetson Thor also with the head in a separate draft file) | The guard of the draft vocabulary of an MTP head decides between the short list of tokens (1.0 ms per drafted token) and the full head (2.7 ms). With paired probes it tries both heads on the same replies, in turns of 4 steps, so the choice no longer depends on which text came first; the full head must be 10% faster to win. The model verifies every draft token. With the one-stream drafts on a DGX Spark, one request, it is part of the gain of localai_mtp_one_stream (paired probes alone: +9% to +18% on three kinds of text). On a Strix Halo it is part of the gain of the same switch. Automatic turns it on on a GB10, on an AMD GPU that shares memory with the CPU and, with localai_mtp_wide, on Jetson Thor for a model with its MTP head inside the file, and for a model whose MTP head is a separate draft file (NemoChonk) on NVIDIA GPUs that share the memory of the CPU (compute capability 11.0 or newer). On Jetson Thor, NemoChonk with a separate MTP file, the earlier windows already held the short list for most of a run, so the change is small there (one stream, documents 4% faster, structured text level; four streams within the spread of the runs). A GPU with its own memory keeps the windows for a separate draft file. false keeps the windows that compare the heads one after the other. |
| Measured MTP draft length | `localai_mtp_len_tune` | `LLAMA_LOCALAI_SPEC_LEN_TUNE` | auto | NVIDIA GPU with its own memory, a model with its MTP head inside the file | A model with a multi-token prediction (MTP) head inside its file: the number of tokens the drafter proposes in a step is measured on your machine instead of fixed. The server times its steps at the current length and, now and then, at one token longer and one shorter, follows how many draft tokens the model accepts at each position, and moves to the length with the most predicted tokens per second. A single request also drafts the way several requests do, without resting the drafter, and the guard of the draft vocabulary compares its two heads on the same replies. The model verifies every draft token, so the output does not change. Qwen4-35B-A3B NVFP4 on an RTX 5090, one request, 3 rounds: decoding 18% faster than stock llama.cpp MTP with a 512-token prompt and 13% faster with a 4K prompt, where the earlier Automatic mode was 8% and 3% slower. With 4 and 8 requests it is equal to stock llama.cpp MTP or faster. Automatic turns it on when every GPU of the load is an NVIDIA card with its own memory, for a model with its MTP head inside the file and no draft length set; Jetson Thor and DGX Spark keep their fixed lengths and other GPUs keep automatic mode. false goes back to automatic mode. |
| MTP draft length per round | `localai_draft_window_price` | `LLAMA_LOCALAI_SPEC_WINDOW_PRICE` | off | Any GPU, a model with its MTP head inside the file | A model with a multi-token prediction (MTP) head inside its file: the server picks the number of draft tokens of each decoding round instead of one fixed length. It times rounds of each length on your machine, follows how often the model accepts the draft token at each position, and drafts the length with the most expected tokens per second, the same length for every request of the round. The length the server drafts without this setting stays as a floor: now and then a few rounds draft it, and when they are faster the server goes back to it for a while. The model verifies every draft token. It acts from 2 requests at a time; one request keeps its length. It is off by default: on an RTX 5090 it decoded 3% to 13% slower than the measured length. true turns it on, and a draft length you set turns it off. |
| MTP draft length by acceptance | `localai_draft_accept_gate` | `LLAMA_LOCALAI_SPEC_ACCEPT_GATE` | off | Any GPU, a model with its MTP head inside the file | A model with a multi-token prediction (MTP) head inside its file drafts a fixed number of tokens per round on some devices. With this switch the drafter drafts a longer window (5 tokens) while the measured acceptance of the first two draft positions is high (about 0.84 or more, for example on structured output) and returns to the fixed length when it falls (about 0.79 or less). The model verifies every draft token, so each emitted token is the model's own choice. Off by default. A draft length that you set turns it off. The window price (`localai_draft_window_price`) replaces it when both are on. |
| DFlash drafts for one request | `localai_dflash_one_stream` | `LLAMA_LOCALAI_DFLASH_ONE_STREAM` | auto | Any GPU, a DFlash-family drafter; Automatic: NVIDIA with shared memory, 11.0 or newer | A DFlash-family drafter (spec_type draft-dflash2 and the like), one request at a time: the drafter drafts 3 tokens at every step, 7 while the first two draft positions are accepted at about 0.84 or more (for example on structured text), and does not rest, where before automatic mode timed its drafting arms and rested the drafter between them (on structured text 40% of the steps were plain steps). The model verifies every draft token. Several requests keep their own rule. Automatic turns it on for a GPU that shares memory with the CPU (NVIDIA, compute capability 11.0 or newer) when no draft length is set; discrete cards keep the arms until they are measured. false keeps the arms. |
| Quantized copy of the drafter | `localai_draft_quant` | `LLAMA_LOCALAI_DRAFT_QUANT` | auto | Any GPU, a drafter file with full-precision matrices; Automatic: NVIDIA with shared memory, 11.0 or newer | A drafter file with full-precision matrices (BF16 or F16, at least a quarter of its weight bytes), for example a DFlash-family drafter or an MTP draft model that you give as the draft model: the server quantizes those matrices once to Q8_0, keeps the tensors that are already quantized or F32 as they are, and loads that copy. The drafter reads its weights at every drafted round, so the smaller copy is faster: a DFlash2 drafter of Qwen4-35B-A3B goes from 754 MiB (BF16) to 401 MiB, and one request decoded 3.5% to 4.8% faster on Jetson Thor, with the same greedy reply in 24 of 24 prompts. A NemoChonk Nano MTP draft file, with BF16 attention, head and embedding and MXFP4 experts, gets Q8_0 copies of its BF16 matrices and keeps its experts. The model verifies every draft token, so each emitted token is the model's own choice. The copy is written to a folder named .localai-draft-cache next to the drafter file, with a hash of the source file and the type in its name. A second file next to it holds the hash of the copy, which the server checks at every load. It costs the disk of the copy, which is smaller than the drafter file, and some seconds at the first load. Any error loads the original file. A drafter that is mostly quantized is loaded as it is. Automatic turns it on for a GPU that shares memory with the CPU (NVIDIA, compute capability 11.0 or newer); other GPUs load the file as it is until they are measured. false loads the file as it is. |
| Temperature sampling on the GPU | `localai_gpu_sample_temp` | `LLAMA_LOCALAI_GPU_SAMPLE_TEMP` | auto | GPU that shares memory with the CPU | Replies with a temperature above 0 and the usual filters (top-k, top-p, min-p): the GPU picks the token, so a step no longer copies the logits of the whole vocabulary to the CPU and samples there. On Jetson Thor that CPU work cost 0.7 ms per step for one request and 2.9 ms for four; the GPU does it in under 0.1 ms. Reply speed at temperature 1.0 was 3 percent faster with one request and 7 percent faster with four, the same as at temperature 0. A request with a penalty, a grammar, a logit bias, XTC, typical-p, Mirostat, DRY, top-n-sigma or token probabilities keeps the CPU path, as do more than 8 requests at once and a model that drafts (MTP or a draft model). The seeded token can differ from the CPU token in a few draws, because the GPU adds in another order; the distribution is the same. On by default when every GPU of the load shares its memory with the CPU. It was measured on DGX Spark and Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere. |
| Penalties on the GPU | `localai_gpu_sample_penalty` | `LLAMA_LOCALAI_GPU_SAMPLE_PENALTY` | auto | GPU that shares memory with the CPU | Replies with a repeat, frequency or presence penalty and a penalty window of 1 to 1024 tokens (several model families set a presence penalty by default): the GPU applies the penalty and picks the token, so a step no longer copies the logits of the whole vocabulary to the CPU and samples there. A request with DRY, XTC, typical-p, Mirostat, top-n-sigma, a logit bias, a grammar or token probabilities keeps the CPU path, as do a larger window, more than 8 requests at once and a model that drafts (MTP or a draft model). A presence or frequency penalty gives the same token as the CPU; with a repeat penalty the GPU multiplies by the inverse where the CPU divides, so in a rare near tie the other token can win. On by default when every GPU of the load shares its memory with the CPU. It was measured on NVIDIA GB10, Jetson Thor; the same rule also covers Jetson Orin, AMD APUs and integrated GPUs under Vulkan, where it was not measured. Off elsewhere. |
| Read long prompts beside the replies (prototype) | `localai_prompt_lane` | `LLAMA_LOCALAI_PROMPT_LANE` | off | Every backend | Reply speed while a long prompt is read: a prompt of 4096 tokens or more, with nothing to reuse, that arrives while other requests write their replies is read in a second context on the same model, on a thread of its own, beside the decode steps of the other requests, and then moved into its slot. The replies slow down less during the read. On a GPU that shares memory with the CPU, with three replies and a 16K-token prompt (Qwen4-35B-A3B), they kept 44 percent of their speed instead of 12 percent at the default share of 0.45, and the prompt took about 3 percent longer. It costs a second context: memory for the context of one slot and its compute buffer, and a host buffer for the move (at most 1 GiB). The normal path stays for a prompt read alone, a shorter prompt, a prompt that reuses a cached prefix, a prompt with images or audio, a model with one slot, a draft model or an MTP head, LoRA adapters and the MoE cache. Context checkpoints are made at the same places as on the normal path. A prototype, off by default on every device; true turns it on. |
| Exact rows in a small batch (opt in, costs decode speed) | `localai_exact_verify` | `LLAMA_LOCALAI_EXACT_VERIFY` | off | NVIDIA CUDA; off by default | Exact verify: each row of a small batch (2 to 64 rows, such as the verify rows of speculative decoding) gets the same bits as the same token decoded alone, so with one reply at a time a greedy reply with a drafter (MTP, DFlash2) is the same as without one: 24 of 24 replies on Jetson Thor with Qwen4-35B-A3B. Several replies decoded at once can still differ. Off by default on every device, and Maximum does not turn it on. It costs decode speed: with MTP, one reply was 38% to 43% slower on Jetson Thor and 23% to 24% slower on NVIDIA GB10, eight replies at once 52% to 61% slower; without a drafter, 20% (Thor) and 11% (GB10) slower. |

The backend reads each patch's variable once per process, so it sets the
variable from the option before it loads the model. A change applies the next
time the model loads. A variable that is already set in the environment of
LocalAI wins over the option.

The Qwen4 extension switches (the `localai_ext_*` rows) only act on the default
F32 activations. When llama.cpp runs with `--act-type bf16`, the extension steps
decline and the upstream graph runs, whatever the switch says.

On a single CUDA GPU with compute capability 12.0, such as an RTX 5090,
`localai_fast_sample` can also select the next token on the GPU. This
requires four to eight independent greedy decode rows and a vocabulary
of 248,320 tokens. Qwen4 defaults to temperature 1. Set temperature
to 0 for greedy decoding. Requests for log probabilities, constrained sampling
and active speculative decoding keep the usual path. The default
n-gram drafter can pause while several requests generate. GPU selection
can run during that pause. Set `localai_fast_sample:false` or `LLAMA_LOCALAI_FAST_SAMPLE=0` to disable
both GPU selection and the faster CPU sampler.

The default of **Quicker reading of long prompts** and
**Quicker prompt reading for some model designs** is **Auto**:
LocalAI enables both changes on GB10 (DGX Spark). On an RTX 5090,
changing tile order affected Qwen4 output. Changing attention padding
gave inconsistent prompt speeds and changed some greedy replies on
Qwen2.5 1.5B Q4_K_M. **On** enables the selected change on every NVIDIA
GPU. **Off** uses the upstream kernel. Compare prompt throughput and
generated text on your model before enabling either switch.

The default of **Faster mixture-of-experts models under load** is **Auto**, not on. The patch is
faster only for MXFP4 and Q5_0 experts on a GB10 (DGX Spark), so those are the cases
Auto turns it on for. On a Thor it was slower for every type, and on a GB10
slower for Q2_K and IQ4_XS, so **On** is for testing: it runs the patch for
every supported type on every NVIDIA GPU. **Off** runs the upstream code
everywhere.

**Separate gate reads for short rows** defaults to **Auto**. It runs on
Jetson Thor. On NVIDIA Ampere or newer, it runs for dense Q4_K rows with
1536 values and for dense Q3_K or IQ4_XS rows with 2048 values. The device
report shows whether the GPU qualifies. The kernel also checks the weight
shape. On an RTX 5090, Qwen2.5 1.5B Q4_K_M decoded about 1% faster.
Qwen2.5 3B Q3_K_M and IQ4_XS decoded about 2% to 3% faster.
The same models on GB10 showed no clear gain.

**Faster replies from more small models on Jetson Thor** changes the
short-row cutoff. **Auto** enables it only on Jetson Thor because it
slowed decode by 1% to 3% on GB10 in several tests. For either switch,
**On** requests the change wherever the kernel supports short rows.
**Off** restores upstream behavior.

**Faster decoding of mixture-of-experts models on Jetson Thor** is **Auto** as well: it runs only on a Jetson Thor. It changes the
launch geometry of the mat-vec kernel for single-token decode matmuls of
mixture-of-experts models with Q5_K, Q6_K and Q8_0 weights. A row is summed in
another order, so plain decode can differ from upstream in the last bits of a
result (MTP output was identical). It has not been measured on a GB10. **On**
runs it on every NVIDIA GPU; **Off** (`localai_mmvq_geom:false` or
`LLAMA_LOCALAI_MMVQ_GEOM=0`) runs the upstream geometry. Off also lets the upstream
group launch of mat-vecs that read one input run on NVIDIA Hopper and newer
(RTX 5090, RTX PRO 6000, H100); Auto keeps it off there and on Jetson Thor, so
the tuned launch and the weight staging are not replaced.

**Faster decoding of several requests on DGX Spark and Jetson Thor** is **Auto** too:
it runs only on a DGX Spark (GB10) or a Jetson Thor. **On** runs it on every GPU;
**Off** (`localai_li_small_tile:false` or `LLAMA_LOCALAI_LI_SMALL_TILE=0`) runs the
upstream kernels.

In YAML, the options of the **Upstream llama.cpp** profile:

```yaml
options:
  - localai_mmq_stream_k_order:false
  - localai_fa_ncols2:false
  - localai_pdl_stage:false
  - localai_mmq_few_start:false
  - localai_moe_group_small:false
  - localai_drop_page_cache:false
  - localai_fast_sample:false
  - localai_graph_arenas:false
  - localai_split_gate:false
  - localai_small_k_inclusive:false
  - localai_mmvq_geom:false
  - localai_li_small_tile:false
  - localai_rdna35_q6k_mmq:false
  - localai_rdna35_fa_wmma_nogqa:false
  - localai_moe_reduce_order:false
  - localai_metal_moe_fewrow:false
  - localai_metal_fa_gqa:false
  - localai_moe_stream:false
  - localai_mmq_fused_iq:false
  - localai_fa_q4_0_rows:false
  - localai_ngram_auto:false
  - localai_mtp_lookup:false
  - localai_mmq_group:false
  - localai_gdn_mma:false
  - localai_ssm_conv_prefill:false
  - localai_direct_pack:false
  - localai_expert_pf:false
  - localai_moe_groups:false
  - localai_int8_dense:false
  - localai_glue:false
  - localai_gdn_ninfer:false
  - localai_gdn_heads:false
  - localai_qkv_conv:false
  - localai_qkv_conv_replay:false
  - localai_gdn_close_split:false
  - localai_attn_glue:false
  - localai_prefill_fusion:false
  - localai_ext_hc_pre:false
  - localai_ext_hc_gate_mma:false
  - localai_ext_hc_gate_tile:false
  - localai_ext_moe_fp4:false
  - localai_ext_moe_mxfp4:false
  - localai_ext_hc_post:false
  - localai_ext_ffn_post:false
  - localai_int8_dense_wide:false
  - localai_int8_dense_band:false
  - localai_ext_rows16:false
  - localai_nvfp4_mmvq_geom:false
  - localai_ext_moe_few:false
  - localai_ext_hc_few:false
  - localai_ext_gdn:false
  - localai_ext_gdn_replay:false
  - localai_ext_gdp:false
  - localai_gdn_qkv_bf16:false
  - localai_gdn_z_bf16:false
  - localai_int8_dense_tma:false
  - localai_int8_dense_early:false
  - localai_top_k_chunk:false
  - localai_ext_hc_link:false
  - localai_q1_mmvq:false
  - localai_ext_hc_few_pair:false
  - localai_ext_qsa_pick:false
  - localai_ext_qsa_score:false
  - localai_ext_qsa_kv_max:false
  - localai_ext_q8_few:false
  - localai_ext_hc_few_tr:false
  - localai_ext_moe_down:false
  - localai_ext_moe_half:false
  - localai_ext_moe_tiles:false
  - localai_ext_head_screen:false
  - localai_ext_head_screen_rows:false
  - localai_ext_head_sketch:false
  - localai_verify_ids:false
  - localai_verify_ids_taps:false
  - localai_softcap_relu_sqr:false
  - localai_result_batch:false
  - localai_yield_park:false
  - localai_kpool_reuse:false
  - localai_kv_pad:false
  - localai_mtp_prompt_lite:false
  - localai_fast_logprobs:false
  - localai_mtp_prompt_tail:false
  - localai_state_arena:false
  - localai_mtp_wide:false
  - localai_mmq_few_dense:false
  - localai_mmq_few_short:false
  - localai_mtp_one_stream:false
  - localai_mtp_vocab_paired:false
  - localai_mtp_len_tune:false
  - localai_draft_window_price:false
  - localai_draft_accept_gate:false
  - localai_dflash_one_stream:false
  - localai_draft_quant:false
  - localai_prompt_chunk:false
  - localai_prompt_chunk_slots:false
  - localai_gpu_sample_temp:false
  - localai_gpu_sample_penalty:false
  - localai_prompt_lane:false
  - localai_exact_verify:false
```

A model with none of these options has every row on **Automatic**.

### Paste a command

In the **Runtime tuning** section, paste the command in **Paste a llama-server
command** and press **Fill the form**. LocalAI reads the text and writes what it
found into the fields. The section lists the settings that changed, with
**Undo**.

- The text is only split into words, with the quoting rules of a POSIX shell.
  Nothing is run, and `$(...)`, backticks and `;` are plain text.
- Flags with a first-class key go to that key.
- Flags without one stay in `options` as raw entries. They are also listed as
  unmapped, so you see what was not turned into a field. **Remove** drops one.
- Flags that LocalAI sets itself (`--host`, `--port`, `--api-key`, `-hf` and
  similar) are listed as ignored, with the reason, and are not kept.
- A value that does not fit (for example `-c abc`) is listed as unmapped with the
  reason and is not kept. **Keep as raw option** adds it to `options` as written.
- A model path in `-m` maps to `parameters.model`. LocalAI expects a file
  name inside the models directory, so the editor warns about a path. The editor
  keeps the model's own file and shows the one of the command with **Use this
  file**.

The editor also shows a live preview of the command that matches the form.
The preview is text for you to read. It is never run.

### Tensor placement

Placement is opt-in. LocalAI never adds an `-ot` entry for you, and a model
without one loads as before.

On a model with mixture-of-experts layers (`ffn_*_exps` tensors), you can keep
the large expert tensors in system memory and the rest on the GPU. The
**Tensor placement** group of the editor offers three presets, a **Custom
regex** box for any other pattern, and shows the value it writes:

| Preset | Result |
|---|---|
| Experts on the CPU, all layers | `-ot:\.ffn_.*_exps.*=CPU` |
| Experts on the CPU for some layers, for example `0-6,18-23` | `-ot:blk\.([0-6]\|1[89]\|2[0-3])\.ffn_.*_exps.*=CPU` |
| First N layers fully on the GPU, experts of the rest on the CPU | the pattern matches layer N and higher |

Ranges are sorted and merged, and layers run from 0 to 999. If you give the
number of layers, the last preset writes a range, such as `8-23`. The generated
patterns contain no comma, because `llama-server` splits the value on commas.

When you open a model, the editor shows the picker for a pattern that LocalAI
generated. Any other pattern is shown as raw text.

## API

These routes need an administrator. The LocalAI Assistant has the same
operations as the `parse_engine_command` and `preview_engine_command` tools.

| Route | Purpose |
|---|---|
| `GET /api/engines` | The registered engines: id, name, binary, the backend names each serves, and the capabilities. With `?backend=<name>`, only the engine that serves that backend. An empty name is a model with no backend. |
| `GET /api/engines/{engine}/settings-schema` | The schema of one engine: the flag table (key, target, YAML path, option name and aliases, CLI spellings, type, allowed values, named values, limits, default, doc line, group, and `localai_only` for an option with no command-line flag), the groups, the combined controls, the presets (with `profile: true` for a quick setup, `set: concurrency` and `streams` for a concurrency setup, `set: promptCache` for a prompt cache setup, `set: patches` for the LocalAI speed patches profile, and `memory` for the values per memory kind, with `min_memory` for the device memory a profile needs, a floor the editor enforces, and `min_host_memory` for the system memory it asks for, a warning the editor shows), `memory` (the memory kinds, the fallback kind, the fit fraction and the advice per control), `behaviors` (each with `picks`, a set to one of its profiles, `batch` for the batch set and `speed:<row>` for a speed row level, and `long_context`), the reserved options, the `estimate` map, the capabilities, and `drafting` for an engine with that capability (the kind and model keys, the off kind, the streams option and the modes). |
| `POST /api/engines/{engine}/parse-command` | Needs `command-line`. Body `{"command": "..."}`. Returns `fields`, `options`, `unmapped` and `warnings`, plus `placements` for an engine with `tensor-placement`. |
| `POST /api/engines/{engine}/command-preview` | Needs `command-line`. Body `{"config": {...}}` with model YAML keys. Returns `{"command": "...", "warnings": []}`. |
| `POST /api/engines/{engine}/placement` | Needs `tensor-placement`. Body `{"placement": {...}, "layers": "0-6,18-23"}` returns the `options` entry. Body `{"option": "-ot:..."}` returns its structured form, or `raw: true`. |

An unknown engine returns status 404. An operation of a capability that the
engine does not have returns status 400.

```bash
curl -s http://localhost:8080/api/engines/llama-cpp/parse-command \
  -H "Authorization: Bearer $LOCALAI_API_KEY" -H "Content-Type: application/json" \
  -d '{"command": "llama-server -m model.gguf -c 8192 -ngl 99 -fa on"}'
```

A command longer than 16 KiB is refused with status 413. A command with an
unclosed quote is refused with status 400.
