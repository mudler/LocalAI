# Working on the ds4 Backend

`antirez/ds4` is an inference engine for DeepSeek V4, Qwen, GLM 5.3 and Mistral 5.
LocalAI's ds4 backend does
not link the engine: `backend/go/ds4` is a Go program that runs upstream's
`ds4-server` as a child process and talks to its OpenAI-compatible API. The
chat format, the tool call parsing and the reasoning split of every family are
upstream's, so a new family needs no code here, only a pin bump.

## Architecture

- `pkg/sidecar` starts the child in its own process group on a free port of
  `127.0.0.1`, waits until `GET /v1/models` answers (`ds4-server` opens its
  port only after the model is loaded), keeps the last lines of its output for
  the error when it dies, and stops it with SIGTERM then SIGKILL.
  It is shared with the colibri backend.
- `pkg/openaicompat` translates `PredictOptions` to a
  `/v1/chat/completions` or `/v1/completions` body and the reply and SSE
  stream to `Reply` with `ChatDelta`. It is shared with colibri; the
  differences are `openaicompat.Settings` (`openAI` in `chat.go`).
- `backend/go/ds4` holds what is ds4's own: `options.go` (the option table),
  `chat.go` (the request, thinking and `reasoning_effort`), `ds4.go` (the
  backend lifecycle, including the restart on the next request after a
  crash), `tokenize*.go`.
- Readiness: the backend counts `ds4-server` ready only after its own process
  prints that it listens on its port (`ds4-server: listening on
  http://127.0.0.1:PORT`) and `GET /v1/models` answers, so another local user
  who takes the port while the model loads gets no requests. The check is
  `pkg/sidecar`'s `Config.Output` filter, which also removes the snippets of
  answers that upstream writes to its output (`text_snippet:`,
  `dsml_snippet:`) from the lines the backend keeps. It drops a
  `dsml_snippet:` by upstream's 500-byte limit, so up to 500 bytes of the log
  lines after a short one are missing from the backend's log and errors.
- The native programs, `ds4-server` and `ds4`, are dynamic. The package carries
  its own glibc, and the backend starts them through `lib/ld.so` when it is
  there (`run.sh` sets the library path). `ds4-worker` is a link to `ds4`, the
  name `local-ai worker ds4-distributed` starts it by.

## Pin and build

`backend/go/ds4/Makefile` pins `DS4_VERSION?=<sha>`. The `engine-source` target clones
`antirez/ds4` at that commit into `sources/ds4`, and `engine` builds with
upstream's own targets: `cpu` on a CPU build, `ds4 ds4-server` with `BUILD_TYPE=cublas` and on
Darwin (Metal). LocalAI keeps no list of upstream's object files. The bump bot
(`.github/workflows/bump_deps.yaml`) rewrites the pin; to bump by hand edit the
line and run `make -C backend/go/ds4 purge build`. `-march=native` is whatever
upstream's Makefile sets. The Go backend builds from `backend/Dockerfile.golang`
and the Darwin image from `scripts/build/ds4-darwin.sh`.

| Target | Does |
|---|---|
| `grpc-server` | the Go binary only |
| `engine-source` | upstream's source at the pin, in `sources/ds4` |
| `engine` | `ds4-server` and `ds4` from that source |
| `package` | `package/` for the image (`package.sh`) |
| `build` | all three |
| `test` | the Go suite, with the test binary as a fake `ds4-server` and `ds4`, and upstream's source (`DS4_SOURCE`) for the error texts it relies on |

## Options

`options.go` holds the table `options`: each model option is a key, the
`ds4-server` flag it becomes and a check of its value (number, path in the
model directory, allowed value). A new upstream flag is a new row. Rules:

- `--host`, `--port`, `--cors` and `--trace` are the backend's alone.
- A value that means the engine's default (a draft count or chunk of 0, a
  negative margin, power of 100 or more, an empty path, a switch set to
  `false`) leaves the flag out.
- The argv always carries `--tokens 256` (`defaultMaxTokens`): a request with
  an omitted or non-positive `max_tokens` generates at most 256 tokens, and
  `ds4-server` clamps the limit to the context left after the prompt. The user
  note is in `docs/content/models/model-configuration.md`.
- `start_timeout` (default 30 minutes) and `stop_timeout` (default 60 s) are
  the backend's own, not flags.
- `kv_cache_dir`, `kv_cache_space_mb` and `kv_cache_min_tokens` become
  `--kv-disk-dir`, `--kv-disk-space-mb` and `--kv-cache-min-tokens`. Upstream
  stores prompts of at least 512 tokens by default and keeps 4096 MB.
