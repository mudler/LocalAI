# Prompt cache sizing, prompt cache profiles and behavior profiles: design

Status: implemented on `feat/prompt-cache-profiles`.

## Problem

The llama.cpp backend keeps finished prompts in a RAM prompt cache
(`cache_ram`) and writes them to the disk tier through a write queue. The
queue was a quarter of the RAM cache, between 256 MiB and 2 GiB. One saved
state of a hybrid 35B-class model with a q8_0 KV cache and a chat of 13k to
40k tokens is 500 MiB to 1.25 GiB. With the `cache_ram:4096` that the stream
setups of the model editor write on unified memory, the queue is 1 GiB: a
1.25 GiB state never fits and is always dropped, and the RAM cache evicts an
entry about every minute. Prefix matching is correct; the sizes are wrong.

## Layer 1: sizing in the backend

- **Write queue.** `queue_limit(cache)` is `max(cache / 2, min(cache, 3 GiB))`,
  at least 256 MiB, and 4 GiB for a cache without a limit. A state is never
  larger than the RAM cache, so up to a 3 GiB cache the queue takes any state;
  from a 2.5 GiB cache up it takes a 1.25 GiB state twice. There is no fixed
  ceiling: the queue scales with the cache.
- **Automatic RAM cache.** When the model file sets no `cache_ram` (neither the
  option nor `--cache-ram` in the passthrough flags), the backend sizes the
  cache after the model is loaded, from the free host memory (MemAvailable,
  limited by the cgroup) and the memory kind of the load:
  `spare = free - max(4 GiB, total / 8)`; the cache and its queue (as large
  again at most) take a share of `spare`: a quarter on unified memory and
  without a GPU (the pool also holds the model and other models), a third on a
  discrete GPU (host RAM is not where the model lives). The result is between
  256 MiB and 8192 MiB, llama.cpp's own default, so Automatic never asks for
  more than before and the load-time fit estimates (which assume 8192 MiB)
  stay on the safe side. Unknown free memory (no `/proc/meminfo`) keeps
  8192 MiB.
- `cache_ram:N` in a model file always wins, and `cache_ram:0` still turns the
  cache off. A decision model keeps its cache off.
- The size is applied by a small patch (a public setter on the server context
  that also resizes the write queue), called once after the load and before the
  first request. The backend reports the size it used in
  `engine_defaults.prompt_cache` (`ram_mib`, `queue_mib`, `set_by`: `auto` or
  `model`).

## Layer 2: the Prompt cache set

A new profile set, `promptCache`, beside Concurrency in the llama.cpp quick
setup: **Off** (`cache_ram:0`), **Automatic** (unsets `cache_ram`, the default)
and **Large** (`cache_ram:16384`, offered from 64 GB of unified or system
memory; on a discrete GPU it is in system memory). Same look, Custom fallback
and memory-kind logic as the other sets. The stream setups no longer write
`cache_ram:4096`: the prompt cache set owns `cache_ram`, so the sets touch
different settings, and Automatic now bounds the cache by the free memory.

The memory figure of each choice is the change of the RAM cache size. The size
of Automatic is the one the loaded model reports; before the model is loaded
it is unknown and Automatic shows no figure.

## Layer 3: Behavior profiles

A choice above the sets, so a person picks by intent. A behavior names one
profile of some sets (`picks`: set id to profile id, speed rows as
`speed:<row>` to a level) and optionally a long context:

| Behavior | Batch | Concurrency | Prompt cache | Speed rows | Context |
|---|---|---|---|---|---|
| Balanced | Balanced | Default | Automatic | prompts, replies Automatic | not changed |
| Speedy | Balanced | Default | Automatic | prompts, replies Maximum | not changed |
| Long contexts | Long prompts | Default | Large | Automatic | the model's trained context, at most 131072 |
| Many chats | Balanced | 8 streams | Large | Automatic | not changed |

Picking a behavior applies each pick with the profile rules of its set (so a
switch removes only what a profile wrote) and writes the context; a behavior
without a context removes a context that a held behavior wrote. It shows the
memory change of the composed values (the estimate plus the prompt cache
change), and it is refused when one of its picks is refused. It opens on its
name when every pick holds, else on Custom. The schema validates that each
pick names a profile of its set. Rows that do not apply to the model are
skipped in both writing and reading.

## After review

- With paged serving the automatic size is at least the KV cache of the
  contexts, up to 8192 MiB, so the RAM stash of preempted slots (capped by
  cache_ram) keeps the room it had.
- The free memory takes off the host weights of a mapped, not locked load and
  follows every cgroup v2 level; the memory kind comes from where the weights
  are, not from n_gpu_layers.
- The context checkpoints keep their 8 GiB budget without cache_ram: they are
  set before the load.
- Large needs 64 GiB of system memory on every kind (min_host_memory on a
  discrete GPU).
- Long contexts waits, and is not shown as held, until the trained context is
  known. Before a load reports its size, Automatic counts as 8192 MiB in the
  memory figures, marked approximate.

## Not decided here

- The share and floor of Automatic are conservative guesses, not measurements.
- macOS and Windows have no MemAvailable reading: Automatic keeps 8192 MiB.
