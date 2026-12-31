package chaos_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/store"
)

func TestPolicyManager_PrecedenceAndDisabledFallback(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100})
	cfg := config.ChaosConfig{
		Enabled:            true,
		DefaultMode:        "probabilistic",
		DefaultProbability: 0.25,
		DefaultFaultType:   "GENERIC_ERROR",
		Cooldown:           2 * time.Second,
	}
	pm := chaos.NewPolicyManager(st, cfg)

	// 4. Global fallback when no policies exist
	p, err := pm.ResolvePolicy(ctx, "block_1", "svc_a")
	if err != nil {
		t.Fatalf("ResolvePolicy failed: %v", err)
	}
	if p.PolicyID != "global-default" || p.Mode != "probabilistic" || p.Probability != 0.25 || p.CooldownMs != 2000 {
		t.Fatalf("unexpected global fallback policy: %+v", p)
	}

	// Add service-only policy
	if err := pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID:    "pol_svc",
		ServiceName: "svc_a",
		Mode:        "always",
		Fault:       chaos.FaultPreset("NETWORK_ERROR"),
		Enabled:     true,
	}); err != nil {
		t.Fatalf("UpsertPolicy failed: %v", err)
	}

	p, _ = pm.ResolvePolicy(ctx, "block_1", "svc_a")
	if p.PolicyID != "pol_svc" {
		t.Errorf("expected service-only policy 'pol_svc', got %q", p.PolicyID)
	}

	// Add block-only policy -> overrides service-only
	if err := pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID: "pol_block",
		BlockID:  "block_1",
		Mode:     "once_per_block",
		Fault:    chaos.FaultPreset("DB_TIMEOUT"),
		Enabled:  true,
	}); err != nil {
		t.Fatalf("UpsertPolicy failed: %v", err)
	}

	p, _ = pm.ResolvePolicy(ctx, "block_1", "svc_a")
	if p.PolicyID != "pol_block" {
		t.Errorf("expected block-only policy 'pol_block', got %q", p.PolicyID)
	}

	// Add exact (block+service) policy -> overrides block-only
	if err := pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID:    "pol_exact",
		BlockID:     "block_1",
		ServiceName: "svc_a",
		Mode:        "targeted",
		Fault:       chaos.FaultPreset("NULL_REFERENCE"),
		Enabled:     true,
	}); err != nil {
		t.Fatalf("UpsertPolicy failed: %v", err)
	}

	p, _ = pm.ResolvePolicy(ctx, "block_1", "svc_a")
	if p.PolicyID != "pol_exact" {
		t.Errorf("expected exact policy 'pol_exact', got %q", p.PolicyID)
	}

	// Disable exact policy -> should fall back to block-only
	if err := pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID:    "pol_exact",
		BlockID:     "block_1",
		ServiceName: "svc_a",
		Mode:        "targeted",
		Enabled:     false,
	}); err != nil {
		t.Fatalf("UpsertPolicy failed: %v", err)
	}

	p, _ = pm.ResolvePolicy(ctx, "block_1", "svc_a")
	if p.PolicyID != "pol_block" {
		t.Errorf("expected fallback to 'pol_block' when exact is disabled, got %q", p.PolicyID)
	}

	// Delete block-only -> falls back to service-only
	if err := pm.DeletePolicy(ctx, "pol_block"); err != nil {
		t.Fatalf("DeletePolicy failed: %v", err)
	}
	p, _ = pm.ResolvePolicy(ctx, "block_1", "svc_a")
	if p.PolicyID != "pol_svc" {
		t.Errorf("expected fallback to 'pol_svc' after delete, got %q", p.PolicyID)
	}
}

func TestPolicyManager_ValidationAndFaultPresets(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100})
	pm := chaos.NewPolicyManager(st, config.ChaosConfig{})

	if err := pm.UpsertPolicy(ctx, domain.ChaosPolicy{PolicyID: ""}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty PolicyID, got %v", err)
	}
	if err := pm.DeletePolicy(ctx, ""); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for DeletePolicy empty, got %v", err)
	}

	presets := []struct {
		name     string
		wantType string
		wantCode string
	}{
		{"", "GENERIC_ERROR", ""},
		{"GENERIC_ERROR", "GENERIC_ERROR", ""},
		{"DB_TIMEOUT", "DB_TIMEOUT", "ETIMEDOUT"},
		{"NETWORK_ERROR", "NETWORK_ERROR", "ECONNREFUSED"},
		{"NULL_REFERENCE", "NULL_REFERENCE", "ERR_NULL_REFERENCE"},
		{"CUSTOM_DISK_FULL", "CUSTOM_DISK_FULL", ""},
	}

	for _, tc := range presets {
		spec := chaos.FaultPreset(tc.name)
		if spec.FaultType != tc.wantType || spec.ErrorCode != tc.wantCode || spec.ErrorMessage == "" {
			t.Errorf("FaultPreset(%q) = %+v, want type=%q code=%q", tc.name, spec, tc.wantType, tc.wantCode)
		}
	}
}
