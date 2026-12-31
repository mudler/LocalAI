+++
disableToc = false
title = "Chat audio output"
weight = 25
description = "Get a spoken answer from /v1/chat/completions with the OpenAI modalities and audio fields."
keywords = ["audio","speech","modalities","any-to-any","omni","chat completions"]
+++

A model that speaks can answer a chat request with audio next to the text, the way OpenAI's audio-capable chat models do. The request and response use the OpenAI shapes.

## Turn it on for a model

The model must declare that it produces audio. Add it to `known_output_modalities` in the model configuration:

```yaml
name: my-omni-model
backend: my-any-to-any-backend
known_output_modalities:
  - text
  - audio
```

A request for audio on a model that does not declare `audio` there gets a `400`. A text-to-speech use case alone is not enough, because it does not make the chat endpoint speak.

## Request

Add `modalities` and, optionally, `audio`:

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "my-omni-model",
    "modalities": ["text", "audio"],
    "audio": {"voice": "alloy", "format": "wav"},
    "messages": [{"role": "user", "content": "Say hello."}]
  }'
```

| Field | Values | Notes |
|---|---|---|
| `modalities` | `"text"`, `"audio"` | Missing, or `["text"]`, gives the usual text answer. Any other value is a `400`. |
| `audio.format` | `wav` (default), `pcm16` | `wav` is a RIFF file. `pcm16` is raw signed 16-bit little-endian mono PCM. Other formats are a `400`. |
| `audio.voice` | string | Passed to the backend as a hint. Its meaning depends on the backend. |

`audio` options with a `modalities` list that does not hold `"audio"` are a `400`. Without `modalities`, the `audio` options are ignored and the answer is text. A streaming request accepts only `pcm16` and uses it by default.

The server tells the backend that audio is wanted with two request metadata keys: `output_modalities` (`text,audio`) and `audio_voice`.

## Response

```json
{
  "object": "chat.completion",
  "choices": [{
    "index": 0,
    "finish_reason": "stop",
    "message": {
      "role": "assistant",
      "content": "Hello!",
      "audio": {
        "id": "audio_9f1c…_0",
        "data": "UklGR…",
        "transcript": "Hello!",
        "expires_at": 1767100000,
        "sample_rate": 24000
      }
    }
  }]
}
```

- `data` is the base64 audio in the requested format.
- `transcript` is the text of the answer. The text also stays in `content`, so a client that reads only text keeps working. This differs from OpenAI, which leaves `content` empty when audio is present.
- `sample_rate` is a LocalAI addition. OpenAI always uses 24000 Hz; a local model may use another rate. For `wav` the rate is also in the file header.
- `expires_at` is informational. LocalAI does not keep the audio: it is only in this response.
- When the backend returns no audio for a choice, the choice has no `audio` object.

## Streaming

With `"stream": true`, audio arrives as `delta.audio` objects in the usual `chat.completion.chunk` events:

```json
{"choices":[{"index":0,"delta":{"audio":{"id":"audio_9f1c…","data":"AQAC…","transcript":"Hello","sample_rate":24000}}}]}
```

- Every `data` is base64 `pcm16`. Join the decoded slices in order to get the clip.
- Every delta of one stream has the same `id`.
- `transcript` holds the text that came with the slice, and can be empty. Text deltas keep arriving in `delta.content` as before, so the transcript pieces repeat the content deltas.
- Clients that do not know `delta.audio` see a delta without `content` and skip it.

## What a backend returns

A backend sends audio in the `audio` field of its `Reply`, next to `message`:

- Raw signed 16-bit little-endian mono PCM. No header and no container.
- `audio_sample_rate` in the same reply gives the rate in Hz. Zero means 24000.
- In `Predict`, one reply holds the whole clip. In `PredictStream`, each reply holds one slice of the same clip, and the slices are joined in the order they arrive. A slice can come in a reply with no text, and a text slice can come with no audio.
