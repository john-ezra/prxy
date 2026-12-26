package synthesizer

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/diff"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestSynthesizeCodexHTTPToWebsockets(t *testing.T) {
	cfg := &config.Config{
		CodexKey: []config.CodexKey{
			{
				APIKey:           "sk-test-codex",
				BaseURL:          "https://moeapi.cloud/v1",
				Websockets:       true,
				HTTPToWebsockets: true,
			},
		},
	}

	s := NewConfigSynthesizer()
	auths, err := s.Synthesize(&SynthesisContext{Config: cfg})
	if err != nil {
		t.Fatalf("Synthesize failed: %v", err)
	}

	var foundCodex bool
	for _, a := range auths {
		switch a.Provider {
		case "codex":
			foundCodex = true
			if got := a.Attributes[coreauth.AttributeHTTPToWebsockets]; got != "true" {
				t.Fatalf("codex %s = %q, want true", coreauth.AttributeHTTPToWebsockets, got)
			}
		}
	}
	if !foundCodex {
		t.Fatalf("expected codex auth, got codex=%v", foundCodex)
	}

	oldCfg := &config.Config{
		CodexKey: []config.CodexKey{{APIKey: "sk-test-codex", BaseURL: "https://moeapi.cloud/v1"}},
	}
	changes := diff.BuildConfigChangeDetails(oldCfg, cfg)
	matched := false
	for _, c := range changes {
		if c == "codex[0].http-to-websockets: false -> true" {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("expected http-to-websockets diff entry, got %v", changes)
	}
}
