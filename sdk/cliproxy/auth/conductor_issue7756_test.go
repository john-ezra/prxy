package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

type issue7756HookStore struct {
	onSave func(ctx context.Context, auth *Auth)
}

func (s *issue7756HookStore) List(context.Context) ([]*Auth, error) {
	return nil, nil
}

func (s *issue7756HookStore) Save(ctx context.Context, auth *Auth) (string, error) {
	if s != nil && s.onSave != nil {
		s.onSave(ctx, auth)
	}
	if auth == nil {
		return "", nil
	}
	return auth.ID, nil
}

func (s *issue7756HookStore) Delete(context.Context, string) error {
	return nil
}

type issue7756DummyExecutor struct {
	id string
}

func (e *issue7756DummyExecutor) Identifier() string { return e.id }

func (e *issue7756DummyExecutor) Execute(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}

func (e *issue7756DummyExecutor) ExecuteStream(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	return nil, nil
}

func (e *issue7756DummyExecutor) Refresh(_ context.Context, auth *Auth) (*Auth, error) {
	return auth, nil
}

func (e *issue7756DummyExecutor) CountTokens(context.Context, *Auth, cliproxyexecutor.Request, cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{}, nil
}

func (e *issue7756DummyExecutor) HttpRequest(context.Context, *Auth, *http.Request) (*http.Response, error) {
	return nil, nil
}

