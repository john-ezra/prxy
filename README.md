# Prxy

Prxy is my stripped-down fork of [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI). It gives me one local proxy for Claude Code and Codex, with OAuth login and routing across multiple accounts.

I cut what I don't use: proxy support for other providers, direct translation between the Claude and Codex APIs, and Docker. Claude uses `/v1/messages`, and Codex uses `/v1/responses` over HTTP or WebSocket. Both support `/v1/chat/completions`, streaming, tool calls, and image input.

## Run locally

Build from the repository root with Go 1.26.10 or later.

```sh
go build -o cli-proxy-api ./cmd/server
```

Copy [config.example.yaml](config.example.yaml) to `config.yaml` and set `server.host` to `127.0.0.1` to keep Prxy local. Replace the example keys under `access.api-keys` with your own key. Clients use that key to connect.

Sign in to each account you want in the pool.

```sh
./cli-proxy-api --claude-login
./cli-proxy-api --codex-login
```

Start Prxy with `./cli-proxy-api`. With those settings, it listens at `http://127.0.0.1:8317`.

## Account routing

Prxy uses `round-robin` by default. You can switch `routing.strategy` to `weighted-round-robin`, `fill-first`, or `soonest-reset-first`.

To use weekly quota before it resets while keeping each conversation on one account, update `routing` in `config.yaml`.

```yaml
routing:
  strategy: "soonest-reset-first"
  session-affinity: true
```

`soonest-reset-first` picks the eligible account whose weekly window resets earliest. `session-affinity` keeps an existing conversation on its bound account for an hour after its last request and fails over if that account becomes unavailable. See [config.example.yaml](config.example.yaml) for weights, session TTL, and subagent affinity.

## Dashboard

The dashboard ships inside the binary. Set `management.secret-key` in `config.yaml`, restart Prxy, and open [http://127.0.0.1:8317/management.html](http://127.0.0.1:8317/management.html). Sign in with the key you chose, since Prxy hashes it in `config.yaml` on startup.

Use it to track Claude and Codex weekly quota and activity, add or disable accounts, edit client keys, and change routing.

Three optional monitoring features stay off by default. Enable them in `config.yaml`, or turn usage statistics on from the dashboard.

| Config key | What it adds | Requirement |
| --- | --- | --- |
| `observability.usage.usage-statistics-enabled` | Token counts and estimated API list-price cost | None |
| `observability.usage.antigravity-enabled` | Antigravity subscription quota and forecast | Signed-in [`agy`](https://antigravity.google/docs/cli/commands/usage/#checking-usage-from-your-shell) CLI on `PATH` |
| `observability.usage.lithium-enabled` | Antigravity token counts and cost | [`lithium`](https://github.com/john-ezra/lithium) on `PATH` with `lithium usage` |

Prxy reads quota from `agy` and token counts from `lithium`. It never reads Google credentials or proxies Antigravity requests.

To serve a custom dashboard, set `MANAGEMENT_STATIC_PATH` to a directory containing `management.html` or point `management.panel-github-repository` at your repository. Set `management.disable-control-panel` to `true` to disable the dashboard.

## Reference

- [Management API](docs/management-api-v8.md)
- [Upstream updates and provider comparisons](test/parity/README.md)
- [MIT license](LICENSE)
