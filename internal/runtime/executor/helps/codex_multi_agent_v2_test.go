package helps

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type pairRequestPluginHooks struct {
	calls       int64
	onNormalize func(body []byte)
}

func (h *pairRequestPluginHooks) NormalizeRequest(_ context.Context, _, _ sdktranslator.Format, _ string, body []byte, _ bool) []byte {
	h.calls++
	if h.onNormalize != nil {
		h.onNormalize(body)
	}
	updated, _ := ojson.SetBytes(body, "plugin_call", h.calls)
	return updated
}

func (*pairRequestPluginHooks) TranslateRequest(context.Context, sdktranslator.Format, sdktranslator.Format, string, []byte, bool) ([]byte, bool) {
	return nil, false
}

func (*pairRequestPluginHooks) NormalizeResponseBefore(context.Context, sdktranslator.Format, sdktranslator.Format, string, []byte, []byte, []byte, bool) []byte {
	return nil
}

func (*pairRequestPluginHooks) TranslateResponse(context.Context, sdktranslator.Format, sdktranslator.Format, string, []byte, []byte, []byte, bool) ([]byte, bool) {
	return nil, false
}

func (*pairRequestPluginHooks) NormalizeResponseAfter(context.Context, sdktranslator.Format, sdktranslator.Format, string, []byte, []byte, []byte, bool) []byte {
	return nil
}

