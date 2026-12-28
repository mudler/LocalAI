#!/usr/bin/env python3
"""Summarize benchmark measurements (JSON lines) as a Markdown table or JSON report.

usage: report.py <results.jsonl>... [--title TEXT] [--append FILE] [--drive-probe FILE] [--json]

One row per (device, arm, case, cold_status): the median over the repetitions, the
spread (min-max), relative variance %, decode stall attribution (fill/upload ms and
misses per token), and n. Schema 1 records without `cold_status` are preserved safely
(cold=False -> 'warm'; cold=True with read_bytes==0 -> 'unverified', else 'cold').
"""

import argparse
import json
import statistics
import sys


def fmt(vals, digits=1):
    vals = [v for v in vals if v is not None]
    if not vals:
        return "-"
    med = statistics.median(vals)
    if len(vals) == 1:
        return ("%." + str(digits) + "f") % med
    return ("%." + str(digits) + "f (%." + str(digits) + "f-%." + str(digits) + "f)") % (med, min(vals), max(vals))


def spread_pct(vals):
    vals = [v for v in vals if v is not None]
    if len(vals) < 2:
        return None
    med = statistics.median(vals)
    if med == 0:
        return None
    return round((max(vals) - min(vals)) / med * 100.0, 2)


def effective_cache_label(row):
    status = row.get("cold_status")
    if status in ("verified", "warm", "unverified"):
        if status == "verified":
            return "cold (verified)"
        if status == "unverified":
            return "unverified"
        return "warm"
    # Schema 1 fallback: never claim a zero-read cold run is verified
    if row.get("cold"):
        rb = row.get("read_bytes")
        if rb is not None and rb == 0:
            return "unverified"
        return "cold"
    return "warm"


def summarize_rows(rows, drive_probe=None):
    groups = {}
    for r in rows:
        if r.get("case") == "warmup":
            continue
        k = (r.get("device"), r.get("arm"), r.get("case"), effective_cache_label(r))
        groups.setdefault(k, []).append(r)

    order = {"short": 0, "story": 1, "doc6k": 2, "prefill4k": 3}
    cache_order = {"cold (verified)": 0, "cold": 1, "warm": 2, "unverified": 3}
    summary_rows = []
    for k in sorted(groups, key=lambda k: (str(k[0]), str(k[1]), order.get(k[2], 9), cache_order.get(k[3], 9), k[3])):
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
        fill = [r.get("fill_ms_per_tok") for r in ok if r.get("fill_ms_per_tok") is not None]
        upload = [r.get("upload_ms_per_tok") for r in ok if r.get("upload_ms_per_tok") is not None]
        misses = [r.get("misses_per_tok") for r in ok if r.get("misses_per_tok") is not None]
        shas = {r.get("output_sha256", "")[:8] for r in ok if r.get("output_sha256")}
        reasons = sorted({r.get("cold_reason") for r in g if r.get("cold_reason")})
        dec_spread = spread_pct(dec)

        summary_rows.append({
            "device": k[0],
            "arm": k[1],
            "case": k[2],
            "cache": k[3],
            "ok": len(ok),
            "total": len(g),
            "prompt_tokens": [r.get("prompt_tokens") for r in ok],
            "decode_tps": dec,
            "decode_spread_pct": dec_spread,
            "prefill_tps": pre,
            "ttft_s": ttft,
            "ssd_mbs": mbs,
            "mb_per_tok": mbt,
            "rss_gib": rss,
            "hit_rate": hit,
            "fill_ms_per_tok": fill,
            "upload_ms_per_tok": upload,
            "misses_per_tok": misses,
            "distinct_outputs": len(shas),
            "cold_reasons": reasons,
        })

    eq = []
    for case in sorted({k[2] for k in groups}, key=lambda c: order.get(c, 9)):
        by = {}
        for k, g in groups.items():
            if k[2] != case:
                continue
            shas = {r.get("output_sha256", "")[:8] for r in g if r.get("ok") and r.get("output_sha256")}
            if len(shas) == 1:
                by.setdefault(shas.pop(), []).append("%s/%s[%s]" % (k[0], k[1], k[3]))
        if by:
            eq.append("- %s: %s" % (case, "; ".join(" = ".join(sorted(v)) for v in by.values())))

    return {"rows": summary_rows, "exactness": eq, "drive_probe": drive_probe}


