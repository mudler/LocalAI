#!/usr/bin/env python3
"""Hold memory so that only a given amount stays available to everything else.

usage: balloon.py <keep-available-GiB> <ready-file>

Reads MemAvailable, allocates the difference as anonymous memory, locks it
when the memory lock limit allows (else touches it every few seconds so it
stays resident), writes <ready-file> with what it holds, and keeps it until
it is killed. On machines with unified memory this caps GPU allocations too,
which a cgroup does not. Linux only. Standard library only.
"""

import ctypes
import json
import mmap
import os
import sys
import time


def mem_available():
    with open("/proc/meminfo") as f:
        for line in f:
            if line.startswith("MemAvailable:"):
                return int(line.split()[1]) * 1024
    raise SystemExit("no MemAvailable")


def main():
    keep = int(float(sys.argv[1]) * 2**30)
    ready = sys.argv[2]
    avail = mem_available()
    size = max(0, avail - keep)
    step = 1 << 30
    chunks = []
    locked = True
    libc = ctypes.CDLL(None, use_errno=True)
    held = 0
    while held < size:
        n = min(step, size - held)
        m = mmap.mmap(-1, n, flags=mmap.MAP_PRIVATE | mmap.MAP_ANONYMOUS)
        for off in range(0, n, 4096):
            m[off] = 1
        if locked:
            buf = (ctypes.c_char * n).from_buffer(m)
            if libc.mlock(ctypes.addressof(buf), ctypes.c_size_t(n)) != 0:
                locked = False
            del buf
        chunks.append(m)
        held += n
    with open(ready, "w") as f:
        json.dump({"held_bytes": held, "locked": locked, "avail_before": avail,
                   "avail_after": mem_available()}, f)
    while True:
        time.sleep(5)
        if not locked:
            for m in chunks:
                for off in range(0, len(m), 1 << 16):
                    m[off] = 1


if __name__ == "__main__":
    main()
