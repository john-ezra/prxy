# CLI Proxy API

CLIProxyAPI is a proxy server that provides Claude/Codex compatible API interfaces for CLI.

## Overview

- OpenAI Codex support (GPT models) via OAuth login
- Claude Code support via OAuth login
- Streaming, non-streaming, and WebSocket responses where supported
- Function calling/tools support
- Multimodal input support (text and images)
- Multiple accounts with round-robin load balancing
- Simple CLI authentication flows
- Claude Code multi-account load balancing
- OpenAI Codex multi-account load balancing

## Getting Started

CLIProxyAPI Guides: [https://help.router-for.me/](https://help.router-for.me/)

## Management API

see [MANAGEMENT_API.md](https://help.router-for.me/management/api)

## Maintaining prxy

See [upstream updates and provider comparisons](test/parity/README.md).

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.
