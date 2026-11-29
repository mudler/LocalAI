#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Run from android/ after verifying the package and certificate.
set -euo pipefail
mkdir out
cp "$APK" "out/$APK_NAME"
(cd out && sha256sum "$APK_NAME" > "$APK_NAME.sha256")
case "$MODE" in
  experimental) exit 0 ;; # Never offer a debug-key APK to the updater.
  signed) ;;
  *) echo "unknown release mode: $MODE" >&2; exit 1 ;;
esac
node "$(dirname "$0")/write-manifest.mjs" \
  --app-id io.localai.client \
  --version-name "$VERSION" \
  --version-code "$VERSION_CODE" \
  --apk "out/$APK_NAME" \
  --name "$APK_NAME" \
  --commit "$(git rev-parse HEAD)" \
  --notes-url "$NOTES_URL" \
  --out out/android-update.json
