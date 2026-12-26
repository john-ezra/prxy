package auth

import (
	"net/http"
	"testing"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	cliproxysession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestHomeImplicitSessionWithoutLCPIsCallerScoped(t *testing.T) {
	m := NewManager(nil, nil, nil)
	resolve := func(caller, payload string) string {
		return m.resolveHomeDispatchSession(cliproxyexecutor.Options{OriginalRequest: []byte(payload), Metadata: map[string]any{cliproxyexecutor.CallerScopeMetadataKey: caller}}).sessionID
	}
	const first = `{"messages":[{"role":"user","content":"first"}]}`
	const second = `{"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"reply"},{"role":"user","content":"second"}]}`
	id := resolve("caller-a", first)
	if id == "" || resolve("caller-a", second) != id || resolve("caller-b", second) == id {
		t.Fatal("Home did not retain the no-LCP implicit session within the caller boundary")
	}
}

func TestHomeLCPRequiresConcreteProviderAndSameCaller(t *testing.T) {
	selector := NewSessionAffinitySelector(&RoundRobinSelector{})
	defer selector.Stop()
	manager := NewManager(nil, selector, nil)
	model := "claude-sonnet-4-6"
	payload := []byte(`{"messages":[{"role":"user","content":"first"},{"role":"assistant","content":"answer"},{"role":"user","content":"second"}]}`)
	opts := func(caller string) cliproxyexecutor.Options {
		return cliproxyexecutor.Options{
			SourceFormat:    sdktranslator.FormatClaude,
			OriginalRequest: payload,
			Metadata:        map[string]any{cliproxyexecutor.CallerScopeMetadataKey: caller, cliproxyexecutor.RequestedModelMetadataKey: model},
		}
	}
	routed := withHomeAffinityProvider(opts("caller-a"), []string{"antigravity"})
	first := manager.resolveHomeDispatchSession(routed)
	if first.sessionID == "" {
		t.Fatal("trusted Claude-to-Antigravity route did not produce an LCP session")
	}
	selector.OnResult(Result{AuthID: "ag-a", Provider: "antigravity", Model: model, Options: routed, Success: true})
	if same := manager.resolveHomeDispatchSession(withHomeAffinityProvider(opts("caller-a"), []string{"antigravity"})); same.sessionID != first.sessionID || same.matchedLCPAuthID != "ag-a" {
		t.Fatalf("trusted same-caller route did not reuse its binding: %+v", same)
	}
	if unknown := manager.resolveHomeDispatchSession(opts("caller-a")); unknown.sessionID == "" || unknown.sessionID == first.sessionID || isRealHomeBoundAuthID(unknown.matchedLCPAuthID) {
		t.Fatalf("unverified provider should get an isolated pending Home route: %+v", unknown)
	}
	for _, o := range []cliproxyexecutor.Options{
		withHomeAffinityProvider(opts("caller-a"), []string{"claude"}),
		withHomeAffinityProvider(opts("caller-b"), []string{"antigravity"}),
	} {
		if isolated := manager.resolveHomeDispatchSession(o); isolated.sessionID == "" || isolated.sessionID == first.sessionID || isolated.matchedLCPAuthID == "ag-a" {
			t.Fatalf("another provider or caller inherited the AG session: %+v", isolated)
		}
	}
}

func TestReleaseVerifiedAliasDoesNotCrossCallerScope(t *testing.T) {
	s := NewSessionAffinitySelector(&RoundRobinSelector{})
	defer s.Stop()
	const id, alias, provider = "session:release-scope-cascade", "header:release-scope-alias", "antigravity"
	keyA := sessionAffinityCacheKey(provider, id, "model-1", "caller-a")
	keyAlias := sessionAffinityCacheKey(provider, alias, "model-1", "caller-a")
	keyOtherModel := sessionAffinityCacheKey(provider, id, "model-2", "caller-a")
	keyOtherCaller := sessionAffinityCacheKey(provider, id, "model-2", "caller-b")
	s.cache.setSessionAliasesPreserveForeignOwners("account-a", provider, id, keyA, false, []string{keyA}, []sessionAliasCandidate{{sessionID: alias, cacheKey: keyAlias, verifiedSameSession: true}}, "caller-a")
	s.cache.setSessionAliasesPreserveForeignOwners("account-a", provider, id, keyOtherModel, false, []string{keyOtherModel}, nil, "caller-a")
	s.cache.setSessionAliasesPreserveForeignOwners("account-b", provider, id, keyOtherCaller, false, []string{keyOtherCaller}, nil, "caller-b")
	epoch := s.cache.InvalidationEpoch()
	if got := s.InvalidateSession(alias); got.CacheRemoved != 2 {
		t.Fatalf("release of verified alias removed %d groups, want both models for caller-a", got.CacheRemoved)
	}
	if got, ok := s.cache.Get(keyOtherCaller); !ok || got != "account-b" {
		t.Fatal("alias release crossed caller scopes")
	}
	if prev, _, found := s.cache.releasedSessionHistory([]string{provider}, []string{id}, "caller-a"); !found || prev != "account-a" {
		t.Fatalf("released history = %q, %t", prev, found)
	}
	if _, _, found := s.cache.releasedSessionHistory([]string{provider}, []string{id}, "caller-b"); found {
		t.Fatal("released history crossed caller scopes")
	}
	if s.cache.setSessionAliasesPreserveForeignOwnersIfEpoch("account-a", provider, id, keyOtherModel, false, []string{keyOtherModel}, nil, nil, epoch, []string{id}, "caller-a") {
		t.Fatal("in-flight canonical bind resurrected the released alias group")
	}
	if !s.cache.setSessionAliasesPreserveForeignOwnersIfEpoch("account-b", provider, id, keyOtherCaller, false, []string{keyOtherCaller}, nil, nil, epoch, []string{id}, "caller-b") {
		t.Fatal("the release watermark blocked another caller's canonical bind")
	}
}

func TestSessionAffinityOnResultMarksCrossAccountForNonEmptyCallerScope(t *testing.T) {
	t.Run("marks cross-provider peer group in same callerScope without crossing tenants", func(t *testing.T) {
		selector := NewSessionAffinitySelector(&RoundRobinSelector{})
		defer selector.Stop()

		const (
			callerA     = "caller-auth-key-a"
			callerB     = "caller-auth-key-b"
			modelClaude = "claude-sonnet-4-6"
			modelAG     = "gemini-3-flash"
		)
		headers := http.Header{"X-Session-Id": {"scope-xa-cross-provider"}}
		primaryID, _, _ := extractExplicitSessionIDsWithAliases(headers, nil, nil)
		primaryID = cliproxysession.BoundSessionIdentity(primaryID)
		if primaryID == "" {
			t.Fatal("expected non-empty bound primary session ID")
		}

		// Seed callerA's session across two providers (claude + antigravity).
		keyAClaude := sessionAffinityCacheKey("claude", primaryID, modelClaude, callerA)
		keyAAG := sessionAffinityCacheKey("antigravity", primaryID, modelAG, callerA)
		selector.cache.setSessionAliasesPreserveForeignOwners("claude-auth-1", "claude", primaryID, keyAClaude, false, []string{keyAClaude}, nil, callerA)
		selector.cache.setSessionAliasesPreserveForeignOwners("ag-auth-2", "antigravity", primaryID, keyAAG, false, []string{keyAAG}, nil, callerA)

		// Seed identical session ID for callerB and unscoped "" to verify tenant isolation.
		keyBClaude := sessionAffinityCacheKey("claude", primaryID, modelClaude, callerB)
		keyUnscopedClaude := sessionAffinityCacheKey("claude", primaryID, modelClaude, "")
		selector.cache.setSessionAliasesPreserveForeignOwners("claude-auth-1", "claude", primaryID, keyBClaude, false, []string{keyBClaude}, nil, callerB)
		selector.cache.setSessionAliasesPreserveForeignOwners("claude-auth-1", "claude", primaryID, keyUnscopedClaude, false, []string{keyUnscopedClaude}, nil, "")

		selector.OnResult(Result{
			AuthID:   "ag-auth-2",
			Provider: "antigravity",
			Model:    modelAG,
			Success:  true,
			Options: cliproxyexecutor.Options{
				Headers: headers,
				Metadata: map[string]any{
					cliproxyexecutor.CallerScopeMetadataKey:          callerA,
					cliproxyexecutor.CrossAccountFailoverMetadataKey: true,
				},
			},
		})

		if _, _, _, xaAClaude, ok := selector.cache.PeekWithBinding(keyAClaude); !ok || !xaAClaude {
			t.Fatalf("callerA cross-provider peer = (xa=%v, ok=%v), want (true, true)", xaAClaude, ok)
		}
		if _, _, _, xaAAG, ok := selector.cache.PeekWithBinding(keyAAG); !ok || !xaAAG {
			t.Fatalf("callerA antigravity binding = (xa=%v, ok=%v), want (true, true)", xaAAG, ok)
		}
		if _, _, _, xaB, ok := selector.cache.PeekWithBinding(keyBClaude); !ok || xaB {
			t.Fatalf("callerB isolated binding = (xa=%v, ok=%v), want (false, true)", xaB, ok)
		}
		if _, _, _, xaUnscoped, ok := selector.cache.PeekWithBinding(keyUnscopedClaude); !ok || xaUnscoped {
			t.Fatalf("unscoped isolated binding = (xa=%v, ok=%v), want (false, true)", xaUnscoped, ok)
		}
	})

	t.Run("marks primary session peer when fallbackKey is touched in non-empty callerScope", func(t *testing.T) {
		selector := NewSessionAffinitySelector(&RoundRobinSelector{})
		defer selector.Stop()

		const (
			callerA = "caller-auth-key-fallback"
			callerB = "caller-auth-key-other"
			model1  = "gemini-3-flash"
			model2  = "claude-sonnet-4-6"
		)
		payload := []byte(`{"prompt_cache_key":"pck-scope-rot-2","conversation":"conv-scope-1"}`)
		primaryID, fallbackID, _ := extractExplicitSessionIDsWithAliases(nil, payload, nil)
		primaryID = cliproxysession.BoundSessionIdentity(primaryID)
		fallbackID = cliproxysession.BoundSessionIdentity(fallbackID)
		if primaryID == "" || fallbackID == "" {
			t.Fatalf("expected non-empty primary=%q and fallback=%q", primaryID, fallbackID)
		}

		// Model 1 has only the fallback conversation binding; Model 2 has primaryID bound independently.
		fallbackKeyM1 := sessionAffinityCacheKey("antigravity", fallbackID, model1, callerA)
		primaryKeyM2 := sessionAffinityCacheKey("antigravity", primaryID, model2, callerA)
		otherCallerKey := sessionAffinityCacheKey("antigravity", primaryID, model2, callerB)
		selector.cache.setSessionAliasesPreserveForeignOwners("ag-auth-2", "antigravity", fallbackID, fallbackKeyM1, false, []string{fallbackKeyM1}, nil, callerA)
		selector.cache.setSessionAliasesPreserveForeignOwners("ag-auth-2", "antigravity", primaryID, primaryKeyM2, false, []string{primaryKeyM2}, nil, callerA)
		selector.cache.setSessionAliasesPreserveForeignOwners("ag-auth-2", "antigravity", primaryID, otherCallerKey, false, []string{otherCallerKey}, nil, callerB)

		selector.OnResult(Result{
			AuthID:   "ag-auth-2",
			Provider: "antigravity",
			Model:    model1,
			Success:  true,
			Options: cliproxyexecutor.Options{
				OriginalRequest: payload,
				Metadata: map[string]any{
					cliproxyexecutor.CallerScopeMetadataKey:          callerA,
					cliproxyexecutor.CrossAccountFailoverMetadataKey: true,
				},
			},
		})

		if _, _, _, xaPrimaryM2, ok := selector.cache.PeekWithBinding(primaryKeyM2); !ok || !xaPrimaryM2 {
			t.Fatalf("callerA primary sibling binding = (xa=%v, ok=%v), want (true, true)", xaPrimaryM2, ok)
		}
		if _, _, _, xaOther, ok := selector.cache.PeekWithBinding(otherCallerKey); !ok || xaOther {
			t.Fatalf("callerB isolated binding = (xa=%v, ok=%v), want (false, true)", xaOther, ok)
		}
	})

	t.Run("preserves protected per-model rebind-never peer on different credential in non-empty callerScope", func(t *testing.T) {
		const protectedModel = "claude-opus-4-6"
		selector := NewSessionAffinitySelectorWithConfig(SessionAffinityConfig{
			Fallback:       &RoundRobinSelector{},
			RebindOnModels: []string{protectedModel},
		})
		defer selector.Stop()

		const (
			callerA = "caller-protected-scope"
			modelAG = "gemini-3-flash"
		)
		headers := http.Header{"X-Session-Id": {"scope-xa-protected"}}
		primaryID, _, _ := extractExplicitSessionIDsWithAliases(headers, nil, nil)
		primaryID = cliproxysession.BoundSessionIdentity(primaryID)

		keyProtected := sessionAffinityCacheKey("claude", primaryID, protectedModel, callerA)
		keyAG := sessionAffinityCacheKey("antigravity", primaryID, modelAG, callerA)
		selector.cache.setSessionAliasesPreserveForeignOwners("claude-auth-1", "claude", primaryID, keyProtected, false, []string{keyProtected}, nil, callerA)
		selector.cache.setSessionAliasesPreserveForeignOwners("ag-auth-2", "antigravity", primaryID, keyAG, false, []string{keyAG}, nil, callerA)

		selector.OnResult(Result{
			AuthID:   "ag-auth-2",
			Provider: "antigravity",
			Model:    modelAG,
			Success:  true,
			Options: cliproxyexecutor.Options{
				Headers: headers,
				Metadata: map[string]any{
					cliproxyexecutor.CallerScopeMetadataKey:          callerA,
					cliproxyexecutor.CrossAccountFailoverMetadataKey: true,
				},
			},
		})

		if _, _, _, xaProtected, ok := selector.cache.PeekWithBinding(keyProtected); !ok || xaProtected {
			t.Fatalf("protected per-model binding = (xa=%v, ok=%v), want (false, true)", xaProtected, ok)
		}
	})
}
