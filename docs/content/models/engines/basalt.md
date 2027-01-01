+++
disableToc = false
title = "Basalt backend (experimental)"
weight = 31
devbuild = "feature"
+++

[Basalt](https://github.com/jesdga95/basalt) is an inference engine for NVIDIA Blackwell GPUs that runs mixture-of-experts and dense models from its own `.basalt` model files. Basalt is a separate project. LocalAI wraps it in the experimental `basalt` backend, which starts the engine (`basalt --serve`) as a child process and talks to it over the engine's line protocol.

{{% callout style="warning" %}}
This backend is experimental. It has not been run against a real Basalt engine or a real model. LocalAI's tests start the backend against a stub engine and a synthetic model file. They cover the gRPC surface, Basalt's own prompt and reply code, and the batch slots. They say nothing about the engine, its speed or its output. The CUDA images are built by CI only; they have not been started on a GPU.
{{% /callout %}}

## What you need

- An NVIDIA Blackwell GPU: an RTX 50 series or RTX PRO Blackwell card on Linux x86_64 (`sm_120`), or a DGX Spark (Linux arm64, `sm_121`).
- NVIDIA driver 580 or newer (CUDA 13).
- glibc 2.38 or newer on the host, as on Ubuntu 24.04.
- A `.basalt` model file. Basalt publishes model files on Hugging Face, and its tools convert others; see [Basalt's model list](https://github.com/jesdga95/basalt/blob/main/docs/models/index.md).

## Installing

```bash
local-ai backends install basalt
```

LocalAI picks the image that fits the machine:

| Hardware | Image |
|---|---|
| NVIDIA Blackwell, CUDA 13 (x86_64) | `cuda13-basalt` |
| NVIDIA DGX Spark (arm64, CUDA 13) | `cuda13-nvidia-l4t-arm64-basalt` |

The image holds the Basalt release archive (the engine and Basalt's Python modules), a portable Python with Basalt's Python dependencies, and cuBLAS 13. There is no image for CUDA 12, CPU, AMD, Intel or macOS, because Basalt has no build for them.

## Model configuration

Put the `.basalt` file in the models directory and point a model at it:

```yaml
name: qwen4
backend: basalt
parameters:
  model: Qwen4-35B-A3B-NVFP4.basalt
context_size: 32768
template:
  use_tokenizer_template: true
options:
  - slots:4
```

`use_tokenizer_template: true` lets Basalt's own code render the chat. It reads the chat template from the model file and applies the rules of the model family: the thinking switch, the reasoning effort and the tool-call format. The reply is split into content, reasoning and tool calls by the same code. Without it, LocalAI's prompt is sent as it is and the reply comes back as raw text.

### Options

| Option | Engine flag | Meaning |
|---|---|---|
| `context_size` | `--max-context` | The longest conversation. Basalt's default is 8,192. |
| `main_gpu` | `--gpu` | The GPU to run on. |
| `cache_type_k`, or `kv:<type>` | `--kv` | The KV cache type. `f16` is sent as `fp16` and `q8_0` as `int8`; Basalt's own names (`fp16`, `int8`, `nvfp4`, `fp8`, ...) pass as they are. Which types a model takes is in Basalt's model list. |
| `slots:<n>` | `--max-running` | Requests that run at the same time, 1 to 64. Further requests wait. GLM and ERNIE models run one slot. |
| `spec:<n>` | `--spec` | Draft tokens per step; `0` turns drafting off. |
| `drafter:<name>` | `--drafter` | The drafter to use, for a model that has more than one. |
| `grammar:on` | `--grammar on` | Constrain tool calls and JSON output with Basalt's grammar, as Basalt's server does. |
| `engine_args:<args>` | | More engine flags, split on spaces, placed last so they win. |
| `env:KEY=VALUE` | | An environment variable for the engine; repeat the option for more. |
| `model_file:<path>` | | The model file, when it is not the model's `model` field. |
| `ready_timeout:<duration>` | | How long the engine may take to load (default `30m`). |
| `stop_timeout:<duration>` | | How long a stopped request may take to end before the engine is killed (default `2m`). |
| `engine_path`, `basalt_root`, `python` | | Another engine, Basalt tree or Python than the ones in the image. |

### What a request can use

- Chat, completion and streaming, with reasoning and tool calls for every model family Basalt's server reads.
- `temperature`, `top_p`, `top_k`, `min_p`, repetition, frequency and presence penalties, `seed`, `max_tokens` and stop strings.
- `logprobs` and `top_logprobs` (up to 20).
- `logit_bias`, when the engine supports it. With more than one slot Basalt refuses it unless the engine reports per-slot biases, and the backend returns that error.
- Tokenize and detokenize.

Not supported: embeddings, reranking, audio, image and video input, and GBNF grammars from the request. A request with one of them gets an error.

## Model families

The backend reads the model's architecture from the file and uses Basalt's code for it, so every family Basalt v0.12.0 serves is covered in the same way: Qwen4, Qwen3.6 and Qwen3.8, Mistral 5 Nano, DeepSeek V4.1, Hy4 and Hy4.1, Inkling 2, ERNIE 5.5, Gemma 4, GLM 5.3 and Muse Glimmer 1.5. None of them has been run through this backend on real hardware.

## How it works

The backend runs two child processes:

- the engine, `basalt --serve --model <file> [flags]`. It reads and writes token ids over stdin and stdout. With more than one slot, each request runs in an engine slot (`BGEN`), and the backend sends each slot's tokens to its own request.
- a helper, `basalt_helper.py`, which runs Basalt's own Python code (`serve/`) to render the prompt, to work out the engine's sampling words and to turn the generated ids into content, reasoning and tool calls.

Differences from Basalt's own server: one request is one engine run. The server's thinking budget, its wrap-up of a long thinking block, its retry of a broken tool call and its conversation affinity are not used.

## Licensing

Basalt is MIT licensed. The image includes its release archive, with Basalt's licence and third-party notices, and NVIDIA's cuBLAS under the CUDA licence.

## Versions

The backend pins one Basalt release, v0.12.0, in `backend/go/basalt/Makefile`, with the SHA-256 of each archive. A scheduled job (`bump-basalt`) opens a pull request when Basalt publishes a newer release.
