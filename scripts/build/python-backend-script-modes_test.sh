#!/bin/bash
# Regression test for issue #9162: the entry scripts of the Python backends
# must be executable.
#
# LocalAI makes run.sh executable before it starts a backend, but install.sh,
# test.sh and protogen.sh are run by hand, for example `./install.sh` inside a
# container to rebuild a backend environment. Some of them were committed
# without the executable bit and failed with "Permission denied". The backend
# images copy the files with their git mode, so the mode in git is what users
# get.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$repo_root"

if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    echo "SKIP: not a git checkout, file modes cannot be checked"
    exit 0
fi

bad=$(git ls-files -s -- 'backend/python/*/install.sh' 'backend/python/*/run.sh' \
        'backend/python/*/test.sh' 'backend/python/*/protogen.sh' \
        'backend/python/common/template/*.sh' |
    awk '$1 != "100755" { print $4 }')

if [ -n "$bad" ]; then
    echo "FAIL: these Python backend scripts are not executable in git (fix with git update-index --chmod=+x):" >&2
    printf '  %s\n' $bad >&2
    exit 1
fi
echo "PASS: Python backend entry scripts are executable"
