package openai

import (
	"bytes"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestResponsesSSEFramerSanitizesRefusalWithoutLosingOutput(t *testing.T) {
	var output bytes.Buffer
	framer := &responsesSSEFramer{}
	framer.WriteChunk(&output, []byte(`data: {"type":"response.incomplete","sequence_number":7,"response":{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"error":{"code":"cyber","message":"Blocked: Bearer test-secret"},"output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}}`+"\n\n"))
	payload, ok := responsesSSEDataPayload(output.Bytes())
	if !ok || ojson.GetBytesNoCopy(payload, "type").String() != "response.incomplete" || ojson.GetBytesNoCopy(payload, "sequence_number").Int() != 7 {
		t.Fatalf("unexpected terminal frame: %s", output.String())
	}
	response := ojson.GetBytesNoCopy(payload, "response")
	if response.Get("error.message").String() != "Blocked: Bearer [REDACTED]" || response.Get("output.0.content.0.text").String() != "partial" {
		t.Fatalf("expected a sanitized refusal and preserved output: %s", payload)
	}
}
