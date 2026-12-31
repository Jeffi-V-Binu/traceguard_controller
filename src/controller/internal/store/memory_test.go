package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/store"
)

func newTestStore(t *testing.T, maxEvents int, eventTTL time.Duration) (*store.MemoryStore, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	s := store.NewMemoryStore(ctx, config.StoreConfig{
		MaxEvents: maxEvents,
		EventTTL:  eventTTL,
	})
	t.Cleanup(func() {
		cancel()
		s.Close()
	})
	return s, cancel
}

func TestMemoryStore_BlocksAndRecordTrapHit(t *testing.T) {
	s, _ := newTestStore(t, 100, time.Hour)
	ctx := context.Background()

	// GetBlock on missing block returns ErrNotFound.
	if _, err := s.GetBlock(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// RecordTrapHit on missing block returns ErrNotFound.
	if err := s.RecordTrapHit(ctx, "missing", true); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on RecordTrapHit for missing block, got %v", err)
	}

	// ListBlocks on empty store returns empty slice.
	blocks, err := s.ListBlocks(ctx)
	if err != nil {
		t.Fatalf("ListBlocks failed: %v", err)
	}
	if len(blocks) != 0 {
		t.Fatalf("expected 0 blocks, got %d", len(blocks))
	}

	// SaveBlock and GetBlock.
	b1 := domain.RegisteredBlock{
		BlockID:     "blk-1",
		ServiceName: "svc-a",
		FilePath:    "a.js",
		LineNumber:  10,
	}
	if err := s.SaveBlock(ctx, b1); err != nil {
		t.Fatalf("SaveBlock failed: %v", err)
	}

	got, err := s.GetBlock(ctx, "blk-1")
	if err != nil {
		t.Fatalf("GetBlock failed: %v", err)
	}
	if got.BlockID != "blk-1" || got.ServiceName != "svc-a" {
		t.Fatalf("unexpected block: %+v", got)
	}

	// RecordTrapHit: 2 injected, 3 non-injected.
	for i := 0; i < 2; i++ {
		if err := s.RecordTrapHit(ctx, "blk-1", true); err != nil {
			t.Fatalf("RecordTrapHit(true) failed: %v", err)
		}
	}
	for i := 0; i < 3; i++ {
		if err := s.RecordTrapHit(ctx, "blk-1", false); err != nil {
			t.Fatalf("RecordTrapHit(false) failed: %v", err)
		}
	}

	got, err = s.GetBlock(ctx, "blk-1")
	if err != nil {
		t.Fatalf("GetBlock failed: %v", err)
	}
	if got.HitCount != 5 || got.InjectCount != 2 {
		t.Fatalf("expected HitCount=5, InjectCount=2; got HitCount=%d, InjectCount=%d", got.HitCount, got.InjectCount)
	}

	// ListBlocks returns saved blocks.
	blocks, err = s.ListBlocks(ctx)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("expected 1 block, got %d (err=%v)", len(blocks), err)
	}
}

