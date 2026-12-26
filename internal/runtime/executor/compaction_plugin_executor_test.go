package executor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gorilla/websocket"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestCodexExecutor_NativeCompactPassthroughUntouchedAndCompatPluginTakeover(t *testing.T) {
	var seenPath string
	var seenBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		seenBody = append([]byte(nil), body...)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_native_1","object":"response.compaction","output":[{"type":"compaction","id":"cmp_native_1","encrypted_content":"openai-native-capsule"}]}`))
	}))
	defer server.Close()

	exec := NewCodexExecutor(&config.Config{
		CodexKey: []config.CodexKey{{
			APIKey:  "codex-key",
			BaseURL: server.URL,
			Models:  []config.CodexModel{{Name: "deepseek-v4.1-flash", IsCompat: true}},
		}},
	})
	auth := &cliproxyauth.Auth{
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "codex-key",
			"base_url": server.URL,
		},
	}

	compactHookCalled := false
	hooks := &cliproxyexecutor.CompactionHooks{
		Compact: func(_ context.Context, _ cliproxyexecutor.CompactionHookRequest) cliproxyexecutor.CompactionHookResponse {
			compactHookCalled = true
			return cliproxyexecutor.CompactionHookResponse{
				Handled:          true,
				EncryptedContent: "plugin-compat-capsule",
				ItemID:           "cmp_compat_plugin_1",
			}
		},
		Expand: func(_ context.Context, req cliproxyexecutor.CompactionExpandHookRequest) cliproxyexecutor.CompactionExpandHookResponse {
			if req.EncryptedContent == "plugin-compat-capsule" {
				return cliproxyexecutor.CompactionExpandHookResponse{
					Handled: true,
					Summary: "Plugin summary carried into native Codex compact",
				}
			}
			return cliproxyexecutor.CompactionExpandHookResponse{}
		},
	}

	// 1. Native /responses/compact passthrough MUST NOT invoke plugin Compact hook,
	//    MUST still forward to /responses/compact, MUST expand plugin capsules,
	//    and MUST preserve unrecognized native OpenAI capsules intact.
	nativePayload := []byte(`{"model":"gpt-5.4","input":[{"type":"compaction","id":"cmp_compat_plugin_1","encrypted_content":"plugin-compat-capsule"},{"type":"compaction","id":"cmp_openai_1","encrypted_content":"openai-native-prev"},{"type":"message","role":"user","content":"continue"}]}`)
	resp, errNative := exec.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:   "gpt-5.4",
		Payload: nativePayload,
	}, cliproxyexecutor.Options{
		Alt:             "responses/compact",
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
		ResponseFormat:  sdktranslator.FormatOpenAIResponse,
		OriginalRequest: nativePayload,
		CompactionHooks: hooks,
	})
	if errNative != nil {
		t.Fatalf("native Execute(responses/compact) error = %v", errNative)
	}
	if compactHookCalled {
		t.Fatal("plugin Compact hook was called on native Codex /responses/compact passthrough")
	}
	if seenPath != "/responses/compact" {
		t.Fatalf("upstream path = %q, want /responses/compact", seenPath)
	}
	if !strings.Contains(string(seenBody), "Plugin summary carried into native Codex compact") {
		t.Fatalf("native /responses/compact did not expand plugin capsule: %s", string(seenBody))
	}
	if !strings.Contains(string(seenBody), "openai-native-prev") {
		t.Fatalf("native /responses/compact dropped native OpenAI capsule: %s", string(seenBody))
	}
	if ojson.GetBytesNoCopy(resp.Payload, "output.0.encrypted_content").String() != "openai-native-capsule" {
		t.Fatalf("native response payload = %s", string(resp.Payload))
	}

	// 2. Codex compat model with compaction_trigger invokes plugin takeover locally.
	compatPayload := []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"message","role":"user","content":"hello"},{"type":"compaction_trigger"}]}`)
	compatReq := cliproxyexecutor.Request{
		Model:    "deepseek-v4.1-flash",
		Payload:  compatPayload,
		Metadata: map[string]any{"is_compat": true},
	}
	compatResp, errCompat := exec.Execute(context.Background(), auth, compatReq, cliproxyexecutor.Options{
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
		ResponseFormat:  sdktranslator.FormatOpenAIResponse,
		OriginalRequest: compatPayload,
		CompactionHooks: hooks,
	})
	if errCompat != nil {
		t.Fatalf("compat Execute(compaction_trigger) error = %v", errCompat)
	}
	if !compactHookCalled {
		t.Fatal("plugin Compact hook was not called on Codex compat compaction_trigger")
	}
	if got := ojson.GetBytesNoCopy(compatResp.Payload, "output.0.encrypted_content").String(); got != "plugin-compat-capsule" {
		t.Fatalf("compat encrypted_content = %q, want plugin-compat-capsule", got)
	}
}

func TestCodexWebsocketsExecutor_CompactionHookClearsWebsocketTransportAndAvoidsDeadlock(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, errUpgrade := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if errUpgrade != nil {
			t.Errorf("upgrade error: %v", errUpgrade)
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _, errRead := conn.ReadMessage()
		if errRead != nil {
			t.Errorf("read message error: %v", errRead)
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_ws_nested","output":[]}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_ws_nested","object":"response","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"nested ws summary"}]}],"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}}`))
	}))
	defer server.Close()

	exec := NewCodexWebsocketsExecutor(&config.Config{
		CodexKey: []config.CodexKey{{
			APIKey:  "test-key",
			BaseURL: server.URL,
			Models:  []config.CodexModel{{Name: "deepseek-v4.1-flash", IsCompat: true}},
		}},
	})
	exec.store = &codexWebsocketSessionStore{sessions: make(map[string]*codexWebsocketSession)}
	auth := &cliproxyauth.Auth{
		ID:       "codex-ws-f1-auth",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":    "test-key",
			"base_url":   server.URL,
			"websockets": "true",
		},
	}

	payload := []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"compact me"}]},{"type":"compaction_trigger"}]}`)
	var compactDownstreamWS bool
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = cliproxyexecutor.WithDownstreamWebsocket(ctx)

	result, errStream := exec.ExecuteStream(ctx, auth, cliproxyexecutor.Request{
		Model:    "deepseek-v4.1-flash",
		Payload:  payload,
		Metadata: map[string]any{"is_compat": true},
	}, cliproxyexecutor.Options{
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
		OriginalRequest: payload,
		Stream:          true,
		Metadata:        map[string]any{cliproxyexecutor.ExecutionSessionMetadataKey: "codex-ws-f1-session"},
		CompactionHooks: &cliproxyexecutor.CompactionHooks{
			Compact: func(hookCtx context.Context, _ cliproxyexecutor.CompactionHookRequest) cliproxyexecutor.CompactionHookResponse {
				compactDownstreamWS = cliproxyexecutor.DownstreamWebsocket(hookCtx)
				// Simulate nested host.model.execute targeting the SAME CodexWebsocketsExecutor + SAME model
				// on a detached ephemeral session while the outer ExecuteStream holds sess.reqMu.
				nestedResp, errNested := exec.Execute(hookCtx, auth, cliproxyexecutor.Request{
					Model:    "deepseek-v4.1-flash",
					Payload:  []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"summarize"}]}]}`),
					Metadata: map[string]any{"is_compat": true},
				}, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FormatOpenAIResponse,
				})
				if errNested != nil {
					t.Errorf("nested CodexWebsocketsExecutor.Execute error = %v", errNested)
					return cliproxyexecutor.CompactionHookResponse{}
				}
				summary := ojson.GetBytesNoCopy(nestedResp.Payload, "output.0.content.0.text").String()
				return cliproxyexecutor.CompactionHookResponse{
					Handled: true,
					Summary: summary,
				}
			},
		},
	})
	if errStream != nil {
		t.Fatalf("ExecuteStream() error = %v", errStream)
	}
	if compactDownstreamWS {
		t.Fatal("CompactionHooks.Compact received DownstreamWebsocket=true, want detached false")
	}
	var joined bytes.Buffer
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatalf("stream chunk error = %v", chunk.Err)
		}
		joined.Write(chunk.Payload)
	}
	if !strings.Contains(joined.String(), "cpa-ag-compact-v1:") {
		t.Fatalf("expected compacted stream output, got: %s", joined.String())
	}
}

