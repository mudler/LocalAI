#!/bin/bash
# MoE streaming parity benchmark: one command per device.
#
#   run.sh <device profile> [KEY=VALUE ...]
#
# The profile (devices/*.conf) names the arms, the cases, the memory cap and
# the repetitions. KEY=VALUE arguments set the paths the profile needs (MODEL,
# LLAMA_BIN, ...) or override any of its settings. See README.md.
set -uo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
PROFILE=${1:?usage: run.sh <device profile> [KEY=VALUE ...]}
shift

# defaults, overridden by the profile and then by the command line
REPS=5
CASES="short story doc6k prefill4k"
N_PREDICT=200
COLD=0
MEMCAP_MODE=none        # none | systemd | cgroup | balloon
MEMCAP_GIB=0
PORT=18080
HOST=127.0.0.1
LOAD_TIMEOUT=1800
WORDS_PER_TOKEN=0.83
OUT=${OUT:-$PWD/moe-stream-results}
LABEL=""
PHASE=p0
ARMS=""
DRY_RUN=0
PYTHON=${PYTHON:-python3}

# shellcheck disable=SC1090
source "$PROFILE"
for kv in "$@"; do
  case $kv in
    *=*) export "${kv%%=*}=${kv#*=}"; eval "${kv%%=*}=\"\${kv#*=}\"" ;;
    *) echo "run.sh: not KEY=VALUE: $kv" >&2; exit 2 ;;
  esac
done
for v in ${REQUIRED:-}; do
  [ -n "${!v:-}" ] || { echo "run.sh: $PROFILE needs $v=..." >&2; exit 2; }
done
[ -n "$ARMS" ] || { echo "run.sh: no ARMS in $PROFILE" >&2; exit 2; }

DEVICE=${DEVICE:-$(basename "$PROFILE" .conf)}
STAMP=$(date -u +%Y%m%dT%H%M%SZ)
RUN_DIR=$OUT/$STAMP-$DEVICE${LABEL:+-$LABEL}
mkdir -p "$RUN_DIR/logs"
RESULTS=$RUN_DIR/results.jsonl
log() { echo "$(date -u +%FT%TZ) $*" | tee -a "$RUN_DIR/run.log"; }

# --- memory cap -------------------------------------------------------------
CAP_PREFIX=()
CAP_EFFECTIVE=none
BALLOON_PID=""
CG_DIR=""
setup_memcap() {
  case $MEMCAP_MODE in
    none) return ;;
    systemd)
      local sudo=""
      [ "$(id -u)" = 0 ] || sudo="sudo -n"
      if $sudo systemd-run --scope --quiet -p MemoryMax=1G true 2>/dev/null; then
        CAP_PREFIX=($sudo systemd-run --scope --quiet -p "MemoryMax=${MEMCAP_GIB}G" -p MemorySwapMax=0)
        [ -n "$sudo" ] && CAP_PREFIX+=(--uid="$(id -u)" --gid="$(id -g)" --setenv=HOME="$HOME")
        CAP_EFFECTIVE="systemd MemoryMax=${MEMCAP_GIB}G MemorySwapMax=0"
      else
        log "memcap: systemd-run --scope is not available"; exit 3
      fi ;;
    cgroup)
      local base
      base=/sys/fs/cgroup$(awk -F: '$1=="0"{print $3}' /proc/self/cgroup)
      CG_DIR=$base/moe-bench-$$
      if mkdir "$CG_DIR" 2>/dev/null && echo "$((MEMCAP_GIB * 1024 * 1024 * 1024))" > "$CG_DIR/memory.max" 2>/dev/null; then
        echo 0 > "$CG_DIR/memory.swap.max" 2>/dev/null || true
        CAP_EFFECTIVE="cgroup memory.max=${MEMCAP_GIB}G"
      else
        rmdir "$CG_DIR" 2>/dev/null; CG_DIR=""
        log "memcap: cannot create a cgroup with memory.max under $base"; exit 3
      fi ;;
    balloon)
      "$PYTHON" "$HERE/lib/balloon.py" "$MEMCAP_GIB" "$RUN_DIR/balloon.json" &
      BALLOON_PID=$!
      for _ in $(seq 600); do [ -f "$RUN_DIR/balloon.json" ] && break; sleep 1; done
      [ -f "$RUN_DIR/balloon.json" ] || { log "memcap: balloon did not start"; exit 3; }
      CAP_EFFECTIVE="balloon keep=${MEMCAP_GIB}G $(cat "$RUN_DIR/balloon.json")" ;;
    *) log "memcap: unknown MEMCAP_MODE $MEMCAP_MODE"; exit 2 ;;
  esac
}
cleanup() {
  stop_server
  [ -n "$BALLOON_PID" ] && kill "$BALLOON_PID" 2>/dev/null
  [ -n "$CG_DIR" ] && rmdir "$CG_DIR" 2>/dev/null
  true
}
trap cleanup EXIT
trap 'exit 143' INT TERM

