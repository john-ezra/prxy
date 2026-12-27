# Prxy

Prxy is my stripped-down fork of [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI). It gives me one local proxy for Claude Code and Codex, with OAuth login and routing across multiple accounts.

I cut the parts I don't use, including the other providers, direct translation between the Claude and Codex APIs, and the Docker setup.

Claude uses `/v1/messages`. Codex uses `/v1/responses` over HTTP or WebSocket. Both support `/v1/chat/completions`, streaming, tool calls, and image input.

## Run locally

Build Prxy from the repository root with Go 1.26.10 or later.

```sh
go build -o cli-proxy-api ./cmd/server
```

Copy [config.example.yaml](config.example.yaml) to `config.yaml`. Set `server.host` to `127.0.0.1` to keep the proxy local. Replace all three examples under `access.api-keys` with a single key of your own. Your client uses this key to connect to Prxy.

Run the matching login command once for each account you want to use.

```sh
./cli-proxy-api --claude-login
./cli-proxy-api --codex-login
```

Start the proxy with `./cli-proxy-api`. It listens at `http://127.0.0.1:8317` with the settings above.

## Dashboard

Set `management.secret-key` in `config.yaml` to a separate management key and restart Prxy. Keep `management.allow-remote` off for local use. Open [the dashboard](http://127.0.0.1:8317/management.html) and enter the original key. Prxy hashes the key in the file on startup. The dashboard keeps it in memory until you disconnect or reload the page.

**Weekly pool** adds up the weekly quota left on your enabled OAuth accounts, with one figure for Claude and one for Codex. Each account's weekly window counts as 100% whatever its plan, so four untouched accounts read 400%. The chart under each figure covers the next seven days and steps up at every reset by the amount that window has used. It assumes you use nothing more, so it shows the most you can have at each point, not a forecast. Point at a step, or reach it with the arrow keys, to see the account, its reset time and how much of its window is still unused. **Available now** counts the accounts Prxy can route to at the moment.

The Activity chart shows ten-minute intervals of Claude and Codex activity. Each retry or failover counts as another attempt. Account rows show usage and reset times reported by the providers. A missing reading means Prxy has no current data for that window. Once a window's reset time passes, its row shows 0% and the time it reset until a new reading arrives.

Use the refresh icon on an account row to check its usage, or **Refresh all** to check the enabled OAuth accounts in view. Select Claude or Codex to limit the batch to one provider. These checks send no prompts and do not count as attempts. If a check fails, the row keeps its last reading and shows the error. The refresh button beside **Weekly pool** and the automatic update every 30 seconds only read local data.

Choose an account to name it, see its models, sign in again, or disable it. Names replace email addresses on the dashboard and stay with the account when you sign in again. Prxy saves each one as the account’s `note`, which other tools can read through the management API. **Add account** starts a new sign-in. **Routing** sets the account selection strategy and session affinity. **Client keys** manages the keys clients use to reach the proxy. Saving either setting uses the [v8 management API](docs/management-api-v8.md) and migrates legacy configuration files to the v8 layout.

The dashboard ships in the binary. Existing configurations that name the old default repository also use the bundled page. To serve a custom panel, point `MANAGEMENT_STATIC_PATH` at a directory containing `management.html` or set `management.panel-github-repository` to a custom GitHub repository. Set `management.disable-control-panel` to `true` to turn off the page.

## Account routing

Prxy rotates through eligible accounts by default (`round-robin`). You can also set `routing.strategy` to `weighted-round-robin`, `fill-first`, or `soonest-reset-first`.

### Route new sessions by weekly quota reset

To use quota before it resets and keep each conversation on the same account, update the existing `routing` section in `config.yaml`.

```yaml
routing:
  strategy: "soonest-reset-first"
  session-affinity: true
```

Prxy picks the earliest weekly reset among eligible Claude or Codex accounts with the same priority and transport preference. It learns reset times from normal responses and manual usage checks. Readings stay in memory, so you can use **Refresh all** after a restart to load them before the next session. Accounts with unknown or expired reset times take turns with those tied for the earliest reset. Five-hour limits still affect availability.

An existing session stays on its account even when another account resets sooner. The default binding lasts one hour after the last use. If the account becomes unavailable, normal failover rules apply. Restarting Prxy or switching routing strategies clears the in-memory bindings.

## Reference

- [Management API](docs/management-api-v8.md)
- [Upstream updates and provider comparisons](test/parity/README.md)
- [MIT license](LICENSE)
