#!/bin/bash
# Guards the strata backend packaging, offline.
#
# backend/go/strata/Makefile pins a Strata release and fetches a prebuilt engine
# package per target. Three things have to stay true, and none of them shows up
# until a release image is built:
#
#   1. Every pin is well formed (40-hex commit, 64-hex SHA-256 values).
#   2. Every build the CI matrix asks for maps to an engine package, and every
#      package the Makefile knows is used by some matrix entry. A matrix entry
#      with no package would build an image that cannot start.
#   3. A target Strata does not support (cpu, vulkan, Jetson) is refused with a
#      message, not built into an empty image.
#   4. Every package of the engine has a matching pin in every other family
#      (Hy4-Flash, Inkling, Muse-Glimmer, NemoChonk), with the file name upstream publishes;
#      the bump script, package.sh and the launcher know each of them, and the
#      bump script also reads the families that are not wired yet.
set -euo pipefail

REPO_ROOT=$(dirname "$(dirname "$(dirname "$(realpath "$0")")")")
DIR="$REPO_ROOT/backend/go/strata"
MATRIX="$REPO_ROOT/.github/backend-matrix.yml"

failures=0
fail() {
    echo "FAIL: $*"
    failures=$((failures + 1))
}

# The version a family pins for a package, read from the Makefile, so a Strata
# bump does not break the file-name checks below.
pin_version() {
    sed -n "s/^STRATA_$1_VERSION_$2?=//p" "$DIR/Makefile"
}

if ! make -C "$DIR" -s check-pins >/dev/null 2>&1; then
    fail "make check-pins reports a malformed pin"
fi

# What the Makefile would ship for a build: BUILD_TYPE, CUDA major, uname -m.
packages_for() {
    make -C "$DIR" -s print-packages BUILD_TYPE="$1" CUDA_MAJOR_VERSION="$2" UNAME_M="$3" UNAME_S=Linux
}

expect() {
    local want="$1" got
    shift
    got=$(packages_for "$@")
    [ "$got" = "$want" ] || fail "BUILD_TYPE=$1 CUDA=$2 arch=$3: want '$want', got '$got'"
}

expect "linux_x86_64_cuda_cuda12" cublas 12 x86_64
expect "linux_x86_64_cuda_cuda13" cublas 13 x86_64
expect "linux_aarch64_cuda_cuda13" cublas 13 aarch64
expect "linux_x86_64_hip_rx9070 linux_x86_64_hip_rx7900 linux_x86_64_hip_rx6000 linux_x86_64_hip_halo" hipblas "" x86_64
expect "linux_x86_64_sycl" intel "" x86_64
# Not supported by Strata: no package, so `make engine` must refuse.
expect "" "" "" x86_64
expect "" vulkan "" x86_64
expect "" cublas 12 aarch64
expect "" hipblas "" aarch64
expect "" intel "" aarch64

if make -C "$DIR" -s engine-packages BUILD_TYPE=vulkan UNAME_S=Linux UNAME_M=x86_64 >/dev/null 2>&1; then
    fail "make engine-packages accepted BUILD_TYPE=vulkan"
fi

# The packages of every target the matrix builds, one key each.
all_packages="$(packages_for cublas 12 x86_64) $(packages_for cublas 13 x86_64) $(packages_for cublas 13 aarch64) \
    $(packages_for hipblas "" x86_64) $(packages_for intel "" x86_64) $(make -C "$DIR" -s print-packages UNAME_S=Darwin UNAME_M=arm64)"

