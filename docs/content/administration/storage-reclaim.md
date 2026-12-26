+++
disableToc = false
title = "Storage Reclaim"
weight = 85
description = "Delete the least recently used models, generated files and staged files when a storage limit is passed."
keywords = ["disk","storage","cleanup","reclaim","lru","models","outputs","retention"]
+++

By default LocalAI only adds to disk: models are installed, generated files are written, and distributed workers keep the files they receive. Storage reclaim sets limits on that growth. When a category passes a limit, LocalAI deletes the items that were used longest ago until the category is back under it.

Storage reclaim is **off by default**, with one exception: a distributed worker reclaims the [staged copies of models](#staged-models-on-a-worker) when its disk has less free space than the low mark of the disk prompt cache (15% of the disk, at least 10 GiB and at most 50 GiB). Everywhere else nothing is deleted until you switch on a category.

The [disk space reclaim of the prompt cache]({{%relref "/models/disk-prompt-cache#space-reclaim" %}}) never deletes an installed model. The `models` category below does, on a frontend or single node, only when you switch it on and set a limit.

## Categories

| Category | What it holds | Last use of an item |
|---|---|---|
| `models` | Whole models: the weights, the projector files and the model YAML. They are deleted together. On a distributed worker: the copies of the models the frontend staged to it | The last time the model served a request. A model that never served one counts from its install time, or on a worker from the time it was staged |
| `outputs` | Files that LocalAI generates: speech audio, images and video | The modification time of the file |
| `staging` | Temporary files that a distributed worker receives for a request | The modification time of the file |

An item that is in use is never deleted. A model that is loaded, pinned or being downloaded is protected. A generated or staged file is protected only while it is newer than the grace period of 10 minutes, so set the time to live longer than your longest generation.

### Generated files (`outputs`)

The `outputs` category covers everything below the generated content directory (`--generated-content-path`): the `audio`, `images`, `videos` and `3d` folders and any other file LocalAI writes there. Each file is one item. LocalAI uses the modification time as the last use, because access times are often switched off on the file system.

A file changed in the last 10 minutes is protected, so a response that is still being written or served keeps its file. LocalAI lists only regular files. It never follows a symbolic link, and it never deletes a path outside the generated content directory.

LocalAI does not start the `outputs` category when the generated content directory is, contains, or lies inside the models path, the backends path, the data path, the upload directory or the configuration directory, or when it is, or contains, the home directory of the user or the file system root. Links are resolved before the check. It logs an error that names the overlap, and the category is not available. Give the generated content its own directory with `--generated-content-path`, because the reclaim deletes old files it finds there.

The `ttl` of this category (7 days by default) is counted from the modification time of the file. A deleted file is gone for good: a client that asks for its URL later gets a 404 error.

### Staged files (`staging`)

On a distributed worker, the `staging` category covers the output files that the worker allocates for one inference: the `localai-output-*.tmp` files in its staging directory and the `localai-staging-*.tmp` files in the `staging-tmp` folder of its cache directory. These are the same files that the worker's own sweep of stale output files removes. The frontend normally releases them as soon as it has fetched the result, so the files left over are the ones that nobody released, for example after a frontend restart.

Each file is one item, and its last use is its modification time. A file changed in the last 10 minutes is protected. The worker keeps no list of files in use, so the grace period is the only protection. Staged model files and per-request input files in the same directories are not part of this category.

The worker's own sweep keeps running and removes output files older than 6 hours. It deletes the same files by the same name rule, and a file that is already gone is not an error, so the two never conflict. When you switch on `staging` on a worker, the sweep takes the `ttl` of the category, so a `ttl` of `1h` makes both remove files after one hour, and a longer `ttl` is not cut short by the sweep. Set the `ttl` longer than your longest generation: the backend writes its output file at the end, and a file that is older than the `ttl` is removed. When `staging` is off, or when its `ttl` is `0`, the sweep keeps its 6 hour default.

The worker applies the same check to its staging directories: if one of them is, contains, or lies inside the models path, or is the home directory or the file system root, the staging reclaim does not start and the worker logs an error.

A worker has no `runtime_settings.json`. Give it the staging settings as flags or environment variables, as described in [Worker settings](#worker-settings), or [override them from the frontend](#control-a-worker-from-the-frontend) without a restart.

### Staged models on a worker

A distributed worker receives a copy of each model it loads and keeps it. The worker deletes the least recently used copies when its disk passes a limit. The model and its configuration stay on the frontend, and the next load of the model on that worker transfers the files again.

This is **on by default**, with a `min_free` of `auto`, no size cap and no `ttl`. To keep every copy, start the worker with `--reclaim-models-enabled=false` or `LOCALAI_RECLAIM_MODELS_ENABLED=false`.

The unit is one staged model with all the files the frontend sent for it. The last use is the last time a replica of the model on this worker was picked for a request, or the last time its files were staged, whichever is later. The worker asks the frontend once a minute and keeps the answer in `<models path>/../data/staged-models-<id>.json`, where `<id>` is derived from the models path, so it survives a restart. What it receives in between goes to a `.json.journal` file beside it, one line per file. A request served less than a minute before the model was unloaded can be missed.

The worker never deletes:

- a model with a backend process or a load on this worker, which covers a model that is loading, loaded or serving a request. A backend process that stays after an unload keeps its model protected until it stops
- a model that is being transferred, or whose files were staged or asked about in the last 10 minutes
- a pinned model, a warm failover target, or a model with a replica on this worker in the cluster database
- a model that the frontend has no configuration for, and a file that the frontend does not have, because it cannot send them again
- a model or a file that the cluster has no record of staging to this worker
- a file that another staged model also uses
- a file that the worker did not receive from a frontend: what a backend downloaded or created, the models of `--prefetch-models`, and the copies that were already on the disk before the worker started to record them
- anything when the frontend does not answer

The worker also makes room before a transfer that would break `max_size` or `min_free`. It does so for all the files of a model before the first one, so nothing is deleted for a model that cannot fit.

**The default floor is `auto`.** It is the low mark of the disk prompt cache: 15% of the disk, at least 10 GiB and at most 50 GiB, so a large disk does not keep 10% (190 GiB of a 1.9 TB disk) free. A value you set (`10%`, `50GB`) still works and replaces it. The same reclaim also runs as the last tier of the [disk space reclaim]({{%relref "/models/disk-prompt-cache#space-reclaim" %}}), so a worker frees its staged copies before the prompt cache pauses.

**A disk that is already below the floor.** Because the reclaim is on by default, a worker whose disk has less free than the floor deletes its idle staged models after an upgrade, least recently used first, until the floor is met. Each deleted model is transferred again at its next load on that worker. When deleting every idle model would still not reach the floor, the background check deletes none, and a transfer deletes only what it needs to fit. Switch the reclaim off, or set a lower `min_free`, if a transfer is expensive for you.

What happens when a limit cannot be met depends on who set it:

- **A limit that you set** (`max_size`, or a `min_free` that you gave by flag or override): the worker deletes nothing and refuses the transfer with a storage limit error.
- **The default floor (`auto`)**: it never refuses a transfer. The worker frees what the transfer itself needs when it can, then lets the transfer proceed and logs a warning. A load that works without reclaim keeps working, also on a disk that is already below the floor.

**Shared models directory.** A worker that deletes from a directory that others read could remove files in use, so it deletes nothing in these cases, and logs `Storage reclaim of staged models is not available`. The API gives the reason:

| Reason | When |
|---|---|
| `shared_directory` | The frontend runs with `LOCALAI_DISTRIBUTED_SHARED_MODELS=true`, or it finds a probe file of the worker below its models directory, or another worker announced itself in the directory with a `.localai-worker-<id>.keep` file in the last 10 minutes |
| `older_workers` | Another backend node of an older version is registered. It writes no `.keep` file, so a directory it shares would go unnoticed. A node also counts as older when its heartbeats arrive but have not confirmed its version for 2 minutes, which happens when an older frontend takes them |
| `unverified` | A probe file could not be written, the directory could not be listed, or the models directory of the frontend is too large to look through (20000 directories) |

The age of a `.keep` file is compared with the age of the file the worker just wrote itself, so the clocks of the hosts do not matter.

**Rolling upgrades.** While any other backend node still runs an older version, the upgraded workers delete nothing. They start when the last one is upgraded or removed. A node that is offline stops counting after 24 hours, and pending and agent nodes do not count. An older frontend does not answer the workers, so they delete nothing either.

The frontend that answers can only look at its own disk. With several frontends that do not share one models directory, do not point a worker at the directory of one of them.

**Two clusters on one directory** are not safe while one of them runs an older version. A cluster knows only its own nodes, and a worker of an older version writes no `.keep` file, so the upgraded worker of the other cluster does not detect it and can delete files that the older one uses. Give each cluster its own models directory, or switch the reclaim off (`--reclaim-models-enabled=false`) until both are upgraded.

### Control a worker from the frontend

In distributed mode an administrator can change, for one worker, whether the `models` and `staging` categories are enabled and their `max_size`, `min_free` and `ttl`. The change needs no restart. An override beats the flags of the worker, and clearing it returns to the flags.

#### The Storage tab of a worker

Open **Workers**, choose a worker, then **Storage**. Agent workers have no Storage tab.

For **Staged models** and **Staged files** the tab shows the space used, the free space of the disk, each setting with its source (**Default**, **Worker environment** or **Set here**) and the last deletions. For staged models it also lists up to 200 models, least recently used first, with the reason why a model is kept. The limits of staged files stay folded while that category is off: press **Show limits** to switch it on.

- Change the fields and press **Save for this worker**. Each category saves on its own, and only the fields that you changed.
- **Use the worker's value** removes one override and applies at once.
- **Preview** shows what a run would delete, and why each protected item is kept. **Reclaim now** opens the same dialog, and only its **Delete** button deletes. Both use the saved limits.
- When the worker may not delete, the tab says why and what to do, and there is no **Delete** button.
- When the worker does not answer, the tab shows the overrides that the cluster keeps. You can remove them, but you cannot add or change one until the worker is back.
- A worker of an older version has no storage to show. Upgrade it.

#### API

The override is stored with the node in the cluster database, so every frontend shows the same one and it survives restarts. The worker gets it at once when the frontend can reach it, and otherwise within a minute of its return. The worker also keeps the last override on its disk and applies it at start, before any frontend answers. If that file cannot be read, the worker deletes nothing until the frontend sends the override again. A worker that restarts or shuts down keeps its node and its override. Removing a node in the frontend removes its override: when the worker registers again it is a new node that starts with its flags, so an override that switched the reclaim off is gone. Set it again, or use the flag of the worker for a setting that must always hold.

| Route | Does |
|---|---|
| `GET /api/nodes/{id}/reclaim` | The settings in force and the source of each (`default`, `flag`, `override`), availability, disk usage, staged models with size, last use and why each is kept, and recent deletions |
| `PUT /api/nodes/{id}/reclaim/settings` | Changes the override. The fields in the body are merged into it |
| `DELETE /api/nodes/{id}/reclaim/settings` | Clears the override. `?category=models`, `staging` or `prompt_cache` clears one |
| `POST /api/nodes/{id}/reclaim/run` | Previews or runs a reclaim of one category. `dry_run` defaults to `true` |

The same routes hold the [low mark of the disk prompt cache of one node]({{%relref "/models/disk-prompt-cache#low-mark-of-one-node" %}}), in `prompt_cache`.

```bash
# Keep the staged models of this worker under 200 GB.
curl -X PUT -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"models": {"max_size": "200GB"}}' http://localhost:8080/api/nodes/$NODE/reclaim/settings

# What would be deleted? Nothing is deleted.
curl -X POST -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"category": "models"}' http://localhost:8080/api/nodes/$NODE/reclaim/run
```

A `PUT` changes only the fields in its body:

- A field with a value sets the override of that field.
- A field or a category that you leave out keeps what it had. `{"models": {"max_size": "200GB"}}` does not touch an `enabled` of `false` that you set before.
- A field set to `null` removes its override, so the flag of the worker applies again: `{"models": {"max_size": null}}`.
- An unknown field, a category with no field (`{"models": {}}`) and an empty body answer `400` and change nothing.
- To clear a whole category, or the whole override, use `DELETE`.

An empty `max_size` is no cap, an empty `min_free` or `ttl` is the default of the category, and `0` switches a floor or a `ttl` off.

A worker of an older version answers `200` with `"supported": false` and `"reason": "older_worker"`, and a worker that cannot be reached with `"reachable": false`. A real run answers `409` with `storage_reclaim_disabled` for a category that is off, `409` with `storage_reclaim_blocked` when the worker may not delete now, and `507` when the limits cannot be met. The `error` of `storage_reclaim_blocked` has the reason code in `reason`, such as `shared_directory`. A dry run answers `200` and gives the reason in `reason`.

Each item in `plan.protected` has a `protected_reason`: `in_use`, `pinned`, `replica`, `recent`, `transferring`, `unknown` or `blocked`. A worker that is older than this field sends none, and the item has no reason to show. The routes are for administrators. The LocalAI Assistant has the same operations as the `node_storage_status`, `set_node_storage_limits` and `reclaim_node_storage` tools.

## Limits

Each category has three limits. You can set any of them. A category with no limit deletes nothing, even when it is switched on.

| Setting | Meaning | Default |
|---|---|---|
| `max_size` | The most space the category may use, such as `200GB` or `500GiB` | No cap |
| `min_free` | The free space to keep on the disk: a percentage (`10%`), an amount (`50GB`) or `auto` | `models`: `auto`, the low mark of the disk prompt cache. Others: none |
| `ttl` | Delete items not used for this long, such as `7d`, `36h` or `90m` | `outputs`: `7d`. `staging`: `6h`. `models`: none |

The shortest `ttl` is `1h`. A shorter value is refused, because a file that is deleted a few minutes after it is written may be one that a client is about to fetch. Write `0` to switch the `ttl` off.

A generation that takes longer than the grace period (10 minutes) or longer than the `ttl` can lose its output file: the file is written at the end of the generation, and reclaim deletes it when it is older than the limit. Set the `ttl` longer than your longest generation.

An empty value takes the default. Write `0` to switch a limit off, for example `min_free` of `0` for models.

LocalAI reads the free and total space of the file system that holds the category. For a directory that does not exist yet, it reads the nearest parent that exists. Some network and virtual file systems report a total size of 0. A `min_free` percentage cannot be applied to such a disk, so LocalAI logs a warning once and ignores the floor. Use an amount for `min_free` there.

Sizes take the suffixes `KB`, `MB`, `GB` and `TB` (powers of 1000) and `KiB`, `MiB`, `GiB` and `TiB` (powers of 1024). A number without a suffix is bytes.

The limits work together:

1. Items past their `ttl` are deleted first, whatever the other limits say.
2. If the category is still over `max_size`, or the disk has less than `min_free` free, LocalAI deletes the least recently used items one by one until both limits are met. When two items were last used at the same time, the one with the smaller ID goes first.
3. A write that is about to happen counts as used space. LocalAI makes room for it before the write.

If protected items make it impossible to meet a limit, LocalAI reports that the limit is not met and does not guess. It never deletes a protected item.

For a write (a model install) and for a manual run, this is all or nothing: a plan that cannot meet every limit deletes nothing. The background check differs in one way. Items past their `ttl` do not depend on the caps, so the background check deletes them even when it cannot meet `max_size` or `min_free`, and logs a warning for the limit it cannot meet.

## Settings

Every setting can be given as a flag, as an environment variable, or in `runtime_settings.json` through Settings. A change in Settings applies without a restart: the limits at the next check, and `reclaim_interval` at once. As for other runtime settings, a flag or an environment variable wins over the file at start.

| Runtime setting | Flag | Environment variable | Default |
|---|---|---|---|
| `reclaim_interval` | `--reclaim-interval` | `LOCALAI_RECLAIM_INTERVAL` | `10m` (at least `10s`) |
| `reclaim_<category>_enabled` | `--reclaim-<category>-enabled` | `LOCALAI_RECLAIM_<CATEGORY>_ENABLED` | `false` |
| `reclaim_<category>_max_size` | `--reclaim-<category>-max-size` | `LOCALAI_RECLAIM_<CATEGORY>_MAX_SIZE` | none |
| `reclaim_<category>_min_free` | `--reclaim-<category>-min-free` | `LOCALAI_RECLAIM_<CATEGORY>_MIN_FREE` | see Limits |
| `reclaim_<category>_ttl` | `--reclaim-<category>-ttl` | `LOCALAI_RECLAIM_<CATEGORY>_TTL` | see Limits |
| `reclaim_<category>_policy` | `--reclaim-<category>-policy` | `LOCALAI_RECLAIM_<CATEGORY>_POLICY` | `lru` |

`<category>` is `models`, `outputs` or `staging`. In the environment variable it is in capitals.

The policy decides which item goes first. Only `lru` (least recently used first) exists. The setting is there so that other policies can be added later. Any other value is refused.

A bad value is refused with a message that names the setting and says what is accepted. At start, LocalAI stops with that message. `POST /api/settings` answers with status 400.

Example: keep the models under 300 GB, keep 15% of the disk free, and clear generated files after three days.

```bash
LOCALAI_RECLAIM_MODELS_ENABLED=true \
LOCALAI_RECLAIM_MODELS_MAX_SIZE=300GB \
LOCALAI_RECLAIM_MODELS_MIN_FREE=15% \
LOCALAI_RECLAIM_OUTPUTS_ENABLED=true \
LOCALAI_RECLAIM_OUTPUTS_TTL=3d \
local-ai run
```

### Worker settings

`local-ai worker` takes the settings of the `staging` and `models` categories and the check interval. The names are the same as on the frontend, and the limits mean the same as in [Limits](#limits).

| Flag | Environment variable | Default |
|---|---|---|
| `--reclaim-interval` | `LOCALAI_RECLAIM_INTERVAL` | `10m` (at least `10s`) |
| `--reclaim-staging-enabled` | `LOCALAI_RECLAIM_STAGING_ENABLED` | `false` |
| `--reclaim-staging-max-size` | `LOCALAI_RECLAIM_STAGING_MAX_SIZE` | none |
| `--reclaim-staging-min-free` | `LOCALAI_RECLAIM_STAGING_MIN_FREE` | none |
| `--reclaim-staging-ttl` | `LOCALAI_RECLAIM_STAGING_TTL` | `6h` |
| `--reclaim-staging-policy` | `LOCALAI_RECLAIM_STAGING_POLICY` | `lru` |
| `--reclaim-models-enabled` | `LOCALAI_RECLAIM_MODELS_ENABLED` | `true` |
| `--reclaim-models-max-size` | `LOCALAI_RECLAIM_MODELS_MAX_SIZE` | none |
| `--reclaim-models-min-free` | `LOCALAI_RECLAIM_MODELS_MIN_FREE` | `auto` |
| `--reclaim-models-ttl` | `LOCALAI_RECLAIM_MODELS_TTL` | none |
| `--reclaim-models-policy` | `LOCALAI_RECLAIM_MODELS_POLICY` | `lru` |

A bad value stops the worker at start with a message that names the setting. Example: keep staged output files under 10 GB and remove those older than one hour.

```bash
local-ai worker --register-to http://frontend:8080 \
  --reclaim-staging-enabled --reclaim-staging-max-size=10GB --reclaim-staging-ttl=1h
```

By default the worker reclaims staged models and not staged output files (apart from the sweep of stale ones). The `outputs` flags do not exist on the worker: it does not generate files. For its models see [Staged models on a worker](#staged-models-on-a-worker).

```bash
# Also keep the staged models under 200 GB.
local-ai worker --register-to http://frontend:8080 --reclaim-models-max-size=200GB

# Keep every staged model.
local-ai worker --register-to http://frontend:8080 --reclaim-models-enabled=false
```

## In the web UI

Open **Administration**, **Settings**, **Storage**. For models and for generated files the page shows the space used, the number of items, the free space of the disk and, when something was deleted, the last deletions. Change the limits there and press **Apply**. A value that the server refuses is shown next to its field.

**Preview** shows the dry run: what would be deleted, in order, and what is protected. Nothing is deleted. **Reclaim now** opens the same dialog, and only its **Delete** button deletes. Both use the limits that are already applied, not the changes you have not applied yet.

The page counts 1 GB as 1024 MB. When you type a size such as `300GB` (powers of 1000), the page shows under the field what it reads as.

The page does not offer the `staging` settings, which only a worker enforces, or the policy, which has one value. In distributed mode it shows the `models` category as not available, and shows the flags that set the limits of a worker. It cannot change a worker. To override the limits of one worker without a restart, use the [Storage tab of that worker](#the-storage-tab-of-a-worker).

### Models page

For an administrator, the **Installed** tab of the Models page shows a **Last used** column. It comes from the same data that the reclaim uses: a model that never served a request shows its install time.

While the `models` category is switched on, the column also shows the order of removal ("Removal #1", or "Due · #1" for a model that the next check deletes) for every model that the reclaim may delete, and the **At risk** filter lists the models that the next background check deletes. Both come from the dry run of the server. When nothing is over a limit, no model is at risk and the order says which model goes first if space is needed. A pinned, loaded or busy model is protected. The panel of a model and the page of an installed model say the same. When `models` is switched off, the page shows no order and no filter.

Before you install a model on the **Explore** tab or on the page of a model, LocalAI says when the install deletes other models to make room, and when it cannot succeed. It says this only when it knows the size of the files to download. An install that starts from a table row or from a list of builds asks you first in the same two cases. The import page does not know the size before the import starts, so it says nothing then. When an install cannot succeed, or fails because of a limit, the pages show the category, the space needed and the reason: what cannot be removed takes too much of the size limit, the download alone is larger than the limit, or the free space to keep cannot be reached.

In distributed mode the page shows none of this, because the `models` category of the frontend is not available there.

## When a model is installed

The check runs before the files of an install download, and only when the `models` category is switched on. When it is off, an install does not ask the sources for sizes and does not read the disk, so a failing disk query cannot fail an install.

When the check runs, LocalAI asks the sources for the size of the files that are not on disk yet and makes room for them in the `models` category, so a download does not fill the disk first and fail later.

A size that can never fit fails at once. If the files are larger than the `max_size` of the category, or larger than the whole disk, the install stops with a storage limit error (`limit_kind` is `max_size` or `disk_total`) and nothing is deleted, because no deletion could make room. A size that is not a real size (above about 2 exabytes) is refused in the same way.

If the limits cannot be met, the install stops before it downloads anything and reports a storage limit error that gives the limit and the missing bytes. If no source reports a size, the check is skipped, and the next background check frees the space.

Models that are installed through an artifact, such as a Hugging Face repository that the model YAML names, are not checked before the download. The background check covers them.

## How a model is deleted

A model is one item. LocalAI deletes it the way an administrator does with **Delete** on the Models page: it unloads the model, removes the weights, the projector files and the YAML, keeps a file that another installed model also names, updates the model list, and forgets the last-use time. The size of the item is what that delete frees, so a file shared with another model does not count.

A file counts as used by another model when that model's YAML names it in any field that points to a file: `parameters.model`, `mmproj`, `draft_model`, `lora_adapter`, `lora_adapters`, `lora_base`, `prompt_cache_path`, the `diffusers` files (`original_config_file`, `clip_model`, `control_net`), the `tts` voice and audio files, `download_files`, the reference audio of a pipeline voice recognition, and the PII term files. Such a file is not part of the size of either model, and it is counted once in the space the category uses.

A symbolic link in a model counts as the link only: its size is the size of the link, not of the file it points to, and a delete removes the link and keeps the target. LocalAI refuses to delete any file whose path, with its links resolved, leaves the models directory. A model whose YAML cannot be read is protected, because LocalAI cannot tell which files it owns. An item that frees no bytes, such as a model with no files on disk, is never deleted.

If a delete removes the model but cannot remove some of its files, LocalAI reports the delete as failed, does not count the bytes as freed, and logs the names of the files that are left.

A model is protected, and never deleted, when it is loaded or loading, when it is pinned (`pinned: true` in its YAML, even if the model is also disabled), or when an install, upgrade or delete of it is running.

LocalAI checks this again right before it deletes each model, because a plan can be seconds old. A model that came into use since the plan was made is skipped. A skipped model is not an error and its size does not count as freed. A manual run lists it under `skipped`.

In distributed mode the `models` category of the frontend is not available: deleting a model there also removes it from the workers, and a full disk on one frontend must not do that. The setting is ignored and a warning is logged at start that says so. No model is deleted by reclaim, however full the disk is. Use the `outputs` category and the limits of the workers (see [Staged models on a worker](#staged-models-on-a-worker)) to keep the disks in bounds, and delete models on the Models page.

## Reading the state and running a reclaim by hand

Both routes are for administrators.

`GET /api/storage` returns, for each category, whether it is available and enabled, the bytes used, the number of items and of protected items, the limits in effect, the free and total space of the disk, and the last 100 deletions, newest first. A category is not available when this server has no collector for it.

```bash
curl -H "Authorization: Bearer $KEY" http://localhost:8080/api/storage
```

`POST /api/storage/reclaim` takes a category and returns the plan: the items to delete in order, each with its size, last use and the reason (`ttl`, `size_cap` or `free_space`), the protected items that were skipped, the bytes the plan frees, and whether the plan meets every limit.

An item is named by its model name, or for a file by its path below the directory of its category, such as `audio/2f9a.wav`. The answer never carries an absolute path of the server. Each list (`evict`, `protected`, `deleted`) shows the first 200 items, and `evict_total`, `protected_total` and `deleted_total` give the full counts. `bytes_freed` always covers the whole plan. A real run lists the items that were skipped because they came into use in `skipped`.

```bash
# What would be deleted? Nothing is deleted.
curl -X POST -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"category": "models", "dry_run": true}' http://localhost:8080/api/storage/reclaim

# Delete it.
curl -X POST -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"category": "models", "dry_run": false}' http://localhost:8080/api/storage/reclaim
```

A request that leaves out `dry_run` is a dry run. Only `"dry_run": false` deletes.

A dry run takes two more fields:

| Field | Meaning |
|---|---|
| `incoming_bytes` | The size of a download that has not happened. The plan makes room for it. When the plan is not sufficient, `limit_kind` and `limit_bytes` name the limit, and `kept_bytes` or `larger_than_limit` say why |
| `include_items` | `models` only. Adds `items`: every model with `size_bytes`, `last_used`, `protected`, `position` and `due_reason`. `position` is the place in the order of deletion, from 1, and is absent for a model that is never deleted. `due_reason` is set when the next background check deletes the model |

```bash
curl -X POST -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" \
  -d '{"category": "models", "incoming_bytes": 20000000000}' http://localhost:8080/api/storage/reclaim
```

A real run refuses both fields with `400`.

| Answer | Meaning |
|---|---|
| `200` | The plan, and the items that were deleted when `dry_run` is `false` |
| `400` | The category is not `models`, `outputs` or `staging`, the body is not JSON, or a dry run field is used where it does not apply |
| `404` | This server has no collector for the category |
| `409` | A real run on a category that is not enabled. Nothing was deleted |
| `507` | Protected items, or a write larger than the limit, make it impossible to meet a limit. Nothing was deleted |

The `507` body names what failed:

```json
{"error": {"type": "storage_limit", "message": "...", "category": "models",
           "needed": 0, "limit": 300000000000, "limit_kind": "max_size",
           "shortfall_bytes": 12000000000, "kept_bytes": 312000000000}}
```

`limit_kind` is `max_size`, `min_free` or `disk_total`. `needed` is the size of the write that triggered the check (0 for a manual run or a background check), `limit` is the cap or the free space to keep, and `shortfall_bytes` is what would still be missing after deleting everything that is not protected. `kept_bytes` is what the category still uses after that: the protected items and the files that stay with them. `larger_than_limit` is `true` when the write alone is above the limit, and `kept_bytes` is then 0.

A model install runs in the background, so it does not answer `507`. When a limit stops it, the job fails and `GET /api/models/job/{uid}` and `GET /models/jobs/{uid}` carry the same facts in `storage_limit` (`category`, `needed`, `limit`, `limit_kind`, `shortfall_bytes`, `kept_bytes`, `larger_than_limit`). `GET /api/operations` carries them in `storageLimit`. With opaque errors switched on, the job carries none of this.

LocalAI deletes nothing when the plan is not sufficient, because a partial delete would remove models and still not free the space that is needed. The background check logs a warning for each round in which a limit cannot be met.

The LocalAI Assistant has the same view and the same run as the `storage_status` and `reclaim_storage` tools. `storage_status` with `action` set to `plan` is the dry run, and takes `incoming_bytes`. `reclaim_storage` changes the server, so the assistant asks for confirmation first.

## Several frontends and workers

Storage reclaim acts on the disk of the machine it runs on, so each instance keeps its own settings and applies them to its own disk. Each check reads the disk again. What the frontends share about the workers is in the cluster database: the files staged to each node, the version of each node, and the override of each node. In distributed mode, set the `staging` and `models` limits on the workers, whose disks hold the staged files (with the worker flags above), and the `outputs` limits on each frontend. The `models` category of the frontend is not available in distributed mode, as said above. The `/api/storage` routes show the frontend only. For a worker use [the routes of its node](#control-a-worker-from-the-frontend); its log also names each deletion with the model, the size, the last use and the reason.

## What is not covered

Read this before you switch a category on. These are the limits of storage reclaim today.

- **No quota per user.** The `outputs` category is one pool for all users. When it is over a limit, the oldest file goes first, whoever generated it. One user who generates a lot can push the files of the others out.
- **Several frontends on one models directory.** Outside distributed mode, two frontends that share one models directory each decide alone. One frontend can delete a model that the other frontend has loaded or pins, because it sees only its own loaded and pinned models. Do not switch on the `models` category in that setup.
- **A library with no usage history.** LocalAI records the last use of a model when it serves a request. The first time you switch `models` on, a library that has no such record counts each model from its install time (the modification time of its YAML). A model that you use every day but that was installed long ago can then be the first to go. Pin the models you must keep, or let the library build up a history before you set a tight limit.
- **Upgrades and artifact installs.** Only the install of a gallery model checks the space before it downloads. A model upgrade, and a model that is installed through an artifact such as a Hugging Face repository, are not checked before the download. The background check frees the space afterwards.
- **Staging on the frontend.** The frontend accepts the `reclaim_staging_*` settings, but it has nothing to delete there: only a worker has the files, and only a worker enforces `staging`. `GET /api/storage` on a frontend lists `staging` with `available` set to `false`, a reclaim request for it answers `404`, and the web UI does not show the settings. Set the staging limits on the workers.
- **Files that a request is still using.** Only the grace period of 10 minutes and the `ttl` protect a generated or staged file. LocalAI does not know which files a running request will still read or write.
- **Shared files are matched by path.** A file counts as used by another model when that model's YAML names the same path. A model that names a directory does not protect the files inside it.