# --- server lifecycle ---------------------------------------------------------
# expand <variable name>: the value of the variable with the variables inside it expanded
expand() { local n=$1; local v=${!n:-}; eval "echo \"$v\""; }
SERVER_PID=""
MON_PID=""
start_server() { # start_server <arm> <log>
  local arm=$1 slog=$2 cmd envs
  cmd=$(expand "ARM_$arm")
  envs=$(expand "ENV_$arm")
  echo "$cmd" > "$slog.cmd"
  if [ -n "$CG_DIR" ]; then
    env $envs bash -c "echo \$\$ > '$CG_DIR/cgroup.procs' && exec $cmd" > "$slog" 2>&1 &
  else
    env $envs ${CAP_PREFIX[@]+"${CAP_PREFIX[@]}"} bash -c "exec $cmd" > "$slog" 2>&1 &
  fi
  SERVER_PID=$!
  "$PYTHON" "$HERE/lib/monitor.py" "$SERVER_PID" "$slog.mon" 0.5 &
  MON_PID=$!
}
stop_server() {
  [ -n "$SERVER_PID" ] || return 0
  kill "$SERVER_PID" 2>/dev/null
  for _ in $(seq 60); do kill -0 "$SERVER_PID" 2>/dev/null || break; sleep 0.5; done
  kill -9 "$SERVER_PID" 2>/dev/null
  wait "$SERVER_PID" 2>/dev/null
  [ -n "$MON_PID" ] && { kill "$MON_PID" 2>/dev/null; wait "$MON_PID" 2>/dev/null; }
  SERVER_PID=""; MON_PID=""
}
wait_ready() { # wait_ready <arm> -> 0 when the server answers
  local path t0
  path=$(eval "echo \"\${READY_$1:-/v1/models}\"")
  t0=$(date +%s)
  while [ $(( $(date +%s) - t0 )) -lt "$LOAD_TIMEOUT" ]; do
    kill -0 "$SERVER_PID" 2>/dev/null || return 1
    curl -sf "http://$HOST:$PORT$path" >/dev/null 2>&1 && return 0
    sleep 1
  done
  return 1
}
mon_get() { # mon_get <state file> <key>
  "$PYTHON" -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2], 0))' "$1" "$2" 2>/dev/null || echo 0
}

