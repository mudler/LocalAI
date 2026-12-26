#!/usr/bin/env bash
# Build ggml's CPU backend variants (libggml-cpu-*.so) on their own, with plain gcc.
#
# The variants do not depend on the GPU backend: each one is a dlopen-able module
# that links only libggml-base. So they are built once per architecture here, in
# a stage on a plain toolchain, and copied into every llama-cpp image. The GPU
# image then compiles only its own backend and the loader, with the CPU backend
# switched off (-DGGML_CPU=OFF), so icpx and hipcc never see ggml-cpu sources.
#
# It runs in two steps, each in its own stage:
#
#   llama-cpp-cpu-variants.sh source <backend/cpp/llama-cpp> <tree>
#     Fetch the pinned llama.cpp, apply the patch series and the ggml extension as
#     prepare.sh does, and keep only the ggml sources that the CPU backend needs. The
#     variants must have the same patches as the GPU tree: a patch can add a tensor
#     type or an operation, and the CPU backend of an unpatched tree aborts on it.
#   llama-cpp-cpu-variants.sh build <tree> <output dir>
#     Compile the variants.
#
# Most patches change only the GPU backends or the server. The tree of the first step
# is then the same, so BuildKit reuses the compiled layer of the second.
set -euxo pipefail

step=${1:?source or build}
from=${2:?input directory is required}
out=${3:?output directory is required}

if [ "$step" = source ]; then
  version=$(sed -n 's/^LLAMA_VERSION?=//p' "$from/Makefile" | head -n 1)
  repo=$(sed -n 's/^LLAMA_REPO?=//p' "$from/Makefile" | head -n 1)
  [ -n "$version" ] && [ -n "$repo" ] || { echo "no pin or LLAMA_REPO in $from/Makefile" >&2; exit 1; }

  src=$(mktemp -d)
  cd "$src"
  git init -q
  git remote add origin "$repo"
  attempt=1
  until git fetch -q --depth 1 origin "$version"; do
    [ "$attempt" -lt 3 ] || { echo "git fetch failed after $attempt attempts" >&2; exit 1; }
    sleep $((attempt * 3))
    attempt=$((attempt + 1))
  done
  git checkout -q FETCH_HEAD

  for patch in "$from"/patches/*.patch; do
    patch -p1 < "$patch"
  done
  bash "$from/ggml-ext/hooks/apply-hooks.sh" "$src"

  mkdir -p "$out"
  sh "$from/cpu-source-hash.sh" "$src" > "$out/CPU_SOURCE_HASH"
  echo "$version" > "$out/LLAMA_VERSION"
  cp -r ggml "$out/"
  find "$out/ggml/src" -mindepth 1 -maxdepth 1 -type d -name 'ggml-*' ! -name ggml-cpu -exec rm -rf {} +
  # ggml alone, as a subdirectory: a standalone ggml build needs files that llama.cpp
  # does not carry.
  printf '%s\n' 'cmake_minimum_required(VERSION 3.14)' 'project(cpu-variants C CXX)' \
    'add_subdirectory(ggml)' > "$out/CMakeLists.txt"
  rm -rf "$src"
  exit 0
fi

[ "$step" = build ] || { echo "unknown step $step" >&2; exit 1; }
mkdir -p "$out"

# Same flags as a single-tree build of llama.cpp: shared ggml, backends as modules, every
# variant of the table, no host-specific tuning.
build=$(mktemp -d)
cmake -S "$from" -B "$build" \
  -DCMAKE_BUILD_TYPE=Release \
  -DBUILD_SHARED_LIBS=ON \
  -DGGML_BACKEND_DL=ON \
  -DGGML_CPU_ALL_VARIANTS=ON \
  -DGGML_NATIVE=OFF \
  -DCMAKE_SKIP_BUILD_RPATH=ON \
  -DGGML_LLAMAFILE=ON \
  -DGGML_BUILD_TESTS=OFF \
  -DGGML_BUILD_EXAMPLES=OFF \
  -DCMAKE_C_COMPILER_LAUNCHER=ccache \
  -DCMAKE_CXX_COMPILER_LAUNCHER=ccache
cmake --build "$build" --config Release -j "$(nproc)" --target ggml

find "$build" -name 'libggml-cpu-*.so' -exec cp -av {} "$out"/ \;
cp "$from/LLAMA_VERSION" "$from/CPU_SOURCE_HASH" "$out"/

# The package runs on the loader and libc bundled from the GPU builder image (for
# example Ubuntu 22.04 on JetPack), which can be older than this stage. A variant that
# needs a newer glibc or libstdc++ would fail to load there, so refuse to ship one.
# The limits are those of Ubuntu 22.04.
check_max() { # <symbol prefix> <limit> <file>
  local need
  need=$(objdump -T "$3" | grep -o "$1_[0-9.]*" | sed "s/^$1_//" | sort -uV | tail -n 1)
  if [ -n "$need" ] && [ "$(printf '%s\n%s\n' "$need" "$2" | sort -V | tail -n 1)" != "$2" ]; then
    echo "$3 needs $1 $need, newer than the allowed $2" >&2
    exit 1
  fi
}
for f in "$out"/libggml-cpu-*.so; do
  check_max GLIBC "${CPU_VARIANTS_MAX_GLIBC:-2.35}" "$f"
  check_max GLIBCXX "${CPU_VARIANTS_MAX_GLIBCXX:-3.4.30}" "$f"
  check_max CXXABI "${CPU_VARIANTS_MAX_CXXABI:-1.3.13}" "$f"
done
ls -la "$out"
