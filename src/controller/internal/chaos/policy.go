package chaos

import (
	"context"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
)

// PolicyManager manages chaos injection policies and resolves the active policy
// for a given (blockID, serviceName) pair.
type PolicyManager struct {
	store domain.StateStore
	cfg   config.ChaosConfig
}

// NewPolicyManager creates a new PolicyManager backed by the given StateStore and ChaosConfig.
func NewPolicyManager(store domain.StateStore, cfg config.ChaosConfig) *PolicyManager {
	return &PolicyManager{
		store: store,
		cfg:   cfg,
	}
}

// ListPolicies returns all configured chaos policies.
func (m *PolicyManager) ListPolicies(ctx context.Context) ([]domain.ChaosPolicy, error) {
	return m.store.ListPolicies(ctx)
}

// UpsertPolicy creates or updates a chaos policy.
func (m *PolicyManager) UpsertPolicy(ctx context.Context, policy domain.ChaosPolicy) error {
	if policy.PolicyID == "" {
		return domain.ErrInvalidInput
	}
	return m.store.SavePolicy(ctx, policy)
}

// DeletePolicy removes a chaos policy by ID.
func (m *PolicyManager) DeletePolicy(ctx context.Context, policyID string) error {
	if policyID == "" {
		return domain.ErrInvalidInput
	}
	return m.store.DeletePolicy(ctx, policyID)
}

// ResolvePolicy resolves the most specific enabled policy for (blockID, serviceName):
// 1. Exact match (BlockID == blockID && ServiceName == serviceName)
// 2. Block-only match (BlockID == blockID && ServiceName == "")
// 3. Service-only match (BlockID == "" && ServiceName == serviceName)
// 4. Global fallback policy constructed from ChaosConfig defaults.
func (m *PolicyManager) ResolvePolicy(ctx context.Context, blockID, serviceName string) (domain.ChaosPolicy, error) {
	policies, err := m.store.ListPolicies(ctx)
	if err != nil {
		return domain.ChaosPolicy{}, err
	}

	var blockOnly *domain.ChaosPolicy
	var serviceOnly *domain.ChaosPolicy

	for i := range policies {
		p := &policies[i]
		if !p.Enabled {
			continue
		}

		if blockID != "" && serviceName != "" && p.BlockID == blockID && p.ServiceName == serviceName {
			return *p, nil
		}
		if blockOnly == nil && blockID != "" && p.BlockID == blockID && p.ServiceName == "" {
			blockOnly = p
		}
		if serviceOnly == nil && serviceName != "" && p.BlockID == "" && p.ServiceName == serviceName {
			serviceOnly = p
		}
	}

	if blockOnly != nil {
		return *blockOnly, nil
	}
	if serviceOnly != nil {
		return *serviceOnly, nil
	}

	return domain.ChaosPolicy{
		PolicyID:    "global-default",
		Mode:        m.cfg.DefaultMode,
		Probability: m.cfg.DefaultProbability,
		Fault:       FaultPreset(m.cfg.DefaultFaultType),
		CooldownMs:  int(m.cfg.Cooldown.Milliseconds()),
		Enabled:     true,
	}, nil
}

// FaultPreset returns a FaultSpec for built-in fault types, or a custom FaultSpec
// for any other fault_type string without allowlist restriction.
func FaultPreset(faultType string) domain.FaultSpec {
	switch faultType {
	case "", "GENERIC_ERROR":
		return domain.FaultSpec{
			FaultType:    "GENERIC_ERROR",
			ErrorMessage: "TraceGuard injected fault",
		}
	case "DB_TIMEOUT":
		return domain.FaultSpec{
			FaultType:    "DB_TIMEOUT",
			ErrorMessage: "Database connection timed out",
			ErrorCode:    "ETIMEDOUT",
		}
	case "NETWORK_ERROR":
		return domain.FaultSpec{
			FaultType:    "NETWORK_ERROR",
			ErrorMessage: "Upstream connection refused",
			ErrorCode:    "ECONNREFUSED",
		}
	case "NULL_REFERENCE":
		return domain.FaultSpec{
			FaultType:    "NULL_REFERENCE",
			ErrorMessage: "Unexpected null or undefined reference",
			ErrorCode:    "ERR_NULL_REFERENCE",
		}
	default:
		return domain.FaultSpec{
			FaultType:    faultType,
			ErrorMessage: "TraceGuard injected fault: " + faultType,
		}
	}
}
