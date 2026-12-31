#!/bin/bash
#
# Assemble a backend directory for tests/e2e-backends (BACKEND_BINARY mode)
# that uses the stub engine instead of the real one:
#   basalt, run.sh     the real backend binary and entry point
#   engine/bin/basalt  launcher for e2e/stub_engine.py (run.sh picks it up)
#   engine/data, engine/serve, engine/tools
#                      Basalt's Python modules (BASALT_ROOT)
#   model.basalt       a tiny synthetic model file (e2e/make_pack.py)
# BASALT_PYTHON must have the packages of requirements.txt.

set -e

CURDIR=$(realpath "$(dirname "$(realpath "$0")")/..")
OUT="$CURDIR/package-stub"
ROOT=${BASALT_ROOT:?set BASALT_ROOT to a Basalt tree}
PY=${BASALT_PYTHON:-python3}

for f in "$CURDIR/basalt" "$ROOT/serve/service.py"; do
	if [ ! -e "$f" ]; then
		echo "ERROR: $f is missing" >&2
		exit 1
	fi
done

rm -rf "$OUT"
mkdir -p "$OUT/engine/bin" "$OUT/python/bin"
cp "$CURDIR/basalt" "$CURDIR/run.sh" "$OUT/"
cp -r "$ROOT/data" "$ROOT/serve" "$ROOT/tools" "$OUT/engine/"
cp "$CURDIR/e2e/stub_engine.py" "$OUT/stub_engine.py"
printf '#!/bin/sh\nexec python3 "%s/stub_engine.py" "$@"\n' "$OUT" >"$OUT/engine/bin/basalt"
# run.sh puts python/bin first in PATH; the helper runs "python3" from there.
# A wrapper, not a link, so a virtual environment's Python finds its packages.
printf '#!/bin/sh\nexec "%s" "$@"\n' "$(command -v "$PY")" >"$OUT/python/bin/python3"
chmod +x "$OUT/run.sh" "$OUT/basalt" "$OUT/engine/bin/basalt" "$OUT/python/bin/python3"
"$PY" "$CURDIR/e2e/make_pack.py" "$ROOT" "$OUT/model.basalt"
echo "Stub package ready: $OUT/run.sh (model: $OUT/model.basalt)"
