# Updating Prxy

A scheduled task checks the latest stable [CLIProxyAPI release](https://github.com/router-for-me/CLIProxyAPI/releases/latest) every six hours. To run the same check locally, use Git and an authenticated GitHub CLI. In a fresh clone of `john-ezra/prxy`, add the upstream remote once.

```bash
git remote add upstream https://github.com/router-for-me/CLIProxyAPI.git
```

Run the check from the Prxy repository root.

```bash
bash .github/scripts/check-upstream.sh
```

The check fetches `origin/main` and reports `current` if that branch contains the release commit. Otherwise it reports `available` with the new tag. The local checkout and installed version don't affect the result. Runtime model refreshes from [router-for-me/models](https://github.com/router-for-me/models) continue separately.

## Preparing a release for review

1. Confirm `origin` is the public `john-ezra/prxy` repository and `upstream` is `router-for-me/CLIProxyAPI`. Check for an existing update PR. Start a separate worktree on a new `upstream/vX.Y.Z` branch from `origin/main`.
2. Run `git merge --no-ff --no-commit refs/tags/vX.Y.Z`. Keep upstream Claude, Codex, shared account handling and supported protocol changes intact. Preserve Prxy's exclusions, including other providers, direct translation between Claude and Codex, and Docker. Keep the fork's agent instructions.
3. Review the entire diff, including clean merges. Use `git diff --cached --no-renames --diff-filter=A --name-only` to catch new files for removed providers. Check shared registration, workflows, dependencies, model data and request paths. Stop for review if a conflict would require redesigning proxy behavior.
4. Commit the merge locally. Run `git diff --check origin/main...HEAD` and `bash test/parity/verify.sh vX.Y.Z` with the actual tag. The script tests the committed tree, builds both servers with the same upstream version and model snapshot in temporary directories, and runs the comparison below. Go dependencies and the toolchain must already be cached.
5. Once the checks pass, push only the update branch and open a PR against `main` in `john-ezra/prxy`. Include the release, catalog commit, relevant changes, exclusions, conflict decisions and results. Use a **merge commit** when accepting the PR. Squashing or rebasing loses the upstream ancestry that the next check needs.

The scheduled task never merges a PR or changes the running server. Deployment requires a separate decision. For a deployment, keep the upstream version in `main.Version` because Claude can use it in outbound headers. Identify the Prxy build through `main.Commit`.

## Comparing provider requests

From the prxy repository root, run the Linux comparison with two server binaries built from the same upstream release and Go toolchain.

```bash
bash test/parity/run.sh /path/to/upstream-server /path/to/prxy-server
```

The script uses Go, Bubblewrap, iproute2 and OpenSSL. Both servers run in a temporary filesystem with loopback as the only network interface. The test provides synthetic accounts and a local HTTPS receiver. It uses each binary’s embedded catalogs. Build both with matching catalog sources.

The comparison covers every model advertised by the fixture accounts, native Claude and Codex traffic, T3 Code chat, tools, streaming, token counting, compaction, a Codex WebSocket turn, and quota failover with a follow-up request. Only prxy must reject requests that cross the two native protocols.

The test compares destinations, negotiated TLS settings, HTTP versions, parsed headers and exact request bodies. It checks the format of generated Claude request IDs and WebSocket nonces independently. Header capitalization and ordering, TLS handshake bytes, and live provider acceptance are outside this check. A failure exits nonzero without printing request bodies or credential values.
