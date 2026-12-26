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
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestConfigV8APIKeysExposeAuthIndex_Issue6287(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	rawYAML := `config-version: 8
port: 8317
api-keys:
  codex:
    - name: codex-group
      base-url: https://api.openai.invalid
      keys:
        - api-key: sk-codex-1
        - api-key: sk-codex-2
  claude:
    - name: claude-group
      base-url: https://api.anthropic.invalid
      keys:
        - api-key: sk-claude-1
`
	if err := os.WriteFile(path, []byte(rawYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}

	synth := synthesizer.NewConfigSynthesizer()
	synthCtx := &synthesizer.SynthesisContext{
		Config:      cfg,
		Now:         time.Now(),
		IDGenerator: synthesizer.NewStableIDGenerator(),
	}
	auths, err := synth.Synthesize(synthCtx)
	if err != nil {
		t.Fatalf("synthesize auths: %v", err)
	}

	manager := coreauth.NewManager(nil, nil, nil)
	expectedIndexes := make(map[string]string)
	for _, a := range auths {
		if _, errReg := manager.Register(context.Background(), a); errReg != nil {
			t.Fatalf("register auth: %v", errReg)
		}
		apiKey := a.Attributes["api_key"]
		idx := a.EnsureIndex()
		if idx == "" {
			t.Fatalf("auth %s has empty EnsureIndex", a.ID)
		}
		expectedIndexes[a.Provider+":"+apiKey] = idx
	}

	h := &Handler{cfg: cfg, configFilePath: path, authManager: manager}

	router := gin.New()
	router.GET("/v8/management/config", h.ConfigV8)
	router.GET("/v8/management/config.yaml", h.ConfigV8)
	router.GET("/v8/management/config/*path", h.ConfigV8)
	router.PUT("/v8/management/config/*path", h.ConfigV8)
	router.PATCH("/v8/management/config", h.ConfigV8)

	// 1. GET /v8/management/config/api-keys/codex
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys/codex", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v8/management/config/api-keys/codex: status=%d body=%s", rec.Code, rec.Body.String())
	}

	var codexGroups []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &codexGroups); err != nil {
		t.Fatalf("decode codex groups: %v", err)
	}
	if len(codexGroups) != 1 {
		t.Fatalf("expected 1 codex group, got %d", len(codexGroups))
	}
	keys, ok := codexGroups[0]["keys"].([]any)
	if !ok || len(keys) != 2 {
		t.Fatalf("expected 2 keys in codex group, got %#v", codexGroups[0]["keys"])
	}
	for i, k := range keys {
		keyMap, ok := k.(map[string]any)
		if !ok {
			t.Fatalf("key %d is not map: %#v", i, k)
		}
		apiKey, _ := keyMap["api-key"].(string)
		authIndex, _ := keyMap["auth_index"].(string)
		wantIndex := expectedIndexes["codex:"+apiKey]
		if wantIndex == "" {
			t.Fatalf("missing expected index for codex key %s", apiKey)
		}
		if authIndex != wantIndex {
			t.Fatalf("codex key %s: auth_index = %q, want %q", apiKey, authIndex, wantIndex)
		}
	}

	// 2. GET /v8/management/config/api-keys
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v8/management/config/api-keys: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var allAPIKeys map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &allAPIKeys); err != nil {
		t.Fatalf("decode all api-keys: %v", err)
	}
	claudeVal, ok := allAPIKeys["claude"].([]any)
	if !ok || len(claudeVal) != 1 {
		t.Fatalf("expected claude in api-keys, got %#v", allAPIKeys["claude"])
	}
	claudeGroup := claudeVal[0].(map[string]any)
	claudeKeys := claudeGroup["keys"].([]any)
	claudeKeyMap := claudeKeys[0].(map[string]any)
	if got := claudeKeyMap["auth_index"]; got != expectedIndexes["claude:sk-claude-1"] {
		t.Fatalf("claude key auth_index = %q, want %q", got, expectedIndexes["claude:sk-claude-1"])
	}

	// 3. GET /v8/management/config (root)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v8/management/config: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var fullConfig map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &fullConfig); err != nil {
		t.Fatalf("decode full config: %v", err)
	}
	configAPIKeys, ok := fullConfig["api-keys"].(map[string]any)
	if !ok {
		t.Fatalf("full config missing api-keys object: %#v", fullConfig["api-keys"])
	}
	codexFromRoot := configAPIKeys["codex"].([]any)[0].(map[string]any)["keys"].([]any)[0].(map[string]any)
	if got := codexFromRoot["auth_index"]; got != expectedIndexes["codex:sk-codex-1"] {
		t.Fatalf("root config codex auth_index = %q, want %q", got, expectedIndexes["codex:sk-codex-1"])
	}

	// 4. GET /v8/management/config.yaml should not contain auth_index
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config.yaml", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v8/management/config.yaml: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "auth_index") {
		t.Fatal("config.yaml output must not contain auth_index")
	}

	// 5. PUT round-trip with payload containing auth_index
	codexJSON, _ := json.Marshal(codexGroups)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/v8/management/config/api-keys/codex", strings.NewReader(string(codexJSON)))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /v8/management/config/api-keys/codex with auth_index: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Verify disk config does not have auth_index
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "auth_index") {
		t.Fatal("saved config.yaml must not contain auth_index")
	}

	// 6. PATCH on root containing auth_index in api-keys
	patchBody := `{"api-keys":{"claude":[{"name":"claude-group","base-url":"https://api.anthropic.invalid","keys":[{"api-key":"sk-claude-1","auth_index":"arbitrary-ignore"}]}]}}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPatch, "/v8/management/config", strings.NewReader(patchBody))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /v8/management/config with auth_index: status=%d body=%s", rec.Code, rec.Body.String())
	}

	saved, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "auth_index") {
		t.Fatal("saved config.yaml after PATCH must not contain auth_index")
	}

	// 7. Fallback when authManager is nil
	hNoManager := &Handler{cfg: cfg, configFilePath: path, authManager: nil}
	routerNoManager := gin.New()
	routerNoManager.GET("/v8/management/config/*path", hNoManager.ConfigV8)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys/codex", nil)
	routerNoManager.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with nil authManager: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var noManagerGroups []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &noManagerGroups); err != nil {
		t.Fatalf("decode codex groups: %v", err)
	}
	key0 := noManagerGroups[0]["keys"].([]any)[0].(map[string]any)
	if got := key0["auth_index"]; got != expectedIndexes["codex:sk-codex-1"] {
		t.Fatalf("fallback auth_index = %q, want %q", got, expectedIndexes["codex:sk-codex-1"])
	}

	// 10. Plugin options and headers retaining auth_index outside of credential level
	pluginYAML := `config-version: 8
