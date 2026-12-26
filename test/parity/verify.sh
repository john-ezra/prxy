#!/usr/bin/env bash
# Exercise a committed merge without changing either checkout's embedded catalogs.
set -euo pipefail
if [[ $# != 1 || ! $1 =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Usage: bash test/parity/verify.sh vX.Y.Z" >&2
    exit 2
fi

cd "$(git rev-parse --show-toplevel)"
release=$(git rev-parse --verify "refs/tags/$1^{commit}")
candidate=$(git rev-parse HEAD)
if ! git merge-base --is-ancestor "$release" "$candidate"; then
    echo "Candidate does not contain $1" >&2
    exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/reference" "$tmp/candidate"
git archive "$release" | tar -xC "$tmp/reference"
git archive "$candidate" | tar -xC "$tmp/candidate"
export GOPROXY=off GOFLAGS=-mod=readonly

cd "$tmp/candidate"
printf 'Candidate %s, upstream %s (%s)\n' "$candidate" "$1" "$release"
go test ./...

# Fetch once so a catalog change between builds cannot produce a false mismatch.
git init -q
bash .github/scripts/refresh-model-catalogs.sh
echo "Catalog commit $(git rev-parse FETCH_HEAD)"
catalog=internal/registry/models
cp "$catalog/models.json" "$catalog/codex_client_models.json" "$tmp/reference/$catalog/"
for tree in reference candidate; do
    (cd "$tmp/$tree" && go build -trimpath -buildvcs=false -ldflags="-X main.Version=${1#v}" -o "$tmp/$tree-server" ./cmd/server)
done
bash test/parity/run.sh "$tmp/reference-server" "$tmp/candidate-server"