def render_markdown(summary):
    out = [
        "| Device | Arm | Case | Cache | n ok/all | Prompt tok | Decode tok/s | Spread % | Prefill tok/s | TTFT s | SSD MB/s | MB/token | Fill ms/tok | Upload ms/tok | Misses/tok | Peak RSS GiB | Hit rate % | Outputs |",
        "|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|",
    ]
    for r in summary["rows"]:
        sp = ("%.1f%%" % r["decode_spread_pct"]) if r["decode_spread_pct"] is not None else "-"
        outs = "same" if r["distinct_outputs"] == 1 else "%d distinct" % r["distinct_outputs"]
        out.append("| %s | %s | %s | %s | %d/%d | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |" % (
            r["device"], r["arm"], r["case"], r["cache"], r["ok"], r["total"],
            fmt(r["prompt_tokens"], 0), fmt(r["decode_tps"]), sp, fmt(r["prefill_tps"]),
            fmt(r["ttft_s"], 2), fmt(r["ssd_mbs"], 0), fmt(r["mb_per_tok"], 1),
            fmt(r["fill_ms_per_tok"], 2), fmt(r["upload_ms_per_tok"], 2), fmt(r["misses_per_tok"], 1),
            fmt(r["rss_gib"], 1), fmt(r["hit_rate"], 1), outs,
        ))
    table = "\n".join(out) + "\n"

    dp = summary.get("drive_probe")
    if dp and dp.get("profiles"):
        dp_lines = [
            "\nDrive probe (`O_DIRECT`, status=%s):\n" % dp.get("status", "unknown"),
            "| Profile | Pattern | BS | QD | BW MiB/s | IOPS | Mean lat us | p99 lat us |",
            "|---|---|---|---|---|---|---|---|",
        ]
        for name, p in dp["profiles"].items():
            if p.get("ok"):
                dp_lines.append("| %s | %s | %s | %s | %.1f | %.0f | %.1f | %.1f |" % (
                    name, p.get("rw", "-"), p.get("bs", "-"), p.get("iodepth", "-"),
                    p.get("bw_mib_s") or 0.0, p.get("iops") or 0.0,
                    p.get("lat_mean_us") or 0.0, p.get("lat_p99_us") or 0.0,
                ))
            else:
                dp_lines.append("| %s | %s | %s | %s | - | - | - | %s |" % (
                    name, p.get("rw", "-"), p.get("bs", "-"), p.get("iodepth", "-"), p.get("error", "skipped"),
                ))
        table += "\n".join(dp_lines) + "\n"

    unverified = [r for r in summary["rows"] if r["cache"] == "unverified"]
    if unverified:
        notes = []
        for r in unverified:
            reasons = ", ".join(r["cold_reasons"]) if r["cold_reasons"] else "unverified"
            notes.append("- %s/%s/%s: %s" % (r["device"], r["arm"], r["case"], reasons))
        table += "\nUnverified cold runs (excluded from verified cold comparisons):\n\n" + "\n".join(notes) + "\n"

    if summary["exactness"]:
        table += "\nSame output (greedy) across arms:\n\n" + "\n".join(summary["exactness"]) + "\n"
    return table


def main(argv=None):
    ap = argparse.ArgumentParser()
    ap.add_argument("files", nargs="+")
    ap.add_argument("--title")
    ap.add_argument("--append")
    ap.add_argument("--drive-probe", help="optional drive-probe.json produced by lib/drive_probe.py")
    ap.add_argument("--json", action="store_true", dest="as_json", help="emit machine-readable JSON summary")
    a = ap.parse_args(argv)

    rows = []
    for fn in a.files:
        with open(fn, encoding="utf-8") as f:
            for line in f:
                line = line.strip()
                if line:
                    rows.append(json.loads(line))

    dp = None
    if a.drive_probe:
        with open(a.drive_probe, encoding="utf-8") as f:
            dp = json.load(f)

    summary = summarize_rows(rows, drive_probe=dp)
    if a.as_json:
        json.dump(summary, sys.stdout, indent=2)
        sys.stdout.write("\n")
        return

    table = render_markdown(summary)
    if a.append:
        with open(a.append, "a", encoding="utf-8") as f:
            f.write("\n## %s\n\n" % (a.title or "results"))
            f.write(table)
    print(table)


if __name__ == "__main__":
    main()