func TestSelectionLoops_ExcludeStatusDisabledWithoutDisabledFlag_Issue7756(t *testing.T) {
	ctx := context.Background()
	reg := registry.GetGlobalRegistry()

	t.Run("pickNextLegacy and pickNextMixedLegacy ignore StatusDisabled for error classification", func(t *testing.T) {
		manager := NewManager(nil, &RoundRobinSelector{}, nil)
		provider := "issue7756-legacy-provider"
		model := "issue7756-legacy-model"
		manager.RegisterExecutor(&issue7756DummyExecutor{id: provider})

		disabledID := "issue7756-legacy-status-disabled"
		coolingID := "issue7756-legacy-cooling"
		reg.RegisterClient(disabledID, provider, []*registry.ModelInfo{{ID: model}})
		reg.RegisterClient(coolingID, provider, []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() {
			reg.UnregisterClient(disabledID)
			reg.UnregisterClient(coolingID)
		})

		if _, errReg := manager.Register(ctx, &Auth{
			ID:       disabledID,
			Provider: provider,
			Disabled: false,
			Status:   StatusDisabled,
		}); errReg != nil {
			t.Fatalf("Register disabled auth error = %v", errReg)
		}

		// With only a StatusDisabled (Disabled: false) auth, both legacy pickers must return auth_not_found.
		if _, _, errPick := manager.pickNextLegacy(ctx, provider, model, cliproxyexecutor.Options{}, nil); !isAuthNotFoundError(errPick) {
			t.Fatalf("pickNextLegacy with only StatusDisabled auth = %v, want auth_not_found", errPick)
		}
		if _, _, _, errPick := manager.pickNextMixedLegacy(ctx, []string{provider}, model, cliproxyexecutor.Options{}, nil); !isAuthNotFoundError(errPick) {
			t.Fatalf("pickNextMixedLegacy with only StatusDisabled auth = %v, want auth_not_found", errPick)
		}

		// Pair with a cooling-down active auth: both legacy pickers must return *modelCooldownError (not downgraded to generic auth_unavailable).
		recoverAt := time.Now().Add(10 * time.Minute)
		if _, errReg := manager.Register(ctx, &Auth{
			ID:       coolingID,
			Provider: provider,
			Status:   StatusActive,
			ModelStates: map[string]*ModelState{
				model: {
					Status:         StatusError,
					Unavailable:    true,
					NextRetryAfter: recoverAt,
					Quota: QuotaState{
						Exceeded:      true,
						Reason:        "quota",
						NextRecoverAt: recoverAt,
					},
				},
			},
		}); errReg != nil {
			t.Fatalf("Register cooling auth error = %v", errReg)
		}

		_, _, errSingle := manager.pickNextLegacy(ctx, provider, model, cliproxyexecutor.Options{}, nil)
		var singleCooldown *modelCooldownError
		if !errors.As(errSingle, &singleCooldown) {
			t.Fatalf("pickNextLegacy error = %T (%v), want *modelCooldownError", errSingle, errSingle)
		}

		_, _, _, errMixed := manager.pickNextMixedLegacy(ctx, []string{provider}, model, cliproxyexecutor.Options{}, nil)
		var mixedCooldown *modelCooldownError
		if !errors.As(errMixed, &mixedCooldown) {
			t.Fatalf("pickNextMixedLegacy error = %T (%v), want *modelCooldownError", errMixed, errMixed)
		}
	})

	t.Run("pickNext and pickNextMixed skip StatusDisabled when checking fast-path bailout", func(t *testing.T) {
		rr := &RoundRobinSelector{}
		manager := NewManager(nil, rr, nil)
		provider := "issue7756-fastpath-provider"
		otherProvider := "issue7756-fastpath-other"
		model := "issue7756-fastpath-model"
		manager.RegisterExecutor(&issue7756DummyExecutor{id: provider})
		manager.RegisterExecutor(&issue7756DummyExecutor{id: otherProvider})

		activeID := "issue7756-fastpath-active"
		disabledID := "issue7756-fastpath-status-disabled"
		reg.RegisterClient(activeID, provider, []*registry.ModelInfo{{ID: model}})
		reg.RegisterClient(disabledID, provider, []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() {
			reg.UnregisterClient(activeID)
			reg.UnregisterClient(disabledID)
		})

		if _, errReg := manager.Register(ctx, &Auth{
			ID:       activeID,
			Provider: provider,
			Status:   StatusActive,
		}); errReg != nil {
			t.Fatalf("Register active auth error = %v", errReg)
		}

		disabledAuth := &Auth{
			ID:       disabledID,
			Provider: provider,
			Disabled: false,
			Status:   StatusDisabled,
		}
		// Give the StatusDisabled auth a per-auth alias so routeAwareSelectionRequired
		// returns true if pickNext/pickNextMixed fail to skip it.
		SetOAuthModelAliasesAttribute(disabledAuth, []internalconfig.OAuthModelAlias{
			{Name: "issue7756-upstream-only", Alias: model},
		})
		if _, errReg := manager.Register(ctx, disabledAuth); errReg != nil {
			t.Fatalf("Register disabled auth error = %v", errReg)
		}
		manager.RefreshSchedulerAll()

		selectedSingle, _, errSingle := manager.pickNext(ctx, provider, model, cliproxyexecutor.Options{}, nil)
		if errSingle != nil || selectedSingle == nil || selectedSingle.ID != activeID {
			t.Fatalf("pickNext = (%v, %v), want auth %q", selectedSingle, errSingle, activeID)
		}
		rr.mu.Lock()
		singleFallbackCalls := len(rr.lastPicked)
		rr.mu.Unlock()
		if singleFallbackCalls != 0 {
			t.Fatalf("pickNext unexpectedly fell back to pickNextLegacy due to StatusDisabled auth (rr.lastPicked=%d)", singleFallbackCalls)
		}

		selectedMixed, _, _, errMixed := manager.pickNextMixed(ctx, []string{provider, otherProvider}, model, cliproxyexecutor.Options{}, nil)
		if errMixed != nil || selectedMixed == nil || selectedMixed.ID != activeID {
			t.Fatalf("pickNextMixed = (%v, %v), want auth %q", selectedMixed, errMixed, activeID)
		}
		rr.mu.Lock()
		mixedFallbackCalls := len(rr.lastPicked)
		rr.mu.Unlock()
		if mixedFallbackCalls != 0 {
			t.Fatalf("pickNextMixed unexpectedly fell back to pickNextMixedLegacy due to StatusDisabled auth (rr.lastPicked=%d)", mixedFallbackCalls)
		}
	})

	t.Run("HasAlternativeTargetForModel, earliestPoolCooldownForModelAt, and warnLogAuthUnavailable exclude StatusDisabled", func(t *testing.T) {
		hook := setupTestLoggerHook(t)
		manager := NewManager(nil, &RoundRobinSelector{}, nil)
		provider := "issue7756-inspect-provider"
		model := "issue7756-inspect-model"
		manager.RegisterExecutor(&issue7756DummyExecutor{id: provider})

		excludedID := "issue7756-inspect-excluded"
		disabledID := "issue7756-inspect-status-disabled"
		reg.RegisterClient(excludedID, provider, []*registry.ModelInfo{{ID: model}})
		reg.RegisterClient(disabledID, provider, []*registry.ModelInfo{{ID: model}})
		t.Cleanup(func() {
			reg.UnregisterClient(excludedID)
			reg.UnregisterClient(disabledID)
		})

		now := time.Now()
		recoverAt := now.Add(5 * time.Minute)
		if _, errReg := manager.Register(ctx, &Auth{
			ID:       excludedID,
			Provider: provider,
			Status:   StatusActive,
			ModelStates: map[string]*ModelState{
				model: {
					Status:         StatusError,
					Unavailable:    true,
					NextRetryAfter: recoverAt,
					Quota: QuotaState{
						Exceeded:      true,
						Reason:        "quota",
						NextRecoverAt: recoverAt,
					},
				},
			},
		}); errReg != nil {
			t.Fatalf("Register cooling auth error = %v", errReg)
		}

		if _, errReg := manager.Register(ctx, &Auth{
			ID:             disabledID,
			Provider:       provider,
			Disabled:       false,
			Status:         StatusDisabled,
			Unavailable:    true,
			NextRetryAfter: now.Add(time.Minute),
		}); errReg != nil {
			t.Fatalf("Register disabled auth error = %v", errReg)
		}

		if manager.HasAlternativeTargetForModel(ctx, []string{provider}, model, cliproxyexecutor.Options{}, excludedID) {
			t.Fatal("HasAlternativeTargetForModel = true, want false when only alternative is StatusDisabled")
		}

		earliest, hasUnblocked, okCooldown := manager.earliestPoolCooldownForModelAt(ctx, []string{provider}, model, cliproxyexecutor.Options{}, now)
		if !okCooldown || hasUnblocked || !earliest.Equal(recoverAt) {
			t.Fatalf("earliestPoolCooldownForModelAt = (%v, %v, %v), want (%v, false, true)", earliest, hasUnblocked, okCooldown, recoverAt)
		}

		manager.warnLogAuthUnavailable(ctx, []string{provider}, model, cliproxyexecutor.Options{}, nil, &Error{Code: "auth_unavailable"})
		foundWarn := false
		for _, entry := range hook.AllEntries() {
			if entry.Level == log.WarnLevel && strings.Contains(entry.Message, model) {
				foundWarn = true
				if !strings.Contains(entry.Message, "1 of 1 candidate(s)") {
					t.Fatalf("warnLogAuthUnavailable counted StatusDisabled auth as candidate: %q", entry.Message)
				}
			}
		}
		if !foundWarn {
			t.Fatalf("expected warnLogAuthUnavailable log entry for model %q, got %#v", model, hook.AllEntries())
		}
	})
}
