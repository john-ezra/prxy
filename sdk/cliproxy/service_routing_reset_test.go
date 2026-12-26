package cliproxy

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestSoonestResetFirstRoutesNewSessionsAndKeepsBindings(t *testing.T) {
	now := time.Now()
	reset := func(after time.Duration) string { return strconv.FormatInt(now.Add(after).Unix(), 10) }
	for _, tc := range []struct {
		provider      string
		later, sooner http.Header
	}{
		{"claude", http.Header{
			"Anthropic-Ratelimit-Unified-5h-Reset": {reset(time.Hour)},
			"Anthropic-Ratelimit-Unified-7d-Reset": {reset(4 * 24 * time.Hour)},
		}, http.Header{
			"Anthropic-Ratelimit-Unified-5h-Reset": {reset(3 * time.Hour)},
			"Anthropic-Ratelimit-Unified-7d-Reset": {reset(24 * time.Hour)},
		}},
		{"codex", http.Header{
			"X-Codex-Primary-Window-Minutes":   {"300"},
			"X-Codex-Primary-Reset-At":         {reset(time.Hour)},
			"X-Codex-Secondary-Window-Minutes": {"10080"},
			"X-Codex-Secondary-Reset-At":       {reset(4 * 24 * time.Hour)},
		}, http.Header{
			"X-Codex-Primary-Window-Minutes":      {"10080"},
			"X-Codex-Primary-Reset-After-Seconds": {"86400"},
		}},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			ctx := coreauth.WithSkipPersist(t.Context())
			state := normalizedRoutingRuntimeState(&config.Config{Routing: config.RoutingConfig{
				Strategy: "soonest-reset-first", SessionAffinity: true,
			}})
			manager := coreauth.NewManager(nil, newRoutingSelector(state), nil)
			t.Cleanup(func() { manager.SetSelector(nil) })
			model := tc.provider + "-reset-test"
			a, b := model+"-a", model+"-b"
			headers := map[string]http.Header{a: tc.later, b: tc.sooner}
			manager.RegisterExecutor(rebindModelsTestExecutor{
				provider: tc.provider,
				execute: func(ctx context.Context, auth *coreauth.Auth, _ cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
					logging.SetResponseHeaders(ctx, headers[auth.ID])
					return cliproxyexecutor.Response{Payload: []byte(auth.ID)}, nil
				},
			})
			reg := registry.GetGlobalRegistry()
			for id := range headers {
				reg.RegisterClient(id, tc.provider, []*registry.ModelInfo{{ID: model}})
				t.Cleanup(func() { reg.UnregisterClient(id) })
				if _, err := manager.Register(ctx, &coreauth.Auth{ID: id, Provider: tc.provider, Status: coreauth.StatusActive}); err != nil {
					t.Fatal(err)
				}
			}
			check := func(session, want string) {
				t.Helper()
				opts := cliproxyexecutor.Options{Headers: http.Header{"Session-Id": {session}}}
				resp, err := manager.Execute(ctx, []string{tc.provider}, cliproxyexecutor.Request{Model: model}, opts)
				if err != nil || string(resp.Payload) != want {
					t.Fatalf("session %s got %q, %v, want %q", session, resp.Payload, err, want)
				}
			}
			check("first", a)
			check("second", b)
			check("third", b)
			check("first", a)
		})
	}
}
