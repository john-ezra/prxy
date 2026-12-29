// Package tokenusage counts the tokens each account spends on each model, hour
// by hour, and prices them at the providers' list prices.
package tokenusage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/redisqueue"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

const (
	saveInterval = 10 * time.Minute
	// Retention is how far back the counts go.
	Retention   = 30 * 24 * time.Hour
	fileVersion = 1
	pluginName  = "token-usage"
)

// Key names tokens that were billed alike: one account's use of one model, at
// one rate, within one hour.
type Key struct {
	// At is the Unix second the hour began.
	At        int64  `json:"at"`
	AuthIndex string `json:"auth_index"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	// Tier is the faster service the provider answered in and charges more
	// for, "fast" or "ultrafast". It is empty at the standard rate.
	Tier string `json:"tier,omitempty"`
	// Long marks requests whose prompt passed the length where the model's price rises.
	Long bool `json:"long,omitempty"`
}

// Tokens holds the kinds of token a provider prices apart. No token is in two of them.
type Tokens struct {
	// Input is the prompt that was neither read from the cache nor written to it.
	Input      int64 `json:"input,omitempty"`
	CacheRead  int64 `json:"cache_read,omitempty"`
	CacheWrite int64 `json:"cache_write,omitempty"`
	// CacheWriteLong is what went to the longer-lived cache: one hour at
	// Claude, twelve at Codex.
	CacheWriteLong int64 `json:"cache_write_long,omitempty"`
	// Output includes reasoning.
	Output int64 `json:"output,omitempty"`
}

// Costs is what each kind of token in a Tokens comes to at list prices, in US dollars.
type Costs struct {
	Input          float64 `json:"input,omitempty"`
	CacheRead      float64 `json:"cache_read,omitempty"`
	CacheWrite     float64 `json:"cache_write,omitempty"`
	CacheWriteLong float64 `json:"cache_write_long,omitempty"`
	Output         float64 `json:"output,omitempty"`
}

// Entry is the tokens counted under one Key. Cost is what they come to at list
// prices, in US dollars, and CostByKind how that divides among them. Both are
// absent when the model has no known price.
type Entry struct {
	Key
	Tokens
	Cost       *float64 `json:"cost,omitempty"`
	CostByKind *Costs   `json:"cost_by_kind,omitempty"`
}

type history struct {
	mu    sync.Mutex
	path  string
	usage map[Key]Tokens
	dirty bool
	stop  context.CancelFunc
	done  chan struct{}
}

type historyFile struct {
	Version int     `json:"version"`
	Usage   []Entry `json:"usage"`
}

var (
	mu      sync.RWMutex
	running *history
)

// recorder hands usage records to whichever history is running, so a stopped
// one stops counting although the usage manager cannot drop a plugin.
type recorder struct{}

func (recorder) HandleUsage(_ context.Context, record usage.Record) {
	mu.RLock()
	h := running
	mu.RUnlock()
	// The setting that discards usage data discards it here too.
	if h == nil || !redisqueue.UsageStatisticsEnabled() {
		return
	}
	for _, entry := range count(record) {
		h.add(entry.Key, entry.Tokens)
	}
}

// Start loads the counts saved at path and counts every usage record manager
// delivers from now on. It saves every ten minutes until ctx ends or Stop runs.
func Start(ctx context.Context, manager *usage.Manager, path string) {
	Stop()
	h := &history{path: path, usage: map[Key]Tokens{}, done: make(chan struct{})}
	if errLoad := h.load(); errLoad != nil {
		log.Warnf("token usage starts empty: %v", errLoad)
	}
	ctx, h.stop = context.WithCancel(ctx)
	mu.Lock()
	running = h
	mu.Unlock()
	manager.RegisterNamed(pluginName, recorder{})

	go func() {
		defer close(h.done)
		ticker := time.NewTicker(saveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				h.save(now)
			}
		}
	}()
}

// Stop saves the counts and stops counting. Call it once the usage manager has
// delivered its last record, or the requests still finishing are lost.
func Stop() {
	mu.Lock()
	h := running
	running = nil
	mu.Unlock()
	if h == nil {
		return
	}
	h.stop()
	<-h.done
	h.save(time.Now())
}

// Recording reports whether usage records are being counted.
func Recording() bool {
	mu.RLock()
	defer mu.RUnlock()
	return running != nil && redisqueue.UsageStatisticsEnabled()
}

// Since returns the priced counts of every hour that began at from or later,
// oldest first.
func Since(from time.Time) []Entry {
	mu.RLock()
	h := running
	mu.RUnlock()
	if h == nil {
		return []Entry{}
	}
	return h.since(from.Unix(), true)
}

// count reads from a usage record what it adds and where. A record that
// carries no classified tokens, such as a failed attempt, adds nothing.
func count(record usage.Record) []Entry {
	at := record.RequestedAt
	if at.IsZero() {
		at = time.Now()
	}
	entry := func(model, tier string, tokens Tokens, long ...*int64) []Entry {
		var written int64
		for _, kind := range long {
			written += value(kind)
		}
		tokens.CacheWriteLong = max(0, min(written, tokens.CacheWrite))
		tokens.CacheWrite -= tokens.CacheWriteLong
		if model = strings.TrimSpace(model); model == "" || tokens == (Tokens{}) {
			return nil
		}
		price, priced := priceOf(model)
		prompt := tokens.Input + tokens.CacheRead + tokens.CacheWrite + tokens.CacheWriteLong
		return []Entry{{Key: Key{
			At:        at.Unix() - at.Unix()%3600,
			AuthIndex: record.AuthIndex,
			Provider:  strings.ToLower(strings.TrimSpace(record.Provider)),
			Model:     model,
			Tier:      tier,
			Long:      priced && price.longOver > 0 && prompt > price.longOver,
		}, Tokens: tokens}}
	}

	detail := usage.EnsureTokenBreakdownForProvider(record.Detail, record.Provider, record.ExecutorType)
	input, output := detail.TokenBreakdown.Input, detail.TokenBreakdown.Output
	entries := entry(
		cmp.Or(strings.TrimSpace(record.ResponseModel), record.Model),
		tierOf(detail.ResponseServiceTier),
		Tokens{Input: input.UncachedTokens, CacheRead: input.CacheReadTokens, CacheWrite: input.CacheWriteTokens, Output: output.TotalTokens},
		detail.CacheCreation1hTokens, detail.CacheCreation12hTokens,
	)
	// Claude leaves what an advisor model spent out of the totals above,
	// because it bills that at the advisor's own price.
	for _, step := range detail.IterationSlice() {
		if step.Type == "advisor_message" {
			entries = append(entries, entry(step.Model, "", Tokens{
				Input:      value(step.InputTokens),
				CacheRead:  value(step.CacheReadInputTokens),
				CacheWrite: value(step.CacheCreationInputTokens),
				Output:     value(step.OutputTokens),
			}, step.CacheCreation1hTokens)...)
		}
	}
	return entries
}

// tierOf names the faster service a response reports. Codex still reports its
// fast mode under the name it had before.
func tierOf(reported string) string {
	switch tier := strings.ToLower(strings.TrimSpace(reported)); tier {
	case "fast", "priority":
		return "fast"
	case "ultrafast":
		return tier
	}
	return ""
}

func value(tokens *int64) int64 {
	if tokens == nil {
		return 0
	}
	return max(0, *tokens)
}

func (t Tokens) plus(other Tokens) Tokens {
	return Tokens{
		Input:          t.Input + other.Input,
		CacheRead:      t.CacheRead + other.CacheRead,
		CacheWrite:     t.CacheWrite + other.CacheWrite,
		CacheWriteLong: t.CacheWriteLong + other.CacheWriteLong,
		Output:         t.Output + other.Output,
	}
}

func (h *history) add(key Key, tokens Tokens) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.usage[key] = h.usage[key].plus(tokens)
	h.dirty = true
}

// since lists the hours that began at from or later, oldest first, in an order
// that depends on nothing but the counts.
func (h *history) since(from int64, priced bool) []Entry {
	h.mu.Lock()
	entries := make([]Entry, 0, len(h.usage))
	for key, tokens := range h.usage {
		if key.At >= from {
			entries = append(entries, Entry{Key: key, Tokens: tokens})
		}
	}
	h.mu.Unlock()
	slices.SortFunc(entries, func(a, b Entry) int {
		return cmp.Or(
			cmp.Compare(a.At, b.At),
			cmp.Compare(a.AuthIndex, b.AuthIndex),
			cmp.Compare(a.Provider, b.Provider),
			cmp.Compare(a.Model, b.Model),
			cmp.Compare(a.Tier, b.Tier),
			cmp.Compare(rate(a.Long), rate(b.Long)),
		)
	})
	if priced {
		for i := range entries {
			if costs, ok := cost(entries[i].Key, entries[i].Tokens); ok {
				usd := costs.Input + costs.CacheRead + costs.CacheWrite + costs.CacheWriteLong + costs.Output
				entries[i].Cost, entries[i].CostByKind = &usd, &costs
			}
		}
	}
	return entries
}

func rate(long bool) int {
	if long {
		return 1
	}
	return 0
}

func (h *history) load() error {
	data, errRead := os.ReadFile(h.path)
	if errors.Is(errRead, os.ErrNotExist) {
		return nil
	}
	if errRead != nil {
		return fmt.Errorf("read %s: %w", h.path, errRead)
	}
	var file historyFile
	if errParse := json.Unmarshal(data, &file); errParse != nil {
		return fmt.Errorf("parse %s: %w", h.path, errParse)
	}
	if file.Version != fileVersion {
		return fmt.Errorf("%s has unsupported version %d", h.path, file.Version)
	}
	for _, entry := range file.Usage {
		h.usage[entry.Key] = h.usage[entry.Key].plus(entry.Tokens)
	}
	return nil
}

// save drops the hours older than the retention, then writes the rest if
// anything changed since the last save.
func (h *history) save(now time.Time) {
	cutoff := now.Add(-Retention).Unix()
	h.mu.Lock()
	for key := range h.usage {
		if key.At < cutoff {
			delete(h.usage, key)
			h.dirty = true
		}
	}
	dirty := h.dirty
	h.dirty = false
	h.mu.Unlock()
	if !dirty {
		return
	}
	data, errMarshal := json.Marshal(historyFile{Version: fileVersion, Usage: h.since(0, false)})
	if errMarshal == nil {
		errMarshal = misc.WriteFileAtomic(h.path, data, 0o600)
	}
	if errMarshal != nil {
		log.Warnf("token usage was not saved to %s: %v", h.path, errMarshal)
		h.mu.Lock()
		h.dirty = true
		h.mu.Unlock()
	}
}
