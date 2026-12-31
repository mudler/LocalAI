# basalt (experimental)

A LocalAI backend for the [Basalt](https://github.com/jesdga95/basalt) inference
engine (MIT). It starts `basalt --serve` as a child process and drives its
stdin/stdout line protocol through the shared driver in `pkg/lineengine`. User
documentation: `docs/content/models/engines/basalt.md`.

**Status: experimental. Nothing here has run against a real Basalt engine or a
real model.** The tests use a stub engine (`e2e/stub_engine.py`) and a synthetic
model file (`e2e/make_pack.py`, tokenizer sections only). The CUDA images are
built by CI and have not been started on a GPU.

## Layout

| File | What it does |
|---|---|
| `basalt.go` | The gRPC backend: Load, Free, Status, Predict and PredictStream (with ChatDeltas), TokenizeString, Detokenize. |
| `engine.go` | Basalt's lines: `GEN`/`BGEN`, the `P` logprob line that comes before its token, `DONE`. The process, the batch slots and STOP live in `pkg/lineengine`. |
| `helper.go`, `basalt_helper.py` | The helper: Basalt's own Python code (`serve/`) renders the prompt, writes the engine's sampling words and parses the reply. |
| `options.go` | Model options to engine flags. |
| `request.go` | The proto request to the OpenAI fields Basalt's code reads. |
| `deltas.go`, `text.go` | Parser events to ChatDeltas, logprobs, UTF-8 joining and raw stop strings (shared in shape with the strata backend). |
| `Makefile`, `package.sh`, `run.sh` | Fetch the pinned release archive and a portable Python, assemble the image. |
| `e2e/` | The stub engine, the synthetic model file and the stub package for `make test-extra-backend-basalt`. |

## Tests

```bash
make -C backend/go/basalt test                      # unit tests; the helper specs skip without Basalt
make -C backend/go/basalt engine-source             # Basalt's Python modules at the pinned commit
BASALT_ROOT=$PWD/backend/go/basalt/sources/basalt BASALT_TEST_PYTHON=python3 \
  go test -race ./backend/go/basalt/                # also the specs with Basalt's helper
make test-extra-backend-basalt                      # the shared gRPC e2e suite against the stub
```

The Python needs the packages of `requirements.txt`.

## Not done

- Image input (Basalt reads images inside the engine, `--vision dynamic`, over
  `ENC` lines the backend does not send yet).
- Text prompts (`GENT`/`BGENT`): the driver supports them, but the backend sends
  ids so that it can count the prompt and report its tokens.
- Basalt's server features that need more than one engine run per request:
  the thinking budget and wrap-up, the tool-call retry, conversation affinity.
