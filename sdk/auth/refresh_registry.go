package auth

import (
	"context"
	"net/http"
	"time"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// GrantRefreshResult distinguishes an unsupported grant, a skipped check and
// an acquisition. A partial rotation must be persisted even on error.
type GrantRefreshResult struct {
	Auth              *cliproxyauth.Auth
	Acquired          bool
	UnsupportedReason string
}

// BuiltInRefreshReason returns an empty string when the provider has a usable
// acquisition path. It does not imply that the grant is due for rotation.
func BuiltInRefreshReason(a *cliproxyauth.Auth) string {
	if a == nil {
		return "no_refresh_handler"
	}
	if cliproxyauth.IsConfigAPIKeyAuth(a) || cliproxyauth.IsExplicitAPIKeyAuth(a) ||
		a.AuthKind() == cliproxyauth.AuthKindAPIKey {
		return "api_key_credential"
	}
	provider, _ := LookupOAuthProvider(a.Provider)
	switch provider.RefreshFamily {
	case "codex":
		if _, ok, _ := cliproxyauth.CodexSIWCNeedsRefresh(a, time.Now()); ok {
			return ""
		}
	case "claude":
		if grantString(a.Metadata, "refreshToken") != "" {
			return ""
		}
	case "":
		return "no_refresh_handler"
	}
	if grantString(a.Metadata, "refresh_token") == "" {
		return "missing_refresh_token"
	}
	return ""
}

// RefreshCredential acquires grants on the authoritative host. The caller
// supplies a private snapshot and may provide a proxy-aware acquisition client.
func RefreshCredential(ctx context.Context, cfg *config.Config, a *cliproxyauth.Auth, client *http.Client) (GrantRefreshResult, error) {
	if a != nil && a.AllRefreshGrantsRejected() {
		if a.RefreshError != nil && cliproxyauth.IsTerminalCredentialRefresh(a, a.RefreshError) {
			return GrantRefreshResult{}, a.RefreshError
		}
		return GrantRefreshResult{}, &cliproxyauth.Error{Code: "unauthorized", HTTPStatus: http.StatusUnauthorized, Message: "refresh token is invalid; sign-in required"}
	}
	if reason := BuiltInRefreshReason(a); reason != "" {
		return GrantRefreshResult{UnsupportedReason: reason}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	capabilities, _ := LookupOAuthProvider(a.Provider)
	provider := capabilities.RefreshFamily
	var updated *cliproxyauth.Auth
	var err error
	switch provider {
	case "codex":
		acquired, errRefresh := RefreshCodexGrants(ctx, NewCodexGrantClient(cfg, a.ProxyURL, client), a, time.Now())
		if !acquired {
			return GrantRefreshResult{}, errRefresh
		}
		if errRefresh == nil {
			delete(a.Metadata, CodexRefreshOutcomeMetadataKey)
		}
		return GrantRefreshResult{Auth: a, Acquired: true}, errRefresh
	case "claude":
		updated, err = RefreshClaude(ctx, cfg, a, client, nil)
	}
	return GrantRefreshResult{Auth: updated, Acquired: updated != nil && err == nil}, err
}