func TestCodexExecutor_SealCompactionNestedCodexHTTPExecuteDoesNotRecurse(t *testing.T) {
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callNum := upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		text := "codex summary text"
		if callNum == 2 {
			text = "nested codex helper reply"
		}
		_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_upstream_" + string(rune('0'+callNum)) + "\",\"object\":\"response\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"" + text + "\"}]}],\"usage\":{\"input_tokens\":10,\"output_tokens\":5,\"total_tokens\":15}}}\n\n"))
	}))
	defer server.Close()

	exec := NewCodexExecutor(&config.Config{
		CodexKey: []config.CodexKey{{
			APIKey:  "test-key",
			BaseURL: server.URL,
			Models:  []config.CodexModel{{Name: "deepseek-v4.1-flash", IsCompat: true}},
		}},
	})
	auth := &cliproxyauth.Auth{
		ID:       "codex-f2-auth",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":  "test-key",
			"base_url": server.URL,
		},
	}
	var sealCalls atomic.Int32
	var nestedReply string
	payload := []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]},{"type":"compaction_trigger"}]}`)

	resp, errExec := exec.Execute(context.Background(), auth, cliproxyexecutor.Request{
		Model:    "deepseek-v4.1-flash",
		Payload:  payload,
		Metadata: map[string]any{"is_compat": true},
	}, cliproxyexecutor.Options{
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
		OriginalRequest: payload,
		CompactionHooks: &cliproxyexecutor.CompactionHooks{
			Compact: func(_ context.Context, _ cliproxyexecutor.CompactionHookRequest) cliproxyexecutor.CompactionHookResponse {
				return cliproxyexecutor.CompactionHookResponse{
					Handled:       true,
					SummaryPrompt: "Summarize for F2 test.",
					ResponseID:    "resp_codex_override_f7",
					ItemID:        "cmp_codex_override_f7",
				}
			},
			Seal: func(sealCtx context.Context, sealReq cliproxyexecutor.CompactionSealHookRequest) cliproxyexecutor.CompactionSealHookResponse {
				if sealCalls.Add(1) > 1 {
					t.Error("SealCompaction was re-entered recursively via nested Codex HTTP Execute")
					return cliproxyexecutor.CompactionSealHookResponse{}
				}
				// Call CodexExecutor.Execute using sealCtx (matching host.model.execute inside SealCompaction).
				nestedResp, errNested := exec.Execute(sealCtx, auth, cliproxyexecutor.Request{
					Model:    "deepseek-v4.1-flash",
					Payload:  []byte(`{"model":"deepseek-v4.1-flash","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"helper"}]}]}`),
					Metadata: map[string]any{"is_compat": true},
				}, cliproxyexecutor.Options{
					SourceFormat: sdktranslator.FormatOpenAIResponse,
				})
				if errNested != nil {
					t.Errorf("nested Codex Execute inside SealCompaction error = %v", errNested)
					return cliproxyexecutor.CompactionSealHookResponse{}
				}
				if obj := ojson.GetBytesNoCopy(nestedResp.Payload, "object").String(); obj != "response" {
					t.Errorf("nested Codex response object = %q, want normal response (not response.compaction)", obj)
				}
				nestedReply = ojson.GetBytesNoCopy(nestedResp.Payload, "output.0.content.0.text").String()
				return cliproxyexecutor.CompactionSealHookResponse{
					Handled:          true,
					EncryptedContent: "sealed-f2:" + sealReq.Summary,
				}
			},
		},
	})
	if errExec != nil {
		t.Fatalf("Codex Execute error = %v", errExec)
	}
	if sealCalls.Load() != 1 {
		t.Fatalf("sealCalls = %d, want 1", sealCalls.Load())
	}
	if upstreamCalls.Load() != 2 {
		t.Fatalf("upstreamCalls = %d, want 2", upstreamCalls.Load())
	}
	if nestedReply != "nested codex helper reply" {
		t.Fatalf("nestedReply = %q, want nested codex helper reply", nestedReply)
	}
	if got := ojson.GetBytesNoCopy(resp.Payload, "output.0.encrypted_content").String(); got != "sealed-f2:codex summary text" {
		t.Fatalf("outer encrypted_content = %q, want sealed-f2:codex summary text", got)
	}
	if got := ojson.GetBytesNoCopy(resp.Payload, "id").String(); got != "resp_codex_override_f7" {
		t.Fatalf("outer response id = %q, want resp_codex_override_f7", got)
	}
	if got := ojson.GetBytesNoCopy(resp.Payload, "output.0.id").String(); got != "cmp_codex_override_f7" {
		t.Fatalf("outer item id = %q, want cmp_codex_override_f7", got)
	}
}