port: 8317
plugins:
  configs:
    custom-plugin:
      enabled: true
      options:
        auth_index: keep-this-plugin-field
api-keys:
  codex:
    - name: codex-group
      base-url: https://api.openai.invalid
      headers:
        auth_index: keep-group-header
      keys:
        - api-key: sk-codex-headers
          headers:
            auth_index: keep-key-header
`
	pluginPath := filepath.Join(dir, "plugin-config.yaml")
	if errWrite := os.WriteFile(pluginPath, []byte(pluginYAML), 0600); errWrite != nil {
		t.Fatal(errWrite)
	}
	pluginCfg, errLoadPlugin := config.LoadConfig(pluginPath)
	if errLoadPlugin != nil {
		t.Fatal(errLoadPlugin)
	}
	hPlugin := &Handler{cfg: pluginCfg, configFilePath: pluginPath}
	routerPlugin := gin.New()
	routerPlugin.GET("/v8/management/config/*path", hPlugin.ConfigV8)
	routerPlugin.PUT("/v8/management/config/*path", hPlugin.ConfigV8)

	// Fetch codex keys with auth_index injected
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys/codex", nil)
	routerPlugin.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET codex with plugin: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pluginCodexGroups []map[string]any
	if errDecode := json.Unmarshal(rec.Body.Bytes(), &pluginCodexGroups); errDecode != nil {
		t.Fatal(errDecode)
	}

	// PUT codex keys back (round-trip with auth_index)
	codexBytes, _ := json.Marshal(pluginCodexGroups)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/v8/management/config/api-keys/codex", strings.NewReader(string(codexBytes)))
	req.Header.Set("Content-Type", "application/json")
	routerPlugin.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT codex: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Read saved config on disk: plugin option auth_index and headers auth_index MUST be intact!
	savedPluginData, errRead := os.ReadFile(pluginPath)
	if errRead != nil {
		t.Fatal(errRead)
	}
	savedPluginStr := string(savedPluginData)
	if !strings.Contains(savedPluginStr, "keep-this-plugin-field") {
		t.Fatalf("plugin option auth_index was stripped! saved config:\n%s", savedPluginStr)
	}
	if !strings.Contains(savedPluginStr, "keep-group-header") {
		t.Fatalf("group header auth_index was stripped! saved config:\n%s", savedPluginStr)
	}
	if !strings.Contains(savedPluginStr, "keep-key-header") {
		t.Fatalf("key header auth_index was stripped! saved config:\n%s", savedPluginStr)
	}

	// 12. Unnormalized prefix (prefix: /team/) matches live credential with normalized prefix
	unnormalizedPrefixYAML := `config-version: 8
