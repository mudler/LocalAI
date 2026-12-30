#!/bin/bash
# Entry point of the llama-cpp-omni backend image. grpc-server is a static Go
# program and runs directly. llama-omni-server, which it starts, is dynamic:
# lib/ holds its libraries, and on Linux the loader the backend runs it with.
set -e

CURDIR=$(dirname "$(realpath "$0")")

if [ "$(uname)" = "Darwin" ]; then
	export DYLD_LIBRARY_PATH="$CURDIR/lib${DYLD_LIBRARY_PATH:+:$DYLD_LIBRARY_PATH}"
else
	export LD_LIBRARY_PATH="$CURDIR/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
fi

exec "$CURDIR"/grpc-server "$@"
