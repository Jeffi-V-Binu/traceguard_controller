package chaos

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	randv2 "math/rand/v2"
	"sync"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
)

const topicTrapEvaluated = "trap.evaluated"

// Engine evaluates incoming TrapContext hits on the critical low-latency path
// and returns an InjectionDecision.
type Engine struct {
	registry  *Registry
	policyMgr domain.PolicyManager
	store     domain.StateStore
	bus       domain.EventBus
	metrics   domain.MetricsRecorder
	cfg       config.ChaosConfig
	logger    *slog.Logger

	mu            sync.Mutex
	lastInjection map[string]time.Time
}

// NewEngine creates a new Chaos Decision Engine.
// bus, metrics, and logger are optional and nil-safe.
func NewEngine(
	registry *Registry,
	policyMgr domain.PolicyManager,
	store domain.StateStore,
	bus domain.EventBus,
	metrics domain.MetricsRecorder,
	cfg config.ChaosConfig,
	logger *slog.Logger,
) *Engine {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Engine{
		registry:      registry,
		policyMgr:     policyMgr,
		store:         store,
		bus:           bus,
		metrics:       metrics,
		cfg:           cfg,
		logger:        logger,
		lastInjection: make(map[string]time.Time),
	}
}

// EvaluateTrap evaluates a trap hit and decides whether to inject a fault.
func (e *Engine) EvaluateTrap(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error) {
	start := time.Now()

	if trap.BlockID == "" {
		return domain.InjectionDecision{}, domain.ErrInvalidInput
	}

	serviceName := trap.ServiceName
	if serviceName == "" {
		serviceName = defaultServiceName
	}

	block, err := e.registry.EnsureRegistered(ctx, trap)
	if err != nil {
		return domain.InjectionDecision{}, err
	}

	if !e.cfg.Enabled {
		return e.finishNonInject(ctx, trap, serviceName, "chaos_disabled", start), nil
	}

	policy, err := e.policyMgr.ResolvePolicy(ctx, trap.BlockID, serviceName)
	if err != nil {
		return domain.InjectionDecision{}, err
	}

	if !policy.Enabled || policy.Mode == "disabled" {
		return e.finishNonInject(ctx, trap, serviceName, "policy_disabled", start), nil
	}

	if cooldown := time.Duration(policy.CooldownMs) * time.Millisecond; cooldown > 0 {
		if e.inCooldown(trap.BlockID, cooldown) {
			return e.finishNonInject(ctx, trap, serviceName, "cooldown", start), nil
		}
	}

	switch policy.Mode {
	case "once_per_block":
		if block.InjectCount > 0 {
			return e.finishNonInject(ctx, trap, serviceName, "already_injected", start), nil
		}
	case "always":
		// Proceed to inject.
	case "probabilistic":
		if randv2.Float64() >= policy.Probability {
			return e.finishNonInject(ctx, trap, serviceName, "probability_skip", start), nil
		}
	case "targeted":
		if policy.BlockID != trap.BlockID {
			return e.finishNonInject(ctx, trap, serviceName, "not_targeted", start), nil
		}
	default:
		return e.finishNonInject(ctx, trap, serviceName, "policy_disabled", start), nil
	}

	return e.finishInject(ctx, trap, serviceName, policy.Fault, start), nil
}

func (e *Engine) inCooldown(blockID string, cooldown time.Duration) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	last, ok := e.lastInjection[blockID]
	if !ok || last.IsZero() {
		return false
	}
	return time.Since(last) < cooldown
}

func (e *Engine) markInjected(blockID string, at time.Time) {
	e.mu.Lock()
	e.lastInjection[blockID] = at
	e.mu.Unlock()
}

func (e *Engine) finishInject(
	ctx context.Context,
	trap domain.TrapContext,
	serviceName string,
	fault domain.FaultSpec,
	start time.Time,
) domain.InjectionDecision {
	id := generateInjectionID()
	faultCopy := copyFaultSpec(fault)
	now := time.Now().UTC()

	event := domain.ChaosEvent{
		InjectionID: id,
		BlockID:     trap.BlockID,
		ServiceName: serviceName,
		TraceID:     trap.TraceID,
		SpanID:      trap.SpanID,
		Injected:    true,
		Fault:       &faultCopy,
		Metadata:    trap.Metadata,
		OccurredAt:  now,
	}

	if err := e.store.SaveChaosEvent(ctx, event); err != nil {
		e.logger.Warn("failed to save chaos event", "block_id", trap.BlockID, "error", err)
	}
	if err := e.store.RecordTrapHit(ctx, trap.BlockID, true); err != nil {
		e.logger.Warn("failed to record trap hit", "block_id", trap.BlockID, "error", err)
	}

	e.markInjected(trap.BlockID, time.Now())
	e.publishEvaluated(event)
	if e.metrics != nil {
		e.metrics.RecordTrapEvaluation(serviceName, trap.BlockID, true, time.Since(start))
	}

	return domain.InjectionDecision{
		Inject:      true,
		InjectionID: id,
		Fault:       &faultCopy,
		Reason:      "policy_match",
	}
}

func (e *Engine) finishNonInject(
	ctx context.Context,
	trap domain.TrapContext,
	serviceName string,
	reason string,
	start time.Time,
) domain.InjectionDecision {
	if err := e.store.RecordTrapHit(ctx, trap.BlockID, false); err != nil {
		e.logger.Warn("failed to record trap hit", "block_id", trap.BlockID, "error", err)
	}

	event := domain.ChaosEvent{
		BlockID:     trap.BlockID,
		ServiceName: serviceName,
		TraceID:     trap.TraceID,
		SpanID:      trap.SpanID,
		Injected:    false,
		Metadata:    trap.Metadata,
		OccurredAt:  time.Now().UTC(),
	}
	e.publishEvaluated(event)
	if e.metrics != nil {
		e.metrics.RecordTrapEvaluation(serviceName, trap.BlockID, false, time.Since(start))
	}

	return domain.InjectionDecision{
		Inject: false,
		Reason: reason,
	}
}

func (e *Engine) publishEvaluated(event domain.ChaosEvent) {
	if e.bus != nil {
		e.bus.Publish(topicTrapEvaluated, event)
	}
}

func copyFaultSpec(f domain.FaultSpec) domain.FaultSpec {
	out := f
	if f.Attributes != nil {
		out.Attributes = make(map[string]string, len(f.Attributes))
		for k, v := range f.Attributes {
			out.Attributes[k] = v
		}
	}
	return out
}

func generateInjectionID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "inj_" + hex.EncodeToString(b[:])
}
