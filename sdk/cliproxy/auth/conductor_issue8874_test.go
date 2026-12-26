package auth

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

func TestReconcileRegistryModelStates_PreservesCredentialLevelLockout_Issue8874(t *testing.T) {
	ctx := context.Background()
	reg := registry.GetGlobalRegistry()

	t.Run("credential_quota preserved when dropped model pruned", func(t *testing.T) {
		manager := NewManager(nil, nil, nil)
		authID := "issue8874-reconcile-credential-quota"
		droppedModel := "issue8874-dropped-quota"
		keptModel := "issue8874-kept-quota"

		reg.RegisterClient(authID, "claude", []*registry.ModelInfo{
			{ID: droppedModel},
			{ID: keptModel},
		})
		t.Cleanup(func() { reg.UnregisterClient(authID) })

		if _, errReg := manager.Register(ctx, &Auth{
			ID:       authID,
			Provider: "claude",
			Status:   StatusActive,
		}); errReg != nil {
			t.Fatalf("Register error = %v", errReg)
		}

		retryAfter := 30 * time.Minute
		manager.MarkResult(ctx, Result{
			AuthID:          authID,
			Provider:        "claude",
			Model:           droppedModel,
			Success:         false,
			CredentialScope: true,
			RetryAfter:      &retryAfter,
			Error: &Error{
				HTTPStatus: http.StatusTooManyRequests,
				Code:       "rate_limit_exceeded",
				Message:    "credential quota exceeded",
			},
		})

		before, okBefore := manager.GetByID(authID)
		if !okBefore || before == nil {
			t.Fatal("auth missing after MarkResult")
		}
		now := time.Now()
		if !before.Unavailable || before.Status != StatusError || before.LastError == nil || !before.Quota.Exceeded || before.Quota.Reason != "credential_quota" || !before.Quota.NextRecoverAt.After(now) {
			t.Fatalf("unexpected precondition before reconcile: unavailable=%v status=%q err=%+v quota=%+v",
				before.Unavailable, before.Status, before.LastError, before.Quota)
		}

		reg.RegisterClient(authID, "claude", []*registry.ModelInfo{{ID: keptModel}})
		manager.ReconcileRegistryModelStates(ctx, authID)

		after, okAfter := manager.GetByID(authID)
		if !okAfter || after == nil {
			t.Fatal("auth missing after ReconcileRegistryModelStates")
		}
		if !after.Unavailable || !after.Quota.Exceeded || after.Quota.Reason != "credential_quota" {
			t.Fatalf("expected active credential_quota to remain unavailable: unavailable=%v quota=%+v", after.Unavailable, after.Quota)
		}
		if after.Status != StatusError {
			t.Fatalf("auth.Status = %q, want %q while credential_quota is active", after.Status, StatusError)
		}
		if after.LastError == nil {
			t.Fatal("auth.LastError = nil, want preserved quota error")
		}
		if after.StatusMessage == "" {
			t.Fatal("auth.StatusMessage is empty, want preserved quota status message")
		}
	})

	t.Run("ErrorCodeForceCooldown preserved when dropped model pruned", func(t *testing.T) {
		t.Run("seeded via registry reconcile", func(t *testing.T) {
			manager := NewManager(nil, nil, nil)
			authID := "issue8874-reconcile-force-seeded"
			droppedModel := "issue8874-dropped-force-seeded"
			keptModel := "issue8874-kept-force-seeded"

			reg.RegisterClient(authID, "codex", []*registry.ModelInfo{{ID: keptModel}})
			t.Cleanup(func() { reg.UnregisterClient(authID) })

			future := time.Now().Add(30 * time.Minute)
			auth := &Auth{
				ID:                  authID,
				Provider:            "codex",
				Status:              StatusError,
				StatusMessage:       "forced cooldown",
				Unavailable:         true,
				NextRetryAfter:      future,
				forceCooldownSeeded: true,
				forceCooldownUntil:  future,
				LastError: &Error{
					Code:       ErrorCodeForceCooldown,
					Message:    "forced cooldown",
					HTTPStatus: http.StatusTooManyRequests,
				},
				ModelStates: map[string]*ModelState{
					droppedModel: {Status: StatusActive},
				},
			}
			if _, errReg := manager.Register(ctx, auth); errReg != nil {
				t.Fatalf("Register error = %v", errReg)
			}

			manager.ReconcileRegistryModelStates(ctx, authID)

			after, okAfter := manager.GetByID(authID)
			if !okAfter || after == nil {
				t.Fatal("auth missing after ReconcileRegistryModelStates")
			}
			now := time.Now()
			if !after.Unavailable || !effectiveAuthForceUntil(after).After(now) {
				t.Fatalf("expected active force cooldown preserved: unavailable=%v forceUntil=%v",
					after.Unavailable, effectiveAuthForceUntil(after))
			}
			if after.Status != StatusError {
				t.Fatalf("auth.Status = %q, want %q", after.Status, StatusError)
			}
			if after.LastError == nil || after.LastError.Code != ErrorCodeForceCooldown {
				t.Fatalf("auth.LastError = %+v, want preserved %q", after.LastError, ErrorCodeForceCooldown)
			}
			if after.StatusMessage != "forced cooldown" {
				t.Fatalf("auth.StatusMessage = %q, want %q", after.StatusMessage, "forced cooldown")
			}
		})

		t.Run("unseeded direct reconcileAggregatedAuthState", func(t *testing.T) {
			now := time.Now()
			future := now.Add(30 * time.Minute)
			auth := &Auth{
				ID:             "issue8874-reconcile-force-unseeded",
				Provider:       "codex",
				Status:         StatusError,
				StatusMessage:  "forced cooldown",
				Unavailable:    true,
				NextRetryAfter: future,
				LastError: &Error{
					Code:       ErrorCodeForceCooldown,
					Message:    "forced cooldown",
					HTTPStatus: http.StatusTooManyRequests,
				},
			}

			reconcileAggregatedAuthState(auth, now)

			if !auth.Unavailable || !effectiveAuthForceUntil(auth).After(now) {
				t.Fatalf("expected unseeded force cooldown preserved: unavailable=%v forceUntil=%v",
					auth.Unavailable, effectiveAuthForceUntil(auth))
			}
			if auth.Status != StatusError {
				t.Fatalf("auth.Status = %q, want %q", auth.Status, StatusError)
			}
			if auth.LastError == nil || auth.LastError.Code != ErrorCodeForceCooldown {
				t.Fatalf("auth.LastError = %+v, want preserved %q", auth.LastError, ErrorCodeForceCooldown)
			}
			if auth.StatusMessage != "forced cooldown" {
				t.Fatalf("auth.StatusMessage = %q, want %q", auth.StatusMessage, "forced cooldown")
			}
		})
	})

}
