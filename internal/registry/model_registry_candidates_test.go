package registry

import (
	"sync"
	"testing"
)

func newIsolatedTestRegistry() *ModelRegistry {
	return &ModelRegistry{
		models:                make(map[string]*ModelRegistration),
		clientModels:          make(map[string][]string),
		clientModelInfos:      make(map[string]map[string]*ModelInfo),
		clientModelCandidates: make(map[string]clientModelCandidateEntry),
		clientProviders:       make(map[string]string),
		clientEpochs:          make(map[string]uint64),
		clientGenerations:     make(map[string]uint64),
		availableModelsCache:  make(map[string]availableModelsCacheEntry),
		webSearchClientCounts: make(map[string]int),
		mutex:                 &sync.RWMutex{},
	}
}

func TestRegisterClientIfEpochCurrentWithCandidates(t *testing.T) {
	reg := newIsolatedTestRegistry()
	const (
		clientID = "wb-auth-1"
		provider = "workbuddy"
	)

	// Stale epoch or rejected publish fence must leave registry and candidates untouched.
	if ok := reg.RegisterClientIfEpochCurrentWithCandidates(clientID, provider, 99,
		[]*ModelInfo{{ID: "m-keep"}}, []*ModelInfo{{ID: "m-keep"}, {ID: "m-excluded"}}, func() bool { return true }); ok {
		t.Fatal("RegisterClientIfEpochCurrentWithCandidates succeeded with stale epoch")
	}
	if ok := reg.RegisterClientIfEpochCurrentWithCandidates(clientID, provider, 0,
		[]*ModelInfo{{ID: "m-keep"}}, []*ModelInfo{{ID: "m-keep"}, {ID: "m-excluded"}}, func() bool { return false }); ok {
		t.Fatal("RegisterClientIfEpochCurrentWithCandidates succeeded despite publish returning false")
	}
	if got := reg.GetModelCandidatesByProvider(provider); len(got) != 0 {
		t.Fatalf("unexpected candidates after rejected registration: %+v", got)
	}

	// Empty routable models with non-empty candidates (wildcard exclusion) must advance epoch and retain candidates.
	if ok := reg.RegisterClientIfEpochCurrentWithCandidates(clientID, provider, 0,
		nil, []*ModelInfo{{ID: "m-excluded"}, {ID: "m-keep"}}, func() bool { return true }); !ok {
		t.Fatal("RegisterClientIfEpochCurrentWithCandidates(wildcard) failed")
	}
	ep1 := reg.ClientRegistrationEpoch(clientID)
	if ep1 == 0 {
		t.Fatal("expected epoch to advance on empty-model candidate registration")
	}
	if routed := reg.GetModelsForClient(clientID); len(routed) != 0 {
		t.Fatalf("expected 0 routable models, got %+v", routed)
	}
	got := reg.GetModelCandidatesByProvider(provider)
	if len(got) != 2 || got[0].ID != "m-excluded" || got[1].ID != "m-keep" {
		t.Fatalf("candidates = %+v, want [m-excluded m-keep]", got)
	}

	// RegisterClientIfEpochCurrent (without candidates) clears previously stored candidates.
	if ok := reg.RegisterClientIfEpochCurrent(clientID, provider, ep1, []*ModelInfo{{ID: "m-keep"}}, func() bool { return true }); !ok {
		t.Fatal("RegisterClientIfEpochCurrent failed")
	}
	if cleared := reg.GetModelCandidatesByProvider(provider); len(cleared) != 0 {
		t.Fatalf("expected candidates cleared by RegisterClientIfEpochCurrent, got %+v", cleared)
	}

	// Re-record candidates and verify UnregisterClientIfEpochCurrent clears them.
	ep2 := reg.ClientRegistrationEpoch(clientID)
	if ok := reg.RegisterClientIfEpochCurrentWithCandidates(clientID, provider, ep2,
		nil, []*ModelInfo{{ID: "m-keep"}}, func() bool { return true }); !ok {
		t.Fatal("RegisterClientIfEpochCurrentWithCandidates(re-record) failed")
	}
	ep3 := reg.ClientRegistrationEpoch(clientID)
	if ok := reg.UnregisterClientIfEpochCurrent(clientID, ep3, func() bool { return true }); !ok {
		t.Fatal("UnregisterClientIfEpochCurrent failed")
	}
	if remaining := reg.GetModelCandidatesByProvider(provider); len(remaining) != 0 {
		t.Fatalf("expected no candidates after unregister, got %+v", remaining)
	}
}
