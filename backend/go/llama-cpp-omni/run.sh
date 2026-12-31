#!/bin/bash
# Entry point of the llama-cpp-omni backend image. grpc-server is a static Go
# program and runs directly. llama-omni-server, which it starts, is dynamic:
# lib/ holds its libraries, and on Linux the loader the backend runs it with.
set -e

CURDIR=$(dirname "$(realpath "$0")")

# Newer ROCm releases split the TensileLibrary data per GPU architecture
# (library/gfx1151/...). rocBLAS and hipBLASLt look for their kernels directly in
# the directory the *_TENSILE_LIBPATH variable names, so pointing at the parent
# makes them miss every kernel and fall back to slower paths. Point at the
# folder of the GPU in this machine (the KFD topology names it) when the bundle
# carries one; with exactly one architecture folder and nothing at the top
# level, use that folder; otherwise keep the directory. Same logic as the
# llama-cpp backend.
rocm_tensile_dir() {
	local dir="$1" f v a
	for f in "${ROCM_KFD_TOPOLOGY:-/sys/class/kfd/kfd/topology/nodes}"/*/properties; do
		v=$(awk '$1=="gfx_target_version"{print $2}' "$f" 2>/dev/null)
		[ -n "$v" ] && [ "$v" != 0 ] || continue
		a=$(printf 'gfx%d%x%x' $((v / 10000)) $((v / 100 % 100)) $((v % 100)))
		if [ -n "$(find "$dir/$a" -maxdepth 1 -type f -print -quit 2>/dev/null)" ]; then
			echo "$dir/$a"
			return
		fi
	done
	if [ -z "$(find "$dir" -maxdepth 1 -type f -print -quit)" ]; then
		set -- "$dir"/gfx*/
		if [ "$#" -eq 1 ] && [ -d "$1" ]; then
			dir="${1%/}"
		fi
	fi
	echo "$dir"
}

if [ "$(uname)" = "Darwin" ]; then
	export DYLD_LIBRARY_PATH="$CURDIR/lib${DYLD_LIBRARY_PATH:+:$DYLD_LIBRARY_PATH}"
else
	export LD_LIBRARY_PATH="$CURDIR/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
	# ROCm builds carry the rocBLAS and hipBLASLt kernel data in lib/. The
	# server inherits these variables from this script.
	if [ -d "$CURDIR/lib/rocblas/library" ]; then
		export ROCBLAS_TENSILE_LIBPATH="$(rocm_tensile_dir "$CURDIR"/lib/rocblas/library)"
	fi
	if [ -d "$CURDIR/lib/hipblaslt/library" ]; then
		export HIPBLASLT_TENSILE_LIBPATH="$(rocm_tensile_dir "$CURDIR"/lib/hipblaslt/library)"
	fi
fi

exec "$CURDIR"/grpc-server "$@"
