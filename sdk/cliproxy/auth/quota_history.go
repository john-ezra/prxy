package auth

import (
	"context"
	"errors"
	"fmt"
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

// quotaHistory keeps a week of quota readings for each account, oldest first
// and keyed by auth index, and saves them to one file so they outlive a restart.
type quotaHistory struct {
	mu       sync.Mutex
	path     string
	accounts map[string][]QuotaReading
	dirty    bool
	stop     context.CancelFunc
	done     chan struct{}
}

type quotaHistoryFile struct {
	Version  int                       `json:"version"`
	Accounts map[string][]QuotaReading `json:"accounts"`
}

// StartQuotaHistory loads the readings saved at path and gives each account
// its last one back, then records each account's reading every ten minutes
// until ctx ends or StopQuotaHistory runs.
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
	// reading until the provider sends a newer one.
	for _, auth := range m.auths {
		if auth == nil {
			continue
		}
		series := history.accounts[auth.Index]
		if len(series) == 0 {
			continue
		}
		last := series[len(series)-1]
		if signals := last.signals(auth.Provider); signals != nil {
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

// StopQuotaHistory records one last reading, saves the history and stops recording.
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
	if errSave := history.save(); errSave != nil {
		log.Warnf("quota history was not saved: %v", errSave)
	}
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
	return nil
}

func (h *quotaHistory) save() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.dirty {
		return nil
	}
	data, errMarshal := json.Marshal(quotaHistoryFile{Version: quotaHistoryVersion, Accounts: h.accounts})
	if errMarshal != nil {
		return fmt.Errorf("encode quota history: %w", errMarshal)
	}
	if errWrite := misc.WriteFileAtomic(h.path, data, 0o600); errWrite != nil {
		return fmt.Errorf("write %s: %w", h.path, errWrite)
	}
	h.dirty = false
	return nil
}
