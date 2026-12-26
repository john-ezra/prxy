package config

import (
	"strings"
	"testing"
)

func TestAPIKeyAccountIDParsingAndSanitization(t *testing.T) {
	raw := []byte(`claude-api-key:
  - api-key: sk-ant-1
    base-url: https://api.anthropic.com
    account-id: "  acct-claude  "
codex-api-key:
  - api-key: sk-codex-1
    base-url: https://api.openai.com
    account-id: "  acct-codex  "
`)

	cfg, errParse := ParseConfigBytes(raw)
	if errParse != nil {
		t.Fatalf("ParseConfigBytes() error = %v", errParse)
	}

	if got := cfg.ClaudeKey[0].AccountID; got != "acct-claude" {
		t.Errorf("ClaudeKey[0].AccountID = %q, want %q", got, "acct-claude")
	}
	if got := cfg.CodexKey[0].AccountID; got != "acct-codex" {
		t.Errorf("CodexKey[0].AccountID = %q, want %q", got, "acct-codex")
	}
}

func TestAPIKeyAccountIDV8GroupInheritanceAndOverride(t *testing.T) {
	raw := []byte(`api-keys:
  claude:
    - name: claude-group
      base-url: https://api.anthropic.com
      account-id: acct-shared
      keys:
        - api-key: sk-ant-1
        - api-key: sk-ant-2
          account-id: acct-override
`)

	cfg, errParse := ParseConfigBytes(raw)
	if errParse != nil {
		t.Fatalf("ParseConfigBytes() error = %v", errParse)
	}
	if len(cfg.ClaudeKey) != 2 {
		t.Fatalf("len(ClaudeKey) = %d, want 2", len(cfg.ClaudeKey))
	}
	if cfg.ClaudeKey[0].AccountID != "acct-shared" {
		t.Errorf("ClaudeKey[0].AccountID = %q, want %q", cfg.ClaudeKey[0].AccountID, "acct-shared")
	}
	if cfg.ClaudeKey[1].AccountID != "acct-override" {
		t.Errorf("ClaudeKey[1].AccountID = %q, want %q", cfg.ClaudeKey[1].AccountID, "acct-override")
	}

	projected, _, errProject := ProjectV8ConfigLayout([]byte(`claude-api-key:
  - api-key: sk-ant-1
    base-url: https://api.anthropic.com
    account-id: acct-legacy
`))
	if errProject != nil {
		t.Fatalf("ProjectV8ConfigLayout() error = %v", errProject)
	}
	if !strings.Contains(string(projected), "account-id: acct-legacy") {
		t.Fatalf("projected v8 config missing account-id:\n%s", projected)
	}
}
