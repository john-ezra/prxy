package diff

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestDiffOAuthRequestScopedErrorsChanges(t *testing.T) {
	oldMap := map[string][]config.RequestScopedErrorRule{
		"vertex": {
			{Status: 400, Match: []string{"context_length"}, Action: "stop"},
		},
		"claude": {
			{Status: 429, Match: []string{"rate_limit"}, Action: "continue"},
		},
	}
	newMap := map[string][]config.RequestScopedErrorRule{
		"vertex": {
			{Status: 400, Match: []string{"context_length_updated"}, Action: "stop"},
		},
		"codex": {
			{Status: 400, Match: []string{"window_exceeded"}, Action: "stop"},
		},
	}

	changes, affected := DiffOAuthRequestScopedErrorsChanges(oldMap, newMap)

	expectContains(t, changes, "oauth-request-scoped-errors[claude]: removed")
	expectContains(t, changes, "oauth-request-scoped-errors[codex]: added (1 entries)")

	expectContains(t, affected, "claude")
	expectContains(t, affected, "codex")
}
