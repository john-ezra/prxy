package auth

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestCredentialRetryWindows(t *testing.T) {
	for _, tc := range []struct {
		name           string
		metadata       map[string]any
		fallback, want int
	}{
		{"inherit", nil, 3, 3},
		{"negative default", nil, -1, 0},
		{"explicit zero", map[string]any{"request_retry": 0}, 4, 0},
		{"legacy field", map[string]any{"request-retry": 2}, 1, 2},
		{"negative override", map[string]any{"request_retry": -1}, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Auth{Metadata: tc.metadata}
			if got := EffectiveRequestRetryLimit(a, tc.fallback); got != tc.want {
				t.Fatalf("limit = %d, want %d", got, tc.want)
			}
			if !RequestRetryRoundAllowed(a, 0, tc.fallback) || !RequestRetryRoundAllowed(a, tc.want, tc.fallback) || RequestRetryRoundAllowed(a, tc.want+1, tc.fallback) {
				t.Fatal("retry window must include the initial and last allowed round")
			}
		})
	}
}

func TestCredentialConfigLegacyCatalogEndpointFallback(t *testing.T) {
	entries := []config.ClaudeKey{{APIKey: "key", BaseURL: "https://svc.test"}}
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			a := &Auth{Provider: provider, Attributes: map[string]string{AttributeAPIKey: "key"}}
			want := provider == "claude"
			if got := ResolveCatalogAPIKeyConfig(entries, a); (got != nil) != want {
				t.Fatalf("legacy endpoint fallback = %t, want %t", got != nil, want)
			}
		})
	}
}