# The families that run on their own engine program (Hy4-Flash, Inkling 2 Mini,
# Muse-Glimmer, NemoChonk; upstream publishes Glimmer for every target since Strata v0.2.42,
# SYCL included): one pin set per package, file names like upstream's, the bump
# script reads them, and `make engine` fetches them into engines-<name>/ with the
# program strata-<name>. Each entry is PINPREFIX:name:Label.
for fam in HY4:hy4:Hy4 INKLING:inkling:Inkling GLIMMER:glimmer:Glimmer NEMOCHONK:nemochonk:NemoChonk; do
    IFS=: read -r prefix name label <<<"$fam"
    for pkg in $all_packages; do
        for var in TAG VERSION SHA256; do
            grep -q "^STRATA_${prefix}_${var}_${pkg}?=" "$DIR/Makefile" || fail "no STRATA_${prefix}_${var}_${pkg} pin"
        done
    done
    version=$(pin_version "$prefix" linux_x86_64_cuda_cuda12)
    [ -n "$version" ] || fail "no STRATA_${prefix}_VERSION_linux_x86_64_cuda_cuda12 pin"
    want="strata-${name}-${version}-linux-x86_64-cuda-cuda12.tar.gz"
    got=$(make -C "$DIR" -s "print-asset-${name}" PKG=linux_x86_64_cuda_cuda12)
    [ "$got" = "$want" ] || fail "$label asset name: want '$want', got '$got'"
    plan=$(make -C "$DIR" -n engine BUILD_TYPE=cublas CUDA_MAJOR_VERSION=12 UNAME_S=Linux UNAME_M=x86_64)
    if ! grep -q "strata-${name}-${version}-linux-x86_64-cuda-cuda12.tar.gz.*engines-${name} strata-${name}" <<<"$plan"; then
        fail "make engine does not fetch the $label package into engines-${name}"
    fi
    plan_sycl=$(make -C "$DIR" -n engine BUILD_TYPE=intel UNAME_S=Linux UNAME_M=x86_64)
    sycl_version=$(pin_version "$prefix" linux_x86_64_sycl)
    if ! grep -q "strata-${name}-${sycl_version}-linux-x86_64-sycl.tar.gz.*engines-${name} strata-${name}" <<<"$plan_sycl"; then
        fail "make engine does not fetch the $label package for SYCL"
    fi
    grep -q "\"${prefix}\": (\"strata-${name}\"" "$REPO_ROOT/.github/bump_strata.sh" || fail "bump_strata.sh does not read the $label packages"
    grep -q "^FAMILIES=.*\b${name}\b" "$DIR/package.sh" || fail "package.sh does not ship engines-${name}"
    sed -n '/^case "${STRATA_ENGINE_FAMILY/,/^esac/p' "$DIR/strata-engine" | grep -q "\b${name}\b" || fail "strata-engine does not know the $label family"
done
# The Python sources of the Inkling and Muse families are fetched with the others.
grep -q 'inkling_tokenizer.py' "$DIR/Makefile" && grep -q 'inkling_dialect.py' "$DIR/Makefile" || fail "make engine-source does not fetch the Inkling Python sources"
grep -q 'muse_dialect.py' "$DIR/Makefile" || fail "make engine-source does not fetch the Muse Python sources"

# The bump script already reads the families the backend does not drive yet, so the
# day their pins are added the bot moves them (no pins yet: it skips them).
for prefix in DSV41:strata-dsv41 NEMOCHONK:strata-nemochonk Q4LITE:strata-q4-lite LING32:strata-ling32; do
    grep -q "\"${prefix%%:*}\": (\"${prefix#*:}\"" "$REPO_ROOT/.github/bump_strata.sh" || fail "bump_strata.sh does not read the ${prefix%%:*} packages"
done
# Shared Python sources for those families are fetched too (see engine-source).
for f in nemochonk_tokenizer.py nemochonk_images.py nemochonk_family.py qwen4_tok_intake.py ling32_tokenizer.py; do
    grep -q "$f" "$DIR/Makefile" || fail "make engine-source does not fetch $f"
done

# Every strata matrix entry must resolve to a package.
entries=$(python3 -I - "$MATRIX" <<'PY'
import sys, yaml
m = yaml.safe_load(open(sys.argv[1]))
for e in m["include"]:
    if e["backend"] == "strata":
        arch = "aarch64" if e["platforms"] == "linux/arm64" else "x86_64"
        print(e["build-type"], e["cuda-major-version"] or "-", arch, e["tag-suffix"])
PY
)
[ -n "$entries" ] || fail "no strata entries in the Linux matrix"
while read -r bt cuda arch suffix; do
    [ "$cuda" = "-" ] && cuda=""
    got=$(packages_for "$bt" "$cuda" "$arch")
    [ -n "$got" ] || fail "matrix entry $suffix (BUILD_TYPE=$bt CUDA=$cuda $arch) has no engine package"
done <<<"$entries"

if [ "$failures" -gt 0 ]; then
    echo "$failures failure(s)"
    exit 1
fi
echo "ok"
