package auth

import (
	"errors"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestOAuthFileIdentity(t *testing.T) {
	for _, tc := range []struct {
		provider                string
		metadata                map[string]any
		wantProvider, wantLabel string
	}{
		{"other", map[string]any{"username": "ignored"}, "other", "other"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			provider, label := OAuthFileIdentity(tc.provider, tc.metadata)
			if provider != tc.wantProvider || label != tc.wantLabel {
				t.Fatalf("unexpected provider or label: %q, %q", provider, label)
			}
		})
	}
}

func TestDecodeOAuthModelAliases(t *testing.T) {
	for _, tc := range []struct {
		name, value, wantError string
		count                  int
	}{
		{"null", `null`, "", 0},
		{"empty", `[]`, "", 0},
		{"flags", `[{"name":"upstream","alias":"public","force-mapping":true,"fork":false}]`, "", 1},
		{"object", `{"name":"upstream","alias":"public"}`, "model_aliases", 0},
		{"null entry", `[null]`, "model_aliases[0]", 0},
		{"wrong flag type", `[{"name":"upstream","alias":"public","force-mapping":"private-value"}]`, "model_aliases[0].force-mapping", 0},
		{"mixed", `[{"name":"one","alias":"first"},{"alias":42},{"name":"two","alias":"second"}]`, "model_aliases[1].alias", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw any
			if err := json.Unmarshal([]byte(tc.value), &raw); err != nil {
				t.Fatal(err)
			}
			aliases, err := DecodeOAuthModelAliases(raw)
			if len(aliases) != tc.count || (err == nil) != (tc.wantError == "") {
				t.Fatalf("decoded %d aliases, error = %v", len(aliases), err)
			}
			if err != nil && (!errors.Is(err, ErrInvalidOAuthModelAliases) || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "private-value")) {
				t.Fatalf("expected a field-specific error without values, got %v", err)
			}
		})
	}
}

func TestSyncOAuthModelAttributesPreservesLegacyAndPluginDefaults(t *testing.T) {
	a := &coreauth.Auth{Provider: "custom", Metadata: map[string]any{
		"model_aliases": []any{"invalid", map[string]any{"name": "file", "alias": "public"}},
	}}
	coreauth.SetOAuthModelAliasesAttribute(a, []config.OAuthModelAlias{{Name: "operator", Alias: "public"}})
	coreauth.SetPluginOAuthModelAliasesAttribute(a, []config.OAuthModelAlias{{Name: "plugin", Alias: "public"}})
	check := func(want string) {
		t.Helper()
		got := coreauth.OAuthModelAliasesFromAttributes(a.Attributes)
		if len(got) != 1 || got[0].Name != want {
			t.Fatalf("aliases = %+v, want %q", got, want)
		}
	}
	RestoreOAuthRoutingMetadata(a)
	SyncOAuthModelAttributes(a, map[string]struct{}{"note": {}})
	check("operator")
	delete(a.Attributes, "model_aliases")
	RestoreOAuthRoutingMetadata(a)
	check("file")
	a.Metadata["model_aliases"] = nil
	SyncOAuthModelAttributes(a, map[string]struct{}{"model_aliases": {}})
	check("plugin")
}
