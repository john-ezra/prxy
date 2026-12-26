package cliproxy

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestResolveConfigClaudeKeyUsesConfigIndex(t *testing.T) {
	service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
		{APIKey: "shared-key", Models: []config.ClaudeModel{{Name: "first"}}},
		{APIKey: "shared-key", Models: []config.ClaudeModel{{Name: "second"}}},
	}}}
	auth := &coreauth.Auth{Attributes: map[string]string{
		coreauth.AttributeAPIKey:      "shared-key",
		coreauth.AttributeSource:      "config:claude[token-1]",
		coreauth.AttributeConfigIndex: "1",
	}}

	entry := service.resolveConfigClaudeKey(auth)
	if entry == nil || len(entry.Models) != 1 || entry.Models[0].Name != "second" {
		t.Fatalf("resolved config entry = %+v, want second entry", entry)
	}
}

func TestResolveConfigClaudeKeyStaleConfigIndexFallsBack(t *testing.T) {
	t.Run("stale index falls back by api_key", func(t *testing.T) {
		service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
			{APIKey: "shifted-key", Models: []config.ClaudeModel{{Name: "wrong"}}},
			{APIKey: "target-key", Models: []config.ClaudeModel{{Name: "right"}}},
		}}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			coreauth.AttributeAPIKey:      "target-key",
			coreauth.AttributeSource:      "config:claude[token-1]",
			coreauth.AttributeConfigIndex: "0",
		}}

		entry := service.resolveConfigClaudeKey(auth)
		if entry == nil || len(entry.Models) != 1 || entry.Models[0].Name != "right" {
			t.Fatalf("resolved config entry = %+v, want target-key entry", entry)
		}
	})

	t.Run("stale index falls back by base_url when api_key matches", func(t *testing.T) {
		service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
			{APIKey: "shared-key", BaseURL: "https://other.example.com", Models: []config.ClaudeModel{{Name: "wrong"}}},
			{APIKey: "shared-key", BaseURL: "https://target.example.com", Models: []config.ClaudeModel{{Name: "right"}}},
		}}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			coreauth.AttributeAPIKey:      "shared-key",
			"base_url":                    "https://target.example.com",
			coreauth.AttributeSource:      "config:claude[token-1]",
			coreauth.AttributeConfigIndex: "0",
		}}

		entry := service.resolveConfigClaudeKey(auth)
		if entry == nil || len(entry.Models) != 1 || entry.Models[0].Name != "right" {
			t.Fatalf("resolved config entry = %+v, want matching base_url entry", entry)
		}
	})

	t.Run("deleted entry with stale index returns nil", func(t *testing.T) {
		service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
			{APIKey: "other-key", Models: []config.ClaudeModel{{Name: "wrong"}}},
		}}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			coreauth.AttributeAPIKey:      "deleted-key",
			coreauth.AttributeSource:      "config:claude[token-1]",
			coreauth.AttributeConfigIndex: "0",
		}}

		if entry := service.resolveConfigClaudeKey(auth); entry != nil {
			t.Fatalf("resolved config entry = %+v, want nil", entry)
		}
	})
}

func TestResolveConfigAPIKeyStrictConfigIndexAndCaseSensitivity(t *testing.T) {
	t.Run("claude deleted endpoint with same api_key does not bind to remaining endpoint", func(t *testing.T) {
		service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
			{APIKey: "shared-key", BaseURL: "https://remaining.example.com", Models: []config.ClaudeModel{{Name: "wrong"}}},
		}}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			coreauth.AttributeAPIKey:      "shared-key",
			"base_url":                    "https://deleted.example.com",
			coreauth.AttributeSource:      "config:claude[token-1]",
			coreauth.AttributeConfigIndex: "0",
		}}

		if entry := service.resolveConfigClaudeKey(auth); entry != nil {
			t.Fatalf("resolved Claude entry = %+v, want nil", entry)
		}
	})

	t.Run("api_key matching is case-sensitive and base_url path matching is case-sensitive", func(t *testing.T) {
		service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
			{APIKey: "KeyA", BaseURL: "https://example.com/TenantA", Models: []config.ClaudeModel{{Name: "wrong-key-case"}}},
			{APIKey: "keya", BaseURL: "https://example.com/TenantA", Models: []config.ClaudeModel{{Name: "wrong-path-case"}}},
			{APIKey: "keya", BaseURL: "https://example.com/tenanta", Models: []config.ClaudeModel{{Name: "right"}}},
		}}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			coreauth.AttributeAPIKey:      "keya",
			"base_url":                    "HTTPS://EXAMPLE.COM/tenanta",
			coreauth.AttributeSource:      "config:claude[token-1]",
			coreauth.AttributeConfigIndex: "0",
		}}

		entry := service.resolveConfigClaudeKey(auth)
		if entry == nil || len(entry.Models) != 1 || entry.Models[0].Name != "right" {
			t.Fatalf("resolved Claude entry = %+v, want exact case-matched entry", entry)
		}
	})

	t.Run("config-indexed keyless auth does not bind to keyed entry at same base_url", func(t *testing.T) {
		service := &Service{cfg: &config.Config{ClaudeKey: []config.ClaudeKey{
			{APIKey: "secret-key", BaseURL: "https://proxy.example.com", Models: []config.ClaudeModel{{Name: "keyed"}}},
			{APIKey: "", BaseURL: "https://proxy.example.com", Models: []config.ClaudeModel{{Name: "keyless"}}},
		}}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			"base_url":                    "https://proxy.example.com",
			coreauth.AttributeSource:      "config:claude[token-1]",
			coreauth.AttributeConfigIndex: "0",
		}}

		entry := service.resolveConfigClaudeKey(auth)
		if entry == nil || len(entry.Models) != 1 || entry.Models[0].Name != "keyless" {
			t.Fatalf("resolved Claude entry = %+v, want keyless entry", entry)
		}
	})

	t.Run("non-indexed base_url-only auth keeps matching keyed config entry", func(t *testing.T) {
		service := &Service{cfg: &config.Config{
			ClaudeKey: []config.ClaudeKey{
				{APIKey: "secret-key", BaseURL: "https://proxy.example.com", Models: []config.ClaudeModel{{Name: "claude-custom"}}},
			},
		}}
		auth := &coreauth.Auth{Attributes: map[string]string{
			"base_url": "https://proxy.example.com",
		}}

		if entry := service.resolveConfigClaudeKey(auth); entry == nil || len(entry.Models) != 1 || entry.Models[0].Name != "claude-custom" {
			t.Fatalf("resolved non-indexed Claude entry = %+v, want claude-custom", entry)
		}
	})
}
