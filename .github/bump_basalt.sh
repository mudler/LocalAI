#!/bin/bash
# Bump the Basalt pins in backend/go/basalt/Makefile.
#
# The basalt backend does not build the engine. It fetches the release archive
# upstream publishes for Linux x86_64 and Linux arm64. The Makefile pins the
# release tag (BASALT_VERSION), the commit of that tag (BASALT_COMMIT) and the
# SHA-256 of each Linux archive (BASALT_SHA256_<platform>). bump_deps.sh only
# handles one commit variable, hence this script.
#
# The newest release is taken only when it has both Linux archives. Each
# archive's SHA-256 comes from the release's release.json and must equal the
# digest GitHub computed for the uploaded asset; the commit must equal the one
# release.json names. Every check is a hard error. The pull request this opens
# is the review step.
#
# When nothing changes the script writes no output file, and the workflow opens
# no pull request.
set -xe

source "$(dirname "${BASH_SOURCE[0]}")/gh_curl.sh"

REPO=$1   # jesdga95/basalt
FILE=$2   # backend/go/basalt/Makefile
VAR=$3    # BASALT_VERSION (used for the output file names the workflow reads)

if [ -z "$REPO" ] || [ -z "$FILE" ] || [ -z "$VAR" ]; then
    echo "usage: $0 <repo> <makefile> <var-name>" >&2
    exit 1
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

gh_curl -H "Accept: application/vnd.github+json" \
    "https://api.github.com/repos/$REPO/releases/latest" > "$WORK/release.json"
LATEST=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["tag_name"])' "$WORK/release.json")
if ! [[ "$LATEST" =~ ^v[0-9][0-9.]*$ ]]; then
    echo "Refusing to bump: unexpected tag $LATEST" >&2
    exit 1
fi
gh_curl -L "https://github.com/$REPO/releases/download/$LATEST/release.json" > "$WORK/manifest.json"
COMMIT=$(gh_curl -H "Accept: application/vnd.github+json" \
    "https://api.github.com/repos/$REPO/commits/$LATEST" | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["sha"])')
if ! [[ "$COMMIT" =~ ^[0-9a-f]{40}$ ]]; then
    echo "Refusing to bump: expected a 40-char commit SHA for $REPO@$LATEST, got: $COMMIT" >&2
    exit 1
fi

python3 -I - "$FILE" "$WORK" "$REPO" "$LATEST" "$COMMIT" <<'PY'
import json, re, sys

makefile, work, repo, latest, commit = sys.argv[1:6]
release = json.load(open(f"{work}/release.json"))
manifest = json.load(open(f"{work}/manifest.json"))
if manifest.get("tag") != latest or manifest.get("commit") != commit:
    sys.exit(f"Refusing to bump: release.json names {manifest.get('tag')} {manifest.get('commit')}, not {latest} {commit}")
digests = {a["name"]: (a.get("digest") or "").removeprefix("sha256:") for a in release.get("assets", [])}
text = open(makefile).read()
orig = text

def get(name):
    m = re.search(rf"^{name}\?=(.*)$", text, re.M)
    return m.group(1).strip() if m else None

def put(name, value):
    global text
    text, n = re.subn(rf"^{name}\?=.*$", lambda _: f"{name}?={value}", text, flags=re.M)
    if n != 1:
        sys.exit(f"Could not find {name} in {makefile}")

for platform in ("linux_x64", "linux_arm64"):
    name = f"basalt-{latest}-{platform.replace('_', '-')}.tar.gz"
    entry = [a for a in manifest.get("assets", []) if a.get("name") == name]
    if len(entry) != 1:
        sys.exit(f"Refusing to bump: {latest} has no {name}")
    sha = entry[0]["sha256"]
    if not re.fullmatch(r"[0-9a-f]{64}", sha or "") or digests.get(name) != sha:
        sys.exit(f"Refusing to bump: release.json and the GitHub asset digest disagree for {name} ({sha} vs '{digests.get(name)}')")
    put(f"BASALT_SHA256_{platform}", sha)

current = get("BASALT_VERSION")
put("BASALT_VERSION", latest)
put("BASALT_COMMIT", commit)
if text == orig:
    print("Basalt pins are up to date; nothing to do")
    sys.exit(0)
open(makefile, "w").write(text)
msg = [f"Changes: https://github.com/{repo}/compare/{current}...{latest}", "",
       f"Release {latest} ({commit}): the Linux x86_64 and arm64 archives, with the SHA-256 their release.json lists.",
       "", "If the release changes Basalt's Python dependencies (pyproject.toml), update",
       "backend/go/basalt/requirements.txt in this pull request."]
open(f"{work}/message.txt", "w").write("\n".join(msg) + "\n")
PY

if [ ! -s "$WORK/message.txt" ]; then
    exit 0
fi

cp "$WORK/message.txt" "${VAR}_message.txt"
echo "${LATEST} (${COMMIT})" > "${VAR}_commit.txt"
