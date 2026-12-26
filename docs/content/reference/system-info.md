+++
disableToc = false
title = "System and version endpoints"
weight = 40
+++

Two endpoints show what the server runs: `/system` for backends and loaded models, `/version` for the build. `/system` is an administrator route. When authentication is on, send your key or session, for example `-H "Authorization: Bearer <your-key>"` with curl.

## System Information

- **Method:** `GET`
- **Endpoint:** `/system`

Returns available backends and currently loaded models.

### Response

| Field           | Type     | Description                               |
|-----------------|----------|-------------------------------------------|
| `backends`      | `array`  | List of available backend names (strings) |
| `loaded_models` | `array`  | List of currently loaded models           |
| `loaded_models[].id` | `string` | Model identifier                    |
| `loaded_models[].backend` | `string` | Backend serving the model, from its config. Omitted when the model was loaded without one |
| `loaded_models[].process` | `object` | The backend process serving the model on this host. Omitted when there is no local process (a distributed worker holds the model) or it could not be read |
| `loaded_models[].process.pid` | `integer` | Process ID |
| `loaded_models[].process.rss_bytes` | `integer` | Resident host memory, in bytes. Weights offloaded to a GPU are not included |
| `loaded_models[].process.memory_percent` | `number` | `rss_bytes` as a percentage of host RAM |
| `loaded_models[].process.cpu_percent` | `number` | Share of the whole host's CPU used since the previous call, 0-100. Omitted on the first call that sees the process, because there is no earlier reading to compare against |
| `loaded_models[].process.started_at` | `string` | When the process started (RFC 3339) |
| `loaded_models[].live` | `object` | Optional [live output and stream counts]({{% relref "/administration/distributed-mode#throughput-latency-power-and-gpu-telemetry" %}}) for the model. |
| `loaded_models[].tokens_per_second` | `number` | Tokens per second while generating for completed requests in the last 10 seconds. Omitted when the model did not generate or its backend returned no timings. In distributed mode it is the sum over the replicas on workers |
| `loaded_models[].size_vram` | `integer` | Optional DRM-accounted resident device memory, in bytes |
| `loaded_models[].memory_fit` | `object` | What llama.cpp's memory fit decided when it loaded the model (`llama-cpp` backend only). Omitted when the backend sent none. See [Memory fit](#memory-fit) |
| `loaded_models[].engine_defaults` | `object` | The devices the model is on and what each switch of LocalAI's llama.cpp patches does there (`llama-cpp` backend only). Omitted when the backend sent none. See [Engine defaults](#engine-defaults) |

### Per-model VRAM

On Linux, `size_vram` reports resident device memory for the local backend
process and its child processes. LocalAI reads `drm-resident-local*` and
`drm-resident-vram*` from `/proc` and counts each DRM client once per GPU.
Host-memory regions are excluded. The reading includes buffers attributed
to the backend, without separating weights, KV cache, and other allocations.
See the [kernel DRM accounting specification](https://docs.kernel.org/gpu/drm-usage-stats.html)
for these counters.

The field is omitted when accounting is unavailable or incomplete. This
includes external and distributed backends, macOS, proprietary NVIDIA
drivers, primary DRM nodes (`/dev/dri/card*`), missing resident counters,
and unreadable process information.
A present value of `0` means the supported counters report zero bytes.
Treat an absent field as unknown.

This is a snapshot of driver accounting, not a memory reservation. Shared
buffers can appear in different clients' counters, and allocations can change
during collection. Do not treat the sum across models as exclusive physical
GPU usage. These readings do not replace capacity checks when scheduling work.

### Memory fit

The `llama-cpp` backend runs llama.cpp's memory fit at every load (see
[GPU auto-fit]({{%relref "/models/model-configuration#gpu-auto-fit-mode" %}}))
and returns what it decided. `memory_fit` has these fields:

