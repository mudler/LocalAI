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
`backend/go/llama-cpp-omni/Makefile`. This backend does not use the
`llama-cpp` backend or its patches. Images are built for CPU and NVIDIA CUDA
12 and 13 (also arm64 with CUDA 13).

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
known_usecases: [chat, realtime_audio]
known_output_modalities: [text, audio]
```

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
  ignored. In this mode the server replaces the system prompt with its own
  voice prompt, so a system prompt and tools have no effect.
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