func TestSameByteSlice(t *testing.T) {
	buf := []byte("payload")
	cases := []struct {
		name string
		a, b []byte
		want bool
	}{
		{"identical slice", buf, buf, true},
		{"same array same length", buf[:3], buf[:3], true},
		{"equal bytes different array", buf, append([]byte(nil), buf...), false},
		{"different length", buf, buf[:3], false},
		{"both nil", nil, nil, true},
		{"nil and empty", nil, []byte{}, true},
		{"nil and non-empty", nil, buf, false},
		{"offset alias", buf, buf[1:], false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameByteSlice(tc.a, tc.b); got != tc.want {
				t.Fatalf("sameByteSlice() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTranslateRequestWithAPIKeyModelCompatibility_InvokesPluginNormalizers(t *testing.T) {
	var summaryDisplayInHook string
	hooks := &pairRequestPluginHooks{
		onNormalize: func(body []byte) {
			summaryDisplayInHook = ojson.GetBytes(body, "thinking.display").String()
		},
	}
	sdktranslator.SetPluginHooks(hooks)
	t.Cleanup(func() { sdktranslator.SetPluginHooks(nil) })

	cfg := &config.Config{}
	payload := []byte(`{"model":"claude-3-5-sonnet","messages":[{"role":"user","content":"hello"}],"reasoning_effort":"high","include_reasoning":true}`)

	out := TranslateRequestWithAPIKeyModelCompatibility(
		context.Background(),
		http.Header{},
		cfg,
		sdktranslator.FormatOpenAI,
		sdktranslator.FormatClaude,
		"claude-3-5-sonnet",
		payload,
		false,
		true, // isCompat
	)

	if hooks.calls != 1 {
		t.Fatalf("plugin hook calls = %d, want 1", hooks.calls)
	}
	if got := ojson.GetBytes(out, "plugin_call").Int(); got != 1 {
		t.Fatalf("plugin_call = %d, want 1; output was %s", got, out)
	}
	// Assert summary config was applied to the body before invoking the normalizer hook
	if summaryDisplayInHook != "summarized" {
		t.Fatalf("expected thinking.display = summarized in body delivered to normalizer, got: %q", summaryDisplayInHook)
	}

	// Also verify that non-compat path invokes normalizers exactly once
	hooks.calls = 0
	outNonCompat := TranslateRequestWithAPIKeyModelCompatibility(
		context.Background(),
		http.Header{},
		cfg,
		sdktranslator.FormatClaude,
		sdktranslator.FormatOpenAI,
		"claude-3-5-sonnet",
		payload,
		false,
		false, // non-compat
	)
	if hooks.calls != 1 {
		t.Fatalf("non-compat plugin hook calls = %d, want 1", hooks.calls)
	}
	if got := ojson.GetBytes(outNonCompat, "plugin_call").Int(); got != 1 {
		t.Fatalf("non-compat plugin_call = %d, want 1; output was %s", got, outNonCompat)
	}

	// Also verify stream = true path
	hooks.calls = 0
	outStream := TranslateRequestWithAPIKeyModelCompatibility(
		context.Background(),
		http.Header{},
		cfg,
		sdktranslator.FormatClaude,
		sdktranslator.FormatOpenAI,
		"claude-3-5-sonnet",
		payload,
		true, // stream
		true, // isCompat
	)
	if hooks.calls != 1 {
		t.Fatalf("stream compat plugin hook calls = %d, want 1", hooks.calls)
	}
	if got := ojson.GetBytes(outStream, "plugin_call").Int(); got != 1 {
		t.Fatalf("stream compat plugin_call = %d, want 1; output was %s", got, outStream)
	}
}

func TestTranslateRequestCompatibilityForExecutorToolIntegerTypes(t *testing.T) {
	const responsesPayload = `{"input":"hi","tools":[{"type":"function","name":"exec_command","parameters":{"type":"object","properties":{"yield_time_ms":{"type":"number"},"unrelated":{"type":"number"}}}}]}`
	for _, route := range []struct {
		name       string
		from, to   sdktranslator.Format
		payload    string
		properties string
	}{
		{name: "responses_to_codex", from: sdktranslator.FormatOpenAIResponse, to: sdktranslator.FormatCodex, payload: responsesPayload, properties: "tools.0.parameters.properties"},
		{name: "responses_passthrough", from: sdktranslator.FormatOpenAIResponse, to: sdktranslator.FormatOpenAIResponse, payload: responsesPayload, properties: "tools.0.parameters.properties"},
	} {
		for _, target := range []struct {
			name     string
			preserve bool
		}{
			{name: "codex", preserve: true},
			{name: "codex-websockets", preserve: true},
			{name: ""},
		} {
			for _, ua := range []string{"codex_cli_rs/0.1", "curl/8.7.1", ""} {
				for _, compat := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/target=%s/ua=%s/compat=%t", route.name, target.name, ua, compat), func(t *testing.T) {
						var headers http.Header
						if ua != "" {
							headers = http.Header{"User-Agent": []string{ua}, "X-Openai-Subagent": []string{"collab_spawn"}}
						}
						payload := []byte(route.payload)
						out, changed, _ := TranslateRequestWithAPIKeyModelCompatibilityAndUpdateIntentForExecutor(t.Context(), headers, &config.Config{}, target.name, route.from, route.to, "model", payload, false, compat)
						outputs := map[string][]byte{
							"update_intent": out,
							"body":          TranslateRequestWithAPIKeyModelCompatibilityForExecutor(t.Context(), headers, &config.Config{}, target.name, route.from, route.to, "model", payload, false, compat),
						}
						if target.name == "" {
							outputs["legacy_body"] = TranslateRequestWithAPIKeyModelCompatibility(t.Context(), headers, &config.Config{}, route.from, route.to, "model", payload, false, compat)
							outputs["legacy_update_intent"], _, _ = TranslateRequestWithAPIKeyModelCompatibilityAndUpdateIntent(t.Context(), headers, &config.Config{}, route.from, route.to, "model", payload, false, compat)
						}
						wantType := "number"
						if ua == "codex_cli_rs/0.1" && !target.preserve {
							wantType = "integer"
						}
						for entry, body := range outputs {
							if got := ojson.GetBytes(body, route.properties+".yield_time_ms.type").String(); got != wantType {
								t.Errorf("%s: yield_time_ms.type = %q, want %q; body=%s", entry, got, wantType, body)
							}
							if got := ojson.GetBytes(body, route.properties+".unrelated.type").String(); got != "number" {
								t.Errorf("%s: unrelated.type = %q, want number", entry, got)
							}
						}
						if changed {
							t.Error("schema normalization reported a plugin configuration update")
						}
						if string(payload) != route.payload {
							t.Error("source payload was mutated")
						}
						if ua != "" && (headers.Get("User-Agent") != ua || headers.Get("X-Openai-Subagent") != "collab_spawn") {
							t.Error("request headers were mutated")
						}
					})
				}
			}
		}
	}
}
