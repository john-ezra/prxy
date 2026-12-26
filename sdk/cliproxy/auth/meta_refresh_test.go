package auth

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

type apiKeyGuardRefreshExecutor struct {
	id    string
	calls atomic.Int32
}

func (e *apiKeyGuardRefreshExecutor) Identifier() string { return e.id }
func (e *apiKeyGuardRefreshExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *apiKeyGuardRefreshExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, nil
}
func (e *apiKeyGuardRefreshExecutor) Refresh(_ context.Context, auth *Auth) (*Auth, error) {
	e.calls.Add(1)
	return auth.Clone(), nil
}
func (e *apiKeyGuardRefreshExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}
func (e *apiKeyGuardRefreshExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}

func TestForceRefreshSkipsExplicitAPIKeyCredentials(t *testing.T) {
	m := NewManager(nil, nil, nil)
	kimiExec := &apiKeyGuardRefreshExecutor{id: "kimi"}
	codexExec := &apiKeyGuardRefreshExecutor{id: "codex"}
	m.RegisterExecutor(kimiExec)
	m.RegisterExecutor(codexExec)

	apiKeyAuth := &Auth{
		ID:         "kimi-static.json",
		Provider:   "kimi",
		Status:     StatusActive,
		Attributes: map[string]string{AttributeAuthKind: AuthKindAPIKey},
		Metadata: map[string]any{
			"type":          "kimi",
			"auth_kind":     "apikey",
			"access_token":  "static-token",
			"refresh_token": "stray-refresh-token",
		},
		Runtime: struct{}{},
	}
	siwcAuth := &Auth{
		ID:         "codex-siwc.json",
		Provider:   "codex",
		Status:     StatusActive,
		Attributes: map[string]string{AttributeAuthKind: AuthKindAPIKey},
		Metadata: map[string]any{
			"type":          "codex",
			"auth_kind":     "apikey",
			"use_siwc":      true,
			"access_token":  "outer-token",
			"refresh_token": "siwc-refresh-token",
		},
	}
	if _, errReg := m.Register(context.Background(), apiKeyAuth); errReg != nil {
		t.Fatalf("Register(apiKeyAuth) error = %v", errReg)
	}
	if _, errReg := m.Register(context.Background(), siwcAuth); errReg != nil {
		t.Fatalf("Register(siwcAuth) error = %v", errReg)
	}

	if _, errForce := m.ForceRefreshAuth(context.Background(), apiKeyAuth.ID); errForce == nil {
		t.Fatal("ForceRefreshAuth(apikey) succeeded, want error")
	}
	if got := kimiExec.calls.Load(); got != 0 {
		t.Fatalf("ForceRefreshAuth(apikey) called Refresh %d times, want 0", got)
	}

	results := m.ForceRefreshAll(context.Background())
	for _, res := range results {
		if res.ID == apiKeyAuth.ID {
			t.Fatalf("ForceRefreshAll() unexpectedly included apikey credential: %+v", res)
		}
	}
	if got := kimiExec.calls.Load(); got != 0 {
		t.Fatalf("ForceRefreshAll() called apikey Refresh %d times, want 0", got)
	}
	if got := codexExec.calls.Load(); got != 1 {
		t.Fatalf("ForceRefreshAll() called Codex SIWC Refresh %d times, want 1", got)
	}

	// File-backed plugin credential carrying only Attributes["api_key"] (as loaded by FileTokenStore.List)
	// must also be blocked from ForceRefreshAuth and ForceRefreshAll.
	pluginExec := &apiKeyGuardRefreshExecutor{id: "acme"}
	m.RegisterExecutor(pluginExec)
	pluginFileStoreAuth := &Auth{
		ID:       "acme-filestore.json",
		FileName: "acme-filestore.json",
		Provider: "acme",
		Status:   StatusActive,
		Attributes: map[string]string{
			AttributeAPIKey:        "sk-plugin-key",
			AttributePath:          "/auths/acme-filestore.json",
			AttributeSource:        "/auths/acme-filestore.json",
			AttributeSourceBackend: AuthSourceFile,
		},
		Metadata: map[string]any{
			"type":          "acme",
			"refresh_token": "stray-plugin-refresh",
		},
	}
	if _, errReg := m.Register(context.Background(), pluginFileStoreAuth); errReg != nil {
		t.Fatalf("Register(pluginFileStoreAuth) error = %v", errReg)
	}
	if _, errForce := m.ForceRefreshAuth(context.Background(), pluginFileStoreAuth.ID); errForce == nil {
		t.Fatal("ForceRefreshAuth(file-backed plugin api_key) succeeded, want error")
	}
	if authHasRefreshCredential(pluginFileStoreAuth) {
		t.Fatal("authHasRefreshCredential(file-backed plugin api_key) = true, want false")
	}
	results = m.ForceRefreshAll(context.Background())
	for _, res := range results {
		if res.ID == pluginFileStoreAuth.ID {
			t.Fatalf("ForceRefreshAll() unexpectedly included file-backed plugin api_key: %+v", res)
		}
	}
	if got := pluginExec.calls.Load(); got != 0 {
		t.Fatalf("file-backed plugin api_key called Refresh %d times, want 0", got)
	}

	// Non-Codex provider carrying use_siwc=true must NOT override explicit apikey classification.
	nonCodexSIWC := &Auth{
		ID:         "kimi-use-siwc-apikey.json",
		Provider:   "kimi",
		Status:     StatusActive,
		Attributes: map[string]string{AttributeAuthKind: AuthKindAPIKey},
		Metadata: map[string]any{
			"type":          "kimi",
			"auth_kind":     "apikey",
			"use_siwc":      true,
			"refresh_token": "stray-refresh",
		},
	}
	if IsCodexUseSIWC(nonCodexSIWC) {
		t.Fatal("IsCodexUseSIWC(kimi) = true, want false")
	}
	if got := nonCodexSIWC.AuthKind(); got != AuthKindAPIKey {
		t.Fatalf("non-Codex use_siwc AuthKind() = %q, want %q", got, AuthKindAPIKey)
	}
	if authHasRefreshCredential(nonCodexSIWC) {
		t.Fatal("authHasRefreshCredential(non-Codex use_siwc apikey) = true, want false")
	}
}

