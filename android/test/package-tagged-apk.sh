#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
set -euo pipefail
android=$(cd "$(dirname "$0")/.." && pwd)
# Keep git rev-parse in the checkout, as it is in the release workflow.
work=$(mktemp -d "$android/package-test.XXXXXX")
trap 'rm -rf "$work"' EXIT
export APK="$work/dummy.apk" VERSION=5.0.0 VERSION_CODE=500000099
export NOTES_URL=https://github.com/mudler/LocalAI/releases/tag/v5.0.0
printf 'test APK\n' > "$APK"
for MODE in experimental signed; do
  mkdir "$work/$MODE"
  cd "$work/$MODE"
  APK_NAME=LocalAI-Android-experimental-debug-key.apk
  if [[ $MODE == signed ]]; then APK_NAME=LocalAI-Android.apk; fi
  export MODE APK_NAME
  bash "$android/scripts/package-tagged-apk.sh"
  cd out
  expected=("$APK_NAME" "$APK_NAME.sha256")
  if [[ $MODE == signed ]]; then expected+=(android-update.json); fi
  diff -u <(printf '%s\n' "${expected[@]}") <(find . -mindepth 1 -printf '%P\n' | LC_ALL=C sort)
  cmp "$APK" "$APK_NAME"
  sha256sum --check --strict "$APK_NAME.sha256"
  if [[ $MODE == signed ]]; then
    jq -e --arg digest "$(sha256sum "$APK" | cut -d' ' -f1)" --arg commit "$(git rev-parse HEAD)" \
      --argjson size "$(stat -c %s "$APK")" '
      .applicationId == "io.localai.client" and .apk == env.APK_NAME and
      .versionName == env.VERSION and .versionCode == (env.VERSION_CODE | tonumber) and
      .commit == $commit and .notesUrl == env.NOTES_URL and .size == $size and .sha256 == $digest
    ' android-update.json
  fi
done
