# SPDX-License-Identifier: MIT
"""Replay the progressive NemoChonk benchmark on a dedicated local llama-server."""

import hashlib
import json
import sys
import urllib.request
from pathlib import Path

DEPTHS = [2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 786432, 1048064]


def post(endpoint, **fields):
    req = urllib.request.Request(
        "http://127.0.0.1:18081/" + endpoint,
        data=json.dumps(fields).encode(),
        headers={"Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=21600) as response:
        return json.load(response)


def tokenize(text, special=False):
    return post("tokenize", content=text, add_special=special, parse_special=False)["tokens"]


def run():
    prefix = tokenize(
        "Archivio tecnico di misurazioni industriali. "
        "I record seguenti descrivono impianti, sensori e misurazioni.\n", True
    )
    question = tokenize(
        "\n\nSpiega in italiano come analizzeresti questi dati, "
        "descrivendo le tecniche di controllo statistico e le possibili "
        "anomalie dei sensori. Fornisci una risposta dettagliata.\n"
    )
    corpus = []
    states = ["regolare", "verifica", "manutenzione"]
    # Preserve the tokenizer boundaries of the original 1,000-record chunks.
    for start in range(0, 60000, 1000):
        corpus.extend(tokenize("".join(
            f"Record {i}: impianto {i%173}, sensore {(i*37)%997}, "
            f"temperatura {(i*17)%90}.{i%10} gradi, pressione {(i*23)%800} kPa, "
            f"velocita {(i*41)%3600} rpm, stato {states[i%3]}.\n"
            for i in range(start, start + 1000)
        )))
        if len(corpus) >= max(DEPTHS):
            break

    cursor = 0
    for depth in DEPTHS:
        count = depth - len(prefix) - len(question)
        prompt = prefix + corpus[cursor:cursor + count] + question
        if count < 0 or len(prompt) != depth:
            raise ValueError(f"Unexpected prompt length at {depth}")
        cursor += count
        result = post("completion", prompt=prompt, n_predict=128, temperature=0, seed=1234,
                      ignore_eos=True, cache_prompt=True, return_tokens=True, stream=False, id_slot=0)
        t = result["timings"]
        ids = result["tokens"]
        if t.get("draft_n", 0) <= 0:
            raise ValueError(f"No MTP drafts at {depth}")
        cache = t.get("cache_n", 0)
        if (result.get("truncated") or result["tokens_evaluated"] != depth or
                cache + t["prompt_n"] != depth or t["predicted_n"] != 128 or len(ids) != 128):
            raise ValueError(f"Incomplete run at {depth}")
        if cache != (0 if depth == DEPTHS[0] else len(prefix) - 1):
            raise ValueError(f"Unexpected cache reuse at {depth}: {cache}")
        yield dict(depth=depth, cache=cache, prompt=t["prompt_n"], generated_ids=ids,
                   prompt_sha256=hashlib.sha256(json.dumps(prompt).encode()).hexdigest(),
                   pp_s=t["prompt_ms"] / 1000, tg_tps=t["predicted_per_second"],
                   draft=t["draft_n"], accepted=t["draft_n_accepted"])
        prefix = prompt + ids


def compare(before, after):
    a, b = [json.loads(Path(path).read_text()) for path in (before, after)]
    for rows in (a, b):
        if [r["depth"] for r in rows] != DEPTHS:
            raise ValueError("Incomplete depth sweep")
        if any(r.get("draft", 0) <= 0 for r in rows):
            raise ValueError("Missing MTP drafts")
    for x, y in zip(a, b):
        if any(x[k] != y[k] for k in ("prompt_sha256", "cache", "generated_ids")):
            raise ValueError(f"Prompt, cache or output mismatch at {x['depth']}")
        print(f"{x['depth']:8d}  {x['tg_tps']:7.3f}  {y['tg_tps']:7.3f}  "
              f"{y['tg_tps']/x['tg_tps'] - 1:+.2%}")
    print("Cumulative prefill (s)", *(sum(r["pp_s"] for r in rows) for rows in (a, b)))


if __name__ == "__main__":
    if sys.argv[1:] == ["run"]:
        print(json.dumps(list(run()), indent=2))
    elif len(sys.argv) == 4 and sys.argv[1] == "compare":
        compare(*sys.argv[2:])
    else:
        sys.exit("Usage: nemochonk.py run | compare BEFORE.json AFTER.json")
