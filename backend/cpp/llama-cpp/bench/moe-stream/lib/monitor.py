#!/usr/bin/env python3
"""Sample the memory and disk reads of a process tree until it exits.

usage: monitor.py <pid> <state-file> [interval-seconds]

Every interval the script rewrites <state-file> with one JSON object:
  rss_bytes        resident size of the process and its children now
  rss_peak_bytes   the highest rss_bytes seen so far
  read_bytes       bytes the tree read from storage (Linux /proc/<pid>/io;
                   on macOS the bytes read from all disks, from iostat)
  t                monotonic time of the sample
run.sh reads the file before and after each case to get the disk reads of
that case. Standard library only.
"""

import json
import os
import platform
import re
import subprocess
import sys
import time

LINUX = platform.system() == "Linux"


def children(pid):
    out = [pid]
    if LINUX:
        try:
            for t in os.listdir("/proc/%d/task" % pid):
                with open("/proc/%d/task/%s/children" % (pid, t)) as f:
                    for c in f.read().split():
                        out.extend(children(int(c)))
        except OSError:
            pass
    else:
        try:
            r = subprocess.run(["pgrep", "-P", str(pid)], capture_output=True, text=True)
            for c in r.stdout.split():
                out.extend(children(int(c)))
        except OSError:
            pass
    return out


def rss(pids):
    total = 0
    if LINUX:
        for p in pids:
            try:
                with open("/proc/%d/status" % p) as f:
                    m = re.search(r"VmRSS:\s+(\d+) kB", f.read())
                    if m:
                        total += int(m.group(1)) * 1024
            except OSError:
                pass
        return total
    r = subprocess.run(["ps", "-o", "rss=", "-p", ",".join(map(str, pids))], capture_output=True, text=True)
    for v in r.stdout.split():
        total += int(v) * 1024
    return total


def read_bytes(pids):
    if LINUX:
        total = 0
        for p in pids:
            try:
                with open("/proc/%d/io" % p) as f:
                    m = re.search(r"read_bytes:\s+(\d+)", f.read())
                    if m:
                        total += int(m.group(1))
            except OSError:
                pass
        return total
    # macOS: total MB transferred by each disk since boot (reads and writes; a
    # benchmark box writes little while it runs)
    r = subprocess.run(["iostat", "-Id"], capture_output=True, text=True)
    lines = r.stdout.strip().splitlines()
    total = 0.0
    if len(lines) >= 3:
        vals = lines[-1].split()
        # columns per disk: KB/t xfrs MB
        for i in range(2, len(vals), 3):
            total += float(vals[i])
    return int(total * 1024 * 1024)


def main():
    pid, state = int(sys.argv[1]), sys.argv[2]
    interval = float(sys.argv[3]) if len(sys.argv) > 3 else 0.5
    peak = 0
    base = None
    while True:
        try:
            os.kill(pid, 0)
        except OSError:
            break
        pids = children(pid)
        r = rss(pids)
        b = read_bytes(pids)
        if base is None and not LINUX:
            base = b
        peak = max(peak, r)
        s = {"t": time.monotonic(), "rss_bytes": r, "rss_peak_bytes": peak,
             "read_bytes": b - (base or 0)}
        tmp = state + ".tmp"
        with open(tmp, "w") as f:
            json.dump(s, f)
        os.replace(tmp, state)
        time.sleep(interval)


if __name__ == "__main__":
    main()
