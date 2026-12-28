# tinyasr backend

Speech-to-text on the CPU with [TinyASR](https://github.com/dkaraush/tinyasr).
It serves file transcription with word timestamps, streaming transcription and
live (realtime) transcription.

## Licence

This backend's image is **GPL-3.0-or-later**, unlike the rest of LocalAI (MIT).

- The TinyASR library and the models are GPL-3.0-or-later.
- No TinyASR code is in the LocalAI repository. The `Makefile` fetches the
  pinned commit and compiles it into `libtinyasr`, which only this backend
  process loads.
- The built package carries the licence text, the exact upstream commit, the
  corresponding source and the build command in `licenses/`.
- The Go files in this directory are MIT. Combined with `libtinyasr` in one
  process, the distributed backend is covered by the GPL.

The models are trained mainly on [YODAS v3](https://huggingface.co/datasets/espnet/yodas2)
(CC BY 3.0). The voice activity detector is [Silero VAD](https://github.com/snakers4/silero-vad) (MIT).

## Build and test

```bash
make -C backend/go/tinyasr          # needs protoc stubs; uses cargo, or installs a pinned toolchain under sources/
make -C backend/go/tinyasr test
```

The specs that need a model run when these variables are set:

| Variable | Value |
|---|---|
| `TINYASR_TEST_MODEL` | a `.tzf` or `.tzf.gz` pack |
| `TINYASR_TEST_VAD` | `silero_vad.onnx` or `.onnx.gz` |
| `TINYASR_TEST_WAV` | a speech recording |
| `TINYASR_TEST_LANG` | the language of the recording, one the pack has |

Platforms: Linux (amd64, arm64) and macOS. Windows is not supported.

User documentation: `docs/content/models/engines/tinyasr.md`.
