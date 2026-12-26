package executor

import (
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func claudeCompactionCompletedResponse(t *testing.T, stream string) ojson.Result {
	t.Helper()
	for _, frame := range strings.Split(stream, "\n\n") {
		if !strings.Contains(frame, "event: response.completed") {
			continue
		}
		for _, line := range strings.Split(frame, "\n") {
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			return ojson.Parse(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	t.Fatalf("response.completed missing from stream: %s", stream)
	return ojson.Result{}
}
