+++
disableToc = false
title = "Setting Up Models"
icon = "hub"
description = "Learn how to install, configure, and manage models in LocalAI"
weight = 20
aliases = ["/getting-started/models/"]
+++

{{< diagram "model-resolution" "Model resolution: many sources converge on one resolve, auto-detect backend, load, and serve path" >}}

This section covers everything you need to know about installing and configuring models in LocalAI. You'll learn multiple methods to get models running.

## Prerequisites

- LocalAI installed and running (see [Quickstart]({{% relref "/start/quickstart" %}}) if you haven't set it up yet)
- Basic understanding of command line usage

## Method 1: Using the Model Gallery (Easiest)

The Model Gallery is the simplest way to install models. It provides pre-configured models ready to use.

GPU recommendations require a memory estimate within 95% of the detected model memory budget at a 4096-token context. If none of the sampled candidates fit, the recommendation section is hidden. You can still browse the gallery and check individual models at your intended context size. On the Models page the recommendations appear as a "Best for this machine" list in **Your host**, which the host chip in the page header opens. Once you have installed a model, the list shows only the best fit and offers the others behind "more that fit". The Home page also omits static GPU suggestions when no fitting recommendation is available.

### Via WebUI

1. Open the LocalAI WebUI at `http://localhost:8080`
2. Navigate to **Models → Explore**
3. Browse or search the available models
4. Click "Install" on any model you want
5. Wait for installation to complete. Progress appears in the strip at the top
   of the app, and **Admin → Changes** shows every install in flight, plus
   what failed and what finished (see [Changes]({{% relref "/administration/activity" %}}))

For more details, refer to the [Gallery Documentation]({{% relref "/models" %}}).

The same Models page owns the complete lifecycle. Switch to **Installed** to
search local configurations, filter them by running, idle, disabled, pinned,
or distributed state with **Filters**, and open a model's runtime controls. Load and stop are on
each row; edit, pin, disable, backend logs, and remove are in the row menu and in
the details of the selected model. The current view, search, filter, and
selection are stored in the URL so links and browser history preserve your place.
The host chip in the page header shows the free space on the models disk. Its
**Free up space** button opens a review of what can be removed to free more (see
[Model gallery]({{% relref "/models" %}})).

### Via CLI

```bash
# List available models
local-ai models list

# Install a specific model
local-ai models install gemma-4-e2b-it-qat-q4_0

# Start LocalAI with a model from the gallery
local-ai run gemma-4-e2b-it-qat-q4_0
```

To run models available in the LocalAI gallery, you can use the model name as the URI. For example, to run LocalAI with the Gemma 4 E2B model, execute:

```bash
local-ai run gemma-4-e2b-it-qat-q4_0
```

To install only the model, use:

```bash
local-ai models install gemma-4-e2b-it-qat-q4_0
```

Note: The galleries available in LocalAI can be customized to point to a different URL or a local directory. For more information on how to setup your own gallery, see the [Gallery Documentation]({{% relref "/models" %}}).

### Browse Online

Open the **Models** page of the web interface (for example `http://localhost:8080`) to browse all available models in your browser. You can also run `local-ai models list`, or read the [gallery index](https://github.com/mudler/LocalAI/blob/master/gallery/index.yaml) on GitHub.

On a phone, the model page wraps build descriptions in the **Variants** table
to keep the fit status and install buttons visible.

## Method 1.5: Import Models via WebUI

The WebUI import page (**Models → Import Model**, or **Import Model** when you add a model) takes either a source to resolve or a
configuration to write. Both live on the same page, behind the two tabs in its
header. From a source, it is a short guided flow: source, review, import, done.

### From a source

1. Open the LocalAI WebUI at `http://localhost:8080`
2. Open **Models**, then **Import Model** (the page that adds a model, **Add Model**, has the same button)
3. Paste the source into the **Source** field (e.g. `https://huggingface.co/Qwen/Qwen3-VL-8B-Instruct-GGUF`), or start from one of the examples
4. Review what the page says, then press Enter or click **Import**

While you type, the page reads the spelling of the source (Hugging Face
repository, direct URL, configuration file, OCI image, Ollama model, or a path
on the host) and shows the request the form will send. It also runs the checks
that can be made before the import starts: whether the name is already in use,
whether the chosen backend is installed, and how much disk and memory are free.
The server returns no preview of the model configuration, the size or the memory
a model needs before the import starts, so the page does not show them. They
appear once the import starts, next to the free memory and disk.

The **What you can paste** panel beside the field lists every accepted scheme:
`huggingface://`, `hf://`, a full Hugging Face URL, any direct `https://` URL,
`file://` and absolute paths on the host, `oci://`, `ocifile://`, and
`ollama://`.

Expand **Advanced options** directly below the request preview to override settings before importing.
The controls include backend, name, description, quantizations, MMProj quantizations,
model type, embeddings support, the diffusers-specific fields, and arbitrary
custom key-value preferences. The backend list can be narrowed by modality
first. Fields that the selected backend cannot use are hidden, and anything you
typed into them is kept in case you switch back.

#### What a GGUF repository import picks

When the source is a Hugging Face repository with GGUF files, the llama.cpp
importer chooses the files from the listing. The same choices apply to
`POST /models/import-uri`, where the preferences go in the `preferences` object.

| Preference | Default | Effect |
|------------|---------|--------|
| `quantizations` | `q4_k_m` | Comma-separated quantizations of the main model, best first. A token must match whole: `f16` does not select `bf16`. When none matches, the last model in the listing is used. |
| `mmproj_quantizations` | `f16`, then `bf16` | Comma-separated quantizations of the vision or audio projector, tried before the default order `f16`, `bf16`, `q8_0`, `f32`. `f32` is chosen only when no smaller build exists. |
| `drafter_quantizations` | `q8_0`, then `bf16`, `f16` | Comma-separated quantizations of the speculative-decoding drafter, tried before the default order. Set `none` (or `off`, `no`, `false`) to import no drafter. |

Files that llama.cpp ships next to a model are never imported as the model
itself: drafters (a file name with `dspark-`, `dflash-`, `eagle3-` or `mtp-`, the
sidecar keywords of llama.cpp) and `imatrix` files.

When the repository ships a drafter, the import downloads one next to the
model and writes `draft_model` and the matching `spec_type` into the model
configuration: `draft-dspark` with `spec_n_max:3` for a `dspark-` file,
`draft-dflash` for `dflash-`, `draft-eagle3` for `eagle3-` and `draft-mtp` for
`mtp-`. If a repository has several kinds, the order of preference is DSpark,
DFlash, EAGLE3, then MTP. A drafter is paired only with a model from the same
repository, and only on the `llama-cpp` backend. The import form has no field
for `drafter_quantizations`; add it with a custom preference.

The `stablediffusion-ggml` importer also reads `quantizations` (for example
`q8_0` or `q4_0,q5_0`) for a Hugging Face repository. A token must match whole.
When none matches, or the preference is empty, it takes a `q4_k` file, then a
`q8_0` file, then the first `.gguf` file. It does not take a text encoder or a
VAE as the model while the repository has another `.gguf` file, and it does not
download these companion files.

The source format check does not contact the source or validate it as a model.
An HTTPS URL can point to a web page rather than model weights.

Leaving the backend on auto-detect lets LocalAI choose from the source.
Selecting a backend sends an explicit backend preference in the previewed request. If more
than one installed backend can serve the detected modality, the page says so
and offers the candidates inline. Picking one resubmits the import.

Repositories under `mlx-community` are imported with the native MLX backend.
LocalAI uses Hugging Face's pipeline metadata to select `mlx-vlm` for
vision-language models and `mlx-audio` for text-to-speech models; other MLX
repositories use `mlx`. An explicit backend selection in the import form always
overrides this automatic routing.

Once the import starts, the page reports the download size and the memory the
model needs against what is free, then the current phase, the bytes transferred
and a progress bar. When the model is ready, the page names it and links to a
chat with it and to Models.

### Writing YAML

For full control over model configuration, switch to the **Write YAML** tab and
edit the configuration directly, then click **Create**. The editor provides
syntax highlighting and a copy button, and accepts the same configuration keys
documented under [Advanced]({{% relref "/models/advanced-usage" %}}).

This is especially useful for:
- Custom model configurations
- Fine-tuning model parameters
- Setting up complex model setups
- Editing existing model configurations

When the configuration references remote assets, **Create** does not
download them inside the request: the import is queued like a gallery
installation, and the page reports the job's progress until the model is
ready. These configurations are queued:

- a URL in `parameters.model` or `mmproj`, or `download_files` entries;
- an `hf://` reference or a bare `owner/repo` in `parameters.model`, on a
  backend that consumes a model directory;
- an explicit `artifacts:` block. The configuration file is written once every download
has finished, so a failed download never leaves a config pointing at
files that do not exist. A configuration that only references files
already on disk is written immediately, as before.

The import is listed in **Admin → Changes** while it runs. The files are downloaded
one after the other, and for a configuration with several `download_files`
entries the job says which file it is on, for example `File 2 of 3:
model.gguf`. `GET /api/operations` gives the same as `fileName`, `fileIndex`
and `fileCount`.

A queued import runs through the same installer as a gallery
installation, so it differs from an immediate write in two ways:

- Recommended sampling parameters for the model family (for example
  `temperature` and `top_p`) are added under `parameters:` when the
  configuration does not set them. The immediate write stores your
  configuration exactly as posted.
- When automatic backend installation is enabled, the backend named in the
  configuration is installed as part of the job.

Set the parameters you care about explicitly if you need the same stored
file in both cases.

The same split applies to the API behind the page: `POST /models/import`
answers a queued import with a job id and a status URL to poll
(`/models/jobs/{id}`; the same shape gallery installs use), and a
download-free import with a plain success response.

If you cancel a queued import, the import page and model editor report the
cancellation and stay on the current page. They report success only after the
job succeeds.

## Method 2: Installing from Hugging Face

LocalAI can directly install models from Hugging Face:

```bash
# Install and run a model from Hugging Face
local-ai run huggingface://TheBloke/phi-2-GGUF
```

The format is: `huggingface://<repository>/<model-file>` (<model-file> is optional)

### Examples

```bash
local-ai run huggingface://TheBloke/phi-2-GGUF/phi-2.Q8_0.gguf
```

## Method 3: Installing from OCI Registries

### Ollama Registry

```bash
local-ai run ollama://gemma:2b
```

An `ollama://` import works like this:

- The model must be a GGUF file. LocalAI reads the first bytes of the weights before the download and again after it, and refuses anything else with "this model is not a GGUF file".
- The model name is `<name>-<tag>`, so `ollama://qwen3:8b` becomes `qwen3-8b`. A `library/` prefix is dropped, a `user/model:tag` model becomes `user-model-tag`, and the tag `latest` adds nothing to the name. The weights are saved as `<name>.gguf`.
- The sampling defaults the model's author published (`temperature`, `top_k`, `top_p`, `min_p`, `repeat_penalty`, `seed`, `num_predict` as `max_tokens`, and `stop` as `stopwords`) become the defaults of the model. Other keys, including `num_ctx`, are ignored. The import preferences `temperature`, `top_k`, `top_p`, `min_p`, `repeat_penalty`, `seed`, `max_tokens` and `stopwords` take priority over them.
- A vision model's projector is downloaded as a second file, `<name>-mmproj.gguf`, and set as `mmproj`.
- The chat template stays the one inside the GGUF file. LocalAI does not import the Ollama template, system prompt or license.
- A model or tag that does not exist, or a manifest without model weights, fails the import with an error that names the model.

### Standard OCI Registry

```bash
local-ai run oci://localai/phi-2:latest
```

{{% callout style="note" %}}
On every model download (Ollama and OCI registries, the model gallery, and plain HTTP(S) file URLs alike) LocalAI identifies itself with a `LocalAI/<version> (<os>; <arch>)` `User-Agent` header (for example `LocalAI/v3.2.1 (linux; amd64)`) so registry and gallery operators can attribute usage to LocalAI. Builds from source that carry no stamped version send `LocalAI (<os>; <arch>)` instead.
{{% /callout %}}

### Run Models via URI

To run models via URI, specify a URI to a model file or a configuration file when starting LocalAI. Valid syntax includes:

- `file://path/to/model` (absolute path to a file within your models directory)
- `huggingface://repository_id/model_file` (e.g., `huggingface://TheBloke/phi-2-GGUF/phi-2.Q8_0.gguf`)
- From OCIs: `oci://container_image:tag`, `ollama://model_id:tag`
- Over BitTorrent: `pirateface://owner/repo[/file]`, a `magnet:` link, or a `.torrent` file (see [Download over BitTorrent](#download-over-bittorrent))
- From configuration files: `https://gist.githubusercontent.com/.../phi-2.yaml`

{{% callout style="note" %}}
When using `file://` URLs, the path must point to a file within your models directory (specified by `MODELS_PATH`). Files outside this directory are rejected for security reasons.
{{% /callout %}}

Every blob that LocalAI downloads from an OCI or Ollama registry is checked against its sha256 digest and size. A download that fails the check, or fails for any other reason, leaves no partial file behind.

Configuration files can be used to customize the model defaults and settings. For advanced configurations, refer to the [Customize Models section]({{% relref "/start/customize-model" %}}).

### Examples

```bash
local-ai run huggingface://TheBloke/phi-2-GGUF/phi-2.Q8_0.gguf
local-ai run ollama://gemma:2b
local-ai run https://gist.githubusercontent.com/.../phi-2.yaml
local-ai run oci://localai/phi-2:latest
local-ai run pirateface://TheBloke/phi-2-GGUF/phi-2.Q8_0.gguf
```

### Download over BitTorrent

LocalAI can download a model file with BitTorrent. The same URIs work wherever `huggingface://` works: on the command line, in the `uri` of a `files:` entry, in a gallery entry, and in the import form.

| URI | Meaning |
|---|---|
| `pirateface://<owner>/<repo>/<file>` | One file of a model that [Pirate Face](https://pirateface.co) lists. LocalAI asks the Pirate Face index for the magnet link, the `.torrent` file and the file's SHA-256. |
| `pirateface://<owner>/<repo>` | A whole model. Only the import form and `local-ai run` accept it, because they choose the files to install. |
| `https://pirateface.co/<owner>/<repo>` | The model page. Paste it in the import form, or give it to `local-ai run`: LocalAI lists the files and imports the model like a Hugging Face repository. |
| `magnet:?xt=urn:btih:...` | Any magnet link. It does not need a tracker or a web seed. |
| `https://.../model.torrent`, `/path/model.torrent`, `file:///path/model.torrent` | A `.torrent` file. |

Pirate Face is an index. It does not host files: the files come from BitTorrent peers and from a web seed that Pirate Face runs in front of Hugging Face. A model with a licence gate shows no magnet link until you accept its terms on the Pirate Face site, and LocalAI does not go around that.

**Choose a file in a torrent with several files.** One URI downloads one file. Add `#<path in the torrent>` to a magnet link or `.torrent` URI, or write one `files:` entry per file:

```yaml
files:
  - filename: llama-cpp/models/m/model-Q4_K_M.gguf
    uri: "magnet:?xt=urn:btih:3accbbbe7e0070616755f5f7f4aadc3bbc4db813&tr=...#model-Q4_K_M.gguf"
    sha256: 2e8040ceae7815abe0dcb3540b9995eaa1fa0d2ca9e797d0a635ae4433c68c2d
```

If you give no selector, LocalAI uses the only file of a single-file torrent. Otherwise it looks for the `filename` of the entry in the torrent, by path and then by base name, and stops with an error that lists the files when it cannot decide. A BEP 53 `so=` parameter that names one file also works. LocalAI downloads only the chosen file and refuses a torrent whose file names would leave the target directory.

**Integrity.** The BitTorrent piece hashes always protect the transfer. For a `pirateface://` URI, LocalAI also checks the SHA-256 from the index. For any other magnet or `.torrent`, add `sha256:` to the `files:` entry. Without it, only the piece hashes vouch for the file, and a warning goes to the log.

**Network behaviour.** Downloads use BitTorrent web seeds and peers at the same time. The web seed starts at once; peers join when found. By default LocalAI opens no port for the network: it accepts no incoming peer connection, uses no DHT, and asks no router to forward a port. It stops sharing when the file is complete.

| Flag | Environment variable | Default | Effect |
|---|---|---|---|
| `--torrent-mode` | `LOCALAI_TORRENT_MODE` | `swarm` | `swarm`: web seeds and peers. `webseed`: web seeds only. Opens no socket and contacts no tracker or peer, so it behaves like an HTTP download that checks the torrent's piece hashes. |
| `--torrent-listen-port` | `LOCALAI_TORRENT_LISTEN_PORT` | `0` | A port above 0 listens on all interfaces and lets LocalAI ask the router (UPnP, NAT-PMP) to forward it. |
| `--torrent-dht` | `LOCALAI_TORRENT_DHT` | off | Find peers with the DHT. This opens a UDP socket. Use it for magnet links that name no tracker. |
| `--torrent-metadata-timeout` | `LOCALAI_TORRENT_METADATA_TIMEOUT` | `90s` | How long to wait for peers to send the file list of a magnet link that has no `.torrent` file. The error says that no peers were found. |
| `--torrent-fallback` | `LOCALAI_TORRENT_FALLBACK` | on | If a Pirate Face download fails over BitTorrent, download the same file from Hugging Face, at the revision Pirate Face lists. |
| `--pirateface-url` | `LOCALAI_PIRATEFACE_URL` | `https://pirateface.co` | The index to ask. |

A magnet link or `.torrent` file that does not come from Pirate Face has no Hugging Face file behind it, so there is no fallback: if no peer answers, the download fails. A magnet link with no `.torrent` file needs `swarm` mode, because only peers can send the file list. Downloads resume: LocalAI keeps the `.partial` file and checks again which pieces it already has.

## Method 4: Manual Installation

For full control, you can manually download and configure models.

### Step 1: Download a Model

Download a GGUF model file. Popular sources:

- [Hugging Face](https://huggingface.co/models?search=gguf)

Example:

```bash
mkdir -p models

wget https://huggingface.co/TheBloke/phi-2-GGUF/resolve/main/phi-2.Q4_K_M.gguf \
  -O models/phi-2.Q4_K_M.gguf
```

### Step 2: Create a Configuration File (Optional)

Create a YAML file to configure the model:

```yaml
# models/phi-2.yaml
name: phi-2
parameters:
  model: phi-2.Q4_K_M.gguf
  temperature: 0.7
context_size: 2048
threads: 4
backend: llama-cpp
```

Customize model defaults and settings with a configuration file. For advanced configurations, refer to the [Advanced Documentation]({{% relref "/models/advanced-usage" %}}).

### Step 3: Run LocalAI

Choose one of the following methods to run LocalAI:

{{< tabs >}}
{{% tab title="Docker" %}}

Create the `models` and `data` folders as your own user before you start the container. When you own both folders, LocalAI runs as your user, and the files stay yours on the host. See [Container user and permissions]({{% relref "/start/install/containers#container-user-and-permissions" %}}).

```bash
mkdir -p models data

cp your-model.gguf models/

docker run -p 8080:8080 -v "$PWD/models:/models" -v "$PWD/data:/data" -ti --rm localai/localai:latest --models-path /models --context-size 700 --threads 4

curl http://localhost:8080/v1/completions -H "Content-Type: application/json" -d '{
     "model": "your-model.gguf",
     "prompt": "A long time ago in a galaxy far, far away",
     "temperature": 0.7
   }'
```

{{% callout style="tip" %}}
**Other Docker Images**:

For other Docker images, please refer to the table in [the container images section]({{% relref "/start/install/containers" %}}).
 {{% /callout %}}

### Example:

```bash
mkdir -p models data

wget https://huggingface.co/TheBloke/Luna-AI-Llama2-Uncensored-GGUF/resolve/main/luna-ai-llama2-uncensored.Q4_0.gguf -O models/luna-ai-llama2

cp -rf prompt-templates/getting_started.tmpl models/luna-ai-llama2.tmpl

docker run -p 8080:8080 -v "$PWD/models:/models" -v "$PWD/data:/data" -ti --rm localai/localai:latest --models-path /models --context-size 700 --threads 4

curl http://localhost:8080/v1/models

curl http://localhost:8080/v1/chat/completions -H "Content-Type: application/json" -d '{
     "model": "luna-ai-llama2",
     "messages": [{"role": "user", "content": "How are you?"}],
     "temperature": 0.9
   }'
```

{{% callout style="note" %}}
- If running on Apple Silicon (ARM), it is **not** recommended to run on Docker due to emulation. Follow the [build instructions]({{% relref "/contributing/build-from-source" %}}) to use Metal acceleration for full GPU support.
- If you are running on Apple x86_64, you can use Docker without additional gain from building it from source.
 {{% /callout %}}

{{% /tab %}}
{{% tab title="Docker Compose" %}}

Download the compose file and create the folders for the bind mounts:

```bash
curl -fsSL https://localai.io/install/docker-compose.yaml -o docker-compose.yaml
mkdir -p models backends data configuration
```

In `docker-compose.yaml`, replace the four named volumes with the four bind-mount lines from the comments (`./models:/models` and the others). Then copy the model and start LocalAI:

```bash
cp your-model.gguf models/

docker compose up -d

curl http://localhost:8080/v1/models

curl http://localhost:8080/v1/completions -H "Content-Type: application/json" -d '{
     "model": "your-model.gguf",
     "prompt": "A long time ago in a galaxy far, far away",
     "temperature": 0.7
   }'
```

{{% callout style="tip" %}}
**Other Docker Images**:

For other Docker images, please refer to the table in [the container images section]({{% relref "/start/install/containers" %}}).
 {{% /callout %}}

To keep the named volumes of the compose file instead, copy the model into the running container: `docker compose cp your-model.gguf localai:/models/`.

Note: If you are on Windows, ensure the project is on the Linux filesystem to avoid slow model loading. For more information, see the [Microsoft Docs](https://learn.microsoft.com/en-us/windows/wsl/filesystems).

{{% /tab %}}
{{% tab title="Kubernetes" %}}

For Kubernetes deployment, see the [Kubernetes installation guide]({{% relref "/start/install/kubernetes" %}}).

{{% /tab %}}
{{% tab title="From Binary" %}}

LocalAI binary releases are available on [GitHub](https://github.com/mudler/LocalAI/releases).

```bash
# With binary
local-ai --models-path ./models
```

{{% callout style="tip" %}}
If installing on macOS, you might encounter a message saying:

> "local-ai-git-Darwin-arm64" (or the name you gave the binary) can't be opened because Apple cannot check it for malicious software.

Hit OK, then go to Settings > Privacy & Security > Security and look for the message:

> "local-ai-git-Darwin-arm64" was blocked from use because it is not from an identified developer.

Press "Allow Anyway."
 {{% /callout %}}

{{% /tab %}}
{{% tab title="From Source" %}}

For instructions on building LocalAI from source, see the [Build from Source guide]({{% relref "/contributing/build-from-source" %}}).

{{% /tab %}}
{{< /tabs >}}

### GPU Acceleration

For instructions on GPU acceleration, visit the [GPU Acceleration]({{% relref "/models/gpu-acceleration" %}}) page.

For more model configurations, visit the [Examples Section](https://github.com/mudler/LocalAI-examples/tree/main/configurations).

## Understanding Model Files

### File Formats

- **GGUF**: Modern format, recommended for most use cases
- **GGML**: Older format, still supported but deprecated

### Quantization Levels

Models come in different quantization levels (quality vs. size trade-off):

| Quantization | Size | Quality | Use Case |
|-------------|------|---------|----------|
| Q8_0 | Largest | Highest | Best quality, requires more RAM |
| Q6_K | Large | Very High | High quality |
| Q4_K_M | Medium | High | Balanced (recommended) |
| Q4_K_S | Small | Medium | Lower RAM usage |
| Q2_K | Smallest | Lower | Minimal RAM, lower quality |

### Choosing the Right Model

Consider:

- **RAM available**: Larger models need more RAM
- **Use case**: Different models excel at different tasks
- **Speed**: Smaller quantizations are faster
- **Quality**: Higher quantizations produce better output

## Model Configuration

### Basic Configuration

Create a YAML file in your models directory:

```yaml
name: my-model
parameters:
  model: model.gguf
  temperature: 0.7
  top_p: 0.9
context_size: 2048
threads: 4
backend: llama-cpp
```

### Advanced Configuration

See the [Model Configuration]({{% relref "/models/model-configuration" %}}) guide for all available options.

## Managing Models

### List Installed Models

Ollama clients can list configured models with `GET /api/tags` and loaded models with `GET /api/ps`. Each entry includes `size` in bytes when LocalAI can resolve a non-empty primary weights file on disk. This is the size of that file, not the total size of a multi-file model or its memory use. Unknown sizes are omitted; `/api/ps` also omits `size_vram` because per-model VRAM use is not available.

Model details and capabilities in these lists come from the exact configured model name, including any tag. Use the listed name with `POST /api/show` to get that model's configuration details. If no exact match exists, only the default `:latest` tag can fall back to an untagged configuration; other unknown tags return HTTP 404.

```bash
# Via API
curl http://localhost:8080/v1/models

# Via CLI
local-ai models list
```

### Disk Usage

In the WebUI, the **Installed** tab of **Models** shows how much disk each
installed configuration uses. The **Size** column holds the size on disk, and
for a model that shares files with others it adds the shared part ("1.2 GB
shared"). A file referenced by more than one configuration is counted once in
the total under the table, which also gives the shared total. The inspector
beside the table names the models a model shares files with, and a model page
lists its files under **Usage and history**, with each file's size, the other
models that use it, and whether it is missing. Removing a model frees only its
exclusive files; the files it shares stay while another configuration uses
them. A reference whose file is not on disk (a download that never finished, or
a file removed by hand) is marked on the model and in the cleanup review.

Only an admin can read the report. For anyone else, or if the read fails, the
Size column shows the size of the files the gallery lists, and "size unknown"
for a model the gallery does not list. Gallery sizes update as estimates
arrive, including estimates that were already running when the view opened.

The report behind these views is available directly (admin only):

```bash
curl http://localhost:8080/api/models/storage
```

It returns per-model sizes with the shared portion split out, the
file-to-models relation, and missing references. Files in the models directory
that no configuration references are not included.

### Update a Model

LocalAI checks every six hours whether the gallery entry of an installed model
changed, and tells you on the **Changes** page and in the notification center.
It never upgrades a model by itself. See [Model Updates]({{% relref "/models/model-updates" %}})
for the states, the upgrade steps and the rollback.

### Remove Models

Simply delete the model file and configuration from your models directory:

```bash
rm models/model-name.gguf
rm models/model-name.yaml  # if exists
```

## Troubleshooting

### Model Not Loading

1. **Check backend**: Ensure the required backend is installed

   ```bash
   local-ai backends list
   local-ai backends install llama-cpp  # if needed
   ```

2. **Check logs**: Enable debug mode

   ```bash
   DEBUG=true local-ai
   ```

3. **Verify file**: Ensure the model file is not corrupted

### Out of Memory

- Use a smaller quantization (Q4_K_S or Q2_K)
- Reduce `context_size` in configuration
- Close other applications to free RAM

### Wrong Backend

Check the [Compatibility Table]({{% relref "/models/compatibility-table" %}}) to ensure you're using the correct backend for your model.

## Best Practices

1. **Start small**: Begin with smaller models to test your setup
2. **Use quantized models**: Q4_K_M is a good balance for most use cases
3. **Organize models**: Keep your models directory organized
4. **Backup configurations**: Save your YAML configurations
5. **Monitor resources**: Watch RAM and disk usage

## Scanning GGUF files for malware

Downloaded GGUF files are scanned automatically with a built-in, pure-Go static scanner. The scan **only warns** (a `GGUF scan flagged...` log line, and the same finding as a warning on the install in the web UI, in the History of the Changes page); it never removes a file or fails an install. You can also scan files by hand:

```bash
local-ai models scan ./models/my-model.gguf [--json]
```

Exit codes: `0` clean, `2` suspicious or malicious, `1` the file could not be scanned. The scanner checks for data appended after the last tensor (executable and archive signatures, syscall stubs), non-zero alignment padding, tensors that point outside the file, known malware strings and poisoned chat templates. It never executes the file or the template. See [gguf-radar](https://github.com/Root0ne/gguf-radar) (MIT code, rules CC BY 4.0, by Root0ne), which the checks are ported from, and [LocalAI#13727](https://github.com/mudler/LocalAI/issues/13727).
