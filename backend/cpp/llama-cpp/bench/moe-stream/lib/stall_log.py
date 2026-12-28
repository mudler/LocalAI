#!/usr/bin/env python3
"""Parse MoE cache & decode stall telemetry from llama-server logs.

Standard library only, Python 3.8 or newer.

Supports:
  1. Existing 0080-moe-cache-disk-host.patch summary lines:
       llama_moe_cache: ... hit rate = 91.80%
       llama_moe_cache: device misses: host hits = ..., host misses = ..., fallback experts = ...,
                        host hit rate = ...%; disk: reads = ..., read = ... MiB
  2. Per-token or aggregate decode stall lines (emitted when LLAMA_LOCALAI_MOE_STREAM_LOG=1):
       llama_moe_cache: decode stall: tokens = 200, misses = 7400, fill_ms = 5800.00, upload_ms = 900.00
       llama_moe_cache: decode span: stage=fill start_us=1000 end_us=1500
       llama_moe_cache: decode span: stage=upload start_us=1300 end_us=1700

When timestamped spans are present, combined wall stall time is computed from the union
of merged intervals rather than summing parallel stages.
"""

import argparse
import json
import re
import sys

RE_DEV_HIT = re.compile(r"llama_moe_cache:.*?hit rate\s*=\s*([0-9.]+)%")
RE_HOST_STATS = re.compile(
    r"llama_moe_cache:\s*device misses:\s*"
    r"host hits\s*=\s*(\d+),\s*host misses\s*=\s*(\d+),\s*"
    r"fallback experts\s*=\s*(\d+),\s*host hit rate\s*=\s*([0-9.]+)%;\s*"
    r"disk:\s*reads\s*=\s*(\d+),\s*read\s*=\s*([0-9.]+)\s*MiB"
)
RE_DECODE_STALL = re.compile(
    r"llama_moe_cache:\s*decode stall:\s*(.+)$"
)
RE_KV_NUM = re.compile(r"([a-zA-Z0-9_]+)\s*=\s*([0-9]+(?:\.[0-9]+)?)")
RE_SPAN = re.compile(
    r"llama_moe_cache:\s*decode span:\s*stage=(\w+)\s+start_us=(\d+)\s+end_us=(\d+)"
)


def merge_interval_duration_us(intervals):
    """Return total duration of the union of [start, end] intervals (overlap-aware)."""
    valid = sorted((s, e) for s, e in intervals if e > s)
    if not valid:
        return 0
    total = 0
    cur_s, cur_e = valid[0]
    for s, e in valid[1:]:
        if s <= cur_e:
            if e > cur_e:
                cur_e = e
        else:
            total += cur_e - cur_s
            cur_s, cur_e = s, e
    total += cur_e - cur_s
    return total


def parse_log_text(text, completion_tokens=None):
    """Parse MoE cache counters and decode stall attribution from server log text."""
    out = {}
    fill_ms_total = 0.0
    upload_ms_total = 0.0
    stall_misses_total = 0
    stall_tokens_total = 0
    has_stall_agg = False

    spans_by_stage = {}
    all_spans = []

    for line in text.splitlines():
        m_host = RE_HOST_STATS.search(line)
        if m_host:
            out["host_hits"] = int(m_host.group(1))
            out["host_misses"] = int(m_host.group(2))
            out["fallback_experts"] = int(m_host.group(3))
            out["host_hit_rate"] = float(m_host.group(4))
            out["disk_reads"] = int(m_host.group(5))
            out["disk_read_mib"] = float(m_host.group(6))
            continue

        m_hit = RE_DEV_HIT.search(line)
        if m_hit and "device misses:" not in line:
            out["hit_rate"] = float(m_hit.group(1))

        m_stall = RE_DECODE_STALL.search(line)
        if m_stall:
            kvs = {k: float(v) for k, v in RE_KV_NUM.findall(m_stall.group(1))}
            if kvs:
                has_stall_agg = True
                fill_ms_total += kvs.get("fill_ms", 0.0)
                upload_ms_total += kvs.get("upload_ms", 0.0)
                stall_misses_total += int(kvs.get("misses", 0))
                stall_tokens_total += int(kvs.get("tokens", 0))
            continue

        m_span = RE_SPAN.search(line)
        if m_span:
            stage = m_span.group(1)
            s_us = int(m_span.group(2))
            e_us = int(m_span.group(3))
            if e_us > s_us:
                spans_by_stage.setdefault(stage, []).append((s_us, e_us))
                all_spans.append((s_us, e_us))

    tokens = completion_tokens or stall_tokens_total or None

    if all_spans:
        fill_us = merge_interval_duration_us(spans_by_stage.get("fill", []))
        upload_us = merge_interval_duration_us(spans_by_stage.get("upload", []))
        union_us = merge_interval_duration_us(all_spans)
        overlap_us = max(0, (fill_us + upload_us) - union_us)
        out["fill_ms"] = round(fill_us / 1000.0, 3)
        out["upload_ms"] = round(upload_us / 1000.0, 3)
        out["stall_ms"] = round(union_us / 1000.0, 3)
        out["overlap_ms"] = round(overlap_us / 1000.0, 3)
    elif has_stall_agg:
        out["fill_ms"] = round(fill_ms_total, 3)
        out["upload_ms"] = round(upload_ms_total, 3)
        out["stall_misses"] = stall_misses_total

    if tokens and tokens > 0:
        if "fill_ms" in out:
            out["fill_ms_per_tok"] = round(out["fill_ms"] / tokens, 3)
        if "upload_ms" in out:
            out["upload_ms_per_tok"] = round(out["upload_ms"] / tokens, 3)
        if "stall_ms" in out:
            out["stall_ms_per_tok"] = round(out["stall_ms"] / tokens, 3)
        misses = out.get("stall_misses")
        if misses is None and "host_misses" in out:
            misses = out["host_misses"] + out.get("host_hits", 0)
        if misses is not None:
            out["misses_per_tok"] = round(misses / tokens, 2)
        if "disk_read_mib" in out:
            out["disk_mib_per_tok"] = round(out["disk_read_mib"] / tokens, 2)

    return out


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("log_file", help="server log file to parse")
    ap.add_argument("--tokens", type=int, default=None, help="completion tokens for per-token metrics")
    args = ap.parse_args(argv)
    with open(args.log_file, "r", encoding="utf-8", errors="replace") as f:
        res = parse_log_text(f.read(), completion_tokens=args.tokens)
    json.dump(res, sys.stdout)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
