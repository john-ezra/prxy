package auth

import (
	"context"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
)

func TestQuotaReadingReadsTheWeeklyWindow(t *testing.T) {
	observed := time.Unix(1_800_000_000, 0)
	for name, tc := range map[string]struct {
		provider string
		signals  map[string]string
		want     QuotaWindow
	}{
		"claude": {"claude", map[string]string{
			"Anthropic-Ratelimit-Unified-5h-Utilization":       "0.64",
			"Anthropic-Ratelimit-Unified-5h-Reset":             "1800003600",
			"Anthropic-Ratelimit-Unified-7d-Utilization":       "0.8234",
			"Anthropic-Ratelimit-Unified-Representative-Claim": "seven_day",
			"Anthropic-Ratelimit-Unified-Reset":                "1800400000",
		}, QuotaWindow{Used: 82.34, ResetsAt: 1800400000}},
		"codex with the weekly limit in the primary slot": {"codex", map[string]string{
			"X-Codex-Primary-Window-Minutes":      "10080",
			"X-Codex-Primary-Used-Percent":        "12.5",
			"X-Codex-Primary-Reset-After-Seconds": "86400",
			"X-Codex-Secondary-Window-Minutes":    "300",
			"X-Codex-Secondary-Used-Percent":      "40",
			"X-Codex-Secondary-Reset-At":          "1800003600",
		}, QuotaWindow{Used: 12.5, ResetsAt: observed.Unix() + 86400}},
		"codex with no reset time": {"codex", map[string]string{
			"X-Codex-Secondary-Window-Minutes": "10080",
			"X-Codex-Secondary-Used-Percent":   "3",
		}, QuotaWindow{Used: 3}},
	} {
		t.Run(name, func(t *testing.T) {
			account := &Auth{Provider: tc.provider, Quota: QuotaState{ObservedAt: observed, Signals: tc.signals}}
			got, ok := account.quotaReading()
			if want := (QuotaReading{At: observed.Unix(), Weekly: tc.want}); !ok || got != want {
				t.Fatalf("got %+v, %v, want %+v", got, ok, want)
			}
		})
	}
}

func TestQuotaHistoryKeepsAWeekAcrossRestarts(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	reading := func(ago time.Duration, used float64) *QuotaReading {
		return &QuotaReading{At: now.Add(-ago).Unix(), Weekly: QuotaWindow{Used: used}}
	}
	const day = 24 * time.Hour
	history := &quotaHistory{path: filepath.Join(t.TempDir(), "quota.history"), accounts: quotaSeries{}}
	for _, step := range []struct {
		ago     time.Duration
		current map[string]*QuotaReading
	}{
		{9 * day, map[string]*QuotaReading{"kept": reading(9*day, 10), "removed": reading(9*day, 50)}},
		{8 * day, map[string]*QuotaReading{"kept": reading(8*day, 20), "left": reading(8*day, 60)}},
		{3 * day, map[string]*QuotaReading{"kept": reading(3*day, 30)}},
		// A newer reading that says the same is not a new entry.
		{2 * day, map[string]*QuotaReading{"kept": reading(2*day, 30)}},
		{day, map[string]*QuotaReading{"kept": reading(time.Hour, 40), "idle": nil}},
	} {
		history.record(step.current, nil, now.Add(-step.ago))
	}
	history.record(map[string]*QuotaReading{"kept": reading(time.Hour, 40)}, nil, now)
	if errSave := history.save(); errSave != nil {
		t.Fatal(errSave)
	}

	restarted := &quotaHistory{path: history.path}
	if errLoad := restarted.load(); errLoad != nil {
		t.Fatal(errLoad)
	}
	// The reading from eight days ago stays: it is the level the week starts at.
	want := quotaSeries{
		"kept": {*reading(8*day, 20), *reading(3*day, 30), *reading(time.Hour, 40)},
	}
	if !reflect.DeepEqual(restarted.accounts, want) {
		t.Fatalf("got %+v, want %+v", restarted.accounts, want)
	}
}

