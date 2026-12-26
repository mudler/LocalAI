#!/bin/sh
# Checks the LocalAI extension at the end of its build, so a broken extension
# fails the build instead of booting without LocalAI. ROOT is the extension
# tree (default: the running system's root).
set -eu

ROOT=${ROOT:-}
fail() { echo "extension check failed: $*" >&2; exit 1; }

# The OS is a musl system: only a static binary runs on it.
bin=$ROOT/usr/bin/local-ai
[ -x "$bin" ] || fail "/usr/bin/local-ai is missing"
"$bin" --help >/dev/null 2>&1 || fail "/usr/bin/local-ai does not run"

# systemd merges only /usr from an extension.
if [ -n "$(find "$ROOT" -mindepth 1 -maxdepth 1 ! -name usr -print)" ]; then
  fail "files outside /usr: systemd ignores them in an extension"
fi

sysd=$ROOT/usr/lib/systemd/system
unit=$sysd/local-ai.service
[ -f "$unit" ] || fail "/usr/lib/systemd/system/local-ai.service is missing"
[ -L "$sysd/multi-user.target.wants/local-ai.service" ] ||
  fail "local-ai.service is not enabled (multi-user.target.wants link)"
# The extension is merged after the boot was planned, so only Upholds= starts
# the service at the first boot.
grep -qx 'Upholds=local-ai.service' "$sysd"/multi-user.target.d/*.conf 2>/dev/null ||
  fail "multi-user.target does not have Upholds=local-ai.service"

# The user is created by a oneshot, because systemd-sysusers.service has run
# before the extension is merged.
[ -f "$sysd/local-ai-sysusers.service" ] || fail "local-ai-sysusers.service is missing"
grep -qx 'Requires=local-ai-sysusers.service' "$unit" ||
  fail "local-ai.service does not require local-ai-sysusers.service"
grep -qx 'After=.*local-ai-sysusers.service.*' "$unit" ||
  fail "local-ai.service does not start after local-ai-sysusers.service"

sysusers=$ROOT/usr/lib/sysusers.d/local-ai.conf
[ -f "$sysusers" ] || fail "/usr/lib/sysusers.d/local-ai.conf is missing"
grep -q '^u localai ' "$sysusers" || fail "sysusers.d does not create the user localai"
for g in video render; do
  grep -qx "m localai $g" "$sysusers" || fail "user localai is not in group $g (GPU access)"
done

# The live ISO and recovery run from RAM: no models are downloaded there.
grep -qx 'ConditionPathExists=!/run/cos/live_mode' "$unit" || fail "local-ai.service runs on the live ISO"
grep -qx 'ConditionPathExists=!/run/cos/recovery_mode' "$unit" || fail "local-ai.service runs in recovery"

# LocalAI refuses to listen on every address without sign-in, and the
# appliance is reached over the network.
grep -qx 'Environment=LOCALAI_AUTH=true' "$unit" || fail "local-ai.service does not turn sign-in on"

echo "extension checks passed"