- `expert_profile_path` reaches `ds4-server` as `DS4_EXPERT_PROFILE`, which
  the engine reads when its option is unset; `ds4-server` has no flag for it.
- `ds4_route_timeout` is the backend's own. `ds4-server` refuses a request at
  once while the workers do not cover every layer, so `run` in `chat.go` sends
  it again every 100 ms until the route forms or the timeout passes, then
  returns `UNAVAILABLE`. A coordinator whose `ds4_layers` do not start at 0
  gets the same wait, since `ds4-server` starts with them and refuses each
  request. It recognises upstream's errors by their text (`routeIncomplete`),
  which a spec checks in upstream's source at the pin, so a bump that rewords
  one fails "Test ds4".
- `ds4_role` other than `coordinator` runs single-node with a warning; the
  other `ds4_*` keys are read only with `ds4_role:coordinator`.
- With only `directional_steering_file`, the backend adds
  `--dir-steering-ffn 0`, so the file alone applies no FFN scale, where
  `ds4-server` would default it to 1.
- Unknown keys are ignored with a warning. The user-facing table is in
  `docs/content/models/engines/ds4.md`.

## Requests

Chats (`use_tokenizer_template: true`) go to `/v1/chat/completions` with
messages, `tools`, `tool_choice` (`none` turns tools off), `stop` and `seed`.
The request names the model `ds4`, because `ds4-server` changes thinking for
alias names such as `deepseek-chat`.

Requests without a chat (`/v1/completions`, `/v1/edits`, Ollama
`/api/generate`, and internal features that send one text) go to
`/v1/completions`, where upstream renders the text as a single user turn under
the model's chat template. The model answers instead of continuing, and
thinking is off unless the request asks. Tools on such a request are dropped;
what every request drops is listed under Requests in
`docs/content/models/engines/ds4.md`.

`reasoning_effort` is passed as upstream names it (`max`, `xhigh`, `high`,
`medium`, `low`, `minimal`, `none`); any other value is left out, so a request
that works does not get a 400. `enable_thinking` becomes upstream's `think`.

## Tokenization

`ds4-server` has no tokenize endpoint. `TokenizeString` runs
`ds4 -m MODEL --dump-tokens --raw-prompt --prompt-file /dev/stdin` and reads
the token IDs of the first line strictly. The CLI needs a seekable file, so
stdin is a memory-only file (`memfd`) on Linux and, where that does not
exist, a temporary file deleted before the text is written. The text is never
in the argv, which `ps` shows. The `tokenize` capability of the e2e suite
guards against a change of the output.

## The local port

`ds4-server` has no access key, so any local process can use its port. The
backend binds `127.0.0.1` and never passes `--cors` or `--trace`. This limit is
permanent and the user documentation says so; do not add an option that opens
the port to the network.

## CUDA architecture (do not build without one)

CUDA builds pass upstream's `ds4 ds4-server` goals plus an architecture the
Makefile chooses. Built with no `-arch`, nvcc targets its default
architecture and the kernels run as JIT'd PTX. On GB10 that silently corrupted
every prefill batch of >=128 tokens (the model emitted text unrelated to the
prompt and never closed its thinking block, so `content` came back empty) and
cost close to two orders of magnitude of prefill throughput (4.21 t/s vs
325.70 t/s, same box, same model). Short prompts stayed correct, which is why
it went unnoticed.

The Makefile therefore picks a gencode list from `CUDA_MAJOR_VERSION` (a build
arg the backend matrix declares) and `uname -m`, and passes it as
`NVCC_ARCH_FLAGS`. Upstream's `CUDA_ARCH` accepts a single value, so it cannot
express the fat binary the images need; a command-line assignment beats its
`:=`. The lists are copied from `backend/go/vllm-cpp/Makefile`, so the CUDA
images cover the same GPUs: amd64 sm_80, 86, 89, 90a, 100a, 103a, 120a, 121a,
and l4t/arm64 sm_87, 90a, 100a, 110, 121a. An empty `CUDA_MAJOR_VERSION` falls
back to upstream's `native` for local builds, and an unrecognised one is a hard
error: no CI runner has a GPU, so a silent `native` there is the failure mode
this guards against.

`DS4_CUDA_HAVE_MXF4` is deliberately unset: upstream defines it only for
single-arch sm_120/sm_121 builds and guards it with a plain `#ifdef`, so it
cannot join older archs. It gates an optional MXFP4 indexer fast path, so
omitting it costs speed, not correctness.

### Verifying a build

Check which flags a configuration resolves to, without compiling anything:

```
make -C backend/go/ds4 BUILD_TYPE=cublas CUDA_MAJOR_VERSION=13 \
  --eval='show: ; @echo [$(DS4_ARCH_MAKEVARS)]' show
```

