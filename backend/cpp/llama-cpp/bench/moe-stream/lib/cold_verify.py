#!/usr/bin/env python3
"""Cold-decode capability probe, page-cache eviction verifier, and status classifier.

Standard library only, Python 3.8 or newer.

Subcommands:
  probe    --memcap-mode MODE --memcap-gib N [FILE ...]
  drop     FILE [FILE ...]
  classify --requested-cold 0|1 --read-bytes N --cap-enforced 0|1 --eviction-ok 0|1 [--min-read-bytes N]
"""

import argparse
import ctypes
import ctypes.util
import json
import mmap
import os
import platform
import resource
import subprocess
import sys

LINUX = platform.system() == "Linux"
CHUNK_BYTES = 64 * 1024 * 1024  # 64 MiB bounded mincore window


def _load_libc():
    if not LINUX:
        return None
    name = ctypes.util.find_library("c") or "libc.so.6"
    try:
        libc = ctypes.CDLL(name, use_errno=True)
        libc.mmap.argtypes = [
            ctypes.c_void_p,
            ctypes.c_size_t,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_long,
        ]
        libc.mmap.restype = ctypes.c_void_p
        libc.munmap.argtypes = [ctypes.c_void_p, ctypes.c_size_t]
        libc.munmap.restype = ctypes.c_int
        libc.mincore.argtypes = [ctypes.c_void_p, ctypes.c_size_t, ctypes.POINTER(ctypes.c_ubyte)]
        libc.mincore.restype = ctypes.c_int
        return libc
    except (OSError, AttributeError):
        return None


def file_residency(path, libc=None):
    """Return (total_bytes, resident_bytes) for one regular file via Linux mincore(2)."""
    st = os.stat(path)
    total = st.st_size
    if total == 0:
        return 0, 0
    if libc is None:
        libc = _load_libc()
    if libc is None:
        return total, None

    page_size = os.sysconf("SC_PAGE_SIZE")
    map_failed = ctypes.c_void_p(-1).value
    resident_pages = 0
    fd = os.open(path, os.O_RDONLY)
    try:
        offset = 0
        while offset < total:
            length = min(CHUNK_BYTES, total - offset)
            addr = libc.mmap(None, ctypes.c_size_t(length), mmap.PROT_READ, mmap.MAP_SHARED, fd, ctypes.c_long(offset))
            if addr == map_failed or addr is None:
                return total, None
            try:
                n_pages = (length + page_size - 1) // page_size
                vec = (ctypes.c_ubyte * n_pages)()
                rc = libc.mincore(ctypes.c_void_p(addr), ctypes.c_size_t(length), vec)
                if rc != 0:
                    return total, None
                resident_pages += sum(1 for b in vec if b & 1)
            finally:
                libc.munmap(ctypes.c_void_p(addr), ctypes.c_size_t(length))
            offset += length
    finally:
        os.close(fd)

    resident_bytes = min(total, resident_pages * page_size)
    return total, resident_bytes


def probe_residency(paths):
    """Measure OS page-cache residency across the given files."""
    libc = _load_libc()
    total_bytes = 0
    resident_bytes = 0
    supported = libc is not None
    per_file = []
    for p in paths:
        if not p or not os.path.isfile(p):
            continue
        t, r = file_residency(p, libc=libc)
        total_bytes += t
        if r is None:
            supported = False
        else:
            resident_bytes += r
        per_file.append({"path": p, "total_bytes": t, "resident_bytes": r})
    frac = (resident_bytes / total_bytes) if (supported and total_bytes > 0) else None
    return {
        "supported": supported,
        "total_bytes": total_bytes,
        "resident_bytes": resident_bytes if supported else None,
        "resident_fraction": round(frac, 4) if frac is not None else None,
        "files": per_file,
    }