port: 8317
api-keys:
  codex:
    - name: codex-team
      prefix: /team/
      base-url: https://api.openai.invalid
      keys:
        - api-key: sk-codex-team
`
	prefixPath := filepath.Join(dir, "prefix-config.yaml")
	if errWrite := os.WriteFile(prefixPath, []byte(unnormalizedPrefixYAML), 0600); errWrite != nil {
		t.Fatal(errWrite)
	}
	prefixCfg, errLoadPrefix := config.LoadConfig(prefixPath)
	if errLoadPrefix != nil {
		t.Fatal(errLoadPrefix)
	}
	prefixAuths, errPrefixSynth := synth.Synthesize(&synthesizer.SynthesisContext{
		Config:      prefixCfg,
		Now:         time.Now(),
		IDGenerator: synthesizer.NewStableIDGenerator(),
	})
	if errPrefixSynth != nil || len(prefixAuths) != 1 {
		t.Fatalf("synthesize prefix auth: %v, len=%d", errPrefixSynth, len(prefixAuths))
	}
	prefixManager := coreauth.NewManager(nil, nil, nil)
	if _, errReg := prefixManager.Register(context.Background(), prefixAuths[0]); errReg != nil {
		t.Fatal(errReg)
	}
	expectedPrefixIndex := prefixAuths[0].EnsureIndex()

	hPrefix := &Handler{cfg: prefixCfg, configFilePath: prefixPath, authManager: prefixManager}
	routerPrefix := gin.New()
	routerPrefix.GET("/v8/management/config/*path", hPrefix.ConfigV8)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys/codex", nil)
	routerPrefix.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v8/management/config/api-keys/codex: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var prefixGroups []map[string]any
	if errDecode := json.Unmarshal(rec.Body.Bytes(), &prefixGroups); errDecode != nil {
		t.Fatal(errDecode)
	}
	prefixKey0 := prefixGroups[0]["keys"].([]any)[0].(map[string]any)
	if got := prefixKey0["auth_index"]; got != expectedPrefixIndex {
		t.Fatalf("prefix key auth_index = %q, want %q", got, expectedPrefixIndex)
	}

	// 21. Claude group with empty key entry [{}, {key-a}, {key-b}]: empty key has no index, A gets A, B gets B
	claudeEmptyKeyYAML := `config-version: 8
port: 8317
api-keys:
  claude:
    - name: claude-group
      keys:
        - {}
        - api-key: sk-claude-real-a
        - api-key: sk-claude-real-b
`
	claudeEmptyPath := filepath.Join(dir, "claude-empty-key.yaml")
	if errWrite := os.WriteFile(claudeEmptyPath, []byte(claudeEmptyKeyYAML), 0600); errWrite != nil {
		t.Fatal(errWrite)
	}
	claudeEmptyCfg, errLoadClaudeEmpty := config.LoadConfig(claudeEmptyPath)
	if errLoadClaudeEmpty != nil {
		t.Fatal(errLoadClaudeEmpty)
	}
	claudeEmptyAuths, errClaudeSynth := synth.Synthesize(&synthesizer.SynthesisContext{
		Config:      claudeEmptyCfg,
		Now:         time.Now(),
		IDGenerator: synthesizer.NewStableIDGenerator(),
	})
	// Empty Claude key with no base-url is skipped by synthesizeClaudeKeys, producing 2 auths: A and B
	if errClaudeSynth != nil || len(claudeEmptyAuths) != 2 {
		t.Fatalf("synthesize claude empty auths: %v, len=%d", errClaudeSynth, len(claudeEmptyAuths))
	}
	claudeEmptyManager := coreauth.NewManager(nil, nil, nil)
	for _, a := range claudeEmptyAuths {
		if _, errReg := claudeEmptyManager.Register(context.Background(), a); errReg != nil {
			t.Fatal(errReg)
		}
	}
	wantClaudeA := claudeEmptyAuths[0].EnsureIndex()
	wantClaudeB := claudeEmptyAuths[1].EnsureIndex()
	if wantClaudeA == "" || wantClaudeB == "" || wantClaudeA == wantClaudeB {
		t.Fatalf("expected distinct indexes for A and B: %q vs %q", wantClaudeA, wantClaudeB)
	}

	hClaudeEmpty := &Handler{cfg: claudeEmptyCfg, configFilePath: claudeEmptyPath, authManager: claudeEmptyManager}
	routerClaudeEmpty := gin.New()
	routerClaudeEmpty.GET("/v8/management/config/*path", hClaudeEmpty.ConfigV8)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys/claude", nil)
	routerClaudeEmpty.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET claude empty: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var claudeEmptyGroups []map[string]any
	if errDecode := json.Unmarshal(rec.Body.Bytes(), &claudeEmptyGroups); errDecode != nil {
		t.Fatal(errDecode)
	}
	emptyGroupKeys := claudeEmptyGroups[0]["keys"].([]any)
	if len(emptyGroupKeys) != 3 {
		t.Fatalf("expected 3 keys in claude response, got %d", len(emptyGroupKeys))
	}
	// Key 0 was empty, should have no auth_index
	if gotEmpty := emptyGroupKeys[0].(map[string]any)["auth_index"]; gotEmpty != nil {
		t.Fatalf("claude empty key auth_index = %v, want nil", gotEmpty)
	}
	// Key 1 is A
	if gotA := emptyGroupKeys[1].(map[string]any)["auth_index"]; gotA != wantClaudeA {
		t.Fatalf("claude key 1 auth_index = %q, want %q", gotA, wantClaudeA)
	}
	// Key 2 is B
	if gotB := emptyGroupKeys[2].(map[string]any)["auth_index"]; gotB != wantClaudeB {
		t.Fatalf("claude key 2 auth_index = %q, want %q", gotB, wantClaudeB)
	}

	// 22. Codex with multiple empty API keys in the same group with different models (non-deduplicated)
	codexEmptyKeysYAML := `config-version: 8
