package auth

import (
	"testing"
)

func TestOAuthProvidersMatchDefaultManager(t *testing.T) {
	manager := NewDefaultManager(nil)
	for key, provider := range oauthProviders {
		if manager.authenticators[provider.Name] == nil {
			t.Fatalf("%s missing in default manager", key)
		}
		if provider.BrowserSession != "" && (!IsBrowserSession(provider.BrowserSession) || OAuthSessionProvider(key) != provider.BrowserSession) {
			t.Fatalf("%s does not round trip through the session registry", key)
		}
	}
	for _, key := range []string{"plugin"} {
		if IsBrowserSession(OAuthSessionProvider(key)) {
			t.Fatalf("%s unexpectedly accepts authorization codes", key)
		}
		if _, err := BeginBrowserLogin(t.Context(), nil, key, "state", false); err == nil {
			t.Fatalf("browser login accepted %s", key)
		}
	}
	if _, err := BeginBrowserLogin(t.Context(), nil, "codex", " ", false); err == nil {
		t.Fatal("missing state accepted")
	}
}
