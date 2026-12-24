#!/bin/bash
# Entry point of the ds4 backend image. grpc-server is a static Go program
# and runs directly. ds4-server and ds4, which it starts, are dynamic: lib/
# holds their libraries, and on Linux the loader the backend runs them with.
set -e

CURDIR=$(dirname "$(realpath "$0")")

if [ "$(uname)" = "Darwin" ]; then
	export DYLD_LIBRARY_PATH="$CURDIR/lib${DYLD_LIBRARY_PATH:+:$DYLD_LIBRARY_PATH}"
else
	export LD_LIBRARY_PATH="$CURDIR/lib${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
fi

exec "$CURDIR"/grpc-server "$@"