func TestMemoryStore_ChaosEventsAndTraceIndex(t *testing.T) {
	s, _ := newTestStore(t, 100, time.Hour)
	ctx := context.Background()

	// GetChaosEvent missing -> ErrNotFound.
	if _, err := s.GetChaosEvent(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// FindChaosEventsByTrace with empty or missing traceID returns empty slice, nil err.
	for _, tid := range []string{"", "non-existent"} {
		evs, err := s.FindChaosEventsByTrace(ctx, tid)
		if err != nil {
			t.Fatalf("FindChaosEventsByTrace(%q) error: %v", tid, err)
		}
		if len(evs) != 0 {
			t.Fatalf("expected 0 events for trace %q, got %d", tid, len(evs))
		}
	}

	now := time.Now()
	ev1 := domain.ChaosEvent{
		InjectionID: "inj-1",
		BlockID:     "blk-1",
		ServiceName: "svc-a",
		TraceID:     "trace-1",
		Injected:    true,
		Fault: &domain.FaultSpec{
			FaultType:    "DB_TIMEOUT",
			ErrorMessage: "timeout",
			Attributes:   map[string]string{"k": "v"},
		},
		Metadata:   map[string]string{"env": "test"},
		OccurredAt: now,
	}
	ev2 := domain.ChaosEvent{
		InjectionID: "inj-2",
		BlockID:     "blk-2",
		ServiceName: "svc-a",
		TraceID:     "trace-1",
		Injected:    false,
		OccurredAt:  now.Add(time.Millisecond),
	}

	if err := s.SaveChaosEvent(ctx, ev1); err != nil {
		t.Fatalf("SaveChaosEvent ev1 failed: %v", err)
	}
	if err := s.SaveChaosEvent(ctx, ev2); err != nil {
		t.Fatalf("SaveChaosEvent ev2 failed: %v", err)
	}

	got1, err := s.GetChaosEvent(ctx, "inj-1")
	if err != nil {
		t.Fatalf("GetChaosEvent failed: %v", err)
	}
	if got1.InjectionID != "inj-1" || got1.Fault == nil || got1.Fault.FaultType != "DB_TIMEOUT" {
		t.Fatalf("unexpected event: %+v", got1)
	}

	byTrace, err := s.FindChaosEventsByTrace(ctx, "trace-1")
	if err != nil {
		t.Fatalf("FindChaosEventsByTrace failed: %v", err)
	}
	if len(byTrace) != 2 {
		t.Fatalf("expected 2 events for trace-1, got %d", len(byTrace))
	}
}

func TestMemoryStore_FIFORingEviction(t *testing.T) {
	s, _ := newTestStore(t, 3, time.Hour)
	ctx := context.Background()

	now := time.Now()
	for i := 1; i <= 5; i++ {
		ev := domain.ChaosEvent{
			InjectionID: fmt.Sprintf("inj-%d", i),
			BlockID:     "blk-1",
			TraceID:     fmt.Sprintf("trace-%d", i),
			OccurredAt:  now.Add(time.Duration(i) * time.Millisecond),
		}
		if err := s.SaveChaosEvent(ctx, ev); err != nil {
			t.Fatalf("SaveChaosEvent %d failed: %v", i, err)
		}
	}

	// inj-1 and inj-2 should be evicted; inj-3, inj-4, inj-5 should remain.
	for i := 1; i <= 2; i++ {
		id := fmt.Sprintf("inj-%d", i)
		if _, err := s.GetChaosEvent(ctx, id); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected %s to be evicted, got err=%v", id, err)
		}
		evs, err := s.FindChaosEventsByTrace(ctx, fmt.Sprintf("trace-%d", i))
		if err != nil {
			t.Fatalf("FindChaosEventsByTrace failed: %v", err)
		}
		if len(evs) != 0 {
			t.Fatalf("expected trace-%d index to be cleaned up, got %d events", i, len(evs))
		}
	}
	for i := 3; i <= 5; i++ {
		id := fmt.Sprintf("inj-%d", i)
		if _, err := s.GetChaosEvent(ctx, id); err != nil {
			t.Fatalf("expected %s to remain, got err=%v", id, err)
		}
	}
}

