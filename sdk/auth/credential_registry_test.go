package auth

import (
	"net/http"
	"testing"
	"time"

	sdk "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestBuiltInGrantCapabilities(t *testing.T) {
	for _, tt := range []struct {
		provider   string
		meta       map[string]any
		reason     string
		background bool
	}{
		{"codex", map[string]any{"siwc": map[string]any{"refresh_token": "inner", "client_id": "app"}}, "", true},
		{"codex", map[string]any{"siwc": map[string]any{"refresh_token": "inner"}}, "missing_refresh_token", true},
		{"claude", map[string]any{"refreshToken": "legacy"}, "", true},
		{"custom", map[string]any{"refresh_token": "grant"}, "no_refresh_handler", false},
	} {
		t.Run(tt.provider+"/"+tt.reason, func(t *testing.T) {
			a := &sdk.Auth{Provider: tt.provider, Metadata: tt.meta}
			if got := BuiltInRefreshReason(a); got != tt.reason {
				t.Fatalf("reason=%q want %q", got, tt.reason)
			}
			if lead := sdk.ProviderRefreshLead(a.Provider, nil); (lead != nil) != tt.background {
				t.Fatalf("unexpected refresh lead %v", lead)
			}
			if tt.reason != "" {
				result, err := RefreshCredential(t.Context(), nil, a, nil)
				if result.Acquired || result.Auth != nil || result.UnsupportedReason != tt.reason || err != nil {
					t.Fatalf("unexpected unsupported result: %v, err=%v", result.UnsupportedReason, err)
				}
			}
		})
	}
}

func TestRefreshCredentialHonorsCodexEarliestRefresh(t *testing.T) {
	a := &sdk.Auth{Provider: "codex", Metadata: map[string]any{"use_siwc": true, "siwc": map[string]any{
		"refresh_token": "not-due", "client_id": "app", "earliest_refresh_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
	}}}
	client := &http.Client{Transport: stubRoundTripper(func(*http.Request) (*http.Response, error) {
		t.Fatal("attempted refresh before the server deadline")
		return nil, nil
	})}
	out, err := RefreshCredential(t.Context(), nil, a, client)
	if err != nil || out.Auth != nil || out.Acquired || out.UnsupportedReason != "" || a.CodexRefreshPatch != nil {
		t.Fatal("skipped acquisition reported a result")
	}
}

type stubRoundTripper func(*http.Request) (*http.Response, error)

func (f stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
