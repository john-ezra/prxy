package auth

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestIssue8846_RecordRefreshFailure_UnauthorizedNonForcePath(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("account_on_hold_disables_even_when_not_force_refresh", func(t *testing.T) {
		manager := NewManager(nil, &RoundRobinSelector{}, nil)
		authObj := &Auth{
			ID:             "issue8846-unauth-nonforce-hold",
			Provider:       "claude",
			Status:         StatusError,
			Unavailable:    true,
			RequiresSignIn: true,
			StatusMessage:  "unauthorized",
			LastError: &Error{
				Code:       "unauthorized",
				Message:    "unauthorized",
				HTTPStatus: http.StatusUnauthorized,
			},
			Metadata: map[string]any{
				"type":          "claude",
				"access_token":  "expired-at",
				"refresh_token": "rt-1",
				"expired":       now.Add(-time.Hour).Format(time.RFC3339),
			},
		}
		regAuth, errReg := manager.Register(ctx, authObj)
		if errReg != nil {
			t.Fatalf("Register() error = %v", errReg)
		}

		holdErr := errors.New(`token refresh failed with status 400: {"error": "invalid_grant", "error_description": "account_on_hold"}`)
		_ = manager.recordRefreshFailure(ctx, regAuth.ID, regAuth.Clone(), "expired-at", 0, false, now, holdErr)

		updated, ok := manager.GetByID(regAuth.ID)
		if !ok || updated == nil {
			t.Fatal("GetByID() returned nil")
		}
		if !updated.Disabled || updated.Status != StatusDisabled || updated.StatusMessage != claudeAccountOnHoldCode {
			t.Fatalf("state = (disabled=%v status=%q msg=%q), want disabled/account_on_hold", updated.Disabled, updated.Status, updated.StatusMessage)
		}
		if updated.RequiresSignIn {
			t.Fatal("RequiresSignIn = true, want false after account_on_hold disablement")
		}
	})

}

func TestIssue8846_ForceRefreshAll_SkipsStatusDisabled(t *testing.T) {
	ctx := context.Background()
	manager := NewManager(nil, &RoundRobinSelector{}, nil)
	executor := &countingRefreshExecutor{id: "codex"}
	manager.RegisterExecutor(executor)

	auths := []*Auth{
		{
			ID:       "issue8846-active",
			Provider: "codex",
			Status:   StatusActive,
			Metadata: map[string]any{"refresh_token": "rt-active"},
		},
		{
			ID:       "issue8846-flag-disabled",
			Provider: "codex",
			Status:   StatusActive,
			Disabled: true,
			Metadata: map[string]any{"refresh_token": "rt-flag-disabled"},
		},
		{
			ID:       "issue8846-status-disabled",
			Provider: "codex",
			Status:   StatusDisabled,
			Disabled: false,
			Metadata: map[string]any{"refresh_token": "rt-status-disabled"},
		},
	}
	for _, a := range auths {
		if _, errReg := manager.Register(ctx, a); errReg != nil {
			t.Fatalf("Register(%s) error = %v", a.ID, errReg)
		}
	}

	results := manager.ForceRefreshAll(ctx)
	if len(results) != 1 || results[0].ID != "issue8846-active" || !results[0].Success {
		t.Fatalf("ForceRefreshAll() = %+v, want only [issue8846-active] refreshed", results)
	}
	if calls := executor.refreshCalls.Load(); calls != 1 {
		t.Fatalf("executor.refreshCalls = %d, want 1", calls)
	}
}
