package antigravity

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// Monitor serializes checks of the local sign-in. Reading the last result never
// waits for the CLI, and a manual refresh can join a scheduled check.
type Monitor struct {
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	checking chan struct{}
	path     string
	latest   snapshot
	warning  string
}

type snapshot struct {
	UpdatedAt int64   `json:"updated_at"`
	Groups    []group `json:"groups"`
}

// Start checks once immediately, then every ten minutes until Stop.
func Start(path string) *Monitor {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Monitor{ctx: ctx, cancel: cancel, path: path}
	m.load()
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

// Latest returns the last successful reading and any warning from the latest check.
func (m *Monitor) Latest() (snapshot, string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := snapshot{UpdatedAt: m.latest.UpdatedAt}
	for _, g := range m.latest.Groups {
		if g.hasLimits() {
			current.Groups = append(current.Groups, g)
		}
	}
	return current, m.warning
}

// Refresh waits for a new reading or for a concurrent check to finish.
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
		m.warning = err.Error()
		return
	}
	m.latest = m.latest.record(groups, time.Now())
	m.warning = ""
	data, errSave := json.Marshal(m.latest)
	if errSave == nil {
		errSave = misc.WriteFileAtomic(m.path, data, 0o600)
	}
	if errSave != nil {
		m.warning = "Could not save Antigravity history. Showing the latest reading."
		log.WithError(errSave).Warn("Antigravity quota history was not saved")
	}
}

const retention = 7 * 24 * time.Hour

func (m *Monitor) load() {
	data, errRead := os.ReadFile(m.path)
	if errors.Is(errRead, os.ErrNotExist) {
		return
	}
	if errRead != nil {
		log.WithError(errRead).Warn("Antigravity quota history could not be read")
		return
	}
	var saved snapshot
	if err := json.Unmarshal(data, &saved); err != nil {
		log.Warn("Antigravity quota history could not be decoded")
		return
	}
	cutoff := time.Now().Add(-retention).Unix()
	if saved.UpdatedAt >= cutoff {
		for i := range saved.Groups {
			g := &saved.Groups[i]
			g.History = week(g.History, cutoff)
		}
		m.latest = saved
	}
}

// The last point before the cutoff gives the chart its starting level.
func week(series []auth.QuotaReading, cutoff int64) []auth.QuotaReading {
	for len(series) > 1 && series[1].At <= cutoff {
		series = series[1:]
	}
	return series
}

// Each check builds a fresh snapshot so the dashboard can keep reading the
// previous one. A week of changes plus the level at its start draws the chart.
func (s snapshot) record(groups []group, now time.Time) snapshot {
	cutoff := now.Add(-retention).Unix()
	// A check can omit a group. Keep its recent series on disk without
	// carrying a previous limit forward as a new observation.
	for _, prior := range s.Groups {
		series := prior.History
		if len(series) == 0 || series[len(series)-1].At < cutoff {
			continue
		}
		i := slices.IndexFunc(groups, func(g group) bool { return g.ID == prior.ID })
		if i < 0 {
			i = len(groups)
			groups = append(groups, group{ID: prior.ID})
		}
		groups[i].History = slices.Clone(week(series, cutoff))
	}
	for i := range groups {
		g := &groups[i]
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