func TestMemoryStore_TTLExpirationAndCleanShutdown(t *testing.T) {
	// Use a short TTL so background cleanup runs quickly.
	s, cancel := newTestStore(t, 100, 40*time.Millisecond)
	ctx := context.Background()

	ev := domain.ChaosEvent{
		InjectionID: "inj-ttl",
		BlockID:     "blk-1",
		TraceID:     "trace-ttl",
		OccurredAt:  time.Now(),
	}
	if err := s.SaveChaosEvent(ctx, ev); err != nil {
		t.Fatalf("SaveChaosEvent failed: %v", err)
	}

	// Wait for TTL + cleanup ticker to fire.
	deadline := time.Now().Add(500 * time.Millisecond)
	evicted := false
	for time.Now().Before(deadline) {
		_, err := s.GetChaosEvent(ctx, "inj-ttl")
		if errors.Is(err, domain.ErrNotFound) {
			evicted = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !evicted {
		t.Fatalf("expected inj-ttl to be evicted by TTL cleanup")
	}

	// Verify trace index was also cleaned up.
	evs, err := s.FindChaosEventsByTrace(ctx, "trace-ttl")
	if err != nil || len(evs) != 0 {
		t.Fatalf("expected trace-ttl index to be empty, got %d (err=%v)", len(evs), err)
	}

	// Verify Close() / cancel() stops cleanly without hanging.
	cancel()
	s.Close()
}

func TestMemoryStore_ValueCopyIsolation(t *testing.T) {
	s, _ := newTestStore(t, 100, time.Hour)
	ctx := context.Background()

	// Save block with LatestClass containing Evidence map.
	b := domain.RegisteredBlock{
		BlockID:     "blk-iso",
		ServiceName: "svc",
		LatestClass: &domain.ClassificationResult{
			BlockID:  "blk-iso",
			Category: domain.CategorySilent,
			Evidence: map[string]any{"key": "original"},
		},
	}
	if err := s.SaveBlock(ctx, b); err != nil {
		t.Fatalf("SaveBlock failed: %v", err)
	}

	gotB, err := s.GetBlock(ctx, "blk-iso")
	if err != nil {
		t.Fatalf("GetBlock failed: %v", err)
	}
	gotB.ServiceName = "mutated"
	gotB.LatestClass.Category = domain.CategoryResilient
	gotB.LatestClass.Evidence["key"] = "mutated"

	gotB2, _ := s.GetBlock(ctx, "blk-iso")
	if gotB2.ServiceName != "svc" || gotB2.LatestClass.Category != domain.CategorySilent || gotB2.LatestClass.Evidence["key"] != "original" {
		t.Fatalf("internal block state was mutated: %+v", gotB2)
	}

	// SaveChaosEvent isolation.
	ev := domain.ChaosEvent{
		InjectionID: "inj-iso",
		BlockID:     "blk-iso",
		TraceID:     "trace-iso",
		Metadata:    map[string]string{"m": "orig"},
		Fault: &domain.FaultSpec{
			FaultType:  "GENERIC_ERROR",
			Attributes: map[string]string{"a": "orig"},
		},
		OccurredAt: time.Now(),
	}
	if err := s.SaveChaosEvent(ctx, ev); err != nil {
		t.Fatalf("SaveChaosEvent failed: %v", err)
	}

	gotEv, _ := s.GetChaosEvent(ctx, "inj-iso")
	gotEv.Metadata["m"] = "mutated"
	gotEv.Fault.Attributes["a"] = "mutated"

	gotEv2, _ := s.GetChaosEvent(ctx, "inj-iso")
	if gotEv2.Metadata["m"] != "orig" || gotEv2.Fault.Attributes["a"] != "orig" {
		t.Fatalf("internal event state was mutated: %+v", gotEv2)
	}
}

func TestMemoryStore_ClassificationsCapAndLatestClass(t *testing.T) {
	s, _ := newTestStore(t, 100, time.Hour)
	ctx := context.Background()

	if err := s.SaveBlock(ctx, domain.RegisteredBlock{BlockID: "blk-c", ServiceName: "svc"}); err != nil {
		t.Fatalf("SaveBlock failed: %v", err)
	}

	// Save 105 classifications; cap is 100.
	for i := 1; i <= 105; i++ {
		c := domain.ClassificationResult{
			BlockID:     "blk-c",
			InjectionID: fmt.Sprintf("inj-%d", i),
			Category:    domain.CategoryDebuggable,
		}
		if err := s.SaveClassification(ctx, c); err != nil {
			t.Fatalf("SaveClassification %d failed: %v", i, err)
		}
	}

	list, err := s.ListClassifications(ctx, "blk-c")
	if err != nil {
		t.Fatalf("ListClassifications failed: %v", err)
	}
	if len(list) != 100 {
		t.Fatalf("expected 100 classifications (capped), got %d", len(list))
	}
	if list[0].InjectionID != "inj-6" || list[99].InjectionID != "inj-105" {
		t.Fatalf("unexpected classification window: first=%s last=%s", list[0].InjectionID, list[99].InjectionID)
	}

	b, err := s.GetBlock(ctx, "blk-c")
	if err != nil {
		t.Fatalf("GetBlock failed: %v", err)
	}
	if b.LatestClass == nil || b.LatestClass.InjectionID != "inj-105" {
		t.Fatalf("expected LatestClass to be inj-105, got %+v", b.LatestClass)
	}
}

func TestMemoryStore_PoliciesAndReset(t *testing.T) {
	s, _ := newTestStore(t, 100, time.Hour)
	ctx := context.Background()

	if err := s.DeletePolicy(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on DeletePolicy, got %v", err)
	}

	p := domain.ChaosPolicy{
		PolicyID: "pol-1",
		Mode:     "always",
		Enabled:  true,
		Fault:    domain.FaultSpec{FaultType: "GENERIC_ERROR", ErrorMessage: "boom"},
	}
	if err := s.SavePolicy(ctx, p); err != nil {
		t.Fatalf("SavePolicy failed: %v", err)
	}
	if err := s.SaveBlock(ctx, domain.RegisteredBlock{BlockID: "blk-r"}); err != nil {
		t.Fatalf("SaveBlock failed: %v", err)
	}
	if err := s.SaveChaosEvent(ctx, domain.ChaosEvent{InjectionID: "inj-r", BlockID: "blk-r", OccurredAt: time.Now()}); err != nil {
		t.Fatalf("SaveChaosEvent failed: %v", err)
	}

	// Reset preserves policies, clears blocks/events/classifications.
	if err := s.Reset(ctx); err != nil {
		t.Fatalf("Reset failed: %v", err)
	}
	if blocks, _ := s.ListBlocks(ctx); len(blocks) != 0 {
		t.Fatalf("expected 0 blocks after Reset, got %d", len(blocks))
	}
	if pols, _ := s.ListPolicies(ctx); len(pols) != 1 {
		t.Fatalf("expected 1 policy preserved after Reset, got %d", len(pols))
	}

	// DeletePolicy removes it.
	if err := s.DeletePolicy(ctx, "pol-1"); err != nil {
		t.Fatalf("DeletePolicy failed: %v", err)
	}
	if pols, _ := s.ListPolicies(ctx); len(pols) != 0 {
		t.Fatalf("expected 0 policies after DeletePolicy, got %d", len(pols))
	}
}

func TestMemoryStore_ConcurrentStress(t *testing.T) {
	s, _ := newTestStore(t, 200, time.Hour)
	ctx := context.Background()

	const workers = 16
	const iters = 50
	var wg sync.WaitGroup
	wg.Add(workers)

	for w := 0; w < workers; w++ {
		go func(id int) {
			defer wg.Done()
			blockID := fmt.Sprintf("blk-%d", id%4)
			_ = s.SaveBlock(ctx, domain.RegisteredBlock{BlockID: blockID, ServiceName: "svc"})
			for i := 0; i < iters; i++ {
				_ = s.RecordTrapHit(ctx, blockID, i%2 == 0)
				_ = s.SaveChaosEvent(ctx, domain.ChaosEvent{
					InjectionID: fmt.Sprintf("inj-%d-%d", id, i),
					BlockID:     blockID,
					TraceID:     fmt.Sprintf("trace-%d", i%5),
					OccurredAt:  time.Now(),
				})
				_, _ = s.ListBlocks(ctx)
				_, _ = s.FindChaosEventsByTrace(ctx, fmt.Sprintf("trace-%d", i%5))
				_ = s.SaveClassification(ctx, domain.ClassificationResult{
					BlockID:     blockID,
					InjectionID: fmt.Sprintf("inj-%d-%d", id, i),
					Category:    domain.CategoryObservable,
				})
				_, _ = s.ListClassifications(ctx, blockID)
			}
		}(w)
	}
	wg.Wait()
}
