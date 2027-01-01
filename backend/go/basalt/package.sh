#!/bin/bash
#
# Assemble the backend image contents in package/:
#   basalt     the Go backend (pure Go, no shared libraries)
#   run.sh     entry point; points the backend at everything below
#   engine/    the Basalt release archive: bin/basalt and the Python modules
#              (serve/, tools/) the helper imports
#   python/    portable CPython with Basalt's Python dependencies
#   lib/       cuBLAS and the C++ runtime from the build image; the engine
#              loads cuBLAS 13 and needs a newer libstdc++ than some hosts have
#
# engine/ and python/ come from `make engine`.

set -e

CURDIR=$(dirname "$(realpath "$0")")
REPO_ROOT="${CURDIR}/../../.."

for d in engine python; do
	if [ ! -d "$CURDIR/$d" ]; then
		echo "ERROR: $CURDIR/$d is missing, run 'make engine' first" >&2
		exit 1
	fi
done
if [ ! -x "$CURDIR/basalt" ]; then
	echo "ERROR: $CURDIR/basalt is missing, run 'make basalt' first" >&2
	exit 1
fi

rm -rf "$CURDIR/package"
mkdir -p "$CURDIR/package/lib"

cp -avf "$CURDIR/basalt" "$CURDIR/run.sh" "$CURDIR/package/"
chmod +x "$CURDIR/package/run.sh"
cp -af "$CURDIR/engine" "$CURDIR/package/engine"
cp -af "$CURDIR/python" "$CURDIR/package/python"
# The engine's benchmark, docs and data are not needed to serve.
rm -rf "$CURDIR/package/engine/docs" "$CURDIR/package/engine/bin/basalt-bench"

# libstdc++ and libgcc_s of the build image (Ubuntu 24.04); the bundled loader
# is not used, the engine runs on the host's glibc (2.38 or newer).
for l in libstdc++.so.6 libgcc_s.so.1; do
	p=$(ldconfig -p | awk -v l="$l" '$1 == l { print $NF; exit }')
	if [ -n "$p" ]; then cp -avfL "$p" "$CURDIR/package/lib/$l"; fi
done

GPU_LIB_SCRIPT="${REPO_ROOT}/scripts/build/package-gpu-libs.sh"
if [ -f "$GPU_LIB_SCRIPT" ]; then
	echo "Packaging GPU libraries for BUILD_TYPE=${BUILD_TYPE:-cpu}..."
	source "$GPU_LIB_SCRIPT" "$CURDIR/package/lib"
	package_gpu_libs
fi

find "$CURDIR/package" -name '.stamp-*' -type f -delete
find "$CURDIR/package/python" -name '__pycache__' -type d -prune -exec rm -rf {} + 2>/dev/null || true

if [ ! -x "$CURDIR/package/engine/bin/basalt" ]; then
	echo "ERROR: engine/bin/basalt is not executable" >&2
	exit 1
fi

echo "Packaging completed successfully"
ls -liah "$CURDIR/package/" "$CURDIR/package/lib/"
