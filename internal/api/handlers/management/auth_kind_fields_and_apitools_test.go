package management

import (
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func applySDKFieldPatchForTest(target *coreauth.Auth, fields map[string]json.RawMessage) error {
	patch, errParse := sdkAuth.ParseCredentialFieldPatch(fields)
	if errParse != nil {
		return errParse
	}
	patch.Apply(target)
	return nil
}

func TestSyncAuthFileMetadataFieldsSyncsAuthKindAndUseSIWC(t *testing.T) {
	auth := &coreauth.Auth{
		ID:         "kimi-toggle.json",
		Provider:   "kimi",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
		Metadata:   map[string]any{"type": "kimi", "auth_kind": "apikey", "access_token": "tok"},
	}
	if errPatch := applySDKFieldPatchForTest(auth, map[string]json.RawMessage{"auth_kind": json.RawMessage(`"oauth"`)}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(oauth): %v", errPatch)
	}
	if got := auth.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindOAuth {
		t.Fatalf("apikey->oauth Attributes[auth_kind] = %q, want %q", got, coreauth.AuthKindOAuth)
	}
	if got := auth.AuthKind(); got != coreauth.AuthKindOAuth {
		t.Fatalf("apikey->oauth AuthKind() = %q, want %q", got, coreauth.AuthKindOAuth)
	}

	if errPatch := applySDKFieldPatchForTest(auth, map[string]json.RawMessage{"auth_kind": json.RawMessage(`"api_key"`)}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(api_key): %v", errPatch)
	}
	if got := auth.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindAPIKey {
		t.Fatalf("oauth->api_key Attributes[auth_kind] = %q, want %q", got, coreauth.AuthKindAPIKey)
	}

	if errPatch := applySDKFieldPatchForTest(auth, map[string]json.RawMessage{"auth_kind": json.RawMessage("null")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(null): %v", errPatch)
	}
	if _, exists := auth.Metadata["auth_kind"]; exists {
		t.Fatalf("auth_kind=null left key in Metadata: %v", auth.Metadata)
	}
	if got := auth.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindOAuth {
		t.Fatalf("delete auth_kind Attributes[auth_kind] = %q, want %q", got, coreauth.AuthKindOAuth)
	}

	codexAuth := &coreauth.Auth{
		ID:         "codex-siwc.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
		Metadata:   map[string]any{"type": "codex", "auth_kind": "apikey"},
	}
	if errPatch := applySDKFieldPatchForTest(codexAuth, map[string]json.RawMessage{"use_siwc": json.RawMessage("true")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=true): %v", errPatch)
	}
	if got := codexAuth.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindOAuth {
		t.Fatalf("codex use_siwc=true Attributes[auth_kind] = %q, want %q", got, coreauth.AuthKindOAuth)
	}
	if errPatch := applySDKFieldPatchForTest(codexAuth, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=false): %v", errPatch)
	}
	if got := codexAuth.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindAPIKey {
		t.Fatalf("codex use_siwc=false Attributes[auth_kind] = %q, want %q", got, coreauth.AuthKindAPIKey)
	}

	// Non-Codex plugin credential declaring auth_kind only in Attributes must not lose it when use_siwc changes.
	pluginSetup := &coreauth.Auth{
		ID:         "acme-setup.json",
		Provider:   "acme",
		Attributes: map[string]string{coreauth.AttributeAuthKind: "setup_token"},
		Metadata:   map[string]any{"type": "acme"},
	}
	if errPatch := applySDKFieldPatchForTest(pluginSetup, map[string]json.RawMessage{"use_siwc": json.RawMessage("true")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(acme use_siwc): %v", errPatch)
	}
	if got := pluginSetup.Attributes[coreauth.AttributeAuthKind]; got != "setup_token" {
		t.Fatalf("non-Codex plugin setup_token lost on use_siwc patch: got %q, want setup_token", got)
	}

	pluginAttrAPIKey := &coreauth.Auth{
		ID:         "acme-apikey.json",
		Provider:   "acme",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
		Metadata:   map[string]any{"type": "acme", "access_token": "tok"},
	}
	if errPatch := applySDKFieldPatchForTest(pluginAttrAPIKey, map[string]json.RawMessage{"use_siwc": json.RawMessage("true")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(acme apikey use_siwc): %v", errPatch)
	}
	if got := pluginAttrAPIKey.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindAPIKey {
		t.Fatalf("non-Codex plugin apikey lost on use_siwc patch: got %q, want %q", got, coreauth.AuthKindAPIKey)
	}

	// Invalid non-string/non-null auth_kind values and nested auth_kind.* paths must be rejected before mutating state.
	for _, tc := range []struct {
		name  string
		patch map[string]json.RawMessage
	}{
		{name: "boolean", patch: map[string]json.RawMessage{"auth_kind": json.RawMessage("false")}},
		{name: "number", patch: map[string]json.RawMessage{"auth_kind": json.RawMessage("123")}},
		{name: "array", patch: map[string]json.RawMessage{"auth_kind": json.RawMessage(`["apikey"]`)}},
		{name: "nested", patch: map[string]json.RawMessage{"auth_kind.sub": json.RawMessage(`"apikey"`)}},
	} {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			target := &coreauth.Auth{
				ID:         "kimi-static.json",
				Provider:   "kimi",
				Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
				Metadata:   map[string]any{"type": "kimi", "auth_kind": "apikey", "access_token": "tok", "refresh_token": "ref"},
			}
			if errPatch := applySDKFieldPatchForTest(target, tc.patch); errPatch == nil {
				t.Fatalf("applySDKFieldPatchForTest(%s) succeeded, want validation error", tc.name)
			}
			if got := target.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindAPIKey {
				t.Fatalf("invalid patch mutated Attributes[auth_kind] = %q, want %q", got, coreauth.AuthKindAPIKey)
			}
		})
	}
}

type staleRawJSONStorage struct {
	raw []byte
}

func (s *staleRawJSONStorage) SaveTokenToFile(string) error { return nil }
func (s *staleRawJSONStorage) RawJSON() []byte              { return s.raw }

func TestSyncAuthFileAuthKindClearIgnoresStaleStorage(t *testing.T) {
	auth := &coreauth.Auth{
		ID:       "plugin-clear.json",
		FileName: "plugin-clear.json",
		Provider: "acme",
		Attributes: map[string]string{
			coreauth.AttributeAuthKind:      coreauth.AuthKindAPIKey,
			coreauth.AttributeSourceBackend: coreauth.AuthSourceFile,
		},
		Metadata: map[string]any{
			"type":         "acme",
			"access_token": "tok",
		},
		Storage: &staleRawJSONStorage{raw: []byte(`{"type":"acme","auth_kind":"apikey","access_token":"tok"}`)},
	}
	if errPatch := applySDKFieldPatchForTest(auth, map[string]json.RawMessage{"auth_kind": json.RawMessage("null")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(auth_kind=null): %v", errPatch)
	}
	if got := auth.Attributes[coreauth.AttributeAuthKind]; got != coreauth.AuthKindOAuth {
		t.Fatalf("Attributes[auth_kind] after clearing = %q, want %q (must not re-read stale Storage)", got, coreauth.AuthKindOAuth)
	}
	if got := auth.AuthKind(); got != coreauth.AuthKindOAuth {
		t.Fatalf("AuthKind() after clearing = %q, want %q", got, coreauth.AuthKindOAuth)
	}
}

func TestProxyURLFromAPIKeyConfigSkipsFileBackedCredential(t *testing.T) {
	cfg := &config.Config{
		CodexKey: []config.CodexKey{
			{
				APIKey:   "sk-config-other",
				BaseURL:  "https://shared.example.com/v1",
				ProxyURL: "http://config-proxy.internal:8080",
			},
		},
	}
	fileAuth := &coreauth.Auth{
		ID:       "codex-static.json",
		FileName: "codex-static.json",
		Provider: "codex",
		Attributes: map[string]string{
			coreauth.AttributeAuthKind:      coreauth.AuthKindAPIKey,
			coreauth.AttributeSource:        "/auths/codex-static.json",
			coreauth.AttributeSourceBackend: coreauth.AuthSourceFile,
			"base_url":                      "https://shared.example.com/v1",
		},
		Metadata: map[string]any{
			"type":         "codex",
			"auth_kind":    "apikey",
			"access_token": "sk-file-static",
		},
	}
	if got := proxyURLFromAPIKeyConfig(cfg, fileAuth); got != "" {
		t.Fatalf("proxyURLFromAPIKeyConfig(file-backed auth) = %q, want empty", got)
	}
}

func TestCodexAttrOnlyAPIKeySurvivesUseSIWCToggleRoundTrip(t *testing.T) {
	codexAuth := &coreauth.Auth{
		ID:         "codex-plugin.json",
		FileName:   "codex-plugin.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
		Metadata:   map[string]any{"type": "codex", "access_token": "static-token"},
	}

	// Turn SIWC on via PATCH metadata update (only use_siwc touched).
	if errPatch := applySDKFieldPatchForTest(codexAuth, map[string]json.RawMessage{"use_siwc": json.RawMessage("true")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=true): %v", errPatch)
	}
	if codexAuth.AuthKind() != coreauth.AuthKindOAuth || codexAuth.Attributes[coreauth.AttributeAuthKind] != coreauth.AuthKindOAuth {
		t.Fatalf("after enabling use_siwc = (kind=%q attr=%q), want (oauth, oauth)", codexAuth.AuthKind(), codexAuth.Attributes[coreauth.AttributeAuthKind])
	}

	// Turn SIWC back off: must restore original apikey instead of falling back to oauth.
	if errPatch := applySDKFieldPatchForTest(codexAuth, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=false): %v", errPatch)
	}
	if codexAuth.AuthKind() != coreauth.AuthKindAPIKey || codexAuth.Attributes[coreauth.AttributeAuthKind] != coreauth.AuthKindAPIKey {
		t.Fatalf("after disabling use_siwc = (kind=%q attr=%q), want (apikey, apikey)", codexAuth.AuthKind(), codexAuth.Attributes[coreauth.AttributeAuthKind])
	}

	// Simultaneous auth_kind:null + use_siwc:true must not resurrect cleared apikey when SIWC is turned off.
	clearedCodex := &coreauth.Auth{
		ID:         "codex-clear-siwc.json",
		FileName:   "codex-clear-siwc.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
		Metadata:   map[string]any{"type": "codex", "access_token": "tok"},
	}
	if errPatch := applySDKFieldPatchForTest(clearedCodex, map[string]json.RawMessage{"auth_kind": json.RawMessage("null"), "use_siwc": json.RawMessage("true")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(clear+siwc): %v", errPatch)
	}
	if errPatch := applySDKFieldPatchForTest(clearedCodex, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(clear siwc off): %v", errPatch)
	}
	if clearedCodex.AuthKind() != coreauth.AuthKindOAuth {
		t.Fatalf("cleared auth_kind resurrected apikey after SIWC off: kind=%q meta=%v", clearedCodex.AuthKind(), clearedCodex.Metadata)
	}

	// Direct use_siwc:false on attr-only apikey plugin auth must keep apikey.
	noopOffCodex := &coreauth.Auth{
		ID:         "codex-noop-off.json",
		FileName:   "codex-noop-off.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindAPIKey},
		Metadata:   map[string]any{"type": "codex", "access_token": "tok"},
	}
	if errPatch := applySDKFieldPatchForTest(noopOffCodex, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(noop off): %v", errPatch)
	}
	if noopOffCodex.AuthKind() != coreauth.AuthKindAPIKey || noopOffCodex.Attributes[coreauth.AttributeAuthKind] != coreauth.AuthKindAPIKey {
		t.Fatalf("use_siwc=false wiped attr-only apikey: kind=%q attr=%q", noopOffCodex.AuthKind(), noopOffCodex.Attributes[coreauth.AttributeAuthKind])
	}

	// Plugin Attributes[auth_kind]=oauth overriding Metadata[auth_kind]=apikey must survive use_siwc=false and true->false round-trip.
	pluginOAuthOverMetaAPIKey := &coreauth.Auth{
		ID:         "codex-plugin-oauth.json",
		FileName:   "codex-plugin-oauth.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindOAuth},
		Metadata:   map[string]any{"type": "codex", "auth_kind": "apikey", "access_token": "tok"},
	}
	if errPatch := applySDKFieldPatchForTest(pluginOAuthOverMetaAPIKey, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=false): %v", errPatch)
	}
	if pluginOAuthOverMetaAPIKey.AuthKind() != coreauth.AuthKindOAuth || pluginOAuthOverMetaAPIKey.Attributes[coreauth.AttributeAuthKind] != coreauth.AuthKindOAuth {
		t.Fatalf("use_siwc=false clobbered plugin oauth: kind=%q attr=%q", pluginOAuthOverMetaAPIKey.AuthKind(), pluginOAuthOverMetaAPIKey.Attributes[coreauth.AttributeAuthKind])
	}
	if errPatch := applySDKFieldPatchForTest(pluginOAuthOverMetaAPIKey, map[string]json.RawMessage{"use_siwc": json.RawMessage("true")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=true): %v", errPatch)
	}
	if errPatch := applySDKFieldPatchForTest(pluginOAuthOverMetaAPIKey, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(use_siwc=false roundtrip): %v", errPatch)
	}
	if pluginOAuthOverMetaAPIKey.AuthKind() != coreauth.AuthKindOAuth || pluginOAuthOverMetaAPIKey.Attributes[coreauth.AttributeAuthKind] != coreauth.AuthKindOAuth {
		t.Fatalf("use_siwc true->false clobbered plugin oauth: kind=%q attr=%q", pluginOAuthOverMetaAPIKey.AuthKind(), pluginOAuthOverMetaAPIKey.Attributes[coreauth.AttributeAuthKind])
	}

	// Initial load with use_siwc=true already enabled + plugin Attributes[auth_kind]=oauth over file auth_kind=apikey:
	// turning SIWC off later must restore plugin oauth instead of falling back to file apikey.
	initialSIWCPluginOAuth := &coreauth.Auth{
		ID:         "codex-initial-siwc-oauth.json",
		FileName:   "codex-initial-siwc-oauth.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: coreauth.AuthKindOAuth},
		Metadata:   map[string]any{"type": "codex", "auth_kind": "apikey", "use_siwc": true, "access_token": "tok"},
	}
	coreauth.InheritFileAuthKind(initialSIWCPluginOAuth, map[string]any{"type": "codex", "auth_kind": "apikey", "use_siwc": true})
	initialSIWCPluginOAuth.Attributes[coreauth.AttributeAuthKind] = coreauth.ResolveFileAuthKind(initialSIWCPluginOAuth)
	if errPatch := applySDKFieldPatchForTest(initialSIWCPluginOAuth, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(initial SIWC off): %v", errPatch)
	}
	if initialSIWCPluginOAuth.AuthKind() != coreauth.AuthKindOAuth || initialSIWCPluginOAuth.Attributes[coreauth.AttributeAuthKind] != coreauth.AuthKindOAuth {
		t.Fatalf("initial SIWC off clobbered plugin oauth: kind=%q attr=%q", initialSIWCPluginOAuth.AuthKind(), initialSIWCPluginOAuth.Attributes[coreauth.AttributeAuthKind])
	}

	// Custom unrecognized plugin Attributes[auth_kind]="setup_token" under Codex SIWC must still inherit raw file auth_kind="apikey"
	// so disabling use_siwc restores effective AuthKind()=="apikey" while keeping custom attribute "setup_token".
	customSIWCAuth := &coreauth.Auth{
		ID:         "codex-custom-siwc.json",
		FileName:   "codex-custom-siwc.json",
		Provider:   "codex",
		Attributes: map[string]string{coreauth.AttributeAuthKind: "setup_token"},
		Metadata:   map[string]any{"type": "codex", "access_token": "tok"},
	}
	coreauth.InheritFileAuthKind(customSIWCAuth, map[string]any{"type": "codex", "auth_kind": "apikey", "use_siwc": true})
	customSIWCAuth.Attributes[coreauth.AttributeAuthKind] = coreauth.ResolveFileAuthKind(customSIWCAuth)
	if gotMeta, _ := customSIWCAuth.Metadata[coreauth.AttributeAuthKind].(string); gotMeta != "apikey" {
		t.Fatalf("custom setup_token under SIWC overwrote raw file Metadata[auth_kind]: got %q, want apikey", gotMeta)
	}
	if errPatch := applySDKFieldPatchForTest(customSIWCAuth, map[string]json.RawMessage{"use_siwc": json.RawMessage("false")}); errPatch != nil {
		t.Fatalf("applySDKFieldPatchForTest(custom SIWC off): %v", errPatch)
	}
	if customSIWCAuth.AuthKind() != coreauth.AuthKindAPIKey || customSIWCAuth.Attributes[coreauth.AttributeAuthKind] != "setup_token" {
		t.Fatalf("custom setup_token after SIWC off = (kind=%q attr=%q), want (apikey, setup_token)", customSIWCAuth.AuthKind(), customSIWCAuth.Attributes[coreauth.AttributeAuthKind])
	}
}
