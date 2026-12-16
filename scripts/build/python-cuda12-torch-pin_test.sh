#!/bin/bash
# Regression test for CUDA 12 Python backends that resolve with
# UV_INDEX_STRATEGY=unsafe-best-match (issue #12356).
#
# With unsafe-best-match, uv takes the newest matching version from any index.
# An unpinned torch then resolves to the newest PyPI wheel, which is a CUDA 13
# build, even though requirements-cublas12.txt adds a CUDA 12 PyTorch index.
# The cuda12-voxcpm backend shipped torch 2.14+cu130 this way and produced noise
# instead of speech. A CUDA 12 backend in this mode must pin torch and
# torchaudio (when listed) to a +cu12x local version, which only the CUDA 12
# index carries, so the resolver cannot fall through to PyPI.
#
# Static check of the requirement files: needs only bash, grep and sed.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
failures=0
checked=0

fail() {
    echo "FAIL: $*" >&2
    failures=$((failures + 1))
}

# requirement_spec prints the requirement line of a package (comments and
# whitespace stripped), or nothing when the file does not list it.
requirement_spec() {
    local pkg=$1 file=$2
    sed -e 's/#.*$//' -e 's/[[:space:]]//g' "$file" |
        grep -iE "^${pkg}([=<>!~;\[]|$)" || true
}

for installer in "$repo_root"/backend/python/*/install.sh; do
    dir=$(dirname "$installer")
    name=$(basename "$dir")
    grep -qE '^[[:space:]]*export[[:space:]]+UV_INDEX_STRATEGY=unsafe-best-match' "$installer" || continue
    req="$dir/requirements-cublas12.txt"
    [ -f "$req" ] || continue
    checked=$((checked + 1))

    for pkg in torch torchaudio; do
        spec=$(requirement_spec "$pkg" "$req")
        if [ -z "$spec" ]; then
            [ "$pkg" = torch ] && fail "$name: $req does not list torch"
            continue
        fi
        if ! printf '%s\n' "$spec" | grep -qE "^${pkg}==[0-9][0-9.]*\+cu12[0-9]+$"; then
            fail "$name: $pkg must be pinned to a +cu12x build in $req, got '$spec'"
        fi
    done

    if ! grep -qE '^--(extra-)?index-url[[:space:]]+https://download\.pytorch\.org/whl/cu12[0-9]+[[:space:]]*$' "$req"; then
        fail "$name: $req must add a CUDA 12 PyTorch index"
    fi
done

if [ "$checked" -eq 0 ]; then
    fail "no CUDA 12 backend with UV_INDEX_STRATEGY=unsafe-best-match found; the test matches nothing"
fi

if [ "$failures" -gt 0 ]; then
    exit 1
fi
echo "PASS: $checked CUDA 12 best-match backend(s) pin torch to a CUDA 12 build"
