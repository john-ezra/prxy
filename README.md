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

## Account routing

Prxy rotates through eligible accounts by default (`round-robin`). You can also set `routing.strategy` to `weighted-round-robin` or `fill-first`.

## Reference

- [Management API](docs/management-api-v8.md)
- [Upstream updates and provider comparisons](test/parity/README.md)
- [MIT license](LICENSE)
