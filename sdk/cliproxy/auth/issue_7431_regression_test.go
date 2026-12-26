package auth

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestIssue7431_SmoothWeightedStateLargePoolRetainsTransientlyExcludedCredits(t *testing.T) {
	const members = 2131
	state := &smoothWeightedState{}
	full := make(map[string]int64, members)
	for i := 0; i < members; i++ {
		full[fmt.Sprintf("cred-%04d", i)] = 1
	}
	state.prepare(full)
	state.current["cred-0000"] = -(members - 1)

	subset := make(map[string]int64, members-1)
	for i := 1; i < members; i++ {
		subset[fmt.Sprintf("cred-%04d", i)] = 1
	}
	state.prepare(subset)

	if got := state.current["cred-0000"]; got != -(members - 1) {
		t.Fatalf("transiently excluded credential credit = %d, want %d", got, -(members - 1))
	}
}

func TestIssue7431_SchedulerRebuildPreservesUnchangedShardCursors(t *testing.T) {
	ctx := t.Context()
	manager := NewManager(nil, &RoundRobinSelector{}, nil)
	manager.RegisterExecutor(schedulerProviderTestExecutor{provider: "openai"})
	manager.RegisterExecutor(schedulerProviderTestExecutor{provider: "claude"})

	const model = "issue-7431-rebuild-cursor-model"
	reg := registry.GetGlobalRegistry()
	var ids []string
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("rr-auth-%02d", i)
		ids = append(ids, id)
		auth := &Auth{ID: id, Provider: "openai", Status: StatusActive}
		if _, errReg := manager.Register(WithSkipPersist(ctx), auth); errReg != nil {
			t.Fatalf("register %s: %v", id, errReg)
		}
		reg.RegisterClient(id, "openai", []*registry.ModelInfo{{ID: model}})
		manager.RefreshSchedulerEntry(id)
	}
	otherAuth := &Auth{ID: "claude-other-01", Provider: "claude", Status: StatusActive}
	if _, errReg := manager.Register(WithSkipPersist(ctx), otherAuth); errReg != nil {
		t.Fatalf("register other auth: %v", errReg)
	}
	reg.RegisterClient(otherAuth.ID, "claude", []*registry.ModelInfo{{ID: model}})
	manager.RefreshSchedulerEntry(otherAuth.ID)
	t.Cleanup(func() {
		for _, id := range ids {
			reg.UnregisterClient(id)
		}
		reg.UnregisterClient(otherAuth.ID)
	})

	for wantIdx := 0; wantIdx < 3; wantIdx++ {
		picked, _, errPick := manager.pickNext(ctx, "openai", model, cliproxyexecutor.Options{}, nil)
		if errPick != nil || picked == nil {
			t.Fatalf("pick %d failed: auth=%v err=%v", wantIdx, picked, errPick)
		}
		if picked.ID != ids[wantIdx] {
			t.Fatalf("pick %d = %q, want %q", wantIdx, picked.ID, ids[wantIdx])
		}
	}

	// Simulate scheduler rebuild triggered by unrelated config/provider updates.
	manager.scheduler.rebuild(manager.snapshotAuths())

	pickedAfter, _, errPick := manager.pickNext(ctx, "openai", model, cliproxyexecutor.Options{}, nil)
	if errPick != nil || pickedAfter == nil {
		t.Fatalf("pick after rebuild failed: auth=%v err=%v", pickedAfter, errPick)
	}
	if pickedAfter.ID != ids[3] {
		t.Fatalf("pick after rebuild reset rotation to %q, want %q", pickedAfter.ID, ids[3])
	}
}

