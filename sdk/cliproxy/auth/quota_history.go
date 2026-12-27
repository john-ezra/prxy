package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	log "github.com/sirupsen/logrus"
)

const (
	quotaHistoryInterval  = 10 * time.Minute
	quotaHistoryRetention = 7 * 24 * time.Hour
	quotaHistoryVersion   = 1
)

// quotaHistory keeps what the dashboard would lose in a restart and saves it to
// one file: a week of weekly readings for each account, oldest first, with its
// last five-hour reading and its recent request counts. All are keyed by auth index.
type quotaHistory struct {
	mu       sync.Mutex
	path     string
	accounts map[string][]QuotaReading
	fiveHour map[string]QuotaWindow
	requests map[string][]RequestCount
	dirty    bool
	stop     context.CancelFunc
	done     chan struct{}
}

// quotaHistoryFile gained FiveHour and Requests without a new version, so a
// build from before them still reads the weekly readings.
type quotaHistoryFile struct {
	Version  int                       `json:"version"`
	Accounts map[string][]QuotaReading `json:"accounts"`
	FiveHour map[string]QuotaWindow    `json:"five_hour,omitempty"`
	Requests map[string][]RequestCount `json:"requests,omitempty"`
}

// StartQuotaHistory loads what was saved at path and gives each account its
// last readings and recent request counts back, then records them every ten
// minutes until ctx ends or StopQuotaHistory runs.
func (m *Manager) StartQuotaHistory(ctx context.Context, path string) {
	m.StopQuotaHistory()
	history := &quotaHistory{path: path, accounts: map[string][]QuotaReading{}, done: make(chan struct{})}
	if errLoad := history.load(); errLoad != nil {
		log.Warnf("quota history starts empty: %v", errLoad)
	}
	ctx, history.stop = context.WithCancel(ctx)
	m.mu.Lock()
	m.quotaHistory = history
	// Routing and the dashboard carry on from each account's last recorded
	// readings until the provider sends newer ones.
	now := time.Now()
	for _, auth := range m.auths {
		if auth == nil {
			continue
		}
		auth.restoreRecentRequests(history.requests[auth.Index], now)
		series := history.accounts[auth.Index]
		if len(series) == 0 {
			continue
		}
		last := series[len(series)-1]
		var fiveHour *QuotaWindow
		if window, ok := history.fiveHour[auth.Index]; ok {
			fiveHour = &window
		}
		if signals := quotaSignals(auth.Provider, last.Weekly, fiveHour); signals != nil {
			auth.Quota = mergeQuotaObservation(auth.Quota, QuotaState{ObservedAt: time.Unix(last.At, 0), Signals: signals})
		}
	}
	m.mu.Unlock()

	go func() {
		defer close(history.done)
		ticker := time.NewTicker(quotaHistoryInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				m.recordQuotaHistory(history, time.Now())
				return
			case now := <-ticker.C:
				m.recordQuotaHistory(history, now)
			}
		}
	}()
}

// StopQuotaHistory records one last time, saves the history and stops recording.
func (m *Manager) StopQuotaHistory() {
	m.mu.Lock()
	history := m.quotaHistory
	m.quotaHistory = nil
	m.mu.Unlock()
	if history == nil {
		return
	}
	history.stop()
	<-history.done
	// A stop signal ends the recorder while the server is still finishing
	// requests, so what they brought has to be saved here.
	m.recordQuotaHistory(history, time.Now())
}

// QuotaHistory returns each account's readings, oldest first and keyed by auth
// index. The last one is the account's current reading whenever it has one.
func (m *Manager) QuotaHistory() map[string][]QuotaReading {
	current := m.quotaReadings()
	m.mu.RLock()
	history := m.quotaHistory
	m.mu.RUnlock()
	accounts := map[string][]QuotaReading{}
	if history != nil {
		history.mu.Lock()
		for index, series := range history.accounts {
			accounts[index] = slices.Clone(series)
		}
		history.mu.Unlock()
	}
	for index, reading := range current {
		if reading != nil && quotaChanged(accounts[index], *reading) {
			accounts[index] = append(accounts[index], *reading)
		}
	}
	return accounts
}

func (m *Manager) recordQuotaHistory(history *quotaHistory, now time.Time) {
	history.record(m.quotaReadings(), now)
	history.keep(m.recentState(now))
	if errSave := history.save(); errSave != nil {
		log.Warnf("quota history was not saved: %v", errSave)
	}
}

// recentState returns what an account row shows beyond its weekly reading, for
// the accounts quotaReadings covers: the five-hour reading of each account
// that has one, and the recent request counts of each that has any.
func (m *Manager) recentState(now time.Time) (map[string]QuotaWindow, map[string][]RequestCount) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	fiveHour := map[string]QuotaWindow{}
	requests := map[string][]RequestCount{}
	for _, auth := range m.auths {
		if auth == nil || auth.Index == "" || !ProviderSupportsQuotaObservation(auth.Provider) {
			continue
		}
		if window, ok := auth.readQuotaWindow(fiveHourWindow); ok {
			fiveHour[auth.Index] = window
		}
		if counts := auth.recentRequestCounts(now); len(counts) > 0 {
			requests[auth.Index] = counts
		}
	}
	return fiveHour, requests
}

