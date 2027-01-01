package config

import "time"

const (
	DefaultCodexUserAgent        = "codex-tui/0.180.0 (Mac OS 26.5.2; arm64) iTerm.app/3.6.11 (codex-tui; 0.180.0)"
	DefaultClaudeUserAgent       = "claude-cli/2.1.354 (external, cli)"
	DefaultPanelGitHubRepository = "https://github.com/router-for-me/Cli-Proxy-API-Management-Center"
	DefaultPprofAddr             = "127.0.0.1:8316"
	DefaultAuthDir               = "~/.cli-proxy-api"
	DefaultDiscoveryServiceType  = "_ai-gateway._tcp"
	DefaultKVStorePath           = "kv.db"
	DefaultThoughtSignatureTTL   = 7 * 24 * time.Hour
	DefaultKVStoreSyncMode       = KVStoreSyncModeSync
	DefaultKVStoreSyncInterval   = 5 * time.Second
	MinKVStoreSyncInterval       = 100 * time.Millisecond
)
