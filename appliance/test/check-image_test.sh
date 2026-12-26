#!/bin/sh
# Tests appliance/check-image.sh against fixture roots built from the real
# appliance/rootfs tree. Run from the repository root: sh appliance/test/check-image_test.sh
set -u

repo=$(pwd)
failed=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

digest=$(printf '%064d' 0 | tr 0 a)
ref="oci://ghcr.io/mudler/localai-appliance-extension@sha256:$digest"

# fixture <name> [<install reference>]: a root with the appliance files and the
# install config the Dockerfile writes. Without a reference there is no install: block.
fixture() {
  t="$tmp/$1"
  mkdir -p "$t/etc/kairos"
  cp -a "$repo/appliance/rootfs/." "$t/"
  printf 'KAIROS_TRUSTED_BOOT="false"\nGRUB_ENTRY_NAME="LocalAI"\n' >"$t/etc/kairos-release"
  {
    printf '#cloud-config\nfail_on_bundles_errors: true\nextensions:\n  ignore_signatures: true\n'
    if [ -n "${2:-}" ]; then printf 'install:\n  extensions:\n    - %s\n' "$2"; fi
  } >"$t/etc/kairos/90_local-ai.yaml"
  echo "$t"
}

run() {
  err=$(ROOT="$1" sh "$repo/appliance/check-image.sh" 2>&1 >/dev/null)
  status=$?
}

expect_pass() {
  if [ "$status" -ne 0 ]; then echo "FAIL $1: exit $status: $err"; failed=1; else echo "ok   $1"; fi
}

expect_fail() {
  if [ "$status" -ne 1 ]; then
    echo "FAIL $1: exit $status, want 1"; failed=1
  elif ! printf '%s' "$err" | grep -q -- "$2"; then
    echo "FAIL $1: stderr '$err' does not contain '$2'"; failed=1
  else
    echo "ok   $1"
  fi
}

t=$(fixture digest "$ref"); run "$t"
expect_pass passes_with_digest_reference

t=$(fixture embedded); run "$t"
expect_pass passes_embedded

t=$(fixture tag "oci://ghcr.io/mudler/localai-appliance-extension:master"); run "$t"
expect_fail fails_with_tag_reference 'pinned by digest'

t=$(fixture https "https://example.com/local-ai.sysext.raw"); run "$t"
expect_fail fails_with_https_reference 'pinned by digest'

t=$(fixture two "$ref"); printf '    - %s\n' "$ref" >>"$t/etc/kairos/90_local-ai.yaml"; run "$t"
expect_fail fails_with_two_references 'at most one'

t=$(fixture nofail "$ref"); sed -i '/^fail_on_bundles_errors/d' "$t/etc/kairos/90_local-ai.yaml"; run "$t"
expect_fail fails_without_fail_on_bundles_errors 'fail_on_bundles_errors'

t=$(fixture nosig "$ref"); sed -i '/ignore_signatures/d' "$t/etc/kairos/90_local-ai.yaml"; run "$t"
expect_fail fails_without_ignore_signatures 'ignore_signatures'

t=$(fixture binary); mkdir -p "$t/usr/bin"; : >"$t/usr/bin/local-ai"; run "$t"
expect_fail fails_with_localai_in_image 'belongs in the extension'

t=$(fixture motd); echo 'Welcome to Kairos' >"$t/etc/motd"; run "$t"
expect_fail fails_with_kairos_motd 'welcomes the user to Kairos'

t=$(fixture nopersist); rm "$t/system/oem/90_local-ai.yaml"; run "$t"
expect_fail fails_without_persistence '/var/lib/local-ai is not made persistent'

exit "$failed"
