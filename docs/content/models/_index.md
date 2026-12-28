+++
disableToc = false
title = "Model Gallery"
linkTitle = "Models and backends"
weight = 5
description = "Browse and install models from the model gallery, with the web interface, the CLI or the API."
keywords = ["models","gallery","install model"]
+++

The model gallery is a curated collection of models configurations for [LocalAI](https://github.com/mudler/LocalAI) that enables one-click install of models directly from the LocalAI Web interface.

To see what the models can do, such as text, speech, images and video, see [What models can do]({{% relref "/models/capabilities" %}}). For engines with their own page, see [Engines]({{% relref "/models/engines" %}}). To fine-tune or quantize a model, see [Train and quantize]({{% relref "/models/training" %}}).

You can browse the available models on the **Models** page of the web interface, list them with `local-ai models list`, or read the [gallery index](https://github.com/mudler/LocalAI/blob/master/gallery/index.yaml) on GitHub.

LocalAI to ease out installations of models provide a way to preload models on start and downloading and installing them in runtime. You can install models manually by copying them over the `models` directory, or use the API or the Web interface to configure, download and verify the model assets for you. 


{{% callout style="note" %}}
The models in this gallery are not directly maintained by LocalAI. If you find a model that is not working, please open an issue on the [main LocalAI repository](https://github.com/mudler/LocalAI/issues).
 {{% /callout %}}

{{% callout style="note" %}}
GPT and text generation models might have a license which is not permissive for commercial use or might be questionable or without any license at all. Please check the model license before using it. The official gallery contains only open licensed models.
 {{% /callout %}}

## How it works

Open **Models** in the WebUI. It is the canonical page for a model's complete
lifecycle and has two views:

- **Explore** browses configured galleries and installs models. It is one
  dense table: each row shows the model's size, a bar for the memory it needs at
  the chosen context length, and the headroom in words ("3.7 free", "+1.5 on
  CPU", "0.9 over"). Select a row to open the details beside the table: the
  fit on this machine, VRAM by context length, variants, files, links, tags
  and licence. With no row selected, the table takes the full width. This is
  the default view.
- **Installed** lists local model configurations in the same table, with their
  running, idle, disabled, pinned, and distributed state and their size on disk.
  Load or stop a model from its row, or select it to edit its configuration,
  open a supported use case, inspect backend logs, or remove it.

The page header holds the view switcher (**Explore**, **Installed** and, for an
administrator, **Remotes**), the host chip and **Add model**. **Add model**
opens a menu: **Write a configuration** opens the model editor, **Import a
model** imports from a Hugging Face reference, a URL or a path on the host, and
**Connect a remote** (administrators only) adds models that run on another
server. The host chip shows the free space on the models disk. Select it to see
**Your host**: the GPU, the memory and the disk, **Free up space**, and in
Explore the models that fit this machine best.

Under the header, one toolbar row holds the controls of the view:

- The library menu (**All libraries**) picks one model library or one online
  source, and opens **Manage libraries** and the search **Sources**.
- The search box. Press `/` to go to it.
- **Context** (Explore only) sets the context length that sizes and fit are
  estimated at.
- **Filters** opens the switches (**One row per model**, **GGUF only** for an
  online source, **Fits in memory** or **Fits in GPU**), the use cases with the
  number of models each one matches, and the backend. In Installed, it holds
  the state filter. The button shows how many filters are on, and the line
  under the toolbar shows one chip for each, with an **x** to remove it. On a
  phone, **Filters** opens a sheet that also holds the library menu, the
  context length and the row density.
- The density button switches between comfortable and compact rows (key `d`).

The keyboard button under the table, or the `?` key, lists the keyboard
shortcuts.

Both views store the view, search, filter, and selection in the URL. Installing
from Explore does not move you away from the catalog; the entry updates in place
when the operation finishes.

### Nemotron 3.5 Bolt E4B

[Nemotron 3.5 Bolt E4B](https://huggingface.co/nvidia/NVIDIA-Nemotron-3.5-Bolt-E4B-BF16)
is NVIDIA's Gemma 4 E4B fine-tune for conversational assistants and tool use.
The llama.cpp entries include Unsloth's UD-Q4_K_XL and UD-Q8_K_XL builds,
the F16 vision projector, and a 32,768-token default context.

Install with automatic variant selection:

```bash
local-ai models install nemotron-3.5-bolt-e4b-q4
```

To select a build explicitly, use `--variant nemotron-3.5-bolt-e4b-q4`
or `--variant nemotron-3.5-bolt-e4b-q8`.

### MiniCPM-V 4.7 1B

[MiniCPM-V 4.7 1B](https://huggingface.co/openbmb/MiniCPM-V-4.7-1B)
supports text chat and image understanding through the llama.cpp backend.
The gallery includes official Q4_K_M, Q5_K_M, Q6_K, and Q8_0 GGUF builds.
Each build includes the F16 vision projector and uses an 8,192-token default context.

Install the family with automatic variant selection:

```bash
local-ai models install minicpm-v-4_7-1b-q4
```

Select a specific build with `--variant minicpm-v-4_7-1b-q4`,
`--variant minicpm-v-4_7-1b-q5`, `--variant minicpm-v-4_7-1b-q6`,
or `--variant minicpm-v-4_7-1b-q8`.

### Repairing an existing model configuration

Gallery template updates do not rewrite YAML files for already installed models.
If an older installation puts `context_size`, `f16`, or `mmap` under
`parameters`, move those fields to the YAML root. LocalAI reads them at the
root; nested copies are ignored. Keep `model` and sampling options under
`parameters`.

For example, the relevant fields in `models/qwen3-vl-4b-thinking.yaml` should be:

```yaml
context_size: 8192
f16: true
mmap: true
parameters:
  model: Qwen3-VL-4B-Thinking-Q4_K_M.gguf
```

Back up the installed YAML before editing it, preserve its other settings, and
remove the misplaced nested copies. Use your configured models directory if it
is not `models`. Preserve model-specific context values: `supra2-100m-instruct`
uses `2048`, while `shieldstral-1.0-3b` and `shieldstral-1.0-3b-q8` use `32768`.
Restart LocalAI after editing so it reads the repaired configuration and reloads
the model. You do not need to download the weights again.

To take the configuration the gallery entry has now, upgrade the model (see [Model updates]({{% relref "/models/model-updates" %}})) with
only its configuration: `POST /api/models/upgrade/{name}` with
`{"config_only": true}`. The upgrade keeps the keys you edited unless you choose
the gallery's value, stops the model, loads the new configuration as a check,
and puts the old one back when the check fails. The older
`POST /api/models/config/{id}`, which rewrote the configuration at once, was
removed: it answers `410 Gone` with a `Link` header to the upgrade route for one
release.

### A model's own page

Every model also has a page of its own at `/app/models/<name>`, so it can be
linked. Open it with the arrow at the end of a row, a double click on the row,
or `o` on the selected row. On a phone, a tap on a row opens it. The details
beside the table stay as the quick look.

The title block names the model and holds the main action: **Install**, with a
chevron to choose which build to install, or **Load** and **Stop** with a menu
for an installed model (disable, pin, edit configuration, logs, delete). A strip
under it answers three questions: whether the model fits this machine, what it
does, and what installing leaves free on the models disk (or its state, when it
is installed). The tabs are:

- **Overview**: the description, backend, licence, largest context, tags, links
  and a memory bar. For an installed model it also shows its state, the pages it
  opens in, and which agents, agent tasks, failover chains and aliases name it.
  In a cluster it also lists the workers that run the model, with a link to each,
  and the model's placement rule with **Edit rule**, or **Add rule** when it has
  none. A single-node install shows neither.
- **Fit and memory**: the verdict in words, a context size selector, the memory
  bar split into weights and the part that grows with context, and a chart of the
  memory needed at each context size against the memory this machine offers.
  When a model has several builds, pick the build to see its own figures.
- **Variants and files**: the builds with their size and fit, and the files the
  chosen build downloads. Install any build from its row.
- **Usage and history**, **Configuration** and **Logs**, for installed models.
  LocalAI does not record requests, timings, loads or configuration changes for
  each model, so the usage tab lists what it cannot show yet instead of an empty
  chart. The same tab lists the files the model uses on disk, with their size,
  the other models that use them, and any file the configuration names that is
  not on disk (see [Disk and cleanup](#disk-and-cleanup)). For llama.cpp and ik-llama-cpp, Configuration includes the [Placement]({{% relref "/models/model-configuration" %}}#placement)
  section. Logs is the backend log viewer of the Admin section.

The page reads the same lists as the table, so it works for a model the gallery
does not list (it has no variants or files tab) and for a gallery model that is
not installed (it has no usage, configuration or logs tab). If the gallery cannot
be reached, an installed model keeps working and Install says why it is off.

Going back with `Esc`, `Backspace` or the **Models** button returns to the list
with its view, search, filters, selection and scroll as you left them. The
previous and next buttons step through the rows of the list you came from, in
the order you saw them.

### Keyboard

On the Models page, `/` jumps to the search field, the up and down arrows move
the selection, `Enter` installs the selected model in Explore, `d` switches
between comfortable and compact rows, `o` opens the selected model's page, and
`Esc` closes the details.

On a model's page, `1` to `6` switch tabs, `[` and `]` (or `k` and `j`) step to
the previous and next model of the list, and `Esc` goes back to the list.

### Disk and cleanup

When the server reports the disk that holds the models directory, the host chip
in the page header shows how much of it is free. It turns amber when less than
10 percent, or less than 20 GB, is free. In Explore, the details of a model say
how much disk an install leaves free. When the disk cannot be read, and on a
distributed controller, where the models live on the workers, the chip shows
the memory instead and has no disk line.

Select the chip, then **Free up space**, to open the cleanup review. LocalAI does not record when a
model was last used or how often, so the review says so and ranks installed
models only by what it can see:

- **Safe to remove**: another build of the same gallery model is installed, and
  the build LocalAI would pick on this host is the one that stays.
- **Probably safe**: disabled, unused, and available in the gallery to download
  again.
- **Your call**: not loaded and not used by anything, but with nothing more
  known. A model that is not in the gallery cannot be downloaded again, and the
  review says so.
- **Protected**: loaded, pinned, or named by an agent, an agent task, a failover
  chain or an alias. These are never suggested. If an agent or task cannot be
  read, nothing is marked safe.

For an admin, sizes are what each model uses on disk, read from
`GET /api/models/storage`. A file that another installed model also uses stays
on disk when you remove one of the two, so the review counts only the files a
model does not share. It says which models share files, and the amount freed
by a selection counts a shared file only when every model that uses it is in
the selection. A configuration that names files that are not on disk (a download
that did not finish, or files removed by hand) is listed as a finding. If the
report cannot be read, for example because the user is not an admin, sizes fall
back to the sizes of the files the gallery lists. A model that is not in the
gallery then shows no size and is not counted in what a removal frees. Before you
confirm, the review checks again and lists what will go, why, and how much it
frees. Removal then waits 30 seconds, during which you can undo it; the delete
request is sent only when that time ends. If you leave the page during the wait,
nothing is deleted.

A delete is a job in the same queue as installs and upgrades. When the model
operations that run now take every slot (a long download, for example), the
delete waits for them, and the files stay on disk until it runs. The page then
says that the delete is queued, not that the model was deleted, and **Admin → Changes**
shows the queued delete until it ends. A delete that fails shows its error.

## LFM2.5-24B-A2B

[LiquidAI LFM2.5-24B-A2B](https://huggingface.co/LiquidAI/LFM2.5-24B-A2B)
is a text-only reasoning model with 24B total parameters and 2.45B active
parameters. The gallery provides the official Q4_K_M, Q5_K_M, Q6_K, and Q8_0
GGUF builds through the `llama-cpp` backend.

Install the model with automatic variant selection:

```bash
local-ai models install lfm2.5-24b-a2b
```

To select a specific quantization, use `--variant` with `lfm2.5-24b-a2b`
(Q4_K_M), `lfm2.5-24b-a2b-q5`, `lfm2.5-24b-a2b-q6`, or
`lfm2.5-24b-a2b-q8`. The entries use the embedded tokenizer template, a
131,072-token context, and LiquidAI's recommended sampling settings.
The weights use the [Liquid AI LFM Open License](https://huggingface.co/LiquidAI/LFM2.5-24B-A2B/blob/main/LICENSE).

## Cyber-Ornith 1.5 9B

Cyber-Ornith 1.5 is a Qwen3.5 fine-tune for security auditing, terminal tasks, and tool use.
The gallery includes Q4_K_M and Q6_K GGUF builds for text chat with llama.cpp.
Both use the embedded chat template and a 32,768-token context by default.

Install with automatic variant selection:

```bash
local-ai models install cyber-ornith-1.5-9b-obliterated
```

To select Q6_K explicitly:

```bash
local-ai models install cyber-ornith-1.5-9b-obliterated --variant cyber-ornith-1.5-9b-obliterated-q6
```

See the [model card](https://huggingface.co/DuoNeural/Cyber-Ornith-1.5-9B-OBLITERATED)
and [GGUF downloads](https://huggingface.co/mradermacher/Cyber-Ornith-1.5-9B-OBLITERATED-i1-GGUF).

## Cyber-Tiel-Coder

Install `cyber-tiel-coder-35b-a3b-q4-mtp` for coding and image chat with llama.cpp.
The gallery groups UD-Q4_K_XL and UD-Q8_K_XL builds; both enable MTP speculative decoding and include a BF16 vision projector.
To select Q8 explicitly, run `local-ai models install cyber-tiel-coder-35b-a3b-q4-mtp --variant cyber-tiel-coder-35b-a3b-q8-mtp`.
Both configurations use the embedded chat template and default to 32,768 context tokens.
The [model card](https://huggingface.co/peculiar-ragdoll/Cyber-Tiel-Coder-35B-A3B-GGUF-MTP) describes its abliterated Ornith-1.5 base and MIT license.

## Qwen3.8-27B Agention Precision

The gallery includes Agention Precision IQ4_XS and Q4_K_M GGUF builds of
Qwen3.8-27B for llama.cpp. Both include the BF16 vision projector for image
input and use a 32,768-token context by default.

Install with automatic variant selection:

```bash
local-ai models install qwen3.8-27b-agention-iq4-xs
```

To select a specific build, pass `--variant qwen3.8-27b-agention-iq4-xs`
or `--variant qwen3.8-27b-agention-q4-k-m` to the same command.
The files use standard llama.cpp quantization types and the Apache-2.0 license.
See the [publisher's model card](https://huggingface.co/agentionai/Qwen3.8-27B-AP-GGUF)
for quantization details. These entries do not enable MTP speculative decoding.

## Swift 1.5 Qwen3.8-27B GSQ-RCO

Install `swift-1.5-qwen3.8-27b-gsq-rco` for text chat with llama.cpp.
The gallery groups IQ2_XS, IQ2_S, IQ3_XXS, and IQ3_S quantizations of this 27B reasoning and coding model.
To select IQ3_S explicitly, run:

```bash
local-ai models install swift-1.5-qwen3.8-27b-gsq-rco --variant swift-1.5-qwen3.8-27b-gsq-rco-iq3-s
```

The configurations use the embedded chat template and default to 32,768 context tokens.
These builds support text chat only: the publisher has no verified vision projector for this release.
They use standard GGUF files without MTP decoding.
See the [model card](https://huggingface.co/ukisai/Swift-1.5-Qwen3.8-27B-GSQ-RCO-GGUF) and [Swift Open License v1.0](https://huggingface.co/ukisai/Swift-1.5-Qwen3.8-27B-GSQ-RCO-GGUF/blob/main/LICENSE) for usage terms.

## Sharp-Spark-X2.5-4B

Install `sharp-spark-x2.5-4b` for coding and text chat with llama.cpp.
The gallery groups Q4_K_XL, Q5_K_XL, and Q6_K_XL builds as variants.
To select the publisher's recommended Q6 build, run:

```bash
local-ai models install sharp-spark-x2.5-4b --variant sharp-spark-x2.5-4b-q6
```

All builds use a 32,768-token default context and the embedded Sharp-Spark chat template.
That template adds a terseness instruction to the system prompt.
See the [publisher's model card](https://huggingface.co/peculiar-ragdoll/Sharp-Spark-X2.5-4B-GGUF) for quantization and template details.

## MiMo-V2.6-Distill-Qwen-9B

Install `mimo-v2.6-distill-qwen-9b` for text and image chat with llama.cpp.
This MIT-licensed 9B Qwen3.5 fine-tune targets coding, agent tasks, and visual coding.
The gallery groups Q4_K_M and Q8_0 builds as variants; both include the F16 vision projector.
To select Q8_0 explicitly, run `local-ai models install mimo-v2.6-distill-qwen-9b --variant mimo-v2.6-distill-qwen-9b-q8`.
The configurations default to 32,768 context tokens and use the model's embedded chat template.
See the [model card](https://huggingface.co/XiaomiMiMo/MiMo-V2.6-Distill-Qwen-9B) for training details.

## Qwopus3.8 Flash V2

Install `qwopus3.8-27b-flash-v2` for the Q4_K_M GGUF build, with Q8_0 available through variant selection:

```bash
local-ai models install qwopus3.8-27b-flash-v2
local-ai models install qwopus3.8-27b-flash-v2 --variant qwopus3.8-27b-flash-v2-q8
```

Both builds use llama.cpp with the embedded chat template, MTP speculative decoding, and the F32 vision projector.
Weights and projector downloads are pinned to a Hugging Face revision and verified with SHA256.
This Apache-2.0 release is a further post-training of Qwopus3.8 Flash for reasoning and agent tasks.
See the [publisher's model card](https://huggingface.co/Jackrong/Qwopus3.8-27B-Flash-V2-GGUF) for evaluation details and limitations.

## ThinkingCap Qwen3.8-27B

Install `thinkingcap-qwen3.8-27b` for a 27B reasoning model with text and image input.
The llama.cpp entries include Q4_K_M and Q8_0 weights, each paired with the F16 vision projector.
LocalAI selects between the builds using the gallery variant rules. To request Q8_0 explicitly:

```bash
local-ai models install thinkingcap-qwen3.8-27b --variant thinkingcap-qwen3.8-27b-q8
```

Both builds use the embedded chat template, a 32,768-token default context, and the publisher's sampled decoding settings.
MTP speculative decoding is not enabled by these entries.
The weights use [PolyForm Small Business 1.0.0 with a personal-use grant](https://huggingface.co/bottlecapai/ThinkingCap-Qwen3.8-27B-GGUF/blob/main/LICENSE).
Review that license for permitted use.

## Hemmingway-1

Install `hemmingway-1` for English text generation with llama.cpp. The gallery groups its Q4_K_M and Q8_0 builds as variants.
To select a specific build, use `local-ai models install hemmingway-1 --variant hemmingway-1-q8` for Q8_0.
The configurations default to 32,768 context tokens. Increase the context size only if available memory permits.
The [model license](https://huggingface.co/Altworld/Hemmingway-1) is CC BY-NC 4.0; commercial use requires a separate agreement.

## Sandflow Dust 3D generation

Install `dust-research-v1-9b` (or `dust-research-v1-2b` / `dust-research-v1-4b`) to generate 3D models from images or text with vLLM.
The Dust models are post-trained from Qwen3.5 with the stock architecture, so they load without remote code.
The reply is a [Sand3D](https://github.com/Sandflow-ai/sand3d) Python program.
LocalAI only serves the model: running the Sand3D program (it needs Blender's `bpy`) is up to the client, for example Sandflow's ComfyUI node.

```bash
local-ai models install dust-research-v1-9b
```

The weights are licensed [CC BY-NC 4.0](https://creativecommons.org/licenses/by-nc/4.0/), which excludes commercial use. The Qwen3.5 base is Apache 2.0.
The 9B model needs about 40 GB of GPU memory. The entries set `limit_mm_per_prompt: {image: 4}`, since Dust takes up to four images per prompt, and a 32,768-token context.
The client builds the prompt:

- The system message is exactly `You are a Sandflow 3D model.`
- The user message is a one-line JSON header (`task`, `lang`, `version`, `form`, `joints`, and optionally `bbox` or `largest_dimension`), a blank line, then up to four images or a text description.

The field values are defined by the [Sand3D](https://github.com/Sandflow-ai/sand3d) project and the model card; the values below are placeholders.

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "dust-research-v1-9b",
    "messages": [
      {"role": "system", "content": "You are a Sandflow 3D model."},
      {"role": "user", "content": [
        {"type": "text", "text": "{\"task\": \"image_to_3d\", \"lang\": \"sand3d\", \"version\": \"1\", \"form\": \"mesh\", \"joints\": false}\n\n"},
        {"type": "image_url", "image_url": {"url": "https://example.com/front.png"}},
        {"type": "image_url", "image_url": {"url": "https://example.com/side.png"}}
      ]}
    ]
  }'
```

Image position: the position of the images relative to the text differs between backends. vLLM places the images before the text, and llama.cpp places them after it.
Which order Dust expects has not been verified on a GPU with 40 GB or more, so treat it as an open point and compare outputs if the result looks wrong.

llama.cpp also works as an alternative backend with an mmproj GGUF: set `backend: llama-cpp` and `mmproj` in a custom model configuration.
The gallery entries use vLLM.

## Qwen-Image 2.1

For image generation, install `qwen-image-2.1-q4_k-ggml` or its `qwen-image-2.1-q8_0-ggml` variant.
These entries use `stablediffusion-ggml` and include the text encoder, vision projector, and VAE.
The invalid `qwen-image-2.1-uncensored` chat entry was removed because llama.cpp cannot load its diffusion weights.
This removal does not delete previously installed models. Remove that configuration before installing an image-generation entry.

## Search Hugging Face and other sources

Models that are not in a gallery can be found from the **Models** page or with the API. On the **Explore** tab, the library menu lists each source after the libraries. Pick one to search it with the search box. **Hugging Face** is built in. Other sources come from add-ons, and each installed source is on as soon as the add-on is installed: the [Pirate Face search]({{% relref "/addons/catalogue/models-and-media/pirateface-search" %}}) add-on adds **Pirate Face** (tagged p2p), and the [Ollama search]({{% relref "/addons/catalogue/models-and-media/ollama-search" %}}) add-on adds **Ollama**. The **Sources** item of the library menu, shown when more than Hugging Face is installed, opens the panel where you turn each installed source off or on again. Every source is on until you turn it off. The choice is yours, is kept with your account and takes effect at once. The results use the same table as the gallery, under a header such as "From Hugging Face". Memory fit is measured against your machine at the chosen context, and sizes load as rows scroll into view. Open a row to see one line per quantization with its size and fit, pick one, and press **Install**. The install runs through `POST /models/import-uri` with that quantization. With nothing typed, **Hugging Face** shows its newest models under "Latest on Hugging Face" (the models API sorted by creation date, with the same GGUF filter as a search). A source that has no list of new models, such as Pirate Face, shows a note until you search it. Use **Load more** for more results (up to 50 per source). A gated Pirate Face model cannot be installed from here.

A source can declare filters, for example a minimum number of seeders. With a source picked, its filters appear in **Filters**, next to the **GGUF only** switch, drawn by LocalAI in the same style as the other controls. With **All libraries** picked, the filters of every source that is on appear with the name of their source.

With **All libraries** picked, a search term also asks every source that is on, and with no term the sections show the newest Hugging Face models (10 rows) and a note for each source that cannot list its newest models, below your library list. The table shows your libraries first, then one section for each source, such as "From Hugging Face". Each section answers on its own: a source that is slow or down shows its own error line with a retry button and does not hold back the others. A section starts with 10 rows and has its own **Load more**; pick the source in the library menu to see a full page of one source. If a source returned rows that LocalAI refused (an address scheme it does not handle, or a field over its size limit), the count shows as "N results skipped". A library, a use case or a backend filter narrows the table to your libraries and leaves the online sections out.

The search asks several sources at the same time and merges the answers. If one source is down or slow, you still get the others, and the answer says which one failed.

| Source | ID | What it returns |
|---|---|---|
| Hugging Face | `huggingface` | Repositories from the Hugging Face model search, with downloads, likes, license and tags. The result `uri` is `huggingface://owner/repo`. Built in. |
| Ollama | `ollama` | Models of the public Ollama library, with downloads, last update, capability and size tags. The result `uri` is `ollama://name`. To choose a size, import `ollama://name:tag` yourself; the Models page does not list the tags yet. It comes from the Ollama search add-on, which an administrator installs. It reads the HTML pages of the site, so one search gives a dozen results at most. |
| [NostrFace search]({{% relref "/addons/catalogue/models-and-media/nostrface-search" %}}) | `nostrface` | Models and datasets from the NostrFace add-on, with formats, size, seeders and a magnet link. Use `format=any` to include non-GGUF archives. |
| Pirate Face | `pirateface` | Open-weight models offered as torrents, with size and seeders. The result `uri` is `pirateface://owner/repo`, and the `magnet` field holds the magnet link. It comes from the Pirate Face search add-on, which an administrator installs. |

```bash
curl 'http://localhost:8080/api/models/search?q=qwen&providers=huggingface,pirateface&limit=5&sort=downloads'
```

```json
{
  "results": [
    {
      "provider": "huggingface",
      "id": "acme/Tiny-GGUF",
      "title": "acme/Tiny-GGUF",
      "uri": "huggingface://acme/Tiny-GGUF",
      "url": "https://huggingface.co/acme/Tiny-GGUF",
      "downloads": 3400,
      "likes": 12,
      "tags": ["gguf", "license:apache-2.0"],
      "pipeline_tag": "text-generation",
      "license": "apache-2.0",
      "last_modified": "2026-01-02T03:04:05.000Z",
      "installed": false,
      "backend": "llama-cpp",
      "has_variants": true
    },
    {
      "provider": "pirateface",
      "id": "acme/Tiny",
      "title": "acme/Tiny",
      "uri": "pirateface://acme/Tiny",
      "magnet": "magnet:?xt=urn:btih:...",
      "url": "https://huggingface.co/acme/Tiny",
      "size_bytes": 1500000000,
      "seeders": 6
    }
  ],
  "providers": [
    {"name": "huggingface", "ok": true, "count": 1},
    {"name": "pirateface", "ok": true, "count": 1}
  ]
}
```

Query parameters:

- `q`: the search text, up to 200 bytes. It is required unless `sort` is `latest`.
- `providers`: comma separated source IDs. The default is your enabled set of sources: every source you can see, except the ones you turned off. An unknown ID gives a 400 error.
- `limit`: results per provider. The default is 20 and the maximum is 50.
- `format`: file format filter. The default is `gguf`; `any` turns it off. Only Hugging Face can filter; a source that cannot ignores it.
- `filters.<source>.<id>`: the value of a filter that one source declares, for example `filters.example.kind=any`. The `sources` list in the answer gives each source's filters (type, label, values, range). An unknown filter, or a value that does not fit its type, gives a 400 error that names the filter.
- `sort`: `downloads` (default), `likes`, `updated`, `trending` or `latest`. Only Hugging Face can sort; a source that cannot keeps its own order. `latest` lists the newest models first (Hugging Face sorts by creation date) and is the only sort that works with no `q`. A source that cannot list its newest models is not called: its status says `"unsupported": true` and it has no results. Pirate Face is one of them, because its public pages have no sorted list outside `/api`, which its `robots.txt` disallows.

A source can come from an add-on that provides the `model-search` slot (see [Model search sources]({{% relref "/addons/contract-reference/host-operations#model-search-sources" %}})). Every source you can see is on until you turn it off, so a source from a newly installed add-on is searched with no action. `GET /api/models/search/sources` returns the installed sources with their filters and your enabled set. `missing` is always empty and stays in the answer for older clients. `PUT /api/models/search/sources` with `{"enabled": ["huggingface", "<source id>"]}` changes the set at once, with no restart. The server stores what you left out, as the sources you turned off. A source you turned off stays off when its add-on is removed and installed again. An empty set searches nothing. Each status in `providers` has a `title` and a `dropped` count: the rows that the host refused because of an unknown URI scheme or a field over its size cap.

The endpoint is for administrators, like the import endpoints. Results also say whether an installed model already comes from the repository (`installed`, `installed_name`), the backend an import would likely pick (`backend`, a hint derived from the tags) and whether the repository likely has several quantizations (`has_variants`). Pass the `uri` of a result to `POST /models/import-uri` to install it. A `pirateface://` uri only imports on a LocalAI version that can download over BitTorrent. The server keeps answers for five minutes in memory, so a repeated search does not call the provider again. Hugging Face allows 500 unauthenticated requests per five minutes. Gated models are listed with `gated: true`; you still need access on Hugging Face to download them. The Assistant can run the same search with the `search_models` tool.

### Look inside a search result

A search result has no file list and no memory figure. Two more endpoints fill that in for one repository, without downloading anything. Both are for administrators and both call the provider (Hugging Face for the file list and the GGUF header), so answers are cached per repository for ten minutes, at most four upstream calls run at the same time, and a rate-limit answer (HTTP 429) is remembered for a minute instead of being retried.

`GET /api/models/remote/files?uri=huggingface://owner/repo` lists the weight files with sizes, one variant per quantization (the shards of a split model are one variant):

```bash
curl 'http://localhost:8080/api/models/remote/files?uri=huggingface://acme/Tiny-GGUF'
```

```json
{
  "provider": "huggingface",
  "id": "acme/Tiny-GGUF",
  "uri": "huggingface://acme/Tiny-GGUF",
  "revision": "9217f5db79a29953eb74d5343926648285ec7e67",
  "gated": false,
  "license": "apache-2.0",
  "pipeline_tag": "text-generation",
  "description": "Tiny is a very small chat model.",
  "gguf": {"architecture": "qwen2", "context_length": 32768, "parameters": 630167424},
  "size_known": true,
  "backend": "llama-cpp",
  "installed": false,
  "variants": [
    {"quantization": "Q4_K_M", "file": "tiny-q4_k_m.gguf", "files": ["tiny-q4_k_m.gguf"],
     "size_bytes": 398000000, "shards": 1, "preference": "q4_k_m", "recommended": true},
    {"quantization": "Q8_0", "file": "tiny-q8_0.gguf", "files": ["tiny-q8_0.gguf"],
     "size_bytes": 670000000, "shards": 1, "preference": "q8_0"}
  ],
  "files": [{"path": "tiny-q4_k_m.gguf", "size": 398000000, "sha256": "...", "kind": "gguf"}]
}
```

- `backend` is the backend a dry run of the import selects on this exact file list, and `import_files` are the files it would download. Add `quantization=q8_0` to dry-run the import with that choice. If no importer matches, `import_error` says why.
- `preference` is the value for `preferences.quantizations` on `POST /models/import-uri` that selects exactly that variant.
- `installed` and `installed_name` say that an installed model was made from this repository.
- `gated` is reported as is. For Pirate Face it is also true when the site shows no magnet link, which is what a gated licence looks like there.
- For `ollama://name[:tag]` uris (a bare name is `library/name`, the default tag is `latest`) the file list comes from the manifest of the Ollama registry. The model layer is the one `gguf` file and the only variant, named after the tag. A vision projector layer is listed as a file of kind `mmproj` and is not part of the variant. Template, parameter, licence and system layers are not listed. The registry gives sizes and digests but no licence or description.
- For `pirateface://` uris the file list comes from the Pirate Face index, which has no sizes. The sizes come from the Hugging Face commit the torrent mirrors. When Hugging Face does not know the repository, `size_known` is false and the sizes are 0.

`GET /api/models/remote/estimate?uri=...&file=...&contexts=4096,8192` returns the same answer as `GET /api/models/estimate/{id}` for a gallery model, for one variant (`file` is the variant's first file; the default is the recommended variant):

```json
{
  "sizeBytes": 398000000, "sizeDisplay": "398.0 MB",
  "estimates": {"8192": {"contextLength": 8192, "vramBytes": 1013000000, "vramDisplay": "1.0 GB"}},
  "modelMaxContext": 32768, "blockCount": 24,
  "file": "tiny-q4_k_m.gguf", "quantization": "Q4_K_M", "source": "gguf-header",
  "variants": [
    {"file": "tiny-q4_k_m.gguf", "quantization": "Q4_K_M", "sizeBytes": 398000000, "sizeDisplay": "398.0 MB",
     "estimates": {"8192": {"contextLength": 8192, "vramBytes": 1013000000, "vramDisplay": "1.0 GB"}}},
    {"file": "tiny-q8_0.gguf", "quantization": "Q8_0", "sizeBytes": 670000000, "sizeDisplay": "670.0 MB",
     "estimates": {"8192": {"contextLength": 8192, "vramBytes": 1296000000, "vramDisplay": "1.3 GB"}}}
  ]
}
```

`source` says how good the figure is. `gguf-header` means the layer count, width and head count were read from the first bytes of the GGUF file, so the KV cache term is computed. `file-size` means only the size was known, so the figure is the file size plus 2 KiB per context token, and `approximate` is `true`: it can be well off for long contexts. `unknown` means no size was known at all. `variants` repeats the estimate for every quantization of a GGUF repository. Quantizations of one model share an architecture, so the header read for the chosen file serves all of them: one call answers a whole variant list.

## VRAM and download size estimates

When browsing the gallery or importing a model by URI, LocalAI can show **estimated download size** and **estimated VRAM** for models.

- **Where they appear**: In the model gallery table (Size and Fit columns), in the model inspector beside it, and after starting an import from URI (in the success message).
- **How they are computed**: GGUF models use file size (HTTP HEAD or local stat) and optional GGUF metadata (HTTP Range) for KV cache and overhead; other formats use Hugging Face file sizes and optional config when available. If metadata is unavailable, a size-only heuristic is used. GGUF metadata lengths that exceed the file size are rejected before allocation; these files also use the size-only estimate.
- **Hardware fit indicator**: When your system reports GPU or RAM capacity, each row shows whether the estimated memory at the chosen context length fits, using a 95% headroom rule. A model that is too big for the GPU but would run from system RAM is marked as spilling to the CPU, with how much; a model too big for both is marked as over by the shortfall.
- Estimates are best-effort and may be missing if the server does not support HEAD/Range or the request times out.

## Recommended model for your machine

On first run, when no model is installed, the Home page and the chat page offer
one model for your machine, with the size of the download and the context window
it will get, and two alternatives behind **More models**. Only an administrator
can install it. Everyone else sees the same names and is told to ask an
administrator.

How the choice is made:

- LocalAI reads the memory of the machine that runs models: the smallest GPU, or
  system memory when there is no GPU. In a cluster it uses the best single node.
  That puts the machine in a tier: `cpu` (no GPU), `gpu-small` (under 8 GB),
  `gpu-mid` (8 GB up to 24 GB) or `gpu-large` (24 GB and more).
- Each tier has a curated list of one default and two alternatives. All are chat
  models with tool calling and a permissive licence. The list is the file
  `gallery/recommended.yaml`, served next to the gallery index.
- For each model on the list, LocalAI reads the GGUF header only (a few ranged
  requests, never the weights) and works out the context window the loader would
  pick on this machine: it aims at 32768 tokens and steps down to what fits, as
  described for `context_size` in [model configuration]({{% relref "/models/model-configuration" %}}).
  The result is a verdict: `fits`, `tight` (for example a window under 24576, or
  little free memory) or `does_not_fit` (the window would be under the 16384
  tokens a chat needs, or the model needs more memory than the machine has).
- Models that do not fit are left out. A model that fits comfortably comes before
  one that only fits tightly. If nothing in the tier fits, LocalAI offers the
  models of the smaller tiers, and if nothing fits at all it shows the smallest
  model and says it does not fit.
- When the hardware cannot be read, the page says so and shows the `cpu` tier
  without a fit verdict.

The install writes the fitted window into the model's configuration as an
explicit `context_size`, so a model whose gallery entry sets a larger window
(for example 262144 tokens) still loads on your machine. A `context_size` that
you set is never changed by this.

To change the outcome:

- Install any other model from **Models**. The recommendation is a suggestion.
- Edit `context_size` in the model's configuration at any time. See
  [model configuration]({{% relref "/models/model-configuration" %}}).
- Change the list for everyone who uses your gallery: edit `recommended.yaml`
  (schema `version: 1`, one list per tier, each with one `default` and two
  `alternative` entries, each with the model's gallery `id`, a `name` and a
  one-line `reason`) and serve it next to the gallery index. LocalAI reads it
  from the same sources as the index, so no release is needed. If the file is
  missing or not valid, or strict backend integrity is on, LocalAI uses a short
  list built into the binary and logs why.

API: `GET /api/models/recommended` answers for any signed-in user with the tier,
the hardware that was read and a ranked list. Each entry has the gallery `id`, the
`context_size` an install will use, `memory_bytes` at that window, `fit` and
`fit_reasons`. To install one, call `POST /api/models/install/{id}?variant={id}&context_size={n}`
(administrators only). The `variant` parameter pins the entry that was measured,
so the install does not choose a larger build.

## EmbeddingGemma 2

The `embeddinggemma-2` family serves text embeddings through `llama-cpp`.
It offers Q8_0 and BF16 weights, plus smaller Unsloth UD-Q4_K_XL,
UD-Q5_K_XL, and UD-Q6_K_XL variants. These entries use the 270M-parameter
text backbone with an 8192-token context and 768-dimensional output.

To select a smaller build explicitly:

```sh
local-ai models install embeddinggemma-2 --variant embeddinggemma-2-ud-q4-k-xl
```

Send text to `/v1/embeddings`. For retrieval, prefix queries with
`task: search result | query: ` and documents with `title: {title} | text: `.
See the [model card](https://huggingface.co/google/embeddinggemma-2)
for other task prefixes. These gallery entries support text input only.

## Useful Links and resources

- [Open LLM Leaderboard](https://huggingface.co/spaces/HuggingFaceH4/open_llm_leaderboard) - here you can find a list of the most performing models on the Open LLM benchmark. Keep in mind models compatible with LocalAI must be quantized in the `gguf` format.

## Add other galleries

You can add other galleries by:

1. **Using the Web UI**: Open the **Manage libraries** panel on the Models page (or the Backends page for backend galleries) to add, turn on or off, refresh, edit or remove a source. The [Runtime Settings]({{%relref "/administration/runtime-settings#gallery-settings" %}}) page lists them read-only.

2. **Using Environment Variables**: Set the `GALLERIES` environment variable. The `GALLERIES` environment variable is a list of JSON objects, where each object has a `name` and a `url` field. The `name` field is the name of the gallery, and the `url` field is the URL of the gallery's index file, for example:

```json
GALLERIES=[{"name":"<GALLERY_NAME>", "url":"<GALLERY_URL"}]
```

3. **Using Configuration Files**: Add galleries to `runtime_settings.json` in the `LOCALAI_CONFIG_DIR` directory.

The models in the gallery will be automatically indexed and available for installation.

To use a gallery that needs authentication, such as a private GitHub repository or an internal server, add a matching entry to the credentials file. See [Private Registries and Galleries]({{% relref "/models/private-sources" %}}).

## Model library (preview)

The model library lists the models in the shared library entry shape. Each entry has the common header (`kind`, `id`, `name`, `version`, `description`, `license`, `urls`, `tags`, `icon`, `channel`, `policy`, `schemaVersion`) and a `model` body with `url`, `backend`, `size`, `files`, `configFile`, `overrides`, `variants` and `promptTemplates`. It is the file `gallery/models/index.yaml`, and it is the source of truth for the models: to add, change or remove a model, edit this file.

The old gallery file, `gallery/index.yaml`, is a generated copy of the library. It stays only so that releases from before the cutover, which read the gallery, keep working. The cutover release switches the default to the library, and the old gallery file is removed in that release. Never edit it by hand; CI fails when it differs from the generated copy.

LocalAI lists the library as a default model source, `official-models`, next to the `localai` gallery, so a standard install has it without a flag. To start without it, remove it; a source you remove stays removed:

```bash
local-ai library remove official-models
```

The gallery named `localai` keeps its own index. A source you add with `local-ai library add` is added to the defaults. If the library cannot be fetched or read, listing the models fails with an error; LocalAI does not fall back to the gallery, so the problem is never silent. Entries of another kind are skipped. The library has no signature policy of its own. LocalAI reads it from the index mirror, `https://index.localai.io/model-library`, first and from GitHub (`raw.githubusercontent.com`) second. The mirror serves the same file, byte for byte. If the mirror is down, or answers with something that is not a list of entries (an error page, an empty file), LocalAI reads GitHub; if both fail, it uses the last copy it fetched. Only the two shipped libraries get this order. A source you add, or an official source whose URL you changed, is read from its own URL and its own mirrors only, as before. A source you add can list mirrors (see below). The sha256 of each model file is still checked on install.

### Edit the library, generate the gallery

All edits go to `gallery/models/index.yaml`. After an edit, generate the gallery copy and commit both files:

```bash
go run ./scripts/models/cmd/modelcatalog \
  --library gallery/models/index.yaml \
  --out gallery/index.yaml
```

The command reads the library with the same strict reader the host uses. It converts every library entry to a gallery entry and back, loads its own output the way the host loads a gallery, and fails if one entry does not come back equal.

The gallery copy cannot carry everything a library entry or the old gallery file could hold. The command lists what it drops on every run:

- The keys `last_checked`, `parameters`, `Base Model`, `Context Length`, `License` and `Training Data` are not in the library. The gallery reader has no field for any of them, so the host ignored them on load, and dropping them changes no entry the host reads.
- The library header fields `version`, `channel` and `schemaVersion` have no place in a gallery entry. The host does not read them from a gallery.

CI (the `model library` workflow) checks the library file itself. It decodes, every entry has the library shape, every entry converts to a gallery entry and back, and the gallery reader loads the generated gallery and sees the same names, file URIs and digests. It then generates the gallery copy again and fails with a message to regenerate, not to edit by hand, when `gallery/index.yaml` differs from it.

The tests in `core/gallery` run the same checks on every entry of the real library, and compare the result with golden files in `core/gallery/testdata/model_library`, which are written from the library. After you change the library shape on purpose, write the golden files again with `--golden core/gallery/testdata/model_library`.

## Gallery mirrors

A gallery entry can declare a `mirrors` list of alternative locations for the same index file. Mirrors exist for availability, not for load balancing: LocalAI always prefers the `url`, and only falls back to the mirrors, in the order you listed them, when the one before it cannot be fetched. If the primary works, the mirrors are never contacted.

Mirrors accept any URI the gallery loader understands (`https://`, `github:`, `huggingface://` (also `hf://` and `hf.co/`), `pirateface://`, `magnet:`, `.torrent` files (see [Download over BitTorrent]({{% relref "/models/setting-up-models" %}}#download-over-bittorrent)), `file://`, and `oci://`) and the same rules apply to them as to a primary URL, so a `file://` mirror must still live inside your models directory.

```json
GALLERIES=[{"name":"localai", "url":"https://example.org/gallery/index.yaml", "mirrors":["github:mudler/LocalAI/gallery/index.yaml@master"]}]
```

Each attempt is bounded by a 120 second timeout, and a source that fails (a connection error, a timeout, or an HTTP error status such as 404 or 502) is skipped for the next 10 minutes so a dead host is not re-dialled on every gallery listing. A source that answers is usable again immediately, and a request you cancel yourself is not counted against it. If every source happens to be inside that 10 minute window, LocalAI tries them all anyway rather than refuse to serve the gallery.

{{% callout style="warning" %}}
**Neither mirrors nor the offline cache cover a `.ref` URL.** If a gallery's `url` ends in `.ref`, that reference file is fetched and resolved to the real index location *before* mirrors or the cached copy are consulted, and a failure to fetch it fails the gallery outright. That includes the offline case: a `.ref` gallery fails when the network is gone even if it has been fetched successfully before. Mirrors are alternates for the index, not for the reference that points at it. If you want mirror coverage or offline listings, point `url` directly at the index file.
{{% /callout %}}

The key is optional: a gallery without `mirrors` behaves exactly as before.

A library source carries the same list. Set it in the **Manage libraries** panel (one address per line, at most 8), with `PUT /api/library/sources/{id}` (`{"mirrors": [...]}`) or with `mirrors` in the body of `POST /api/library/sources`. A source accepts `https://`, `http://`, `github:`, `oci://` and `file://` mirrors, and an add-on source takes none. When a source lists mirrors, they replace the ones a gallery of the same address got from the flags. Clearing a source's mirrors does not change a gallery that is already listed until LocalAI restarts.

## Offline gallery listings

Every successful gallery fetch is written to a cache directory alongside your models directory (`<MODELS_PATH>/../cache/gallery/`), one file per gallery URL. If nothing can serve the index, the primary and every mirror failed, there is no network at all, the host is airgapped, LocalAI serves that last successfully fetched copy instead of failing the listing, and logs a warning saying it did so. This applies to every gallery whose `url` points directly at an index file, with or without `mirrors`, but not to a `.ref` URL, which is resolved before the cache is consulted (see the warning above).

Only a response that actually parses as a gallery index is stored. A captive portal, a proxy or a CDN can answer an index request with HTTP 200 and an HTML error page; caching that would replace a working offline copy with something no listing can read. An empty index is rejected for the same reason, so the previous copy survives.

Entries served this way may be stale: the copy is only as fresh as the last time the gallery could be reached, so models added or changed upstream since then will not show up, and an entry may point at a file that has since moved. A listing served from disk is a degraded mode, not a substitute for a reachable gallery.

The copy is deliberately kept out of the models directory itself, where LocalAI reads a `.yaml` file as an installed model's configuration. Deleting the cache directory is safe (the next successful fetch recreates it) and a machine that has never reached a gallery has nothing cached, so its first listing still fails.

## Galleries published as OCI artifacts

A gallery can live in a container registry instead of on a web server. Give the gallery a `url` with the `oci://` scheme and point it at an artifact reference:

```json
GALLERIES=[{"name":"premium", "url":"oci://quay.io/acme/gallery:latest"}]
```

LocalAI pulls the artifact, unpacks it into a cache directory beside your models directory (`<MODELS_PATH>/../cache/gallery/oci/`) and reads `index.yaml` from it. The unpacked copy is reused for one hour before the registry is asked again. Everything else works as it does for an HTTP gallery: an `oci://` URL can be a primary `url` or one of the `mirrors`, a failed pull puts the source in the same 10 minute cooldown, and the offline cache still serves the last good listing.

Downloaded artifact files are readable and writable only by the LocalAI process owner. File writes stay inside the cache directory, including when an existing subdirectory is a symbolic link.


This is the only format that carries a whole gallery in one object, so it is what to publish when the index and the model configuration files must travel together.

### Entry URLs relative to the gallery

An artifact holds the index and the files it refers to, so an entry can name its base configuration by its place in the tree:

```yaml
- name: premium-model
  url: base/virtual.yaml
```

A `url` with no scheme is resolved against the root of the gallery it was read from: the unpacked artifact for an `oci://` gallery, and the directory of the index URL for an `http://`, `https://`, `github:`, `huggingface://` or `file://` gallery. A `url` that names a scheme, such as `https://example.org/base.yaml`, is always used as written.

A relative `url` cannot leave the gallery root. An entry that tries to climb out of it, for example `url: ../../etc/passwd`, is refused: LocalAI drops that entry from the listing, logs the reason and keeps the rest of the gallery.

### Signature verification

An `oci://` gallery can be signed, and LocalAI verifies the signature before it unpacks anything. Add an `artifact_verification` block with the Fulcio issuer and the signing identity, in the same form the [backend galleries]({{%relref "/models/backends#verifying-oci-backends" %}}) use:

```json
GALLERIES=[{"name":"premium","url":"oci://quay.io/acme/gallery:latest","artifact_verification":{"issuer":"https://token.actions.githubusercontent.com","identity_regex":"^https://github\\.com/acme/gallery/\\.github/workflows/publish\\.yml@refs/tags/.+$"}}]
```

The tag is resolved to a digest, the signature is checked against that digest, and the same digest is then pulled. A gallery that fails verification is never written to the cache, so no unverified file reaches your disk. The optional `not_before` RFC3339 value revokes signatures logged before that time, exactly as it does for backends.

Cached copies of a gallery are kept per verification policy on disk, and the in-memory listings are dropped when the gallery settings change. When you change the `verification` block (for example, you add `source_repository` or move `not_before` forward), in the configuration, at runtime through the settings API, or by editing `runtime_settings.json`, the next listing fetches the gallery again and verifies it under the new policy. LocalAI does not serve a copy that an older policy admitted.

LocalAI tells a refusal apart from an outage:

- **Refusal.** The artifact has no signature, or its signature does not match the issuer, identity, `source_repository` or `not_before` of the policy, or the policy itself cannot be used (for example, `not_before` is not an RFC3339 time). LocalAI shows an error and does not serve a cached copy.
- **Outage.** The registry or the Sigstore trust root cannot be reached, answers with a server error, or the fetch times out. This includes failures during the signature check itself. LocalAI serves the last copy that was verified under the current policy. If no such copy exists, it shows an error. It never serves a copy that was verified under a different policy.

An `oci://` gallery with a `verification` block is only served from `oci://` sources. LocalAI cannot check a signature on an `https://`, `github:` or `file://` mirror, so it ignores these mirrors for that gallery and logs a warning. List only `oci://` mirrors for a signed gallery.

With strict integrity on (`--require-backend-integrity` or `LOCALAI_REQUIRE_BACKEND_INTEGRITY`), an `oci://` gallery without a `verification` block is refused. This is also true when a copy from an earlier fetch is in the cache, because that copy was never verified, and when the gallery has an `https://`, `github:` or `file://` mirror, because LocalAI ignores these mirrors in strict mode too.

The optional `source_repository` value works the same for `oci://` galleries as it does for backends: it pins the repository the signature was made for when a shared reusable workflow does the signing. See [Verifying OCI Backends]({{%relref "/models/backends#verifying-oci-backends" %}}).

{{% callout style="warning" %}}
`artifact_verification` applies only to the gallery artifact. Backend image signatures use `verification`. For compatibility, the artifact loader uses `verification` when `artifact_verification` is absent. Set both fields when the gallery and its backend images have different signing identities.

With `--require-backend-integrity` (`LOCALAI_REQUIRE_BACKEND_INTEGRITY=1`), an `oci://` gallery with neither policy is refused when the models are listed, not only when one is installed. An `oci://` gallery without a policy still lists outside strict mode, with a warning in the log.
{{% /callout %}}

### Official gallery publishing

The `gallery_publish.yml` workflow publishes both official galleries on relevant changes to `master`, or through a manual dispatch on `master`. It uses the existing `LOCALAI_REGISTRY_USERNAME` and `LOCALAI_REGISTRY_PASSWORD` secrets. It reuses the public backend repository `go-skynet/local-ai-backends`. The `gallery-models` and `gallery-backends` tags move only after their artifact digest has been signed. Revision tags include the source commit SHA.

To prepare the same files locally, run `go run ./scripts/build/gallery . gallery /tmp/model-gallery` or use `backend` as the source directory. The helper rewrites repository-local base configuration URLs to artifact-relative paths and copies the files. The published artifact type is `application/vnd.localai.gallery.v1`; each file is a separate layer with its relative path as its title.

### Private registries

A gallery in a private registry needs a credentials entry that matches the registry, the same entry an image pull from it would use:

```yaml
- match: quay.io/acme
  username: bot
  password_env: QUAY_TOKEN
```

See [Private Registries and Galleries]({{% relref "/models/private-sources" %}}) for the file location, the other authentication types and the rules for registries on a local network, which also need `allow_insecure: true`.

## API Reference

### Model repositories

You can install a model in runtime, while the API is running and it is started already, or before starting the API by preloading the models.

To install a model in runtime you will need to use the `/models/apply` LocalAI API endpoint.

By default LocalAI is configured with the `localai` repository.

To use additional repositories you need to start `local-ai` with the `GALLERIES` environment variable:

```
GALLERIES=[{"name":"<GALLERY_NAME>", "url":"<GALLERY_URL"}]
```

For example, to spell out the default `localai` repository, you can start `local-ai` with:

```
GALLERIES=[{"name":"localai","url":"https://index.localai.io/models","mirrors":["github:mudler/LocalAI/gallery/index.yaml@master","oci://quay.io/go-skynet/local-ai-backends:gallery-models"],"artifact_verification":{"issuer":"https://token.actions.githubusercontent.com","identity":"https://github.com/mudler/LocalAI/.github/workflows/gallery_publish.yml@refs/heads/master"}}]
```

LocalAI tries `https://index.localai.io/models` first, GitHub second, and the signed OCI gallery last. The OCI artifact includes the repository-local base configurations, so reading those configurations does not require GitHub. Model weights and external URLs still require their original hosts. `github:mudler/LocalAI/gallery/index.yaml@master` is expanded automatically to `https://raw.githubusercontent.com/mudler/LocalAI/master/gallery/index.yaml`.

Note: the url are expanded automatically for `github` and `huggingface`, however `https://` and `http://` prefix works as well.

#### Using Local Gallery Files

You can also use local gallery index files by using the `file://` prefix. For security reasons, **local gallery files must be located within your models directory** (the directory specified by `MODELS_PATH` or the default `models/` directory).

**Example:**

```json
GALLERIES=[{"name":"my-local-gallery", "url":"file:///path/to/models/my-gallery-index.yaml"}]
```

**Important notes:**
- The `file://` prefix is required for local paths
- The file path must be absolute (starting with `/` on Unix systems)
- The resolved path must be within your models directory for security
- If you try to access files outside the models directory, LocalAI will block the request

**Valid example** (assuming `MODELS_PATH=/opt/localai/models`):
```json
GALLERIES=[{"name":"local", "url":"file:///opt/localai/models/galleries/my-gallery.yaml"}]
```

**Invalid example** (file outside models directory):
```json
GALLERIES=[{"name":"local", "url":"file:///home/user/my-gallery.yaml"}]
```
This will be rejected with a security error.

{{% callout style="note" %}}

If you want to build your own gallery, there is no documentation yet. However you can find the source of the default gallery in the [LocalAI repository](https://github.com/mudler/LocalAI/tree/master/gallery).
 {{% /callout %}}


### List Models

To list all the available models, use the `/models/available` endpoint:

```bash
curl http://localhost:8080/models/available
```

To search for a model, you can use `jq`:

```bash
curl http://localhost:8080/models/available | jq '.[] | select(.name | contains("replit"))'

curl http://localhost:8080/models/available | jq '.[] | .name | select(contains("localmodels"))'

curl http://localhost:8080/models/available | jq '.[] | .urls | select(. != null) | add | select(contains("orca"))'
```

If one of several configured galleries cannot be read, it is skipped and the
others are still listed. The answer is still `200`. The skipped galleries are
named in the `X-Gallery-Warnings` response header, a JSON list of `source` and
`reason`; the web UI shows them as "Could not read: name" on the Models and
Backends pages (`/api/models` and `/api/backends` carry the same list in a
`warnings` field). The call fails only when every gallery failed and nothing
was found. The same holds for `/backends/available`.

### How to install a model from the repositories

Models can be installed by passing the full URL of the YAML config file, or either an identifier of the model in the gallery. The gallery is a repository of models that can be installed by passing the model name.

A model config read from a plain `http://` or `https://` URL must come from a
public address. The same rules apply when the config URL of a gallery entry is
such a URL. They do not apply to the gallery index in `GALLERIES` or to the
model files in `files[].uri`.

- Without a proxy: LocalAI refuses a URL whose host is, or resolves to, a
  loopback, private, link-local or cloud metadata address. It checks every
  redirect in the same way, and it connects only to an address that it
  checked, so a second DNS answer cannot change the target.
- With a proxy: when `HTTP_PROXY` or `HTTPS_PROXY` applies to the URL (and
  `NO_PROXY` does not exclude it), the read goes through the proxy. LocalAI
  still checks the URL and every redirect before the request: it refuses a
  literal loopback, private, link-local or metadata address, and a host name
  that resolves on the LocalAI host to one. A name that does not resolve on the
  LocalAI host is left to the proxy. The proxy makes the connection, so
  LocalAI cannot check the address that the proxy connects to.

The update check for installed gallery models reads the same config URLs with
the same rules, so it also goes through the proxy when one applies.

To install a model from the gallery repository, you can pass the model name in the `id` field. For instance, to install the `bert-embeddings` model, you can use the following command:

```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "id": "localai@bert-embeddings"
   }' 
```

where:
- `localai` is the repository. It is optional and can be omitted. If the repository is omitted LocalAI will search the model by name in all the repositories. In the case the same model name is present in both galleries the first match wins.
- `bert-embeddings` is the model name in the gallery
  (read its [config here](https://github.com/mudler/LocalAI/blob/master/gallery/index.yaml)).

### Model variants

Some gallery entries offer several builds of the same model: different
quantizations, or the same weights served by a different engine. Such an entry
carries a `variants` list, and installing it normally lets LocalAI choose:

- variants whose backend cannot run on this machine are dropped;
- variants that do not fit the available memory are dropped. That budget is
  VRAM on a discrete-GPU host, and system RAM otherwise, including on
  unified-memory machines such as Apple Silicon, where the GPU shares system
  RAM and reports no separate VRAM pool;
- the entry's own build is never dropped. It competes with whatever survived
  rather than waiting for everything else to fail, so an entry that is itself
  the largest build that fits keeps its own payload;
- among the remaining builds the engine this machine prefers wins first: a vLLM
  build on an NVIDIA or AMD host, an MLX build on Apple Silicon, llama.cpp
  otherwise. The native accelerated runtime is worth more than a bigger
  download, so preference is settled before size;
- the largest build on the preferred engine then wins, because a bigger
  footprint means a higher quality build of the same model. A machine with no
  preferred engine picks purely by size;
- a build whose size could not be measured ranks below the entry's own build,
  so an unreadable size never quietly displaces the payload the entry ships;
- if nothing else survives, the entry's own build is installed. The entry is
  always installable, on any machine.

Because the entry's own build competes like every other candidate, the order of
the list means nothing and a `variants` list may offer smaller builds, larger
ones, or both.

Sizes are measured from the model's weights rather than downloaded, and cached.

The gallery listing only flags which entries offer variants, with a
`has_variants` field. It deliberately does not describe them: measuring a
variant is a network round trip per referenced build, so describing every
entry inline would make one listing request cost as many round trips as the
whole page has variants.

```bash
curl http://localhost:8080/api/models | jq '.models[] | select(.has_variants) | .name'
```

### Collapsing the listing to one row per model

By default the listing returns every entry, including the individual builds a
parent entry offers as variants, so one model can occupy several rows. Pass
`collapse_variants=true` for the deduplicated view: every entry that is
installable in its own right, with nothing shown twice.

```bash
curl 'http://localhost:8080/api/models?collapse_variants=true'
```

An entry is hidden only when another entry already offers it as a variant, so
it stays reachable by installing that entry. Entries that declare variants are
always kept, and so is any entry nobody references. The filter is applied
before pagination, so page counts stay correct.

**Searching respects the collapse.** `term` is matched against every entry the
gallery holds, builds another entry offers included, so nothing becomes
unfindable. The collapse then decides how a match is reported: a hit on a build
another entry offers comes back as that entry, since that is the row installable
in its own right. Looking a model up by name must not answer "not found" for an
entry the gallery holds, and must not answer with a row the requested view has
no place for either. A term that is empty or only whitespace does not count as a
search:

```bash
# Collapsed: the parent stands in for the build it offers.
curl 'http://localhost:8080/api/models?collapse_variants=true'
# Collapsed, searching a build the parent offers: the parent comes back.
curl 'http://localhost:8080/api/models?collapse_variants=true&term=nanbeige4.1-3b-q8'
# Uncollapsed, same term: the build itself comes back.
curl 'http://localhost:8080/api/models?term=nanbeige4.1-3b-q8'
```

A parent appears once however many of its builds match, and once when it matches
in its own right as well. The substitution runs before the count and the page
math, so both describe the rows actually handed out.

`term`, `tag` and `backend` are all applied before the substitution, so each is
judged against the build that really carries the name, tag or backend rather
than against a parent that merely offers it. The consequence is worth knowing:
filtering by a backend only one variant declares returns that variant's parent,
whose own `backend` field may say something else. The alternative would be to
claim the gallery holds no such build.

The web UI requests the collapsed view by default and has a toggle for the other
one. The parameter stays on the API, off by default, for clients that want
either view.

Ask for the description one entry at a time, as the web UI does when you open
a model's variant menu:

```bash
curl http://localhost:8080/api/models/variants/localai@nanbeige4.1-3b-q4
```

```json
{
  "auto_selected": "nanbeige4.1-3b-q8",
  "variants": [
    { "model": "nanbeige4.1-3b-q8", "backend": "llama-cpp", "memory_bytes": 4187593113, "fits": true, "is_base": false },
    { "model": "nanbeige4.1-3b-q4", "backend": "llama-cpp", "fits": true, "is_base": true }
  ]
```

`auto_selected` is what installing without a choice would pick right now. `fits`
is whether auto-selection would consider that variant on this machine, and
`is_base` marks the entry's own build. `memory_bytes` is omitted entirely, as on
the second entry above, when the size could not be measured; read a missing
`memory_bytes` as unknown rather than as a free build.

An entry that declares no variants carries no `has_variants` field and answers
this endpoint with an empty list, so a client never has to ask about it.

To install a specific one, pass its name as `variant`:

```bash
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "id": "localai@nanbeige4.1-3b-q4",
     "variant": "nanbeige4.1-3b-q8"
   }'
```

An explicit choice is honored even when the machine looks too small for it, so
you can deliberately install a build LocalAI would not have picked. A `variant`
the entry does not declare fails the install and names what was requested; it
never quietly falls back to auto-selection. The choice is recorded, so a later
reinstall or upgrade of the same model stays on the variant you picked.

The same option exists on the CLI:

```bash
local-ai models install nanbeige4.1-3b-q4 --variant nanbeige4.1-3b-q8
```

The `install_model` MCP tool takes the same `variant` argument, so an assistant
managing installs conversationally can pick a build too.

Entries without a `variants` list are unaffected by any of this and install
exactly as they always have.

### Artifact-backed models

Gallery models with an `artifacts` declaration are fully materialized during
installation. Their operation progresses through these phases:

```text
resolving -> downloading -> verifying -> committing -> persisting
```

The **Activity** tab of the notification panel, the [Changes]({{% relref "/administration/activity" %}})
page and `GET /api/operations` expose `currentBytes` and `totalBytes` as raw
transport bytes. Cancelling an active download leaves its partial files in
place so a retry can resume. A verification failure never
exposes a completed snapshot, while a retry or another installation reuses an
already verified content-addressed snapshot.

Deleting a model configuration does not delete its content-addressed snapshot
bytes. This allows another configuration or a later reinstall to reuse the
cache; safe cache garbage collection is deferred.

### How to install a model not part of a gallery

If you don't want to set any gallery repository, you can still install models by loading a model configuration file.

In the body of the request you must specify the model configuration file URL (`url`), optionally a name to install the model (`name`), extra files to install (`files`), and configuration overrides (`overrides`). When calling the API endpoint, LocalAI will download the models files and write the configuration to the folder used to store models.

```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "config_url": "<MODEL_CONFIG_FILE_URL>"
   }' 
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "id": "<GALLERY>@<MODEL_NAME>"
   }' 
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "url": "<MODEL_CONFIG_FILE_URL>"
   }' 
```

An example that installs `gemma-4-e2b-it-qat-q4_0` from the LocalAI gallery:

```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "id": "localai@gemma-4-e2b-it-qat-q4_0"
   }'
```

The API will return a job `uuid` that you can use to track the job progress:
```
{"uuid":"1059474d-f4f9-11ed-8d99-c4cbe106d571","status":"http://localhost:8080/models/jobs/1059474d-f4f9-11ed-8d99-c4cbe106d571"}
```

For instance, a small example bash script that waits a job to complete can be (requires `jq`):

```bash
response=$(curl -s http://localhost:8080/models/apply -H "Content-Type: application/json" -d '{"url": "$model_url"}')

job_id=$(echo "$response" | jq -r '.uuid')

while [ "$(curl -s http://localhost:8080/models/jobs/"$job_id" | jq -r '.processed')" != "true" ]; do 
  sleep 1
done

echo "Job completed"
```

To preload models on start instead you can use the `PRELOAD_MODELS` environment variable.


<details>

To preload models on start, use the `PRELOAD_MODELS` environment variable by setting it to a JSON array of model uri:

```bash
PRELOAD_MODELS='[{"url": "<MODEL_URL>"}]'
```

The value must be a JSON array. Boolean values such as `true` are not valid model preload configurations.

Note: `url` or `id` must be specified. `url` is used to a url to a model gallery configuration, while an `id` is used to refer to models inside repositories. If both are specified, the `id` will be used.

For example:

```bash
PRELOAD_MODELS=[{"id": "localai@stable-diffusion-3-medium"}]
```

or as arg:

```bash
local-ai --preload-models '[{"id": "localai@stable-diffusion-3-medium"}]'
```

or in a YAML file:

```bash
local-ai --preload-models-config "/path/to/yaml"
```

YAML:
```yaml
- id: localai@stable-diffusion-3-medium
```

</details>

{{% callout style="note" %}}

You can find already some open licensed models in the [LocalAI gallery](https://github.com/mudler/LocalAI/tree/master/gallery).

If the model is not in the gallery, write a model configuration file and install it with the `config_url` or `url` parameter. See [Model configuration]({{% relref "/models/model-configuration" %}}).

The preload also accepts an `id` that no gallery has, if the models directory already holds a configuration of that name (a hand-written configuration, for example). It installs nothing for that `id`, and the start continues. A gallery model is installed again as before, also when its configuration exists.

{{% /callout %}}

### Override a model name

To install a model with a different name, specify a `name` parameter in the request body.

```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "url": "<MODEL_CONFIG_FILE>",
     "name": "<MODEL_NAME>"
   }' 
```

For example, to install a model as `gpt-3.5-turbo`:
   
```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
      "id": "localai@gemma-4-e2b-it-qat-q4_0",
      "name": "gpt-3.5-turbo"
   }' 
```
### Additional Files

<details>

To download additional files with the model, use the `files` parameter:

```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "url": "<MODEL_CONFIG_FILE>",
     "name": "<MODEL_NAME>",
     "files": [
        {
            "uri": "<additional_file_url>",
            "sha256": "<additional_file_hash>",
            "filename": "<additional_file_name>"
        }
     ]
   }' 
```

</details>

### Overriding configuration files

<details>

To override portions of the configuration file, such as the backend or the model file, use the `overrides` parameter:

```bash
LOCALAI=http://localhost:8080
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{
     "url": "<MODEL_CONFIG_FILE>",
     "name": "<MODEL_NAME>",
     "overrides": {
        "backend": "llama",
        "f16": true,
        ...
     }
   }' 
```

</details>

 

## Examples

### Image generation: Stable Diffusion 3

{{< tabs >}}
{{% tab title="Prepare the model in runtime" %}}

While the API is running, install the model with the `/models/apply` endpoint. Use the gallery name `stable-diffusion-3-medium`:
```bash
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{         
     "id": "localai@stable-diffusion-3-medium"
   }'
```

{{% /tab %}}
{{% tab title="Automatically prepare the model before start" %}}

You can set the `PRELOAD_MODELS` environment variable:

```bash
PRELOAD_MODELS=[{"id": "localai@stable-diffusion-3-medium"}]
```

or as arg:

```bash
local-ai --preload-models '[{"id": "localai@stable-diffusion-3-medium"}]'
```

or in a YAML file:

```bash
local-ai --preload-models-config "/path/to/yaml"
```

YAML:
```yaml
- id: localai@stable-diffusion-3-medium
```

{{% /tab %}}
{{< /tabs >}}

Test it:

```bash
curl $LOCALAI/v1/images/generations -H "Content-Type: application/json" -d '{
            "prompt": "floating hair, portrait, ((loli)), ((one girl)), cute face, hidden hands, asymmetrical bangs, beautiful detailed eyes, eye shadow, hair ornament, ribbons, bowties, buttons, pleated skirt, (((masterpiece))), ((best quality)), colorful|((part of the head)), ((((mutated hands and fingers)))), deformed, blurry, bad anatomy, disfigured, poorly drawn face, mutation, mutated, extra limb, ugly, poorly drawn hands, missing limb, blurry, floating limbs, disconnected limbs, malformed hands, blur, out of focus, long neck, long body, Octane renderer, lowres, bad anatomy, bad hands, text",
            "mode": 2,  "seed":9000,
            "size": "256x256", "n":2
}'
```

### Audio transcription: Whisper

URL: https://github.com/ggerganov/whisper.cpp

{{< tabs >}}
{{% tab title="Prepare the model in runtime" %}}

```bash
curl $LOCALAI/models/apply -H "Content-Type: application/json" -d '{         
     "url": "github:mudler/LocalAI/gallery/whisper-base.yaml@master",
     "name": "whisper-1"
   }'
```

{{% /tab %}}
{{% tab title="Automatically prepare the model before start" %}}

You can set the `PRELOAD_MODELS` environment variable:

```bash
PRELOAD_MODELS=[{"url": "github:mudler/LocalAI/gallery/whisper-base.yaml@master", "name": "whisper-1"}]
```

or as arg:

```bash
local-ai --preload-models '[{"url": "github:mudler/LocalAI/gallery/whisper-base.yaml@master", "name": "whisper-1"}]'
```

or in a YAML file:

```bash
local-ai --preload-models-config "/path/to/yaml"
```

YAML:
```yaml
- url: github:mudler/LocalAI/gallery/whisper-base.yaml@master
  name: whisper-1
```

{{% /tab %}}
{{< /tabs >}}

### Note

LocalAI will create a batch process that downloads the required files from a model definition and automatically reload itself to include the new model. 

Input: `url` or `id` (required), `name` (optional), `files` (optional)

```bash
curl http://localhost:8080/models/apply -H "Content-Type: application/json" -d '{
     "url": "<MODEL_DEFINITION_URL>",
     "id": "<GALLERY>@<MODEL_NAME>",
     "name": "<INSTALLED_MODEL_NAME>",
     "files": [
        {
            "uri": "<additional_file>",
            "sha256": "<additional_file_hash>",
            "filename": "<additional_file_name>"
        },
      "overrides": { "backend": "...", "f16": true }
     ]
   }'
```

An optional, list of additional files can be specified to be downloaded within `files`. The `name` allows to override the model name. Finally it is possible to override the model config file with `override`.

The `url` is a full URL, or a github url (`github:org/repo/file.yaml`), or a local file (`file:///path/to/file.yaml`). 

{{% callout style="warning" %}}
**Local file security restriction:** When using `file://` URLs, the file path must be within your models directory (specified by `MODELS_PATH`). Files outside this directory will be rejected for security reasons.
{{% /callout %}}

The `id` is a string in the form `<GALLERY>@<MODEL_NAME>`, where `<GALLERY>` is the name of the gallery, and `<MODEL_NAME>` is the name of the model in the gallery. Galleries can be specified during startup with the `GALLERIES` environment variable.

Returns an `uuid` and an `url` to follow up the state of the process:

```json
{ "uuid":"251475c9-f666-11ed-95e0-9a8a4480ac58", "status":"http://localhost:8080/models/jobs/251475c9-f666-11ed-95e0-9a8a4480ac58"}
```

To see a collection example of curated models definition files, see the [LocalAI repository](https://github.com/mudler/LocalAI/tree/master/gallery).

#### Get model job state `/models/jobs/<uid>`

This endpoint returns the state of the batch job associated to a model installation.

```bash
curl http://localhost:8080/models/jobs/<JOB_ID>
```

Returns a json containing the error, and if the job is being processed:

```json
{"error":null,"processed":true,"message":"completed"}
```

Model operations (installs, upgrades and deletes) run in a bounded number of
slots. A job submitted while the slots are taken, for example a delete sent
during a long download, is reported as queued until a slot is free:

```json
{"error":null,"processed":false,"message":"queued","phase":"queued"}
```

A job ID is queryable from the moment `/models/apply` returns it, so a `404`/`500`
from this endpoint means the ID is genuinely unknown rather than merely waiting
its turn.
