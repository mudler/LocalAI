+++
disableToc = false
title = "TinyASR backend"
weight = 50
+++

[TinyASR](https://github.com/dkaraush/tinyasr) is a small speech recognition engine for
the CPU. Its INT4 packs are 30-40 MB each and cover about 75 languages. The
`tinyasr` backend serves transcription with word timestamps, streaming transcription and
live (realtime) transcription.

TinyASR is developed by its authors, not by the LocalAI project.

{{% notice warning %}}
TinyASR and its models are licensed **GPL-3.0-or-later**. LocalAI is MIT and contains no
TinyASR code: the library is compiled into this backend only, and runs in the backend
process. The backend package carries the licence text, the upstream commit and its
source in `licenses/`. Check that the GPL suits your use before you redistribute the
backend or the models. The models are trained mainly on YODAS v3 (CC BY 3.0).
{{% /notice %}}

The backend runs on Linux (x86_64 and arm64) and macOS. It does not run on Windows.

## Installing

Install a model from the model gallery. LocalAI installs the backend with it.

```bash
local-ai models install tinyasr-en-es-it-pt
```

The gallery has one model for each pack, named `tinyasr-<pack>`. A pack with one
language sets it as the `language` option; for the other models, send `language` with each
request.

You can also add a model by hand or with an import. Then install the backend first:

```bash
local-ai backends install tinyasr
```

### Configure a model by hand

A model needs a pack and the Silero VAD ONNX model, both from
[TelegramMessenger/TinyASR](https://huggingface.co/TelegramMessenger/TinyASR/tree/main/models).
Download them into the same folder under your models directory:

```bash
mkdir -p models/tinyasr
for f in en-es-it-pt.tzf.gz silero_vad.onnx.gz; do
  curl -L -o "models/tinyasr/$f" \
    "https://huggingface.co/TelegramMessenger/TinyASR/resolve/main/models/$f"
done
```

Create `models/tinyasr-en-es-it-pt.yaml`:

```yaml
name: tinyasr-en-es-it-pt
backend: tinyasr
known_usecases:
  - transcript
threads: 4
parameters:
  model: tinyasr/en-es-it-pt.tzf.gz
options:
  - language:it
```

Both `.gz` and unpacked files work.

### Import a model

The import downloads the pack and the VAD model and writes the configuration:

```bash
curl http://localhost:8080/models/import-uri \
  -H "Content-Type: application/json" \
  -d '{"uri": "huggingface://TelegramMessenger/TinyASR", "preferences": {"language": "it"}}'
```

The `language` preference picks the pack for that language and sets it as the `language`
option. Without it, the import takes the `en-es-it-pt` pack and sets no default language.

| Option | Meaning |
|---|---|
| `language:<code>` | Language for requests that name none. Without it, each request must name one. |
| `vad_model:<path>` | The VAD model, relative to the models directory. Default: `silero_vad.onnx` or `silero_vad.onnx.gz` next to the pack. |
| `beam_size:<1-32>` | Beam width. Default: the library's own value. |

`threads` sets the number of threads of the model when it loads. The thread count of a
single request is ignored.

## Language

TinyASR does not detect the language. Each recognition uses exactly one language: the
`language` of the request, else the `language` option. A missing language, a language the
pack does not have, or a list of languages is an error that names the codes of the pack.
A bare code such as `zh` or `uz` selects the first variant of the pack.

## Transcription

```bash
curl http://localhost:8080/v1/audio/transcriptions \
  -F model="tinyasr-en-es-it-pt" \
  -F file="@speech.wav" \
  -F language="en" \
  -F response_format="verbose_json"
```

LocalAI converts the input to mono 16 kHz audio with `ffmpeg`. The `verbose_json`
response has segments with word timestamps. Add `-F stream=true` to receive the text of
each segment as it is recognized. `translate` and `prompt` are not supported:
`translate` is an error and `prompt` is ignored.

## Live transcription

A [realtime]({{%relref "/api/openai-realtime" %}}) pipeline can use a TinyASR model
as its transcription model. Set the language in the session, or with the `language`
option of the model. The backend accepts 16 kHz audio and sends text only when the
library has committed it; provisional text is not sent. The backend also reports the
end of an utterance, which `semantic_vad` turn detection uses.

## Models and language codes

The gallery name of a pack is `tinyasr-<pack>`, and its file is `<pack>.tzf.gz` in the
`models` folder of the model repository.

| Pack | Language codes |
|---|---|
| `am` | `am` |
| `ar` | `ar`, `ar-EG`, `ar-Levantine`, `ar-Gulf`, `ar-IQ`, `ar-MA`, `ar-DZ`, `ar-TN`, `ar-LY`, `ar-SD`, `ar-YE`, `ar-MR` |
| `be` | `be` |
| `bg-sr-hr-bs-sl-mk` | `bg`, `sr`, `sr_latn`, `hr`, `bs`, `sl`, `mk` |
| `bn` | `bn` |
| `el` | `el` |
| `en-es-it-pt` | `en`, `es`, `it`, `pt` |
| `en-fa` | `en`, `fa` |
| `en-km` | `en`, `km` |
| `en-ru-uk` | `en`, `ru`, `uk` |
| `fa` | `fa` |
| `fr-de` | `fr`, `de` |
| `gu-bn-pa-si-or-as` | `gu`, `bn`, `pa`, `si`, `or`, `as` |
| `he` | `he` |
| `hi-mr-ur` | `hi`, `hi-Deva`, `mr`, `mr-Deva`, `ur` |
| `hu-fi-et` | `hu`, `fi`, `et` |
| `id-ms` | `id`, `ms` |
| `ja` | `ja`, `ja-Hira`, `ja-Kana` |
| `ka-hy` | `ka`, `hy` |
| `kk-ky` | `kk`, `ky` |
| `ko` | `ko` |
| `ku` | `ku-Kurmanji`, `ku-Sorani` |
| `lt-lv` | `lt`, `lv` |
| `mn` | `mn` |
| `my` | `my` |
| `nl-sv-no-da-is-af` | `nl`, `sv`, `no-Bokmål`, `no-Nynorsk`, `da`, `is`, `af` |
| `pl-cs-sk` | `pl`, `cs`, `sk` |
| `ro-sq` | `ro`, `sq` |
| `ta-te-kn-ml` | `ta`, `te`, `kn`, `ml` |
| `tg` | `tg` |
| `th-lo` | `th`, `lo` |
| `tk` | `tk` |
| `tr-az` | `tr`, `az` |
| `tt-ba` | `tt`, `ba` |
| `uz` | `en`, `uz-Latn`, `uz-Latin-Russian`, `uz-Cyrl` |
| `vi` | `vi` |
| `yue` | `yue` |
| `zh` | `zh-Hans`, `zh-Hant` |