def drop_and_verify(paths, max_residual_fraction=0.10):
    """Evict file pages via posix_fadvise(DONTNEED) and verify residency before/after."""
    valid_paths = [p for p in paths if p and os.path.isfile(p)]
    fadvise_ok = hasattr(os, "posix_fadvise") and hasattr(os, "POSIX_FADV_DONTNEED")
    before = probe_residency(valid_paths)

    dropped_files = []
    fadvise_errors = []
    if fadvise_ok:
        for p in valid_paths:
            fd = os.open(p, os.O_RDONLY)
            try:
                os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
                dropped_files.append(p)
            except OSError as e:
                fadvise_errors.append({"path": p, "error": str(e)})
            finally:
                os.close(fd)

    after = probe_residency(valid_paths)
    evicted_bytes = None
    if before["supported"] and after["supported"]:
        evicted_bytes = max(0, (before["resident_bytes"] or 0) - (after["resident_bytes"] or 0))

    if not fadvise_ok or fadvise_errors or not valid_paths:
        eviction_ok = False
        reason = "fadvise_unsupported" if not fadvise_ok else ("no_model_files" if not valid_paths else "fadvise_error")
    elif after["supported"]:
        frac = after["resident_fraction"] if after["resident_fraction"] is not None else 0.0
        eviction_ok = frac <= max_residual_fraction
        reason = None if eviction_ok else "residual_pages_remain"
    else:
        eviction_ok = False
        reason = "mincore_unsupported"

    return {
        "fadvise_supported": fadvise_ok,
        "mincore_supported": before["supported"] and after["supported"],
        "total_bytes": after["total_bytes"],
        "resident_before_bytes": before["resident_bytes"],
        "resident_after_bytes": after["resident_bytes"],
        "resident_after_fraction": after["resident_fraction"],
        "evicted_bytes": evicted_bytes,
        "eviction_ok": eviction_ok,
        "reason": reason,
        "errors": fadvise_errors,
    }


def _io_counters_readable():
    if not LINUX:
        return False
    try:
        with open("/proc/self/io", "r", encoding="utf-8") as f:
            return "read_bytes:" in f.read()
    except OSError:
        return False


def _probe_cgroup_v2():
    if not LINUX:
        return False, "not_linux"
    try:
        with open("/proc/self/cgroup", "r", encoding="utf-8") as f:
            rel = None
            for line in f:
                parts = line.strip().split(":")
                if len(parts) == 3 and parts[0] == "0":
                    rel = parts[2]
                    break
        if rel is None:
            return False, "cgroup_v2_not_mounted"
        base = "/sys/fs/cgroup" + rel
        if not os.path.isdir(base):
            return False, "cgroup_dir_missing"
        if not os.access(base, os.W_OK):
            return False, "cgroup_not_writable"
        return True, None
    except OSError as e:
        return False, str(e)


def _probe_systemd_scope():
    if not LINUX:
        return False, "not_linux"
    cmd = ["systemd-run", "--scope", "--quiet", "-p", "MemoryMax=1G", "true"]
    if os.geteuid() != 0:
        cmd = ["sudo", "-n"] + cmd
    try:
        r = subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=10)
        return (r.returncode == 0), (None if r.returncode == 0 else "systemd_scope_unavailable")
    except (OSError, subprocess.SubprocessError):
        return False, "systemd_run_missing"


def _probe_balloon(memcap_gib):
    if not LINUX:
        return False, "not_linux"
    try:
        avail = None
        with open("/proc/meminfo", "r", encoding="utf-8") as f:
            for line in f:
                if line.startswith("MemAvailable:"):
                    avail = int(line.split()[1]) * 1024
                    break
        if avail is None:
            return False, "no_meminfo"
        need = max(0, avail - int(float(memcap_gib) * (2**30)))
        soft, _hard = resource.getrlimit(resource.RLIMIT_MEMLOCK)
        if soft == resource.RLIM_INFINITY or soft >= need:
            return True, None
        return False, "rlimit_memlock_too_low"
    except (OSError, ValueError) as e:
        return False, str(e)


