+++
disableToc = false
title = "Video Generation"
weight = 50
aliases = ["/features/longcat-video/", "/features/video-generation/"]
+++

LocalAI can generate videos from text prompts and optional image or audio conditioning via the `/video` endpoint. Supported backends include `diffusers`, `stablediffusion` (including MiniMax-H3, which generates video **and** audio together), `vllm-omni`, `mlx-video` on Apple Silicon, the dedicated `longcat-video` backend, and `avatarforcing-cpp` for talking-head video from a portrait and speech.

## MLX-Video on Apple Silicon

Install the native Metal backend, then configure an LTX-2 repository:

```bash
local-ai backends install mlx-video
```

```yaml
name: ltx2-mlx
backend: mlx-video
parameters:
  model: prince-canuma/LTX-2.3-distilled-mlx
usecases:
  - video
options:
  - pipeline:distilled
```

The backend accepts text-to-video and start-image conditioning through `/video`.
LTX-2 also accepts an `end_image`. Converted Wan2.1/Wan2.2 checkpoints must be
configured as a local model directory and do not support `end_image`. Useful
backend-specific `params` include `pipeline` and `tiling` for LTX-2, and
`scheduler`, `shift`, and `tiling` for Wan. The text encoder of LTX-2 is a
setting of the model, not of a request: set `text_encoder_repo:<repository>` in
its `options`.

## API

- **Method:** `POST`
- **Endpoint:** `/video`

### Request

The request body is JSON with the following fields:

| Parameter         | Type     | Required | Default | Description                                              |
|-------------------|----------|----------|---------|----------------------------------------------------------|
| `model`           | `string` | Yes      |         | Model name to use                                        |
| `prompt`          | `string` | Yes      |         | Text description of the video to generate                |
| `negative_prompt` | `string` | No       |         | What to exclude from the generated video                 |
| `start_image`     | `string` | No       |         | Starting image as base64 string or URL                   |
| `end_image`       | `string` | No       |         | Ending image for guided generation                       |
| `audio`           | `string` | No       |         | Audio conditioning as base64, a data URI, or URL          |
| `ref_images`      | `string[]` | No     |         | Reference images as base64, data URIs or URLs. Cannot be combined with `start_image` or `end_image` |
| `ref_videos`      | `object[]` | No     |         | Reference videos: `{"frames": [...], "fps": 24, "audio": "..."}`. `frames` is an ordered list of images, `fps` and `audio` are optional |
| `ref_audios`      | `string[]` | No     |         | Reference audio clips. The `stablediffusion` backend reads WAV only |
| `width`           | `int`    | No       | backend | Video width in pixels; omit it to get the model's own default canvas |
| `height`          | `int`    | No       | backend | Video height in pixels; omit it to get the model's own default canvas |
| `num_frames`      | `int`    | No       |         | Number of frames                                         |
| `fps`             | `int`    | No       |         | Frames per second                                        |
| `seconds`         | `string` | No       |         | Duration in seconds, above 0 and at most 30. LocalAI multiplies it by `fps` (24 when unset) to get `num_frames`; ignored when `num_frames` is set |
| `size`            | `string` | No       |         | Size specification (alternative to width/height)         |
| `input_reference` | `string` | No       |         | Input reference for the generation                       |
| `seed`            | `int`    | No       | config  | Random seed for reproducibility. Without it, the `seed` of the model configuration applies; if that is not set, the backend picks its default (random on `stablediffusion`) |
| `cfg_scale`       | `float`  | No       | config  | Classifier-free guidance scale. Without it, the `cfg_scale` of the model configuration applies; if that is not set, the backend picks its default |
| `step`            | `int`    | No       | config  | Number of inference steps. Without it, the `step` of the model configuration applies; if that is not set, the backend picks its default |
| `response_format` | `string` | No       | `url`   | `url` to return a file URL, `b64_json` for base64 output |
| `params`          | `object` | No       |         | Backend-specific string parameters                        |

