#!/bin/bash
# Regression test for backend/python/common/libbackend.sh (issues #9162, #10720).
#
# The LocalAI runtime images do not ship uv, so running a backend's install.sh
# inside a container stopped at "uv: command not found". libbackend.sh now
# installs uv with the backend Python's pip when uv is missing, but only on the
# install paths: starting a backend must never bootstrap anything.
#
# Runs libbackend.sh with a PATH that has no uv and a stub python3 whose
# "-m pip install --target DIR uv" drops a stub uv into DIR/bin.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
lib="$repo_root/backend/python/common/libbackend.sh"

WORK=$(cd "$(mktemp -d)" && pwd -P)
trap 'rm -rf "$WORK"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

# A PATH with the basic tools and without uv, whatever the host has installed.
mkdir -p "$WORK/sysbin"
for tool in bash sh env cat chmod mkdir rm dirname basename realpath uname sed grep head mktemp ln; do
    src=$(command -v "$tool") || fail "missing host tool $tool"
    ln -s "$src" "$WORK/sysbin/$tool"
done

mkdir -p "$WORK/pybin"
cat > "$WORK/pybin/python3" <<'STUB'
#!/bin/bash
echo "python3 $*" >> "$CALL_LOG"
if [ "$1" = "-m" ] && [ "$2" = "pip" ] && [ "$3" = "install" ]; then
    [ "${PIP_FAILS:-}" = 1 ] && exit 1
    target=""
    prev=""
    for a in "$@"; do
        [ "$prev" = "--target" ] && target=$a
        prev=$a
    done
    [ -n "$target" ] || exit 98
    mkdir -p "$target/bin"
    printf '#!/bin/bash\necho "uv $*" >> "$CALL_LOG"\n' > "$target/bin/uv"
    chmod +x "$target/bin/uv"
    exit 0
fi
exit 97
STUB
chmod +x "$WORK/pybin/python3"

# run_case BACKEND_DIR SNIPPET: source libbackend.sh from BACKEND_DIR and run SNIPPET.
run_case() {
    local dir=$1 snippet=$2
    mkdir -p "$dir"
    (
        cd "$dir"
        env -i HOME="$WORK" PATH="$WORK/pybin:$WORK/sysbin" CALL_LOG="$CALL_LOG" \
            PIP_FAILS="${PIP_FAILS:-}" USE_PIP="${USE_PIP:-}" \
            bash -c "set -euo pipefail; source '$lib'; $snippet"
    )
}

# 1. Missing uv on an install path: bootstrap once, then uv resolves to it.
CALL_LOG="$WORK/case1.log"; : > "$CALL_LOG"
dir="$WORK/case1/backend"
out=$(run_case "$dir" '_ensureUv; command -v uv; uv pip install foo; _ensureUv') ||
    fail "bootstrap case failed: $out"
printf '%s\n' "$out" | grep -qx "$dir/.uv-bootstrap/bin/uv" ||
    fail "uv was not put on PATH from the bootstrap dir: $out"
[ "$(grep -c -- '-m pip install' "$CALL_LOG")" = 1 ] ||
    fail "expected exactly one pip install of uv: $(cat "$CALL_LOG")"
grep -q -- "--target $dir/.uv-bootstrap uv" "$CALL_LOG" ||
    fail "uv was not installed into the backend dir: $(cat "$CALL_LOG")"
grep -qx "uv pip install foo" "$CALL_LOG" || fail "bootstrapped uv was not used"
echo "PASS: missing uv is bootstrapped into the backend dir"

# 2. installRequirements reaches the bootstrap when the venv already exists.
CALL_LOG="$WORK/case2.log"; : > "$CALL_LOG"
dir="$WORK/case2/backend"
mkdir -p "$dir/venv/bin"
echo "x" > "$dir/requirements.txt"
run_case "$dir" 'runProtogen() { :; }; installRequirements' >/dev/null 2>&1 ||
    fail "installRequirements failed: $(cat "$CALL_LOG")"
grep -q -- '-m pip install .*--target' "$CALL_LOG" || fail "installRequirements did not bootstrap uv"
grep -q "^uv pip install --requirement $dir/requirements.txt" "$CALL_LOG" ||
    fail "requirements were not installed with the bootstrapped uv: $(cat "$CALL_LOG")"
echo "PASS: installRequirements bootstraps uv"

# 3. Starting a backend (existing venv) never bootstraps uv.
CALL_LOG="$WORK/case3.log"; : > "$CALL_LOG"
dir="$WORK/case3/backend"
mkdir -p "$dir/venv/bin"
run_case "$dir" 'ensureVenv' >/dev/null 2>&1 || fail "ensureVenv failed"
[ ! -s "$CALL_LOG" ] || fail "ensureVenv with an existing venv ran: $(cat "$CALL_LOG")"
[ ! -e "$dir/.uv-bootstrap" ] || fail "ensureVenv with an existing venv bootstrapped uv"
echo "PASS: an existing venv does not bootstrap uv"

# 4. USE_PIP=true never bootstraps uv.
CALL_LOG="$WORK/case4.log"; : > "$CALL_LOG"
USE_PIP=true run_case "$WORK/case4/backend" '_ensureUv' >/dev/null 2>&1 || fail "USE_PIP case failed"
[ ! -s "$CALL_LOG" ] || fail "USE_PIP=true bootstrapped uv: $(cat "$CALL_LOG")"
echo "PASS: USE_PIP=true does not bootstrap uv"

# 5. A failed bootstrap stops with a message that names the way out.
CALL_LOG="$WORK/case5.log"; : > "$CALL_LOG"
if out=$(PIP_FAILS=1 run_case "$WORK/case5/backend" '_ensureUv; echo after' 2>&1); then
    fail "failed bootstrap did not stop the script: $out"
fi
printf '%s\n' "$out" | grep -q "Could not install uv" || fail "no error message: $out"
printf '%s\n' "$out" | grep -q "local-ai backends install" || fail "message does not name the reinstall: $out"
printf '%s\n' "$out" | grep -qx after && fail "script continued after a failed bootstrap"
echo "PASS: a failed bootstrap stops with a clear message"
