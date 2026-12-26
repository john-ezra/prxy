package auth

import (
	"time"
)

// CredentialModelID identifies execution state without changing the public or billing model.
func CredentialModelID(model string) string { return canonicalModelKey(model) }

// CredentialModelKeys describes one execution model and its historical storage keys.
type CredentialModelKeys struct {
	Canonical, Current, Legacy, RouteFallback string
}

// ResolveCredentialModelKeys selects the most recently observed state when both
// spellings exist. A route alias can only be a fallback on non-published routes.
func ResolveCredentialModelKeys[T any](provider, execution, route string, states map[string]*T, project func(*T) *ModelState) CredentialModelKeys {
	model := canonicalModelKey(execution)
	key := StoredCredentialModelKey(states, model)
	keys := CredentialModelKeys{Canonical: key, Current: key}
	if requested := canonicalModelKey(route); requested != "" && !sameCanonicalModelKey(requested, model) {
		keys.RouteFallback = StoredCredentialModelKey(states, requested)
	}
	return keys
}

// A registered bare key may be an independent SDK route or a published alias
// for another source. Such a row is not a historical spelling of execution.
func resolveAuthModelKeys[T any](a *Auth, execution string, states map[string]*T, project func(*T) *ModelState) CredentialModelKeys {
	keys := ResolveCredentialModelKeys(a.Provider, execution, "", states, project)
	return keys
}

func newerCredentialModelState(old, current *ModelState) bool {
	a, b := old.LastObservedAt, current.LastObservedAt
	if a.IsZero() || b.IsZero() {
		a, b = old.UpdatedAt, current.UpdatedAt
		// Older reset-only records sometimes used the reset time as UpdatedAt.
		if old.LastObservedAt.IsZero() && a.Equal(old.QuotaResetAt) {
			a = time.Time{}
		}
		if current.LastObservedAt.IsZero() && b.Equal(current.QuotaResetAt) {
			b = time.Time{}
		}
	}
	// Reset is a watermark only for quota-derived failures. A model 403 can
	// predate a reset and still carry its original independent deadline.
	if !current.QuotaResetAt.IsZero() && !a.After(current.QuotaResetAt) && quotaOnlyModel(old) {
		return false
	}
	if !old.QuotaResetAt.IsZero() && !b.After(old.QuotaResetAt) && quotaOnlyModel(current) {
		return true
	}
	return a.After(b)
}

func quotaOnlyModel(s *ModelState) bool {
	return s.Quota.Reason != "cloudflare challenge" && (s.Quota.Exceeded || !s.Quota.NextRecoverAt.IsZero()) &&
		(s.LastError == nil || isQuotaCooldownResultError(s.LastError))
}

func StoredCredentialModelKey[T any](states map[string]*T, model string) string {
	if model == "" || states[model] != nil {
		return model
	}
	best := ""
	for key, state := range states {
		if state != nil && sameCanonicalModelKey(key, model) && (best == "" || key < best) {
			best = key
		}
	}
	if best != "" {
		return best
	}
	return model
}

func (k CredentialModelKeys) ResetKeys() []string {
	keys := []string{k.Canonical}
	if k.Legacy != "" {
		keys = append(keys, k.Legacy)
	}
	if k.RouteFallback != "" {
		keys = append(keys, k.RouteFallback)
	}
	return keys
}

// ConsolidateCredentialModelState moves the winning clock and its private cooldown layers together.
func ConsolidateCredentialModelState[T any](keys CredentialModelKeys, states map[string]*T, records []CooldownStateRecord, resetAt func(*T) *time.Time) ([]CooldownStateRecord, bool) {
	if keys.Legacy == "" || states[keys.Legacy] == nil {
		return records, false
	}
	if current, legacy := states[keys.Canonical], states[keys.Legacy]; current != nil && legacy != nil {
		// The winning execution and the latest explicit reset may live in different rows.
		watermark := laterTime(*resetAt(current), *resetAt(legacy))
		*resetAt(states[keys.Current]) = watermark
	}
	if keys.Current == keys.Legacy {
		states[keys.Canonical] = states[keys.Legacy]
	}
	delete(states, keys.Legacy)
	kept := records[:0]
	for _, record := range records {
		if sameCanonicalModelKey(record.Model, keys.Legacy) || sameCanonicalModelKey(record.Model, keys.Canonical) {
			if !sameCanonicalModelKey(record.Model, keys.Current) {
				continue
			}
			record.Model = keys.Canonical
		}
		kept = append(kept, record)
	}
	return kept, true
}

func identityModelState(state *ModelState) *ModelState { return state }
func modelQuotaResetAt(state *ModelState) *time.Time   { return &state.QuotaResetAt }
