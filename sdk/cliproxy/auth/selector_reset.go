package auth

import (
	"context"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

// SoonestResetFirstSelector favors accounts whose weekly quota resets first.
// Accounts without a current reset rotate alongside the earliest ones so that
// normal requests can discover their limits after startup or a reset.
type SoonestResetFirstSelector struct {
	rotation RoundRobinSelector
}

// Pick applies reset ordering within the preferred priority and transport tier.
func (s *SoonestResetFirstSelector) Pick(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, auths []*Auth) (*Auth, error) {
	now := time.Now()
	available, err := getSelectorAvailableAuths(ctx, auths, provider, model, now)
	if err != nil {
		return nil, err
	}
	// The mixed entry point also handles requests served solely by Codex.
	transport := provider
	if provider == "mixed" && cliproxyexecutor.DownstreamWebsocket(ctx) {
		transport = "codex"
		for _, auth := range available {
			if !providerPrefersWebsocketTransport(auth.Provider) {
				transport = provider
				break
			}
		}
	}
	available = preferCodexWebsocketAuths(ctx, transport, available)
	if len(available) == 1 {
		return available[0], nil
	}

	resets := make([]time.Time, len(available))
	var earliest time.Time
	for i, auth := range available {
		reset := auth.weeklyQuotaReset()
		if reset.After(now) {
			resets[i] = reset
			if earliest.IsZero() || reset.Before(earliest) {
				earliest = reset
			}
		}
	}
	if !earliest.IsZero() {
		choices := make([]*Auth, 0, len(available))
		for i, reset := range resets {
			if reset.IsZero() || reset.Equal(earliest) {
				choices = append(choices, available[i])
			}
		}
		available = choices
	}
	return s.rotation.pickReady(provider, model, available), nil
}
