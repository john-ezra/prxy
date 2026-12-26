package executor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestClaudeExecutor_CloakedOAuthOmitsServerSideFallbackByDefault_Issue7440(t *testing.T) {
	models := []string{"claude-opus-5-5", "claude-fable-5-1"}
	formats := []struct {
		name    string
		format  sdktranslator.Format
		payload func(model string) []byte
	}{
		{
			name:   "claude-messages",
			format: sdktranslator.FormatClaude,
			payload: func(model string) []byte {
				return []byte(fmt.Sprintf(`{"model":%q,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hello"}]}`, model))
			},
		},
	}

	for _, model := range models {
		for _, source := range formats {
			for _, stream := range []bool{false, true} {
				mode := "execute"
				if stream {
					mode = "stream"
				}
				t.Run(model+"/"+source.name+"/"+mode, func(t *testing.T) {
					var seenBody []byte
					var seenHeaders http.Header
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						seenBody, _ = io.ReadAll(r.Body)
						seenHeaders = r.Header.Clone()
						if ojson.GetBytes(seenBody, "stream").Bool() {
							w.Header().Set("Content-Type", "text/event-stream")
							_, _ = fmt.Fprint(w,
								"event: message_start\n"+
									`data: {"type":"message_start","message":{"id":"msg_7440","type":"message","role":"assistant","model":"claude-opus-4-8","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":0}}}`+"\n\n"+
									"event: content_block_start\n"+
									`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n"+
									"event: content_block_delta\n"+
									`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`+"\n\n"+
									"event: content_block_stop\n"+
									`data: {"type":"content_block_stop","index":0}`+"\n\n"+
									"event: message_delta\n"+
									`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`+"\n\n"+
									"event: message_stop\n"+
									`data: {"type":"message_stop"}`+"\n\n",
							)
							return
						}
						w.Header().Set("Content-Type", "application/json")
						_, _ = w.Write([]byte(`{"id":"msg_7440","type":"message","model":"claude-opus-4-8","role":"assistant","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
					}))
					defer server.Close()

					auth := &cliproxyauth.Auth{
						ID:       "oauth-issue-7440-" + model,
						Metadata: claudeOAuthTestMetadata(),
						Attributes: map[string]string{
							"api_key":    "sk-ant-oat-issue-7440",
							"base_url":   server.URL,
							"cloak_mode": "always",
						},
					}
					executor := NewClaudeExecutor(&config.Config{})
					req := cliproxyexecutor.Request{
						Model:   model,
						Payload: source.payload(model),
					}
					opts := cliproxyexecutor.Options{
						SourceFormat: source.format,
						Stream:       stream,
					}

					if stream {
						res, errStream := executor.ExecuteStream(context.Background(), auth, req, opts)
						if errStream != nil {
							t.Fatalf("ExecuteStream() error = %v", errStream)
						}
						for chunk := range res.Chunks {
							if chunk.Err != nil {
								t.Fatalf("stream chunk error = %v", chunk.Err)
							}
						}
					} else {
						_, errExec := executor.Execute(context.Background(), auth, req, opts)
						if errExec != nil {
							t.Fatalf("Execute() error = %v", errExec)
						}
					}

					if ojson.GetBytesNoCopy(seenBody, "fallbacks").Exists() {
						t.Fatalf("default cloaking injected unsolicited fallbacks: %s", ojson.GetBytesNoCopy(seenBody, "fallbacks").Raw)
					}
					betas := seenHeaders.Get("Anthropic-Beta")
					if strings.Contains(betas, claudeServerSideFallbackBeta) {
						t.Fatalf("Anthropic-Beta = %q, must not include %s by default", betas, claudeServerSideFallbackBeta)
					}
					if strings.Contains(betas, claudeFallbackCreditBeta) {
						t.Fatalf("Anthropic-Beta = %q, must not include %s by default", betas, claudeFallbackCreditBeta)
					}
				})
			}
		}
	}
}

func TestClaudeExecutor_DefaultNoFallbackPreservesCallerFallbackAndRefusalTransparency_Issue7440(t *testing.T) {
	// 1. Explicit caller fallbacks are still honored when server-side-fallback defaults to false.
	var seenBody []byte
	var seenHeaders http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenBody, _ = io.ReadAll(r.Body)
		seenHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_caller_fb","type":"message","model":"claude-sonnet-5","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":1}}`))
	}))
	defer server.Close()

	auth := &cliproxyauth.Auth{
		ID:       "oauth-caller-fb-7440",
		Metadata: claudeOAuthTestMetadata(),
		Attributes: map[string]string{
			"api_key":    "sk-ant-oat-caller-fb-7440",
			"base_url":   server.URL,
			"cloak_mode": "always",
		},
	}
	callerFallbackReq := cliproxyexecutor.Request{
		Model:   "claude-opus-5-5",
		Payload: []byte(`{"model":"claude-opus-5-5","fallbacks":[{"model":"claude-sonnet-5"}],"messages":[{"role":"user","content":"hello"}]}`),
	}
	if _, errExec := NewClaudeExecutor(&config.Config{}).Execute(context.Background(), auth, callerFallbackReq, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude}); errExec != nil {
		t.Fatalf("Execute(caller fallback) error = %v", errExec)
	}
	if got := ojson.GetBytesNoCopy(seenBody, "fallbacks.0.model").String(); got != "claude-sonnet-5" {
		t.Fatalf("caller fallback = %q, want claude-sonnet-5", got)
	}
	if !strings.Contains(seenHeaders.Get("Anthropic-Beta"), claudeServerSideFallbackBeta) {
		t.Fatalf("Anthropic-Beta = %q, want %s for explicit caller fallback", seenHeaders.Get("Anthropic-Beta"), claudeServerSideFallbackBeta)
	}
}
