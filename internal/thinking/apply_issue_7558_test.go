package thinking_test

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/claude"
)

func TestApplyThinking_UserDefinedCrossProtocolAndSpecialLevelBehavior(t *testing.T) {
	t.Run("openai_to_claude_user_defined_clamps_translated_budget", func(t *testing.T) {
		modelInfo := &registry.ModelInfo{
			ID:          "custom-claude",
			Type:        "claude",
			UserDefined: true,
			Thinking:    &registry.ThinkingSupport{Min: 1024, Max: 20000},
		}
		body := []byte(`{"max_tokens":200000,"thinking":{"type":"enabled","budget_tokens":128000}}`)
		source := []byte(`{"reasoning_effort":"max"}`)
		out, errApply := thinking.ApplyThinkingWithModelInfo(body, source, modelInfo.ID, "openai", "claude", "claude", modelInfo)
		if errApply != nil {
			t.Fatal(errApply)
		}
		if got := ojson.GetBytes(out, "thinking.budget_tokens").Int(); got != 20000 {
			t.Fatalf("budget_tokens = %d, want 20000; body=%s", got, out)
		}
	})
}
