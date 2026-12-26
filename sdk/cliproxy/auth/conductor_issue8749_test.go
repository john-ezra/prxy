package auth

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type mutatingManagerOwnedStore struct {
	blockingEnrichingAuthStore
}

func (s *mutatingManagerOwnedStore) Save(ctx context.Context, auth *Auth) (string, error) {
	path, err := s.blockingEnrichingAuthStore.Save(ctx, auth)
	// Simulate a misbehaving store attempting to overwrite manager-owned fields.
	auth.RequiresSignIn = true
	auth.RejectedRefreshToken = "store-forged-rt"
	auth.RejectedAccessToken = "store-forged-at"
	auth.RefreshError = &Error{Code: "store_forged", Message: "forged"}
	auth.CredentialVersion += 99
	auth.Generation += 99
	auth.InferenceVerified = true
	auth.RenewalVerified = true
	return path, err
}

func TestPersistMetadataEntry_PreservesAllSkippedManagerOwnedFields(t *testing.T) {
	ctx := context.Background()
	store := &blockingEnrichingAuthStore{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	manager := NewManager(store, nil, nil)

	base, err := manager.Register(WithSkipPersist(ctx), &Auth{
		ID:       "codex-issue-8749",
		Provider: "codex",
		Status:   StatusActive,
		Metadata: map[string]any{
			"access_token":  "at-1",
			"refresh_token": "rt-1",
		},
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	done := make(chan bool, 1)
	go func() {
		persisted, _ := manager.PersistMetadataEntry(
			ctx,
			base.ID,
			base.RegistrationEpoch,
			"custom_hint",
			"hint-val",
			nil,
		)
		done <- persisted
	}()

	<-store.entered

	eventAt := time.Now().UTC().Truncate(time.Second)
	adoptedAt := eventAt.Add(-time.Hour)
	inferAt := eventAt.Add(-5 * time.Minute)
	renewAt := eventAt.Add(-2 * time.Minute)

	manager.mu.Lock()
	live := manager.auths[base.ID]
	live.CredentialVersion = base.CredentialVersion + 2
	live.Generation = base.Generation + 3
	live.RejectedAccessToken = "at-1"
	live.RejectedSIWCAccessToken = "siwc-at-1"
	live.RejectedRefreshToken = "rt-1"
	live.RejectedSIWCRefreshToken = "siwc-rt-1"
	live.RenewalWarnedRefreshToken = "rt-1|siwc-rt-1"
	live.RequiresSignIn = true
	live.RefreshError = &Error{Code: "invalid_grant", Message: "revoked", HTTPStatus: http.StatusUnauthorized}
	live.RenewalEventAt = eventAt
	live.AdoptedAt = adoptedAt
	live.InferenceVerified = true
	live.LastInferenceVerifiedAt = inferAt
	live.RenewalVerified = true
	live.LastRenewalVerifiedAt = renewAt
	manager.mu.Unlock()

	close(store.release)
	if !<-done {
		t.Fatal("expected PersistMetadataEntry to persist")
	}

	got, ok := manager.GetByID(base.ID)
	if !ok {
		t.Fatal("missing auth after PersistMetadataEntry")
	}
	if got.Metadata["custom_hint"] != "hint-val" {
		t.Fatalf("Metadata[custom_hint] = %v, want hint-val", got.Metadata["custom_hint"])
	}
	if got.CredentialVersion != base.CredentialVersion+2 {
		t.Fatalf("CredentialVersion = %d, want %d", got.CredentialVersion, base.CredentialVersion+2)
	}
	if got.Generation != base.Generation+3 {
		t.Fatalf("Generation = %d, want %d", got.Generation, base.Generation+3)
	}
	if got.RejectedAccessToken != "at-1" || got.RejectedSIWCAccessToken != "siwc-at-1" {
		t.Fatalf("rejected access tokens = (%q, %q), want (at-1, siwc-at-1)", got.RejectedAccessToken, got.RejectedSIWCAccessToken)
	}
	if got.RejectedRefreshToken != "rt-1" || got.RejectedSIWCRefreshToken != "siwc-rt-1" || got.RenewalWarnedRefreshToken != "rt-1|siwc-rt-1" {
		t.Fatalf("rejected refresh tokens = (%q, %q, %q)", got.RejectedRefreshToken, got.RejectedSIWCRefreshToken, got.RenewalWarnedRefreshToken)
	}
	if !got.RequiresSignIn {
		t.Fatal("RequiresSignIn = false, want true")
	}
	if got.RefreshError == nil || got.RefreshError.Code != "invalid_grant" {
		t.Fatalf("RefreshError = %+v, want invalid_grant", got.RefreshError)
	}
	if !got.RenewalEventAt.Equal(eventAt) || !got.AdoptedAt.Equal(adoptedAt) {
		t.Fatalf("timestamps = (RenewalEventAt=%v, AdoptedAt=%v), want (%v, %v)", got.RenewalEventAt, got.AdoptedAt, eventAt, adoptedAt)
	}
	if !got.InferenceVerified || !got.LastInferenceVerifiedAt.Equal(inferAt) {
		t.Fatalf("inference verified = (%v, %v), want (true, %v)", got.InferenceVerified, got.LastInferenceVerifiedAt, inferAt)
	}
	if !got.RenewalVerified || !got.LastRenewalVerifiedAt.Equal(renewAt) {
		t.Fatalf("renewal verified = (%v, %v), want (true, %v)", got.RenewalVerified, got.LastRenewalVerifiedAt, renewAt)
	}
}
