#!/bin/bash

# Builds a pure-Go (CGO_ENABLED=0) backend as a native windows/amd64 OCI image
# tar. The Windows counterpart of scripts/build/golang-darwin.sh, for backends
# that link no C/C++ code. Run from the repo root under the MSYS2 shell of
# .github/workflows/backend_build_windows.yml (go on PATH, protoc from the
# mingw-w64-ucrt-x86_64-protobuf package):
#
#   BACKEND=localai-proxy bash scripts/build/golang-windows.sh
#
# The backend directory must ship a run.ps1 launcher (the Windows mirror of
# run.sh, see backend/go/localai-proxy/run.ps1). The image carries
# <backend>.exe, run.ps1 and the run.sh stub that keeps gallery discovery and
# validation uniform with the other platforms.
set -eux

: "${BACKEND:?BACKEND must name a directory under backend/go/}"
BACKEND_DIR="backend/go/${BACKEND}"
PLATFORMARCH="${PLATFORMARCH:-windows/amd64}"
IMAGE_NAME="${IMAGE_NAME:-localai/${BACKEND}-windows}"
OUTPUT_TAR="${OUTPUT_TAR:-./backend-images/${BACKEND}.tar}"
STAGE="$(pwd)/build/windows-${BACKEND}"

for f in run.ps1 run.sh; do
  if [ ! -f "${BACKEND_DIR}/${f}" ]; then
    echo "ERROR: ${BACKEND_DIR}/${f} is missing; a Windows image needs it." >&2
    exit 1
  fi
done

# pkg/grpc/proto/*.pb.go is gitignored; regenerate it (what `make protogen-go`
# does on Linux) with the plugin versions the Makefile pins.
GO_PLUGIN_DIR="$(go env GOPATH)/bin"
[ -x "$GO_PLUGIN_DIR/protoc-gen-go.exe" ] || \
  go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.34.2
[ -x "$GO_PLUGIN_DIR/protoc-gen-go-grpc.exe" ] || \
  go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@1958fcbe2ca8bd93af633f11e97d44e567e945af
mkdir -p pkg/grpc/proto
protoc --experimental_allow_proto3_optional -Ibackend/ \
  --go_out=pkg/grpc/proto/ --go_opt=paths=source_relative \
  --go-grpc_out=pkg/grpc/proto/ --go-grpc_opt=paths=source_relative \
  --plugin=protoc-gen-go="$GO_PLUGIN_DIR/protoc-gen-go.exe" \
  --plugin=protoc-gen-go-grpc="$GO_PLUGIN_DIR/protoc-gen-go-grpc.exe" \
  backend/backend.proto
mkdir -p pkg/motion/proto
protoc -Ipkg/motion/proto \
  --go_out=pkg/motion/proto --go_opt=paths=source_relative \
  --plugin=protoc-gen-go="$GO_PLUGIN_DIR/protoc-gen-go.exe" \
  pkg/motion/proto/motion.proto

rm -rf "$STAGE"
mkdir -p "$STAGE" backend-images
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o "$STAGE/${BACKEND}.exe" "./${BACKEND_DIR}"
cp "${BACKEND_DIR}/run.ps1" "${BACKEND_DIR}/run.sh" "$STAGE/"
ls -la "$STAGE"

# local-ai.exe is only the tool that assembles the OCI tar; the react-ui dist
# it embeds is stubbed (it never serves the UI here), as in
# llama-cpp-windows.sh. Always build local-ai.exe, never run a bare ./local-ai.
mkdir -p core/http/react-ui/dist
[ -f core/http/react-ui/dist/index.html ] || touch core/http/react-ui/dist/index.html
[ -f local-ai.exe ] || CGO_ENABLED=0 go build -o local-ai.exe ./cmd/local-ai
./local-ai.exe util create-oci-image \
  "$STAGE/." \
  --output "$OUTPUT_TAR" \
  --image-name "$IMAGE_NAME" \
  --platform "$PLATFORMARCH"

rm -rf "$STAGE"
