#!/usr/bin/env python3
"""Summarize benchmark measurements (JSON lines) as a Markdown table.

usage: report.py <results.jsonl>... [--title TEXT] [--append FILE]

One row per (device, arm, case, cold): the median over the repetitions, the
spread (min-max), and n. With --append the table is added to the end of FILE
under a "## TITLE" heading, so every phase adds its rows to the same file.
"""

import argparse
import json
import statistics


def fmt(vals, digits=1):
    vals = [v for v in vals if v is not None]
    if not vals:
        return "-"
    med = statistics.median(vals)
    if len(vals) == 1:
        return ("%." + str(digits) + "f") % med
    return ("%." + str(digits) + "f (%." + str(digits) + "f-%." + str(digits) + "f)") % (med, min(vals), max(vals))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("files", nargs="+")
    ap.add_argument("--title")
    ap.add_argument("--append")
    a = ap.parse_args()
    rows = []
    for fn in a.files:
        with open(fn) as f:
            for line in f:
                line = line.strip()
                if line:
                    rows.append(json.loads(line))
    groups = {}
    for r in rows:
        if r.get("case") == "warmup":
            continue
        k = (r.get("device"), r.get("arm"), r.get("case"), "cold" if r.get("cold") else "warm")
        groups.setdefault(k, []).append(r)
    order = {"short": 0, "story": 1, "doc6k": 2, "prefill4k": 3}
    out = ["| Device | Arm | Case | Cache | n ok/all | Prompt tok | Decode tok/s | Prefill tok/s | TTFT s | SSD MB/s | MB/token | Peak RSS GiB | Hit rate % | Outputs |",
           "|---|---|---|---|---|---|---|---|---|---|---|---|---|---|"]
    for k in sorted(groups, key=lambda k: (str(k[0]), str(k[1]), order.get(k[2], 9), k[3])):
        g = groups[k]
        ok = [r for r in g if r.get("ok")]
        dec = [r.get("server_decode_tps") or r.get("decode_tps") for r in ok] if k[2] != "prefill4k" else []
        pre = [r.get("server_prompt_tps") or r.get("prefill_tps") for r in ok] if k[2] in ("prefill4k", "doc6k") else []
        ttft = [r.get("ttft_s") for r in ok] if k[2] in ("prefill4k", "doc6k") else []
        mbs = [r["read_bytes"] / r["wall_s"] / 1e6 for r in ok if r.get("read_bytes") is not None and r.get("wall_s")]
        mbt = [r["read_bytes"] / 1e6 / r["completion_tokens"] for r in ok
               if r.get("read_bytes") is not None and r.get("completion_tokens") and k[2] != "prefill4k"]
        rss = [r["rss_peak_bytes"] / 2**30 for r in ok if r.get("rss_peak_bytes")]
        hit = [r.get("hit_rate") for r in ok]
        shas = {r.get("output_sha256", "")[:8] for r in ok}
        out.append("| %s | %s | %s | %s | %d/%d | %s | %s | %s | %s | %s | %s | %s | %s | %s |" % (
            k[0], k[1], k[2], k[3], len(ok), len(g), fmt([r.get("prompt_tokens") for r in ok], 0), fmt(dec), fmt(pre), fmt(ttft, 2), fmt(mbs, 0), fmt(mbt, 0),
            fmt(rss, 1), fmt(hit, 1), "%d distinct" % len(shas) if len(shas) != 1 else "same"))
    # exactness across arms: which arms produced the same text for each case
    eq = []
    for case in sorted({k[2] for k in groups}, key=lambda c: order.get(c, 9)):
        by = {}
        for k, g in groups.items():
            if k[2] != case:
                continue
            shas = {r.get("output_sha256", "")[:8] for r in g if r.get("ok")}
            if len(shas) == 1:
                by.setdefault(shas.pop(), []).append("%s/%s" % (k[0], k[1]))
        if by:
            eq.append("- %s: %s" % (case, "; ".join(" = ".join(sorted(v)) for v in by.values())))
    table = "\n".join(out) + "\n"
    if eq:
        table += "\nSame output (greedy) across arms:\n\n" + "\n".join(eq) + "\n"
    if a.append:
        with open(a.append, "a") as f:
            f.write("\n## %s\n\n" % (a.title or "results"))
            f.write(table)
    print(table)


if __name__ == "__main__":
    main()
