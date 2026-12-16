#!/usr/bin/env python3
"""Drop the page cache of the given files (posix_fadvise DONTNEED), no root needed.

usage: dropcache.py <file>...
On a system without posix_fadvise (macOS) it prints "unsupported" and exits 0:
a cold run is then not possible there without root.
"""

import os
import sys


def main():
    if not hasattr(os, "posix_fadvise"):
        print("dropcache: unsupported on this system")
        return
    for path in sys.argv[1:]:
        fd = os.open(path, os.O_RDONLY)
        try:
            os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
        finally:
            os.close(fd)
        print("dropcache: %s" % path)


if __name__ == "__main__":
    main()
