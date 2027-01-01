package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type compactionValidationUsageSink struct {
	authID         string
	sentinelAuthID string
	records        chan coreusage.Record
	barrier        chan struct{}
}

func (s *compactionValidationUsageSink) HandleUsage(_ context.Context, record coreusage.Record) {
	if s == nil {
		return
	}
	switch record.AuthID {
	case s.authID:
		s.records <- record
	case s.sentinelAuthID:
		select {
		case s.barrier <- struct{}{}:
		default:
		}
	}
}

type compactionValidationUsageNoop struct{}

func (compactionValidationUsageNoop) HandleUsage(context.Context, coreusage.Record) {}

func registerCompactionUsageCapture(t *testing.T, authID string) *compactionValidationUsageSink {
	t.Helper()
	sink := &compactionValidationUsageSink{
		authID:         authID,
		sentinelAuthID: authID + "::barrier",
		records:        make(chan coreusage.Record, 8),
		barrier:        make(chan struct{}, 1),
	}
	coreusage.RegisterNamedPlugin(t.Name(), sink)
	t.Cleanup(func() {
		coreusage.RegisterNamedPlugin(t.Name(), compactionValidationUsageNoop{})
	})
	return sink
}

func requireSingleUsageRecord(t *testing.T, sink *compactionValidationUsageSink) coreusage.Record {
	t.Helper()
	// Flush the FIFO usage dispatcher with a sentinel record so any duplicate
	// publish enqueued before this assertion is guaranteed to be observed.
	coreusage.PublishRecord(context.Background(), coreusage.Record{AuthID: sink.sentinelAuthID})
	select {
	case <-sink.barrier:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for usage dispatcher barrier")
	}
	var got []coreusage.Record
	for {
		select {
		case rec := <-sink.records:
			got = append(got, rec)
		default:
			if len(got) != 1 {
				t.Fatalf("expected single usage record, got %d: %+v", len(got), got)
			}
			return got[0]
		}
	}
}

func assertRequestScopedCompaction502(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	var sErr statusErr
	if !errors.As(err, &sErr) {
		t.Fatalf("error = %T (%v), want statusErr", err, err)
	}
	if sErr.StatusCode() != http.StatusBadGateway {
		t.Fatalf("status code = %d, want %d (err=%v)", sErr.StatusCode(), http.StatusBadGateway, err)
	}
	if !sErr.IsRequestScoped() || !sErr.IsRequestStop() {
		t.Fatalf("statusErr flags = (requestScoped=%v, requestStop=%v), want (true, true)", sErr.IsRequestScoped(), sErr.IsRequestStop())
	}
}

func runCompactionMode(
	ctx context.Context,
	exec cliproxyauth.ProviderExecutor,
	auth *cliproxyauth.Auth,
	model string,
	stream bool,
	alt string,
) (cliproxyexecutor.Response, []byte, error) {
	var payload []byte
	if alt == "responses/compact" {
		payload = []byte(fmt.Sprintf("{\"model\":%q,\"input\":[{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"Remember marker ALPHA-9456.\"}]}]}", model))
	} else {
		payload = []byte(fmt.Sprintf("{\"model\":%q,\"stream\":%t,\"input\":[{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":\"Remember marker ALPHA-9456.\"}]},{\"type\":\"compaction_trigger\"}]}", model, stream))
	}
	req := cliproxyexecutor.Request{Model: model, Payload: payload}
	opts := cliproxyexecutor.Options{
		Alt:             alt,
		Stream:          stream,
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
		ResponseFormat:  sdktranslator.FormatOpenAIResponse,
		OriginalRequest: payload,
	}
	if !stream {
		resp, errExec := exec.Execute(ctx, auth, req, opts)
		return resp, resp.Payload, errExec
	}
	res, errStream := exec.ExecuteStream(ctx, auth, req, opts)
	if errStream != nil {
		return cliproxyexecutor.Response{}, nil, errStream
	}
	var buf bytes.Buffer
	for chunk := range res.Chunks {
		if chunk.Err != nil {
			return cliproxyexecutor.Response{}, nil, chunk.Err
		}
		buf.Write(chunk.Payload)
	}
	return cliproxyexecutor.Response{}, buf.Bytes(), nil
}

func TestCompactionSummaryValidationAndUsage_CodexCompat(t *testing.T) {
	cases := []struct {
		name   string
		output string
	}{
		{
			name:   "whitespace_only",
			output: "[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\" \\n\\t \"}]}]",
		},
		{
			name:   "text_and_tool_call",
			output: "[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Let me check.\"}]},{\"type\":\"function_call\",\"call_id\":\"c1\",\"name\":\"read_file\",\"arguments\":\"{}\"}]",
		},
	}

	for _, tc := range cases {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", tc.name, stream), func(t *testing.T) {
				model := "codex-compat-9456-" + tc.name
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"status\":\"completed\",\"model\":%q,\"output\":%s,\"usage\":{\"input_tokens\":14,\"output_tokens\":8,\"total_tokens\":22}}}\n\n", model, tc.output)
				}))
				defer server.Close()

				cfg := &config.Config{
					CodexKey: []config.CodexKey{{
						BaseURL: server.URL,
						Models:  []config.CodexModel{{Name: model, IsCompat: true}},
					}},
				}
				authID := fmt.Sprintf("codex-9456-%s-%t", tc.name, stream)
				records := registerCompactionUsageCapture(t, authID)
				auth := &cliproxyauth.Auth{
					ID:         authID,
					Provider:   "codex",
					Attributes: map[string]string{"base_url": server.URL},
				}
				exec := NewCodexExecutor(cfg)
				_, _, errRun := runCompactionMode(context.Background(), exec, auth, model, stream, "")
				assertRequestScopedCompaction502(t, errRun)

				rec := requireSingleUsageRecord(t, records)
				if !rec.Failed {
					t.Fatalf("usage record Failed = false, want true (rec=%+v)", rec)
				}
				if rec.Detail.InputTokens != 14 || rec.Detail.OutputTokens != 8 {
					t.Fatalf("usage tokens = (%d, %d), want (14, 8)", rec.Detail.InputTokens, rec.Detail.OutputTokens)
				}
			})
		}
	}
}
