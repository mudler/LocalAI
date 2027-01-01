+++
disableToc = false
title = "VRAM and Memory Management"
weight = 100
aliases = ["/advanced/vram-management/"]
+++

{{< diagram "vram-eviction" "VRAM management: least-recently-used eviction and concurrency-group anti-affinity keep hot models warm" >}}

When running multiple models in LocalAI, especially on systems with limited GPU memory (VRAM), you may encounter situations where loading a new model fails because there isn't enough available VRAM. LocalAI provides several mechanisms to automatically manage model memory allocation and prevent VRAM exhaustion:

1. **Max Active Backends (LRU Eviction)**: Limit the number of loaded models, evicting the least recently used when the limit is reached
2. **Concurrency Groups**: Per-model anti-affinity rules that prevent specific models from coexisting on the same node
3. **Watchdog Mechanisms**: Automatically unload idle or stuck models based on configurable timeouts

## The Problem

By default, LocalAI keeps models loaded in memory once they're first used. This means:
- If you load a large model that uses most of your VRAM, subsequent requests for other models may fail
- Models remain in memory even when not actively being used
- There's no automatic mechanism to unload models to make room for new ones, unless done manually via the web interface

This is a common issue when working with GPU-accelerated models, as VRAM is typically more limited than system RAM. For more context, see issues [#6068](https://github.com/mudler/LocalAI/issues/6068), [#7269](https://github.com/mudler/LocalAI/issues/7269), and [#5352](https://github.com/mudler/LocalAI/issues/5352).

## Solution 1: Max Active Backends (LRU Eviction)

LocalAI supports limiting the maximum number of active backends (loaded models) using LRU (Least Recently Used) eviction. When the limit is reached and a new model needs to be loaded, the least recently used model is automatically unloaded to make room.

### Configuration

Set the maximum number of active backends using CLI flags or environment variables:

```bash
# Allow up to 3 models loaded simultaneously
./local-ai --max-active-backends=3

# Using environment variables
LOCALAI_MAX_ACTIVE_BACKENDS=3 ./local-ai
MAX_ACTIVE_BACKENDS=3 ./local-ai
```

Setting the limit to `1` is equivalent to single active backend mode (see below). Setting to `0` disables the limit (unlimited backends).

### Use cases

- Systems with limited VRAM that can handle a few models simultaneously
- Multi-model deployments where you want to keep frequently-used models loaded
- Balancing between memory usage and model reload times
- Production environments requiring predictable memory consumption

### How it works

1. When a model is requested, its "last used" timestamp is updated
2. When a new model needs to be loaded and the limit is reached, LocalAI identifies the least recently used model(s)
3. The LRU model(s) are automatically unloaded to make room for the new model
4. Concurrent requests for loading different models are handled safely - the system accounts for models currently being loaded when calculating evictions

### Eviction Behavior with Active Requests

By default, LocalAI will **skip evicting models that have active API calls** to prevent interrupting ongoing requests. This means:

- If all models are busy (have active requests), eviction will be skipped and the system will wait for models to become idle
- The loading request will retry eviction with configurable retry settings
- This ensures data integrity and prevents request failures

You can configure this behavior via WebUI or using the following settings:

#### Force Eviction When Busy

To allow evicting models even when they have active API calls (not recommended for production):

```bash
# Via CLI
./local-ai --force-eviction-when-busy

# Via environment variable
LOCALAI_FORCE_EVICTION_WHEN_BUSY=true ./local-ai
```

> **Warning:** Enabling force eviction can interrupt active requests and cause errors. Only use this if you understand the implications.

#### LRU Eviction Retry Settings

When models are busy and cannot be evicted, LocalAI will retry eviction with configurable settings:

```bash
# Configure maximum retries (default: 30)
./local-ai --lru-eviction-max-retries=50

# Configure retry interval (default: 1s)
./local-ai --lru-eviction-retry-interval=2s

# Using environment variables
LOCALAI_LRU_EVICTION_MAX_RETRIES=50 \
LOCALAI_LRU_EVICTION_RETRY_INTERVAL=2s \
./local-ai
```

These settings control how long the system will wait for busy models to become idle before giving up. The retry mechanism allows busy models to complete their requests before being evicted, preventing request failures.

### Example

```bash
# Allow 2 active backends
LOCALAI_MAX_ACTIVE_BACKENDS=2 ./local-ai

# First request - model-a is loaded (1 active)
curl http://localhost:8080/v1/chat/completions -d '{"model": "model-a", ...}'

# Second request - model-b is loaded (2 active, at limit)
curl http://localhost:8080/v1/chat/completions -d '{"model": "model-b", ...}'

# Third request - model-a is evicted (LRU), model-c is loaded
curl http://localhost:8080/v1/chat/completions -d '{"model": "model-c", ...}'

# Request for model-b updates its "last used" time
curl http://localhost:8080/v1/chat/completions -d '{"model": "model-b", ...}'
```

### Single Active Backend Mode

The simplest approach is to ensure only one model is loaded at a time. This is now implemented as `--max-active-backends=1`. When a new model is requested, LocalAI will automatically unload the currently active model before loading the new one.

```bash
# These are equivalent:
./local-ai --max-active-backends=1
./local-ai --single-active-backend

# Using environment variables
LOCALAI_MAX_ACTIVE_BACKENDS=1 ./local-ai
LOCALAI_SINGLE_ACTIVE_BACKEND=true ./local-ai
```

> **Note:** The `--single-active-backend` flag is deprecated but still supported for backward compatibility. It is recommended to use `--max-active-backends=1` instead.

#### Single backend use cases

- Single GPU systems with very limited VRAM
- When you only need one model active at a time
- Simple deployments where model switching is acceptable

## Solution 1b: Concurrency Groups (per-model anti-affinity)

`--max-active-backends` is a global count - three loaded models is fine, but it
doesn't know that two of them are 120B and shouldn't share a GPU.
**Concurrency groups** give per-model rules: any two models that share a group
name are mutually exclusive on the same node. Loading one evicts the others.
Models with no groups behave exactly as before.

This addresses [issue #9659](https://github.com/mudler/LocalAI/issues/9659):

> allow my zed prediction model to run alongside anything but don't allow my
> two 120b models to run alongside each other

### Configuration

Declare groups per model in the YAML config - no CLI flag, no env var:

```yaml
# llama-120b-a.yaml
name: llama-120b-a
backend: llama-cpp
parameters:
  model: llama-120b-a.gguf
concurrency_groups: ["vram-heavy"]
```

```yaml
# llama-120b-b.yaml
name: llama-120b-b
backend: llama-cpp
parameters:
  model: llama-120b-b.gguf
concurrency_groups: ["vram-heavy"]
```

```yaml
# zed-predict.yaml - no groups, runs alongside anything
name: zed-predict
backend: llama-cpp
parameters:
  model: zed-predict.gguf
```

With this configuration:

1. Request `zed-predict` → loads.
2. Request `llama-120b-a` → loads alongside `zed-predict`.
3. Request `llama-120b-b` → `llama-120b-a` is evicted (shared group
   `vram-heavy`); `zed-predict` stays loaded.

A model can declare multiple groups; two models conflict if they share **any**
group name. Group names are arbitrary strings - pick names that make sense for
your hardware (`vram-heavy`, `gpu-1`, `large-context`, ...).

### Interaction with other knobs

- **`--max-active-backends`**: groups are checked *before* the LRU cap. Group
  evictions may already make room; LRU then enforces the global count.
- **`pinned: true`**: a pinned model is never evicted, including by a group
  conflict. The new request is loaded with a warning logged - pinning two
  models in the same group is a configuration mismatch.
- **`--force-eviction-when-busy`**: same retry semantics as LRU. A busy
  conflict is skipped and retried (`--lru-eviction-max-retries`,
  `--lru-eviction-retry-interval`); after retries exhaust, the load proceeds
  with a warning.

### Distributed mode

`concurrency_groups` is enforced **per node**, not cluster-wide - VRAM is a
node-local resource, so two heavy models on different nodes is fine. The
distributed scheduler additionally uses the rule as a placement hint: when
choosing where to load a new model, it prefers nodes that don't already host a
same-group model, falling back to eviction only if every candidate has a
conflict.

`pinned: true` also holds cluster-wide: the distributed scheduler's LRU
eviction (used to free capacity for a new model) and the replica reconciler's
idle scale-down both exclude pinned models, matching what the per-node
watchdog already guarantees. Deliberate teardown - an admin unload, deleting
the model, draining a node - still applies to pinned models. Note that if
every idle model on the cluster is pinned, a new model's load waits for
capacity instead of evicting one.

In distributed mode the scheduler sizes a model before it places it. A size
read from the model's own weight file is only a guide, so with no node that
has the room the model loads beside the others by default. Turn on
[eviction for memory]({{%relref "/administration/distributed-mode#eviction-for-memory" %}})
(`--distributed-memory-eviction`, or `LOCALAI_DISTRIBUTED_MEMORY_EVICTION` per
worker) to unload idle models there first: a model of the same group first,
then the least recently used, as single-node mode does.

`concurrency_groups` composes with `NodeSelector` (which decides *which
nodes* a model is eligible for) - the two filters apply in sequence. Use
`NodeSelector` to target hardware classes; use `concurrency_groups` to keep
specific models from co-residing on whichever node hosts them.

## Solution 1c: Model-declared VRAM requirements (opt-in)

Some backends can estimate how much GPU memory a model needs, but LocalAI
cannot derive that number reliably for every backend. A model can therefore
declare its own requirement as a structured `vram_requirement` map:

- `per_gpu`: minimum free memory each required GPU must have (for example `11GiB` or `12GB`).
- `total`: minimum combined free memory across the top-`k` eligible GPUs (for example `24GiB`).
- `gpus`: number of eligible GPUs required (`0` or omitted uses the defaults below).

String shorthand (such as `vram_requirement: 11GiB`) is not supported. Size
values must be greater than zero and include an explicit unit (`B`, `KB`, `MB`,
`GB`, `TB`, `KiB`, `MiB`, `GiB`, or `TiB`); bare numbers like `"11"`,
percentages, and fractions are rejected during config validation.

### Examples

Single GPU:

```yaml
name: qwen3-asr
backend: vllm
vram_requirement:
  per_gpu: 11GiB
```

vLLM tensor parallelism (2 GPUs; omitting `gpus` would also default to `2` from `tensor_parallel_size`):

```yaml
name: llama-70b-tp2
backend: vllm
tensor_parallel_size: 2
vram_requirement:
  per_gpu: 20GiB
  total: 40GiB
  gpus: 2
```

llama.cpp multi-GPU split (aggregate free VRAM across all eligible GPUs, or set `gpus` / `per_gpu` to tighten the requirement):

```yaml
name: mistral-large-gguf
backend: llama-cpp
vram_requirement:
  total: 24GiB
```

### Validation and default GPU count

Config validation rejects invalid declarations:

- `gpus` cannot be negative.
- Setting `gpus > 0` requires at least one of `per_gpu` or `total`.
- When both `per_gpu` and `total` are set:
  - if effective `gpus == 1`, `total` must equal `per_gpu`;
  - if effective `gpus > 1`, `total` must be at least `gpus * per_gpu`.

When `gpus` is omitted or `0`:

- If only `per_gpu` is set: uses `tensor_parallel_size` when `> 1`, otherwise `1`.
- If `total` is set: uses `tensor_parallel_size` when `> 1`, otherwise `0` (meaning all eligible GPUs, resolved at load time).
- If `gpus > 0` is set explicitly, it always wins.

### Enabling the policy

The behavior is gated by an explicit opt-in switch, which is **off by default**
so existing deployments are unchanged:

```bash
LOCALAI_VRAM_REQUIREMENT_EVICTION=true ./local-ai
# or
./local-ai --vram-requirement-eviction
```

It can also be toggled at runtime as `vram_requirement_eviction` under
**Settings → Models in memory** and is part of the memory settings.

### Scheduling semantics

When the switch is on and the requested model declares `vram_requirement`:

1. Before a cold load, LocalAI reads per-GPU memory usage and selects eligible
   GPUs. Devices with `UsageUnknown` are ignored. If the model sets
   `CUDA_VISIBLE_DEVICES` or `HIP_VISIBLE_DEVICES` to numeric indices, only
   those indices are eligible (non-index selectors such as GPU UUIDs fall back
   to all detected GPUs). If no trustworthy eligible GPUs remain, the check is
   a no-op.
2. Let `k` be the resolved GPU count (or all eligible GPUs when `gpus` is `0`
   and `total > 0`).
3. **Static check:** at least `k` eligible GPUs must have `TotalVRAM >= per_gpu`
   and the sum of the `k` largest `TotalVRAM` values among those GPUs must be
   at least `total`. Otherwise LocalAI logs a warning and skips eviction.
4. **Fit check (top-`k`):** let `G` be the eligible GPUs with
   `FreeVRAM >= per_gpu` (when `per_gpu` is unset, all eligible GPUs qualify).
   The requirement is satisfied when `len(G) >= k` and the sum of the `k`
   largest `FreeVRAM` values in `G` is at least `total`.
5. Otherwise LocalAI evicts one oldest idle, non-pinned LocalAI model at a time
   using the `memory` stop reason (so it is not classified as a crash). Models
   that are busy, currently loading, or have a zero `lastUsed` timestamp are
   skipped.
6. After each stop, LocalAI polls GPU free memory for a short bounded window
   (up to ~1.5s) so asynchronous driver release can finish before deciding to
   evict another model.
7. If only busy candidates remain, LocalAI waits and retries using the existing
   LRU retry window (`lru_eviction_max_retries` / `lru_eviction_retry_interval`).

### Scope and interactions

- **Single-node scope:** the check runs in the local model loader only.
  Distributed placement does not yet use `vram_requirement`.
- **No GPU placement guarantee:** `vram_requirement` is a pre-load scheduling
  and eviction hint only. It does not pin or assign the backend process to
  specific GPUs, and it does not alter backend memory options such as vLLM's
  `gpu_memory_utilization`.
- **External processes:** processes outside LocalAI (including models served by
  other containers) are not tracked and are never evicted.
- **Models without `vram_requirement`:** unaffected.
- **`model_swap: false`:** LocalAI never evicts another model. If a statically
  feasible `vram_requirement` is not met, the load waits for the LRU retry
  window and then fails with `503` and `Retry-After`.
- **`force_eviction_when_busy`:** not used by this policy; busy models are
  always skipped and waited on via the retry window.
- **`size_aware_eviction`:** not used by this policy; candidates are always
  evicted oldest `lastUsed` first.
- **`--max-active-backends` and memory reclaimer:** this policy runs before the
  count-based LRU cap and complements the periodic memory reclaimer.

## Solution 2: Watchdog Mechanisms

For more flexible memory management, LocalAI provides watchdog mechanisms that automatically unload models based on their activity state. This allows multiple models to be loaded simultaneously, but automatically frees memory when models become inactive or stuck.

> **Note:** Watchdog settings can be configured via the [Runtime Settings]({{%relref "/administration/runtime-settings#watchdog-settings" %}}) web interface, which allows you to adjust settings without restarting the application.

### Idle Watchdog

The idle watchdog monitors models that haven't been used for a specified period and automatically unloads them to free VRAM.

#### Configuration

Via environment variables or CLI:
```bash
LOCALAI_WATCHDOG_IDLE=true ./local-ai

LOCALAI_WATCHDOG_IDLE=true LOCALAI_WATCHDOG_IDLE_TIMEOUT=10m ./local-ai

./local-ai --enable-watchdog-idle --watchdog-idle-timeout=10m
```

Via web UI: Navigate to Settings → Watchdog Settings and enable "Watchdog Idle Enabled" with your desired timeout.

### Busy Watchdog

The busy watchdog monitors models that have been processing requests for an unusually long time and terminates them if they exceed a threshold. This is useful for detecting and recovering from stuck or hung backends.

For parallel backends, the timeout is measured from the start of the oldest
request that is still in flight. Sustained overlapping traffic does not by
itself make a backend stale: when the oldest request completes, the watchdog
continues from the start time of the next-oldest request.

#### Configuration

Via environment variables or CLI:
```bash
LOCALAI_WATCHDOG_BUSY=true ./local-ai

LOCALAI_WATCHDOG_BUSY=true LOCALAI_WATCHDOG_BUSY_TIMEOUT=10m ./local-ai

./local-ai --enable-watchdog-busy --watchdog-busy-timeout=10m
```

Via web UI: Navigate to Settings → Watchdog Settings and enable "Watchdog Busy Enabled" with your desired timeout.

#### Backend shutdown behavior

Administrative and API-triggered model shutdown is graceful by default. It
waits up to 30 seconds for in-flight requests to finish and returns a
`model is still busy` error if the deadline expires. This bounded wait keeps a
busy backend from blocking lifecycle operations for other models.

Set `LOCALAI_FORCE_BACKEND_SHUTDOWN=true` when starting LocalAI to escalate a
timed-out graceful shutdown to forced process termination. Forced shutdown can
interrupt active requests and skips the backend `Free()` RPC; terminating the
process releases its resources instead.

### Combined Configuration

You can enable both watchdogs simultaneously for comprehensive memory management:

```bash
LOCALAI_WATCHDOG_IDLE=true \
LOCALAI_WATCHDOG_IDLE_TIMEOUT=15m \
LOCALAI_WATCHDOG_BUSY=true \
LOCALAI_WATCHDOG_BUSY_TIMEOUT=5m \
./local-ai
```

Or using command line flags:

```bash
./local-ai \
  --enable-watchdog-idle --watchdog-idle-timeout=15m \
  --enable-watchdog-busy --watchdog-busy-timeout=5m
```

### Use cases

- Multi-model deployments where different models may be used intermittently
- Systems where you want to keep frequently-used models loaded but free memory from unused ones
- Recovery from stuck or hung backend processes
- Production environments requiring automatic resource management

### Example

```bash
LOCALAI_WATCHDOG_IDLE=true \
LOCALAI_WATCHDOG_IDLE_TIMEOUT=10m \
LOCALAI_WATCHDOG_BUSY=true \
LOCALAI_WATCHDOG_BUSY_TIMEOUT=5m \
./local-ai

curl http://localhost:8080/v1/chat/completions -d '{"model": "model-a", ...}'
curl http://localhost:8080/v1/chat/completions -d '{"model": "model-b", ...}'

```

### Timeout Format

Timeouts can be specified using Go's duration format:
- `15m` - 15 minutes
- `1h` - 1 hour
- `30s` - 30 seconds
- `2h30m` - 2 hours and 30 minutes

## Combining LRU and Watchdog

You can combine Max Active Backends (LRU eviction) with the watchdog mechanisms for comprehensive memory management:

```bash
# Allow up to 3 active backends with idle watchdog
LOCALAI_MAX_ACTIVE_BACKENDS=3 \
LOCALAI_WATCHDOG_IDLE=true \
LOCALAI_WATCHDOG_IDLE_TIMEOUT=15m \
./local-ai
```

Or using command line flags:

```bash
./local-ai \
  --max-active-backends=3 \
  --enable-watchdog-idle --watchdog-idle-timeout=15m
```

This configuration:
- Ensures no more than 3 models are loaded at once (LRU eviction kicks in when exceeded)
- Automatically unloads any model that hasn't been used for 15 minutes
- Provides both hard limits and time-based cleanup

### Example with Retry Settings

You can also configure retry behavior when models are busy:

```bash
# Allow up to 2 active backends with custom retry settings
LOCALAI_MAX_ACTIVE_BACKENDS=2 \
LOCALAI_LRU_EVICTION_MAX_RETRIES=50 \
LOCALAI_LRU_EVICTION_RETRY_INTERVAL=2s \
./local-ai
```

Or using command line flags:

```bash
./local-ai \
  --max-active-backends=2 \
  --lru-eviction-max-retries=50 \
  --lru-eviction-retry-interval=2s
```

This configuration:
- Limits to 2 active backends
- Will retry eviction up to 50 times if models are busy
- Waits 2 seconds between retry attempts
- Ensures busy models have time to complete their requests before eviction

## Choosing GPUs on hybrid hosts

On a machine with both discrete GPUs and integrated GPUs that share system RAM, LocalAI normally uses the discrete cards. It chooses the integrated GPUs when the best integrated GPU has at least twice as much usable free memory as the best discrete GPU. For example, 16 GiB free on an integrated GPU qualifies against 8 GiB free on a discrete card. LocalAI compares individual GPUs after accounting for the VRAM budget and caches the choice so loading a model does not switch the next load to another GPU class.

Set `LOCALAI_GPU_PREFERENCE` on the machine running the model to override automatic selection.

| Value | GPUs counted for placement |
| --- | --- |
| `discrete` | Only cards with dedicated VRAM |
| `integrated` | Only GPUs that share system RAM |
| `all` | Both classes together |

Leave the variable unset for automatic selection. Hosts with only one GPU class keep using that class. LocalAI applies the budget once to the selected total. If you set `LOCALAI_VRAM_TOTAL`, it replaces that total before the budget applies.

When a LocalAI-managed llama.cpp backend sees both classes, LocalAI passes the selected devices to it if its default would differ. A model's explicit `device` or `devices` option takes precedence. A backend build that sees only one class keeps its own default. The preference cannot make a device available to a build that lacks support for it.

## VRAM Budget (Allocation Ceiling)

By default LocalAI treats all memory on the selected GPUs as available for model allocation. On a shared machine (a desktop you also game on, a box that runs other GPU workloads, or a multi-tenant server) you often want to reserve some headroom and let LocalAI use only part of the card. The **VRAM budget** sets a hard ceiling on how much VRAM LocalAI will consider allocatable.

### Configuration

Set the budget with a CLI flag or environment variable:

```bash
# Percentage of detected VRAM
./local-ai --vram-budget=80%

# Absolute amount (GB, GiB, MB, or raw bytes)
./local-ai --vram-budget=12GB

# Using environment variables
LOCALAI_VRAM_BUDGET=80% ./local-ai
LOCALAI_VRAM_BUDGET=12GB ./local-ai
```

Accepted formats:

- A **percentage** such as `80%` (or the decimal `0.8`).
- An **absolute amount** such as `12GB`, `12GiB`, `12000MB`, or a raw byte count.

Leaving it empty or unset (the default) uses all detected VRAM, which is the historical behavior.

### Semantics

The budget is a **hard ceiling**, never a floor:

- Everywhere LocalAI reads VRAM to decide model allocation (hardware defaults for batch size and parallelism, context auto-fit, GGUF fit warnings, and the watchdog), it uses `min(detected VRAM, budget)`.
- The budget can only **lower** usable VRAM, never raise it above what the hardware physically has. An absolute value larger than physical VRAM is clamped to physical.
- A percentage above `100%` is rejected as invalid.

### Overriding the detected total

The budget is a share of the VRAM LocalAI detects. When detection itself is wrong, set the total with `LOCALAI_VRAM_TOTAL` / `--vram-total` instead:

```bash
# Two 20 GB cards
LOCALAI_VRAM_TOTAL=40GB ./local-ai
```

It takes an absolute amount only (`40GB`, `48GiB`, `40000MB`, or raw bytes), replaces the detected total everywhere LocalAI reads VRAM, and works the same for `local-ai run` and `local-ai worker`. A budget then applies to this total. Per-GPU decisions (batch size, parallel slots) split the total evenly over the selected GPUs. A value that does not parse is logged and ignored.

### Apple Silicon

On a Mac, the CPU and the GPU share one memory, but macOS does not let the GPU use all of it. LocalAI reports the Metal limit (`recommendedMaxWorkingSetSize`) as the total VRAM. A Mac with 16 GiB of RAM reports about 11.8 GiB. Model selection, context size, parallel slots and the memory reclaimer use this figure. The free figure is the memory that the host has available, up to that limit.

To raise the limit, set the macOS sysctl. It needs administrator rights and does not persist after a restart:

```bash
# Let the GPU use 14 GiB
sudo sysctl iogpu.wired_limit_mb=14336
```

LocalAI reads the new value without a restart. Settings that LocalAI already chose for a loaded model stay until you load it again. `LOCALAI_VRAM_TOTAL` replaces the reported total, but it does not change what macOS lets the GPU use.

### Editing from the UI

The budget is exposed in the **Settings** page under the **Performance** section as **VRAM Budget**, so you can change it without editing flags or restarting from scratch. It is live-editable and persists to the runtime settings.

### Distributed mode

The settings on this page apply to each worker node in distributed mode (see
[Memory settings in distributed mode]({{%relref "/administration/runtime-settings#memory-settings-in-distributed-mode" %}})).
One thing differs: when the size of a model comes from its weight file and no
node has that much free memory, the scheduler does not unload models to make
room unless you allow it. Three layers decide:

1. the cluster switch `distributed_memory_eviction` (`--distributed-memory-eviction`, default off);
2. the node's own value, `allow`, `never` or `inherit`, from the worker's
   `LOCALAI_DISTRIBUTED_MEMORY_EVICTION` or an admin override, which wins over
   the cluster switch in both directions;
3. the eviction settings above (group peers first, then least recently used,
   `size_aware_eviction`, pinned models, the memory threshold), which decide
   what goes.

A model that serves a request is never unloaded for this, and the load is
never refused. For example, with the switch on and two idle 20 GB models on a
48 GB node, a 25 GB model pinned to that node unloads the older one and loads
there. See [Eviction for memory]({{%relref "/administration/distributed-mode#eviction-for-memory" %}}).

The same `LOCALAI_VRAM_BUDGET` / `--vram-budget` applies to distributed worker nodes (`local-ai worker ...`), where it caps the VRAM the scheduler will use for per-node placement. Admins can also set a per-node budget live from the node UI (or the admin API); see [Distributed Mode]({{%relref "/administration/distributed-mode#per-node-vram-budget" %}}).

## Limitations and Considerations

### VRAM Usage Estimation

LocalAI cannot reliably estimate VRAM usage of new models to load across different backends (llama.cpp, vLLM, diffusers, etc.) because:
- Different backends report memory usage differently
- VRAM requirements vary based on model architecture, quantization, and configuration
- Some backends may not expose memory usage information before loading the model

### Manual Management

If automatic management doesn't meet your needs, you can manually stop models using the LocalAI management API:

```bash
curl -X POST http://localhost:8080/backend/shutdown \
  -H "Content-Type: application/json" \
  -d '{"model": "model-name"}'
```

To stop all models, you'll need to call the endpoint for each loaded model individually, or use the web UI to stop all models at once.

Conversely, you can pre-load a model into memory ahead of its first request with `POST /backend/load` (the inverse of shutdown) - see [Backend Monitor]({{%relref "/administration/backend-monitor" %}}).

### Best Practices

1. **Monitor VRAM usage**: Use `nvidia-smi` (for NVIDIA GPUs) or similar tools to monitor actual VRAM usage
2. **Set an appropriate backend limit**: For single-GPU systems, `--max-active-backends=1` is often the simplest solution. For systems with more VRAM, you can increase the limit to keep more models loaded
3. **Combine LRU with watchdog**: Use `--max-active-backends` to limit the number of loaded models, and enable idle watchdog to unload models that haven't been used recently
4. **Tune watchdog timeouts**: Adjust timeouts based on your usage patterns - shorter timeouts free memory faster but may cause more frequent reloads
5. **Consider model size**: Ensure your VRAM can accommodate at least one of your largest models
6. **Use quantization**: Smaller quantized models use less VRAM and allow more flexibility

## VRAM estimates in the model gallery

The model gallery shows an estimated VRAM footprint per model, at several
context lengths, so you can see whether something will run before installing it.

Working that out means reading the metadata of a model's weight files, which for
a model you have not installed is a request to the host that serves them. It
takes a second or two the first time, and the gallery needs one per row. LocalAI
caches successful remote probes for 24 hours under the LocalAI data directory,
and warms that cache in the background at startup so the gallery reads instantly
rather than filling in its own numbers while you watch. The on-disk cache is
reused after a restart, so frequent restarts do not download the same metadata
again. Local model files are always inspected directly. The cache keeps at most
4,096 entries and removes the oldest entries when it reaches that limit.
Failed probes, including canceled or timed-out requests, are not cached in
memory or on disk, so a later estimate can retry the lookup.
Disable **Persist remote VRAM estimates** under **Settings > Galleries**, or set
`LOCALAI_VRAM_PERSISTENT_CACHE=false`, to keep estimates in memory only. Setting
`LOCALAI_AUTOLOAD_GALLERIES=false` also disables the startup warmer and the
persistent cache.

The same warm-up also describes each entry's **variants** - the alternative
builds of the same weights that the picker offers - because that costs the same
kind of probe and lands in the same cache. Without it, the first model you open
pays for it again.

The warm-up is bounded, and covers the entries at the top of the gallery: the
ones you see first. Anything past it is estimated on first view and cached from
then on.

| Variable | Default | Meaning |
|---|---|---|
| `LOCALAI_VRAM_WARM_LIMIT` | `300` | How many gallery entries to warm at startup, estimates and variants alike. Set to `0` to disable the warm-up entirely. |
| `LOCALAI_VRAM_WARM_CONCURRENCY` | `4` | How many estimates to run at once. |

The provided Docker Compose configurations set `LOCALAI_VRAM_WARM_LIMIT=0`
as a defensive default, so container startup does not probe remote GGUF files.
Remove that override or set it to a positive number to opt into background
warming.

```bash
# Air-gapped, or you would rather not make the requests at all
LOCALAI_VRAM_WARM_LIMIT=0 local-ai run

# A slow or metered link: warm the same entries, more gently
LOCALAI_VRAM_WARM_CONCURRENCY=1 local-ai run
```

The warm-up never blocks startup, and never fails it: an entry whose weight
files cannot be reached is left cold and estimated later, if anyone asks.

## Related Documentation

- See [Advanced Usage]({{%relref "/models/advanced-usage" %}}) for other configuration options
- See [GPU Acceleration]({{%relref "/models/gpu-acceleration" %}}) for GPU setup and configuration
- See [Backend flags]({{%relref "/models/advanced-usage#configuring-a-specific-backend-for-the-model" %}}) for all available backend configuration options
