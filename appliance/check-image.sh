#!/bin/sh
# Checks the appliance image at the end of its build, so a broken image fails
# the build instead of booting wrongly. Runs inside the image. ROOT is the
# directory to check, empty for the running system; the tests point it at a
# fixture tree.
set -eu

ROOT=${ROOT:-}

fail() { echo "appliance check failed: $*" >&2; exit 1; }

grep -Eq '^KAIROS_TRUSTED_BOOT="?false"?$' "$ROOT/etc/kairos-release" ||
  fail "not a standard-boot Kairos image (KAIROS_TRUSTED_BOOT is not false)"

# LocalAI is a system extension, merged into /usr at boot. In the image it
# would be shadowed by the extension, or run twice.
for f in /usr/bin/local-ai /usr/lib/systemd/system/local-ai.service; do
  [ ! -e "$ROOT$f" ] || fail "$f is in the OS image; LocalAI belongs in the extension"
done

# The installer fetches the extension named here and the installed system
# merges it. A failed fetch must stop the install, and the reference must pin
# one exact build.
cfg="$ROOT/etc/kairos/90_local-ai.yaml"
[ -f "$cfg" ] || fail "/etc/kairos/90_local-ai.yaml is missing"
grep -qx 'fail_on_bundles_errors: true' "$cfg" ||
  fail "fail_on_bundles_errors is not true in /etc/kairos/90_local-ai.yaml"
grep -Eq '^ +ignore_signatures: true$' "$cfg" ||
  fail "extensions.ignore_signatures is not true in /etc/kairos/90_local-ai.yaml"
entries=$(grep -Ec '^ *- ' "$cfg" || true)
[ "$entries" -le 1 ] || fail "at most one install.extensions entry is allowed in /etc/kairos/90_local-ai.yaml"
if [ "$entries" -eq 1 ]; then
  grep -Eq '^ *- oci://[a-z0-9./-]+@sha256:[0-9a-f]{64}$' "$cfg" ||
    fail "the install.extensions entry is not an oci:// reference pinned by digest"
fi

grep -q '/var/lib/local-ai' "$ROOT/system/oem/90_local-ai.yaml" 2>/dev/null ||
  fail "/var/lib/local-ai is not made persistent"

# The appliance is presented as LocalAI. Kairos names the installed boot menu
# and the firmware boot entry after GRUB_ENTRY_NAME, and shows the motd and the
# branding texts on the console.
grep -qx 'GRUB_ENTRY_NAME="LocalAI"' "$ROOT/etc/kairos-release" ||
  fail "the boot menu is not named LocalAI (GRUB_ENTRY_NAME in /etc/kairos-release)"
for f in /etc/motd /etc/kairos/branding/install_text /etc/kairos/branding/interactive_install_text \
  /etc/kairos/branding/recovery_text /etc/kairos/branding/reset_text; do
  [ -s "$ROOT$f" ] || fail "$f is missing"
  if grep -qi 'welcome to kairos' "$ROOT$f"; then fail "$f welcomes the user to Kairos"; fi
done
grep -q 'local-ai-{{ trunc 4 .MachineID }}' "$ROOT/system/oem/90_local-ai.yaml" 2>/dev/null ||
  fail "the generated hostname is not local-ai-<id>"

echo "appliance checks passed"
