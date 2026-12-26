package executor

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestCodexExecutorCacheHelper_OpenAIChatCompletions_StablePromptCacheKeyFromAPIKey(t *testing.T) {
	recorder := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(recorder)
	ginCtx.Set("userApiKey", "test-api-key")

	ctx := context.WithValue(context.Background(), "gin", ginCtx)
	executor := &CodexExecutor{}
	rawJSON := []byte(`{"model":"gpt-5.3-codex","stream":true}`)
	req := cliproxyexecutor.Request{
		Model:   "gpt-5.3-codex",
		Payload: []byte(`{"model":"gpt-5.3-codex"}`),
	}
	url := "https://example.com/responses"

	httpReq, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("openai"), url, req, rawJSON, nil)
	if err != nil {
		t.Fatalf("cacheHelper error: %v", err)
	}

	body, errRead := io.ReadAll(httpReq.Body)
	if errRead != nil {
		t.Fatalf("read request body: %v", errRead)
	}

	expectedKey := uuid.NewSHA1(uuid.NameSpaceOID, []byte("cli-proxy-api:codex:prompt-cache:test-api-key")).String()
	gotKey := ojson.GetBytes(body, "prompt_cache_key").String()
	if gotKey != expectedKey {
		t.Fatalf("prompt_cache_key = %q, want %q", gotKey, expectedKey)
	}
	if gotConversation := httpReq.Header.Get("Conversation_id"); gotConversation != "" {
		t.Fatalf("Conversation_id = %q, want empty", gotConversation)
	}
	if gotSession := httpReq.Header["Session-Id"]; len(gotSession) != 1 || gotSession[0] != expectedKey {
		t.Fatalf("Session-Id = %#v, want [%q]", gotSession, expectedKey)
	}
	if gotLegacySession := httpReq.Header.Get("Session_id"); gotLegacySession != "" {
		t.Fatalf("Session_id = %q, want empty", gotLegacySession)
	}

	httpReq2, _, err := executor.cacheHelper(ctx, sdktranslator.FromString("openai"), url, req, rawJSON, nil)
	if err != nil {
		t.Fatalf("cacheHelper error (second call): %v", err)
	}
	body2, errRead2 := io.ReadAll(httpReq2.Body)
	if errRead2 != nil {
		t.Fatalf("read request body (second call): %v", errRead2)
	}
	gotKey2 := ojson.GetBytes(body2, "prompt_cache_key").String()
	if gotKey2 != expectedKey {
		t.Fatalf("prompt_cache_key (second call) = %q, want %q", gotKey2, expectedKey)
	}
}

