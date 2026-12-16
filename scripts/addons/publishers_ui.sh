#!/bin/sh
# SPDX-License-Identifier: MIT
# Prepare the current tree with scripts/addons/prepare.sh --integration first.
set -eu
cd "$(dirname "$0")/../.."
root=$PWD
work=$(mktemp -d)
server=''
trap 'if [ -n "$server" ]; then kill "$server" 2>/dev/null || :; wait "$server" 2>/dev/null || :; fi; rm -rf "$work"' EXIT
export ADDONS_PUBLISHER_USERS="$work/users.json"
ADDONS_PUBLISHER_LEGACY=$(node -p "require('node:crypto').randomBytes(24).toString('hex')")
export ADDONS_PUBLISHER_LEGACY
# No package is enabled or run: the fixture requires one catalog entry and
# an executable, so use the already built mock backend for its unused payload.
mkdir "$work/catalog"
cp -R tests/addons/fixture/ui/bare "$work/catalog/"
backend="$root/tests/e2e/mock-backend/mock-backend"
tests/e2e-ui/ui-test-server --mock-backend="$backend" --host=127.0.0.1 --port=0 --port-file="$work/port" \
  --addons-fixture="$work/catalog" --addon-executable="$backend" --fixture-out="$ADDONS_PUBLISHER_USERS" \
  --fixture-legacy-key="$ADDONS_PUBLISHER_LEGACY" >"$work/server.log" 2>&1 &
server=$!
i=0
until [ -s "$work/port" ]; do
  i=$((i + 1))
  if ! kill -0 "$server" 2>/dev/null || [ "$i" -gt 90 ]; then tail -30 "$work/server.log" >&2; exit 1; fi
  sleep 1
done
ADDONS_UI_URL="http://127.0.0.1:$(cat "$work/port")"; export ADDONS_UI_URL
cd core/http/react-ui
./node_modules/.bin/playwright test --config playwright.publishers.config.js