# --- one repetition of one arm --------------------------------------------------
run_arm() { # run_arm <rep> <arm>
  local rep=$1 arm=$2 slog t0 ready_s endpoint bargs
  slog=$RUN_DIR/logs/$arm-r$rep.log
  if [ "$COLD" = 1 ]; then
    "$PYTHON" "$HERE/lib/dropcache.py" ${MODEL_FILES:-$MODEL} >> "$RUN_DIR/run.log" 2>&1
  fi
  t0=$("$PYTHON" -c "import time; print(time.time())")
  start_server "$arm" "$slog"
  if ! wait_ready "$arm"; then
    log "rep $rep arm $arm: server did not become ready (see $slog)"
    echo "{\"device\":\"$DEVICE\",\"arm\":\"$arm\",\"rep\":$rep,\"case\":\"load\",\"ok\":false,\"phase\":\"$PHASE\"}" >> "$RESULTS"
    stop_server; return
  fi
  ready_s=$("$PYTHON" -c "import time,sys; print(round(time.time()-float(sys.argv[1]),1))" "$t0")
  endpoint=$(eval "echo \"\${ENDPOINT_$arm:-chat}\"")
  bargs=$(expand "BENCH_ARGS_$arm")
  "$PYTHON" "$HERE/lib/bench.py" --url "http://$HOST:$PORT" --case warmup --endpoint "$endpoint" $bargs > /dev/null
  for c in $CASES; do
    local r0 r1 peak line
    r0=$(mon_get "$slog.mon" read_bytes)
    line=$("$PYTHON" "$HERE/lib/bench.py" --url "http://$HOST:$PORT" --case "$c" --endpoint "$endpoint" \
      --n-predict "$N_PREDICT" --words-per-token "$WORDS_PER_TOKEN" --ignore-eos --no-cache-prompt $bargs)
    sleep 0.6
    r1=$(mon_get "$slog.mon" read_bytes)
    peak=$(mon_get "$slog.mon" rss_peak_bytes)
    "$PYTHON" - "$line" <<EOF >> "$RESULTS"
import json, sys
r = json.loads(sys.argv[1])
try:
    mi = {l.split(":")[0]: int(l.split()[1]) * 1024 for l in open("/proc/meminfo")}
    r["swap_used_bytes"] = mi["SwapTotal"] - mi["SwapFree"]
    r["mem_available_bytes"] = mi["MemAvailable"]
except (OSError, KeyError, ValueError, IndexError):
    pass
r.update({"schema": 1, "phase": "$PHASE", "device": "$DEVICE", "label": "$LABEL", "arm": "$arm", "rep": $rep,
          "cold": $COLD == 1, "load_s": $ready_s, "read_bytes": $r1 - $r0, "rss_peak_bytes": $peak,
          "memcap": """$CAP_EFFECTIVE""", "run": "$STAMP"})
print(json.dumps(r))
EOF
    log "rep $rep arm $arm case $c: $(tail -1 "$RESULTS" | "$PYTHON" -c 'import json,sys; r=json.load(sys.stdin); print({k: (round(v,2) if isinstance(v,float) else v) for k,v in r.items() if k in ("ok","decode_tps","server_decode_tps","prefill_tps","server_prompt_tps","ttft_s","completion_tokens","read_bytes","error")})')"
  done
  stop_server
  # MoE cache counters, printed by llama.cpp when the context is freed
  local hit
  hit=$(grep -Eo 'hit rate = [0-9.]+%' "$slog" | head -1 | grep -Eo '[0-9.]+' || true)
  if [ -n "$hit" ]; then
    "$PYTHON" - "$RESULTS" "$arm" "$rep" "$hit" <<'EOF'
import json, sys
fn, arm, rep, hit = sys.argv[1], sys.argv[2], int(sys.argv[3]), float(sys.argv[4])
rows = [json.loads(l) for l in open(fn) if l.strip()]
for r in rows:
    if r.get("arm") == arm and r.get("rep") == rep and "hit_rate" not in r:
        r["hit_rate"] = hit
open(fn, "w").write("".join(json.dumps(r) + "\n" for r in rows))
EOF
  fi
  grep -E 'llama_moe_cache: ' "$slog" | tail -5 >> "$RUN_DIR/moe-cache-stats.txt" 2>/dev/null || true
}

# --- main -----------------------------------------------------------------------
{
  echo "profile: $PROFILE"; echo "device: $DEVICE"; echo "arms: $ARMS"; echo "cases: $CASES"
  echo "reps: $REPS  n_predict: $N_PREDICT  cold: $COLD  memcap: $MEMCAP_MODE $MEMCAP_GIB GiB"
  uname -a; date -u
  for a in $ARMS; do echo "arm $a: $(expand "ARM_$a")"; done
} > "$RUN_DIR/setup.txt"
cat "$RUN_DIR/setup.txt"
[ "$DRY_RUN" = 1 ] && exit 0
setup_memcap
log "memcap: $CAP_EFFECTIVE"

read -r -a ARR <<< "$ARMS"
N=${#ARR[@]}
for rep in $(seq 1 "$REPS"); do
  # rotate the arm order every repetition so no arm always runs first
  for i in $(seq 0 $((N - 1))); do
    arm=${ARR[$(( (i + rep - 1) % N ))]}
    log "rep $rep/$REPS arm $arm"
    run_arm "$rep" "$arm"
  done
done

"$PYTHON" "$HERE/lib/report.py" "$RESULTS" --title "$PHASE $DEVICE${LABEL:+ $LABEL} $STAMP" > "$RUN_DIR/summary.md"
cat "$RUN_DIR/summary.md"
log "done: $RUN_DIR"
