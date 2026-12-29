package tokenusage

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func TestTokensAreCountedPricedAndKeptAcrossARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.history")
	at := time.Now().Add(-time.Hour)
	records := []usage.Record{
		// Claude reports cached tokens beside input, and an hour-long cache write costs more.
		{Provider: "claude", Model: "claude-opus-5-6", Detail: usage.Detail{
			InputTokens: 1_000, CacheReadTokens: 200_000, CacheCreationTokens: 10_000, OutputTokens: 2_000,
			CacheCreation1hTokens: usage.Int64Ptr(4_000),
		}},
		// Codex reports cached tokens inside input, and fast mode under its old name.
		{Provider: "codex", Model: "gpt-6.2-sol", Detail: usage.Detail{
			InputTokens: 50_000, CachedTokens: 40_000, CacheReadTokens: 40_000, OutputTokens: 1_000,
			ResponseServiceTier: "priority",
		}},
		// Ultrafast multiplies the price where the model has one, and has no price elsewhere.
		{Provider: "codex", Model: "gpt-6-astra", Detail: usage.Detail{InputTokens: 10_000, OutputTokens: 1_000, ResponseServiceTier: "ultrafast"}},
		{Provider: "codex", Model: "gpt-6.1-terra", Detail: usage.Detail{InputTokens: 10_000, ResponseServiceTier: "ultrafast"}},
		// Claude reports an advisor's tokens apart from the totals, and bills them at the advisor's price.
		{Provider: "claude", Model: "claude-sonnet-5-6", Detail: usage.Detail{
			InputTokens: 1_760, CacheReadTokens: 412, OutputTokens: 531,
			Iterations: usage.IterationsPtr([]usage.IterationUsage{
				{Type: "message", InputTokens: usage.Int64Ptr(1_760), OutputTokens: usage.Int64Ptr(531)},
				{Type: "advisor_message", Model: "claude-fable-5-2", InputTokens: usage.Int64Ptr(823), OutputTokens: usage.Int64Ptr(1_612)},
			}),
		}},
		// A prompt past 100,000 tokens puts this model on its higher price.
		{Provider: "claude", Model: "claude-haiku-5-5", Detail: usage.Detail{
			InputTokens: 20_000, CacheReadTokens: 100_000, OutputTokens: 1_000,
		}},
		// The model that answered is the one billed, whatever date its name carries.
		{Provider: "claude", Model: "claude-opus-5-6", ResponseModel: "claude-opus-4-5-20251101", Detail: usage.Detail{InputTokens: 1_000_000}},
		// A newer model shares a prefix with a known one and has no price of its own.
		{Provider: "claude", Model: "claude-opus-5-7", Detail: usage.Detail{InputTokens: 1_000_000}},
		// A failed attempt brought no tokens.
		{Provider: "claude", Model: "claude-opus-5-6", Failed: true},
	}
	want := map[string]struct {
		tokens Tokens
		cost   float64
	}{
		"claude-opus-5-6":          {Tokens{Input: 1_000, CacheRead: 200_000, CacheWrite: 6_000, CacheWriteLong: 4_000, Output: 2_000}, 0.146},
		"gpt-6.2-sol":              {Tokens{Input: 10_000, CacheRead: 40_000, Output: 1_000}, 0.068},
		"gpt-6-astra":              {Tokens{Input: 10_000, Output: 1_000}, 0.9},
		"gpt-6.1-terra":            {Tokens{Input: 10_000}, math.NaN()},
		"claude-sonnet-5-6":        {Tokens{Input: 1_760, CacheRead: 412, Output: 531}, 0.0088712},
		"claude-fable-5-2":         {Tokens{Input: 823, Output: 1_612}, 0.071064},
		"claude-haiku-5-5":         {Tokens{Input: 20_000, CacheRead: 100_000, Output: 1_000}, 0.0175},
		"claude-opus-4-5-20251101": {Tokens{Input: 1_000_000}, 5},
		"claude-opus-5-7":          {Tokens{Input: 1_000_000}, math.NaN()},
	}

	check := func() {
		t.Helper()
		entries := Since(at.Add(-time.Hour))
		if len(entries) != len(want) {
			t.Fatalf("got %d entries, want %d: %+v", len(entries), len(want), entries)
		}
		for _, entry := range entries {
			expected, ok := want[entry.Model]
			if !ok || entry.Tokens != expected.tokens {
				t.Errorf("%s: got %+v, want %+v", entry.Model, entry.Tokens, expected.tokens)
			}
			switch {
			case math.IsNaN(expected.cost):
				if entry.Cost != nil {
					t.Errorf("%s: priced at %v, want no price", entry.Model, *entry.Cost)
				}
			case entry.Cost == nil || math.Abs(*entry.Cost-expected.cost) > 1e-9:
				t.Errorf("%s: cost %v, want %v", entry.Model, entry.Cost, expected.cost)
			}
			// Each kind of token carries its own share of the cost.
			if got := entry.CostByKind; entry.Model == "claude-opus-5-6" {
				split := Costs{Input: 0.004, CacheRead: 0.04, CacheWrite: 0.03, CacheWriteLong: 0.032, Output: 0.04}
				if got == nil || math.Abs(got.Input-split.Input)+math.Abs(got.CacheRead-split.CacheRead)+math.Abs(got.CacheWrite-split.CacheWrite)+
					math.Abs(got.CacheWriteLong-split.CacheWriteLong)+math.Abs(got.Output-split.Output) > 1e-9 {
					t.Errorf("%s: cost by kind %+v, want %+v", entry.Model, got, split)
				}
			}
		}
	}

	manager := usage.NewManager(16)
	Start(context.Background(), manager, path)
	for _, record := range records {
		record.AuthIndex, record.RequestedAt = "account", at
		manager.Publish(context.Background(), record)
	}
	manager.Stop()
	<-manager.Done()
	check()
	Stop()

	Start(context.Background(), usage.NewManager(16), path)
	defer Stop()
	check()
}
