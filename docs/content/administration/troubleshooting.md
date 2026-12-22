+++
disableToc = false
title = "Troubleshooting"
icon = "build"
weight = 190
aliases = ["/basics/troubleshooting/"]
description = "Find the cause of common LocalAI problems: startup, models, GPUs and downloads."
keywords = ["troubleshooting","errors","debug"]
+++

This guide covers common issues you may encounter when using LocalAI, organized by category. For each issue, diagnostic steps and solutions are provided.

## Quick Diagnostics

Before diving into specific issues, run these commands to gather diagnostic information:

```bash
# Check LocalAI is running and responsive
curl http://localhost:8080/readyz

# List loaded models
curl http://localhost:8080/v1/models

# Check LocalAI version
local-ai --version

# Enable debug logging for detailed output
DEBUG=true local-ai run
# or
local-ai run --log-level=debug
```

### Restarts and long chats

When LocalAI gets `SIGTERM` or `SIGINT` (a rolling update, `docker stop`), it stops in three steps, each with a limit:

| Step | What happens | Limit |
|---|---|---|
| Drain | It stops accepting new requests, makes `/readyz` answer `503` and waits for in-flight requests (chat streams included) to finish. A reply that still streams at the end is cut. | `--shutdown-timeout` (`LOCALAI_SHUTDOWN_TIMEOUT`), default `20s`, plus 1 second for a request that does not stop |
| Close the chats | The chat turns that still run are stopped and stored. A turn that does not stop in time, for example a tool that ignores the stop, is marked interrupted in the database by the closing process itself, so that it can resume. | 15 seconds |
| Other hooks | The rest of the process closes. The chats close inside this step. | 20 seconds in all |

Browser event subscriptions (notifications, chat updates, workspace activity, workflow runs and failover status) disconnect as draining starts. They can reconnect after the restart. Streaming inference requests still get the drain window to finish.

The whole stop takes at most `--shutdown-timeout` plus 21 seconds: 41 seconds with the default. Give the platform a longer termination grace period than that. In Kubernetes the grace period also counts the `preStop` hook, so with `terminationGracePeriodSeconds: 60` and a `preStop` of 10 seconds, 50 seconds are left after `SIGTERM`, and the default leaves 9 to spare. With the Kubernetes default of 30 seconds and no `preStop`, set `--shutdown-timeout` to `5s` or less, or raise the grace period. A process that is killed before it ends leaves its turns running until the stale-turn check (one minute) marks them interrupted. Either way, the chat shows the turn as interrupted and resumes it by itself (see [Chats]({{%relref "/features/chats-and-agents/chats" %}})).

For Docker deployments:

```bash
# View container logs
docker logs local-ai

# Check container status
docker ps -a | grep local-ai

# Test GPU access (NVIDIA)
docker run --rm --gpus all nvidia/cuda:12.8.0-base-ubuntu24.04 nvidia-smi
```

## Request latency diagnostics

Debug logging alone does not enable profiling or request phase timing.
Use [Profiling and request diagnostics]({{% relref "/administration/diagnostics" %}}) for an opt-in, bounded investigation on one frontend.
The guide distinguishes CPU execution, lock waits, discovery filesystem work, and the model router callback.
It includes direct pod port-forward instructions and warnings about unauthenticated, sensitive profiles.
Enable diagnostics only through a separately approved rollout; do not expose profiling through the public API.
Report non-reproduction if matched requests do not reproduce the delay.

## Installation Issues

### Binary Won't Execute on Linux

**Symptoms:** Permission denied or "cannot execute binary file" errors.

**Solution:**

```bash
chmod +x local-ai-*
./local-ai-Linux-x86_64 run
```

If you see "cannot execute binary file: Exec format error", you downloaded the wrong architecture. Verify with:

```bash
uname -m
# x86_64 → download the x86_64 binary
# aarch64 → download the arm64 binary
```

### macOS: the app does not open

**Symptoms:** macOS shows a warning when you open LocalAI, or the app does not start.

