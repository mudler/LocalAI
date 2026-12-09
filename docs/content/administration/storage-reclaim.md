+++
disableToc = false
title = "Storage Reclaim"
weight = 85
description = "Delete the least recently used models, generated files and staged files when a storage limit is passed."
keywords = ["disk","storage","cleanup","reclaim","lru","models","outputs","retention"]
+++

By default LocalAI only adds to disk: models are installed, generated files are written, and distributed workers keep the files they receive. Storage reclaim sets limits on that growth. When a category passes a limit, LocalAI deletes the items that were used longest ago until the category is back under it.

Storage reclaim is **off by default**. Nothing is deleted until you switch on a category.

## Categories

| Category | What it holds | Last use of an item |
|---|---|---|
| `models` | Whole models: the weights, the projector files and the model YAML. They are deleted together | The last time the model served a request. A model that never served one counts from its install time |
| `outputs` | Files that LocalAI generates: speech audio, images and video | The modification time of the file |
| `staging` | Temporary files that a distributed worker receives for a request | The modification time of the file |

An item that is in use is never deleted. A model that is loaded or being downloaded is protected, and so is a file of a request that is still running.

## Limits

Each category has three limits. You can set any of them. A category with no limit deletes nothing, even when it is switched on.

| Setting | Meaning | Default |
|---|---|---|
| `max_size` | The most space the category may use, such as `200GB` or `500GiB` | No cap |
| `min_free` | The free space to keep on the disk: a percentage (`10%`) or an amount (`50GB`) | `models`: `10%`. Others: none |
| `ttl` | Delete items not used for this long, such as `7d`, `36h` or `90m` | `outputs`: `7d`. `staging`: `6h`. `models`: none |

An empty value takes the default. Write `0` to switch a limit off, for example `min_free` of `0` for models.

Sizes take the suffixes `KB`, `MB`, `GB` and `TB` (powers of 1000) and `KiB`, `MiB`, `GiB` and `TiB` (powers of 1024). A number without a suffix is bytes.

The limits work together:

1. Items past their `ttl` are deleted first, whatever the other limits say.
2. If the category is still over `max_size`, or the disk has less than `min_free` free, LocalAI deletes the least recently used items one by one until both limits are met. When two items were last used at the same time, the one with the smaller ID goes first.
3. A write that is about to happen counts as used space. LocalAI makes room for it before the write.

If protected items make it impossible to meet a limit, LocalAI reports that the limit is not met and does not guess. It never deletes a protected item.

## Settings

Every setting can be given as a flag, as an environment variable, or in `runtime_settings.json` through Settings. A change in Settings applies at the next check, without a restart. As for other runtime settings, a flag or an environment variable wins over the file at start.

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

## Several frontends and workers

Storage reclaim acts on the disk of the machine it runs on, so each instance keeps its own settings and applies them to its own disk. It keeps no state that other frontends must share: each check reads the disk again. In distributed mode, set the `staging` limits on the workers, whose disks hold the staged files, and the `models` and `outputs` limits on each frontend.
