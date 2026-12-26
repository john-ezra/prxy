package synthesizer

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestConfigSynthesizer_AccountIDPreservesIdentityAcrossAllProviders(t *testing.T) {
	now := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)
	baseCfg := &config.Config{
		ClaudeKey: []config.ClaudeKey{
			{APIKey: "sk-ant-1", BaseURL: "https://api.anthropic.com"},
		},
		CodexKey: []config.CodexKey{
			{APIKey: "sk-codex-1", BaseURL: "https://api.openai.com"},
		},
	}

	withAccountCfg := &config.Config{
		ClaudeKey: []config.ClaudeKey{
			{APIKey: "sk-ant-1", BaseURL: "https://api.anthropic.com", AccountID: "  acct-claude  "},
		},
		CodexKey: []config.CodexKey{
			{APIKey: "sk-codex-1", BaseURL: "https://api.openai.com", AccountID: "acct-codex"},
		},
	}

	synth := NewConfigSynthesizer()
	baseAuths, errBase := synth.Synthesize(&SynthesisContext{
		Config:      baseCfg,
		Now:         now,
		IDGenerator: NewStableIDGenerator(),
	})
	if errBase != nil {
		t.Fatalf("Synthesize(base) error = %v", errBase)
	}
	withAccountAuths, errWith := synth.Synthesize(&SynthesisContext{
		Config:      withAccountCfg,
		Now:         now,
		IDGenerator: NewStableIDGenerator(),
	})
	if errWith != nil {
		t.Fatalf("Synthesize(withAccount) error = %v", errWith)
	}
	if len(baseAuths) != len(withAccountAuths) {
		t.Fatalf("len(withAccountAuths) = %d, want %d", len(withAccountAuths), len(baseAuths))
	}

	wantAccounts := []string{
		"acct-claude",
		"acct-codex",
	}
	if len(withAccountAuths) != len(wantAccounts) {
		t.Fatalf("synthesized count = %d, want %d", len(withAccountAuths), len(wantAccounts))
	}

	for i := range baseAuths {
		baseAuth := baseAuths[i]
		acctAuth := withAccountAuths[i]
		if acctAuth.ID != baseAuth.ID {
			t.Errorf("[%d] ID changed with account-id: got %q, want %q", i, acctAuth.ID, baseAuth.ID)
		}
		if acctAuth.EnsureIndex() != baseAuth.EnsureIndex() {
			t.Errorf("[%d] Index changed with account-id: got %q, want %q", i, acctAuth.EnsureIndex(), baseAuth.EnsureIndex())
		}
		if coreauth.AuthGrantFingerprint(acctAuth) != coreauth.AuthGrantFingerprint(baseAuth) {
			t.Errorf("[%d] AuthGrantFingerprint changed with account-id", i)
		}
		if acctAuth.Attributes["source"] != baseAuth.Attributes["source"] {
			t.Errorf("[%d] source attr changed with account-id: got %q, want %q", i, acctAuth.Attributes["source"], baseAuth.Attributes["source"])
		}
		if got := acctAuth.ConfiguredAccountID(); got != wantAccounts[i] {
			t.Errorf("[%d] ConfiguredAccountID() = %q, want %q", i, got, wantAccounts[i])
		}
		if _, collision := acctAuth.Attributes["account_id"]; collision {
			t.Errorf("[%d] Attributes[account_id] must not be set for configured API key", i)
		}
		if acctAuth.Metadata != nil {
			if _, collision := acctAuth.Metadata["account_id"]; collision {
				t.Errorf("[%d] Metadata[account_id] must not be set for configured API key", i)
			}
		}
	}
}
