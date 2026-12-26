package diff

import (
	"slices"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestBuildConfigChangeDetailsReportsRedactedAccountIDChanges(t *testing.T) {
	oldCfg := &config.Config{
		ClaudeKey: []config.ClaudeKey{{APIKey: "sk-ant-1", AccountID: "acct-claude-old"}},
		CodexKey:  []config.CodexKey{{APIKey: "sk-codex-1", BaseURL: "https://api.openai.com"}},
	}
	newCfg := &config.Config{
		ClaudeKey: []config.ClaudeKey{{APIKey: "sk-ant-1", AccountID: "acct-claude-new"}},
		CodexKey:  []config.CodexKey{{APIKey: "sk-codex-1", BaseURL: "https://api.openai.com", AccountID: "acct-codex-new"}},
	}

	changes := BuildConfigChangeDetails(oldCfg, newCfg)
	for _, want := range []string{
		"claude[0].account-id: updated",
		"codex[0].account-id: updated",
	} {
		if !slices.Contains(changes, want) {
			t.Errorf("changes missing %q; got %v", want, changes)
		}
	}

	forbiddenSubstrings := []string{
		"sk-ant-1",
		"sk-codex-1",
		"acct-claude-old",
		"acct-claude-new",
		"acct-codex-new",
	}

	for _, line := range changes {
		for _, secret := range forbiddenSubstrings {
			if strings.Contains(line, secret) {
				t.Fatalf("config diff leaked raw value %q in line %q", secret, line)
			}
		}
	}
}
