package management

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type usageExecutor struct {
	coreauth.ProviderExecutor
	provider string
	body     string
}

func (e usageExecutor) Identifier() string { return e.provider }

func (e usageExecutor) HttpRequest(context.Context, *coreauth.Auth, *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(e.body))}, nil
}

func TestRefreshAccountUsageReportsProviderWindows(t *testing.T) {
	for _, tc := range []struct {
		provider, body string
		want           map[string]string
	}{
		{
			"claude",
			`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":42.5,"resets_at":"2100-01-01T01:00:00+01:00"},"seven_day_overage_included":{"utilization":73,"resets_at":"2100-01-02T00:00:00Z"}}`,
			map[string]string{
				"Anthropic-Ratelimit-Unified-5h-Utilization":    "0",
				"Anthropic-Ratelimit-Unified-7d-Utilization":    "0.425",
				"Anthropic-Ratelimit-Unified-7d-Reset":          "4102444800",
				"Anthropic-Ratelimit-Unified-7d_oi-Utilization": "0.73",
				"Anthropic-Ratelimit-Unified-7d_oi-Reset":       "4102531200",
			},
		},
		{
			"codex",
			`{"rate_limit":{"primary_window":{"limit_window_seconds":604800,"used_percent":43,"reset_at":4102444800},"secondary_window":{"limit_window_seconds":18000,"used_percent":7,"reset_after_seconds":600}}}`,
			map[string]string{
				"X-Codex-Primary-Window-Minutes":        "10080",
				"X-Codex-Primary-Used-Percent":          "43",
				"X-Codex-Primary-Reset-At":              "4102444800",
				"X-Codex-Secondary-Window-Minutes":      "300",
				"X-Codex-Secondary-Used-Percent":        "7",
				"X-Codex-Secondary-Reset-After-Seconds": "600",
			},
		},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			manager := coreauth.NewManager(nil, nil, nil)
			manager.RegisterExecutor(usageExecutor{provider: tc.provider, body: tc.body})
			account, err := manager.Register(t.Context(), &coreauth.Auth{
				ID: "sample.json", Provider: tc.provider, Status: coreauth.StatusActive,
				Metadata: map[string]any{"type": tc.provider, "email": "sample@example.com", "account_id": "sample"},
			})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v8/management/credentials/usage", strings.NewReader(`{"auth_index":"`+account.EnsureIndex()+`"}`))
			h := &Handler{authManager: manager}
			h.RefreshAccountUsage(c)
			if w.Code != http.StatusOK {
				t.Fatalf("usage status = %d", w.Code)
			}
			updated, _ := manager.GetByID(account.ID)
			for key, want := range tc.want {
				if got := updated.Quota.Signals[key]; got != want {
					t.Errorf("%s = %q, want %q", key, got, want)
				}
			}
		})
	}
}
