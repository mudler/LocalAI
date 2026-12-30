#!/bin/bash
set -ex

# Get the absolute current dir where the script is located
CURDIR=$(dirname "$(realpath "$0")")

cd /

echo "CPU info:"
grep -e "model\sname" /proc/cpuinfo | head -1
grep -e "flags" /proc/cpuinfo | head -1

BINARY=llama-cpp-fallback

# Every image ships a single llama-cpp-cpu-all: ggml's backend registry dlopens the best
# libggml-cpu-*.so for this host (the variants sit in lib/ next to the bundled ld.so), so
# no shell-side AVX probing. llama-cpp-fallback only exists in packages built before the
# variants were shared between flavors.
if [ -e "$CURDIR"/llama-cpp-cpu-all ]; then
	BINARY=llama-cpp-cpu-all
fi

if [ -n "$LLAMACPP_GRPC_SERVERS" ]; then
	if [ -e "$CURDIR"/llama-cpp-grpc ]; then
		BINARY=llama-cpp-grpc
	fi
fi

# LLAMACPP_BINARY overrides the choice above: the name of a binary in this
# directory to run instead. LocalAI workers set it to llama-cpp-rpc-server to start the
# RPC server with the same library path, GPU environment and bundled loader
# as the gRPC server. It must name a file next to this script.
if [ -n "${LLAMACPP_BINARY:-}" ]; then
	BINARY="$LLAMACPP_BINARY"
fi
 
# Newer ROCm releases split the TensileLibrary data per GPU architecture
# (library/gfx1151/...). rocBLAS and hipBLASLt look for their kernels directly in
# the directory the *_TENSILE_LIBPATH variable names, so pointing at the parent
# makes them miss every kernel ("Cannot read TensileLibrary_lazy_gfx1151.dat")
# and fall back to slower paths. Point at the architecture folder when the bundle
# carries exactly one and nothing at the top level; otherwise keep the directory.
rocm_tensile_dir() {
	local dir="$1" f v a
	# ROCm 10 ships TensileLibrary data for many architectures: older ones at the
	# top level, newer ones in per-architecture folders (library/gfx1151/...), and
	# several of those. Take the folder of the GPU in this machine when the bundle
	# carries one; the KFD topology names it (gfx_target_version 110501 -> gfx1151).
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

# Extend ld library path with the dir where this script is located/lib
if [ "$(uname)" == "Darwin" ]; then
	export DYLD_LIBRARY_PATH="$CURDIR"/lib:$DYLD_LIBRARY_PATH
	#export DYLD_FALLBACK_LIBRARY_PATH="$CURDIR"/lib:$DYLD_FALLBACK_LIBRARY_PATH
else
	export LD_LIBRARY_PATH="$CURDIR"/lib:$LD_LIBRARY_PATH
	# Tell rocBLAS where to find TensileLibrary data (GPU kernel tuning files)
	if [ -d "$CURDIR/lib/rocblas/library" ]; then
		export ROCBLAS_TENSILE_LIBPATH="$(rocm_tensile_dir "$CURDIR"/lib/rocblas/library)"
	fi
	# Same for hipBLASLt (rocblaslt): the bundled libhipblaslt.so resolves its
	# TensileLibrary_lazy_gfx*.dat kernel data relative to itself, so point it at
	# the bundled data or it falls back to slow generic kernels (issue #10660).
	if [ -d "$CURDIR/lib/hipblaslt/library" ]; then
		export HIPBLASLT_TENSILE_LIBPATH="$(rocm_tensile_dir "$CURDIR"/lib/hipblaslt/library)"
	fi
	# Backends built for Intel GPUs carry a copy of the Intel graphics driver,
	# and libze_loader is only there in those builds. Level Zero looks for a
	# driver on its own, so point it at the copy that came with this backend: it
	# was built against the same C library, while the machine's own driver may
	# not have been, and loading that one can crash on start.
	#
	# Anything the user set is left alone, so a machine with a graphics card
	# newer than the driver carried here can still be told to use its own.
	if [ -e "$CURDIR/lib/libze_loader.so.1" ]; then
		if [ -e "$CURDIR/lib/libze_intel_gpu.so.1" ] && [ -z "${ZE_ENABLE_ALT_DRIVERS:-}" ]; then
			export ZE_ENABLE_ALT_DRIVERS="$CURDIR"/lib/libze_intel_gpu.so.1
		fi
		# Ask the driver how much graphics memory is free. Without this,
		# llama.cpp reads zero on an integrated graphics chip, because such a
		# chip shares the system memory instead of having its own.
		if [ -z "${ZES_ENABLE_SYSMAN:-}" ]; then
			export ZES_ENABLE_SYSMAN=1
		fi
	fi
	# Use the OpenCL driver built against the bundled IGC so oneDNN can
	# compile its fused attention probe. Keep any explicit driver choice.
	if [ -e "$CURDIR/lib/libigdrcl.so" ] && [ -z "${OCL_ICD_FILENAMES:-}" ]; then
		export OCL_ICD_FILENAMES="$CURDIR"/lib/libigdrcl.so
	fi
fi

# If there is a lib/ld.so, use it
if [ -f "$CURDIR"/lib/ld.so ]; then
	echo "Using lib/ld.so"
	echo "Using binary: $BINARY"
	exec "$CURDIR"/lib/ld.so "$CURDIR"/$BINARY "$@"
fi

echo "Using binary: $BINARY"
exec "$CURDIR"/$BINARY "$@"

# We should never reach this point, however just in case we do, run fallback
exec "$CURDIR"/llama-cpp-fallback "$@"
