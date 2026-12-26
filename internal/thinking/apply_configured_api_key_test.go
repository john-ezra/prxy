package thinking_test

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/claude"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/codex"
)

func TestApplyThinkingWithModelInfoMapsCrossFamilyHighIntent(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		supported []string
		want      string
	}{
		{name: "xhigh stays xhigh", source: "xhigh", supported: []string{"high", "max", "xhigh"}, want: "xhigh"},
		{name: "xhigh prefers max", source: "xhigh", supported: []string{"high", "max"}, want: "max"},
		{name: "xhigh falls back to high", source: "xhigh", supported: []string{"high"}, want: "high"},
		{name: "max stays max", source: "max", supported: []string{"high", "xhigh", "max"}, want: "max"},
		{name: "max prefers xhigh", source: "max", supported: []string{"high", "xhigh"}, want: "xhigh"},
		{name: "max falls back to high", source: "max", supported: []string{"high"}, want: "high"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			modelInfo := &registry.ModelInfo{
				ID:       "claude-upstream",
				Type:     "claude",
				Thinking: &registry.ThinkingSupport{Levels: tc.supported},
			}
			body := []byte(`{"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}}`)
			source := []byte(`{"reasoning_effort":"` + tc.source + `"}`)
			out, err := thinking.ApplyThinkingWithModelInfo(body, source, "claude-upstream", "openai", "claude", "claude", modelInfo)
			if err != nil {
				t.Fatalf("ApplyThinkingWithModelInfo() error = %v", err)
			}
			if got := ojson.GetBytes(out, "output_config.effort").String(); got != tc.want {
				t.Fatalf("output effort = %q, want %q; body=%s", got, tc.want, out)
			}
		})
	}
}

func TestApplyThinkingWithModelInfoMapsResponsesToCodexHighIntent(t *testing.T) {
	modelInfo := &registry.ModelInfo{
		ID:       "codex-upstream",
		Type:     "codex",
		Thinking: &registry.ThinkingSupport{Levels: []string{"high", "xhigh"}},
	}
	body := []byte(`{"reasoning":{"effort":"high"}}`)
	source := []byte(`{"reasoning":{"effort":"max"}}`)
	out, err := thinking.ApplyThinkingWithModelInfo(body, source, "codex-upstream", "openai-response", "codex", "codex", modelInfo)
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfo() error = %v", err)
	}
	if got := ojson.GetBytes(out, "reasoning.effort").String(); got != "xhigh" {
		t.Fatalf("reasoning.effort = %q, want xhigh; body=%s", got, out)
	}
}

func TestApplyThinkingWithModelInfoAppliesEnabledSummaryOnlyClaudeVisibility(t *testing.T) {
	modelInfo := &registry.ModelInfo{
		ID:       "private-claude",
		Type:     "claude",
		Thinking: &registry.ThinkingSupport{Levels: []string{"high"}},
	}
	out, err := thinking.ApplyThinkingWithModelInfo(
		[]byte(`{"model":"private-claude","max_tokens":32000}`),
		[]byte(`{"reasoning":{"summary":"auto"}}`),
		"private-claude", "openai-response", "claude", "claude", modelInfo,
	)
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfo() error = %v", err)
	}
	if got := ojson.GetBytes(out, "thinking.type").String(); got != "adaptive" {
		t.Fatalf("thinking.type = %q, want adaptive; body=%s", got, out)
	}
	if got := ojson.GetBytes(out, "thinking.display").String(); got != "summarized" {
		t.Fatalf("thinking.display = %q, want summarized; body=%s", got, out)
	}
}

func TestApplyThinkingWithModelInfoAndSummaryDropsInferredClaudeModeWhenSummaryRemoved(t *testing.T) {
	modelInfo := &registry.ModelInfo{
		ID:       "private-manual-claude",
		Type:     "claude",
		Thinking: &registry.ThinkingSupport{Min: 1024, Max: 16000},
	}
	out, err := thinking.ApplyThinkingWithModelInfoAndSummary(
		[]byte(`{"model":"private-manual-claude","max_tokens":32000,"thinking":{"type":"adaptive"}}`),
		[]byte(`{"reasoning":{"summary":"auto"}}`),
		"private-manual-claude", "openai-response", "claude", "claude", modelInfo,
		thinking.SummaryConfig{},
	)
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfoAndSummary() error = %v", err)
	}
	if ojson.GetBytes(out, "thinking").Exists() {
		t.Fatalf("removed summary retained globally inferred adaptive thinking: %s", out)
	}
}

