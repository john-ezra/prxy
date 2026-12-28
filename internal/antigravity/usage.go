// Package antigravity reads subscription limits through the official local CLI.
// The CLI owns the sign-in. No Google account enters the proxy's account store.
package antigravity

import (
	"context"
	"errors"
	"math"
	"os/exec"
	"strings"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// group is one allowance shared by several models.
type group struct {
	ID       string              `json:"id"`
	FiveHour *auth.QuotaWindow   `json:"five_hour,omitempty"`
	Weekly   *auth.QuotaWindow   `json:"weekly,omitempty"`
	History  []auth.QuotaReading `json:"history,omitempty"`
}

func (g group) hasLimits() bool {
	return g.FiveHour != nil || g.Weekly != nil
}

func readUsage(ctx context.Context) ([]group, error) {
	cmd := exec.CommandContext(ctx, "agy", "usage", "--json")
	cmd.Env = append(cmd.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	data, errRun := cmd.Output()
	// CLI diagnostics and the raw response can contain account details.
	if errors.Is(errRun, exec.ErrNotFound) {
		return nil, errors.New("Prxy could not find agy on its PATH.")
	}
	if errRun != nil {
		return nil, errors.New("Antigravity usage check failed. Run agy usage as the user running Prxy to check the sign-in.")
	}
	return parseUsage(data)
}

func parseUsage(data []byte) ([]group, error) {
	if !ojson.ValidBytes(data) || ojson.GetBytes(data, "status").String() != "SUCCESS" {
		return nil, errors.New("Antigravity could not report usage. Check your agy version and sign-in.")
	}

	// A plan can omit a window or report other limits, such as credits.
	// Read buckets independently and keep only shared percentage limits.
	gemini, other := group{ID: "gemini"}, group{ID: "3p"}
	for _, models := range ojson.GetBytes(data, "command.data.groups").Array() {
		for _, bucket := range models.Get("buckets").Array() {
			remaining := bucket.Get("remaining_fraction")
			if remaining.Type != ojson.Number || remaining.Float() < 0 || remaining.Float() > 1 {
				continue
			}
			id, _, _ := strings.Cut(bucket.Get("id").String(), "-")
			var dest *group
			switch id {
			case gemini.ID:
				dest = &gemini
			case other.ID:
				dest = &other
			default:
				continue
			}
			window := &auth.QuotaWindow{Used: math.Round((1-remaining.Float())*10000) / 100}
			// An unused window can have the Unix epoch in place of a reset.
			if at, err := time.Parse(time.RFC3339, bucket.Get("reset_time").String()); err == nil && at.Unix() > 0 {
				window.ResetsAt = at.Unix()
			}
			switch bucket.Get("window").String() {
			case "5h":
				dest.FiveHour = window
			case "weekly":
				dest.Weekly = window
			}
		}
	}
	var groups []group
	for _, g := range []group{gemini, other} {
		if g.hasLimits() {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return nil, errors.New("Antigravity reported no five-hour or weekly quotas for this sign-in.")
	}
	return groups, nil
}
