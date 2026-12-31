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
#
# A CUDA build links the driver library libcuda.so.1. The driver provides it
# at run time, so it is never packaged, and a build container has the toolkit
# but no driver. The loader stops at the first library it cannot find, so on a
# miss we retry with an empty stand-in libcuda.so.1 on the search path (the
# directory is outside the package, so the check below still rejects every
# other library that resolves there).
resolve_deps() {
	"$PACKAGE_DIR/lib/ld.so" --library-path "$1" --list "$PACKAGE_DIR/llama-omni-server"
}

libpath="$PACKAGE_DIR/lib"
stubdir=""
trap '[ -z "$stubdir" ] || rm -rf "$stubdir"' EXIT
if ! resolution=$(resolve_deps "$libpath" 2>&1); then
	if ! printf '%s\n' "$resolution" | grep -q 'libcuda\.so\.1: cannot open shared object file'; then
		printf '%s\n' "$resolution" >&2
		exit 1
	fi
	echo "package.sh: libcuda.so.1 comes from the host driver, checking with a stand-in"
	stubdir=$(mktemp -d "$CURDIR/.libcuda-stub.XXXXXX")
	echo 'int libcuda_stand_in;' | cc -shared -fPIC -x c - -Wl,-soname,libcuda.so.1 -o "$stubdir/libcuda.so.1"
	resolution=$(resolve_deps "$libpath:$stubdir")
fi
printf '%s\n' "$resolution" | awk -v prefix="$PACKAGE_DIR/lib/" -v stub="$stubdir/" '
	$2 == "=>" && $3 ~ /^\// && index($3, prefix) != 1 && !(stub != "/" && index($3, stub) == 1 && $1 == "libcuda.so.1") {
		print "package.sh: dependency resolved outside package: " $0 > "/dev/stderr"
		invalid = 1
	}
	END { exit invalid }
'

echo "llama-cpp-omni package contents:"
ls -lah "$PACKAGE_DIR/" "$PACKAGE_DIR/lib/"