func TestApplyThinkingWithModelInfoDoesNotActivateClaudeForDisabledSummary(t *testing.T) {
	modelInfo := &registry.ModelInfo{
		ID:       "private-claude",
		Type:     "claude",
		Thinking: &registry.ThinkingSupport{Levels: []string{"high"}},
	}
	out, err := thinking.ApplyThinkingWithModelInfo(
		[]byte(`{"model":"private-claude","max_tokens":32000}`),
		[]byte(`{"reasoning":{"summary":null}}`),
		"private-claude", "openai-response", "claude", "claude", modelInfo,
	)
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfo() error = %v", err)
	}
	if ojson.GetBytes(out, "thinking").Exists() {
		t.Fatalf("disabled summary activated Claude thinking: %s", out)
	}
}

func TestCodexPersistentWireEffort(t *testing.T) {
	const baseline = `{"reasoning":{"effort":"disabled","context":"all_turns"}}`
	const update = `{"reasoning":{"effort":"high"},"input":[{"type":"configuration_update","reasoning":{"effort":"disabled"}}]}`
	for _, tc := range []struct {
		name, model, source, body string
		updates, wantErr          bool
		want                      string
	}{
		{"baseline", "gpt-6.3-astra", "openai-response", baseline, false, false, "disabled"},
		{"native baseline", "gpt-6.3-astra", "codex", baseline, true, false, "disabled"},
		{"preserve update", "gpt-6.3-astra", "openai-response", update, true, false, "high"},
		{"collapse update", "gpt-6.3-astra", "openai-response", update, false, false, "disabled"},
		{"suffix wins", "gpt-6.3-astra(high)", "openai-response", baseline, false, false, "high"},
		{"not a suffix", "gpt-6.3-astra(disabled)", "openai-response", baseline, false, true, ""},
		{"persistent is not a suffix", "gpt-6.3-astra(persistent)", "openai-response", baseline, false, true, ""},
		{"unsupported model", "gpt-6.2-astra", "openai-response", baseline, false, true, ""},
		{"unsupported update", "gpt-6.2-astra", "openai-response", update, true, true, ""},
		{"not a chat level", "gpt-6.3-astra", "openai", baseline, false, true, ""},
		{"not a wire level", "gpt-6.3-astra", "openai-response", `{"reasoning":{"effort":"persistent"}}`, false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := registry.LookupStaticModelInfo(thinking.ParseSuffix(tc.model).ModelName)
			info.SupportConfigurationUpdate = tc.updates
			out, err := thinking.ApplyThinkingWithModelInfo([]byte(tc.body), []byte(tc.body), tc.model, tc.source, "codex", "codex", info)
			if (err != nil) != tc.wantErr {
				t.Fatalf("unexpected validation result: err=%v, body=%s", err, out)
			}
			if tc.wantErr {
				return
			}
			if got := ojson.GetBytes(out, "reasoning.effort").String(); got != tc.want {
				t.Fatalf("got %q, want %q: %s", got, tc.want, out)
			}
			if tc.updates && string(out) != tc.body {
				t.Fatalf("native timeline changed: %s", out)
			}
			if !tc.updates && ojson.GetBytes(out, "input.0").Exists() {
				t.Fatalf("unsupported update retained: %s", out)
			}
		})
	}
}

