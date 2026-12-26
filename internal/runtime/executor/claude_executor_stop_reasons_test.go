package executor

import (
	"context"
	"errors"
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

func TestClaudeExecutorChatContextWindowExceededMapsToLength(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"model\":\"claude-opus-5-5\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"cut\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"model_context_window_exceeded\"},\"usage\":{\"output_tokens\":2}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer server.Close()

	auth := &cliproxyauth.Auth{ID: "ctx-window", Attributes: map[string]string{"api_key": "sk-ant-test", "base_url": server.URL}}
	payload := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello"}]}`)
	resp, errExecute := NewClaudeExecutor(&config.Config{}).Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model: "claude-opus-5-5", Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, OriginalRequest: payload})
	if errExecute != nil {
		t.Fatalf("Execute err = %v, want nil", errExecute)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.finish_reason").String(); got != "length" {
		t.Fatalf("finish_reason = %q, want length: %s", got, resp.Payload)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.message.content").String(); got != "cut" {
		t.Fatalf("content = %q, want cut: %s", got, resp.Payload)
	}
	if got := ojson.GetBytes(resp.Payload, "usage.completion_tokens").Int(); got != 2 {
		t.Fatalf("completion_tokens = %d, want 2: %s", got, resp.Payload)
	}
}

func TestClaudeExecutorChatRefusalStaysSuccessful(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"model\":\"claude-opus-5-5\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"no\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"},\"usage\":{\"output_tokens\":2}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer server.Close()

	auth := &cliproxyauth.Auth{ID: "refusal", Attributes: map[string]string{"api_key": "sk-ant-test", "base_url": server.URL}}
	payload := []byte(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello"}]}`)
	resp, errExecute := NewClaudeExecutor(&config.Config{}).Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model: "claude-opus-5-5", Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, OriginalRequest: payload})
	if errExecute != nil {
		t.Fatal(errExecute)
	}
	if got := ojson.GetBytes(resp.Payload, "choices.0.finish_reason").String(); got != "content_filter" {
		t.Fatalf("finish_reason = %q: %s", got, resp.Payload)
	}
}

func TestWrapClaudeFastRequestErrorPreservesClassifiedStatusCode(t *testing.T) {
	inner := statusErr{code: http.StatusBadRequest, msg: "claude refusal (cyber): blocked"}
	wrapped := wrapClaudeFastRequestError(true, http.StatusOK, inner)
	var statusCoder interface{ StatusCode() int }
	if !errors.As(wrapped, &statusCoder) || statusCoder == nil {
		t.Fatalf("expected wrapped error to implement StatusCode()")
	}
	if got := statusCoder.StatusCode(); got != http.StatusBadRequest {
		t.Fatalf("statusCoder.StatusCode() = %d, want %d", got, http.StatusBadRequest)
	}
}

func TestClaudeExecutorExecuteReturnsBadRequestOnPolicyRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude-sonnet-5-5","id":"msg_cyber","type":"message","role":"assistant","content":[],"stop_reason":"refusal","stop_sequence":null,"stop_details":{"type":"refusal","category":"cyber","explanation":"This request triggered restrictions on violative cyber content and was blocked under Anthropic's Usage Policy. To learn more, see https://platform.claude.com/docs/en/build-with-claude/refusals-and-fallback."},"usage":{"input_tokens":4,"output_tokens":0}}`))
	}))
	defer server.Close()

	auth := &cliproxyauth.Auth{ID: "cyber-refusal", Attributes: map[string]string{"api_key": "sk-ant-test", "base_url": server.URL}}
	payload := []byte(`{"model":"claude-sonnet-5-5","stream":false,"messages":[{"role":"user","content":"test"}]}`)
	_, errExecute := NewClaudeExecutor(&config.Config{}).Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model: "claude-sonnet-5-5", Payload: payload,
	}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, OriginalRequest: payload})
	if errExecute == nil {
		t.Fatal("expected policy refusal error, got nil")
	}
	var statusCoder interface{ StatusCode() int }
	if !errors.As(errExecute, &statusCoder) || statusCoder == nil || statusCoder.StatusCode() != http.StatusBadRequest {
		t.Fatalf("expected HTTP 400 status error, got %v", errExecute)
	}
}

func TestClaudeExecutorStreamSparseStopDetailsPreservesMessageStop(t *testing.T) {
	sseBody := strings.Join([]string{
		`event: message_start` + "\n" + `data: {"type":"message_start","message":{"id":"msg_sparse","type":"message","model":"claude-sonnet-5-5","role":"assistant","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`,
		`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal"}},"usage":{"output_tokens":0}}`,
		`event: message_stop` + "\n" + `data: {"type":"message_stop"}`,
	}, "\n\n") + "\n\n"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseBody))
	}))
	defer server.Close()

	for _, tc := range []struct {
		name           string
		sourceFormat   sdktranslator.Format
		responseFormat sdktranslator.Format
		payload        string
		wantStopMarker string
	}{
		{
			name:           "passthrough_claude",
			sourceFormat:   sdktranslator.FormatClaude,
			responseFormat: sdktranslator.FormatClaude,
			payload:        `{"model":"claude-sonnet-5-5","stream":true,"messages":[{"role":"user","content":"test"}]}`,
			wantStopMarker: "message_stop",
		},
		{
			name:           "translated_openai",
			sourceFormat:   sdktranslator.FormatOpenAI,
			responseFormat: sdktranslator.FormatOpenAI,
			payload:        `{"model":"claude-sonnet-5-5","stream":true,"messages":[{"role":"user","content":"test"}]}`,
			wantStopMarker: "content_filter",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := &cliproxyauth.Auth{ID: "sparse-refusal-" + tc.name, Attributes: map[string]string{"api_key": "sk-ant-test", "base_url": server.URL}}
			result, errStream := NewClaudeExecutor(&config.Config{}).ExecuteStream(context.Background(), auth, cliproxyexecutor.Request{
				Model:   "claude-sonnet-5-5",
				Payload: []byte(tc.payload),
			}, cliproxyexecutor.Options{
				SourceFormat:    tc.sourceFormat,
				ResponseFormat:  tc.responseFormat,
				Stream:          true,
				OriginalRequest: []byte(tc.payload),
			})
			if errStream != nil {
				t.Fatalf("ExecuteStream() error = %v", errStream)
			}

			var output strings.Builder
			var streamErr error
			for chunk := range result.Chunks {
				if len(chunk.Payload) > 0 {
					output.Write(chunk.Payload)
				}
				if chunk.Err != nil {
					streamErr = chunk.Err
				}
			}
			if !strings.Contains(output.String(), tc.wantStopMarker) {
				t.Fatalf("expected %q in stream output before refusal error, got: %s", tc.wantStopMarker, output.String())
			}
			var statusCoder interface{ StatusCode() int }
			if !errors.As(streamErr, &statusCoder) || statusCoder == nil || statusCoder.StatusCode() != http.StatusBadRequest {
				t.Fatalf("expected HTTP 400 refusal error, got %v", streamErr)
			}
		})
	}
}