func TestCodexWebsocketsDuplex_ExpandRejectionEmitsPerTurnErrorAndKeepsConnectionOpen(t *testing.T) {
	allowTurn2Complete := make(chan struct{})
	var turn2Closed atomic.Bool
	closeTurn2 := func() {
		if turn2Closed.CompareAndSwap(false, true) {
			close(allowTurn2Complete)
		}
	}
	var handlerStarted atomic.Bool
	serverDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerStarted.Store(true)
		defer close(serverDone)
		conn, errUpgrade := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if errUpgrade != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		// Turn 1: initial healthy create to establish the duplex connection.
		_, first, errRead := conn.ReadMessage()
		if errRead != nil {
			return
		}
		if ojson.GetBytes(first, "type").String() != "response.create" {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"r_init","output":[]}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"r_init","output":[]}}`))

		// Turn 3 (after rejected Turn 2 response.create was handled locally without touching upstream):
		_, second, errRead2 := conn.ReadMessage()
		if errRead2 != nil {
			return
		}
		if ojson.GetBytes(second, "type").String() != "response.create" {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"r_after_reject","output":[]}}`))
		<-allowTurn2Complete
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"r_after_reject","output":[]}}`))
		_, _, _ = conn.ReadMessage()
	}))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	input := make(chan cliproxyexecutor.WebsocketInput, 8)
	var inputClosed atomic.Bool
	closeInput := func() {
		if inputClosed.CompareAndSwap(false, true) {
			close(input)
		}
	}
	t.Cleanup(func() {
		// Release any blocked server wait first, cancel context, close input, then shut down server with a bounded wait.
		closeTurn2()
		cancel()
		closeInput()
		server.CloseClientConnections()
		server.Close()
		if handlerStarted.Load() {
			select {
			case <-serverDone:
			case <-time.After(2 * time.Second):
			}
		}
	})
	ctx = cliproxyexecutor.WithWebsocketInput(cliproxyexecutor.WithDownstreamWebsocket(ctx), input)

	exec := NewCodexWebsocketsExecutor(&config.Config{Codex: config.CodexConfig{ResponseSteering: true}})
	exec.store = &codexWebsocketSessionStore{sessions: make(map[string]*codexWebsocketSession)}
	auth := &cliproxyauth.Auth{
		ID:       "codex-duplex-f4-auth",
		Provider: "codex",
		Attributes: map[string]string{
			"api_key":    "test-key",
			"base_url":   server.URL,
			"websockets": "true",
		},
	}
	req := cliproxyexecutor.Request{
		Model:   "gpt-6-astra",
		Payload: []byte(`{"model":"gpt-6-astra","input":[],"instructions":"base"}`),
	}
	opts := cliproxyexecutor.Options{
		SourceFormat: sdktranslator.FromString("codex"),
		Metadata:     map[string]any{cliproxyexecutor.ExecutionSessionMetadataKey: "duplex-f4-session"},
		CompactionHooks: &cliproxyexecutor.CompactionHooks{
			Expand: func(_ context.Context, expandReq cliproxyexecutor.CompactionExpandHookRequest) cliproxyexecutor.CompactionExpandHookResponse {
				if expandReq.EncryptedContent == "bad-capsule-f4" {
					return cliproxyexecutor.CompactionExpandHookResponse{
						Handled:          true,
						Reject:           true,
						RejectStatusCode: http.StatusUnprocessableEntity,
						RejectMessage:    "bad capsule f4",
					}
				}
				return cliproxyexecutor.CompactionExpandHookResponse{}
			},
		},
	}
	result, errStream := exec.ExecuteStream(ctx, auth, req, opts)
	if errStream != nil {
		t.Fatalf("ExecuteStream() error = %v", errStream)
	}

	readEvent := func() []byte {
		t.Helper()
		select {
		case chunk, ok := <-result.Chunks:
			if !ok {
				t.Fatal("duplex stream closed unexpectedly")
			}
			if chunk.Err != nil {
				t.Fatalf("duplex stream emitted fatal chunk.Err: %v", chunk.Err)
			}
			return chunk.Payload
		case <-ctx.Done():
			t.Fatal("timed out waiting for duplex event")
			return nil
		}
	}
	waitEventType := func(wantType string) []byte {
		t.Helper()
		for {
			evt := readEvent()
			if ojson.GetBytes(evt, "type").String() == wantType {
				return evt
			}
		}
	}

	// Wait for initial turn to complete.
	waitEventType("response.completed")

	// Send subsequent response.create carrying a rejected plugin capsule.
	badCreate := []byte(`{"type":"response.create","event_id":"evt_bad_create","model":"gpt-6-astra","input":[{"type":"compaction","id":"cmp_bad","encrypted_content":"bad-capsule-f4"}]}`)
	input <- cliproxyexecutor.WebsocketInput{Payload: badCreate}

	errEvt := waitEventType("error")
	if ojson.GetBytes(errEvt, "status").Int() != http.StatusUnprocessableEntity ||
		ojson.GetBytes(errEvt, "error.event_id").String() != "evt_bad_create" ||
		!strings.Contains(ojson.GetBytes(errEvt, "error.message").String(), "bad capsule f4") {
		t.Fatalf("bad create error event = %s", string(errEvt))
	}

	// Connection must remain open: send a valid response.create next.
	goodCreate := []byte(`{"type":"response.create","event_id":"evt_good_after","model":"gpt-6-astra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"still alive"}]}]}`)
	input <- cliproxyexecutor.WebsocketInput{Payload: goodCreate}
	waitEventType("response.created")

	// While turn is in-flight, send a response.steer carrying a rejected plugin capsule.
	badSteer := []byte(`{"type":"response.steer","event_id":"evt_bad_steer","previous_response_id":"r_after_reject","input":[{"type":"compaction","id":"cmp_bad_steer","encrypted_content":"bad-capsule-f4"}]}`)
	input <- cliproxyexecutor.WebsocketInput{Payload: badSteer}

	steerErrEvt := waitEventType("error")
	if ojson.GetBytes(steerErrEvt, "status").Int() != http.StatusUnprocessableEntity ||
		ojson.GetBytes(steerErrEvt, "error.event_id").String() != "evt_bad_steer" ||
		!strings.Contains(ojson.GetBytes(steerErrEvt, "error.message").String(), "bad capsule f4") {
		t.Fatalf("bad steer error event = %s", string(steerErrEvt))
	}

	// Let the in-flight turn finish cleanly and verify response.completed arrives on the same connection.
	closeTurn2()
	completedEvt := waitEventType("response.completed")
	if ojson.GetBytes(completedEvt, "response.id").String() != "r_after_reject" {
		t.Fatalf("final completed event = %s", string(completedEvt))
	}
	closeInput()
}
