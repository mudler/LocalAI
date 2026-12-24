#!/usr/bin/env bash
# Test the idle prompt save: the replies must not depend on LLAMA_LOCALAI_IDLE_SAVE.
# Usage: bash tests/idle-save.sh /path/to/llama-server /path/to/model.gguf [extra llama-server args]
set -euo pipefail

server=${1:?pass the path to llama-server}
model=${2:?pass the path to a model}
shift 2
extra=("$@")
port=${PORT:-18193}
work=$(mktemp -d)
pid=""
trap '[ -n "$pid" ] && kill "$pid" 2>/dev/null; wait 2>/dev/null; rm -rf "$work"' EXIT

run() { # $1 = switch value, $2 = output file
    LLAMA_LOCALAI_IDLE_SAVE=$1 "$server" -m "$model" --host 127.0.0.1 --port "$port" -np 1 -c 8192 \
        --no-webui -s 1 "${extra[@]}" >"$work/server.$1.log" 2>&1 &
    pid=$!
    for _ in $(seq 600); do
        curl -sf "http://127.0.0.1:$port/health" >/dev/null && break
        kill -0 "$pid" 2>/dev/null || { tail -20 "$work/server.$1.log"; echo "server stopped"; exit 1; }
        sleep 1
    done
    # six different prompts, each sent twice: the second one hits the prompt cache
    : >"$2"
    for round in 1 2; do
        for i in 1 2 3 4 5 6; do
            body=$(printf '{"prompt":"Item %s of the list. %s","n_predict":48,"temperature":0,"seed":1,"cache_prompt":true}' \
                "$i" "$(printf 'The quick brown fox jumps over the lazy dog. %.0s' $(seq $((i * 10))))")
            curl -sf "http://127.0.0.1:$port/completion" -H 'Content-Type: application/json' -d "$body" \
                | python3 -c 'import json,sys; print(json.load(sys.stdin)["content"])' >>"$2"
        done
    done
    kill "$pid"; wait "$pid" 2>/dev/null || true; pid=""
}

run 0 "$work/off.txt"
run 1 "$work/on.txt"
if cmp -s "$work/off.txt" "$work/on.txt"; then
    echo "idle-save: replies identical with the switch at 0 and 1 ($(wc -c <"$work/on.txt") bytes)"
else
    diff "$work/off.txt" "$work/on.txt" | head -20
    echo "idle-save: replies differ" >&2
    exit 1
fi
