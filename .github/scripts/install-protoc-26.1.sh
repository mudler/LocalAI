#!/usr/bin/env bash
# The add-on fixtures require libprotoc 26.1 (not the Makefile version).
set -euo pipefail

cd "$RUNNER_TEMP"
curl -fsSL --retry 4 --retry-all-errors --connect-timeout 15 --max-time 120 \
  https://github.com/protocolbuffers/protobuf/releases/download/v26.1/protoc-26.1-linux-x86_64.zip -o protoc.zip
echo 'a7be2928c0454f132c599e25b79b7ad1b57663f2337d7f7e468a1d59b98ec1b0  protoc.zip' | sha256sum -c -
unzip -o protoc.zip bin/protoc -d protoc-26.1
"$RUNNER_TEMP/protoc-26.1/bin/protoc" --version
echo "$RUNNER_TEMP/protoc-26.1/bin" >> "$GITHUB_PATH"
