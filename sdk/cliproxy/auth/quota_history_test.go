package auth

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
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
	history := &quotaHistory{path: filepath.Join(t.TempDir(), "quota.history"), accounts: map[string][]QuotaReading{}}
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
		history.record(step.current, now.Add(-step.ago))
	}
	history.record(map[string]*QuotaReading{"kept": reading(time.Hour, 40)}, now)
	if errSave := history.save(); errSave != nil {
		t.Fatal(errSave)
	}

	restarted := &quotaHistory{path: history.path, accounts: map[string][]QuotaReading{}}
	if errLoad := restarted.load(); errLoad != nil {
		t.Fatal(errLoad)
	}
	// The reading from eight days ago stays: it is the level the week starts at.
	want := map[string][]QuotaReading{
		"kept": {*reading(8*day, 20), *reading(3*day, 30), *reading(time.Hour, 40)},
	}
	if !reflect.DeepEqual(restarted.accounts, want) {
		t.Fatalf("got %+v, want %+v", restarted.accounts, want)
	}
}

func TestStartQuotaHistoryGivesEachAccountItsLastReadingBack(t *testing.T) {
	ctx := context.Background()
	manager := NewManager(nil, nil, nil)
	history := &quotaHistory{path: filepath.Join(t.TempDir(), "quota.history"), accounts: map[string][]QuotaReading{}, dirty: true}
	want := map[string]QuotaReading{
		"claude": {At: 1_800_000_000, Weekly: QuotaWindow{Used: 82.34, ResetsAt: 1_800_400_000}},
		"codex":  {At: 1_800_000_600, Weekly: QuotaWindow{Used: 12.5, ResetsAt: 1_800_500_000}},
	}
	for provider, reading := range want {
		account, errRegister := manager.Register(ctx, &Auth{ID: provider + "-account", Provider: provider})
		if errRegister != nil {
			t.Fatal(errRegister)
		}
		history.accounts[account.Index] = []QuotaReading{{At: reading.At - 3600, Weekly: QuotaWindow{Used: 1}}, reading}
	}
	if errSave := history.save(); errSave != nil {
		t.Fatal(errSave)
	}

	manager.StartQuotaHistory(ctx, history.path)
	defer manager.StopQuotaHistory()
	for provider, reading := range want {
		account, _ := manager.GetByID(provider + "-account")
		// Routing and the dashboard read the reading through the same parser.
		if got, ok := account.quotaReading(); !ok || got != reading {
			t.Errorf("%s: got %+v, %v, want %+v", provider, got, ok, reading)
		}
	}
}
