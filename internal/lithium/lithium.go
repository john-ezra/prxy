// Package lithium reads the tokens Lithium counted for Antigravity through its
// local CLI. Antigravity's requests never pass through the proxy, so the only
// count of them on this machine is Lithium's, which runs the threads that make them.
package lithium

import (
	"cmp"
	"context"
	"errors"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/tokenusage"
)

const (
	// provider is the one whose counts are read. Lithium reports Claude and
	// Codex too, which the proxy has already counted as it carried them.
	provider = "antigravity"
	// maxAge is how old a reading can be before a request for it starts a check.
	maxAge = time.Minute
	// patience is how long that request waits for the check it started. A
	// slower check leaves it the last reading, and holds up no other request.
	patience = 3 * time.Second
	// limit ends a check that never answers, so the next request can say so and try again.
	limit = 30 * time.Second
)

type monitor struct {
	ctx      context.Context
	stop     context.CancelFunc
	mu       sync.Mutex
	checking chan struct{}
	checked  time.Time
	entries  []tokenusage.Entry
	warning  string
}

var (
	mu      sync.Mutex
	running *monitor
)

// Enable turns reading on or off. Turning it off ends a check in flight and
// forgets the last reading.
func Enable(on bool) {
	mu.Lock()
	defer mu.Unlock()
	if on == (running != nil) {
		return
	}
	if !on {
		running.stop()
		running = nil
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	running = &monitor{ctx: ctx, stop: stop}
}

// Since returns what Lithium counted for Antigravity in every hour that began
// at from or later, oldest first, and whether reading is on. The warning says
// why the counts are old or what they leave out. Nothing is read while nobody asks.
func Since(ctx context.Context, from time.Time) (entries []tokenusage.Entry, warning string, on bool) {
	mu.Lock()
	m := running
	mu.Unlock()
	if m == nil {
		return nil, "", false
	}
	m.refresh(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	start := slices.IndexFunc(m.entries, func(entry tokenusage.Entry) bool { return entry.At >= from.Unix() })
	if start >= 0 {
		entries = slices.Clone(m.entries[start:])
	}
	return entries, m.warning, true
}

func (m *monitor) refresh(ctx context.Context) {
	m.mu.Lock()
	if m.checking != nil || time.Since(m.checked) < maxAge {
		m.mu.Unlock()
		return
	}
	done := make(chan struct{})
	m.checking = done
	go m.check()
	m.mu.Unlock()
	wait := time.NewTimer(patience)
	defer wait.Stop()
	select {
	case <-done:
	case <-wait.C:
	case <-ctx.Done():
	}
}

// check keeps the last reading when it fails, as the counts in it still happened.
func (m *monitor) check() {
	ctx, cancel := context.WithTimeout(m.ctx, limit)
	defer cancel()
	entries, warning, err := read(ctx, time.Now().Add(-tokenusage.Retention))
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.checking)
	m.checking, m.checked = nil, time.Now()
	if err != nil {
		m.warning = err.Error()
		return
	}
	m.entries, m.warning = entries, warning
}

func read(ctx context.Context, since time.Time) ([]tokenusage.Entry, string, error) {
	cmd := exec.CommandContext(ctx, "lithium", "usage", "--json", "--since", strconv.FormatInt(since.Unix(), 10))
	// A process the CLI leaves running can hold its output open after it
	// has answered or been ended. The answer is whole once the CLI exits.
	cmd.WaitDelay = time.Second
	data, errRun := cmd.Output()
	// CLI diagnostics can name local paths and machines.
	if errors.Is(errRun, exec.ErrNotFound) {
		return nil, "", errors.New("Prxy could not find lithium on its PATH.")
	}
	if errRun != nil && !errors.Is(errRun, exec.ErrWaitDelay) {
		return nil, "", errors.New("Lithium usage check failed. Run lithium usage --json as the user running Prxy to check that Lithium is running and up to date.")
	}
	return parse(data)
}

// parse reads a usage report into Antigravity's counts, oldest first, with a
// warning naming any machine whose figures Lithium left out.
func parse(data []byte) ([]tokenusage.Entry, string, error) {
	used := ojson.GetBytes(data, "used")
	if !ojson.ValidBytes(data) || !used.IsArray() {
		return nil, "", errors.New("Lithium reported usage in a form Prxy cannot read. Check your Lithium version.")
	}
	var entries []tokenusage.Entry
	for _, row := range used.Array() {
		if row.Get("provider").String() != provider {
			continue
		}
		entry := tokenusage.Entry{
			Key: tokenusage.Key{At: row.Get("hour").Int(), Provider: provider, Model: row.Get("model").String()},
			Tokens: tokenusage.Tokens{
				Input:      row.Get("tokens.input").Int(),
				CacheRead:  row.Get("tokens.cache_read").Int(),
				CacheWrite: row.Get("tokens.cache_write").Int(),
				Output:     row.Get("tokens.output").Int(),
			},
		}
		// Lithium prices its own counts, in billionths of a US dollar, and
		// leaves the cost out where it has no price.
		if cost := row.Get("cost"); cost.Exists() {
			usd := func(kind string) float64 { return cost.Get(kind).Float() / 1e9 }
			costs := tokenusage.Costs{Input: usd("input"), CacheRead: usd("cache_read"), CacheWrite: usd("cache_write"), Output: usd("output")}
			// A cost the provider stated whole belongs to no kind of token.
			total := costs.Input + costs.CacheRead + costs.CacheWrite + costs.Output + usd("unsplit")
			entry.Cost, entry.CostByKind = &total, &costs
		}
		entries = append(entries, entry)
	}
	slices.SortStableFunc(entries, func(a, b tokenusage.Entry) int { return cmp.Compare(a.At, b.At) })

	var missing []string
	for _, machine := range ojson.GetBytes(data, "missing").Array() {
		missing = append(missing, machine.String())
	}
	if len(missing) > 0 {
		return entries, "Lithium has no figures from " + strings.Join(missing, ", ") + ".", nil
	}
	return entries, "", nil
}
