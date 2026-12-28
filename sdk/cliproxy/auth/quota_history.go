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
	accounts quotaSeries
	fable    quotaSeries
	fiveHour map[string]QuotaWindow
	requests map[string][]RequestCount
	dirty    bool
	stop     context.CancelFunc
	done     chan struct{}
}

// New fields are optional so older files and builds keep their account history.
type quotaHistoryFile struct {
	Version  int                       `json:"version"`
	Accounts quotaSeries               `json:"accounts"`
	Fable    quotaSeries               `json:"fable,omitempty"`
	FiveHour map[string]QuotaWindow    `json:"five_hour,omitempty"`
	Requests map[string][]RequestCount `json:"requests,omitempty"`
}

// StartQuotaHistory loads what was saved at path and gives each account its
// last readings and recent request counts back, then records them every ten
// minutes until ctx ends or StopQuotaHistory runs.
func (m *Manager) StartQuotaHistory(ctx context.Context, path string) {
	m.StopQuotaHistory()
	history := &quotaHistory{path: path, accounts: quotaSeries{}, fable: quotaSeries{}, done: make(chan struct{})}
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
		if series := history.fable[auth.Index]; len(series) > 0 && series[len(series)-1].At > auth.lastFable.At {
			auth.lastFable = series[len(series)-1]
		}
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
	accounts, _ := m.QuotaHistories()
	return accounts
}

// QuotaHistories returns the account-wide and Fable readings separately.
// Each series ends at its own latest observation.
func (m *Manager) QuotaHistories() (accounts, fable map[string][]QuotaReading) {
	current, currentFable := m.quotaReadings()
	m.mu.RLock()
	history := m.quotaHistory
	m.mu.RUnlock()
	var recorded, recordedFable quotaSeries
	if history != nil {
		history.mu.Lock()
		defer history.mu.Unlock()
		recorded, recordedFable = history.accounts, history.fable
	}
	return recorded.snapshot(current), recordedFable.snapshot(currentFable)
}

type quotaSeries map[string][]QuotaReading

func (s quotaSeries) snapshot(current map[string]*QuotaReading) quotaSeries {
	result := make(quotaSeries, len(s))
	for index, series := range s {
		result[index] = slices.Clone(series)
	}
	result.appendChanges(current)
	return result
}

func (m *Manager) recordQuotaHistory(history *quotaHistory, now time.Time) {
	current, fable := m.quotaReadings()
	history.record(current, fable, now)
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
func (m *Manager) quotaReadings() (accounts, fable map[string]*QuotaReading) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	accounts = make(map[string]*QuotaReading)
	fable = make(map[string]*QuotaReading)
	for _, auth := range m.auths {
		if auth == nil || auth.Index == "" || !ProviderSupportsQuotaObservation(auth.Provider) {
			continue
		}
		accounts[auth.Index] = nil
		if reading, ok := auth.quotaReading(); ok {
			accounts[auth.Index] = &reading
		}
		if auth.lastFable.At > 0 {
			reading := auth.lastFable
			fable[auth.Index] = &reading
		}
	}
	return accounts, fable
}

func (s quotaSeries) appendChanges(current map[string]*QuotaReading) bool {
	changed := false
	for index, reading := range current {
		if reading == nil {
			continue
		}
		series := s[index]
		if len(series) > 0 {
			last := series[len(series)-1]
			if reading.At <= last.At || reading.Weekly == last.Weekly {
				continue
			}
		}
		s[index] = append(series, *reading)
		changed = true
	}
	return changed
}

func (h *quotaHistory) record(accounts, fable map[string]*QuotaReading, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cutoff := now.Add(-quotaHistoryRetention).Unix()
	if h.accounts.record(accounts, cutoff) {
		h.dirty = true
	}
	if h.fable.record(fable, cutoff) {
		h.dirty = true
	}
}

func (s quotaSeries) record(current map[string]*QuotaReading, cutoff int64) bool {
	changed := s.appendChanges(current)
	for index, series := range s {
		// The newest reading from before the week began is the level the week starts at.
		first := 0
		for first+1 < len(series) && series[first+1].At <= cutoff {
			first++
		}
		_, exists := current[index]
		switch {
		case len(series) == 0, !exists && series[len(series)-1].At <= cutoff:
			// A removed account keeps its week of history in case it comes back.
			delete(s, index)
		case first > 0:
			s[index] = slices.Clone(series[first:])
		default:
			continue
		}
		changed = true
	}
	return changed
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
	if file.Accounts != nil {
		h.accounts = file.Accounts
	}
	if file.Fable != nil {
		h.fable = file.Fable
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
	data, errMarshal := json.Marshal(quotaHistoryFile{Version: quotaHistoryVersion, Accounts: h.accounts, Fable: h.fable, FiveHour: h.fiveHour, Requests: h.requests})
	if errMarshal != nil {
		return fmt.Errorf("encode quota history: %w", errMarshal)
	}
	if errWrite := misc.WriteFileAtomic(h.path, data, 0o600); errWrite != nil {
		return fmt.Errorf("write %s: %w", h.path, errWrite)
	}
	h.dirty = false
	return nil
}