func TestFableHistorySurvivesOtherClaudeTrafficAndRestart(t *testing.T) {
	ctx := logging.WithResponseHeadersHolder(t.Context())
	path := filepath.Join(t.TempDir(), "quota.history")
	start := func() *Manager {
		m := NewManager(nil, nil, nil)
		if _, err := m.Register(ctx, &Auth{ID: "sample", Provider: "claude"}); err != nil {
			t.Fatal(err)
		}
		m.StartQuotaHistory(ctx, path)
		return m
	}
	m := start()
	reset := time.Now().Add(24 * time.Hour).Unix()
	logging.SetResponseHeaders(ctx, http.Header{
		"Anthropic-Ratelimit-Unified-7d_oi-Utilization":    {"0.74"},
		"Anthropic-Ratelimit-Unified-Representative-Claim": {"seven_day_overage_included"},
		"Anthropic-Ratelimit-Unified-Reset":                {strconv.FormatInt(reset, 10)},
		"Anthropic-Ratelimit-Unified-7d-Utilization":       {"0.24"},
		"Anthropic-Ratelimit-Unified-7d-Reset":             {strconv.FormatInt(reset+3600, 10)},
	})
	m.MarkResult(ctx, Result{AuthID: "sample", Provider: "claude", Model: "claude-fable-5", Success: true})
	// A usage check can give only Fable's percentage. Neither reset has changed.
	account, _ := m.GetByID("sample")
	_, ok := m.ObserveAccountQuota(ctx, account, http.Header{
		"Anthropic-Ratelimit-Unified-7d_oi-Utilization": {"1.02"},
	})
	account, _ = m.GetByID("sample")
	if !ok || account.weeklyQuotaReset().Unix() != reset+3600 {
		t.Error("Fable refresh lost the account's weekly reset")
	}
	logging.SetResponseHeaders(ctx, http.Header{
		"Anthropic-Ratelimit-Unified-7d-Utilization": {"0.25"},
		"Anthropic-Ratelimit-Unified-7d-Reset":       {strconv.FormatInt(reset+3600, 10)},
	})
	m.MarkResult(ctx, Result{AuthID: "sample", Provider: "claude", Model: "claude-opus-5", Success: true})
	m.StopQuotaHistory()

	restarted := start()
	defer restarted.StopQuotaHistory()
	accounts, fable := restarted.QuotaHistories()
	overall, model := accounts[account.Index], fable[account.Index]
	if len(overall) != 1 || overall[0].Weekly != (QuotaWindow{Used: 25, ResetsAt: reset + 3600}) ||
		len(model) != 1 || model[0].Weekly != (QuotaWindow{Used: 102, ResetsAt: reset}) {
		t.Fatalf("overall = %+v, Fable = %+v", overall, model)
	}
}

func TestQuotaHistoryShowsTheSameRowsAfterARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "quota.history")
	now := time.Now()
	in := func(ahead time.Duration) []string {
		return []string{strconv.FormatInt(now.Add(ahead).Unix(), 10)}
	}
	observed := map[string]http.Header{
		"claude": {
			"Anthropic-Ratelimit-Unified-5h-Utilization": {"0.64"},
			"Anthropic-Ratelimit-Unified-5h-Reset":       in(2 * time.Hour),
			"Anthropic-Ratelimit-Unified-7d-Utilization": {"0.31"},
			"Anthropic-Ratelimit-Unified-7d-Reset":       in(72 * time.Hour),
		},
		"codex": {
			"X-Codex-Primary-Window-Minutes":   {"300"},
			"X-Codex-Primary-Used-Percent":     {"40"},
			"X-Codex-Primary-Reset-At":         in(time.Hour),
			"X-Codex-Secondary-Window-Minutes": {"10080"},
			"X-Codex-Secondary-Used-Percent":   {"12.5"},
			"X-Codex-Secondary-Reset-At":       in(96 * time.Hour),
		},
	}
	start := func(running context.Context) *Manager {
		manager := NewManager(nil, nil, nil)
		for provider := range observed {
			if _, errRegister := manager.Register(ctx, &Auth{ID: provider + "-account", Provider: provider}); errRegister != nil {
				t.Fatal(errRegister)
			}
		}
		manager.StartQuotaHistory(running, path)
		return manager
	}
	// A dashboard row shows both windows and the recent attempts.
	type row struct {
		fiveHour, weekly QuotaWindow
		requests         []RecentRequestBucket
	}
	show := func(manager *Manager, provider string) row {
		account, _ := manager.GetByID(provider + "-account")
		fiveHour, _ := account.readQuotaWindow(fiveHourWindow)
		weekly, _ := account.readQuotaWindow(weeklyWindow)
		return row{fiveHour, weekly, account.RecentRequestsSnapshot(now)}
	}

	// A stop signal ends the recorder first. The requests the server is still
	// finishing must reach the file too.
	running, signal := context.WithCancel(ctx)
	before := start(running)
	recorder := before.quotaHistory.done
	signal()
	<-recorder
	want := map[string]row{}
	for provider, headers := range observed {
		account, _ := before.GetByID(provider + "-account")
		if _, ok := before.ObserveAccountQuota(ctx, account, headers); !ok {
			t.Fatalf("%s: reading was not observed", provider)
		}
		before.mu.Lock()
		before.auths[account.ID].recordRecentRequest(now, true)
		before.auths[account.ID].recordRecentRequest(now.Add(-30*time.Minute), false)
		before.mu.Unlock()
		want[provider] = show(before, provider)
		if want[provider].fiveHour.Used == 0 || want[provider].weekly.Used == 0 {
			t.Fatalf("%s: nothing to lose: %+v", provider, want[provider])
		}
	}
	before.StopQuotaHistory()

	after := start(ctx)
	defer after.StopQuotaHistory()
	for provider, row := range want {
		if got := show(after, provider); !reflect.DeepEqual(got, row) {
			t.Errorf("%s: got %+v, want %+v", provider, got, row)
		}
	}
}
