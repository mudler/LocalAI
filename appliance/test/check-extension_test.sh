#!/bin/sh
# Tests appliance/extension/check-extension.sh against fixture trees built from
# the real extension tree. Run from the repository root: sh appliance/test/check-extension_test.sh
set -u

repo=$(pwd)
failed=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

unit=usr/lib/systemd/system/local-ai.service

# fixture <name>: a copy of the extension tree with a stub binary.
fixture() {
  t="$tmp/$1"
  mkdir -p "$t"
  cp -a "$repo/appliance/extension/rootfs/." "$t/"
  mkdir -p "$t/usr/bin"
  printf '#!/bin/sh\nexit 0\n' >"$t/usr/bin/local-ai"
  chmod +x "$t/usr/bin/local-ai"
  echo "$t"
}

# run <tree>: runs the check, sets status and err.
run() {
  err=$(ROOT="$1" sh "$repo/appliance/extension/check-extension.sh" 2>&1 >/dev/null)
  status=$?
}

# expect_fail <case> <text>: the last run failed with <text> on stderr.
expect_fail() {
  if [ "$status" -ne 1 ]; then
    echo "FAIL $1: exit $status, want 1"; failed=1
  elif ! printf '%s' "$err" | grep -q -- "$2"; then
    echo "FAIL $1: stderr '$err' does not contain '$2'"; failed=1
  else
    echo "ok   $1"
  fi
}

t=$(fixture pass); run "$t"
if [ "$status" -eq 0 ]; then echo "ok   passes_on_the_real_tree"; else echo "FAIL passes_on_the_real_tree: $err"; failed=1; fi

t=$(fixture nobin); rm "$t/usr/bin/local-ai"; run "$t"
expect_fail fails_without_binary '/usr/bin/local-ai is missing'

t=$(fixture badbin); printf '#!/bin/sh\nexit 1\n' >"$t/usr/bin/local-ai"; run "$t"
expect_fail fails_when_binary_does_not_run 'does not run'

t=$(fixture nowants); rm "$t/usr/lib/systemd/system/multi-user.target.wants/local-ai.service"; run "$t"
expect_fail fails_without_wants_link 'not enabled'

t=$(fixture noupholds); rm -r "$t/usr/lib/systemd/system/multi-user.target.d"; run "$t"
expect_fail fails_without_upholds 'Upholds'

t=$(fixture nosysusers); rm "$t/usr/lib/systemd/system/local-ai-sysusers.service"; run "$t"
expect_fail fails_without_sysusers_unit 'local-ai-sysusers'

t=$(fixture norequires); sed -i '/^Requires=local-ai-sysusers.service$/d' "$t/$unit"; run "$t"
expect_fail fails_without_sysusers_requires 'local-ai-sysusers'

t=$(fixture live); sed -i '/live_mode/d' "$t/$unit"; run "$t"
expect_fail fails_when_unit_runs_on_live_iso 'live ISO'

t=$(fixture recovery); sed -i '/recovery_mode/d' "$t/$unit"; run "$t"
expect_fail fails_when_unit_runs_in_recovery 'recovery'

t=$(fixture noauth); sed -i '/^Environment=LOCALAI_AUTH=true$/d' "$t/$unit"; run "$t"
expect_fail fails_without_auth 'sign-in'

t=$(fixture nogpu); sed -i '/m localai render/d' "$t/usr/lib/sysusers.d/local-ai.conf"; run "$t"
expect_fail fails_without_gpu_groups 'render'

t=$(fixture outside); mkdir -p "$t/etc"; echo x >"$t/etc/foo"; run "$t"
expect_fail fails_on_files_outside_usr 'outside /usr'

exit "$failed"
