package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type targetedTestClaudeOAuthService struct {
	authDir     string
	email       string
	accountUUID string
	orgUUID     string
	accessToken string
}

func (s *targetedTestClaudeOAuthService) GenerateAuthURL(state string, _ *claude.PKCECodes) (string, string, error) {
	if s.authDir != "" {
		waitFile := filepath.Join(s.authDir, ".oauth-anthropic-"+state+".oauth")
		payload, _ := json.Marshal(map[string]string{"state": state, "code": "claude-code-" + state})
		_ = os.WriteFile(waitFile, payload, 0o600)
	}
	return "https://claude.ai/oauth/authorize?state=" + state, state, nil
}

func (s *targetedTestClaudeOAuthService) ExchangeCodeForTokens(_ context.Context, code, _ string, _ *claude.PKCECodes) (*claude.ClaudeAuthBundle, error) {
	tok := s.accessToken
	if tok == "" {
		tok = "claude-access-" + code
	}
	return &claude.ClaudeAuthBundle{
		TokenData: claude.ClaudeTokenData{
			AccessToken:      tok,
			RefreshToken:     "claude-refresh-" + code,
			Email:            s.email,
			AccountUUID:      s.accountUUID,
			OrganizationUUID: s.orgUUID,
			Expire:           time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		},
		LastRefresh: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func (s *targetedTestClaudeOAuthService) CreateTokenStorage(bundle *claude.ClaudeAuthBundle) *claude.ClaudeTokenStorage {
	return &claude.ClaudeTokenStorage{
		AccessToken:      bundle.TokenData.AccessToken,
		RefreshToken:     bundle.TokenData.RefreshToken,
		Email:            bundle.TokenData.Email,
		AccountUUID:      bundle.TokenData.AccountUUID,
		OrganizationUUID: bundle.TokenData.OrganizationUUID,
		Expire:           bundle.TokenData.Expire,
		LastRefresh:      bundle.LastRefresh,
		Type:             "claude",
	}
}

func TestStartOAuthV8TargetedSessionRegistrationAcrossBuiltinProviders(t *testing.T) {
	gin.SetMode(gin.TestMode)

	origCodexFactory := newCodexOAuthService
	newCodexOAuthService = func(*config.Config) codexOAuthService {
		return &targetedRecoveryTestCodexOAuthService{authDir: t.TempDir(), email: "a@x.test", accountID: "acc-1"}
	}
	t.Cleanup(func() { newCodexOAuthService = origCodexFactory })

	authDir := t.TempDir()
	manager := coreauth.NewManager(nil, nil, nil)

	targets := []struct {
		provider string
		fileName string
		meta     map[string]any
	}{
		{provider: "codex", fileName: "codex-target.json", meta: map[string]any{"type": "codex", "email": "a@x.test", "account_id": "acc-1"}},
		{provider: "claude", fileName: "claude-target.json", meta: map[string]any{"type": "claude", "email": "a@x.test", "account_uuid": "uuid-1"}},
	}

	for _, tc := range targets {
		raw, _ := json.Marshal(tc.meta)
		fullPath := filepath.Join(authDir, tc.fileName)
		if errWrite := os.WriteFile(fullPath, raw, 0o600); errWrite != nil {
			t.Fatalf("write %s: %v", tc.fileName, errWrite)
		}
		_, _ = manager.Register(context.Background(), &coreauth.Auth{
			ID:         tc.fileName,
			FileName:   tc.fileName,
			Provider:   tc.provider,
			Metadata:   tc.meta,
			Attributes: map[string]string{coreauth.AttributePath: fullPath},
		})
	}

	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir, Port: 8317}, manager)
	router := gin.New()
	router.POST("/v8/management/oauth/auth-url", h.StartOAuthV8)

	for _, tc := range targets {
		t.Run(tc.provider, func(t *testing.T) {
			reqBody, _ := json.Marshal(map[string]any{
				"provider": tc.provider,
				"name":     tc.fileName,
				"verify":   true,
			})
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v8/management/oauth/auth-url", strings.NewReader(string(reqBody)))
			req.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: StartOAuthV8 status = %d, want 200: %s", tc.provider, rec.Code, rec.Body.String())
			}
			var startResp map[string]any
			if errUnmarshal := json.Unmarshal(rec.Body.Bytes(), &startResp); errUnmarshal != nil {
				t.Fatalf("%s: unmarshal response: %v", tc.provider, errUnmarshal)
			}
			state, _ := startResp["state"].(string)
			if state == "" {
				t.Fatalf("%s: expected non-empty state in response: %v", tc.provider, startResp)
			}
			t.Cleanup(func() { CancelOAuthSession(state) })

			if gotTargetID, _ := startResp["target_auth_id"].(string); gotTargetID != tc.fileName {
				t.Fatalf("%s: start response target_auth_id = %q, want %q (full response: %v)", tc.provider, gotTargetID, tc.fileName, startResp)
			}
			sessionTarget, okTarget := GetOAuthSessionTarget(state)
			if !okTarget || sessionTarget.AuthID != tc.fileName || !sessionTarget.VerifyAfterLogin {
				t.Fatalf("%s: GetOAuthSessionTarget(%q) = (%+v, %v), want AuthID=%q VerifyAfterLogin=true", tc.provider, state, sessionTarget, okTarget, tc.fileName)
			}
		})
	}
}

