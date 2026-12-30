+++
disableToc = false
title = "Disk Prompt Cache"
weight = 101
description = "Keep the prompt cache of long llama.cpp prompts on disk, per user, so a model reload does not compute them again."
keywords = ["prompt cache","kv cache","llama.cpp","disk","retention","privacy"]
+++

The `llama-cpp` backend keeps the KV state of earlier prompts in RAM (the [server-side prompt cache]({{%relref "/models/capabilities/text/text-generation#server-side-prompt-cache-repeated-system-prompts" %}})). That cache is lost when the model unloads. The disk prompt cache keeps the state of long prompts on disk too. After a reload, a swap or a restart, a request with the same start reads the state from disk and does not compute it again.

The disk prompt cache is on by default. It needs a directory on a local disk: `--prompt-cache-path` (`LOCALAI_PROMPT_CACHE_PATH`), or the data path (`--data-path`, `LOCALAI_DATA_PATH`). With `LOCALAI_DATA_PATH=-` and no `--prompt-cache-path`, it is off.

## What is stored

Each entry holds:

- the prompt tokens, in clear. They can be read back as text;
- the KV state of the model for those tokens;
- for a hybrid model (Qwen3.5, LFM2, Granite-H), up to 3 checkpoints of the recurrent state.

Treat these files like stored chats. They contain what the users wrote, and the system prompts and tool results of their chats.

## Where it is stored

