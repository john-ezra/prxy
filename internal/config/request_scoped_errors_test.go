package config

import (
	"testing"
)

func TestParseConfigRequestScopedErrors(t *testing.T) {
	const yamlConfig = `
codex-api-key:
  - api-key: codex-key-1
    base-url: https://api.openai.com/v1
    request-scoped-errors:
      - status: 400
        match:
          - "context_window_exceeded"
        action: stop-and-cooldown

claude-api-key:
  - api-key: claude-key-1
    request-scoped-errors:
      - status: 400
        match:
          - "prompt is too long"
        action: stop

`

	cfg, errParse := ParseConfigBytes([]byte(yamlConfig))
	if errParse != nil {
		t.Fatalf("ParseConfigBytes() error = %v", errParse)
	}

	if len(cfg.CodexKey) != 1 || len(cfg.CodexKey[0].RequestScopedErrors) != 1 {
		t.Fatalf("codex[0].request-scoped-errors len = %d, want 1", len(cfg.CodexKey[0].RequestScopedErrors))
	}
	codexRule := cfg.CodexKey[0].RequestScopedErrors[0]
	if codexRule.Status != 400 || codexRule.Action != "stop-and-cooldown" {
		t.Fatalf("unexpected codex rule: %+v", codexRule)
	}

	if len(cfg.ClaudeKey) != 1 || len(cfg.ClaudeKey[0].RequestScopedErrors) != 1 {
		t.Fatalf("claude[0].request-scoped-errors len = %d, want 1", len(cfg.ClaudeKey[0].RequestScopedErrors))
	}
	claudeRule := cfg.ClaudeKey[0].RequestScopedErrors[0]
	if claudeRule.Status != 400 || claudeRule.Action != "stop" {
		t.Fatalf("unexpected claude rule: %+v", claudeRule)
	}

}
