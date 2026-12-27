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

// weeklyQuota reads the account-wide seven-day window from the last quota
// snapshot. Shorter windows, model-specific limits and retry cooldowns can all
// reset independently. used is negative when the provider sent no usage, and
// reset is zero when it sent no reset time.
func (a *Auth) weeklyQuota() (used float64, reset time.Time) {
	signals := a.Quota.Signals
	usage := func(raw string, scale float64) float64 {
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(value >= 0) || math.IsInf(value, 0) {
			return -1
		}
		return value * scale
	}
	used = -1
	switch canonicalSchedulingProvider(a.Provider) {
	case "claude":
		raw := signals["Anthropic-Ratelimit-Unified-7d-Reset"]
		if raw == "" && signals["Anthropic-Ratelimit-Unified-Representative-Claim"] == "seven_day" {
			raw = signals["Anthropic-Ratelimit-Unified-Reset"]
		}
		reset, _ = parseTimeValue(raw)
		return usage(signals["Anthropic-Ratelimit-Unified-7d-Utilization"], 100), reset
	case "codex":
		// Some plans put the weekly limit in the primary slot, others in the secondary.
		for _, prefix := range []string{"X-Codex-Primary-", "X-Codex-Secondary-"} {
			if signals[prefix+"Window-Minutes"] != "10080" {
				continue
			}
			used = usage(signals[prefix+"Used-Percent"], 1)
			if at, ok := parseTimeValue(signals[prefix+"Reset-At"]); ok && !at.IsZero() {
				return used, at
			}
			seconds, err := strconv.ParseInt(signals[prefix+"Reset-After-Seconds"], 10, 64)
			if err == nil && seconds > 0 && seconds <= 7*24*60*60 && !a.Quota.ObservedAt.IsZero() {
				// Keep the same precision as Reset-At so receipt jitter cannot break ties.
				return used, time.Unix(a.Quota.ObservedAt.Unix()+seconds, 0)
			}
		}
	}
	return used, time.Time{}
}

// weeklyQuotaReset is when the account-wide seven-day window ends.
func (a *Auth) weeklyQuotaReset() time.Time {
	_, reset := a.weeklyQuota()
	return reset
}

// quotaReading turns the last quota snapshot into a reading. It reports false
// when the snapshot holds no weekly usage.
func (a *Auth) quotaReading() (QuotaReading, bool) {
	used, reset := a.weeklyQuota()
	if used < 0 || a.Quota.ObservedAt.IsZero() {
		return QuotaReading{}, false
	}
	reading := QuotaReading{At: a.Quota.ObservedAt.Unix(), Weekly: QuotaWindow{Used: math.Round(used*100) / 100}}
	if reset.Unix() > 0 {
		reading.Weekly.ResetsAt = reset.Unix()
	}
	return reading, true
}

// signals writes the reading as the signals weeklyQuota reads it back from, so
// a recorded reading can stand in for the provider's last response. It returns
// nil for a provider that reports no quota.
func (r QuotaReading) signals(provider string) map[string]string {
	hundredths := math.Round(r.Weekly.Used * 100)
	var signals map[string]string
	var reset string
	switch canonicalSchedulingProvider(provider) {
	case "claude":
		// Claude reports the fraction used.
		signals = map[string]string{"Anthropic-Ratelimit-Unified-7d-Utilization": strconv.FormatFloat(hundredths/1e4, 'f', -1, 64)}
		reset = "Anthropic-Ratelimit-Unified-7d-Reset"
	case "codex":
		signals = map[string]string{
			"X-Codex-Secondary-Window-Minutes": "10080",
			"X-Codex-Secondary-Used-Percent":   strconv.FormatFloat(hundredths/100, 'f', -1, 64),
		}
		reset = "X-Codex-Secondary-Reset-At"
	}
	if signals != nil && r.Weekly.ResetsAt > 0 {
		signals[reset] = strconv.FormatInt(r.Weekly.ResetsAt, 10)
	}
	return signals
}
