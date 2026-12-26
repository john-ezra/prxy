package auth

import (
	"testing"
)

func TestMergeExistingAuthMetadataPreservesDisabledState(t *testing.T) {
	target := &Auth{Metadata: map[string]any{"type": "claude"}}
	MergeExistingAuthMetadata(target, map[string]any{"disabled": true, "prefix": "team"})

	if !target.Disabled {
		t.Fatal("Disabled = false, want true")
	}
	if disabled, _ := target.Metadata["disabled"].(bool); !disabled {
		t.Fatalf("metadata disabled = %v, want true", target.Metadata["disabled"])
	}
	if target.Metadata["prefix"] != "team" {
		t.Fatalf("prefix = %v, want team", target.Metadata["prefix"])
	}
}

func TestMergeExistingAuthMetadataKeepsExplicitDisabledState(t *testing.T) {
	target := &Auth{Metadata: map[string]any{"disabled": false}}
	MergeExistingAuthMetadata(target, map[string]any{"disabled": true})

	if target.Disabled {
		t.Fatal("Disabled = true, want explicit false state")
	}
	if disabled, _ := target.Metadata["disabled"].(bool); disabled {
		t.Fatalf("metadata disabled = %v, want false", target.Metadata["disabled"])
	}
}

type dummyMetadataStorage struct {
	meta map[string]any
}

func (d *dummyMetadataStorage) SetMetadata(m map[string]any) {
	d.meta = m
}

func (d *dummyMetadataStorage) SaveTokenToFile(_ string) error {
	return nil
}

func TestMergeRefreshedAndExistingAuthMetadataPreservesSIWC(t *testing.T) {
	// 1. MergeExistingAuthMetadata must preserve siwc and use_siwc when re-logging into Codex
	target := &Auth{
		Provider: "codex",
		Metadata: map[string]any{
			"type":          "codex",
			"access_token":  "new-outer-access",
			"refresh_token": "new-outer-refresh",
		},
	}
	existingMap := map[string]any{
		"access_token":  "old-outer-access",
		"refresh_token": "old-outer-refresh",
		"use_siwc":      true,
		"siwc": map[string]any{
			"access_token":  "siwc-access-1",
			"refresh_token": "siwc-refresh-1",
			"client_id":     "oaiapp_1",
			"device_id":     "e61bbe28-07ef-466d-8e5d-a344f94ab305",
		},
	}
	MergeExistingAuthMetadata(target, existingMap)
	if target.Metadata["access_token"] != "new-outer-access" {
		t.Fatalf("outer access_token overwritten: %v", target.Metadata["access_token"])
	}
	if target.Metadata["use_siwc"] != true {
		t.Fatalf("use_siwc not preserved: %v", target.Metadata["use_siwc"])
	}
	siwcPreserved, ok := target.Metadata["siwc"].(map[string]any)
	if !ok || siwcPreserved["access_token"] != "siwc-access-1" || siwcPreserved["device_id"] != "e61bbe28-07ef-466d-8e5d-a344f94ab305" {
		t.Fatalf("siwc not preserved: %#v", target.Metadata["siwc"])
	}

	// 2. MergeRefreshedAuth and CredentialsChanged when only SIWC is refreshed
	base := &Auth{
		ID:       "codex-1",
		Provider: "codex",
		Metadata: map[string]any{
			"access_token":  "outer-1",
			"refresh_token": "outer-ref-1",
			"use_siwc":      true,
			"siwc": map[string]any{
				"access_token":  "siwc-1",
				"refresh_token": "siwc-ref-1",
				"client_id":     "oaiapp_1",
				"device_id":     "e61bbe28-07ef-466d-8e5d-a344f94ab305",
			},
		},
	}
	current := base.Clone()
	updated := base.Clone()
	updated.Metadata["siwc"] = map[string]any{
		"access_token":  "siwc-2",
		"refresh_token": "siwc-ref-2",
		"expired":       "2026-10-12T10:00:00Z",
	}

	if !CredentialsChanged(base, updated) {
		t.Fatal("expected CredentialsChanged=true when SIWC tokens change")
	}

	merged := MergeRefreshedAuth(base, current, updated)
	if merged.Metadata["access_token"] != "outer-1" || merged.Metadata["use_siwc"] != true {
		t.Fatalf("outer or use_siwc lost after SIWC refresh merge: %#v", merged.Metadata)
	}
	mergedSIWC, ok := merged.Metadata["siwc"].(map[string]any)
	if !ok {
		t.Fatalf("merged siwc missing: %#v", merged.Metadata["siwc"])
	}
	if mergedSIWC["access_token"] != "siwc-2" || mergedSIWC["refresh_token"] != "siwc-ref-2" {
		t.Fatalf("merged siwc tokens not updated: %#v", mergedSIWC)
	}
	if mergedSIWC["client_id"] != "oaiapp_1" || mergedSIWC["device_id"] != "e61bbe28-07ef-466d-8e5d-a344f94ab305" {
		t.Fatalf("merged siwc lost client_id or device_id: %#v", mergedSIWC)
	}
}

