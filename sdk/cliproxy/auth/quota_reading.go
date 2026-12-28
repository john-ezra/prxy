package auth

import (
	"math"
	"strconv"
	"time"
)

// QuotaWindow is one rolling limit as the provider last reported it.
type QuotaWindow struct {
	// Used is the percent of the window's allowance already spent.
	Used float64 `json:"used"`
	// ResetsAt is the Unix second the window ends. Zero means the provider gave none.
	ResetsAt int64 `json:"resets_at,omitempty"`
}

// QuotaReading is an account's weekly quota at one moment.
type QuotaReading struct {
	// At is the Unix second the reading arrived.
	At     int64       `json:"at"`
	Weekly QuotaWindow `json:"weekly"`
}

// The account-wide windows both providers report.
const (
	fiveHourWindow = 5 * time.Hour
	weeklyWindow   = 7 * 24 * time.Hour
)

func quotaUsage(raw string, scale float64) float64 {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || !(value >= 0) || math.IsInf(value, 0) {
		return -1
	}
	return value * scale
}

func claudeQuotaWindow(signals map[string]string, name, claim string) (float64, time.Time) {
	prefix := "Anthropic-Ratelimit-Unified-" + name + "-"
	raw := signals[prefix+"Reset"]
	if raw == "" && signals["Anthropic-Ratelimit-Unified-Representative-Claim"] == claim {
		raw = signals["Anthropic-Ratelimit-Unified-Reset"]
	}
	reset, _ := parseTimeValue(raw)
	return quotaUsage(signals[prefix+"Utilization"], 100), reset
}

// quotaWindow reads one account-wide window from the last quota snapshot.
// Model-specific limits and retry cooldowns can all reset independently. used
// is negative when the provider sent no usage, and reset is zero when it sent
// no reset time.
func (a *Auth) quotaWindow(length time.Duration) (used float64, reset time.Time) {
	signals := a.Quota.Signals
	used = -1
	switch canonicalSchedulingProvider(a.Provider) {
	case "claude":
		if length == fiveHourWindow {
			return claudeQuotaWindow(signals, "5h", "five_hour")
		}
		return claudeQuotaWindow(signals, "7d", "seven_day")
	case "codex":
		// Some plans put the weekly limit in the primary slot, others in the secondary.
		minutes := strconv.FormatInt(int64(length/time.Minute), 10)
		for _, prefix := range []string{"X-Codex-Primary-", "X-Codex-Secondary-"} {
			if signals[prefix+"Window-Minutes"] != minutes {
				continue
			}
			used = quotaUsage(signals[prefix+"Used-Percent"], 1)
			if at, ok := parseTimeValue(signals[prefix+"Reset-At"]); ok && !at.IsZero() {
				return used, at
			}
			seconds, err := strconv.ParseInt(signals[prefix+"Reset-After-Seconds"], 10, 64)
			if err == nil && seconds > 0 && seconds <= int64(length/time.Second) && !a.Quota.ObservedAt.IsZero() {
				// Keep the same precision as Reset-At so receipt jitter cannot break ties.
				return used, time.Unix(a.Quota.ObservedAt.Unix()+seconds, 0)
			}
		}
	}
	return used, time.Time{}
}

// weeklyQuotaReset is when the account-wide seven-day window ends.
func (a *Auth) weeklyQuotaReset() time.Time {
	_, reset := a.quotaWindow(weeklyWindow)
	return reset
}

// quotaReading turns the last quota snapshot into a reading. It reports false
// when the snapshot holds no weekly usage.
func (a *Auth) quotaReading() (QuotaReading, bool) {
	weekly, ok := a.readQuotaWindow(weeklyWindow)
	if !ok || a.Quota.ObservedAt.IsZero() {
		return QuotaReading{}, false
	}
	return QuotaReading{At: a.Quota.ObservedAt.Unix(), Weekly: weekly}, true
}

// readQuotaWindow reads one window from the last quota snapshot, rounded as it
// is stored. It reports false when the snapshot holds no usage for the window.
func (a *Auth) readQuotaWindow(length time.Duration) (QuotaWindow, bool) {
	return roundedQuotaWindow(a.quotaWindow(length))
}

func roundedQuotaWindow(used float64, reset time.Time) (QuotaWindow, bool) {
	if used < 0 {
		return QuotaWindow{}, false
	}
	window := QuotaWindow{Used: math.Round(used*100) / 100}
	if reset.Unix() > 0 {
		window.ResetsAt = reset.Unix()
	}
	return window, true
}

// quotaSignals writes stored windows as the signals quotaWindow reads them
// back from, so a recorded reading can stand in for the provider's last
// response. It returns nil for a provider that reports no quota.
func quotaSignals(provider string, weekly QuotaWindow, fiveHour *QuotaWindow) map[string]string {
	provider = canonicalSchedulingProvider(provider)
	if provider != "claude" && provider != "codex" {
		return nil
	}
	signals := map[string]string{}
	write := func(window QuotaWindow, claude, codex, minutes string) {
		hundredths := math.Round(window.Used * 100)
		reset := claude + "Reset"
		if provider == "claude" {
			// Claude reports the fraction used.
			signals[claude+"Utilization"] = strconv.FormatFloat(hundredths/1e4, 'f', -1, 64)
		} else {
			signals[codex+"Window-Minutes"] = minutes
			signals[codex+"Used-Percent"] = strconv.FormatFloat(hundredths/100, 'f', -1, 64)
			reset = codex + "Reset-At"
		}
		if window.ResetsAt > 0 {
			signals[reset] = strconv.FormatInt(window.ResetsAt, 10)
		}
	}
	write(weekly, "Anthropic-Ratelimit-Unified-7d-", "X-Codex-Secondary-", "10080")
	if fiveHour != nil {
		write(*fiveHour, "Anthropic-Ratelimit-Unified-5h-", "X-Codex-Primary-", "300")
	}
	return signals
}
