# MoE streaming parity benchmark

This benchmark measures MoE models whose experts do not fit in memory: plain
llama.cpp with mmap, llama.cpp with the MoE cache and its host tier
(`patches/0080`), later the LocalAI streaming engine, and Strata as the
reference. Every phase of the streaming work runs it with the same files,
prompts and memory budget, and adds its numbers to `results/RESULTS.md`.

Requirements: bash, `curl`, Python 3.8 or newer (standard library only). On
Linux, a memory cap needs `systemd-run` (as root or with `sudo -n`), a
writable cgroup v2, or enough memory for the balloon (see "Memory cap").

## Run

```sh
./run.sh devices/<device>.conf MODEL=/path/to/model-00001-of-0000N.gguf \
    LLAMA_BIN=/path/to/patched/bin LLAMA_BIN_BASE=/path/to/baseline/bin \
    OUT=/path/to/results
```

- `MODEL` is the first GGUF shard; the other shards must sit next to it.
- `LLAMA_BIN_BASE` holds a `llama-server` built without the streaming
  patches (the baseline). `LLAMA_BIN` holds one built with them.
- Any setting of the profile can be overridden the same way, for example
  `REPS=1 CASES=short N_PREDICT=16` for a smoke run, `ARMS="mmap hostcache"`,
  `COLD=1`, or `DRY_RUN=1` to print the commands only.
- A Strata arm needs `STRATA_CMD`: a command that starts Strata's
  OpenAI-compatible server, or LocalAI with the `strata` backend, on
  `$HOST:$PORT`. With LocalAI, also pass `BENCH_ARGS_strata=--model=<name>`
  and `READY_strata=/readyz`.

The run writes `<OUT>/<time>-<device>[-<label>]/`:

| File | Content |
|---|---|
| `setup.txt` | Profile, arms with their full command lines, host |
| `results.jsonl` | One JSON object per measurement (format below) |
| `summary.md` | The table of this run (medians, spread, n) |
| `logs/<arm>-r<rep>.log` | Server log of each repetition, with `.cmd` and the monitor's last sample (`.mon`) |
| `moe-cache-stats.txt` | The MoE cache counters llama.cpp prints when a context is freed |

To add a run to the shared results file:

```sh
python3 lib/report.py <run dir>/results.jsonl --title "P1 gb10 IQ3_XXS 24 GiB" \
    --append results/RESULTS.md
```

## Devices

| Profile | Box | Arms | Memory budget |
|---|---|---|---|
| `m4-16g.conf` | Apple M4, 16 GB, Metal | `mmap`, `hostcache`, `strata` (`mmapgpu` runs out of GPU memory) | none: the model is larger than the memory |
| `gb10.conf` | NVIDIA GB10, 128 GB unified | `mmap`, `mmapp0`, `hostcache` (+ `strata` with `mmap_experts`) | balloon, 24 GiB available, MoE cache 12 GiB device + 1 GiB host |
| `thor.conf` | NVIDIA Jetson Thor, 128 GB unified | as GB10 | as GB10 |
| `cpu.conf` | CPU only, 90 GB RAM | `cpummap`, `cpummapp0` | systemd scope, MemoryMax 24 GiB, no swap |
| `strix-smoke.conf` | AMD Strix Halo | `mmap`, `hostcache` | none; small model, one repetition |

The arms are defined in `devices/common.inc`:

| Arm | Build | Command (main flags) |
|---|---|---|
| `mmap` | baseline | `-ngl 99 --cpu-moe --no-repack --no-host`: experts on the CPU, read through mmap |
| `mmapgpu` | baseline | `-ngl 99 --no-repack`: every layer on the GPU backend |
| `mmapp0` | patched | as `mmap`: with the streaming options off it must equal `mmap` |
| `devcache` | patched | `--moe-cache-mib`: the upstream device tier only |
| `hostcache` | patched | `--moe-cache-mib` and `--moe-cache-host-mib` (0080) |
| `cpummap`, `cpummapp0` | baseline, patched | `-ngl 0 --no-repack` |
| `strata` | Strata | `$STRATA_CMD` |

## Protocol

Each repetition of an arm starts a fresh server, sends one warm-up request,
runs the cases, and stops the server. The arms run in a rotated order in each
repetition (5 by default), so no arm always runs first or last.

| Case | Prompt | Generated | Reported |
|---|---|---|---|
| `short` | a short question | `N_PREDICT` (200) | decode tok/s |
| `story` | a request for a long story | 200 | decode tok/s |
| `doc6k` | a generated document of about 6K tokens and a question | 200 | decode tok/s after the document, prefill tok/s, TTFT |
| `prefill4k` | a generated document of about 4K tokens | 1 | prefill tok/s, TTFT |

- Requests are greedy (`temperature` 0, `seed` 1) on `/v1/chat/completions`,
  streamed, with `ignore_eos` and `cache_prompt: false`. A server that ignores
  `ignore_eos` may stop early; the result has the token count it reported.
- Decode tok/s is the server's own number when it reports one
  (`timings.predicted_per_second` of llama-server), else the client's: tokens
  after the first over the time from the first to the last streamed chunk.
  Prefill tok/s is the server's `prompt_per_second`, else prompt tokens over
  TTFT. Both client and server numbers are in the JSON.
