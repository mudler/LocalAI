#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Called only from the published-release or post-catalog tag jobs.
set -euo pipefail
shopt -s inherit_errexit
: "${GH_REPO:?}" "${TAG:?}" "${SHA:?}"
[[ "$GITHUB_REF" == "refs/tags/$TAG" && "$SHA" =~ ^[0-9a-f]{40}$ ]] || exit 1
api="repos/$GH_REPO"
scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT

# Only a 404 means the other event has not happened. Auth, network and API
# errors must fail the job rather than masquerade as a successful deferral.
optional_get() {
    if gh api "$1" 2>"$scratch/error" >"$scratch/response"; then
        cat "$scratch/response"
    elif grep -q '(HTTP 404)' "$scratch/error"; then
        echo null
    else
        cat "$scratch/error" >&2
        return 1
    fi
}

public_release() {
    release=$(optional_get "$api/releases/tags/$TAG")
    if [[ "$release" == null ]] || jq -e '.draft == true' <<<"$release" >/dev/null; then
        echo "No published release for $TAG; nothing to finalize." >&2
        return 0
    fi
    jq -e --arg tag "$TAG" '.tag_name == $tag and .draft == false and .published_at != null' <<<"$release" >/dev/null
    # target_commitish can be a branch name; peel the actual tag instead.
    obj=$(gh api "$api/git/ref/tags/$TAG" --jq '.object')
    while [[ $(jq -r '.type' <<<"$obj") == tag ]]; do
        obj=$(gh api "$api/git/tags/$(jq -er '.sha' <<<"$obj")" --jq '.object')
    done
    jq -e --arg sha "$SHA" '.type == "commit" and .sha == $sha' <<<"$obj" >/dev/null || {
        echo "Release tag $TAG no longer points at $SHA" >&2; exit 1;
    }
    jq -er '.id' <<<"$release"
}

case "${1:-}" in
resolve)
    release_id=$(public_release)
    [[ -n "$release_id" ]] || exit 0
    case "$GITHUB_EVENT_NAME" in
    push) run=$GITHUB_RUN_ID ;; # needs.catalog.result == success
    release)
        # The catalog job is gated on refs/tags/v*, unlike head_branch, which
        # does not distinguish a tag from a branch with the same short name.
        runs=$(gh api --paginate -X GET "$api/actions/workflows/addons-package.yml/runs" \
            -f event=push -f branch="$TAG" -f head_sha="$SHA" -F per_page=100 |
            jq -r --arg tag "$TAG" --arg sha "$SHA" '.workflow_runs[] | select(.event == "push" and .head_branch == $tag and .head_sha == $sha) | .id')
        run=
        for candidate in $runs; do
            jobs=$(gh api --paginate "$api/actions/runs/$candidate/jobs?filter=latest&per_page=100" |
                jq -s 'any(.[].jobs[]; .name == "render the release catalog" and .conclusion == "success")')
            if [[ "$jobs" == true ]]; then run=$candidate; break; fi
        done
        if [[ -z "$run" ]]; then echo "No successful tag catalog for $TAG at $SHA yet."; exit 0; fi ;;
    *) exit 1 ;;
    esac
    echo "Finalizing release $release_id from tag catalog run $run ($TAG at $SHA)"
    printf 'run=%s\nrelease_id=%s\n' "$run" "$release_id" >> "$GITHUB_OUTPUT"
    ;;
aliases)
    current=$(public_release)
    [[ -n "$current" && "$current" == "${RELEASE_ID:?}" ]] || exit 1
    # Keep channel.sh authoritative for semver and prerelease policy. Also
    # require GitHub's currently designated latest release, under the alias lock.
    newest=$(optional_get "$api/releases/latest")
    if [[ $(jq -r '.id' <<<"$newest") == "$current" ]] && jq -e '.prerelease == false' <<<"$newest" >/dev/null; then
        decision=$(sh scripts/addons/channel.sh --event release --ref "$GITHUB_REF" --sha "$SHA")
        sed -n 's/^aliases=//p' <<<"$decision"
    fi
    ;;
attach)
    current=$(public_release)
    [[ -n "$current" && "$current" == "${RELEASE_ID:?}" ]] || exit 1
    name=addons-index.yaml
    asset=$(gh api --paginate "$api/releases/$current/assets?per_page=100" | jq -r --arg name "$name" '.[] | select(.name == $name) | .id')
    if [[ -n "$asset" ]]; then
        gh api -H 'Accept: application/octet-stream' "$api/releases/assets/$asset" >"$scratch/existing"
        cmp "index/$name" "$scratch/existing" || { echo "Refusing to replace different $name on $TAG" >&2; exit 1; }
        echo "$name already attached with identical content"
    else
        # Bind the write to the checked release ID, not another tag lookup.
        # POST is create-only: a competing upload cannot replace an asset.
        gh api -X POST -H 'Content-Type: application/yaml' --input "index/$name" \
            "https://uploads.github.com/$api/releases/$current/assets?name=$name" --silent
    fi
    ;;
*) echo 'expected resolve, aliases or attach' >&2; exit 2 ;;
esac
