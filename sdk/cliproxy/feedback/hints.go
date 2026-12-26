package feedback

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

// FailureRetryHints prefers the executor's measured delay, including an explicit zero.
// Providers may instead supply an absolute reset in their upstream response.
func FailureRetryHints(provider string, failure usage.Failure) (*time.Duration, *time.Time) {
	if delay := failure.RetryAfter; delay != nil && *delay >= 0 {
		return delay, nil
	}
	return retryHints(provider, failure.Body, failure.StatusCode)
}

// retryHints extracts absolute and relative reset hints from an upstream quota response.
func retryHints(provider, body string, statusCode int) (*time.Duration, *time.Time) {
	if statusCode != http.StatusTooManyRequests || !ojson.Valid(body) {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex":
		if strings.TrimSpace(ojson.Get(body, "error.type").String()) != "usage_limit_reached" {
			return nil, nil
		}
		var resetAt *time.Time
		if seconds, ok := parseUsageHintSeconds(ojson.Get(body, "error.resets_at")); ok {
			parsedResetAt := time.Unix(seconds, 0).UTC()
			resetAt = &parsedResetAt
		}
		var retryAfter *time.Duration
		if seconds, ok := parseUsageHintSeconds(ojson.Get(body, "error.resets_in_seconds")); ok {
			duration := time.Duration(seconds) * time.Second
			retryAfter = &duration
		}
		return retryAfter, resetAt
	default:
		return nil, nil
	}
}

func parseUsageHintSeconds(value ojson.Result) (int64, bool) {
	if value.Type != ojson.Number {
		return 0, false
	}
	seconds, errParse := strconv.ParseInt(value.Raw, 10, 64)
	const maxSeconds = int64(1<<63-1) / int64(time.Second)
	if errParse != nil || seconds <= 0 || seconds > maxSeconds {
		return 0, false
	}
	return seconds, true
}