- The documents come from a fixed generator (`lib/bench.py`), so every run
  and every engine reads the same text. Their token count depends on the
  tokenizer; it is in the results (`prompt_tokens`).
- `COLD=1` drops the model files from the page cache before each server start
  (`posix_fadvise`, Linux only). Cold and warm runs are reported separately.
- Output equality: the table shows whether the outputs of an arm were the same
  in every repetition; compare `output_sha256` across arms for exactness
  (for example `mmap` against `mmapp0`).

## Metrics

| Field | Source |
|---|---|
| `decode_tps`, `server_decode_tps` | client stream timing, llama-server `timings` |
| `prefill_tps`, `server_prompt_tps`, `ttft_s` | client timing, llama-server `timings` |
| `read_bytes` | bytes the server process tree read from storage during the case (`/proc/<pid>/io`; on macOS, all disks, from `iostat`) |
| SSD MB/s, MB/token | `read_bytes` over the case's wall time or generated tokens |
| `rss_peak_bytes` | peak resident size of the server process tree so far |
| `hit_rate` | device-tier hit rate from the MoE cache counters, for the whole server run |
| `swap_used_bytes`, `mem_available_bytes` | `/proc/meminfo` after the case (Linux) |
| `memcap` | the cap that was in force |

## Memory cap

| Mode | How | Caps | Where |
|---|---|---|---|
| `systemd` | `systemd-run --scope -p MemoryMax=… -p MemorySwapMax=0` (with `sudo -n` when not root) | process memory and its page cache | Linux hosts with systemd |
| `cgroup` | a child cgroup with `memory.max` | the same | containers with a writable cgroup v2 |
| `balloon` | `lib/balloon.py` holds all but `MEMCAP_GIB` of the available memory, locked; it refuses to run unlocked unless `BALLOON_UNLOCKED_OK=1` | everything, GPU allocations included | unified-memory boxes; containers without a writable cgroup |
| `none` | - | - | machines smaller than the model |

On unified memory a cgroup does not cap GPU allocations, so use the balloon
and also cap the MoE cache tiers explicitly (`DEV_CACHE_MIB`,
`HOST_CACHE_MIB`). The balloon needs a memlock limit as large as what it
holds (or CAP_IPC_LOCK). An unlocked balloon is pushed to swap, and with the
model paging at the same time the host can stall: a Jetson Thor with swap
rebooted during the first unlocked run. The results record swap use after
each case.

## Results format

`results.jsonl`, one object per measurement, `schema` 2 (backward-compatible with
`schema` 1: later phases only add fields; they never rename or drop one).

| Field | Meaning |
|---|---|
| `schema`, `phase`, `run`, `label` | format version, phase (`p0`, `p1`, ...), run stamp, label |
| `device`, `arm`, `rep`, `case`, `cold`, `memcap` | what was measured |
| `cold_status`, `cold_reason`, `memcap_enforced` | verified cold-run classification (`verified`, `warm`, `unverified`), failure reason if unverified, whether a memory cap was actually enforced |
| `residency_before_bytes`, `residency_after_bytes` | model page-cache residency measured via `mincore(2)` before and after `posix_fadvise(DONTNEED)` (`lib/cold_verify.py`) |
| `ok`, `error` | the request succeeded, or why not |
| `prompt_tokens`, `completion_tokens`, `n_predict`, `chunks` | sizes |
| `ttft_s`, `wall_s`, `load_s` | times; `load_s` is server start to ready |
| `decode_tps`, `prefill_tps`, `server_decode_tps`, `server_prompt_tps` | speeds |
| `read_bytes`, `rss_peak_bytes`, `swap_used_bytes`, `mem_available_bytes`, `hit_rate` | resources |
| `host_hit_rate`, `fill_ms_per_tok`, `upload_ms_per_tok`, `stall_ms_per_tok`, `misses_per_tok` | decode stall attribution parsed from `llama_moe_cache:` logs (`lib/stall_log.py`) |
| `output_sha256`, `output_head` | the generated text's hash and first characters |

### Cold-decode rig options

- `COLD_MODES="cold warm"` alternates cold and warm repetitions A/B within one
  invocation of `run.sh`.
- `STRICT_COLD=1` fails fast if the capability probe (`lib/cold_verify.py probe`)
  shows the requested memory cap is not enforced on the host.
- `DRIVE_PROBE=1` runs `lib/drive_probe.py` (`fio` with `O_DIRECT` at `1M` QD32,
  `4k` QD1, and `1536k` QD1/QD4) against the model directory and writes
  `drive-probe.json`, which `lib/report.py --drive-probe` includes in `summary.md`.
- A requested cold run with zero observed storage reads, unverified page-cache
  eviction, or an unenforced cap is labelled `unverified` and kept separate from
  `cold (verified)` rows in `lib/report.py`.

Run the rig unit tests with:

```sh
python3 -m unittest discover -s tests -v
```

`results/RESULTS.md` collects the tables of every phase, newest last, each
under a heading with the phase, device, model and budget.
