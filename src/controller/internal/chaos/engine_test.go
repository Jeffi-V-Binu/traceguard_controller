package chaos_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/store"
)

func newTestEngine(cfg config.ChaosConfig) (*chaos.Engine, *chaos.Registry, *chaos.PolicyManager, *store.MemoryStore, *events.Bus) {
	st := store.NewMemoryStore(context.Background(), config.StoreConfig{MaxEvents: 500})
	reg := chaos.NewRegistry(st)
	pm := chaos.NewPolicyManager(st, cfg)
	bus := events.NewBus(64)
	eng := chaos.NewEngine(reg, pm, st, bus, nil, cfg, nil)
	return eng, reg, pm, st, bus
}

func TestEngine_EvaluateTrap_ValidationAndKillSwitch(t *testing.T) {
	ctx := context.Background()

	// Empty block_id -> ErrInvalidInput
	eng, _, _, _, _ := newTestEngine(config.ChaosConfig{Enabled: true, DefaultMode: "always"})
	if _, err := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: ""}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty block_id, got %v", err)
	}

	// Global kill-switch chaos.enabled=false
	engDisabled, _, _, st, bus := newTestEngine(config.ChaosConfig{Enabled: false, DefaultMode: "always"})
	sub := bus.Subscribe("trap.evaluated")

	dec, err := engDisabled.EvaluateTrap(ctx, domain.TrapContext{
		BlockID:     "block_kill",
		ServiceName: "svc",
	})
	if err != nil {
		t.Fatalf("EvaluateTrap failed: %v", err)
	}
	if dec.Inject || dec.Reason != "chaos_disabled" {
		t.Fatalf("expected inject=false reason='chaos_disabled', got %+v", dec)
	}

	// Block should still be lazy-registered with HitCount=1
	b, err := st.GetBlock(ctx, "block_kill")
	if err != nil || b.HitCount != 1 || b.InjectCount != 0 {
		t.Fatalf("unexpected block state: %+v (err=%v)", b, err)
	}

	// EventBus should have received trap.evaluated
	select {
	case ev := <-sub:
		if ev == nil {
			t.Errorf("expected non-nil trap.evaluated event")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for trap.evaluated event")
	}
}

func TestEngine_EvaluateTrap_AllModesAndCooldown(t *testing.T) {
	ctx := context.Background()
	eng, _, pm, st, _ := newTestEngine(config.ChaosConfig{
		Enabled:          true,
		DefaultMode:      "disabled",
		DefaultFaultType: "GENERIC_ERROR",
	})

	// 1. disabled mode
	dec, err := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_disabled", ServiceName: "svc"})
	if err != nil || dec.Inject || dec.Reason != "policy_disabled" {
		t.Fatalf("disabled mode: got %+v, err=%v", dec, err)
	}

	// 2. always mode + custom fault + ChaosEvent persistence
	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID: "p_always",
		BlockID:  "b_always",
		Mode:     "always",
		Fault:    chaos.FaultPreset("CUSTOM_CRASH"),
		Enabled:  true,
	})
	dec, err = eng.EvaluateTrap(ctx, domain.TrapContext{
		BlockID:     "b_always",
		ServiceName: "svc",
		TraceID:     "trace-123",
		SpanID:      "span-456",
	})
	if err != nil || !dec.Inject || dec.InjectionID == "" || dec.Fault == nil || dec.Fault.FaultType != "CUSTOM_CRASH" {
		t.Fatalf("always mode: got %+v, err=%v", dec, err)
	}
	ev, err := st.GetChaosEvent(ctx, dec.InjectionID)
	if err != nil || ev.BlockID != "b_always" || ev.TraceID != "trace-123" || ev.SpanID != "span-456" {
		t.Fatalf("ChaosEvent not persisted properly: %+v (err=%v)", ev, err)
	}

	// 3. once_per_block mode
	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID: "p_once",
		BlockID:  "b_once",
		Mode:     "once_per_block",
		Fault:    chaos.FaultPreset("DB_TIMEOUT"),
		Enabled:  true,
	})
	dec1, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_once", ServiceName: "svc"})
	dec2, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_once", ServiceName: "svc"})
	if !dec1.Inject || dec2.Inject || dec2.Reason != "already_injected" {
		t.Fatalf("once_per_block: dec1=%+v, dec2=%+v", dec1, dec2)
	}

	// 4. targeted mode (service-level policy with different BlockID vs matching BlockID)
	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID: "p_targeted",
		BlockID:  "b_target_hit",
		Mode:     "targeted",
		Fault:    chaos.FaultPreset("NETWORK_ERROR"),
		Enabled:  true,
	})
	decTarget, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_target_hit", ServiceName: "svc"})
	if !decTarget.Inject {
		t.Fatalf("targeted mode: expected inject=true, got %+v", decTarget)
	}

	// 5. probabilistic mode (prob=1.0 -> always, prob=0.0 -> never)
	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID:    "p_prob_1",
		BlockID:     "b_prob_1",
		Mode:        "probabilistic",
		Probability: 1.0,
		Fault:       chaos.FaultPreset("NULL_REFERENCE"),
		Enabled:     true,
	})
	decProb1, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_prob_1", ServiceName: "svc"})
	if !decProb1.Inject {
		t.Fatalf("prob=1.0: expected inject=true, got %+v", decProb1)
	}

	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID:    "p_prob_0",
		BlockID:     "b_prob_0",
		Mode:        "probabilistic",
		Probability: 0.0,
		Fault:       chaos.FaultPreset("NULL_REFERENCE"),
		Enabled:     true,
	})
	decProb0, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_prob_0", ServiceName: "svc"})
	if decProb0.Inject || decProb0.Reason != "probability_skip" {
		t.Fatalf("prob=0.0: expected inject=false reason='probability_skip', got %+v", decProb0)
	}

	// 6. cooldown
	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID:   "p_cd",
		BlockID:    "b_cd",
		Mode:       "always",
		CooldownMs: 5000,
		Fault:      chaos.FaultPreset("GENERIC_ERROR"),
		Enabled:    true,
	})
	decCD1, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_cd", ServiceName: "svc"})
	decCD2, _ := eng.EvaluateTrap(ctx, domain.TrapContext{BlockID: "b_cd", ServiceName: "svc"})
	if !decCD1.Inject || decCD2.Inject || decCD2.Reason != "cooldown" {
		t.Fatalf("cooldown: dec1=%+v, dec2=%+v", decCD1, decCD2)
	}
}

func TestEngine_EvaluateTrap_ConcurrentRace(t *testing.T) {
	ctx := context.Background()
	eng, _, _, _, _ := newTestEngine(config.ChaosConfig{
		Enabled:            true,
		DefaultMode:        "probabilistic",
		DefaultProbability: 0.5,
		DefaultFaultType:   "GENERIC_ERROR",
		Cooldown:           5 * time.Millisecond,
	})

	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := eng.EvaluateTrap(ctx, domain.TrapContext{
				BlockID:     fmt.Sprintf("race_block_%d", idx%4),
				ServiceName: "race-svc",
				TraceID:     fmt.Sprintf("trace-%d", idx),
			})
			if err != nil {
				t.Errorf("concurrent EvaluateTrap failed: %v", err)
			}
		}(i)
	}
	wg.Wait()
}