// quotaReadings returns the current reading of every account whose provider
// reports quota, keyed by auth index. An account with no reading yet maps to nil.
func (m *Manager) quotaReadings() map[string]*QuotaReading {
	m.mu.RLock()
	defer m.mu.RUnlock()
	readings := make(map[string]*QuotaReading)
	for _, auth := range m.auths {
		if auth == nil || auth.Index == "" || !ProviderSupportsQuotaObservation(auth.Provider) {
			continue
		}
		readings[auth.Index] = nil
		if reading, ok := auth.quotaReading(); ok {
			readings[auth.Index] = &reading
		}
	}
	return readings
}

// quotaChanged reports whether reading is newer than the series and says
// something its last entry does not.
func quotaChanged(series []QuotaReading, reading QuotaReading) bool {
	if len(series) == 0 {
		return true
	}
	last := series[len(series)-1]
	return reading.At > last.At && reading.Weekly != last.Weekly
}

// record appends each reading that changed since the account's last one, then
// drops what a view of the past week can no longer show.
func (h *quotaHistory) record(current map[string]*QuotaReading, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for index, reading := range current {
		if reading != nil && quotaChanged(h.accounts[index], *reading) {
			h.accounts[index] = append(h.accounts[index], *reading)
			h.dirty = true
		}
	}
	cutoff := now.Add(-quotaHistoryRetention).Unix()
	for index, series := range h.accounts {
		// The newest reading from before the week began is the level the week starts at.
		first := 0
		for first+1 < len(series) && series[first+1].At <= cutoff {
			first++
		}
		_, exists := current[index]
		switch {
		case len(series) == 0, !exists && series[len(series)-1].At <= cutoff:
			// A removed account keeps its week of history in case it comes back.
			delete(h.accounts, index)
		case first > 0:
			h.accounts[index] = slices.Clone(series[first:])
		default:
			continue
		}
		h.dirty = true
	}
}

// keep replaces the five-hour readings and request counts with the current ones.
// Neither is a history: a restart only needs the last of each.
func (h *quotaHistory) keep(fiveHour map[string]QuotaWindow, requests map[string][]RequestCount) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if maps.Equal(h.fiveHour, fiveHour) && maps.EqualFunc(h.requests, requests, slices.Equal[[]RequestCount]) {
		return
	}
	h.fiveHour, h.requests = fiveHour, requests
	h.dirty = true
}

// RequestCount is the attempts one ten-minute interval saw.
type RequestCount struct {
	// At is the Unix second the interval began.
	At      int64 `json:"at"`
	Success int64 `json:"success,omitempty"`
	Failed  int64 `json:"failed,omitempty"`
}

// recentRequestCounts returns the intervals RecentRequestsSnapshot would show
// that counted an attempt, oldest first.
func (a *Auth) recentRequestCounts(now time.Time) []RequestCount {
	var counts []RequestCount
	current := recentRequestBucketID(now)
	for id := current - recentRequestBucketCount + 1; id <= current; id++ {
		bucket := a.recentRequests.buckets[recentRequestBucketIndex(id)]
		if bucket.bucketID == id && bucket.success+bucket.failed > 0 {
			counts = append(counts, RequestCount{At: id * recentRequestBucketSeconds, Success: bucket.success, Failed: bucket.failed})
		}
	}
	return counts
}

// restoreRecentRequests puts back the saved intervals RecentRequestsSnapshot
// can still show. An interval that has counted since keeps its own count.
func (a *Auth) restoreRecentRequests(counts []RequestCount, now time.Time) {
	current := recentRequestBucketID(now)
	for _, count := range counts {
		id := count.At / recentRequestBucketSeconds
		if id <= current-recentRequestBucketCount || id > current {
			continue
		}
		bucket := &a.recentRequests.buckets[recentRequestBucketIndex(id)]
		if bucket.bucketID != id {
			*bucket = recentRequestBucket{bucketID: id, success: count.Success, failed: count.Failed}
		}
	}
}

func (h *quotaHistory) load() error {
	data, errRead := os.ReadFile(h.path)
	if errors.Is(errRead, os.ErrNotExist) {
		return nil
	}
	if errRead != nil {
		return fmt.Errorf("read %s: %w", h.path, errRead)
	}
	var file quotaHistoryFile
	if errParse := json.Unmarshal(data, &file); errParse != nil {
		return fmt.Errorf("parse %s: %w", h.path, errParse)
	}
	if file.Version != quotaHistoryVersion {
		return fmt.Errorf("%s has unsupported version %d", h.path, file.Version)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for index, series := range file.Accounts {
		if len(series) > 0 {
			h.accounts[index] = series
		}
	}
	h.fiveHour, h.requests = file.FiveHour, file.Requests
	return nil
}

func (h *quotaHistory) save() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.dirty {
		return nil
	}
	data, errMarshal := json.Marshal(quotaHistoryFile{Version: quotaHistoryVersion, Accounts: h.accounts, FiveHour: h.fiveHour, Requests: h.requests})
	if errMarshal != nil {
		return fmt.Errorf("encode quota history: %w", errMarshal)
	}
	if errWrite := misc.WriteFileAtomic(h.path, data, 0o600); errWrite != nil {
		return fmt.Errorf("write %s: %w", h.path, errWrite)
	}
	h.dirty = false
	return nil
}
