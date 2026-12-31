+++
disableToc = false
title = "llama-cpp-omni backend"
weight = 33
devbuild = "feature"
+++

The `llama-cpp-omni` backend serves [MiniCPM-o](https://huggingface.co/openbmb/MiniCPM-o-5_5)
as one any-to-any model. It takes text, images, audio and video, and it
answers with text and speech. It also runs realtime voice sessions on
`/v1/realtime`, where the model listens all the time and decides itself when
to speak.

The backend runs `llama-omni-server` of the
[llama.cpp-omni fork](https://github.com/tc-mb/llama.cpp-omni) as a child
process on a free port of `127.0.0.1` and talks to it over its WebSocket
protocol. The server is built from the fork at the commit pinned in
`backend/go/llama-cpp-omni/Makefile`, with a small patch series of this
backend on top (`backend/go/llama-cpp-omni/PATCHES.md`). This backend does
not use the `llama-cpp` backend or its patches.

## Supported hardware

LocalAI picks the image that matches the machine. Every image carries the
server built for that hardware.

| Hardware | Platform | Image | Status |
|---|---|---|---|
| CPU | Linux amd64, arm64 | `cpu-llama-cpp-omni` | Built and tested by the fork. |
| NVIDIA CUDA 12 and 13 | Linux amd64 | `cuda12-llama-cpp-omni`, `cuda13-llama-cpp-omni` | The fork's main GPU path. |
| NVIDIA Jetson (CUDA 13) | Linux arm64 | `cuda13-nvidia-l4t-arm64-llama-cpp-omni` | As CUDA. |
| AMD ROCm (hipblas) | Linux amd64 | `rocm-llama-cpp-omni` | New. Built from the fork's HIP target; not yet run on an AMD GPU. |
| Vulkan | Linux amd64, arm64 | `vulkan-llama-cpp-omni` | New. Vulkan comes from llama.cpp, not from the fork's own tests; not yet run on a Vulkan GPU. |
| Apple Silicon (Metal) | macOS arm64 | `metal-llama-cpp-omni` | New. The fork supports Metal on macOS; the image is not yet run on a Mac. |

The speed-ups the fork wrote for CUDA only run on NVIDIA GPUs: the image
preprocessing on the device, and the CUDA graph variants of the speech
model. On the other hardware the server runs those steps on the CPU or with
the plain ggml path. The model files and the configuration are the same on
every row.

The Metal image is one static server with the Metal shaders inside, so it
needs nothing but the macOS system libraries. The ROCm image carries the
rocBLAS and hipBLASLt kernel data in `lib/`, and the backend points the
libraries at it.

## Model files

MiniCPM-o is not one file. The fork loads the LLM GGUF and finds its modules
in folders beside it, with the layout of
[openbmb/MiniCPM-o-5_5-gguf](https://huggingface.co/openbmb/MiniCPM-o-5_5-gguf):

```
MiniCPM-o-5_5-Q4_K_M.gguf     the LLM, set as parameters.model
audio/*.gguf                   audio encoder
vision/*.gguf                  vision encoder
tts/*tts*.gguf                 speech model
tts/*projector*.gguf           speech projector
token2wav-gguf/encoder.gguf, flow_matching.gguf, flow_extra.gguf,
               causal_hift.gguf, prompt_cache.gguf
```

Download the whole repository, or one LLM quantization and all the folders.
The backend checks the layout before it starts the server and names the file
that is missing. With `use_tts:false` the `tts/` and `token2wav-gguf/` files
are not needed.

The full set is about 21 GB. The backend loads all of it when the model loads
(see `warmup`), so the first request does not wait for it.

## Install MiniCPM-o 5.5 from the gallery

The gallery has an entry that downloads the official files of
[openbmb/MiniCPM-o-5_5-gguf](https://huggingface.co/openbmb/MiniCPM-o-5_5-gguf)
into one folder: the Q4_K_M LLM and the audio, vision, speech and
`token2wav-gguf` modules, about 21 GB. Every file has a checksum.

```bash
local-ai models install minicpm-o-5.5
```

The entry selects the `llama-cpp-omni` backend, which LocalAI installs on
first use. It sets what the model needs, so no other flag is required:

| Setting | Why |
|---|---|
| `known_output_modalities: [text, audio]` | Chat completions can answer with speech. |
| `known_usecases: [chat, realtime_audio]` and `pipeline.any_to_any: true` | `/v1/realtime` runs on the model as one speech-to-speech model. |
| `function.xml_format` | Describes the `<tool_call><function name="...">` markup the model writes for tool calls. |
| `function.grammar.disable: true` | The server takes no grammar. |

The examples below use the model name `minicpm-o-5.5`.

### Chat with tools

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "minicpm-o-5.5",
    "messages": [{"role": "user", "content": "What is the weather in Rome?"}],
    "tools": [{
      "type": "function",
      "function": {
        "name": "get_weather",
        "description": "Get the current weather for a city",
        "parameters": {
          "type": "object",
          "properties": {"city": {"type": "string"}},
          "required": ["city"]
        }
      }
    }]
  }'
```

The reply has `tool_calls` with the function name and its arguments. Send the
result back as a `tool` message and the model answers in text. With
`modalities: ["text", "audio"]` the same request also returns speech, but the
model calls the tool less often (see [Limits](#limits)).

### Chat with audio output

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{
    "model": "minicpm-o-5.5",
    "modalities": ["text", "audio"],
    "messages": [{"role": "user", "content": "Say hello in one sentence."}]
  }' | jq -r '.choices[0].message.audio.data' | base64 -d > hello.wav
```

The audio is a WAV file at 24 kHz, or raw `pcm16` when the request sets
`"audio": {"format": "pcm16"}` or `"stream": true`. A user message can also
carry audio (`input_audio`, WAV) or an image, and the model hears or sees it.
See [audio in chat completions]({{%relref "/api/openai-chat-audio" %}}) for the
response shape.

### Realtime any-to-any

Connect a WebSocket client to the realtime endpoint with the model name:

```
ws://localhost:8080/v1/realtime?model=minicpm-o-5.5
```

Stream the microphone as `input_audio_buffer.append` events with 24 kHz PCM.
No VAD model is needed: the model listens all the time and decides itself when
the user has finished. LocalAI sends `input_audio_buffer.speech_started`,
`speech_stopped` and `committed`, and then the reply as
`response.output_audio.delta` events with its transcript. If the user speaks
while the model answers, the reply is cancelled and the model listens again.

To let the model call tools in a session, send them in `session.update`
before the first audio, as in [the realtime API]({{%relref "/api/openai-realtime" %}}).
A call arrives as `response.function_call_arguments.done`. Answer it with a
`function_call_output` item and `response.create`.

### Limits

- **One session per process.** The server runs one session at a time. A
  realtime session holds the model until it closes, and chat requests made
  during it fail with `FAILED_PRECONDITION`. Chat requests wait for each
  other.
- **Mode switch.** Changing between chat, a realtime session and a realtime
  session with tools makes the server load the model again. This takes about
  8 seconds on the first request after the change.
- **Video needs `ffmpeg`.** The server decodes video with `ffmpeg`, which the
  backend image does not contain. Put it on the `PATH` of the host or the image,
  or send images and audio only.
- **Vision slicing is 1 by default.** An image is encoded as one slice
  (`max_slice_nums:1`). Larger values keep more detail of big images, but made
  the model answer with garbage on a CUDA build on Jetson Thor.
- **The model can speak first.** In a realtime session the model can start
  to talk about one second after the session opens, before the user says
  anything. In a session with tools it can make up a question and its
  answer. Wait for that reply to end, or cancel it, before the user speaks.
- **Tools with speech output.** With tools and
  `modalities: ["text", "audio"]` the model sometimes speaks a sentence such
  as "Let me check the weather" and stops without the call. In test runs on
  Jetson Thor it called the tool in all 6 requests whose system prompt named
  the task, in 4 of 7 with no system prompt, and in 3 of 5 with a generic
  one; without audio output it called the tool every time. When it stops
  without a call, it does not make up a result. A system prompt that says
  what the assistant is for helps. A streamed reply that calls a tool streams
  the spoken sentence only, not the call; a non-streamed reply with
  `tool_calls` has no audio.
- **Language of speech replies.** With `modalities: ["text", "audio"]`, no
  system prompt and no tools, the server uses its default voice prompt, which
  is in Chinese, and the model can answer an English question in Chinese. Set
  a system prompt, for example "Always answer in English". The voice is not
  selectable.
- **No user transcript** in realtime sessions.

## Model configuration

```yaml
name: minicpm-o
backend: llama-cpp-omni
context_size: 8192
gpu_layers: 99
parameters:
  model: MiniCPM-o-5_5/MiniCPM-o-5_5-Q4_K_M.gguf
template:
  use_tokenizer_template: true
function:
  grammar:
    disable: true
  xml_format:
    scope_start: "<tool_call>"
    tool_start: "<function name=\""
    tool_sep: "\">"
    key_start: "<param name=\""
    key_val_sep: "\">"
    val_end: "</param>"
    tool_end: "</function>"
    scope_end: "</tool_call>"
known_usecases: [chat, realtime_audio]
known_output_modalities: [text, audio]
pipeline:
  any_to_any: true
```

The gallery entry above writes this file for you.

`use_tokenizer_template: true` makes LocalAI send the messages, which the
server formats with the model's own chat format. `function.grammar.disable`
is needed because the server takes no grammar. `known_output_modalities`
with `audio` lets the chat endpoint answer with speech (see
[audio in chat completions]({{%relref "/api/openai-chat-audio" %}})), and
`realtime_audio` with audio output runs `/v1/realtime` on the model as one
speech-to-speech model (see
[the realtime API]({{%relref "/api/openai-realtime" %}})).

## Chat completions

- **Text.** System, user and assistant messages go to the model. The server
  uses at most the last 8 messages, and cuts each text part at 1200
  characters.
- **Images, audio, video.** They are attached to the last user message. The
  server uses one image (the last) and one audio clip (the first). Audio must
  be WAV; the backend converts it to 16 kHz mono. Video is decoded by the
  server with `ffmpeg`, which the backend image does not contain, so video
  input works only where `ffmpeg` is on the `PATH`.
- **Speech.** With `"modalities": ["text", "audio"]` the reply has 16-bit PCM
  audio at 24 kHz. The voice is the model's default voice; `audio.voice` is
  ignored. The system prompt and the tools stay in the prompt. Without either,
  the server uses its default voice prompt, which is in Chinese (see
  [Limits](#limits)).
- **Sampling.** `temperature`, `top_p`, `top_k`, `repeat_penalty`, `seed` and
  `max_tokens` (default 512) are sent to the server.
- **Tools.** The tool list is put in the system prompt in the format the
  model was trained with for realtime tool calls, and calls in the reply are
  parsed into `tool_calls`. Tool results go back to the model as user turns.
  This is best effort: the fork has no tool support for chat turns.
- **One request at a time.** The server runs one session. Other requests
  wait for it. A cancelled request stops the session on the server.

## Realtime sessions

A realtime session holds the model for as long as it is open. Chat requests
made during the session fail at once with `FAILED_PRECONDITION`.

- **Turn detection.** Without a VAD model in the pipeline, the session starts
  with `server_vad`, and the model decides when the user stopped speaking. The
  backend sends `input_audio_buffer.speech_started` when the input gets loud
  (`vad_threshold`), and `speech_stopped` and `committed` when the model
  starts to answer. With `turn_detection: null`, the client commits the turn
  and the backend feeds the model silence until it answers.
- **Output.** Audio comes at 24 kHz, with the transcript. A reply the client
  cancels makes the model stop and listen again.
- **Tools.** When the session declares tools, the backend opens the model in
  its function-call mode. A call ends the reply with
  `response.function_call_arguments.done`; send the result with
  `conversation.item.create` (`function_call_output`) and then
  `response.create`. The tools and the instructions can be changed only before
  the first audio of the session.
- There is no transcript of the user's speech, and the voice is not
  selectable.

The server keeps one model in memory per mode. Changing between chat, a
realtime session and a realtime session with tools makes the server load the
model again.

## Model options

Set them under `options:` as `key:value`.

| Option | Default | Meaning |
|---|---|---|
| `use_tts` | `true` | Load the speech model. `false` gives a text-only model and needs no speech files. |
| `warmup` | `true` | Create the model at load time instead of at the first request. |
| `start_timeout` | `120` | Seconds to wait for the server to start. |
| `warmup_timeout` | `1800` | Seconds to wait for the model to load. |
| `stop_timeout` | `30` | Seconds to wait for the server to stop before it is killed. |
| `vad_threshold` | `500` | RMS level of 16-bit input that counts as speech in realtime sessions. |
| `max_pad_units` | `20` | Seconds of silence fed to the model after a manual commit before the reply ends empty. |
| `max_slice_nums` | `1` | Most slices the vision encoder cuts an image or video frame into in chat requests, from 1 to 9. `0` lets the server choose. More slices keep more detail of large images, but on a CUDA build on Jetson Thor they made the model answer with garbage, so the default is one. |

`context_size`, `gpu_layers` and `threads` are passed to the server.
