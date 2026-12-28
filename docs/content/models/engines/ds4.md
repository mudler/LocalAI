+++
disableToc = false
title = "ds4 backend"
weight = 32
devbuild = "feature"
+++

The `ds4` backend runs [antirez/ds4](https://github.com/antirez/ds4)'s
`ds4-server` as a child process on a free port of `127.0.0.1` and sends it
the requests through its OpenAI-compatible API. The chat format, the tool
call parsing and the reasoning split are upstream's, for each model family
upstream supports at the version the backend is built from: DeepSeek V4 and
V4.1, Qwen, GLM 5.3 and Mistral 5, in the GGUF files upstream publishes. The
backend runs on CPU (for wiring tests only), CUDA 13 and Metal.

The DeepSeek V4.1 Flash files of upstream also run on the `llama-cpp` backend,
without a conversion: set `backend: llama-cpp` and the same model file.
LocalAI detects the format. The model's trained context is not read from these
files, so set `context_size` if you need a longer window than the default.

A machine with 128 GB of memory that the CPU and the GPU share needs these
options. Without them, the automatic memory fit leaves too little free memory
and the model can run out of it. The gallery entry
`deepseek-v4.1-flash-1214-antirez-iq2_xxs` installs the 2-bit 1214 file with
them:

```yaml
options:
  - cpu_moe:true
  - moe_cache_mib:65536
  - moe_cache_host_mib:2048
```

## Installing a model

The gallery and the importer install DeepSeek V4 and Mistral 5 models. For
another family, write the model YAML by hand with at least:

```yaml
name: my-model
backend: ds4
template:
  use_tokenizer_template: true
function:
  grammar:
    disable: true
parameters:
  model: my-model.gguf
```

`use_tokenizer_template: true` matters: without it every request takes the
path without a chat, where tools are dropped and thinking is off.
`function.grammar.disable: true` lets the model's own tool call format
through, which `ds4-server` parses, instead of a grammar the backend cannot
send.

## Model options

Set them under `options:` as `key:value`. A relative path is resolved in the
model's directory. A bare key such as `ssd_streaming` is on. For
`mtp_draft`, `prefill_chunk`, `power_percent`, `warm_weights`, `quality`,
the `ssd_streaming*` options and `simulate_used_memory`, a value that means
the engine default (`0`, `false`, an empty path) leaves the flag out;
`mtp_margin` below 0 and `power_percent` of 100 or more do too. A steering
scale of `0` and `mtp_margin: 0` are passed on. `kv_cache_space_mb` and
`kv_cache_min_tokens` take a whole number from 1. An unknown key is ignored
with a warning.

| Option | Passed to `ds4-server` as |
|--------|---------------------------|
| `mtp_path` | `--mtp-model`, the MTP draft model |
| `mtp_draft`, `mtp_margin` | `--mtp-draft`, `--mtp-margin` |
| `prefill_chunk` | `--prefill-chunk` |
| `power_percent` | `--power`, applied below 100 |
| `warm_weights`, `quality` | `--warm-weights`, `--quality` |
| `ssd_streaming`, `ssd_streaming_cold` | `--ssd-streaming`, `--ssd-streaming-cold` (Metal and CUDA) |
| `ssd_streaming_preload_experts`, `ssd_streaming_cache_experts` | the flags of the same name with dashes; the second takes a count or a size such as `8GB` |
| `simulate_used_memory` | `--simulate-used-memory`, a size such as `64GB` |
| `directional_steering_file`, `directional_steering_attn`, `directional_steering_ffn` | `--dir-steering-file`, `--dir-steering-attn`, `--dir-steering-ffn` |
| `kv_cache_dir` | `--kv-disk-dir`, the directory of the disk KV cache |
| `kv_cache_space_mb` | `--kv-disk-space-mb`, the cache budget (upstream's default is 4096 MB) |
| `kv_cache_min_tokens` | `--kv-cache-min-tokens`, the shortest prompt stored (upstream's default is 512 tokens) |
| `ds4_role`, `ds4_layers`, `ds4_listen` | `--role`, `--layers`, `--listen`; the last two are required with `ds4_role:coordinator`. See [layer-split inference]({{%relref "/administration/distributed-mode" %}}#ds4-layer-split-distributed-inference) |
| `ds4_route_timeout` | The backend's own, with `ds4_role:coordinator`: how many seconds a request waits for the workers to cover every layer. Default 60 |
| `expert_profile_path` | `DS4_EXPERT_PROFILE` in its environment: the JSON file where the engine writes how it uses the experts (Metal only) |
| `start_timeout` | The backend's own: how long to wait for the model to load. Seconds or a Go duration; default 30 minutes |
| `stop_timeout` | The backend's own: how long `ds4-server` has to stop (it writes the disk KV cache then) before it is killed. Default 60 seconds |

`ds4_role` with any value other than `coordinator` runs the model
single-node, with a warning.

## Requests

- A chat (`use_tokenizer_template: true`) goes to `ds4-server` as a chat
  completion with its messages, `tools`, `tool_choice` and sampling
  fields. `stop` and `seed` apply. A request with an omitted or non-positive
  `max_tokens` generates at most 256 tokens; see
  [the note on `max_tokens` in the model configuration]({{%relref "/models/model-configuration" %}}).
- `reasoning_effort` takes upstream's levels: `max`, `xhigh`, `high`,
  `medium`, `low`, `minimal` and `none`. Another value is left out, and
  `enable_thinking` switches thinking on or off.
- A request without a chat (`/v1/completions`, `/v1/edits`, Ollama
  `/api/generate`, and the internal features that send one text) becomes a
  single user turn under the model's chat template, with thinking off unless
  the request asks for it. The model answers the text instead of continuing
  it, because upstream has no raw completion. Tools on such a request are
  dropped.
- `ds4-server` does not get, on any request, chat or not: image, audio and
  video input, grammar and `response_format`, logprobs and `logit_bias`, and
  repeat, presence and frequency penalties. They are dropped without an error.
  The sampling fields that apply are `temperature`, `top_p`, `top_k`, `min_p`,
  `seed`, `stop` and `max_tokens`.
- `tool_choice: "none"` turns the tools off.
- Cancelling or dropping a request closes the HTTP request to
  `ds4-server`. It notices the closed connection, or a failed write to a
  stream, and stops the generation at its next safe point; already-streamed
  chunks cannot be retracted.

## Tokenization

`/v1/tokenize` and the router's token counter run upstream's `ds4
--dump-tokens` on the model and read the token IDs from its output.

## The local port has no authentication

`ds4-server` has no access key, so any process on the machine can send
requests to its port. The backend binds it to `127.0.0.1` and never passes
`--cors` or `--trace`. On a shared machine, treat every local user as able
to use the loaded model.

## The disk KV cache

It stores the state of long prompts so that a model restarts warm.
`ds4-server` stores prompts of at least 512 tokens by default and keeps up
to 4096 MB, both settable with the options above.