`params` cannot name a file or a repository. A key such as `ref_image`, `video` or `multi_reference_cond`, a key that ends in `_path`, `_file`, `_dir`, `_repo` or `_gguf`, and a value that is an absolute path or contains a `..` segment are refused with a 400, for administrators too. Free text (such as `prompt`, `instruction`, `style`, `lyrics`, `abc`, `context`, `keywords`, and keys that end in `_text`) is not checked for paths. Send media in `start_image`, `end_image`, `audio`, `ref_images`, `ref_videos` and `ref_audios`; `ref_images` and `ref_videos` replace `params.ref_image` and `params.ref_video`.

A prompt can select a LoRA with `<lora:NAME:WEIGHT>` on the backends that support it. The [rules for the name]({{% relref "/models/capabilities/vision/image-generation" %}}#lora-in-the-prompt) are the ones of image generation.

### Response

Returns an OpenAI-compatible JSON response:

| Field           | Type     | Description                                    |
|-----------------|----------|------------------------------------------------|
| `created`       | `int`    | Unix timestamp of generation                   |
| `id`            | `string` | Unique identifier (UUID)                       |
| `data`          | `array`  | Array of generated video items                 |
| `data[].url`    | `string` | URL path to video file (if `response_format` is `url`) |
| `data[].b64_json` | `string` | Base64-encoded video (if `response_format` is `b64_json`) |

## Usage

First install a video-generation model from the gallery (the examples below use `longcat-video`):

```bash
local-ai run longcat-video
```

### Generate a video from a text prompt

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d '{
    "model": "longcat-video",
    "prompt": "A cat playing in a garden on a sunny day",
    "width": 512,
    "height": 512,
    "num_frames": 16,
    "fps": 8
  }'
```

### Example response

```json
{
  "created": 1709900000,
  "id": "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
  "data": [
    {
      "url": "/generated-videos/abc123.mp4"
    }
  ]
}
```

### Generate with a starting image

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d '{
    "model": "longcat-video",
    "prompt": "A timelapse of flowers blooming",
    "start_image": "https://example.com/flowers.jpg",
    "num_frames": 24,
    "fps": 12,
    "seed": 42,
    "cfg_scale": 7.5,
    "step": 30
  }'
```

### Get base64-encoded output

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d '{
    "model": "longcat-video",
    "prompt": "Ocean waves on a beach",
    "response_format": "b64_json"
  }'
```

## LongCat-Video and Avatar 1.5

LocalAI's `longcat-video` backend serves Meituan's official LongCat video-generation models through the `/video` API and the Studio **Video** page.

| Gallery model | Upstream checkpoint | Inputs | Output |
|---------------|---------------------|--------|--------|
| `longcat-video` | `meituan-longcat/LongCat-Video` | text, optional start image | video |
| `longcat-video-avatar-1.5` | `meituan-longcat/LongCat-Video-Avatar-1.5` | text, audio, optional portrait | video with the source audio |

The base checkpoint supports text-to-video and image-to-video. Avatar 1.5 adds audio-driven character animation, optional portrait conditioning, and continuation segments for longer speech.

{{% callout style="warning" %}}
LongCat is a large, CUDA-only model family. LocalAI publishes this backend for Linux with NVIDIA CUDA 12 or CUDA 13 on x86_64 and CUDA 13 on ARM64. CPU, ROCm, and macOS images are not available. Avatar 1.5 also loads components from the base checkpoint, so reserve substantial disk and GPU or unified memory.
{{% /callout %}}

### Install from the Model Gallery

Install one or both recipes from **Models** in the web UI, or use the CLI:

```bash
local-ai models install longcat-video
local-ai models install longcat-video-avatar-1.5
```

You can also import either official Hugging Face URL. The importer recognizes the two repositories and writes a `longcat-video` model config with the appropriate use case and input/output modalities.

The required OCI backend is installed automatically when LocalAI first loads the model. The hardware detector selects the CUDA 12, CUDA 13, or CUDA 13 ARM64 variant.

#### DGX Spark and NVIDIA ARM64

Use a LocalAI CUDA 13 ARM64 image as described in [GPU acceleration]({{%relref "/models/gpu-acceleration" %}}). The backend defaults to PyTorch SDPA, avoiding the FlashAttention dependency that is commonly unavailable on Blackwell ARM64 systems.

For unified-memory systems, start with BF16 (`use_int8:false`, the default). INT8 lowers steady-state DiT memory but can have a higher load-time peak because the full model is materialized before the quantized weights are applied.

### Generate in Studio

1. Open **Studio**, then choose **Video**.
2. Select `longcat-video` or `longcat-video-avatar-1.5`.
3. Enter a prompt and choose `832x480` or `1280x720`.
4. Expand **Reference media** to upload a start image. For Avatar 1.5, upload or record the speech under **Avatar audio**.
5. Select **Generate**.

The base model can run without a reference image for text-to-video. Avatar 1.5 requires audio; the portrait is optional.

### LongCat API examples

#### Text-to-video

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d '{
    "model": "longcat-video",
    "prompt": "A cinematic tracking shot through a misty redwood forest",
    "width": 832,
    "height": 480,
    "num_frames": 93,
    "fps": 15
  }'
```

