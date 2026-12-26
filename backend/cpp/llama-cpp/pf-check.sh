#!/bin/bash
# pf-check.sh: check the prefill framework (patches/0134 and the families on
# top of it) after a bump of LLAMA_VERSION.
#
#   1. a fresh llama.cpp tree at LLAMA_VERSION gets the whole patch series with
#      prepare.sh; any fuzz or offset-free failure stops the check;
#   2. every hook marked "LocalAI 0134" is in its upstream file, and the
#      upstream-file diff of 0134 stays at 60 lines or less;
#   3. CUDA build of test-backend-ops with the test diffs of the framework;
#   4. the PF_ test cases pass with LLAMA_LOCALAI_PREFILL_FUSION at 0 and at 1,
#      and with 1 every family fires at least once.
#
# Needs git, a CUDA toolkit and a CUDA GPU. Usage, from this directory:
#   ./pf-check.sh [work dir, default a new temporary dir] [CUDA architectures, default native]
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
WORK=${1:-$(mktemp -d -t pf-check.XXXXXX)}
ARCHS=${2:-native}
VERSION=$(sed -n 's/^LLAMA_VERSION?=//p' "$HERE/Makefile")
REPO=$(sed -n 's/^LLAMA_REPO?=//p' "$HERE/Makefile")
fail() { echo "pf-check: FAIL: $*" >&2; exit 1; }

echo "pf-check: llama.cpp $VERSION in $WORK"
mkdir -p "$WORK"
[ -z "$(ls -A "$WORK")" ] || fail "$WORK is not empty"
mkdir -p "$WORK/backend"
tar -C "$HERE" --exclude=./llama.cpp --exclude="./build*" -cf - . | tar -C "$WORK/backend" -xf -
rm -rf "$WORK/backend/llama.cpp"
git init -q "$WORK/backend/llama.cpp"
git -C "$WORK/backend/llama.cpp" fetch -q --depth 1 "$REPO" "$VERSION"
git -C "$WORK/backend/llama.cpp" checkout -q FETCH_HEAD
mkdir -p "$WORK/backend/llama.cpp/tools/grpc-server"

# 1. The series applies as it is: prepare.sh stops on a failed hunk; a hunk
# that needed fuzz means the patch must be refreshed.
(cd "$WORK/backend" && bash prepare.sh) > "$WORK/prepare.log" 2>&1 || { tail -20 "$WORK/prepare.log"; fail "prepare.sh"; }
if grep -qi "fuzz" "$WORK/prepare.log"; then
    grep -i -B3 "fuzz" "$WORK/prepare.log" | head -40
    fail "a patch applied with fuzz; refresh it"
fi
T="$WORK/backend/llama.cpp"
[ -s "$T/ggml/src/ggml-cuda/localai-pf-families.inc" ] || fail "prepare.sh listed no prefill family"
echo "pf-check: families: $(tr '\n' ' ' < "$T/ggml/src/ggml-cuda/localai-pf-families.inc")"

# 2. The hooks.
hooks() { grep -c "LocalAI 0134" "$T/ggml/src/ggml-cuda/$1" || true; }
for spec in common.cuh:2 fusion.cu:2 ggml-cuda.cu:8 mmq.cu:3; do
    f=${spec%%:*}; want=${spec##*:}; got=$(hooks "$f")
    [ "$got" -ge "$want" ] || fail "$f has $got hook lines marked LocalAI 0134, want $want"
done
up=$(awk '/^diff --git/{f=$0; up=($0 !~ /\/localai-[^\/]*$/)} up && /^[-+]/ && !/^(\+\+\+|---)/{n++} END{print n+0}' "$HERE/patches/0134-cuda-prefill-framework.patch")
echo "pf-check: 0134 changes $up lines of upstream files"
[ "$up" -le 60 ] || fail "0134 changes $up lines of upstream files (limit 60)"

# 3. Build.
for d in "$HERE"/patches/tests/{0134,0139,0337}-*.diff; do
    [ -e "$d" ] || continue
    patch -d "$T" -p1 -F0 --quiet < "$d" || fail "test diff $(basename "$d")"
done
cmake -S "$T" -B "$T/build" -DGGML_CUDA=ON -DCMAKE_CUDA_ARCHITECTURES="$ARCHS" -DCMAKE_BUILD_TYPE=Release \
    -DLLAMA_BUILD_TESTS=ON -DLLAMA_BUILD_SERVER=OFF -DLLAMA_CURL=OFF -DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF > "$WORK/cmake.log" 2>&1 || fail "cmake (see $WORK/cmake.log)"
cmake --build "$T/build" --target test-backend-ops -j "$(nproc)" > "$WORK/build.log" 2>&1 || { grep -n -A6 "error" "$WORK/build.log" | head -40; fail "build"; }

# 4. The PF_ cases, with the framework off and on.
TBO="$T/build/bin/test-backend-ops"
ops=$("$TBO" list 2>/dev/null | grep -o 'PF_[A-Z0-9_]*' | sort -u || true)
[ -n "$ops" ] || ops=$(grep -ho 'PF_[A-Z0-9_]*' "$T"/tests/localai-pf-*.inc | sort -u)
for pf in 0 1; do
    for op in $ops; do
        log="$WORK/tbo-$op-$pf.log"
        LLAMA_LOCALAI_PREFILL_FUSION=$pf LLAMA_LOCALAI_PF_TRACE=1 "$TBO" test -b CUDA0 -o "$op" > "$log" 2>&1 || { grep -E "FAIL|ERR" "$log" | head; fail "$op with LLAMA_LOCALAI_PREFILL_FUSION=$pf"; }
        echo "pf-check: $op pf=$pf ok, fires $(grep -c 'localai-pf: fired' "$log" || true)"
    done
done
while read -r line; do
    fam=$(echo "$line" | sed -n 's/^LOCALAI_PF_FAMILY(\(.*\))$/\1/p')
    [ -n "$fam" ] || continue
    cat "$WORK"/tbo-*-1.log | grep -q "localai-pf: fired $fam " || fail "family $fam never fired in the PF_ cases"
done < "$T/ggml/src/ggml-cuda/localai-pf-families.inc"
echo "pf-check: ok"
