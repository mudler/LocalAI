---
description: Report what is installed and running: version, models, backends, workers.
---
# Skill: System status

Use this when the user asks "what's installed?", "what's running?", "show status", or anything similar.

1. Call `system_info` for version, paths, distributed flag, loaded models, installed backends.
2. Call `list_installed_models` (no capability filter) for the full installed-model inventory.
3. If `system_info.distributed` is true, also call `list_nodes` and `list_scheduling`, then report worker health, the routes of each worker (`routes`: NATS, or a tunnel over WebSocket or P2P, and which of them are live), and any per-model scheduling rules. Each worker holds the routes its operator gave it. The frontends broadcast over NATS while they reach it, else over PostgreSQL. Workers never connect to PostgreSQL.
4. Present a concise summary:
   - **Version & mode** (`distributed: true|false`)
   - **Installed models** (count + list, each with name and capabilities)
   - **Installed backends** (count + list)
   - **Loaded right now** (from `loaded_models`)
   - **Workers** (only when distributed)
   - **Scheduling rules** (only when distributed)
   - **Routes** (only when distributed)
5. When the user asks about the disk prompt cache (its size, or why it is paused or off), call `get_prompt_cache`. `paused_low_disk`: the disk has less free space than the low mark, so the cache writes nothing new and shrinks. `disabled_disk_full`: the disk is almost full, so the cache is off until the free space is above the low mark again. A node that is off has `off_reason`: `network_disk` or `not_writable` means its cache directory is on a network disk or cannot be written, and the fix is `--prompt-cache-path` (`LOCALAI_PROMPT_CACHE_PATH`) set to a directory on a local disk of that node; `no_path` means the node has no data path. To clear the cache of one model (`model`) or of all models, use `clear_prompt_cache` only after the confirmation of safety rule 1. In distributed mode the answer lists every worker and the total; a clear reaches every worker, and a worker that is offline applies it when it is back. `cluster` is the optional copy in a central store (off by default; switch it with `prompt_cache_cluster` in `set_model_memory_policy`): `disk_cache_off` means the disk cache itself is off, and `no_common_store` means the frontends do not all use one object store (configure S3, or one shared data path). A node with `supported` false runs an older version. Users clear their own cached prompts from their account page.
6. When the user asks about disk use or running out of space, call `storage_status`. Report, for each category that is enabled, the bytes used, the limits and the free disk. Reclaim is off until a category is enabled in Settings. To show what freeing space would delete, call `storage_status` with `action` `plan` and a `category`: it deletes nothing. Only after the user confirms, call `reclaim_storage`; a `storage_limit` error means items in use block it, so nothing was deleted.
7. In distributed mode, for the disk of a worker node, call `node_storage_status` with its `node_id`. Staged models are reclaimed by default; when a category is not available, tell the user the reason. Change limits with `set_node_storage_limits` and free space with `reclaim_node_storage`, each only after the user confirms.
8. For backups or paused writes, call `replication_status`. Use a dataset ID to check its recovery history. A reference still needs its original source. Ask for confirmation before calling `run_replication` with `sync` or `verify`. A queued operation can still fail. Check status again, report any failing dataset and leave protection enabled.
9. Do not call mutating tools in this skill without that confirmation.