func TestIssue7431_SameLayerForceCooldownAndPersistenceAndEpochRaces(t *testing.T) {
	ctx := context.Background()

	t.Run("mixed-transport-large-websocket-pool-keeps-credits-when-http-peer-excluded", func(t *testing.T) {
		const model = "gpt-5-ws-mixed"
		wsCtx := cliproxyexecutor.WithDownstreamWebsocket(ctx)

		// 1. Direct selector / legacy path: excluding the sole HTTP peer in tried must not switch dynamic pool keys.
		sel := &WeightedRoundRobinSelector{}
		all := make([]*Auth, 0, 1031)
		wsOnly := make([]*Auth, 0, 1030)
		httpAuth := &Auth{
			ID:       "codex-http-0000",
			Provider: "codex",
			Status:   StatusActive,
			Attributes: map[string]string{
				"weight":     "1",
				"websockets": "false",
			},
		}
		all = append(all, httpAuth)
		for i := 0; i < 1030; i++ {
			a := &Auth{
				ID:       fmt.Sprintf("codex-ws-%04d", i),
				Provider: "codex",
				Status:   StatusActive,
				Attributes: map[string]string{
					"weight":     "1",
					"websockets": "true",
				},
			}
			all = append(all, a)
			wsOnly = append(wsOnly, a)
		}

		for i := 0; i < 3; i++ {
			picked, errPick := sel.Pick(wsCtx, "codex", model, cliproxyexecutor.Options{}, all)
			if errPick != nil || picked == nil || picked.ID != fmt.Sprintf("codex-ws-%04d", i) {
				t.Fatalf("selector pick %d with HTTP peer present = %v (err=%v), want codex-ws-%04d", i, picked, errPick, i)
			}
		}
		pickedWithoutHTTP, errPick := sel.Pick(wsCtx, "codex", model, cliproxyexecutor.Options{}, wsOnly)
		if errPick != nil || pickedWithoutHTTP == nil || pickedWithoutHTTP.ID != "codex-ws-0003" {
			t.Fatalf("selector pick after HTTP peer excluded = %v (err=%v), want codex-ws-0003", pickedWithoutHTTP, errPick)
		}

		// 2. Scheduler fast path: cooling the sole HTTP peer must not switch dynamic pool keys.
		schedSel := &WeightedRoundRobinSelector{}
		mgr := NewManager(nil, schedSel, nil)
		mgr.RegisterExecutor(&mockCustomErrorExecutor{identifier: "codex"})
		reg := registry.GetGlobalRegistry()
		for _, a := range all {
			id := a.ID
			reg.RegisterClient(id, "codex", []*registry.ModelInfo{{ID: model}})
			t.Cleanup(func() { reg.UnregisterClient(id) })
			if _, errReg := mgr.Register(WithSkipPersist(ctx), a.Clone()); errReg != nil {
				t.Fatalf("Register %s: %v", id, errReg)
			}
		}
		for i := 0; i < 3; i++ {
			picked, _, errPickSched := mgr.pickNext(wsCtx, "codex", model, cliproxyexecutor.Options{}, nil)
			if errPickSched != nil || picked == nil || picked.ID != fmt.Sprintf("codex-ws-%04d", i) {
				t.Fatalf("scheduler pick %d before HTTP cooldown = %v (err=%v), want codex-ws-%04d", i, picked, errPickSched, i)
			}
		}
		oneMin := time.Minute
		mgr.MarkResult(ctx, Result{
			AuthID:     httpAuth.ID,
			Provider:   "codex",
			Model:      model,
			RetryAfter: &oneMin,
			Error:      &Error{Code: ErrorCodeForceCooldown, HTTPStatus: http.StatusServiceUnavailable, Message: "http down"},
		})
		pickedAfterCool, _, errPickAfter := mgr.pickNext(wsCtx, "codex", model, cliproxyexecutor.Options{}, nil)
		if errPickAfter != nil || pickedAfterCool == nil || pickedAfterCool.ID != "codex-ws-0003" {
			t.Fatalf("scheduler pick after HTTP peer cooled = %v (err=%v), want codex-ws-0003", pickedAfterCool, errPickAfter)
		}
	})

	t.Run("http-bound-large-pool-keeps-credits-when-last-websocket-peer-excluded", func(t *testing.T) {
		const model = "gpt-5-http-bound"
		wsCtx := cliproxyexecutor.WithDownstreamWebsocket(ctx)

		// 1. Legacy SessionAffinitySelector path: HTTP-bound session charges 1030 HTTP peers;
		// excluding the sole WS peer must keep charging the same "http" dynamic pool.
		baseSel := &WeightedRoundRobinSelector{}
		affSel := NewSessionAffinitySelector(baseSel)
		t.Cleanup(affSel.Stop)

		all := make([]*Auth, 0, 1031)
		httpOnly := make([]*Auth, 0, 1030)
		wsPeer := &Auth{
			ID:       "codex-ws-sole",
			Provider: "codex",
			Status:   StatusActive,
			Attributes: map[string]string{
				"weight":     "1",
				"websockets": "true",
			},
		}
		all = append(all, wsPeer)
		for i := 0; i < 1030; i++ {
			a := &Auth{
				ID:       fmt.Sprintf("codex-http-%04d", i),
				Provider: "codex",
				Status:   StatusActive,
				Attributes: map[string]string{
					"weight":     "1",
					"websockets": "false",
				},
			}
			all = append(all, a)
			httpOnly = append(httpOnly, a)
		}

		stickyOpts := cliproxyexecutor.Options{Headers: http.Header{"Session_id": {"http-sticky-sess"}}}
		// Bind session to codex-http-0000 on an HTTP request first, then send downstream WS requests.
		if _, errBind := affSel.Pick(ctx, "codex", model, stickyOpts, httpOnly); errBind != nil {
			t.Fatalf("bind HTTP session: %v", errBind)
		}
		if _, errPickWS1 := affSel.Pick(wsCtx, "codex", model, stickyOpts, all); errPickWS1 != nil {
			t.Fatalf("WS pick with WS peer present: %v", errPickWS1)
		}
		if _, errPickWS2 := affSel.Pick(wsCtx, "codex", model, stickyOpts, httpOnly); errPickWS2 != nil {
			t.Fatalf("WS pick after WS peer excluded: %v", errPickWS2)
		}
		httpBucketKey := dynamicWeightedPoolKey("codex:"+model, 0, "http")
		baseSel.mu.Lock()
		largeBucketCount := len(baseSel.largeStates)
		httpBucket := baseSel.largeStates[httpBucketKey]
		var httpBoundDebt int64
		if httpBucket != nil {
			if idx, ok := httpBucket.findMember("codex-http-0000"); ok {
				httpBoundDebt = httpBucket.members[idx].current
			}
		}
		baseSel.mu.Unlock()
		if largeBucketCount != 2 || httpBoundDebt != -2*1029 {
			t.Fatalf("expected HTTP-bound WS traffic to accumulate both picks in 'http' bucket (debt=%d, want %d; buckets=%d, want 2)", httpBoundDebt, -2*1029, largeBucketCount)
		}

		// 2. Scheduler fast path: pinned HTTP auth on downstream WS keeps using the same "http" dynamic pool after sole WS peer cools.
		schedSel := &WeightedRoundRobinSelector{}
		mgr := NewManager(nil, schedSel, nil)
		mgr.RegisterExecutor(&mockCustomErrorExecutor{identifier: "codex"})
		reg := registry.GetGlobalRegistry()
		for _, a := range all {
			id := a.ID
			reg.RegisterClient(id, "codex", []*registry.ModelInfo{{ID: model}})
			t.Cleanup(func() { reg.UnregisterClient(id) })
			if _, errReg := mgr.Register(WithSkipPersist(ctx), a.Clone()); errReg != nil {
				t.Fatalf("Register %s: %v", id, errReg)
			}
		}
		pinOpts := cliproxyexecutor.Options{Metadata: map[string]any{cliproxyexecutor.PinnedAuthMetadataKey: "codex-http-0000"}}
		if _, _, errP1 := mgr.pickNext(wsCtx, "codex", model, pinOpts, nil); errP1 != nil {
			t.Fatalf("scheduler pinned pick before WS cooldown: %v", errP1)
		}
		oneMin := time.Minute
		mgr.MarkResult(ctx, Result{
			AuthID: wsPeer.ID, Provider: "codex", Model: model, RetryAfter: &oneMin,
			Error: &Error{Code: ErrorCodeForceCooldown, HTTPStatus: http.StatusServiceUnavailable, Message: "ws down"},
		})
		if _, _, errP2 := mgr.pickNext(wsCtx, "codex", model, pinOpts, nil); errP2 != nil {
			t.Fatalf("scheduler pinned pick after WS cooldown: %v", errP2)
		}
		schedSel.mu.Lock()
		schedBucketCount := len(schedSel.largeStates)
		schedSel.mu.Unlock()
		if schedBucketCount != 1 {
			t.Fatalf("scheduler switched dynamic buckets when sole WS peer cooled: got %d buckets, want 1", schedBucketCount)
		}
	})

}

type issue7431BlockingLoadCooldownStore struct {
	records []CooldownStateRecord
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *issue7431BlockingLoadCooldownStore) Load(context.Context) ([]CooldownStateRecord, error) {
	s.once.Do(func() {
		close(s.entered)
		<-s.release
	})
	return cloneCooldownStateRecords(s.records), nil
}

func (s *issue7431BlockingLoadCooldownStore) Save(context.Context, []CooldownStateRecord) error {
	return nil
}
