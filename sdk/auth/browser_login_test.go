package auth

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/MoeForge/moego/json"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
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

type browserGrantTransport func(*http.Request) (*http.Response, error)

func (f browserGrantTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOAuthReauthorizationCodexBrowserLoginPreservesSIWC(t *testing.T) {
	current := &coreauth.Auth{ID: "team/account.json", Provider: "codex", Metadata: map[string]any{
		"account_id": "account", "email": "user@example.com", "plan_type": "free",
		"access_token": "old", "refresh_token": "expired", "use_siwc": true,
		"siwc": map[string]any{"access_token": "secondary", "refresh_token": "secondary-refresh"},
	}}
	client := &http.Client{Transport: browserGrantTransport(func(*http.Request) (*http.Response, error) {
		body, err := json.Marshal(map[string]any{
			"id_token": makeTestCodexJWT("plus", "account"), "expires_in": 3600,
			"access_token": "fresh", "refresh_token": "rotated",
		})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
	for _, policy := range []OAuthReauthorizationPolicy{OAuthRequireSameAccount, OAuthFileCompatibility} {
		target, err := PrepareOAuthReauthorization(current, policy)
		if err != nil {
			t.Fatal(err)
		}
		session, errStart := BeginBrowserLogin(t.Context(), nil, target.Provider, "state", false)
		if errStart != nil {
			t.Fatal(errStart)
		}
		login, errLogin := CompleteBrowserLogin(t.Context(), nil, session.SessionProvider, "state", "code", session.SessionData, client)
		if errLogin != nil {
			t.Fatal(errLogin)
		}
		if errApply := target.Apply(login, nil); errApply != nil {
			t.Fatal(errApply)
		}
		coreauth.MergeExistingAuthMetadata(login, current.Metadata)
		fields, errFields := LoginCredentialMetadata(login)
		if errFields != nil || login.ID != current.ID || fields["plan_type"] != "plus" ||
			fields["access_token"] != "fresh" || fields["refresh_token"] != "rotated" {
			t.Fatal("primary login was not updated in place")
		}
		siwc, _ := fields["siwc"].(map[string]any)
		if fields["use_siwc"] != true || siwc["access_token"] != "secondary" || siwc["refresh_token"] != "secondary-refresh" {
			t.Fatal("primary login changed the SIWC binding")
		}
	}
}
