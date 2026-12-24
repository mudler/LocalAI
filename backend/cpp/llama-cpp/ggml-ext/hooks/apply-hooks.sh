#!/bin/bash
# SPDX-License-Identifier: MIT
# Author: Ettore Di Giacinto <mudler@localai.io>
#
# apply-hooks.sh [--tests] [TREE]: put the files of the LocalAI ggml extension into a llama.cpp tree (patched, as prepare.sh leaves it
# after the series) and insert its hook lines. Run by prepare.sh. Fails, with the file and the anchor, when an upstream line
# that a hook sits next to is missing or not unique, so a pin bump that moves one stops the build here and not in a
# confusing compile error. Safe to run twice: a hook line that is there is not added again. With --tests it also puts the
# test cases into tests/test-backend-ops/other.cpp (prepare.sh does not: test builds only, like the test diffs of the patches).

set -euo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
EXT=$(cd "$HERE/.." && pwd)
TESTS=0
if [ "${1:-}" = "--tests" ]; then
    TESTS=1
    shift
fi
TREE=${1:-llama.cpp}

# shellcheck source=hooks.sh
. "$HERE/hooks.sh"

fail() {
    echo "localai ext: $*" >&2
    exit 1
}

hook() {
    local file=$TREE/$1 where=$2 anchor=$3 text=$4
    [ -f "$file" ] || fail "$1 does not exist in the tree: the hook '$text' has no place"
    if grep -qxF -- "$text" "$file"; then
        return 0
    fi
    local n
    n=$(grep -cxF -- "$anchor" "$file" || true)
    [ "$n" = 1 ] || fail "$1: the anchor line must exist exactly once, found $n: $anchor"
    local tmp=$file.localai-ext.tmp
    ANCHOR=$anchor TEXT=$text WHERE=$where awk '
        { if ($0 == ENVIRON["ANCHOR"] && ENVIRON["WHERE"] == "before") print ENVIRON["TEXT"];
          print;
          if ($0 == ENVIRON["ANCHOR"] && ENVIRON["WHERE"] == "after") print ENVIRON["TEXT"]; }' "$file" > "$tmp"
    cat "$tmp" > "$file"
    rm -f "$tmp"
}

[ -d "$TREE/ggml/src" ] || fail "$TREE is not a llama.cpp tree"

# the files: sources of the extension, copied with the names the build globs pick up
echo "$LOCALAI_EXT_FILES" | while read -r src dst; do
    [ -n "$src" ] || continue
    mkdir -p "$TREE/$(dirname "$dst")"
    cp "$EXT/$src" "$TREE/$dst"
done

# the CPU references are one file, included by ops.cpp in front of its table of internal ops
mkdir -p "$TREE/ggml/src/localai-ext"
cat "$EXT"/cpu/*.cpp > "$TREE/ggml/src/localai-ext/localai-ext-cpu.inc"

localai_ext_hooks

if [ "$TESTS" = 1 ]; then
    echo "$LOCALAI_EXT_TEST_FILES" | while read -r src dst; do
        [ -n "$src" ] || continue
        cp "$EXT/$src" "$TREE/$dst"
    done
    localai_ext_test_hooks
fi

echo "localai ext: files and hooks in place"
