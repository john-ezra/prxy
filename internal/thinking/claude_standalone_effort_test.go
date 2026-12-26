package thinking_test

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/codex"
)

func TestClaudeStandaloneEffortPreservesNativeThinkingDefault(t *testing.T) {
	for _, tt := range []struct {
		name string
		info *registry.ModelInfo
	}{
		{
			name: "adaptive model",
			info: &registry.ModelInfo{ID: "claude-opus-4-6", Thinking: &registry.ThinkingSupport{
				Levels: []string{"low", "medium", "high", "max"},
			}},
		},
		{
			name: "budget model",
			info: &registry.ModelInfo{ID: "claude-sonnet-4-5", Thinking: &registry.ThinkingSupport{
				Min: 1024, Max: 32768, ZeroAllowed: true,
			}},
		},
		{name: "custom model"},
		{name: "model without thinking support", info: &registry.ModelInfo{ID: "claude-no-thinking"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"max_tokens":32768,"messages":[{"role":"user","content":"hi"}],"output_config":{"effort":"high"}}`)
			out, errApply := thinking.ApplyThinkingWithModelInfo(body, body, "native-claude", "claude", "claude", "claude", tt.info)
			if errApply != nil {
				t.Fatalf("ApplyThinkingWithModelInfo returned error: %v", errApply)
			}
			if string(out) != string(body) {
				t.Fatalf("native standalone effort must preserve the request, got %s; want %s", out, body)
			}
			if tt.info != nil && tt.info.Thinking == nil {
				return
			}
			out, errApply = thinking.ApplyThinkingWithModelInfo(body, body, "native-claude(low)", "claude", "claude", "claude", tt.info)
			if errApply != nil {
				t.Fatalf("ApplyThinkingWithModelInfo with suffix returned error: %v", errApply)
			}
			if !ojson.GetBytes(out, "thinking.type").Exists() {
				t.Fatalf("explicit suffix must still configure thinking; body=%s", out)
			}
		})
	}
}