`make -n engine` is safe too: the `engine` recipe calls plain `make`, not
`$(MAKE)`, because `Dockerfile.golang` probes it that way.

## Build matrix

| Build | Where | Notes |
|---|---|---|
| `cpu-ds4` (amd64 + arm64) | Linux GHA | ds4 considers CPU debug-only; useful only for wiring tests |
| `cuda13-ds4` (amd64 + arm64) | Linux GHA + DGX Spark validation | Primary production path on Linux |
| `ds4-darwin` (arm64) | macOS GHA runners | Metal; `scripts/build/ds4-darwin.sh` |

cuda12 is intentionally omitted. ROCm / Vulkan / SYCL are not applicable.

## Tests and hardware validation

`make -C backend/go/ds4 test` runs the Go suite against the test binary acting
as `ds4-server` and `ds4` (`stub_ds4_test.go`); the job "Test ds4" of
`.github/workflows/test-extra.yml` runs it in CI. CI does not load a model. On
hardware, `tests/e2e-backends` is opt-in through environment variables:

```
BACKEND_BINARY=$(pwd)/backend/go/ds4/package/run.sh \
BACKEND_TEST_MODEL_FILE=/path/to/model.gguf \
BACKEND_TEST_CAPS=health,load,predict,stream,tools,tokenize,long_prefill \
BACKEND_TEST_TOOL_PROMPT="What's the weather in Paris?" \
go test -count=1 -timeout=30m -v ./tests/e2e-backends/...
```

`long_prefill` exercises the GB10 failure above, which appears only past one
prefill batch.

## SSD streaming (running models larger than RAM)

`ssd_streaming` keeps non-routed weights resident and streams routed MoE experts
from the GGUF on cache misses. Upstream's `--help` lists it for Metal, CUDA
and ROCm; the LocalAI images are Metal, CUDA 13 and CPU. Size the cache with
`ssd_streaming_cache_experts:NGB` (omit for upstream's automatic budget). Gallery entries: `deepseek-v4-flash-q4-ssd`
(153 GB Flash on a 128 GB Mac) and `deepseek-v4-pro-q2-ssd` (433 GB Pro,
experimental).

## Distributed mode

Layer-split inference (a model too big for one host, split by layer; the GGUF
must be on every machine) uses upstream's own coordinator and workers. The
coordinator listens and the workers dial in, the inverse of llama.cpp RPC.

- The model YAML options `ds4_role:coordinator`, `ds4_layers:0:19` and
  `ds4_listen:0.0.0.0:1234` become `--role`, `--layers` and `--listen` of
  `ds4-server`. Both of the last two are required with the role.
- Layer split is not available for V4.1, and every machine must run the same
  ds4 version (same upstream commit on every peer).
- `local-ai worker ds4-distributed -- <args>` (`core/cli/worker/worker_ds4.go`)
  execs `ds4-worker` through the package's `lib/ld.so`; `--ds4-args` is passed
  to it. The worker reads the flags of upstream's `ds4`.
- Opt-in e2e: `BACKEND_TEST_DS4_DISTRIBUTED=1` plus
  `BACKEND_TEST_DS4_WORKER_BINARY`, `BACKEND_TEST_DS4_WORKER_LAYERS`,
  `BACKEND_TEST_DS4_COORDINATOR_LAYERS` and `BACKEND_TEST_DS4_LISTEN`.

## Importer

`core/gallery/importers/ds4.go` (`DS4Importer`) auto-detects ds4 weights by
matching the `antirez/deepseek-v4-gguf`, `antirez/mistral-5-nano-gguf` or
`antirez/mistral-5-flash-gguf` repo URI, or the `DeepSeek-V4-Flash-*.gguf` /
`NemoChonk-*-Preview-*.gguf` filename patterns (as a URI base name or in a
repository's file list). **Registered BEFORE `LlamaCPPImporter`** in
`defaultImporters` - both match `.gguf` but ds4 is more specific, and
first-match-wins. The importer emits `backend: ds4` and disables the Go-side
automatic tool-parsing fallback (the backend returns `ChatDelta.tool_calls`
from `ds4-server`, which parses them). A DeepSeek V4 file is stored as
`ds4flash.gguf` (matches ds4's own CLI default); a Mistral 5 file keeps its
own name. From a Mistral 5 repository with no `quantizations` preference it
picks the `-MXFP4.gguf` file, the format Mistral ships.

ds4 is also listed in `core/http/endpoints/localai/backend.go`'s pref-only
slice so the import page (`/app/import-model`) surfaces it as a manual choice for users who
want to force the backend on a non-canonical URI.
