#!/bin/bash
# Darwin/Metal build for the ds4 backend: backend/go/ds4's Makefile builds the
# Go backend and upstream's ds4-server and ds4 for Metal, then otool -L
# bundles the dylibs they link outside the system, and the result becomes an
# OCI tar that `local-ai backends install` can consume.
set -ex

IMAGE_NAME="${IMAGE_NAME:-localai/ds4-darwin}"

make -C backend/go/ds4 build

rm -rf build/darwin
mkdir -p build/darwin backend-images
# -a keeps ds4-worker a link to ds4.
cp -a backend/go/ds4/package/. build/darwin/
mkdir -p build/darwin/lib

# Walk dylibs via otool -L and bundle anything that isn't a system framework.
for file in build/darwin/ds4-server build/darwin/ds4; do
    LIBS="$(otool -L "$file" | awk 'NR > 1 { system("echo " $1) } ' | xargs echo)"
    for lib in $LIBS; do
        if [[ "$lib" == *.dylib ]] && [[ -e "$lib" ]]; then
            cp -rvf "$lib" build/darwin/lib
        fi
    done
done

echo "Bundled libraries:"
ls -la build/darwin/lib

# Build an OCI image tar (with manifest.json) that `local-ai backends install`
# can consume - mirrors llama-cpp-darwin.sh. The previously referenced
# scripts/build/oci-pack.sh helper was never added to the tree, so the
# plain-tar fallback produced a manifest-less tarball the installer rejects
# with "file manifest.json not found in tar".
PLATFORMARCH="${PLATFORMARCH:-darwin/arm64}"

./local-ai util create-oci-image \
        build/darwin/. \
        --output ./backend-images/ds4.tar \
        --image-name "$IMAGE_NAME" \
        --platform "$PLATFORMARCH"

rm -rf build/darwin