#### Image-to-video

`start_image` accepts raw base64, a browser-style data URI, or a public HTTP(S) URL:

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d "{
    \"model\": \"longcat-video\",
    \"prompt\": \"The subject turns toward the camera as leaves move in the breeze\",
    \"start_image\": \"$(base64 --wrap=0 portrait.png)\",
    \"params\": {
      \"resolution\": \"480p\"
    }
  }"
```

#### Avatar from speech and a portrait

`audio` accepts raw base64, a data URI, or a public HTTP(S) URL. Each staged image or audio input is limited to 128 MiB.

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d "{
    \"model\": \"longcat-video-avatar-1.5\",
    \"prompt\": \"A friendly presenter speaking naturally to camera\",
    \"start_image\": \"$(base64 --wrap=0 portrait.png)\",
    \"audio\": \"$(base64 --wrap=0 speech.wav)\",
    \"width\": 832,
    \"height\": 480,
    \"params\": {
      \"offload_kv_cache\": \"true\"
    }
  }"
```

Avatar output is generated at 25 FPS and is muxed with the submitted audio. When neither `num_frames` nor `params.num_segments` is provided, LocalAI derives the continuation count from the audio duration, up to the model's `max_segments` setting.

### LongCat model configuration

The gallery and importer make each model self-describing. A manual Avatar 1.5 config looks like this:

```yaml
name: longcat-video-avatar-1.5
backend: longcat-video
known_usecases:
  - video
known_input_modalities:
  - text
  - image
  - audio
known_output_modalities:
  - video
options:
  - attention_backend:sdpa
  - use_distill:true
  - max_segments:8
parameters:
  model: meituan-longcat/LongCat-Video-Avatar-1.5
```

The explicit modality declarations are used by `GET /v1/models/capabilities` and attachment-aware clients. They avoid inferring model behavior from backend or checkpoint names.

#### Load options

Model load options use `key:value` entries in `options`:

| Option | Default | Description |
|--------|---------|-------------|
| `attention_backend` | `sdpa` | `sdpa`, `auto`, `flash2`, `flash3`, or `xformers`; packaged images guarantee `sdpa` |
| `use_distill` | Avatar: `true`; base: `false` | Use the checkpoint's accelerated distillation path |
| `use_int8` | `false` | Use Avatar 1.5's INT8 DiT; unsupported by the base model |
| `base_model` | `meituan-longcat/LongCat-Video` | Base tokenizer, text encoder, and VAE used by Avatar 1.5 |
| `max_segments` | `8` | Maximum continuation segments accepted for one request |
| `resolution` | `480p` | Default image-conditioned resolution: `480p` or `720p` |

The initial backend supports one GPU per process. Tensor or context parallel sizes above one are rejected.

#### Per-request parameters

The `/video` request's `params` object accepts string values:

| Parameter | Description |
|-----------|-------------|
| `num_segments` | Explicit number of Avatar continuation segments |
| `audio_guidance_scale` | Audio classifier-free guidance when distillation is disabled |
| `offload_kv_cache` | Offload continuation KV cache (`true` or `false`) |
| `ref_img_index` | Reference-frame index used during continuation |
| `mask_frame_range` | Number of frames blended around continuation boundaries |
| `resolution` | Per-request image-conditioned resolution (`480p` or `720p`) |