func TestCodexExecutorCacheHelper_UsesDerivedSessionUUID(t *testing.T) {
	t.Parallel()

	executor := &CodexExecutor{}
	req := cliproxyexecutor.Request{
		Model:    "gpt-5.4",
		Payload:  []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}]}`),
		Metadata: map[string]any{cliproxyexecutor.DerivedSessionIDMetadataKey: "ctx:v1:derived-root"},
	}
	expectedKey := helps.DerivedSessionUUID("codex", req.Metadata)

	httpReq, body, err := executor.cacheHelper(context.Background(), sdktranslator.FormatOpenAI, "https://example.com/responses", req, []byte(`{"model":"gpt-5.4","stream":true}`), nil)
	if err != nil {
		t.Fatalf("cacheHelper error: %v", err)
	}
	if got := ojson.GetBytes(body, "prompt_cache_key").String(); got != expectedKey {
		t.Fatalf("prompt_cache_key = %q, want %q", got, expectedKey)
	}
	if got := httpReq.Header.Get("Session-Id"); got != expectedKey {
		t.Fatalf("Session-Id = %q, want %q", got, expectedKey)
	}
	if _, errParse := uuid.Parse(expectedKey); errParse != nil {
		t.Fatalf("derived prompt cache key %q is not a UUID: %v", expectedKey, errParse)
	}
}

func TestCodexPromptCacheHeaderSessions(t *testing.T) {
	for _, from := range []sdktranslator.Format{sdktranslator.FormatOpenAI} {
		for _, header := range []string{"X-Session-Id", "X-Session-Affinity"} {
			t.Run(from.String()+"/"+header, func(t *testing.T) {
				cacheKey := func(ctx context.Context, id string) string {
					t.Helper()
					req, opts := session.Enrich(cliproxyexecutor.Request{
						Model:   "gpt-6.3-astra",
						Payload: []byte(`{"messages":[{"role":"user","content":"hello"}]}`),
					}, cliproxyexecutor.Options{SourceFormat: from, Headers: http.Header{header: {id}}})
					raw := []byte(`{"model":"gpt-6.3-astra","stream":true}`)
					httpReq, body, err := (&CodexExecutor{}).cacheHelper(ctx, from, "https://example.com/responses", req, raw, nil, opts.Headers)
					if err != nil {
						t.Fatal(err)
					}
					key := ojson.GetBytes(body, "prompt_cache_key").String()
					if _, errParse := uuid.Parse(key); errParse != nil || httpReq.Header.Get("Session-Id") != key {
						t.Fatalf("want matching cache UUID, got prompt_cache_key=%q Session-Id=%q", key, httpReq.Header.Get("Session-Id"))
					}
					wsBody, wsHeaders, errWS := applyCodexPromptCacheHeadersWithContext(ctx, from, req, raw, opts.Headers)
					if errWS != nil {
						t.Fatal(errWS)
					}
					if ojson.GetBytes(wsBody, "prompt_cache_key").String() != key || headerValueCaseInsensitive(wsHeaders, "session_id") != key {
						t.Fatalf("WebSocket body and session_id must match HTTP cache key %q", key)
					}
					return key
				}
				ctx := t.Context()
				first := cacheKey(ctx, "ses_one")
				if first != cacheKey(ctx, "ses_one") || first == cacheKey(ctx, "ses_two") {
					t.Fatal("keyless requests must have stable, distinct per-session cache keys")
				}
				caller := usage.WithAPIKey(ctx, "caller-a")
				key := cacheKey(caller, "ses_one")
				if key == cacheKey(caller, "ses_two") || key == cacheKey(usage.WithAPIKey(ctx, "caller-b"), "ses_one") {
					t.Fatal("cache keys must isolate both sessions and callers")
				}
			})
		}
	}
}

func TestCodexPromptCacheHeaderSessionPrecedence(t *testing.T) {
	ctx := t.Context()
	headers := http.Header{"X-Session-Id": {"ses_one"}}
	req, _ := session.Enrich(cliproxyexecutor.Request{Model: "gpt-6.3-astra", Payload: []byte(`{"prompt_cache_key":"explicit"}`)}, cliproxyexecutor.Options{Headers: headers})
	for _, from := range []sdktranslator.Format{sdktranslator.FormatOpenAI} {
		if got, err := codexPromptCacheID(ctx, from, req, nil, headers); err != nil || got != "explicit" {
			t.Fatalf("%s explicit cache key lost: key=%q err=%v", from, got, err)
		}
	}
	req.Payload = nil
	for _, id := range []string{"", "lcp:v1:route", "user:shared", "clientreq:turn"} {
		if got, err := codexPromptCacheID(util.WithSessionID(ctx, id), sdktranslator.FormatOpenAI, req, nil, nil); err != nil || got != "" {
			t.Fatalf("cleared or non-session identity %q must not generate a cache key: key=%q err=%v", id, got, err)
		}
	}
	if got, err := codexPromptCacheID(ctx, sdktranslator.FormatOpenAIResponse, req, nil, headers); err != nil || got != "" {
		t.Fatalf("unexpected Responses cache key: key=%q err=%v", got, err)
	}
}

func TestCodexPromptCacheHeaderSessionBeforePayloadRules(t *testing.T) {
	req := cliproxyexecutor.Request{Model: "gpt-6.3-astra"}
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatOpenAI, Headers: http.Header{"X-Session-Id": {"ses_example"}}}
	ctx := helps.EnsureSessionContext(t.Context(), opts, req.Payload)
	calls := 0
	ctx = helps.WithPayloadFinalizer(ctx, func(raw []byte) []byte {
		calls++
		doc := ojson.NewDoc(raw)
		if doc.Get("prompt_cache_key").String() == "" {
			t.Fatal("payload rules did not see the generated cache key")
		}
		_ = doc.Delete("prompt_cache_key")
		return doc.Bytes()
	})
	_, body, err := (&CodexExecutor{}).cacheHelper(ctx, opts.SourceFormat, "https://example.com/responses", req, []byte(`{"model":"gpt-6.3-astra"}`), nil, opts.Headers)
	if err != nil || calls != 1 || ojson.GetBytes(body, "prompt_cache_key").Exists() {
		t.Fatalf("payload filter must run once and remain final: calls=%d body=%s err=%v", calls, body, err)
	}
}

func TestApplyCodexHeadersUsesAccountHeaderForOAuth(t *testing.T) {
	httpReq := httptest.NewRequest("POST", "https://example.com/responses", nil)
	auth := &cliproxyauth.Auth{
		Provider: "codex",
		Metadata: map[string]any{"account_id": "acct-1"},
	}

	applyCodexHeaders(httpReq, auth, "oauth-token", true, nil)

	if got := httpReq.Header.Get("Chatgpt-Account-Id"); got != "acct-1" {
		t.Fatalf("Chatgpt-Account-Id = %q, want acct-1", got)
	}
}
