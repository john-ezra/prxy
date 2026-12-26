package auth

import (
	"fmt"
	"testing"
	"time"
)

func TestMergeModelStatePreservesIndependentOutcome(t *testing.T) {
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	older := &ModelState{Status: StatusError, Unavailable: true, UpdatedAt: at, LastObservedAt: at,
		LastError: &Error{HTTPStatus: 403}, NextRetryAfter: at.Add(30 * time.Minute)}
	newer := &ModelState{Status: StatusError, Unavailable: true, UpdatedAt: at.Add(time.Minute), LastObservedAt: at.Add(time.Minute),
		LastError: &Error{HTTPStatus: 404}, NextRetryAfter: at.Add(12 * time.Hour)}
	for _, tc := range []struct {
		name        string
		wrapNewer   bool
		shadowClock bool
		success     bool
		olderLonger bool
		reset       bool
	}{
		{name: "unwrapped newer failure"},
		{name: "wrapped newer failure", wrapNewer: true},
		{name: "independent shadow clock", wrapNewer: true, shadowClock: true},
		{name: "unwrapped newer success", success: true},
		{name: "wrapped newer success", wrapNewer: true, success: true},
		{name: "older longer failure", olderLonger: true},
		{name: "older longer wrapped failure", olderLonger: true, wrapNewer: true},
		{name: "success clears older longer failure", olderLonger: true, success: true},
		{name: "wrapped success clears older longer failure", olderLonger: true, success: true, wrapNewer: true},
		{name: "reset retains independent failure", reset: true},
		{name: "wrapped reset retains independent failure", reset: true, wrapNewer: true},
	} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reverse=%t", tc.name, reverse), func(t *testing.T) {
				oldOwn, newOwn := older.Clone(), newer.Clone()
				if tc.olderLonger {
					oldOwn.LastError, oldOwn.NextRetryAfter = &Error{HTTPStatus: 404}, at.Add(12*time.Hour)
					newOwn.LastError, newOwn.NextRetryAfter = &Error{HTTPStatus: 403}, at.Add(30*time.Minute)
				}
				oldState, newState := oldOwn.Clone(), newOwn.Clone()
				oldState.credentialQuotaShadow = oldOwn.Clone()
				oldState.credentialQuotaPropagated = true
				oldState.AccountEventAt = at.Add(3 * time.Minute)
				oldState.Quota = QuotaState{Exceeded: true, Reason: "credential_quota", NextRecoverAt: at.Add(10 * time.Minute)}
				if tc.success || tc.reset {
					resetModelState(newState, newer.UpdatedAt)
					if tc.reset {
						newState.QuotaResetAt = newState.UpdatedAt.Add(time.Minute)
					}
				}
				if tc.wrapNewer {
					if !tc.success && !tc.reset {
						newState.credentialQuotaShadow = newOwn.Clone()
					}
					newState.credentialQuotaPropagated = true
					newState.Status, newState.Unavailable = StatusError, true
					newState.AccountEventAt = at.Add(2 * time.Minute)
					newState.Quota = oldState.Quota.Clone()
					if tc.shadowClock {
						newState.UpdatedAt, newState.LastObservedAt = time.Time{}, time.Time{}
					}
				}
				target, source := oldState, newState
				if reverse {
					target, source = source, target
				}
				merged := mergeModelState(target, source)
				releaseModelWrap(merged, at.Add(4*time.Minute))
				if tc.success {
					if merged.Unavailable || merged.LastError != nil || !merged.NextRetryAfter.IsZero() {
						t.Fatalf("older failure replaced newer success: %+v", merged)
					}
				} else {
					want := newOwn
					if tc.olderLonger || tc.reset {
						want = oldOwn
					}
					if !merged.NextRetryAfter.Equal(want.NextRetryAfter) || merged.LastError == nil || merged.LastError.HTTPStatus != want.LastError.HTTPStatus {
						t.Fatalf("longer independent failure changed: %+v", merged)
					}
				}
			})
		}
	}
}