func TestTargetedOAuthReloginClaudeAndAuthIndexVerify(t *testing.T) {
	gin.SetMode(gin.TestMode)

	authDir := t.TempDir()
	manager := coreauth.NewManager(nil, nil, nil)

	claudeSvc := &targetedTestClaudeOAuthService{authDir: authDir, email: "a@x.test", accountUUID: "uuid-a", orgUUID: "org-a"}
	origClaude := newClaudeOAuthService
	newClaudeOAuthService = func(*config.Config, string) claudeOAuthService { return claudeSvc }
	t.Cleanup(func() { newClaudeOAuthService = origClaude })

	setupTarget := func(provider, fileName string, meta map[string]any) *coreauth.Auth {
		raw, _ := json.Marshal(meta)
		path := filepath.Join(authDir, fileName)
		if errWrite := os.WriteFile(path, raw, 0o600); errWrite != nil {
			t.Fatalf("write %s: %v", fileName, errWrite)
		}
		auth := &coreauth.Auth{
			ID:             fileName,
			FileName:       fileName,
			Provider:       provider,
			RequiresSignIn: true,
			Metadata:       meta,
			Attributes:     map[string]string{coreauth.AttributePath: path},
		}
		auth.EnsureIndex()
		registered, errReg := manager.Register(context.Background(), auth)
		if errReg != nil {
			t.Fatalf("register %s: %v", fileName, errReg)
		}
		return registered
	}

	claudeAuth := setupTarget("claude", "claude-custom.json", map[string]any{"type": "claude", "email": "a@x.test", "account_uuid": "uuid-a", "access_token": "old", "refresh_token": "old"})

	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir, Port: 8317}, manager)
	router := gin.New()
	router.POST("/v8/management/oauth/auth-url", h.StartOAuthV8)
	router.POST("/v8/management/oauth/callback", h.PostOAuthCallbackV8)
	router.GET("/v8/management/oauth/status", h.GetAuthStatus)

	// Claude targeted relogin via auth_index (omitting name & provider) rejects mismatched account_uuid, then succeeds on match.
	claudeSvc.accountUUID = "uuid-wrong"
	wClaudeMismatch := httptest.NewRecorder()
	reqClaudeMismatch := httptest.NewRequest(http.MethodPost, "/v8/management/oauth/auth-url", strings.NewReader(`{"auth_index":"`+claudeAuth.Index+`"}`))
	reqClaudeMismatch.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wClaudeMismatch, reqClaudeMismatch)
	if wClaudeMismatch.Code != http.StatusOK {
		t.Fatalf("claude StartOAuthV8 by auth_index status = %d: %s", wClaudeMismatch.Code, wClaudeMismatch.Body.String())
	}
	var claudeMismatchStart struct {
		State        string `json:"state"`
		TargetAuthID string `json:"target_auth_id"`
	}
	_ = json.Unmarshal(wClaudeMismatch.Body.Bytes(), &claudeMismatchStart)
	if claudeMismatchStart.TargetAuthID != "claude-custom.json" {
		t.Fatalf("claude target_auth_id = %q, want claude-custom.json", claudeMismatchStart.TargetAuthID)
	}
	if st := pollOAuthStatusUntilDone(t, router, claudeMismatchStart.State); st["status"] != "error" {
		t.Fatalf("claude mismatch status = %#v, want error", st)
	}

	claudeSvc.accountUUID = "uuid-a"
	claudeSvc.accessToken = "claude-fresh-ok"
	wClaudeMatch := httptest.NewRecorder()
	reqClaudeMatch := httptest.NewRequest(http.MethodPost, "/v8/management/oauth/auth-url", strings.NewReader(`{"auth_index":"`+claudeAuth.Index+`"}`))
	reqClaudeMatch.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(wClaudeMatch, reqClaudeMatch)
	var claudeMatchStart struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(wClaudeMatch.Body.Bytes(), &claudeMatchStart)
	if st := pollOAuthStatusUntilDone(t, router, claudeMatchStart.State); st["status"] != "ok" || st["auth_id"] != "claude-custom.json" || st["adopted"] != true {
		t.Fatalf("claude match status = %#v, want ok & adopted", st)
	}
}