func TestResolveCodexAPIKeyConfigIgnoresFileBackedAuthWithSharedBaseURL(t *testing.T) {
	cfg := &internalconfig.Config{
		CodexKey: []internalconfig.CodexKey{{
			APIKey:  "sk-config-codex",
			BaseURL: "https://codex.shared.example/v1",
			Models:  []internalconfig.CodexModel{{Name: "upstream-config-model", Alias: "alias-model"}},
		}},
	}
	fileAuth := &Auth{
		ID:       "codex-file.json",
		FileName: "codex-file.json",
		Provider: "codex",
		Attributes: map[string]string{
			AttributeAuthKind:      AuthKindAPIKey,
			AttributePath:          "/auths/codex-file.json",
			AttributeSource:        "/auths/codex-file.json",
			AttributeSourceBackend: AuthSourceFile,
			"base_url":             "https://codex.shared.example/v1",
		},
		Metadata: map[string]any{
			"type":         "codex",
			"auth_kind":    "apikey",
			"access_token": "file-codex-token",
		},
	}
	if entry := resolveCodexAPIKeyConfig(cfg, fileAuth); entry != nil {
		t.Fatalf("resolveCodexAPIKeyConfig(file auth with shared base_url) = %+v, want nil", entry)
	}

	configAuth := &Auth{
		ID:       "codex:0",
		Provider: "codex",
		Attributes: map[string]string{
			AttributeAuthKind:      AuthKindAPIKey,
			AttributeAPIKey:        "sk-config-codex",
			AttributeSource:        "config:codex",
			AttributeSourceBackend: AuthSourceConfig,
			"base_url":             "https://codex.shared.example/v1",
		},
	}
	if entry := resolveCodexAPIKeyConfig(cfg, configAuth); entry == nil || entry.APIKey != "sk-config-codex" {
		t.Fatalf("resolveCodexAPIKeyConfig(config auth) = %+v, want sk-config-codex", entry)
	}
}

type blockingRefreshExecutor struct {
	provider  string
	started   chan struct{}
	release   chan struct{}
	refreshFn func(*Auth) (*Auth, error)
}

func (e *blockingRefreshExecutor) Identifier() string { return e.provider }
func (e *blockingRefreshExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, errors.New("not implemented")
}
func (e *blockingRefreshExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, errors.New("not implemented")
}
func (e *blockingRefreshExecutor) Refresh(_ context.Context, a *Auth) (*Auth, error) {
	close(e.started)
	<-e.release
	return e.refreshFn(a)
}
func (e *blockingRefreshExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, errors.New("not implemented")
}
func (e *blockingRefreshExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, errors.New("not implemented")
}

func TestRuntimeOnlyPluginFileAPIKeyDisallowsForceRefresh(t *testing.T) {
	virtualPluginAPIKey := &Auth{
		ID:       "acme.json#0",
		FileName: "acme.json",
		Provider: "acme",
		Attributes: map[string]string{
			AttributeAuthKind:      "setup_token",
			AttributeAPIKey:        "sk-static-virtual",
			AttributeRuntimeOnly:   "true",
			AttributeSourceBackend: AuthSourceFile,
			AttributePath:          "/auths/acme.json",
		},
		Metadata: map[string]any{
			"type":          "acme",
			"refresh_token": "rt-stale",
		},
	}
	if !authDisallowsRefresh(virtualPluginAPIKey) {
		t.Fatal("authDisallowsRefresh(runtime_only file plugin setup_token+api_key) = false, want true")
	}
}
