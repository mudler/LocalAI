#!/usr/bin/env python3
"""Drive ceiling probe for MoE cold-decode benchmarks (fio with O_DIRECT).

Standard library only, Python 3.8 or newer.

Profiles match LocalAI#13944:
  - seq_1m_qd32:     1 MiB sequential read, queue depth 32 (bandwidth ceiling)
  - rand_4k_qd1:     4 KiB random read, queue depth 1 (latency floor)
  - rand_1536k_qd1:  1.5 MiB random read, queue depth 1 (single-expert sync read)
  - rand_1536k_qd4:  1.5 MiB random read, queue depth 4 (pipelined expert reads)
"""

import argparse
import json
import os
import platform
import shutil
import subprocess
import sys

PROFILES = (
    {"name": "seq_1m_qd32", "rw": "read", "bs": "1M", "iodepth": 32},
    {"name": "rand_4k_qd1", "rw": "randread", "bs": "4k", "iodepth": 1},
    {"name": "rand_1536k_qd1", "rw": "randread", "bs": "1536k", "iodepth": 1},
    {"name": "rand_1536k_qd4", "rw": "randread", "bs": "1536k", "iodepth": 4},
)


def default_ioengine():
    if platform.system() == "Linux":
        return "io_uring"
    return "posixaio"


def build_fio_command(profile, filename, size="2G", runtime=10, ioengine=None, direct=True):
    eng = ioengine or default_ioengine()
    return [
        "fio",
        f"--name={profile['name']}",
        f"--filename={filename}",
        f"--rw={profile['rw']}",
        f"--bs={profile['bs']}",
        f"--iodepth={profile['iodepth']}",
        f"--ioengine={eng}",
        f"--direct={1 if direct else 0}",
        f"--size={size}",
        f"--runtime={runtime}",
        "--time_based",
        "--numjobs=1",
        "--group_reporting",
        "--output-format=json",
    ]


def parse_fio_json(payload):
    """Extract read bandwidth (MiB/s), IOPS, and latency (us) from fio JSON output."""
    data = json.loads(payload) if isinstance(payload, str) else payload
    jobs = data.get("jobs") or []
    if not jobs:
        raise ValueError("fio output contains no jobs")
    read = jobs[0].get("read") or {}
    bw_bytes = read.get("bw_bytes")
    if bw_bytes is None and read.get("bw") is not None:
        bw_bytes = float(read["bw"]) * 1024.0
    bw_mib_s = (float(bw_bytes) / (1024.0 * 1024.0)) if bw_bytes is not None else None

    clat = read.get("clat_ns") or read.get("lat_ns") or {}
    mean_ns = clat.get("mean")
    pct = clat.get("percentile") or {}
    p99_ns = pct.get("99.000000") or pct.get("99.00")

    return {
        "bw_mib_s": round(bw_mib_s, 2) if bw_mib_s is not None else None,
        "iops": round(float(read["iops"]), 2) if read.get("iops") is not None else None,
        "lat_mean_us": round(float(mean_ns) / 1000.0, 2) if mean_ns is not None else None,
        "lat_p99_us": round(float(p99_ns) / 1000.0, 2) if p99_ns is not None else None,
    }


def run_probe(target_dir, size="2G", runtime=10, ioengine=None, dry_run=False, runner=None):
    """Run all 4 fio O_DIRECT profiles against a temporary file in target_dir."""
    fio_bin = shutil.which("fio")
    probe_file = os.path.join(target_dir, f".moe-drive-probe-{os.getpid()}.bin")
    engines = [ioengine] if ioengine else ([default_ioengine(), "libaio", "psync"] if platform.system() == "Linux" else [default_ioengine()])

    result = {
        "schema": 1,
        "target_dir": target_dir,
        "size": size,
        "runtime_s": runtime,
        "direct": True,
        "status": "ok",
        "profiles": {},
    }

    if dry_run:
        result["status"] = "dry_run"
        for prof in PROFILES:
            result["profiles"][prof["name"]] = {
                "rw": prof["rw"],
                "bs": prof["bs"],
                "iodepth": prof["iodepth"],
                "cmd": build_fio_command(prof, probe_file, size=size, runtime=runtime, ioengine=engines[0]),
            }
        return result

    if runner is None and not fio_bin:
        result["status"] = "unavailable"
        result["reason"] = "fio_not_found"
        return result

    exec_fn = runner or (lambda cmd: subprocess.run(cmd, capture_output=True, text=True))

    try:
        for prof in PROFILES:
            last_err = None
            parsed = None
            used_engine = None
            for eng in engines:
                cmd = build_fio_command(prof, probe_file, size=size, runtime=runtime, ioengine=eng)
                proc = exec_fn(cmd)
                if proc.returncode == 0 and proc.stdout.strip():
                    try:
                        parsed = parse_fio_json(proc.stdout)
                        used_engine = eng
                        break
                    except (ValueError, KeyError) as e:
                        last_err = str(e)
                else:
                    last_err = (proc.stderr or proc.stdout or f"exit {proc.returncode}").strip()
            if parsed is None:
                result["status"] = "partial"
                result["profiles"][prof["name"]] = {
                    "rw": prof["rw"],
                    "bs": prof["bs"],
                    "iodepth": prof["iodepth"],
                    "ok": False,
                    "error": last_err,
                }
            else:
                result["profiles"][prof["name"]] = {
                    "rw": prof["rw"],
                    "bs": prof["bs"],
                    "iodepth": prof["iodepth"],
                    "ioengine": used_engine,
                    "ok": True,
                    **parsed,
                }
    finally:
        if os.path.exists(probe_file):
            try:
                os.unlink(probe_file)
            except OSError:
                pass

    if result["profiles"] and all(not p.get("ok") for p in result["profiles"].values()):
        result["status"] = "failed"
    return result


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--dir", required=True, help="directory on the drive holding the model files")
    ap.add_argument("--size", default="2G", help="fio test file size (default: 2G)")
    ap.add_argument("--runtime", type=int, default=10, help="seconds per profile (default: 10)")
    ap.add_argument("--ioengine", default=None, help="override fio ioengine")
    ap.add_argument("--dry-run", action="store_true", help="print commands without executing fio")
    ap.add_argument("--output", help="write JSON result to this file in addition to stdout")
    args = ap.parse_args(argv)

    res = run_probe(args.dir, size=args.size, runtime=args.runtime, ioengine=args.ioengine, dry_run=args.dry_run)
    if args.output:
        with open(args.output, "w", encoding="utf-8") as f:
            json.dump(res, f, indent=2)
            f.write("\n")
    json.dump(res, sys.stdout)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