func TestTargetedOAuthReloginReviewEdgeCasesAndVerification(t *testing.T) {
	gin.SetMode(gin.TestMode)

	authDir := t.TempDir()
	manager := coreauth.NewManager(nil, nil, nil)

	h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir, Port: 8317}, manager)
	router := gin.New()
	router.POST("/v8/management/oauth/auth-url", h.StartOAuthV8)
	router.GET("/v8/management/oauth/status", h.GetAuthStatus)

	// Claude organization_uuid isolation: same email + account_uuid in a different organization_uuid must be rejected.
	claudeOrgSvc := &targetedTestClaudeOAuthService{
		authDir:     authDir,
		email:       "a@x.test",
		accountUUID: "uuid-a",
		orgUUID:     "org-b",
		accessToken: "claude-org-b-token",
	}
	origClaude := newClaudeOAuthService
	newClaudeOAuthService = func(*config.Config, string) claudeOAuthService { return claudeOrgSvc }
	t.Cleanup(func() { newClaudeOAuthService = origClaude })

	claudeOrgPath := filepath.Join(authDir, "claude-org-a.json")
	claudeOrgMeta := map[string]any{
		"type":              "claude",
		"email":             "a@x.test",
		"account_uuid":      "uuid-a",
		"organization_uuid": "org-a",
		"access_token":      "old-org-a-token",
		"refresh_token":     "old-org-a-refresh",
	}
	rawClaudeOrg, _ := json.Marshal(claudeOrgMeta)
	if errWrite := os.WriteFile(claudeOrgPath, rawClaudeOrg, 0o600); errWrite != nil {
		t.Fatalf("write claude-org-a.json: %v", errWrite)
	}
	if _, errReg := manager.Register(context.Background(), &coreauth.Auth{
		ID:             "claude-org-a.json",
		FileName:       "claude-org-a.json",
		Provider:       "claude",
		RequiresSignIn: true,
		Metadata:       claudeOrgMeta,
		Attributes:     map[string]string{coreauth.AttributePath: claudeOrgPath},
	}); errReg != nil {
		t.Fatalf("register claude-org-a.json: %v", errReg)
	}

	wOrgMismatch := httptest.NewRecorder()
	router.ServeHTTP(wOrgMismatch, httptest.NewRequest(http.MethodPost, "/v8/management/oauth/auth-url", strings.NewReader(`{"provider":"claude","name":"claude-org-a.json"}`)))
	var orgMismatchStart struct{ State string }
	_ = json.Unmarshal(wOrgMismatch.Body.Bytes(), &orgMismatchStart)
	if st := pollOAuthStatusUntilDone(t, router, orgMismatchStart.State); st["status"] != "error" || st["error"] != "Authenticated account does not match target credential" {
		t.Fatalf("claude org mismatch status = %#v, want error", st)
	}

	claudeOrgSvc.orgUUID = "org-a"
	claudeOrgSvc.accessToken = "claude-org-a-fresh"
	wOrgMatch := httptest.NewRecorder()
	router.ServeHTTP(wOrgMatch, httptest.NewRequest(http.MethodPost, "/v8/management/oauth/auth-url", strings.NewReader(`{"provider":"claude","name":"claude-org-a.json"}`)))
	var orgMatchStart struct{ State string }
	_ = json.Unmarshal(wOrgMatch.Body.Bytes(), &orgMatchStart)
	if st := pollOAuthStatusUntilDone(t, router, orgMatchStart.State); st["status"] != "ok" || st["auth_id"] != "claude-org-a.json" || st["adopted"] != true {
		t.Fatalf("claude org match status = %#v, want ok & adopted", st)
	}
}