port: 8317
api-keys:
  codex:
    - name: codex-models-group
      base-url: https://api.openai.invalid
      keys:
        - api-key: ""
          models:
            - name: gpt-5
              alias: gpt-5
        - api-key: ""
          models:
            - name: gpt-6
              alias: gpt-6
`
	codexEmptyPath := filepath.Join(dir, "codex-empty-keys.yaml")
	if errWrite := os.WriteFile(codexEmptyPath, []byte(codexEmptyKeysYAML), 0600); errWrite != nil {
		t.Fatal(errWrite)
	}
	codexEmptyCfg, errLoadCodexEmpty := config.LoadConfig(codexEmptyPath)
	if errLoadCodexEmpty != nil {
		t.Fatal(errLoadCodexEmpty)
	}
	codexEmptyAuths, errCodexSynth := synth.Synthesize(&synthesizer.SynthesisContext{
		Config:      codexEmptyCfg,
		Now:         time.Now(),
		IDGenerator: synthesizer.NewStableIDGenerator(),
	})
	if errCodexSynth != nil || len(codexEmptyAuths) != 2 {
		t.Fatalf("synthesize codex empty auths: %v, len=%d", errCodexSynth, len(codexEmptyAuths))
	}
	wantCodexModel0 := codexEmptyAuths[0].EnsureIndex()
	wantCodexModel1 := codexEmptyAuths[1].EnsureIndex()
	if wantCodexModel0 == "" || wantCodexModel1 == "" || wantCodexModel0 == wantCodexModel1 {
		t.Fatalf("expected distinct indexes for codex empty keys: %q vs %q", wantCodexModel0, wantCodexModel1)
	}

	hCodexEmpty := &Handler{cfg: codexEmptyCfg, configFilePath: codexEmptyPath}
	routerCodexEmpty := gin.New()
	routerCodexEmpty.GET("/v8/management/config/*path", hCodexEmpty.ConfigV8)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/v8/management/config/api-keys/codex", nil)
	routerCodexEmpty.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET codex empty keys: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var codexEmptyGroups []map[string]any
	if errDecode := json.Unmarshal(rec.Body.Bytes(), &codexEmptyGroups); errDecode != nil {
		t.Fatal(errDecode)
	}
	codexKeys := codexEmptyGroups[0]["keys"].([]any)
	if len(codexKeys) != 2 {
		t.Fatalf("expected 2 keys, got %d", len(codexKeys))
	}
	if got0 := codexKeys[0].(map[string]any)["auth_index"]; got0 != wantCodexModel0 {
		t.Fatalf("codex key 0 auth_index = %q, want %q", got0, wantCodexModel0)
	}
	if got1 := codexKeys[1].(map[string]any)["auth_index"]; got1 != wantCodexModel1 {
		t.Fatalf("codex key 1 auth_index = %q, want %q", got1, wantCodexModel1)
	}

}
