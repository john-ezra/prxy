#!/usr/bin/env bash
# Compare the published main branch with the latest stable release, regardless of the local checkout.
set -euo pipefail

tag=$(gh api repos/router-for-me/CLIProxyAPI/releases/latest --jq '.tag_name')
if [[ ! $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Unexpected upstream release tag" >&2
    exit 1
fi

git fetch --quiet --no-tags --no-write-fetch-head origin refs/heads/main:refs/remotes/origin/main
git fetch --quiet --no-tags --no-write-fetch-head upstream "refs/tags/$tag:refs/tags/$tag"
if git merge-base --is-ancestor "refs/tags/$tag" origin/main; then
    echo "current $tag"
else
    status=$?
    if [[ $status != 1 ]]; then exit "$status"; fi
    echo "available $tag"
fi