**Solution:** The app in the release DMG and the `local-ai` binary are signed with an Apple Developer ID and notarized, so a current release opens without a workaround. Check that you downloaded `LocalAI.dmg` from the [releases page](https://github.com/mudler/LocalAI/releases/latest). To check the signature, run the `spctl` command in the [desktop app guide]({{% relref "/start/install/desktop" %}}#install-on-macos). A copy that was modified or downloaded from another place fails this check.

### macOS: the server stops with "Code Signature Invalid"

**Symptoms:** on Apple silicon, `local-ai` stops with `SIGKILL (Code Signature Invalid)` when it reads a PDF, for example a file added to a collection or a chat.

**Solution:** LocalAI reads PDFs with WebAssembly code that it compiles at run time, and the hardened runtime of macOS allows this only when the binary has the `com.apple.security.cs.allow-unsigned-executable-memory` entitlement. Releases after v5.0.1 are signed with it. On v5.0.0 or v5.0.1, update LocalAI. Until you can, set `chats_index_files` to `false` in the runtime settings: the server then stops reading the text of PDFs in your files, so it does not crash, but PDF text is not searchable. A binary that you build yourself must be signed with `Entitlements.plist` (`make osx-signed`).

### Audio requests fail with "ffmpeg not found"

**Symptoms:** transcription, text to speech in a format other than WAV, or an audio upload fails with `ffmpeg not found`. At start the log shows `ffmpeg is not available; audio conversion will fail`.

**Solution:** LocalAI runs the `ffmpeg` program to convert audio. It does not bundle it. Install it and restart LocalAI:

- Windows: `winget install Gyan.FFmpeg` or `choco install ffmpeg`. You can also download a build and put the folder of `ffmpeg.exe` on `PATH`.
- macOS: `brew install ffmpeg`.
- Linux: use the package manager, for example `apt install ffmpeg` or `zypper install ffmpeg`.

To use a program that is not on `PATH`, set `LOCALAI_FFMPEG_PATH` to its full path, for example `LOCALAI_FFMPEG_PATH=C:\tools\ffmpeg\bin\ffmpeg.exe`.

Chat audio input (`input_audio`, `audio_url`) in Ogg, WebM, MP4/M4A or AAC also needs `ffmpeg`: LocalAI converts it to WAV, up to 10 minutes of audio per request.

## Model Loading Problems

### Model Not Found

**Symptoms:** API returns `404` or `"model not found"` error.

**Diagnostic steps:**

1. Check the model exists in your models directory:
   ```bash
   ls -la /path/to/models/
   ```

2. Verify your models path is correct:
   ```bash
   # Check what path LocalAI is using
   local-ai run --models-path /path/to/models --log-level=debug
   ```

3. Confirm the model name matches your request:
   ```bash
   # List available models
   curl http://localhost:8080/v1/models | jq '.data[].id'
   ```

### Model Fails to Load (Backend Error)

**Symptoms:** Model is found but fails to load, with backend errors in the logs.

**Common causes and fixes:**

- **Wrong backend:** Ensure the backend in your model YAML matches the model format. GGUF models use `llama-cpp`, diffusion models use `diffusers`, etc. See the [compatibility table]({{% relref "/models/compatibility-table" %}}) for details.
- **Backend not installed:** Check installed backends:
  ```bash
  local-ai backends list
  # Install a missing backend:
  local-ai backends install llama-cpp
  ```
- **Corrupt model file:** Re-download the model. Partial downloads or disk errors can corrupt files.
- **Wrong model format:** LocalAI uses GGUF format for llama.cpp models. Older GGML format is deprecated.

### Model Configuration Issues

**Symptoms:** Model loads but produces unexpected results or errors during inference.

Check your model YAML configuration:

```yaml
# Example model config
name: my-model
backend: llama-cpp
parameters:
  model: my-model.gguf  # Relative to models directory
context_size: 2048
threads: 4  # Should match physical CPU cores
```

Common mistakes:
- `model` path must be relative to the models directory, not an absolute path
- `threads` set higher than physical CPU cores causes contention
- `context_size` too large for available RAM causes OOM errors

## GPU and Memory Issues

### GPU Not Detected

**NVIDIA (CUDA):**

```bash
# Verify CUDA is available
nvidia-smi

# For Docker, verify GPU passthrough
docker run --rm --gpus all nvidia/cuda:12.8.0-base-ubuntu24.04 nvidia-smi
```

When working correctly, LocalAI logs should show: `ggml_init_cublas: found X CUDA devices`.

Ensure you are using a CUDA-enabled container image (tags containing `cuda-12` or `cuda-13`). CPU-only images cannot use NVIDIA GPUs.

**AMD (ROCm):**

```bash
# Verify ROCm installation
rocminfo

# Docker requires device passthrough
docker run --device=/dev/kfd --device=/dev/dri --group-add=video ...
```

If your GPU is not in the default target list, open up an Issue. Supported targets include: gfx908, gfx90a, gfx942, gfx950, gfx1030, gfx1100, gfx1101, gfx1102, gfx1103, gfx1150, gfx1151, gfx1152, gfx1153, gfx1200, gfx1201.

**Intel (SYCL):**

```bash
# Docker requires device passthrough
docker run --device /dev/dri ...
```

Use container images with `gpu-intel` in the tag. **Known issue:** SYCL hangs when `mmap: true` is set - disable it in your model config:

```yaml
mmap: false
```

If the Intel diffusers backend exits while importing PyTorch with
`libsycl.so.9: undefined symbol: urDeviceWaitExp, version LIBUR_LOADER_0.12`,
the SYCL library has loaded an incompatible Unified Runtime loader. This happens
before the gRPC server starts; later connection-refused errors are a consequence
of that import failure.

Update the separately installed Intel **diffusers backend** as well as the
`gpu-intel` container image. Updating the parent image alone does not replace a
backend retained in your backends directory. On Linux, the Python backend launcher
prefers `venv/lib` when it contains `libsycl.so*`, ahead of the backend's packaged
`lib` directory and inherited `LD_LIBRARY_PATH`. The venv still needs a compatible
SYCL library, Unified Runtime loader and adapters; changing search order cannot
repair an incomplete runtime installation.

If the failure persists, include the container image digest, installed backend
name and OCI digest, full import traceback, launch command, and any library mounts
in your issue. From inside the affected container, record the inherited
`LD_LIBRARY_PATH`, the installed backend path, and the `libsycl.so*`,
`libur_loader.so*` and `libur_adapter_*` files in both `venv/lib` and `lib`.
Use `readelf --dyn-syms --wide` and `readelf --version-info` on the SYCL library and
loaders to compare their symbols and versions. Running the installed backend's
`run.sh` with `LD_DEBUG=libs,versions` captures which loader is actually selected
under its startup environment. An `import torch` check using the venv Python and
the same library search path can isolate this failure without generating an image.

**Overriding backend auto-detection:**

If LocalAI picks the wrong GPU backend, override it:

```bash
LOCALAI_FORCE_META_BACKEND_CAPABILITY=nvidia local-ai run
# Options: default, nvidia, amd, intel
```

### Wrong VRAM Total Detected

**Symptoms:** the startup log line `Total available VRAM` or the Nodes page shows far more GPU memory than the cards have, often close to the system RAM of the host.

LocalAI reads per-GPU VRAM from the vendor tools (`nvidia-smi`, `rocm-smi`, `xpu-smi`). When they give no figure, it can only fall back to the memory that the PCI enumeration attributes to the card, which is the system RAM of the card's NUMA node. LocalAI does not use that figure for NVIDIA cards, and logs a warning instead.

1. Check that the vendor tool works in the same environment as LocalAI:
   ```bash
   docker exec <container> nvidia-smi --query-gpu=index,name,memory.total,memory.used,memory.free --format=csv,noheader,nounits
   ```
   For NVIDIA containers, the `utility` driver capability puts `nvidia-smi` into the container (`NVIDIA_DRIVER_CAPABILITIES=compute,utility`, or `capabilities: [gpu, utility]` in Docker Compose). The LocalAI images set it by default.
2. Start with `--log-level=debug` and look for `nvidia-smi failed` or a warning that names the detection source.
3. Until detection works, set the total yourself:
   ```bash
   LOCALAI_VRAM_TOTAL=40GB
   ```
   This is different from `LOCALAI_VRAM_BUDGET`, which is the share of the total LocalAI may use. See [VRAM Budget]({{%relref "/models/vram-management#overriding-the-detected-total" %}}).

### Out of Memory (OOM)

**Symptoms:** Model loading fails or the process is killed by the OS.

**Solutions:**

1. **Use smaller quantizations:** Q4_K_S or Q2_K use significantly less memory than Q8_0 or Q6_K
2. **Reduce context size:** Lower `context_size` in your model YAML
3. **Enable low VRAM mode:** Add `low_vram: true` to your model config
4. **Limit active models:** Only keep one model loaded at a time:
   ```bash
   local-ai run --max-active-backends=1
   ```
5. **Enable idle watchdog:** Automatically unload unused models:
   ```bash
   local-ai run --enable-watchdog-idle --watchdog-idle-timeout=10m
   ```
6. **Manually unload a model:**
   ```bash
   curl -X POST http://localhost:8080/backend/shutdown \
     -H "Content-Type: application/json" \
     -d '{"model": "model-name"}'
   ```

### Models Stay Loaded and Consume Memory

By default, models remain loaded in memory after first use. This can exhaust VRAM when switching between models.

**Configure LRU eviction:**

```bash
# Keep at most 2 models loaded; evict least recently used
local-ai run --max-active-backends=2
```

**Configure watchdog auto-unload:**

```bash
local-ai run \
  --enable-watchdog-idle --watchdog-idle-timeout=15m \
  --enable-watchdog-busy --watchdog-busy-timeout=5m
```

These can also be set via environment variables (`LOCALAI_WATCHDOG_IDLE=true`, `LOCALAI_WATCHDOG_IDLE_TIMEOUT=15m`) or in the Web UI under Settings → Watchdog Settings.

See the [VRAM Management guide]({{% relref "/models/vram-management" %}}) for more details.

## API Connection Problems

### Connection Refused

**Symptoms:** `curl: (7) Failed to connect to localhost port 8080: Connection refused`

**Diagnostic steps:**

1. Verify LocalAI is running:
   ```bash
   # Direct install
   ps aux | grep local-ai

   # Docker
   docker ps | grep local-ai
   ```

2. Check the bind address and port:
   ```bash
   # Default is :8080. Override with:
   local-ai run --address=0.0.0.0:8080
   # or
   LOCALAI_ADDRESS=":8080" local-ai run
   ```

3. Check for port conflicts:
   ```bash
   ss -tlnp | grep 8080
   ```

### Authentication Errors (401)

**Symptoms:** `401 Unauthorized` response.

If API key authentication is enabled (`LOCALAI_API_KEY` or `--api-keys`), include the key in your requests:

```bash
curl http://localhost:8080/v1/models \
  -H "Authorization: Bearer YOUR_API_KEY"
```

Keys can also be passed via `x-api-key` or `xi-api-key` headers.

### Request Errors (400/422)

**Symptoms:** `400 Bad Request` or `422 Unprocessable Entity`.

Common causes:
- Malformed JSON in request body
- Missing required fields (e.g., `model` or `messages`)
- Invalid parameter values (e.g., negative `top_n` for reranking)

Enable debug logging to see the full request/response:

```bash
DEBUG=true local-ai run
```

See the [API Errors reference]({{% relref "/api/api-errors" %}}) for a complete list of error codes and their meanings.

## Performance Issues

### Slow Inference

**Diagnostic steps:**

1. Enable debug mode to see inference timing:
   ```bash
   DEBUG=true local-ai run
   ```

2. Use streaming to measure time-to-first-token:
   ```bash
   curl http://localhost:8080/v1/chat/completions \
     -H "Content-Type: application/json" \
     -d '{"model": "my-model", "messages": [{"role": "user", "content": "Hello"}], "stream": true}'
   ```

**Common causes and fixes:**

- **Model on HDD:** Move models to an SSD. If stuck with HDD, disable memory mapping (`mmap: false`) to load the model entirely into RAM.
- **Thread overbooking:** Set `--threads` to match your physical CPU core count (not logical/hyperthreaded count).
- **Default sampling:** LocalAI uses mirostat sampling by default, which produces better quality output but is slower. Disable it for benchmarking:
  ```yaml
  # In model config
  mirostat: 0
  ```
- **No GPU offloading:** Ensure `gpu_layers` is set in your model config to offload layers to GPU:
  ```yaml
  gpu_layers: 99  # Offload all layers
  ```
- **Context size too large:** Larger context sizes require more memory and slow down inference. Use the smallest context size that meets your needs.

### High Memory Usage

- Use quantized models (Q4_K_M is a good balance of quality and size)
- Reduce `context_size`
- Enable `low_vram: true` in model config
- Disable `mmlock` (memory locking) if it's enabled
- Set `--max-active-backends=1` to keep only one model in memory

## Docker-Specific Problems

### Container Fails to Start

**Diagnostic steps:**

```bash
# Check container logs
docker logs local-ai

# Check if port is already in use
ss -tlnp | grep 8080

# Verify the image exists
docker images | grep localai
```

### GPU Not Available Inside Container

**NVIDIA:**

```bash
# Ensure nvidia-container-toolkit is installed, then:
docker run --gpus all ...
```

**AMD:**

```bash
docker run --device=/dev/kfd --device=/dev/dri --group-add=video ...
```

**Intel:**

```bash
docker run --device /dev/dri ...
```

### Health Checks Failing

Add a health check to your Docker Compose configuration:

```yaml
services:
  local-ai:
    image: localai/localai:latest
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/readyz"]
      interval: 30s
      timeout: 10s
      retries: 3
```

### Models or Settings Not Persisted Between Upgrades

Container-local files are discarded when an upgrade recreates the container.
Mount all of LocalAI's stateful paths:

```yaml
services:
  local-ai:
    volumes:
      - ./models:/models
      - ./backends:/backends
      - ./configuration:/configuration
      - ./data:/data
```

The paths on the left can be any persistent host directories or named volumes.
The container paths on the right must match exactly. See
[Persistent Storage]({{% relref "/start/install/containers#persistent-storage" %}})
for Docker, Podman, and UnRAID guidance.

## Network and P2P Issues

### P2P machines do not connect

**Symptoms:** a device, remote or worker that you paired with an invite does not connect, or the invite fails.

- Check that the server runs in the right P2P mode: `share` to accept paired machines, `connect` to only use other servers.
- Open **Cluster**, **Sharing** on the server and check the peer ID, the reachability and the path of each device.
- Behind strict NAT on both sides, add a relay that you run. See [Run a relay]({{% relref "/administration/p2p-relay" %}}).

The [P2P troubleshooting section]({{% relref "/administration/p2p" %}}#troubleshooting) has the full list. A setup that still uses a P2P token, `--p2p` or `--federated` does not start: see [Moving from the old P2P network]({{% relref "/administration/p2p-migration" %}}).

## Still Having Issues?

If your issue isn't covered here:

1. **Search existing issues:** Check the [GitHub Issues](https://github.com/mudler/LocalAI/issues) for similar problems
2. **Enable debug logging:** Run with `DEBUG=true` or `--log-level=debug` and include the logs when reporting
3. **Open a new issue:** Include your OS, hardware (CPU/GPU), LocalAI version, model being used, full error logs, and steps to reproduce
4. **Community help:** Join the [LocalAI Discord](https://discord.gg/uJAeKSAGDy) for community support