func TestApplyConfigurationUpdateSourceEntry(t *testing.T) {
	const source = `{"reasoning":{"effort":"xhigh","summary":"auto"},"input":[{"type":"configuration_update","reasoning":{"effort":"low"}},{"role":"user","content":"ok"}]}`
	const target = `{"reasoning":{"effort":"xhigh","summary":"auto"},"input":[{"type":"configuration_update","reasoning":{"effort":"medium"}},{"role":"user","content":"ok"}]}`
	tests := []struct {
		name      string
		model     string
		body      string
		source    string
		format    string
		want      string
		wantInput string
		wantSame  bool
	}{
		{
			name: "registry capability preserves native Responses without suffix", model: "gpt-6-astra", body: source, source: source,
			want: "xhigh", wantInput: `[{"type":"configuration_update","reasoning":{"effort":"low"}},{"role":"user","content":"ok"}]`, wantSame: true,
		},
		{
			name: "unknown gpt-6 model defaults to unsupported", model: "gpt-6-unknown-routed", body: source, source: source,
			want: "low", wantInput: `[{"role":"user","content":"ok"}]`,
		},
		{
			name: "source effort controls translated target", model: "gpt-6-unknown-routed", body: target, source: source,
			want: "low", wantInput: `[{"role":"user","content":"ok"}]`,
		},
		{
			name: "nonarray input remains unchanged", model: "gpt-6-unknown-routed", body: `{"reasoning":{"summary":"auto"},"input":{"type":"configuration_update"}}`, source: source,
			want: "low", wantInput: `{"type":"configuration_update"}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			format := tc.format
			if format == "" {
				format = "codex"
			}
			out, err := thinking.ApplyThinkingWithSourceAndSummary([]byte(tc.body), []byte(tc.source), tc.model, "openai-response", format, format, thinking.ExtractSummaryConfig([]byte(tc.source), "openai-response"))
			if err != nil {
				t.Fatalf("ApplyThinkingWithSourceAndSummary() error = %v", err)
			}
			path := "reasoning.effort"
			if got := ojson.GetBytes(out, path).String(); got != tc.want {
				t.Errorf("%s = %q, want %q; body=%s", path, got, tc.want, out)
			}
			if tc.wantInput != "" && ojson.GetBytes(out, "input").Raw != tc.wantInput {
				t.Errorf("input = %s, want %s; body=%s", ojson.GetBytes(out, "input").Raw, tc.wantInput, out)
			}
			if tc.wantSame && string(out) != tc.body {
				t.Errorf("native body changed: got %s, want %s", out, tc.body)
			}
		})
	}
}

func TestApplyConfigurationUpdateInvalidTarget(t *testing.T) {
	const invalidTarget = `{"reasoning":{"effort":"xhigh"},"input":[`
	const updateSource = `{"reasoning":{"effort":"medium"},"input":[{"type":"configuration_update","reasoning":{"effort":"low"}},{"role":"user","content":"ok"}]}`
	tests := []struct {
		name       string
		model      string
		source     string
		bound      bool
		normalized bool
		want       string
	}{
		{
			name: "bound model does not rebuild invalid target from source update", model: "private-codex", source: updateSource, bound: true,
			want: invalidTarget,
		},
		{
			name: "unbound model does not rebuild invalid target from source update", model: "gpt-6-unknown-routed", source: updateSource,
			want: invalidTarget,
		},
		{
			name: "normalized updates cannot rebuild invalid target", model: "private-codex", source: updateSource, bound: true, normalized: true,
			want: invalidTarget,
		},
		{
			name: "suffix alone still rebuilds invalid target", model: "private-codex(high)", bound: true,
			want: `{"reasoning":{"effort":"high"}}`,
		},
		{
			name: "suffix takes priority over source update for invalid target", model: "private-codex(high)", source: updateSource, bound: true, normalized: true,
			want: `{"reasoning":{"effort":"high"}}`,
		},
	}
	info := &registry.ModelInfo{ID: "private-codex", Type: "codex", Thinking: &registry.ThinkingSupport{Levels: []string{"low", "medium", "high", "xhigh"}}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(invalidTarget)
			var out []byte
			var err error
			if tc.bound {
				out, err = thinking.ApplyThinkingWithModelInfoAndSummary(body, []byte(tc.source), tc.model, "codex", "codex", "codex", info, thinking.SummaryConfig{}, tc.normalized)
			} else {
				out, err = thinking.ApplyThinkingWithSourceAndSummary(body, []byte(tc.source), tc.model, "codex", "codex", "codex", thinking.SummaryConfig{}, tc.normalized)
			}
			if err != nil {
				t.Fatalf("ApplyThinking() error = %v", err)
			}
			if string(out) != tc.want {
				t.Fatalf("body = %s, want %s", out, tc.want)
			}
		})
	}
}

func TestApplyConfigurationUpdateBoundModelWithoutThinking(t *testing.T) {
	const body = `{"reasoning":{"effort":"xhigh","summary":"auto"},"input":[{"type":"configuration_update","reasoning":{"effort":"low"}},{"role":"user","content":"ok"}]}`
	out, err := thinking.ApplyThinkingWithModelInfoAndSummary([]byte(body), []byte(body), "gpt-6-astra", "codex", "codex", "codex", nil, thinking.ExtractSummaryConfig([]byte(body), "codex"))
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfoAndSummary() error = %v", err)
	}
	if got := ojson.GetBytes(out, "reasoning.effort").String(); got != "low" {
		t.Errorf("unresolved binding used static support: effort=%q; body=%s", got, out)
	}
	if len(ojson.GetBytes(out, "input").Array()) != 1 {
		t.Errorf("unresolved binding retained an update: %s", out)
	}

	info := &registry.ModelInfo{ID: "custom", UserDefined: true}
	out, err = thinking.ApplyThinkingWithModelInfoAndSummary([]byte(body), []byte(body), "custom", "codex", "codex", "codex", info, thinking.ExtractSummaryConfig([]byte(body), "codex"))
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfoAndSummary(user-defined) error = %v", err)
	}
	if got := ojson.GetBytes(out, "reasoning.effort").String(); got != "low" {
		t.Errorf("user-defined model lost source effort: effort=%q; body=%s", got, out)
	}
	if len(ojson.GetBytes(out, "input").Array()) != 1 {
		t.Errorf("user-defined model retained an update: %s", out)
	}

	info.SupportConfigurationUpdate = true
	for _, tc := range []struct {
		name  string
		model string
		want  string
	}{
		{name: "native no suffix", model: "custom", want: "xhigh"},
		{name: "native suffix", model: "custom(high)", want: "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errApply := thinking.ApplyThinkingWithModelInfoAndSummary([]byte(body), []byte(body), tc.model, "codex", "codex", "codex", info, thinking.ExtractSummaryConfig([]byte(body), "codex"))
			if errApply != nil {
				t.Fatalf("ApplyThinkingWithModelInfoAndSummary() error = %v", errApply)
			}
			if got := ojson.GetBytes(out, "reasoning.effort").String(); got != tc.want {
				t.Errorf("effort = %q, want %q; body=%s", got, tc.want, out)
			}
			if got := ojson.GetBytes(out, "input.0.reasoning.effort").String(); got != "low" {
				t.Errorf("input update effort changed to %q: %s", got, out)
			}
			if got := ojson.GetBytes(out, "reasoning.summary").String(); got != "auto" {
				t.Errorf("summary = %q, want auto; body=%s", got, out)
			}
		})
	}
}

func TestApplyThinkingWithModelInfoUsesOriginalResponsesEffort(t *testing.T) {
	modelInfo := &registry.ModelInfo{
		ID:       "claude-upstream",
		Type:     "claude",
		Thinking: &registry.ThinkingSupport{Levels: []string{"high", "max"}},
	}
	body := []byte(`{"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}}`)
	source := []byte(`{"reasoning":{"effort":"xhigh"}}`)
	out, err := thinking.ApplyThinkingWithModelInfo(body, source, "claude-upstream", "openai-response", "claude", "claude", modelInfo)
	if err != nil {
		t.Fatalf("ApplyThinkingWithModelInfo() error = %v", err)
	}
	if got := ojson.GetBytes(out, "output_config.effort").String(); got != "max" {
		t.Fatalf("output effort = %q, want max; body=%s", got, out)
	}
}
