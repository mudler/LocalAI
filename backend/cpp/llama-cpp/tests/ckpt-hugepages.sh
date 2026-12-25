#!/usr/bin/env bash
# Test the huge-page hint of the checkpoint copy: the replies must not depend on LLAMA_LOCALAI_CKPT_HUGEPAGES.
# Each prompt is sent, then sent again with a suffix, so the second request restores a context checkpoint
# on a model that keeps its state in checkpoints (recurrent or sliding window).
# The rule that decides when the hint is given has its own test, tests/ckpt-hugepages-policy.sh.
# Usage: bash tests/ckpt-hugepages.sh /path/to/llama-server /path/to/model.gguf [extra llama-server args]
set -euo pipefail

server=${1:?pass the path to llama-server}
model=${2:?pass the path to a model}
shift 2
extra=("$@")
port=${PORT:-18194}
work=$(mktemp -d)
pid=""
trap '[ -n "$pid" ] && kill "$pid" 2>/dev/null; wait 2>/dev/null; rm -rf "$work"' EXIT

run() { # $1 = switch value, $2 = output file
    LLAMA_LOCALAI_CKPT_HUGEPAGES=$1 "$server" -m "$model" --host 127.0.0.1 --port "$port" \
        -np 1 -c 16384 -b 1024 -ub 1024 --no-webui -s 1 "${extra[@]}" >"$work/server.$1.log" 2>&1 &
    pid=$!
    for _ in $(seq 600); do
        curl -sf "http://127.0.0.1:$port/health" >/dev/null && break
        kill -0 "$pid" 2>/dev/null || { tail -20 "$work/server.$1.log"; echo "server stopped"; exit 1; }
        sleep 1
    done
    : >"$2"
    for i in 1 2 3; do
        base=$(printf 'Section %s. %s' "$i" "$(printf 'The quick brown fox jumps over the lazy dog near the river bank. %.0s' $(seq $((i * 120))))")
        for suffix in "" " Now say one short sentence about the fox." " Now name three animals."; do
            body=$(printf '{"prompt":"%s%s","n_predict":32,"temperature":0,"seed":1,"cache_prompt":true}' "$base" "$suffix")
            curl -sf "http://127.0.0.1:$port/completion" -H 'Content-Type: application/json' -d "$body" \
                | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["content"]); print(d["timings"]["cache_n"])' >>"$2"
        done
    done
    kill "$pid"; wait "$pid" 2>/dev/null || true; pid=""
}

run 0 "$work/off.txt"
run 1 "$work/on.txt"
if cmp -s "$work/off.txt" "$work/on.txt"; then
    echo "ckpt-hugepages: replies and cache hits identical with the switch at 0 and 1 ($(wc -c <"$work/on.txt") bytes)"
else
    diff "$work/off.txt" "$work/on.txt" | head -20
    echo "ckpt-hugepages: replies differ" >&2
    exit 1
fi
