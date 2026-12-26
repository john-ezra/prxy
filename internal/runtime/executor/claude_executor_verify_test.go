package executor

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestClaudeVerifyInferenceSendsMessages(t *testing.T) {
	const model = "claude-opus-5"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		req := ojson.ParseBytes(body)
		if req.Get("input").Exists() || req.Get("messages.0.role").String() != "user" ||
			!req.Get("stream").Bool() || req.Get("max_tokens").Int() != 256 {
			t.Error("expected a streaming Messages request with the configured token budget")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, claudeThreadTestSSE("msg_verify"))
	}))
	defer server.Close()

	cfg := &config.Config{Payload: config.PayloadConfig{Default: []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: model, Protocol: "claude"}},
		Params: map[string]any{"max_tokens": 256},
	}}}}
	manager := cliproxyauth.NewManager(nil, nil, nil)
	manager.SetConfig(cfg)
	manager.RegisterExecutor(NewClaudeExecutor(cfg))
	auth := &cliproxyauth.Auth{
		ID: t.Name(), Provider: "claude", Status: cliproxyauth.StatusActive,
		Attributes: map[string]string{"base_url": server.URL, "api_key": "local-test"},
	}
	if _, err := manager.Register(t.Context(), auth); err != nil {
		t.Fatal(err)
	}
	verified, err := manager.VerifyInference(t.Context(), auth.ID, model)
	if err != nil {
		t.Fatal(err)
	}
	if verified == nil || !verified.InferenceVerified {
		t.Fatal("successful verification did not mark the Claude account verified")
	}
}
