#!/bin/bash
# Bundle the backend, libtinyasr, the runtime libraries, and what GPL-3.0 asks
# to travel with the binary: the licence text, the exact source commit and the
# source of the library itself.
set -e

CURDIR=$(dirname "$(realpath "$0")")
: "${TINYASR_VERSION:?set by the Makefile}" "${TINYASR_REPO:?set by the Makefile}"
SRC="$CURDIR/sources/tinyasr"

mkdir -p "$CURDIR/package/lib" "$CURDIR/package/licenses"

cp -avf "$CURDIR/tinyasr" "$CURDIR/run.sh" "$CURDIR/package/"
if [ "$(uname)" = "Darwin" ]; then
	cp -avf "$CURDIR/libtinyasr.dylib" "$CURDIR/package/lib/"
else
	cp -avf "$CURDIR/libtinyasr.so" "$CURDIR/package/lib/"
fi

cp -f "$SRC/LICENSE" "$CURDIR/package/licenses/LICENSE.GPL-3.0"
tar -C "$SRC" -czf "$CURDIR/package/licenses/tinyasr-source-$TINYASR_VERSION.tar.gz" \
	Cargo.toml LICENSE README.md include src
cat >"$CURDIR/package/licenses/NOTICE" <<NOTICE
This backend package contains TinyASR, licensed under the GNU General Public
License version 3 or later (LICENSE.GPL-3.0). The package as a whole is
distributed under that licence.

TinyASR source: $TINYASR_REPO
Exact commit:   $TINYASR_REPO/tree/$TINYASR_VERSION
A copy of the sources compiled into libtinyasr is in
tinyasr-source-$TINYASR_VERSION.tar.gz next to this file. They were built,
unmodified, with:
  cargo rustc --release --lib --features c-api --crate-type cdylib

The gRPC server around the library is part of LocalAI (MIT), source in
backend/go/tinyasr of https://github.com/mudler/LocalAI
NOTICE

source "$CURDIR/../../../scripts/build/package-system-libs.sh" "$CURDIR/package/lib" ""

echo "Packaging completed successfully"
ls -l "$CURDIR/package/" "$CURDIR/package/lib/" "$CURDIR/package/licenses/"
