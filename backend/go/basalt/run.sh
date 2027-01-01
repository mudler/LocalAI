#!/bin/bash
set -e

CURDIR=$(dirname "$(realpath "$0")")

# The engine, Basalt's Python modules and the Python that runs the helper all
# ship inside this backend. The model options engine_path and basalt_root still
# override them.
export BASALT_ENGINE_PATH="${BASALT_ENGINE_PATH:-$CURDIR/engine/bin/basalt}"
export BASALT_ROOT="${BASALT_ROOT:-$CURDIR/engine}"
export PATH="$CURDIR/python/bin:$PATH"
# cuBLAS and the C++ runtime the engine needs, copied from the build image.
export LD_LIBRARY_PATH="$CURDIR/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

exec "$CURDIR"/basalt "$@"
