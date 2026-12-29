#!/bin/bash
set -e

CURDIR=$(dirname "$(realpath "$0")")

if [ "$(uname)" = "Darwin" ]; then
	export DYLD_LIBRARY_PATH="$CURDIR/lib:${DYLD_LIBRARY_PATH:-}"
	export TINYASR_LIBRARY="$CURDIR/lib/libtinyasr.dylib"
else
	export LD_LIBRARY_PATH="$CURDIR/lib:${LD_LIBRARY_PATH:-}"
	export TINYASR_LIBRARY="$CURDIR/lib/libtinyasr.so"
fi

# Use the packaged dynamic loader when there is one (Linux), so the packaged
# libc is used instead of the host's.
if [ -f "$CURDIR/lib/ld.so" ]; then
	exec "$CURDIR/lib/ld.so" "$CURDIR/tinyasr" "$@"
fi

exec "$CURDIR/tinyasr" "$@"