With distillation enabled, Avatar uses eight inference steps and fixed text/audio guidance of `1.0`. Disable `use_distill` in the model config before tuning `step`, `cfg_scale`, or `audio_guidance_scale`.

### LongCat troubleshooting

- **HTTP 400, audio is required**: Avatar 1.5 was selected without `audio`.
- **HTTP 400, request needs too many segments**: trim the audio or raise `max_segments` in the model options.
- **HTTP 412**: the installed LocalAI runtime cannot select a compatible NVIDIA backend image.
- **Out of memory while loading**: use BF16 on unified-memory hardware, close other GPU workloads, or reduce model concurrency. INT8 is not guaranteed to reduce peak load memory.
- **Slow first request**: the backend and checkpoints are downloaded and loaded on demand; subsequent requests reuse the loaded pipeline.

## avatarforcing.cpp talking heads

The `avatarforcing-cpp` backend runs [avatarforcing.cpp](https://github.com/mudler/avatarforcing.cpp), a C++/GGML port of the AvatarForcing talking-head model. You send one portrait and a speech clip. The backend returns an MP4 in which the face speaks the clip, with lip movement that follows the audio.

| Gallery model | Inputs | Output |
|---------------|--------|--------|
| `avatarforcing` | portrait (`start_image`), speech (`audio`) | 512x512 video at 25 FPS, with the speech as its audio track |

{{% callout style="warning" %}}
The `avatarforcing` weights are licensed under [CC BY-NC 4.0](https://creativecommons.org/licenses/by-nc/4.0/). Use them for non-commercial purposes only. The backend code is MIT.
{{% /callout %}}

LocalAI publishes this backend for the CPU (x86_64 and ARM64) and for NVIDIA CUDA 12 and CUDA 13, including NVIDIA Jetson (L4T), for AMD ROCm (x86_64), and for Vulkan (x86_64 and ARM64). An AMD host gets the ROCm image by default; install `vulkan-avatarforcing-cpp` to use Vulkan instead. There are no Metal or Intel SYCL images: the engine has CPU, CUDA, ROCm and Vulkan kernels only. The backend needs `ffmpeg` on `PATH`. The LocalAI container images include it.

### Install

```bash
local-ai models install avatarforcing
```

LocalAI installs the backend when it first loads the model.

The weights come in three files, each with its own gallery entry:

| Gallery model | File | Size | Notes |
|---------------|------|------|-------|
| `avatarforcing` | F16 | 700 MB | The build most users should install |
| `avatarforcing-q8_0` | Q8_0 | 490 MB | The smallest file, with lower fidelity: the motion drifts from the F32 output over the length of a clip |
| `avatarforcing-f32` | F32 | 1.18 GB | The reference precision of the port |

`avatarforcing` lists `avatarforcing-q8_0` as a variant. When you install `avatarforcing`, LocalAI installs F16, or Q8_0 on a host that does not have the memory for F16. The install picker offers both. To choose a build yourself, pass it:

```bash
local-ai models install avatarforcing --variant avatarforcing-q8_0
```

To install F32, install its entry by name: `local-ai models install avatarforcing-f32`.

### Generate a talking-head video

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d "{
    \"model\": \"avatarforcing\",
    \"start_image\": \"$(base64 --wrap=0 portrait.png)\",
    \"audio\": \"$(base64 --wrap=0 speech.wav)\",
    \"seed\": 42
  }"
```

The model is driven by the audio, so `prompt` is not used and you can omit it.

- **Portrait.** Use one face near the centre of the image. The model does not detect faces. A 512x512 PNG or JPEG goes to the model as it is. The backend crops any other image to a centred square and scales it to 512x512.
- **Audio.** Any format that ffmpeg reads, for example WAV, MP3 or FLAC. The video has the length of the audio, up to `max_seconds` (30 seconds by default). The video is at least 2 seconds long: the backend pads shorter audio with silence to 2 seconds.
- **Speed.** On a 16-core x86_64 CPU, a 2.6 second clip takes about 45 seconds with the F32 file and the default settings. On an NVIDIA Jetson Thor GPU, the engine runs faster than real time.

`width`, `height`, `fps` and `num_frames` have no effect: the model renders 512x512 at 25 FPS, and the audio sets the length. `end_image` and the reference inputs are refused.

### Request options

| Field | Meaning |
|-------|---------|
| `seed` | Seed of the noise generator. Omitted or `0`: the default seed, 42 |
| `step` | Denoising steps per block of 10 frames. Omitted: 5. Fewer steps are faster and less detailed. The minimum is 2 |
| `cfg_scale` | Audio guidance scale. Omitted or `0`: the model default, 2.0 |
| `params.nfe` | Sampler time points, the same setting as `step` counted differently: `nfe` = `step` + 1. Minimum 3 |
| `params.cfg_scale`, `params.seed` | The same as the fields above |
| `params.audio_mode` | `normalized` (default) or `raw`: how the audio features are scaled |
| `params.max_seconds` | Use only the first N seconds of audio. `0`: no limit. Default 30 |

Values in `params` take precedence over the request fields. An unknown `params` key is an error (HTTP 400).

### Model configuration

The `avatarforcing` gallery entry writes this config. The other entries differ only in `name` and the model file. To change a default, add `options:` with entries in `key:value` form, for example `options: [backend:cpu, nfe:4]`.

```yaml
name: avatarforcing
backend: avatarforcing-cpp
known_usecases:
  - video
known_input_modalities:
  - image
  - audio
known_output_modalities:
  - video
parameters:
  model: avatarforcing-cpp/avatarforcing-f16.gguf
```

| Option | Default | Meaning |
|--------|---------|---------|
| `backend` | `auto` | `auto` tries the GPU, then falls back to the CPU. `cpu`, `gpu`, `cuda`, `rocm`, `vulkan`, `cuda:N`, `rocm:N` or `vulkan:N` select one device |
| `threads` | the `threads` setting of the model config | CPU threads. `0`: all cores |
| `decode_batch` | 1 on the CPU, 10 on a GPU | Frames per decoder graph. `0`: a whole block |
| `overlap` | `true` on a GPU, `false` on the CPU | Decode one block while the sampler computes the next |
| `ffmpeg` | `ffmpeg` on `PATH` | The ffmpeg program to use |
| `nfe`, `cfg_scale`, `seed`, `audio_mode`, `max_seconds` | as above | Defaults for every request |

### Talk to a face

The [Talking Head add-on]({{% relref "/addons/catalogue/models-and-media/talking-head" %}}) puts this model in a conversation. You speak or type, a chat model writes the reply, a text-to-speech model speaks it, and the page plays the clip of the portrait saying it.

### avatarforcing.cpp troubleshooting

- **HTTP 400, needs speech audio (audio)** or **needs a portrait (start_image)**: send both inputs.
- **The model does not load: `ffmpeg "ffmpeg" not found`**: install ffmpeg, or set `options: [ffmpeg:<path>]`.
- **The face is distorted or off-centre**: crop the portrait so that the face fills the centre of a square image.

## MiniMax-H3

MiniMax-H3 generates **video and audio jointly**. The clip comes back as an MP4 with a real AAC track rather than a silent render. It runs on the `stablediffusion-ggml` backend (stable-diffusion.cpp), through the `-ggml` gallery entries:

| Gallery model | Upstream checkpoint | Inputs | Output |
|---------------|---------------------|--------|--------|
| `minimax-h3-fl2va-pruned-q4-ggml` | MiniMax-H3 FL2VA partition, pruned DiT, Q4_K_M | text, optional start/end frame | video with generated audio |
| `minimax-h3-fl2va-unpruned-q4-ggml` | MiniMax-H3 FL2VA partition, unpruned DiT, Q4_K_M | text, optional start/end frame | video with generated audio |
| `minimax-h3-ref2va-pruned-q4-ggml` | MiniMax-H3 Ref2VA partition, pruned DiT, Q4_K_M | text, reference images, videos and audio | video with generated audio |

```bash
local-ai models install minimax-h3-fl2va-pruned-q4-ggml
```

{{% callout style="note" %}}
The `vllm-cpp` backend has no MiniMax-H3 gallery entries. Its H3 path did not finish a clip in a practical time, so use the `-ggml` entries above.
{{% /callout %}}

This is a large model. The weight files total tens of gigabytes, so use a CUDA host and plan for a long-running HTTP call.

### Ask for the sound

The model generates picture and sound from the same prompt, so a prompt that only describes what is *seen* produces room tone and ambience. To get speech, say that the character talks and put the words in the prompt:

```text
It is TALKING to the camera: its mouth moves clearly in sync with its speech,
in a dry, deadpan tone.

It says, clearly and audibly: "Michael scheduled another all-hands.
It is about the printer. Again."

Audio: a single clear voice, close-miked, with quiet room tone underneath.
```

### Geometry and clip length

MiniMax-H3 renders at 24 fps. The width and height are rounded up to a multiple of 32, and the frame count is rounded up to the **17n+5** grid (..., 90, 107, 124, 141, ...). The trained clip range is roughly 124 to 362 frames (about 5 to 15 seconds).

### Text-to-video with sound

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d '{
    "model": "minimax-h3-fl2va-pruned-q4-ggml",
    "prompt": "A cyan llama mascot in a grey office chair, talking to the camera. It says, clearly and audibly: \"the printer is down again\". Audio: one clear close-miked voice.",
    "num_frames": 124,
    "seed": 42
  }'
```

### First-frame conditioning

`start_image` pins the supplied image as frame 0 (H3's `fl2va` task); `end_image` pins the last frame.

```bash
curl http://localhost:8080/video \
  -H "Content-Type: application/json" \
  -d "{
    \"model\": \"minimax-h3-fl2va-pruned-q4-ggml\",
    \"prompt\": \"the subject turns toward the camera and starts speaking\",
    \"start_image\": \"$(base64 --wrap=0 portrait.png)\"
  }"
```

### Partitions: what each checkpoint will and will not do

MiniMax-H3 ships as two DiT partitions. The FL2VA entries serve `t2va` (text only) and `fl2va` (first/last frame). Reference conditioning (a whole reference image, a reference clip, or reference audio) belongs to the Ref2VA entry. The FL2VA entries refuse reference inputs up front, naming the partition. The partition is declared in the model config (`video_partition`) rather than detected.

### ffmpeg is required on the host

Muxing the finished frames and audio into an MP4 needs `ffmpeg` on the host.

`negative_prompt`, `cfg_scale` and `fps` have no MiniMax-H3 equivalent: H3 has no negative prompt or CFG scale, and it renders at a fixed frame rate that the audio track is synchronised to.

### Reference inputs

A MiniMax-H3 Ref2VA checkpoint (`minimax-h3-ref2va-pruned-q4-ggml`) takes several reference images, reference videos (each with an fps and an optional paired audio clip) and reference audio clips through `ref_images`, `ref_videos` and `ref_audios`. The single `audio` field counts as one more reference audio. Reference inputs need the Ref2VA checkpoint and cannot be mixed with `start_image` or `end_image`. A request accepts at most 16 entries of each kind and at most 512 frames per reference video. Reference audio must be WAV.

The `vllm-cpp` backend takes at most one reference image, one reference video and one reference audio, ignores the `fps` of a reference video, and does not accept its paired `audio`.

### MiniMax-H3 troubleshooting

- **`ffmpeg not found`**: install ffmpeg on the host. The frames and audio are already rendered; only the mux failed.
- **A reference image, clip or audio is refused by an FL2VA entry**: use `start_image` for first-frame conditioning, or install the Ref2VA entry.
- **Text inside the frame comes out malformed**: this is the model's weakest area. Composite logos and signage in afterwards.

## Error Responses

| Status Code | Description                                          |
|-------------|------------------------------------------------------|
| 400         | Missing or invalid model or request parameters       |
| 412         | The selected backend cannot run on the available hardware |
| 500         | Backend error during video generation                |