func TestMergeExistingAuthMetadataPortalAttributionDeterministic(t *testing.T) {
	// When target initially has neither oauth_provider nor portal, both fields from existingMap
	// must be preserved deterministically regardless of map iteration order.
	for i := 0; i < 20; i++ {
		target := &Auth{
			Provider: "zcode",
			Metadata: map[string]any{"access_token": "new-tok"},
		}
		MergeExistingAuthMetadata(target, map[string]any{
			"oauth_provider": "zcode-bigmodel",
			"portal":         "zcode-bigmodel",
		})
		if target.Metadata["oauth_provider"] != "zcode-bigmodel" || target.Metadata["portal"] != "zcode-bigmodel" {
			t.Fatalf("iteration %d: expected both oauth_provider and portal preserved, got %#v", i, target.Metadata)
		}
	}

	// When target explicitly defines a new oauth_provider, stale portal from existingMap is skipped.
	reloginTarget := &Auth{
		Provider: "zcode",
		Metadata: map[string]any{"oauth_provider": "zcode-zai", "access_token": "new-tok"},
	}
	MergeExistingAuthMetadata(reloginTarget, map[string]any{
		"oauth_provider": "zcode-bigmodel",
		"portal":         "zcode-bigmodel",
	})
	if reloginTarget.Metadata["oauth_provider"] != "zcode-zai" {
		t.Fatalf("expected oauth_provider=zcode-zai, got %#v", reloginTarget.Metadata["oauth_provider"])
	}
	if _, hasPortal := reloginTarget.Metadata["portal"]; hasPortal {
		t.Fatalf("expected stale portal to be skipped when target defines oauth_provider, got %#v", reloginTarget.Metadata["portal"])
	}
}

func TestMergeExistingAuthMetadataClaudeDoesNotRestoreStalePlanTier(t *testing.T) {
	target := &Auth{
		Provider: "claude",
		Metadata: map[string]any{
			"email":        "user@example.com",
			"access_token": "new-tok",
		},
	}
	MergeExistingAuthMetadata(target, map[string]any{
		"organization_type": "claude_max",
		"rate_limit_tier":   "default_claude_max_20x",
		"priority":          5,
		"note":              "keep-note",
		"prefix":            "team",
	})

	if _, exists := target.Metadata["organization_type"]; exists {
		t.Fatalf("expected stale organization_type to be skipped on Claude relogin, got %#v", target.Metadata["organization_type"])
	}
	if _, exists := target.Metadata["rate_limit_tier"]; exists {
		t.Fatalf("expected stale rate_limit_tier to be skipped on Claude relogin, got %#v", target.Metadata["rate_limit_tier"])
	}
	if target.Metadata["priority"] != 5 || target.Metadata["note"] != "keep-note" || target.Metadata["prefix"] != "team" {
		t.Fatalf("expected operator metadata preserved, got %#v", target.Metadata)
	}
}
