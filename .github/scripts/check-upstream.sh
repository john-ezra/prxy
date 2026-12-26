#!/usr/bin/env bash
# Compare the private branch with the latest stable release, independently of the working tree.
set -euo pipefail

tag=$(gh api repos/router-for-me/CLIProxyAPI/releases/latest --jq '.tag_name')
if [[ ! $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Unexpected upstream release tag" >&2
    exit 1
fi

git fetch --quiet --no-tags --no-write-fetch-head origin refs/heads/prxy:refs/remotes/origin/prxy
git fetch --quiet --no-tags --no-write-fetch-head upstream "refs/tags/$tag:refs/tags/$tag"
if git merge-base --is-ancestor "refs/tags/$tag" origin/prxy; then
    echo "current $tag"
else
    status=$?
    if [[ $status != 1 ]]; then exit "$status"; fi
    echo "available $tag"
fi
