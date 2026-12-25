#!/bin/bash

# Script to copy the appropriate libraries based on architecture
# This script is used in the final stage of the Dockerfile

set -e

CURDIR=$(dirname "$(realpath $0)")
REPO_ROOT="${CURDIR}/../../.."

# libtrellis2.dylib links the CGAL print-remesh dependencies (GMP, MPFR)
# against absolute Homebrew install names. They exist on the build machine
# only, so on a user's Mac dlopen fails with "image not found". Copy every
# non-system dependency next to libtrellis2.dylib (its LC_RPATH is
# @loader_path) and rewrite the install names to @rpath/<leaf>.
# /bin/bash on macOS is 3.2: no associative arrays, so the seen-set is a string.
bundle_darwin_deps() {
    local vdir lib seen dep leaf src queue obj
    for vdir in "$CURDIR"/package/variants/*/; do
        lib="$vdir/libtrellis2.dylib"
        [ -e "$lib" ] || continue
        seen=" "
        queue="$lib"
        while [ -n "$queue" ]; do
            obj="${queue%%$'\n'*}"
            if [ "$queue" = "$obj" ]; then queue=""; else queue="${queue#*$'\n'}"; fi
            # otool -L: first line is the object itself, then "<path> (compat...)".
            for dep in $(otool -L "$obj" | awk 'NR > 1 { print $1 }'); do
                case "$dep" in
                    /usr/lib/*|/System/*|@*|[!/]*) continue ;;
                esac
                leaf=$(basename "$dep")
                case "$seen" in *" $leaf "*) ;; *)
                    seen="$seen$leaf "
                    src=$(realpath "$dep")
                    cp -fL "$src" "$vdir/$leaf"
                    chmod u+w "$vdir/$leaf"
                    install_name_tool -id "@rpath/$leaf" "$vdir/$leaf"
                    queue="$queue$vdir$leaf"$'\n'
                    echo "Bundled $dep -> $vdir$leaf"
                    ;;
                esac
                install_name_tool -change "$dep" "@rpath/$leaf" "$obj"
            done
            # Make sure the bundled copies can find each other (mpfr -> gmp).
            if ! otool -l "$obj" | grep -q 'path @loader_path '; then
                install_name_tool -add_rpath @loader_path "$obj"
            fi
        done
        # Fail the build instead of shipping a library that cannot load.
        for obj in "$lib" "$vdir"/*.dylib; do
            if otool -L "$obj" | awk 'NR > 1 { print $1 }' | grep '^/' | grep -v -e '^/usr/lib/' -e '^/System/'; then
                echo "Error: $obj still has non-system absolute dependencies" >&2
                exit 1
            fi
            # Rewriting install names invalidates the arm64 ad-hoc signature.
            codesign --force --sign - "$obj"
        done
    done
}

# Create lib directory
mkdir -p $CURDIR/package/lib

# Each CPU variant keeps its libtrellis2 + libggml* set in its own directory
# (their sonames collide across variants); run.sh selects one at startup.
cp -a $CURDIR/variants $CURDIR/package/
cp -avf $CURDIR/trellis2cpp $CURDIR/package/
cp -fv $CURDIR/run.sh $CURDIR/package/

# Detect architecture and copy appropriate libraries
if [ -f "/lib64/ld-linux-x86-64.so.2" ]; then
    # x86_64 architecture
    echo "Detected x86_64 architecture, copying x86_64 libraries..."
    cp -arfLv /lib64/ld-linux-x86-64.so.2 $CURDIR/package/lib/ld.so
    cp -arfLv /lib/x86_64-linux-gnu/libc.so.6 $CURDIR/package/lib/libc.so.6
    cp -arfLv /lib/x86_64-linux-gnu/libgcc_s.so.1 $CURDIR/package/lib/libgcc_s.so.1
    cp -arfLv /lib/x86_64-linux-gnu/libstdc++.so.6 $CURDIR/package/lib/libstdc++.so.6
    cp -arfLv /lib/x86_64-linux-gnu/libm.so.6 $CURDIR/package/lib/libm.so.6
    cp -arfLv /lib/x86_64-linux-gnu/libgomp.so.1 $CURDIR/package/lib/libgomp.so.1
    cp -arfLv /lib/x86_64-linux-gnu/libdl.so.2 $CURDIR/package/lib/libdl.so.2
    cp -arfLv /lib/x86_64-linux-gnu/librt.so.1 $CURDIR/package/lib/librt.so.1
    cp -arfLv /lib/x86_64-linux-gnu/libpthread.so.0 $CURDIR/package/lib/libpthread.so.0
elif [ -f "/lib/ld-linux-aarch64.so.1" ]; then
    # ARM64 architecture
    echo "Detected ARM64 architecture, copying ARM64 libraries..."
    cp -arfLv /lib/ld-linux-aarch64.so.1 $CURDIR/package/lib/ld.so
    cp -arfLv /lib/aarch64-linux-gnu/libc.so.6 $CURDIR/package/lib/libc.so.6
    cp -arfLv /lib/aarch64-linux-gnu/libgcc_s.so.1 $CURDIR/package/lib/libgcc_s.so.1
    cp -arfLv /lib/aarch64-linux-gnu/libstdc++.so.6 $CURDIR/package/lib/libstdc++.so.6
    cp -arfLv /lib/aarch64-linux-gnu/libm.so.6 $CURDIR/package/lib/libm.so.6
    cp -arfLv /lib/aarch64-linux-gnu/libgomp.so.1 $CURDIR/package/lib/libgomp.so.1
    cp -arfLv /lib/aarch64-linux-gnu/libdl.so.2 $CURDIR/package/lib/libdl.so.2
    cp -arfLv /lib/aarch64-linux-gnu/librt.so.1 $CURDIR/package/lib/librt.so.1
    cp -arfLv /lib/aarch64-linux-gnu/libpthread.so.0 $CURDIR/package/lib/libpthread.so.0
elif [ $(uname -s) = "Darwin" ]; then
    echo "Detected Darwin"
    bundle_darwin_deps
else
    echo "Error: Could not detect architecture"
    exit 1
fi

# Package GPU libraries based on BUILD_TYPE
# The GPU library packaging script will detect BUILD_TYPE and copy appropriate GPU libraries
GPU_LIB_SCRIPT="${REPO_ROOT}/scripts/build/package-gpu-libs.sh"
if [ -f "$GPU_LIB_SCRIPT" ]; then
    echo "Packaging GPU libraries for BUILD_TYPE=${BUILD_TYPE:-cpu}..."
    source "$GPU_LIB_SCRIPT" "$CURDIR/package/lib"
    package_gpu_libs
fi

echo "Packaging completed successfully"
ls -liah $CURDIR/package/
ls -liah $CURDIR/package/lib/