def probe_capabilities(memcap_mode, memcap_gib=0, model_paths=None):
    """Check whether this environment can enforce the requested cap and measure physical reads."""
    io_ok = _io_counters_readable()
    fadvise_ok = hasattr(os, "posix_fadvise") and hasattr(os, "POSIX_FADV_DONTNEED")
    mincore_ok = _load_libc() is not None

    if memcap_mode == "none":
        # Without an explicit cap, cold runs are only naturally memory-constrained if the model
        # exceeds MemAvailable; report cap_enforced=False unless caller proves storage reads.
        cap_ok, cap_reason = False, "memcap_mode_none"
    elif memcap_mode == "cgroup":
        cap_ok, cap_reason = _probe_cgroup_v2()
    elif memcap_mode == "systemd":
        cap_ok, cap_reason = _probe_systemd_scope()
    elif memcap_mode == "balloon":
        cap_ok, cap_reason = _probe_balloon(memcap_gib)
    else:
        cap_ok, cap_reason = False, f"unknown_memcap_mode:{memcap_mode}"

    model_total = None
    if model_paths:
        valid = [p for p in model_paths if p and os.path.isfile(p)]
        if valid:
            model_total = sum(os.path.getsize(p) for p in valid)

    return {
        "platform": platform.system(),
        "memcap_mode": memcap_mode,
        "memcap_gib": memcap_gib,
        "cap_enforced": cap_ok,
        "cap_reason": cap_reason,
        "io_counters_readable": io_ok,
        "fadvise_supported": fadvise_ok,
        "mincore_supported": mincore_ok,
        "model_total_bytes": model_total,
    }


def classify_cold_status(
    requested_cold,
    read_bytes,
    cap_enforced,
    eviction_ok,
    min_cold_read_bytes=1,
    io_counters_readable=True,
):
    """Classify a single run as 'verified', 'warm', or 'unverified'.

    A warm run is always 'warm'. A requested cold run MUST prove:
      1. storage read counters are readable and read_bytes >= min_cold_read_bytes (> 0),
      2. page-cache eviction was verified before the run, and
      3. a memory cap was enforced (unless the caller explicitly verifies cap_enforced=True).
    Otherwise it is labelled 'unverified' with a machine-readable reason, never 'verified'.
    """
    if not requested_cold:
        return "warm", None
    if not io_counters_readable or read_bytes is None:
        return "unverified", "storage_counters_unavailable"
    if read_bytes < min_cold_read_bytes:
        return "unverified", "no_storage_reads_observed"
    if not eviction_ok:
        return "unverified", "page_cache_eviction_unverified"
    if not cap_enforced:
        return "unverified", "memory_cap_not_enforced"
    return "verified", None


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__)
    sub = ap.add_subparsers(dest="cmd", required=True)

    p_probe = sub.add_parser("probe")
    p_probe.add_argument("--memcap-mode", default="none")
    p_probe.add_argument("--memcap-gib", type=float, default=0.0)
    p_probe.add_argument("files", nargs="*")

    p_drop = sub.add_parser("drop")
    p_drop.add_argument("--max-residual", type=float, default=0.10)
    p_drop.add_argument("files", nargs="+")

    p_cls = sub.add_parser("classify")
    p_cls.add_argument("--requested-cold", type=int, required=True)
    p_cls.add_argument("--read-bytes", type=int, default=-1)
    p_cls.add_argument("--cap-enforced", type=int, required=True)
    p_cls.add_argument("--eviction-ok", type=int, required=True)
    p_cls.add_argument("--io-readable", type=int, default=1)
    p_cls.add_argument("--min-read-bytes", type=int, default=1)

    args = ap.parse_args(argv)
    if args.cmd == "probe":
        out = probe_capabilities(args.memcap_mode, args.memcap_gib, args.files)
    elif args.cmd == "drop":
        out = drop_and_verify(args.files, max_residual_fraction=args.max_residual)
    else:
        rb = None if args.read_bytes < 0 else args.read_bytes
        status, reason = classify_cold_status(
            requested_cold=bool(args.requested_cold),
            read_bytes=rb,
            cap_enforced=bool(args.cap_enforced),
            eviction_ok=bool(args.eviction_ok),
            min_cold_read_bytes=args.min_read_bytes,
            io_counters_readable=bool(args.io_readable),
        )
        out = {"cold_status": status, "cold_reason": reason}

    json.dump(out, sys.stdout)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
