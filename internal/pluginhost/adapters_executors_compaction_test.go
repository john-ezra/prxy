package pluginhost

import (
	"context"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestExecutorAdapterNativeResponsesPluginPreservesPassthroughAndExpandsRecognized(t *testing.T) {
	coreCapsule, errSeal := helps.SealAntigravityCompaction("CPA core summary", "resp-model")
	if errSeal != nil {
		t.Fatalf("SealAntigravityCompaction() error = %v", errSeal)
	}

	var seenReq pluginapi.ExecutorRequest
	adapter := newCurrentExecutorAdapterForTest(New(), "native-responses-plugin", &fakeExecutor{
		identifier: "plugin-responses",
		execute: func(_ context.Context, req pluginapi.ExecutorRequest) (pluginapi.ExecutorResponse, error) {
			seenReq = req
			return pluginapi.ExecutorResponse{
				Payload: []byte(`{"id":"resp_native_1","object":"response.compaction","output":[{"type":"compaction","id":"cmp_native_1","encrypted_content":"upstream-opaque"}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`),
			}, nil
		},
	}, []sdktranslator.Format{sdktranslator.FormatOpenAIResponse}, []sdktranslator.Format{sdktranslator.FormatOpenAIResponse})

	doc := ojson.NewDocString(`{"model":"resp-model","input":[{"type":"compaction","id":"cmp_ag_compact_1","encrypted_content":""},{"type":"compaction","id":"cmp_upstream_1","encrypted_content":"upstream-foreign"}]}`)
	_ = doc.Set("input.0.encrypted_content", coreCapsule)
	payload := doc.Bytes()

	resp, errExec := adapter.Execute(context.Background(), nil, coreexecutor.Request{
		Model:   "resp-model",
		Format:  sdktranslator.FormatOpenAIResponse,
		Payload: payload,
	}, coreexecutor.Options{
		Alt:             "responses/compact",
		SourceFormat:    sdktranslator.FormatOpenAIResponse,
		ResponseFormat:  sdktranslator.FormatOpenAIResponse,
		OriginalRequest: payload,
	})
	if errExec != nil {
		t.Fatalf("Execute() error = %v", errExec)
	}
	if seenReq.Alt != "responses/compact" {
		t.Fatalf("native plugin Alt = %q, want responses/compact", seenReq.Alt)
	}
	if !strings.Contains(string(seenReq.Payload), "CPA core summary") {
		t.Fatalf("native plugin payload missing expanded recognized CPA capsule: %s", string(seenReq.Payload))
	}
	if !strings.Contains(string(seenReq.Payload), "upstream-foreign") {
		t.Fatalf("native plugin payload dropped foreign compaction item: %s", string(seenReq.Payload))
	}
	if got := ojson.GetBytesNoCopy(resp.Payload, "id").String(); got != "resp_native_1" {
		t.Fatalf("native plugin response id = %q, want resp_native_1", got)
	}
}
