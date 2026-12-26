package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// BrowserLogin holds the URL and the private data for a single pending
// authorization. Hosts must persist SessionData server-side, bound to state.
// A zero Lifetime leaves expiry to the host's normal session policy.
type BrowserLogin struct {
	URL             string
	SessionProvider string
	SessionData     map[string]any `json:"-"`
	Lifetime        time.Duration
}

// BeginBrowserLogin starts a built-in authorization-code flow without opening
// a browser or writing any files. The host generates and validates state.
func BeginBrowserLogin(ctx context.Context, cfg *config.Config, provider, state string, forceConsent bool) (*BrowserLogin, error) {
	p, ok := LookupOAuthProvider(provider)
	if !ok || p.BrowserSession == "" {
		return nil, errors.New("unsupported browser login provider")
	}
	if strings.TrimSpace(state) == "" {
		return nil, errors.New("missing OAuth state")
	}
	data := make(map[string]any)
	login := &BrowserLogin{SessionProvider: p.BrowserSession, SessionData: data}
	setPKCE := func(verifier, challenge string) {
		data["code_verifier"], data["code_challenge"] = verifier, challenge
	}
	var errURL error
	switch p.Name {
	case "claude":
		pkce, err := claude.GeneratePKCECodes()
		if err != nil {
			return nil, err
		}
		setPKCE(pkce.CodeVerifier, pkce.CodeChallenge)
		login.URL, _, errURL = NewClaudeGrantClient(cfg, "", nil).GenerateAuthURL(state, pkce)
	case "codex":
		pkce, err := codex.GeneratePKCECodes()
		if err != nil {
			return nil, err
		}
		setPKCE(pkce.CodeVerifier, pkce.CodeChallenge)
		login.URL, errURL = NewCodexGrantClient(cfg, "", nil).GenerateAuthURL(state, pkce)
	default:
		return nil, errors.New("unsupported browser login provider")
	}
	if errURL != nil {
		return nil, errURL
	}
	return login, nil
}

// CompleteBrowserLogin exchanges a code for a credential after the host has
// matched the callback to a pending session. Pass the stored SessionProvider
// and SessionData, never parameters supplied by the callback itself. Pass nil
// for client to use each provider's default proxy-aware transport.
func CompleteBrowserLogin(ctx context.Context, cfg *config.Config, session, state, code string, data map[string]any, client *http.Client) (*coreauth.Auth, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(state) == "" {
		return nil, errors.New("missing OAuth state")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, errors.New("missing authorization code")
	}
	verifier := grantString(data, "code_verifier")
	if verifier == "" {
		return nil, errors.New("missing PKCE verifier")
	}
	switch session {
	case "anthropic":
		return CompleteClaudeCode(ctx, NewClaudeGrantClient(cfg, "", client), code, state, &ClaudePKCE{CodeVerifier: verifier})
	case "codex":
		return CompleteCodexCode(ctx, NewCodexGrantClient(cfg, "", client), code, codex.RedirectURI, &CodexPKCE{CodeVerifier: verifier})
	default:
		return nil, errors.New("unsupported browser login provider")
	}
}
