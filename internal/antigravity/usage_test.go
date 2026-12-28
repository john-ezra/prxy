package antigravity

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestUsageKeepsSeparateAllowancesAndConvertsRemainingToUsed(t *testing.T) {
	groups, err := parseUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[
		{"buckets":[
			{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.25,"reset_time":"2027-01-01T00:00:00Z"},
			{"id":"gemini-5h","window":"5h","remaining_fraction":0}
		]},
		{"buckets":[
			{"id":"3p-weekly","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
			{"id":"3p-5h","window":"5h","remaining_count":50}
		]}
	]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 2 {
		t.Fatalf("got %d allowances, want two", len(groups))
	}
	for _, g := range groups {
		switch g.ID {
		case "gemini":
			if g.Weekly == nil || *g.Weekly != (auth.QuotaWindow{Used: 75, ResetsAt: 1798761600}) ||
				g.FiveHour == nil || g.FiveHour.Used != 100 {
				t.Fatalf("Gemini got weekly %+v, five-hour %+v", g.Weekly, g.FiveHour)
			}
		case "3p":
			if g.Weekly == nil || *g.Weekly != (auth.QuotaWindow{}) || g.FiveHour != nil {
				t.Fatalf("third-party models got weekly %+v, five-hour %+v", g.Weekly, g.FiveHour)
			}
		default:
			t.Fatalf("unknown group %q", g.ID)
		}
	}
}

// The chart interpolates between readings. A burst after days of inactivity
// belongs to today, even when all the checks before it agreed.
func TestWeeklyHistoryPlacesNewUsageAfterTheLastQuietCheck(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var s snapshot
	record := func(ago time.Duration, used float64) {
		s = s.record([]group{{ID: "gemini", Weekly: &auth.QuotaWindow{Used: used}}}, now.Add(-ago))
	}
	record(96*time.Hour, 10)
	record(72*time.Hour, 10)
	record(10*time.Minute, 10)
	record(0, 54)
	points := s.Groups[0].History
	if len(points) < 2 || points[len(points)-2].At != now.Add(-10*time.Minute).Unix() || points[len(points)-2].Weekly.Used != 10 {
		t.Fatalf("lost the last quiet check before the increase: %+v", points)
	}
}

func TestMissingGroupKeepsItsHistoryWithoutReportingOldLimits(t *testing.T) {
	now := time.Unix(1800000000, 0)
	gemini := group{ID: "gemini", Weekly: &auth.QuotaWindow{Used: 22}}
	first := group{ID: "3p", Weekly: &auth.QuotaWindow{Used: 25}}
	m := &Monitor{}
	m.latest = m.latest.record([]group{gemini, first}, now)
	m.latest = m.latest.record([]group{gemini}, now.Add(time.Hour))
	if current, _ := m.Latest(); len(current.Groups) != 1 || current.Groups[0].ID != "gemini" {
		t.Fatal("reported an allowance missing from the latest reading")
	}
	next := group{ID: "3p", Weekly: &auth.QuotaWindow{Used: 35}}
	m.latest = m.latest.record([]group{next}, now.Add(2*time.Hour))
	current, _ := m.Latest()
	history := current.Groups[0].History
	if len(history) != 2 || history[0].Weekly.Used != 25 || history[1].Weekly.Used != 35 {
		t.Fatalf("third-party history after the group returned: %+v", history)
	}
}
