package diff

import (
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestBuildConfigChangeDetailsIncludesAllCoolingOverrides(t *testing.T) {
	disabled := true
	enabled := false
	tests := []struct {
		name   string
		oldCfg *config.Config
		newCfg *config.Config
		want   string
	}{
		{
			name:   "claude false to true",
			oldCfg: &config.Config{ClaudeKey: []config.ClaudeKey{{APIKey: "claude-key", DisableCooling: &enabled}}},
			newCfg: &config.Config{ClaudeKey: []config.ClaudeKey{{APIKey: "claude-key", DisableCooling: &disabled}}},
			want:   "claude[0].disable-cooling: false -> true",
		},
		{
			name:   "codex true to inherit",
			oldCfg: &config.Config{CodexKey: []config.CodexKey{{APIKey: "codex-key", DisableCooling: &disabled}}},
			newCfg: &config.Config{CodexKey: []config.CodexKey{{APIKey: "codex-key"}}},
			want:   "codex[0].disable-cooling: true -> inherit",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			changes := strings.Join(BuildConfigChangeDetails(tc.oldCfg, tc.newCfg), "\n")
			if !strings.Contains(changes, tc.want) {
				t.Fatalf("changes missing %q:\n%s", tc.want, changes)
			}
		})
	}
}