| Field | Type | Description |
|---|---|---|
| `status` | `string` | `unchanged`: the model and its context fit as requested. `adjusted`: the fit moved layers or MoE experts to system memory, or reduced the context. `failed`: the fit gave up and the load used the values of the model config; `reason` says why. `error`: the fit could not measure the model. `off`: `fit_params` is off |
| `reason` | `string` | llama.cpp's message when the fit gave up, for example `n_gpu_layers already set by user to 999, abort` |
| `auto_layers` | `boolean` | `true` when `gpu_layers` was left unset, so the fit chose the placement |
| `gpu_layers` | `integer` | Layers on the GPUs |
| `total_layers` | `integer` | All layers of the model. As in llama.cpp's log, the output layer counts as one |
| `expert_host_layers` | `integer` | GPU layers whose FFN or MoE expert weights stay in system memory |
| `context_size` | `integer` | Context of the loaded model, in tokens |
| `context_requested` | `integer` | Context LocalAI asked for (`0`: the model's own) |
| `devices` | `array` | The GPUs in order: `name`, and `layers` and `expert_host_layers` per GPU when the split across GPUs is known |
| `fit_stream` | `string` | The disk streaming mode in force: `auto`, `on` or `off` (the model option, else `LOCALAI_FIT_STREAM`, else `auto`). `streaming` says whether it is active. The fields below are present when the backend has it |
| `moe_cache_mib` | `integer` | MoE expert cache on the GPUs, in MiB |
| `moe_cache_auto` | `boolean` | `true` when `fit_stream` sized the MoE cache |
| `load_mode` | `string` | How the weights were loaded: `auto`, `none`, `mmap`, `mlock`, `mmap+mlock` or `dio` |
| `repack` | `boolean` | Whether weights in system memory are repacked for the CPU |
| `no_host` | `boolean` | Whether weights in system memory skip the GPU backend's pinned buffer |
| `host_weights_mib` | `integer` | Weights, context and buffers in system memory (on an integrated GPU, everything), in MiB. `-1`: not measured |
| `ram_avail_mib` | `integer` | RAM available to the backend, in MiB. `-1`: unknown |
| `streaming` | `boolean` | `true` when the weights in system memory are read from the mapped model file as needed (disk streaming is active). With `fit_stream` `off` it is never `true`; a model that does not fit is not loaded, so it is not listed |
| `stream_reasons` | `array` | Why `fit_stream` changed what it changed |
| `moe_cache_host_mib` | `integer` | Host tier of the MoE cache, in MiB: the routed experts stay in the model file and are read into this much pinned RAM as needed. Absent or `0`: off. Set by `fit_stream` when it streams a MoE model with a GPU, or by the model option `moe_cache_host_mib` |
| `n_ubatch` | `integer` | Prompt ubatch that `fit_stream` set for streaming, in tokens. Absent or `0`: unchanged |

A short form for a UI is "Placement chosen by llama.cpp: `gpu_layers` of
`total_layers` layers on the GPU, experts of `expert_host_layers` layers in
system memory". The web UI shows it under the
**Auto** placement choice, only when `auto_layers` is `true`, and shows the
`reason` when `status` is `failed` or `error`. When `streaming` is `true` it
also says that the experts are read from the SSD, with `host_weights_mib`,
`ram_avail_mib` and `moe_cache_mib`.

The report belongs to the running backend process and is replaced at the next
load. In distributed mode the worker's replica row in the node registry keeps
it, so every frontend returns the same report; the same object is in the
`memory_fit` field of the replica in the node API.

### Engine defaults

LocalAI sets as little as it can: llama.cpp and LocalAI's llama.cpp patches
look at the GPU and choose their own defaults. `engine_defaults` says what they
detected and chose for this load. LocalAI keeps no table of GPUs for this: the
CUDA and HIP patches answer through their own code, and the other patches
follow the rule in the table of `localai_*` switches in
[Engine settings]({{%relref "/models/engine-settings" %}}).

| Field | Type | Description |
|---|---|---|
| `devices` | `array` | The GPUs the model is on, in order. Empty when it runs on the CPU only |
| `devices[].name` | `string` | The device's name, for example `NVIDIA GB10` |
| `devices[].backend` | `string` | ggml's backend of the device: `CUDA`, `ROCm`, `Metal`, `Vulkan`... |
| `devices[].memory` | `string` | `shared`: the GPU uses the system memory (GB10, Thor, Apple silicon, integrated GPUs). `separate`: the GPU has its own memory |
| `devices[].generation` | `string` | The GPU architecture when the backend knows it: `sm_121` (NVIDIA), `gfx1151` (AMD). Omitted otherwise |
| `switches` | `array` | One entry per patch switch the backend can answer for. A switch that is missing is unknown (an older backend, or a llama.cpp build without the patch report) |
| `switches[].option` | `string` | The model option of the switch, for example `localai_pdl_stage` |
| `switches[].state` | `string` | `on`: the patch runs on this hardware. `off`: it runs the upstream code here, because it is switched off or because its automatic choice is off for this GPU. `not_used`: this hardware has nothing the patch changes |
| `switches[].set_by` | `string` | `default`: nothing set, the patch decides. `model`: the model option. `maximum`: the Maximum level of its speed row (`localai_maximum_prompts` or `localai_maximum_replies`) turned it on for this device. `environment`: the `LLAMA_LOCALAI_*` variable was set when the backend started; it wins over the model option |
| `switches[].detail` | `string` | The weight types the patch is limited to on this GPU, comma separated, when it is. For example `q5_0,mxfp4` for `localai_moe_group_small` on a GB10 |
| `switches[]` with `option` `prefill_budget` | `object` | Not a patch switch: whether this load reads long prompts in small steps so the other chats keep generating (the prefill budget of paged serving). `state` is `on` or `off`, `set_by` is `default` or `model`, and `detail` is `auto` or the fixed number of tokens while it is on. Missing in builds without paged serving |
| `drafting` | `object` | The draft decision of this load. Present only when the model has a drafter |
| `drafting.mode` | `string` | `auto`: the backend compares drafting with plain decoding while it serves and keeps the faster one. `adaptive`: always draft, with an adaptive length. `fixed`: always draft `n_max` tokens. `off`: no drafting |
| `drafting.set_by` | `string` | `default`: nothing set (the mode is `auto`, or `fixed` for a draft model on NVIDIA Jetson Thor). `model`: the `spec_mode` or `spec_adaptive` option. `flag`: a flag passed to llama.cpp |
| `drafting.types` | `array` | The drafting types of the load, for example `["draft-mtp"]` |
| `drafting.n_max` | `integer` | The longest draft, in tokens |
| `drafting.n_max_set_by` | `string` | `auto`: Automatic picked `n_max`. `model`: the `spec_n_max` setting. `default`: llama.cpp's value |
| `drafting.p_min` | `float` | The acceptance threshold: the drafter stops a draft when it is less sure than this |
| `drafting.p_min_set_by` | `string` | `auto`: Automatic picked `p_min` for the drafter (0.75 for MTP). `model`: the `spec_p_min` setting. `default`: llama.cpp's value |
| `drafting.max_streams` | `int` | Drafting pauses while more requests than this generate. `0` never pauses. Absent in builds without paged serving |
| `drafting.max_streams_set_by` | `string` | `auto`: Automatic picked `max_streams` for the drafter (0 for every drafter). `model`: the `spec_max_streams` setting. `default`: LocalAI's value for the Adaptive and Fixed modes |
| `prompt_cache` | `object` | The RAM prompt cache of this load. Absent when the cache is off or the backend does not report it |
| `prompt_cache.ram_mib` | `integer` | The size limit of the RAM prompt cache, in MiB |
| `prompt_cache.queue_mib` | `integer` | The size limit of the queue of states that wait to be written to the disk tier, in MiB. `0` without the disk tier |
| `prompt_cache.set_by` | `string` | `auto`: the model file sets no `cache_ram`, and the backend sized the cache from the free memory after the load. `model`: the `cache_ram` option or the `--cache-ram` flag |

`drafting` is the decision at load time. In `auto` mode the choice between
drafting and plain decoding changes with the load, and only the backend log
shows it.

`on` means the patch is active for this hardware. Whether it changes a given
run also depends on the model: a MoE patch does nothing for a dense model. The
web UI shows it in the model editor as "Automatic: on for this GPU" next to
each switch. The report belongs to the running backend process, like
`memory_fit`, and in distributed mode the replica row keeps it.

### Usage

```bash
curl http://localhost:8080/system
```

### Example response

```json
{
  "backends": [
    "llama-cpp",
    "huggingface",
    "diffusers",
    "whisper"
  ],
  "loaded_models": [
    {
      "id": "my-llama-model",
      "backend": "llama-cpp",
      "size_vram": 5368709120,
      "memory_fit": {
        "status": "adjusted",
        "auto_layers": true,
        "gpu_layers": 41,
        "total_layers": 41,
        "expert_host_layers": 12,
        "context_size": 8192,
        "context_requested": 8192,
        "devices": [{"name": "CUDA0", "layers": 41, "expert_host_layers": 12}]
      },
      "engine_defaults": {
        "devices": [{"name": "NVIDIA GB10", "backend": "CUDA", "memory": "shared", "generation": "sm_121"}],
        "switches": [
          {"option": "localai_pdl_stage", "state": "on", "set_by": "default"},
          {"option": "localai_moe_group_small", "state": "on", "set_by": "default", "detail": "q5_0,mxfp4"},
          {"option": "localai_metal_fa_gqa", "state": "not_used", "set_by": "default"}
        ],
        "drafting": {"mode": "auto", "set_by": "default", "types": ["draft-mtp"], "n_max": 6, "n_max_set_by": "auto", "p_min": 0.75, "p_min_set_by": "auto", "max_streams": 1, "max_streams_set_by": "auto"}
      },
      "process": {
        "pid": 48213,
        "rss_bytes": 5368709120,
        "memory_percent": 7.8,
        "cpu_percent": 42.5,
        "started_at": "2026-09-21T09:12:44Z"
      }
    },
    {
      "id": "whisper-1",
      "backend": "whisper"
    }
  ]
}
```

`cpu_percent` covers the time since the previous call to this endpoint, so a
dashboard polling every few seconds gets a current reading. The web interface's
**This machine** page polls it every five seconds. Find it under **Administration** in the sidebar, in the **This machine** group. In distributed mode, the **Cluster** group replaces it.

---

## Version

- **Method:** `GET`
- **Endpoint:** `/version`

Returns the LocalAI version and build commit.

### Response

| Field     | Type     | Description                                     |
|-----------|----------|-------------------------------------------------|
| `version` | `string` | Version string in the format `version (commit)` |

### Usage

```bash
curl http://localhost:8080/version
```

### Example response

```json
{
  "version": "4.12.1 (a1b2c3d4)"
}
```

## Error responses

| Status Code | Description                                          |
|-------------|------------------------------------------------------|
| 500         | Internal server error                                |

When authentication is on, `/system` refuses a request that has no valid administrator credentials.
