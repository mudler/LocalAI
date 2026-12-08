# BlueTTS v3 backend

This backend serves the BlueTTS v3 ONNX bundle (`notmax123/BlueV3-onnx`) through LocalAI's gRPC TTS interface. The first model load downloads the bundle from Hugging Face unless a local bundle path is supplied.

## Install without Docker

From a LocalAI source checkout:

```bash
make -C backend/python/bluetts install
local-ai --external-grpc-backends "bluetts:$(pwd)/backend/python/bluetts/run.sh"
```

The first model load downloads the default BlueV3 bundle and caches it under
`~/.cache/localai/bluetts` (override with `BLUE_TTS_CACHE_DIR`). To use a local
bundle instead, set `parameters.model` to its directory, either absolute or
relative to LocalAI's models directory. `model_id` in `options` overrides the
model and is passed as a Hugging Face repository ID or local bundle path.

Model configuration example:

```yaml
name: bluetts-v3
backend: bluetts
parameters:
  model: notmax123/BlueV3-onnx
options:
  - voice:noa
  - language:he
```

Supported options include `model_id`, `voice` (voice JSON path or bundled voice name), `language`, `providers` (comma-separated ONNX Runtime providers), `precision`, `speed`, `total_step`, `cfg_scale`, `silence_duration`, `normalize_text`, and `peak_limit`. Per-request `TTSRequest.params` can override synthesis settings; `speed` is also read from `params`.

The backend image contains the runtime, not model weights. For offline use, download the BlueV3 bundle and set `parameters.model` to its directory. BlueTTS voice files must come from the matching BlueV3 checkpoint.
