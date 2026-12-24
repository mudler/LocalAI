#!/bin/sh
# Checks the appliance image at the end of its build, so a broken image fails
# the build instead of booting without LocalAI. Runs inside the image.
set -eu

fail() { echo "appliance check failed: $*" >&2; exit 1; }

grep -Eq '^KAIROS_TRUSTED_BOOT="?false"?$' /etc/kairos-release ||
  fail "not a standard-boot Kairos image (KAIROS_TRUSTED_BOOT is not false)"

# Hadron is a musl system: only a static binary runs on it.
[ -x /usr/bin/local-ai ] || fail "/usr/bin/local-ai is missing"
/usr/bin/local-ai --help >/dev/null 2>&1 || fail "/usr/bin/local-ai does not run on this system"

id localai >/dev/null 2>&1 || fail "user localai is missing"
for g in video render; do
  id -nG localai | tr ' ' '\n' | grep -qx "$g" || fail "user localai is not in group $g (GPU access)"
done

unit=/usr/lib/systemd/system/local-ai.service
[ -f "$unit" ] || fail "$unit is missing"
[ -L /etc/systemd/system/multi-user.target.wants/local-ai.service ] ||
  fail "local-ai.service is not enabled"
# The live ISO and recovery run from RAM: no models are downloaded there.
grep -qx 'ConditionPathExists=!/run/cos/live_mode' "$unit" || fail "local-ai.service runs on the live ISO"
grep -qx 'ConditionPathExists=!/run/cos/recovery_mode' "$unit" || fail "local-ai.service runs in recovery"

# LocalAI refuses to listen on every address without sign-in, and the
# appliance is reached over the network.
grep -qx 'Environment=LOCALAI_AUTH=true' "$unit" || fail "local-ai.service does not turn sign-in on"

grep -q '/var/lib/local-ai' /system/oem/90_local-ai.yaml 2>/dev/null ||
  fail "/var/lib/local-ai is not made persistent"

# The appliance is presented as LocalAI. Kairos names the installed boot menu
# and the firmware boot entry after GRUB_ENTRY_NAME, and shows the motd and the
# branding texts on the console.
grep -qx 'GRUB_ENTRY_NAME="LocalAI"' /etc/kairos-release ||
  fail "the boot menu is not named LocalAI (GRUB_ENTRY_NAME in /etc/kairos-release)"
for f in /etc/motd /etc/kairos/branding/install_text /etc/kairos/branding/interactive_install_text \
  /etc/kairos/branding/recovery_text /etc/kairos/branding/reset_text; do
  [ -s "$f" ] || fail "$f is missing"
  if grep -qi 'welcome to kairos' "$f"; then fail "$f welcomes the user to Kairos"; fi
done
grep -q 'local-ai-{{ trunc 4 .MachineID }}' /system/oem/90_local-ai.yaml 2>/dev/null ||
  fail "the generated hostname is not local-ai-<id>"

echo "appliance checks passed"
