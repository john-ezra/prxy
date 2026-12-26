package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type capturedCodexRequest struct {
	path        string
	model       ojson.Result
	routingHint string
	hasHint     bool
	serviceTier ojson.Result
}

func newCodexRoutingHintServer(t *testing.T, captured *capturedCodexRequest) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured.path = r.URL.Path
		captured.model = ojson.GetBytes(body, "model")
		_, captured.hasHint = r.Header[http.CanonicalHeaderKey(codexRoutingHintHeader)]
		captured.routingHint = r.Header.Get(codexRoutingHintHeader)
		captured.serviceTier = ojson.GetBytes(body, "service_tier")
		if r.URL.Path == "/responses/compact" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"cmp_1","object":"response.compaction","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"type":"response.completed","response":{"id":"resp_1","object":"response","status":"completed","model":"gpt-5.5","service_tier":"default","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}` + "\n\n"))
	}))
}

func codexOAuthTestAuth(baseURL string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		Provider:   "codex",
		Attributes: map[string]string{"base_url": baseURL},
		Metadata:   map[string]any{"type": "codex", "access_token": "oauth-token", "account_id": "acct"},
	}
}

func codexAPIKeyTestAuth(baseURL string) *cliproxyauth.Auth {
	return &cliproxyauth.Auth{
		Provider:   "codex",
		Attributes: map[string]string{"base_url": baseURL, "api_key": "sk-test"},
	}
}

func TestCodexExecutorCompactRoutingHintCarriesRequestedTier(t *testing.T) {
	var captured capturedCodexRequest
	server := newCodexRoutingHintServer(t, &captured)
	defer server.Close()

	executor := NewCodexExecutor(&config.Config{})
	_, err := executor.Execute(context.Background(), codexOAuthTestAuth(server.URL), cliproxyexecutor.Request{
		Model:   "gpt-5.5(low)",
		Payload: []byte(`{"model":"client-alias","service_tier":"priority","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`),
	}, cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FromString("openai-response"),
		Alt:          "responses/compact",
	})
	if err != nil {
		t.Fatalf("compact Execute error: %v", err)
	}
	if captured.path != "/responses/compact" {
		t.Fatalf("upstream path = %q, want /responses/compact", captured.path)
	}
	if captured.model.Type != ojson.String || captured.model.String() != "gpt-5.5" {
		t.Fatalf("body model = %s, want gpt-5.5", captured.model.Raw)
	}
	if captured.serviceTier.String() != "priority" {
		t.Fatalf("body service_tier = %q, want priority", captured.serviceTier.String())
	}
	if captured.routingHint != "model="+captured.model.String()+";tier="+captured.serviceTier.String() {
		t.Fatalf("routing hint = %q, does not match body model %q and tier %q", captured.routingHint, captured.model.String(), captured.serviceTier.String())
	}
}

func TestApplyCodexRoutingHint(t *testing.T) {
	oauth := codexOAuthTestAuth("")

	t.Run("replaces a hint that did not come from an operator rule", func(t *testing.T) {
		headers := http.Header{}
		headers.Set(codexRoutingHintHeader, "model=gpt-5.4-client")
		applyCodexRoutingHint(context.Background(), headers, oauth, "gpt-5.5", []byte(`{"model":"gpt-5.5","service_tier":"priority"}`), nil)
		if got := headers.Get(codexRoutingHintHeader); got != "model=gpt-5.5;tier=priority" {
			t.Fatalf("routing hint = %q, want %q", got, "model=gpt-5.5;tier=priority")
		}
	})

	t.Run("keeps the value from an operator auth header rule", func(t *testing.T) {
		operator := codexOAuthTestAuth("")
		operator.Attributes["header:x-codex-routing-hint"] = "model=operator"
		headers := http.Header{}
		headers.Set(codexRoutingHintHeader, "model=operator")
		applyCodexRoutingHint(context.Background(), headers, operator, "gpt-5.5", []byte(`{"model":"gpt-5.5","service_tier":"priority"}`), nil)
		if got := headers.Get(codexRoutingHintHeader); got != "model=operator" {
			t.Fatalf("routing hint = %q, want operator value kept", got)
		}
	})

	t.Run("derives the hint when a dynamic operator rule resolves to nothing", func(t *testing.T) {
		operator := codexOAuthTestAuth("")
		operator.Attributes["header:X-Codex-Routing-Hint"] = "$X-Operator-Hint"
		headers := http.Header{}
		headers.Set(codexRoutingHintHeader, "model=gpt-5.4-client")
		applyCodexRoutingHint(context.Background(), headers, operator, "gpt-5.5", []byte(`{"model":"gpt-5.5","service_tier":"priority"}`), nil)
		if got := headers.Get(codexRoutingHintHeader); got != "model=gpt-5.5;tier=priority" {
			t.Fatalf("routing hint = %q, want %q", got, "model=gpt-5.5;tier=priority")
		}
	})

	t.Run("leaves API-key requests untouched", func(t *testing.T) {
		headers := http.Header{}
		headers.Set(codexRoutingHintHeader, "model=client")
		applyCodexRoutingHint(context.Background(), headers, codexAPIKeyTestAuth(""), "gpt-5.5", []byte(`{"model":"gpt-5.5","service_tier":"priority"}`), nil)
		if got := headers.Get(codexRoutingHintHeader); got != "model=client" {
			t.Fatalf("routing hint = %q, want API-key headers unchanged", got)
		}
	})

	t.Run("drops a forwarded hint when the resolved model is empty", func(t *testing.T) {
		headers := http.Header{}
		headers.Set(codexRoutingHintHeader, "model=gpt-5.4-client")
		applyCodexRoutingHint(context.Background(), headers, oauth, "", []byte(`{"model":"gpt-5.5","service_tier":"priority"}`), nil)
		if _, ok := headers[http.CanonicalHeaderKey(codexRoutingHintHeader)]; ok {
			t.Fatalf("routing hint = %q, want header absent", headers.Get(codexRoutingHintHeader))
		}
	})

	t.Run("ignores a non-string tier", func(t *testing.T) {
		headers := http.Header{}
		applyCodexRoutingHint(context.Background(), headers, oauth, "gpt-5.5", []byte(`{"model":"gpt-5.5","service_tier":null}`), nil)
		if got := headers.Get(codexRoutingHintHeader); got != "model=gpt-5.5" {
			t.Fatalf("routing hint = %q, want %q", got, "model=gpt-5.5")
		}
	})
}
