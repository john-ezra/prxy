package credentials

import "testing"

func TestExecutionOptionsUseProviderNormalization(t *testing.T) {
	for _, provider := range []string{"codex"} {
		t.Run(provider, func(t *testing.T) {
			source := map[string]any{"http-to-websockets": true, "alpha-search": true}
			options, err := ExecutionOptionsFromConfig(provider, source, source)
			if err != nil {
				t.Fatal(err)
			}
			for field, original := range source {
				if (options[field] == true) != (provider == "codex") || original != true {
					t.Errorf("%s normalized incorrectly or mutated the source", field)
				}
			}
		})
	}
}

func TestStripRenewalSecretsRemovesDeviceProof(t *testing.T) {
	original := map[string]any{"dpop": map[string]any{"jwk": map[string]any{"d": "private"}}, "access_token": "usable"}
	dispatch := map[string]any{"token": original}
	StripRenewalSecrets(dispatch, nil)
	bundle := dispatch["token"].(map[string]any)
	if bundle["dpop"] != nil || bundle["access_token"] != "usable" || original["dpop"] == nil {
		t.Fatal("device grant leaked or source was mutated")
	}
}

func TestReprojectExplicitFalseClearsLegacyAttributes(t *testing.T) {
	for _, tt := range []struct{ provider, field, attr string }{
		{"claude", "rebuild-mid-system-message", "rebuild_mid_system_message"},
		{"claude", "experimental-cch-signing", "experimental_cch_signing"},
		{"codex", "alpha-search", "codex_alpha_search"},
		{"codex", "websockets", "websockets"},
		{"codex", "http-to-websockets", "http_to_websockets"},
	} {
		t.Run(tt.field, func(t *testing.T) {
			old := map[string]any{tt.field: true}
			source := map[string]any{tt.field: false}
			options, err := ExecutionOptionsFromConfig(tt.provider, source, old)
			if err != nil {
				t.Fatal(err)
			}
			attrs := map[string]string{tt.attr: "true", "other": "preserve"}
			meta := map[string]any{}
			if err := DispatchOptions(tt.provider, options, attrs, meta, nil); err != nil {
				t.Fatal(err)
			}
			if attrs[tt.attr] != "" || attrs["other"] != "preserve" || old[tt.field] != true || options[tt.field] != false {
				t.Fatalf("stale attribute or source mutation: %v", attrs)
			}
		})
	}
}
