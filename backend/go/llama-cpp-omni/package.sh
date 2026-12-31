#!/bin/bash
#
# Assemble the backend image contents in package/:
#   grpc-server        the Go backend (static, no shared libraries)
#   run.sh             entry point
#   llama-omni-server  the fork's server, which the backend runs per model
#   tools/omni/assets/default_ref_audio/default_ref_audio.wav
#                      the fork's default reference voice, at the path the
#                      server opens it from its working directory
#   lib/               on Linux the loader, glibc and every library the
#                      server links, the CUDA, ROCm or Vulkan ones on a GPU
#                      build; empty on Darwin
#
# llama-omni-server and default_ref_audio.wav come from `make engine`,
# grpc-server from `make grpc-server`.
set -euo pipefail

CURDIR=$(dirname "$(realpath "$0")")
REPO_ROOT="${CURDIR}/../../.."
PACKAGE_DIR="$CURDIR/package"

for f in grpc-server llama-omni-server default_ref_audio.wav; do
	if [ ! -f "$CURDIR/$f" ]; then
		echo "ERROR: $CURDIR/$f is missing, run 'make build' first" >&2
		exit 1
	fi
done

rm -rf "$PACKAGE_DIR"
mkdir -p "$PACKAGE_DIR/lib"
cp -avf "$CURDIR/grpc-server" "$CURDIR/llama-omni-server" "$CURDIR/run.sh" "$PACKAGE_DIR/"
chmod +x "$PACKAGE_DIR/run.sh"
mkdir -p "$PACKAGE_DIR/tools/omni/assets/default_ref_audio"
cp -avf "$CURDIR/default_ref_audio.wav" "$PACKAGE_DIR/tools/omni/assets/default_ref_audio/"

if [ "$(uname -s)" = "Darwin" ]; then
	# The server is one static binary with the Metal library embedded, so it
	# needs only system libraries and frameworks; lib/ stays empty.
	echo "package.sh: Darwin package has no bundled libraries"
	exit 0
fi

# shellcheck source=/dev/null
source "$REPO_ROOT/scripts/build/package-system-libs.sh" "$PACKAGE_DIR/lib" ""

# The complete dependency closure of the server; the image is built FROM
# scratch.
ldd "$CURDIR/llama-omni-server" | awk '$2 == "=>" && $3 ~ /^\// { print $3 }' | sort -u |
	while read -r so; do
		cp -arfLv "$so" "$PACKAGE_DIR/lib/"
	done

GPU_LIB_SCRIPT="${REPO_ROOT}/scripts/build/package-gpu-libs.sh"
if [ -f "$GPU_LIB_SCRIPT" ]; then
	# shellcheck source=/dev/null
	source "$GPU_LIB_SCRIPT" "$PACKAGE_DIR/lib"
	package_gpu_libs
fi

# Resolve every dependency through the same loader and library path the
# from-scratch image uses, and reject any that resolves outside the package.
resolution=$("$PACKAGE_DIR/lib/ld.so" --library-path "$PACKAGE_DIR/lib" --list "$PACKAGE_DIR/llama-omni-server")
printf '%s\n' "$resolution" | awk -v prefix="$PACKAGE_DIR/lib/" '
	$2 == "=>" && $3 ~ /^\// && index($3, prefix) != 1 {
		print "package.sh: dependency resolved outside package: " $0 > "/dev/stderr"
		invalid = 1
	}
	END { exit invalid }
'

echo "llama-cpp-omni package contents:"
ls -lah "$PACKAGE_DIR/" "$PACKAGE_DIR/lib/"
