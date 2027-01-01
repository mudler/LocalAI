#!/bin/bash
#
# Assemble the backend image contents in package/:
#   strata          the Go backend (pure Go, no shared libraries)
#   run.sh          entry point; points the backend at everything below
#   strata-engine   launcher for the Strata engine (picks engines/<name>)
#   engines/<name>/ upstream engine package(s), each with its own CUDA / ROCm /
#                   oneAPI / Metal runtime and RUNPATH $ORIGIN
#   engines-<family>/<name>/
#                   the same targets for a family that runs on its own engine
#                   program, strata-<family> (see FAMILIES below): Tencent
#                   Hy4-Flash (hy4), Thinking Machines Inkling 2 Mini (inkling)
#                   and Meta Muse-Glimmer 1.5 30B (glimmer). A family listed in
#                   OPTIONAL_FAMILIES may be empty for a target (upstream
#                   publishes no package there).
#   python/         portable CPython with regex and jinja2
#   strata-src/     the Strata Python modules the tokenizer helper imports
#
# Everything under engines*/, python/ and strata-src/ comes from `make engine`.
# No GPU runtime is added from the build image: the engine packages already
# carry theirs, and a second copy would only add size and risk a mismatch.
#
# To add a family: add it to FAMILIES here, to STRATA_FAMILIES in the Makefile
# and to the launcher (strata-engine).

set -e

CURDIR=$(dirname "$(realpath "$0")")

# Families with their own engine program, strata-<family>, in engines-<family>/.
FAMILIES="hy4 inkling glimmer nemochonk"
OPTIONAL_FAMILIES="glimmer"

DIRS="engines python strata-src"
for f in $FAMILIES; do
	DIRS="engines-$f $DIRS"
done
for d in $DIRS; do
	if [ ! -d "$CURDIR/$d" ]; then
		echo "ERROR: $CURDIR/$d is missing, run 'make engine' first" >&2
		exit 1
	fi
done
if [ ! -x "$CURDIR/strata" ]; then
	echo "ERROR: $CURDIR/strata is missing, run 'make strata' first" >&2
	exit 1
fi
for d in engines $(for f in $FAMILIES; do case " $OPTIONAL_FAMILIES " in *" $f "*) ;; *) echo "engines-$f" ;; esac; done); do
	if [ -z "$(ls -A "$CURDIR/$d")" ]; then
		echo "ERROR: $CURDIR/$d is empty" >&2
		exit 1
	fi
done

rm -rf "$CURDIR/package"
mkdir -p "$CURDIR/package"

cp -avf "$CURDIR/strata" "$CURDIR/package/"
cp -avf "$CURDIR/run.sh" "$CURDIR/strata-engine" "$CURDIR/package/"
chmod +x "$CURDIR/package/run.sh" "$CURDIR/package/strata-engine"

# cp -a keeps the symlinks that the CUDA / ROCm library packages use.
cp -af "$CURDIR/engines" "$CURDIR/package/engines"
for f in $FAMILIES; do
	cp -af "$CURDIR/engines-$f" "$CURDIR/package/engines-$f"
done
cp -af "$CURDIR/python" "$CURDIR/package/python"
cp -af "$CURDIR/strata-src" "$CURDIR/package/strata-src"

# Drop the make stamps and caches; they are not needed at run time.
find "$CURDIR/package" -name '.stamp-*' -type f -delete
find "$CURDIR/package/python" -name '__pycache__' -type d -prune -exec rm -rf {} + 2>/dev/null || true

# Fail the build, not the first request, if an engine cannot be started.
for e in "$CURDIR"/package/engines/*/; do
	if [ ! -x "${e}strata" ]; then
		echo "ERROR: ${e}strata is not executable" >&2
		exit 1
	fi
done
for f in $FAMILIES; do
	for e in "$CURDIR"/package/engines-"$f"/*/; do
		[ -d "$e" ] || continue # an empty folder: the target has no package for this family
		if [ ! -x "${e}strata-$f" ]; then
			echo "ERROR: ${e}strata-$f is not executable" >&2
			exit 1
		fi
	done
done

echo "Packaging completed successfully"
ls -liah "$CURDIR/package/" "$CURDIR/package/engines/"
for f in $FAMILIES; do
	ls -liah "$CURDIR/package/engines-$f/"
done
