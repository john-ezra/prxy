package antigravity

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Monitor serializes checks of the local sign-in. Reading the last result never
// waits for the CLI, and a manual refresh can join a scheduled check.
type Monitor struct {
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	checking chan struct{}
	latest   snapshot
}

type snapshot struct {
	UpdatedAt int64
	Groups    []group
	Error     string
}

// Start checks once immediately, then every ten minutes until Stop.
func Start() *Monitor {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Monitor{ctx: ctx, cancel: cancel}
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			m.Refresh(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return m
}

// Stop also cancels any CLI process started by a manual refresh.
func (m *Monitor) Stop() {
	m.cancel()
	m.mu.Lock()
	done := m.checking
	m.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (m *Monitor) Refresh(ctx context.Context) {
	m.mu.Lock()
	if m.ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	if m.checking == nil {
		m.checking = make(chan struct{})
		go m.check()
	}
	done := m.checking
	m.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (m *Monitor) check() {
	groups, err := readUsage(m.ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.checking)
	m.checking = nil
	if m.ctx.Err() != nil {
		return
	}
	if err != nil {
		m.latest.Error = err.Error()
		return
	}
	m.latest = m.latest.record(groups, time.Now())
}

// Each check builds a fresh snapshot so the dashboard can keep reading the
// previous one. A week of changes plus the level at its start draws the chart.
func (s snapshot) record(groups []group, now time.Time) snapshot {
	cutoff := now.Add(-7 * 24 * time.Hour).Unix()
	for i := range groups {
		g := &groups[i]
		for _, prior := range s.Groups {
			if prior.ID != g.ID {
				continue
			}
			series := prior.History
			for len(series) > 1 && series[1].At <= cutoff {
				series = series[1:]
			}
			g.History = slices.Clone(series)
		}
		if g.Weekly == nil {
			continue
		}
		last := len(g.History) - 1
		// Keep both ends of a flat stretch. Otherwise the chart spreads
		// the next increase across the entire quiet period.
		flat := last > 0 && g.History[last-1].Weekly == *g.Weekly && g.History[last].Weekly == *g.Weekly
		if flat || (last >= 0 && g.History[last].At >= now.Unix()) {
			g.History = g.History[:last]
		}
		g.History = append(g.History, auth.QuotaReading{At: now.Unix(), Weekly: *g.Weekly})
	}
	return snapshot{UpdatedAt: now.Unix(), Groups: groups}
}