| Mode | Root |
|---|---|
| Single mode | `--prompt-cache-path`, else `<data path>/prompt-cache` |
| Distributed worker | `--prompt-cache-path`, else `<data path>/prompt-cache`, else `<models path>/../data/prompt-cache` when it is on a local disk. See [Worker setup](#worker-setup). |

The root must be on a local disk that the node can write. At start, each node checks its root:

- On a network filesystem (NFS, SMB/CIFS, a remote FUSE filesystem such as sshfs, s3fs or rclone, Ceph, 9p, AFS and similar), the cache is off on that node. A FUSE mount of a local disk (virtiofs, fuseblk, the file sharing of Docker Desktop) counts as local.
- When the node cannot create the root or write a file in it, the cache is off on that node.

In both cases the node logs one warning with the path, and Settings shows the reason for that node, for example "Off: network disk". To fix it, set `--prompt-cache-path` or `LOCALAI_PROMPT_CACHE_PATH` to a directory on a local disk. On Windows and on platforms other than Linux and macOS, the type of the filesystem is not known, and only the write check applies.

Under the root, the backend writes one directory per model: `llama-cpp/<build>-<model>/`, mode `0700`. The `<build>` part changes with the llama.cpp build, so an update starts a new directory and the old one expires. The directory also holds a `manifest.json` that describes the model and the cache format, and two small files, `.lock` and `.speed`.

## Sizes

The KV state is large:

- A dense 8B model with an `f16` KV cache uses about 128 KiB per token. An entry of 8,000 tokens is about 1 GiB.
- A hybrid model adds about 63 MiB per recurrent checkpoint. An entry keeps at most 3 checkpoints.
- A quantized KV cache (`cache_type_k`, `cache_type_v`) makes the entries smaller.

## When an entry is written and read

The backend writes an entry only when all these are true:

- the prompt has at least 1,024 tokens (`prompt_cache_disk_min_tokens`). A shorter prompt is faster to compute again;
- the start of the prompt was seen in at least two requests: a conversation with several turns, or a system prompt or tool list that requests share. A one-shot prompt is never written;
- the request may keep content (see [Incognito](#incognito-and-zero-retention-requests));
- the disk has room (see [Low disk](#low-disk)).

The backend reads an entry only when reading it is faster than computing it again. At start, LocalAI measures how fast the cache disk delivers data that is not in memory (64 MiB, read once per root, in the background). The backend compares the time to transfer the entry with the time to compute its tokens. A backend that starts before the measurement ends gets no speed and decides without it.

## Isolation per user

Each user has a separate cache. LocalAI derives a namespace from the account that sends the request:

| Request | Namespace |
|---|---|
| Web session or user API key | the user |
| Key of a paired device (client key) | that device |
| Legacy API key from the environment | one namespace for all such keys |
| Authentication off | one local namespace |

LocalAI sends the backend a salt that it derives from the namespace. The salt is part of the key of every entry and of its file name. A request never reads an entry of another namespace. The namespace comes only from the authenticated account, never from request fields.

### Shared cache

With `prompt_cache_disk_shared` on (the server setting, or the model option), all users read and write one cache. A long system prompt is then computed once for everybody. Turn it on only when every user may see the prompts of the other users: an entry holds the prompt text.

## Incognito and zero-retention requests

A request of a zero-retention [incognito chat]({{%relref "/features/chats-and-agents/incognito" %}}) is never written to disk. The backend keeps its state in RAM only, under a private key, and drops it when the request ends.

## Turning it off

- For the whole server: set **Keep long prompts on disk** off in Settings > Models in memory, or start with `--prompt-cache-disk=false` (`LOCALAI_PROMPT_CACHE_DISK=false`). Backends get the change when they next start.
- For one model: add `prompt_cache_disk:false` to its `options:`.

```yaml
options:
  - prompt_cache_disk:false
```

- For one worker: start the worker with `LOCALAI_PROMPT_CACHE_DISK=false`. This only turns the tier off on that worker; the other settings of a worker come from the cluster (see [Distributed mode](#distributed-mode)).

## Settings

The server settings are in Settings > Models in memory > Disk prompt cache, and in `runtime_settings.json`. A model option of the same name wins for that model.

| Setting | Model option | Default | Meaning |
|---|---|---|---|
| `prompt_cache_disk` | `prompt_cache_disk` | `true` | Keep long prompts on disk. |
| `prompt_cache_disk_ttl` | `prompt_cache_disk_ttl_hours` | `168h` (7 days) | Time to keep an entry after its last use. |
| `prompt_cache_disk_max_size_mib` | `prompt_cache_disk_max_size_mib` | `0`: automatic | Size cap. The server cap is for the whole node; the model option is for one model. |
| `prompt_cache_disk_user_quota_mib` | `prompt_cache_disk_quota_mib` | `0`: automatic | Most disk one user may use. |
| `prompt_cache_disk_min_tokens` | `prompt_cache_disk_min_tokens` | `1024` | Shortest prompt that is written. |
| `prompt_cache_disk_shared` | `prompt_cache_disk_shared` | `false` | One cache for all users. |
| `prompt_cache_disk_low_free_mib` | `prompt_cache_disk_low_free_mib` | `0`: 15% of the disk, between 10 GiB and 50 GiB | Low free-space mark. |
| `prompt_cache_disk_critical_free_mib` | `prompt_cache_disk_critical_free_mib` | `0`: 5% of the disk, at most 10 GiB | Critical free-space mark. Never above the low mark. |
| `prompt_cache_disk_reclaim` | | `true` | Free space that LocalAI owns before the cache pauses. See [Space reclaim](#space-reclaim). |
| `prompt_cache_disk_reclaim_dry_run` | | `false` | The automatic reclaim only logs what it would delete. |

The automatic size cap is the smaller of 20 GiB and a tenth of the free disk, measured at start. The automatic quota is an equal share of the cap when authentication is on and has more than one user; otherwise there is no quota. Set the quota to `-1` for no quota.

The defaults need no tuning. Change the marks only for a small disk or a test machine.

## Low disk

The cache never fills the disk. Every few minutes, and before each write, the cache checks the free space of its disk:

| Free space | State | What happens |
|---|---|---|
| Above the low mark | On | The cache works. It may grow up to its cap, and never past the free space over the low mark. |
| Under the low mark: 15% of the disk, between 10 GiB and 50 GiB (so at most 50 GiB) | Paused, low disk | Nothing new is written. The oldest entries are deleted until the disk has the low mark free again, or the cache is empty. Not more is deleted than needed. |
| Under the critical mark: 5% of the disk, at most 10 GiB | Disabled, disk almost full | Nothing is written. The oldest entries are deleted as in the paused state. The server logs one warning. The cache comes back only when the free space is above the low mark again. |

The low mark is a share of the disk with an absolute floor and ceiling, so it does not grow with the disk. A disk of 1.9 TB has a low mark of 50 GiB, not 285 GiB: a node with 195 GiB free keeps the cache on. The marks by disk size:

| Disk | Low mark | Critical mark |
|---|---|---|
| 40 GiB or less | 10 GiB | 5% of the disk |
| 200 GiB | 30 GiB | 10 GiB |
| 335 GiB or more | 50 GiB | 10 GiB |

The cache also shrinks before it pauses. The cap in effect never exceeds the cache plus the free space over the low mark, so as the free space falls toward the mark, the room for new entries falls with it. The cache pauses only when there is no room left. Set `prompt_cache_disk_low_free_mib` and `prompt_cache_disk_critical_free_mib` to replace the marks with fixed values.

When the cache and the models are on the same disk, the cache uses the numbers of that disk. So the cache never takes the room that a model download needs.

Settings > Models in memory shows the size of the cache, the free disk, the cap in effect and the state, with a message when the cache is paused or disabled.

## Space reclaim

When the free space falls under the low mark, the node first frees space that LocalAI owns, and only then pauses the cache. The reclaim runs on the node itself, at each sweep (every 5 minutes), in tiers. It stops as soon as the free space is above the low mark plus a margin (a tenth of the low mark, at least 1 GiB):

| Tier | What it deletes | Never deletes |
|---|---|---|
| 1. Staging | Working directories of image downloads, partial artifact trees and `.partial` download files that nothing wrote to for an hour | A download that is still writing |
| 2. Prompt cache | Stale partial writes, then entries past their time to live, then the least recently used entries | A write in progress |
| 3. Backends | Previous builds that an upgrade left next to a live backend (`.backup`, `.install-backup`, `.failed`), untouched for 24 hours | The live backend, a backend a loaded model runs, a previous build with no live build next to it |
| 4. Staged models | **Distributed worker only.** The least recently used copies of models that the worker fetched from a frontend or a shared store, see below | A loaded, loading, pinned or busy model, a file the worker did not receive from a frontend, a file the frontend cannot send again, and anything in a directory that may be shared |

Nothing outside the directories that LocalAI owns is touched, and no link is followed out of them. Every deletion is logged with its size and the reason. **The models you installed are never deleted by the reclaim.** An installed model is the only copy: a model an administrator installed on the frontend, or on a single node. No tier lists it, no setting turns that on, and **Free space now** does not touch it.

| Setting | Environment variable | Default |
|---|---|---|
| `prompt_cache_disk_reclaim` | `LOCALAI_PROMPT_CACHE_DISK_RECLAIM` | `true`. `false` switches the whole reclaim off, also the manual run |
| `prompt_cache_disk_reclaim_dry_run` | `LOCALAI_PROMPT_CACHE_DISK_RECLAIM_DRY_RUN` | `false`. `true` makes the automatic run only log `would delete` lines |

### Staged copies of models on a worker

A distributed worker keeps a copy of each model a frontend sent to it. That copy can be fetched again, so tier 4 deletes it, automatically, least recently used first, when the free space is under the low mark. It stops when the free space is above the low mark plus the margin. It is the same low mark as the cache uses (15% of the disk, between 10 GiB and 50 GiB, or `prompt_cache_disk_low_free_mib`).

The tier is the [storage reclaim of staged models]({{%relref "/administration/storage-reclaim#staged-models-on-a-worker" %}}) seen from the disk reclaim. It keeps its settings (`--reclaim-models-enabled`, `--reclaim-models-max-size`, `--reclaim-models-min-free`, `--reclaim-models-ttl`). Only the default of `min-free` changed: it is now `auto`, the same low mark, and no longer 10% of the disk. `--reclaim-models-enabled=false` also switches tier 4 off.

Only a copy that is provably re-fetchable is deleted. A worker deletes a file only when all of these hold:

1. The worker received the bytes from a frontend over the file transfer, and recorded them. A file that was installed on the worker, prefetched, downloaded by a backend or already on the disk before the record are never listed.
2. The frontend answers now that it has the file and can send it again.
3. The models directory of the worker is not shared with a frontend or another worker. The worker writes a probe file in it and asks the frontend to look for it below its own models directory, through any mount or link. It also refuses when the cluster runs with `LOCALAI_DISTRIBUTED_SHARED_MODELS=true`, when another worker announced itself in the directory, when a backend node of an older version is registered, and when any of these could not be verified.
4. No loaded, loading, pinned or serving model uses it, and it is not a file that another staged model also uses.

If the models directory of a worker is the source of the models (a `hostPath` that is the frontend directory, a shared mount, or the same path on one machine), step 3 fails and the models there are treated as installed: nothing is deleted. Specs in `core/services/diskreclaim` cover a separate directory, the same directory, a shared mount through a link, shared-models mode, files the worker did not receive, and a file the frontend cannot send again.

## What to do when the cache is paused or off

A paused or disabled cache works again when the free space reaches the low mark. The check runs every 5 minutes. The alert and the banner say how much to free to get there, for example **Free 1.4 GiB on worker-1**, and why LocalAI did not free it:

| Cause | What it means |
|---|---|
| Automatic reclaim is off | `prompt_cache_disk_reclaim` is `false`. |
| Only logs (dry run) | `prompt_cache_disk_reclaim_dry_run` is `true`. |
| No reclaim run is reported yet | The node did not report a run. |
| Could not delete some of its files | See the log of the node. |
| Found nothing of its own that it may delete | No download leftovers, cached prompts, old backend builds or unused staged copies are left. |
| Freed some, which was not enough | The reclaim deleted what it may delete, and the disk is still under the low mark. |

Then do one of these:

- Delete files that you do not need on the disk that holds the models (or the cache, when it is on another disk). LocalAI never deletes an installed model, so remove the models that you do not use.
- Lower the low mark: `prompt_cache_disk_low_free_mib` for the whole server or cluster, or the low mark of one node (see [Low mark of one node](#low-mark-of-one-node)).

**Clear** does not help here. A paused cache has already deleted its own entries to make room.

## Free space now

Settings > Models in memory shows a banner while the cache is paused or off. It gives the action, the cause, the numbers, the state of the reclaim switches, and these buttons:

- **Free space now** runs the reclaimer once. It first runs a dry run and lists what it would delete, and deletes only after you confirm. It is for administrators. It is there only for the node of the server in single mode, and only while the reclaim is on.
- **Open the Storage tab** in a cluster. It opens the Storage tab of the node page. Each worker runs its own reclaimer, and a frontend cannot preview or start it.
- **Turn automatic reclaim on**, only while `prompt_cache_disk_reclaim` is off. The reclaim is on by default, so the button is otherwise not shown.
- **Edit reclaim settings** opens the section with the low mark and the reclaim switches.

The inbox item of an [alert](#alerts) has the same buttons.

## Alerts

When a node changes to paused or off, or comes back, the administrators get one inbox item. The change must last 10 minutes before it is told, so a disk that flips around the mark does not fill the inbox. The title of the item says how much to free and on which node. The text gives the free space, the mark and the cause (see [What to do](#what-to-do-when-the-cache-is-paused-or-off)). An item about a worker opens the Storage tab of that node. It carries the buttons of [Free space now](#free-space-now). In a cluster every frontend sees the same change and writes it once.

## Retention

What is kept: the entries described in [What is stored](#what-is-stored), on the disk of the node that ran the model.

How long:

- An entry is deleted 7 days after its last use (`prompt_cache_disk_ttl`, or `prompt_cache_disk_ttl_hours` of the model). A read counts as a use.
- The size cap, the quota of each user and the low-disk rules delete the least recently used entries first.
- A partial write older than 1 hour (after a crash) is deleted.

A cleaner on each node applies these rules at start and every 5 minutes. It deletes only the files of the cache layout.

How to clear it:

| Who | How | What goes |
|---|---|---|
| Administrator | Settings > Models in memory > **Clear**, or `POST /api/prompt-cache/clear` | All entries of all users and models |
| Administrator | `POST /api/prompt-cache/clear` with `{"model": "<name>"}` | All entries of one model |
| A user | Account > Cached prompts > **Clear my cached prompts**, or `DELETE /api/prompt-cache/mine` | The entries of the user and of the user's paired devices |
| Administrator | Delete a user | The entries of the user and of the user's paired devices |
| A user or an administrator | Revoke a paired device (client key) | The entries of that device |

**Clear my cached prompts** and the deletion of a user or a device do not delete the entries of the shared cache: they belong to no user. An administrator clear deletes them.

Deleting a chat does not delete its entries: the cache does not record which chat an entry came from. The entries expire with the time to live. To delete them at once, use **Clear my cached prompts**.

The administrator view (`GET /api/prompt-cache`) shows, for each node, the size, the number of entries and of namespaces, the state of the disk and the size of each model. It does not show prompt text or user names. The LocalAI Assistant has the same view and the clear as the `get_prompt_cache` and `clear_prompt_cache` tools.

## Distributed mode

In distributed mode each worker keeps its own disk prompt cache. The frontends keep the settings and the clears once, for the whole cluster, and bring every worker up to date over the node control channel (the control verbs `promptcache.sync` and `promptcache.usage`, on NATS or on the tunnel of the worker).

### Model files on different machines

An entry can be read only with the same backend build, settings, model files and kind of device. When a file named `<model file>.sha256` holds the SHA-256 of a model file and is not older than that file, the backend identifies the model by its file name, size and SHA-256. Copies of a model in different directories, or with different modification times, then match. Without such a file, the backend uses the path, size and modification time.

For a split GGUF model, the backend applies this rule to every shard.

The kind of device is that of the layers of the model. NVIDIA (CUDA) and AMD (ROCm) GPUs are one kind. CPU, Metal, Vulkan and SYCL are each a separate kind. A model with some layers on a GPU and some on the CPU is a kind of its own, so it does not read the entries of a model that is fully on the GPU. The `manifest.json` file next to the entries shows the kind as `device_class`.

A worker writes this file for each model file that it gets from a frontend over HTTP or from S3. A model file that was already on the worker can have no such file; you can add it.

### Worker setup

A worker chooses the root of its cache in this order:

1. `--prompt-cache-path` (`LOCALAI_PROMPT_CACHE_PATH`).
2. `<data path>/prompt-cache`, with `--data-path` (`LOCALAI_DATA_PATH`).
3. `<models path>/../data/prompt-cache`, but only when that directory is on a local disk.

Step 3 keeps older workers working. Do not rely on it in a container. The models often sit on a network share at `/models`. Then `/data` is on the ephemeral root filesystem of the container, and the cache is lost when the container is replaced. Give the worker a data path on a local volume instead.

A worker without a usable root runs without the disk cache, logs one warning, and Settings shows it as off with the reason.

With `docker run`, mount a local directory at the data path:

```bash
docker run -d --name localai-worker   -v /srv/localai/data:/data   -v /mnt/models:/models   -e LOCALAI_DATA_PATH=/data   -e LOCALAI_MODELS_PATH=/models   -e LOCALAI_REGISTER_TO=http://frontend:8080   -e LOCALAI_REGISTRATION_TOKEN=<token>   localai/localai:latest-gpu-nvidia-cuda-12 worker
```

With docker compose, do the same with a named volume:

```yaml
services:
  worker:
    image: localai/localai:latest-gpu-nvidia-cuda-12
    command: worker
    environment:
      LOCALAI_DATA_PATH: /data
      LOCALAI_MODELS_PATH: /models
      LOCALAI_REGISTER_TO: http://frontend:8080
      LOCALAI_REGISTRATION_TOKEN: <token>
    volumes:
      - worker-data:/data
      - /mnt/models:/models

volumes:
  worker-data:
```

On Kubernetes, mount an `emptyDir` with a `sizeLimit` at the data path. The cache then lives as long as the pod. For a cache that survives a new pod on the same node, use a PVC of a local-path storage class instead.

```yaml
spec:
  containers:
    - name: worker
      image: localai/localai:latest-gpu-nvidia-cuda-12
      args: ["worker"]
      env:
        - name: LOCALAI_DATA_PATH
          value: /data
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      emptyDir:
        sizeLimit: 50Gi
      # Or a local-path PVC:
      # persistentVolumeClaim:
      #   claimName: localai-worker-data
```

Keep the `sizeLimit` above the cache cap and the low free-space mark. The cache measures the free space of the volume, and the kubelet evicts a pod that goes over the limit.

### Who owns what

| What | Owner | Where |
|---|---|---|
| Files | The worker that runs the backend | The root of the worker (see [Worker setup](#worker-setup)), on the local disk of the worker. Its backends write the files and its own cleaner deletes them. A frontend never reads or writes them. No shared storage is needed or used for them; the optional [cluster copy](#cluster-copy) keeps a second copy in a central store. |
| Settings | The cluster | Stored once in the database with the other cluster settings (the memory settings of Settings > Models in memory). Every frontend applies the same values. The workers get them over the control channel, not from their own environment. |
| Clears and purges | The cluster | Stored in a purge log in the database. The frontend that is asked sends them to every worker at once. |
| Usage | Each worker | Each worker reports its own size, free disk, cap in effect and state. The frontend asks every worker and adds up the total. |

The model option `prompt_cache_disk:false` and the other model options travel with the model when it loads, as in single mode.

### Settings

A change of a setting reaches every worker within seconds: the frontends store it in the database, and one frontend sends it to each worker. A worker gets the settings again when it restarts (the frontends see its new process) and at least every 30 seconds while it is behind. A worker that is behind also gets them before it starts a backend for a model, because a backend keeps the settings it started with. If this takes longer than 5 seconds, the load goes on and the backend runs the settings that the worker has, or the defaults.

The automatic per-user quota is a share of the cap of each worker: the frontends send the number of users, and each worker computes its quota from its own cap.

`LOCALAI_PROMPT_CACHE_DISK=false` on a worker turns the tier off on that worker only. It can only turn the tier off: the cluster setting cannot turn it on against it.

### Low mark of one node

`prompt_cache_disk_low_free_mib` is one value for the whole cluster. A small machine and a large server can need different values. To set the low mark of one node, open the node page, then **Storage** > **Disk prompt cache**. The same tab shows the state of the cache, the free space, the mark in force and how much is missing.

The value is stored in the cluster with the other overrides of the node. It reaches the worker with the settings, without a restart. A worker of an older version applies it too. A model that is already loaded uses the new mark after it loads again, because its backend process gets the value when it starts.

The API is `PUT /api/nodes/{id}/reclaim/settings`:

```bash
curl -X PUT -H "Authorization: Bearer $API_KEY" \
  -d '{"prompt_cache": {"low_free_mib": 20480}}' http://localhost:8080/api/nodes/$NODE/reclaim/settings
```

`{"prompt_cache": {"low_free_mib": null}}`, or `DELETE .../reclaim/settings?category=prompt_cache`, returns the node to the cluster value. `GET /api/nodes/{id}/reclaim` returns the state in `prompt_cache`: `{reported, error, enabled, off_reason, bytes, files, status, low_free_override_mib, cluster_low_free_mib, reclaim_on, reclaim_dry_run}`. The LocalAI Assistant does the same with `node_storage_status` and `set_node_storage_limits`.

### Clears and offline workers

A clear (all, one model, **Clear my cached prompts**, the deletion of a user or a device) is written to the purge log first, then sent to every worker that is online. The clear succeeds once it is in the log. A worker that is offline, or that does not answer, applies the clears it missed when it is back: one frontend at a time checks every 30 seconds which workers are behind and sends them what they missed, oldest first.

- A clear of all entries or of one model deletes only the entries last used before the clear was asked for. A clear that arrives late, or twice (two frontends may send it at once), never deletes entries written after it.
- A clear of a user or a device deletes every entry of that namespace, whenever it arrives.
- The purge log keeps a clear for 30 days. A worker that was away longer than that, and missed a clear that the log dropped, deletes all entries last used before that clear when it is back. So a worker never keeps an entry that a clear should have deleted.
- The database records, for each worker, the last clear it applied and the settings it runs. The record of a worker that leaves the cluster is deleted.

Deleting a chat does not delete its entries, as in single mode.

### Several frontends

- Settings: one copy in the database, shared by every frontend (shared state, see the cluster settings).
- Purge log and the record of each worker: one copy in the database. Any frontend can record a clear and send it.
- The pass that brings workers up to date runs on one frontend at a time (an advisory lock). A worker skips a clear that it already applied, so a clear that two frontends send at once is applied once.
- Each frontend may also have a cache root under its own data path. It holds nothing in distributed mode: the backends run on the workers.

### Usage

`GET /api/prompt-cache` and Settings > Models in memory list every worker: its size, entries, free disk, cap in effect and state (on, paused, disabled, or off on that worker). A worker that is off says why in `off_reason`: `no_path` (no root), `switched_off` (the setting or the switch of the worker), `network_disk` or `not_writable`. A worker that is offline or does not answer is listed with the reason. The `total` adds up the workers that answered.

To let one worker restore what another one wrote, use the [cluster copy](#cluster-copy). Do not put the cache root on network storage. Routing a request to the worker that has its prompt on disk is planned, not available now.

## Cluster copy

In distributed mode, each worker reads only its own local disk. The cluster copy also keeps the entries in a central store, so that another worker can restore them for the same user and model, even after the first worker is gone. It is off by default, and it works only in distributed mode. llama.cpp still reads and writes local files: a program in each worker copies them to the store and fetches them from it.

### Turn it on

1. Keep the disk prompt cache on.
2. With more than one frontend, give all of them one store: the same S3 bucket ([`LOCALAI_STORAGE_URL`]({{%relref "/administration/distributed-mode#optional-s3-object-storage" %}}), or an [S3 bucket for the prompt cache](#s3-bucket-for-the-prompt-cache)), or one shared data path.
3. Set **Keep a copy for other nodes** on in Settings > Models in memory > Disk prompt cache, set `prompt_cache_cluster` in the runtime settings, or start the frontends with `--prompt-cache-cluster` (`LOCALAI_PROMPT_CACHE_CLUSTER=true`).

LocalAI refuses to turn the switch on, with HTTP status 409, and gives the reason: `disk_cache_off` (the disk prompt cache is off) or `no_common_store` (the frontends do not all use one store). To find out, it asks every live frontend which store it uses and waits up to 5 seconds for the answers, so all frontends must run a version with the cluster copy. If one of these conditions starts later, or was there when a frontend started with the flag, the copy does not run and the status shows the reason. The setting stays on, and the copy runs again when the condition ends.

A worker copies the entries of a user and model only after a frontend sent it a request of that user for that model, and for 24 hours after the last one. So an entry from before the switch was on is copied after the next request of its user on that worker (the worker asks again after 10 minutes, or when the entry is used). The switch applies fully to a model after its next load: a running backend keeps the rule of writing a prefix only on its second use, and takes the new rule, on the first use, when it starts again.

### Where the copies are

| Frontends | Store | Path of the bytes |
|---|---|---|
| With `LOCALAI_STORAGE_URL` or `LOCALAI_PROMPT_CACHE_STORAGE_BUCKET` | The S3 bucket of the prompt cache, else the bucket of the file staging | Workers upload and download with presigned URLs. Each URL is for one object and is valid for 15 minutes. **Every worker must reach the S3 endpoint**, at the same address that the frontends use. |
| Without S3 | `<data path>/objectstore/` of the frontends | The bytes go through a frontend, with the credential of the worker. |

In both stores, the objects are under `prompt-cache/`. The database holds the index. Each upload has an object of its own, and one frontend deletes the objects that the index does not name after an hour, so use a bucket for one cluster only.

With S3, one entry can be at most 5 GiB. A larger entry is not copied, and the status of the node counts it as `too_large`. An entry that is larger than half of the store cap or than the quota of its user is not copied either.

### S3 bucket for the prompt cache

By default the copies are in the bucket of `LOCALAI_STORAGE_BUCKET`, next to the staged files.

**With this shared bucket, or with any credentials that the workers also have, a compromised worker can access the copies directly.** It can read the cached prompts of every user, and delete or damage the copies. The checks of the frontends do not stop this, because the worker does not ask a frontend. To isolate the copies, use a separate bucket with credentials that the workers do not have.

Set these on **every frontend**:

| Flag | Environment variable | When it is empty |
|---|---|---|
| `--prompt-cache-storage-bucket` | `LOCALAI_PROMPT_CACHE_STORAGE_BUCKET` | The copies are in the bucket of the file staging |
| `--prompt-cache-storage-access-key` | `LOCALAI_PROMPT_CACHE_STORAGE_ACCESS_KEY` | `LOCALAI_STORAGE_ACCESS_KEY` |
| `--prompt-cache-storage-secret-key` | `LOCALAI_PROMPT_CACHE_STORAGE_SECRET_KEY` | `LOCALAI_STORAGE_SECRET_KEY` |
| `--prompt-cache-storage-url` | `LOCALAI_PROMPT_CACHE_STORAGE_URL` | `LOCALAI_STORAGE_URL` |
| `--prompt-cache-storage-region` | `LOCALAI_PROMPT_CACHE_STORAGE_REGION` | `LOCALAI_STORAGE_REGION` |

- Do not set these variables on a worker, and do not put them in an environment file that workers read. A worker needs only the presigned URLs it gets.
- A separate bucket alone does not isolate the copies: it needs an access key of its own. LocalAI cannot see what a key may do, so make sure that the key of the workers has no access to this bucket.
- A frontend that starts with the cluster copy on logs a warning when the credentials of the workers open the bucket.
- When you change the bucket, the copies in the old one stay there. Delete the objects under `prompt-cache/` in it, because they hold prompts in clear.

In both cases another worker never loads bytes that were changed in the bucket. The database holds the SHA-256 of each entry, the worker compares it before it uses the file, and an object that the index does not name is never offered.

### Privacy and encryption

**Every entry holds its prompt in clear**, and the cluster copy puts entries on the network and in one place.

- **In transit:** LocalAI does not encrypt the entries itself. Use `https` for the S3 endpoint, and `https` (or a P2P link) between workers and frontends.
- **At rest, S3:** uploads ask for AES-256 server-side encryption. If the store refuses it, the default of the bucket applies, so turn on encryption for the bucket.
- **At rest, without S3:** the files on the frontend are not encrypted by LocalAI. Use an encrypted disk.
- Each user keeps a separate namespace, as on a node. A [zero-retention or incognito request](#incognito-and-zero-retention-requests) writes no entry, so nothing is copied, and it asks for no copy.
- **Clear**, **Clear my cached prompts** and the deletion of a user or a device cover the store as well as the workers. The store is cleared first. If a frontend stops or loses the database during a clear, the cleanup that one frontend runs every 5 minutes finishes it from the purge log. An upload of an entry that a clear covers is refused. The retention time is the one of the disk cache (`prompt_cache_disk_ttl`, or `prompt_cache_disk_ttl_hours` of the model), and applies to the store also while the cluster copy is off.
- **Trust in workers:** the limits below hold only when both of these are true:

  1. The workers have no credentials for the bucket (see [S3 bucket for the prompt cache](#s3-bucket-for-the-prompt-cache)).
  2. The cluster has no NATS server, or **each worker has a NATS credential of its own** (`LOCALAI_NATS_ACCOUNT_SEED`) and the NATS server refuses anonymous clients (see [NATS JWT authentication]({{%relref "/administration/distributed-mode#nats-jwt-authentication-recommended-for-production" %}})). NATS is anonymous by default. A compromised worker can then read the messages to all other workers. With S3, these include the download URLs of the entries of other users, which work for 15 minutes. It can also send false pulls to other workers, so that they load an entry that it made. A cluster without NATS sends these messages through the tunnel of each worker, which other workers cannot read.

  A frontend that starts with the cluster copy on logs a warning for each condition that its own configuration does not meet. It cannot see whether the NATS server also accepts anonymous clients.

  With both conditions met, a worker can read only the entries that a frontend asked it to pull, for a limited time. It can add entries only for a user and model whose request a frontend sent to it in the last 24 hours, and only then does it learn which entries of that user the store has. A worker can move the last use of an entry only when it has that entry, and not past the last request it got from that user. A clear ends these rights until the next request, and so does a registration under the name of the worker without its own credential. The frontend records the requests in the database, so this holds with several frontends.

  **A compromised worker is still a risk for the users whose requests it serves.** It sees their prompts and answers, and it can keep them. For 24 hours after a request it can store a false entry for that user and model. The frontend checks that the file is a cache file, that its name is the one of the prompt in it (not possible for a prompt with images or audio) and the token count, but it cannot check the computed state behind the prompt. Another worker then loads that state, and it can change the answers to that user. A false entry also keeps the correct one with the same name out of the store until it expires or is cleared. Requests without a user share one namespace, so a worker that serves one of them can do this to all of them. It can also fill the store with entries of those users, and the store then deletes older entries of others: set a quota for each user to limit this. If a worker was compromised, remove it and clear the prompt cache.

### Settings of the cluster copy

| Setting | Flag and environment variable | Default | Meaning |
|---|---|---|---|
| `prompt_cache_cluster` | `--prompt-cache-cluster`, `LOCALAI_PROMPT_CACHE_CLUSTER` | `false` | Keep a copy for other nodes. |
| `prompt_cache_cluster_max_size_mib` | `--prompt-cache-cluster-max-size-mib`, `LOCALAI_PROMPT_CACHE_CLUSTER_MAX_SIZE_MIB` | `0`: 100 GiB with S3. Without S3, the smaller of 20 GiB and a tenth of the free disk of the frontend | Cap of the store. |
| `prompt_cache_cluster_user_quota_mib` | `--prompt-cache-cluster-user-quota-mib`, `LOCALAI_PROMPT_CACHE_CLUSTER_USER_QUOTA_MIB` | `0`: no quota | Most that one user may keep in the store. It does not apply to the shared namespace. |
| `prompt_cache_cluster_upload_mbps` | `--prompt-cache-cluster-upload-mbps`, `LOCALAI_PROMPT_CACHE_CLUSTER_UPLOAD_MBPS` | `0`: no limit | Upload limit of each worker, in Mbit/s. |

To keep the entries of one model out of the store, add `prompt_cache_disk_cluster:false` to its `options:`. The model then uses only the local disk cache.

The cap counts finished copies. Uploads in progress can take up to the same amount again, and one worker at most half of it and 32 files. Without S3, they must also fit on the free disk of the frontend. A worker over these limits waits and tries again. An upload that does not finish within an hour is deleted.

The store is separate from the caches of the nodes. The node cap does not apply to it, and when a node deletes a local entry, the copy in the store stays. When the store is full, it deletes entries past their retention time, then the oldest entries of a user over quota, then the least recently used entries.

### Upload

A worker copies each finished entry, one at a time, newest first. When a newer entry extends an older one of the same user and model, the older copy is deleted from the store.

The store takes an entry only from a worker that got a request of the same user and model in the last 24 hours. This matters most for the entries from before the cluster copy was turned on. The worker keeps a refused entry on its disk, and asks again when the entry is used, or else after 10 minutes and then less often, up to every 4 hours.

The copy is made after the backend writes the entry. **If a worker stops suddenly, the newest turn can be lost**: only what was uploaded is in the store.

A worker on a relayed P2P path transfers at most 20 Mbit/s. On a P2P link with a data limit, it neither uploads nor pulls.

When a worker shuts down, it uploads what is left after it stops its backends, for up to `--shutdown-cache-flush-wait` (`LOCALAI_SHUTDOWN_CACHE_FLUSH_WAIT`, default `30s`). A worker that runs inside a server has 10 seconds. Give the container a stop grace period that covers it (see [Worker shutdown]({{%relref "/administration/distributed-mode#worker-shutdown" %}})). Draining a node does not wait for its uploads.

### Pull

After a frontend chose the worker for a request, it asks that worker to fetch the newest entries of the user and model that it does not have. The cluster copy never changes which worker is chosen, and never causes a model load. The worker takes at most 3 entries and 2 GiB for one request, so an entry above 2 GiB is copied to the store but never pulled. It checks the size and SHA-256 of each entry before it uses it.

A request **waits for a pull only for a limited time**. It waits when the estimated transfer time is under 80% of the estimated time to compute the prompt again, stops when the running transfer is slower than that computation, and never waits longer than 10 seconds on the worker. The transfer then goes on in the background for a later turn. Both times are estimates, so in the worst case a request starts a bounded time later than without the cluster copy. A slow or failed pull does not fail the request: the worker computes the prompt.

The frontend cannot tell which entry belongs to the conversation of a request, so it can fetch an entry that the request does not use. The status counts this as a miss.

Each frontend remembers for 10 minutes which worker it asked for the newest entry of a user and model, and does not ask again (30 seconds after a refusal). It rests a worker for one minute after a failed call. Frontends do not share this memory: another frontend can ask once more, and the worker answers that it has the entry.

### What another worker can restore

A worker restores an entry only with the same backend build, settings, model files and kind of device (see [Model files on different machines](#model-files-on-different-machines)). NVIDIA (CUDA) and AMD (ROCm) GPUs are one kind and share entries. CPU, Metal, Vulkan and SYCL are each a separate kind.

**A dense model can answer differently from a state that was computed on a GPU of another vendor** than from one computed on the same GPU. The effect on quality is not measured. If you need the same output, turn on the cluster copy only for a cluster with one GPU vendor, or set `prompt_cache_disk_cluster:false` on those models.

### Status

`GET /api/prompt-cache` and Settings show the use of the store and, for each worker, the upload backlog, the pulls, hits, misses, skipped entries and the last error. In distributed mode the answer has these fields:

| Field | Contents |
|---|---|
| `cluster` | `enabled` (the switch is on and the copy can run), `off_reason` (`disk_cache_off` or `no_common_store`), `store` (`kind`: `s3` or `frontend`, `files`, `bytes`, `max_bytes`; only with the switch on), and the sums `pulls`, `hits` and `misses` of the workers that answered |
| `nodes[].cluster` | `supported`, `backlog_files`, `backlog_bytes`, `uploaded_bytes`, `pulls`, `hits`, `misses`, `skipped` (counts by reason: `too_large`, `superseded`, `opt_out`, `purged`), `last_error`, `last_error_age_ms`. A worker that did not answer has no such object |

A pulled entry is a hit when the backend read it, and a miss when it did not within 10 minutes. The counters of a worker start again when the worker starts. A worker with `supported: false` runs an older version, and its requests run without the cluster copy. A worker whose disk state is `paused_low_disk` or `disabled_disk_full` writes no new entries, so it has nothing to upload, and it refuses pulls.

`/metrics` of each frontend has these metrics, with the label `node`:

| Metric | Type | Meaning |
|---|---|---|
| `localai_prompt_cache_cluster_uploads_total`, `localai_prompt_cache_cluster_upload_bytes_total` | counter | Uploads of the worker |
| `localai_prompt_cache_cluster_pull_hits_total`, `localai_prompt_cache_cluster_pull_misses_total` | counter | Pulled entries that were read, and not read |
| `localai_prompt_cache_cluster_backlog_bytes` | gauge | Bytes that wait for their upload |
| `localai_prompt_cache_cluster_pulls_total` (also label `outcome`) | counter | Pull requests that this frontend sent |
| `localai_prompt_cache_cluster_store_bytes` (no `node` label) | gauge | Bytes in the store |

Every frontend reports the values of every worker, as of its last look (at most 5 minutes ago). Take the maximum over the frontends, not the sum. Only `localai_prompt_cache_cluster_pulls_total` counts per frontend: take the sum.

The LocalAI Assistant reads the same status with `get_prompt_cache` and changes the four settings with `set_model_memory_policy`. A full or unreachable store does not affect inference.

## Measured

One GPU host with a local NVMe disk, llama.cpp, an 8B dense model at 4-bit and a 35B-A3B hybrid model at 8-bit. Two turns share a prompt, the model unloads, a new process loads it, and a third turn shares the prompt.

| Model | Prompt | First token, cold | First token after a reload |
|---|---|---|---|
| 35B-A3B hybrid | 8k tokens | 5.1 s | 0.4 s |
| 35B-A3B hybrid | 32k tokens | 19.2 s | 0.8 s |
| 8B dense | 8k tokens | 2.5 s | 0.9 s |
| 8B dense | 32k tokens | 14.3 s | 3.3 s |

- Entries are written in the background while the server is idle, so an unload rarely has much left to save. An unload right after the last request (a model swap) still found the 32k-token entry of the earlier turn on disk.
- Decoding streams do not slow down: with ten 1 GiB entries written during a decode stream, its largest gap and its 99th-percentile gap were no larger than with the tier off.
- On a network share at 117 MB/s, the read-speed gate wrote nothing: reading the entry would be slower than computing the prompt on that GPU.
- An entry of a dense model with a long prompt is large: about 4.5 GiB for 32k tokens of an 8B model with f16 KV. A KV cache at q8_0 halves it.
- Two requests that branch off the same long prompt (two answers to one question, a regenerated reply) keep two files, each with the whole shared prompt. A multi-turn chat keeps one: each turn's file replaces the one before. The per-user quota, the cap and the TTL bound the total ([issue #13543](https://github.com/mudler/LocalAI/issues/13543) tracks keeping one file).

## API

| Method and path | Who | Body | Answer |
|---|---|---|---|
| `GET /api/prompt-cache` | Administrator | | `{enabled, shared, nodes: [{node, enabled, off_reason, error, bytes, files, namespaces, status, models}], total: {bytes, files, cap_bytes, nodes, unreachable}}`. `status.state` is `on`, `paused_low_disk`, `disabled_disk_full` or `unknown`. `status.since` is when the state last changed, `status.reclaimed` what the last reclaim freed (`files`, `bytes`, `dry_run`, `failed`, and `short` when the disk was still under the low mark), and `can_reclaim` says that an administrator can run the reclaim from here. In distributed mode, `cluster` and `nodes[].cluster` describe the [cluster copy](#status). `error` is set for a node that gave no usage. |
| `POST /api/prompt-cache/clear` | Administrator | `{"model": "<name>"}`, or empty for all | `{files, bytes}` |
| `POST /api/prompt-cache/reclaim` | Administrator | `{"dry_run": true}`. A dry run is the default | The report of one reclaim run: `{dry_run, free_before, free_after, low, target, freed, met, tiers, items: [{tier, id, size, last_used, reason, deleted, error}]}`. `409` when the reclaim is switched off or already running. `501` in distributed mode and when the cache is off |
| `DELETE /api/prompt-cache/mine` | Any user | | `{files, bytes}` |
