package lithium

import (
	"math"
	"testing"
)

// A cost read in the wrong unit, or Claude's tokens counted a second time,
// would look like any other figure in the dashboard.
func TestReportBecomesAntigravityCountsPricedInDollars(t *testing.T) {
	entries, _, err := parse([]byte(`{"used":[
		{"hour":1798340400,"provider":"claude","model":"claude-opus-5-6","tokens":{"input":9,"cache_read":9,"cache_write":9,"output":9},
			"cost":{"input":9,"cache_read":9,"cache_write":9,"output":9,"unsplit":0,"saved":0}},
		{"hour":1798340400,"provider":"antigravity","model":"gemini-4-neon","tokens":{"input":1000000,"cache_read":2000000,"cache_write":0,"output":100000,"thinking":80000},
			"cost":{"input":3000000000,"cache_read":300000000,"cache_write":0,"output":1500000000,"unsplit":0,"saved":5700000000}},
		{"hour":1798336800,"provider":"antigravity","model":"gemini-next","tokens":{"input":5,"cache_read":0,"cache_write":0,"output":7}}
	]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want Antigravity's two", len(entries))
	}
	unpriced, priced := entries[0], entries[1]
	if unpriced.Model != "gemini-next" || unpriced.At != 1798336800 || unpriced.Input != 5 || unpriced.Output != 7 || unpriced.Cost != nil {
		t.Fatalf("the earlier hour, which Lithium has no price for: %+v", unpriced)
	}
	if priced.Provider != "antigravity" || priced.Model != "gemini-4-neon" || priced.Input != 1000000 || priced.CacheRead != 2000000 || priced.Output != 100000 {
		t.Fatalf("counts of the priced hour: %+v", priced)
	}
	if priced.Cost == nil || math.Abs(*priced.Cost-4.8) > 1e-9 || priced.CostByKind == nil || math.Abs(priced.CostByKind.CacheRead-0.3) > 1e-9 {
		t.Fatalf("cost of the priced hour: %v, by kind %+v", priced.Cost, priced.CostByKind)
	}
}
