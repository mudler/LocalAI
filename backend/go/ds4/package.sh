#!/bin/bash
#
# Assemble the backend image contents in package/:
#   grpc-server  the Go backend (static, no shared libraries)
#   run.sh       entry point
#   ds4-server   upstream's server, which the backend runs per model
#   ds4          upstream's command line tool, for tokenization
#   ds4-worker   a link to ds4, the name `local-ai worker ds4-distributed`
#                starts it by
#   lib/         on Linux the loader, glibc and every library ds4-server and
#                ds4 link, the CUDA ones on a CUDA build
#
# ds4-server and ds4 come from `make engine`, grpc-server from
# `make grpc-server`.
set -euo pipefail

CURDIR=$(dirname "$(realpath "$0")")
REPO_ROOT="${CURDIR}/../../.."
PACKAGE_DIR="$CURDIR/package"

for f in grpc-server ds4-server ds4; do
	if [ ! -x "$CURDIR/$f" ]; then
		echo "ERROR: $CURDIR/$f is missing, run 'make build' first" >&2
		exit 1
	fi
done

rm -rf "$PACKAGE_DIR"
mkdir -p "$PACKAGE_DIR/lib"
cp -avf "$CURDIR/grpc-server" "$CURDIR/ds4-server" "$CURDIR/ds4" "$CURDIR/run.sh" "$PACKAGE_DIR/"
chmod +x "$PACKAGE_DIR/run.sh"
ln -s ds4 "$PACKAGE_DIR/ds4-worker"

if [ "$(uname -s)" = "Darwin" ]; then
	# Darwin: dylibs are bundled via otool -L by scripts/build/ds4-darwin.sh.
	echo "package.sh: Darwin handled by ds4-darwin.sh"
	exit 0
fi

# shellcheck source=/dev/null
source "$REPO_ROOT/scripts/build/package-system-libs.sh" "$PACKAGE_DIR/lib" ""

# The complete dependency closure of both native programs; the image is
# built FROM scratch.
{
	ldd "$CURDIR/ds4-server"
	ldd "$CURDIR/ds4"
} | awk '$2 == "=>" && $3 ~ /^\// { print $3 }' | sort -u |
	while read -r so; do
		cp -arfLv "$so" "$PACKAGE_DIR/lib/"
	done

GPU_LIB_SCRIPT="${REPO_ROOT}/scripts/build/package-gpu-libs.sh"
if [ -f "$GPU_LIB_SCRIPT" ]; then
	# shellcheck source=/dev/null
	source "$GPU_LIB_SCRIPT" "$PACKAGE_DIR/lib"
	package_gpu_libs
fi

# Resolve every dependency through the same loader and library path used by
# the from-scratch image. The loader can still search host defaults, so reject
# any absolute dependency path that escapes the package instead of accepting a
# false-positive validation against a library that scratch will not contain.
validate_packaged_binary() {
	local binary="$1"
	local resolution
	resolution=$("$PACKAGE_DIR/lib/ld.so" \
		--library-path "$PACKAGE_DIR/lib" \
		--list "$PACKAGE_DIR/$binary")

	printf '%s\n' "$resolution" | awk -v prefix="$PACKAGE_DIR/lib/" '
		$2 == "=>" && $3 ~ /^\// && index($3, prefix) != 1 {
			print "package.sh: dependency resolved outside package: " $0 > "/dev/stderr"
			invalid = 1
		}
		END { exit invalid }
	'
}

for binary in ds4-server ds4; do
	validate_packaged_binary "$binary"
done

echo "ds4 package contents:"
ls -lah "$PACKAGE_DIR/" "$PACKAGE_DIR/lib/"
