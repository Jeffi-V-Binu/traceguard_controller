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
	"github.com/traceguard/controller/internal/store"
)

func TestRegistry_RegisterBlock_UpfrontAndValidation(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100})
	reg := chaos.NewRegistry(st)

	// Empty block_id -> ErrInvalidInput
	err := reg.RegisterBlock(ctx, domain.RegisteredBlock{BlockID: ""})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty block_id, got %v", err)
	}

	// GetBlock empty -> ErrInvalidInput
	if _, err := reg.GetBlock(ctx, ""); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for GetBlock empty, got %v", err)
	}

	// GetBlock not found -> ErrNotFound
	if _, err := reg.GetBlock(ctx, "missing_block"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing block, got %v", err)
	}

	// Upfront registration with empty service_name defaults to "unknown-service"
	err = reg.RegisterBlock(ctx, domain.RegisteredBlock{
		BlockID:      "block_1",
		FilePath:     "src/app.js",
		LineNumber:   42,
		FunctionName: "handleOrder",
	})
	if err != nil {
		t.Fatalf("RegisterBlock failed: %v", err)
	}

	got, err := reg.GetBlock(ctx, "block_1")
	if err != nil {
		t.Fatalf("GetBlock failed: %v", err)
	}
	if got.ServiceName != "unknown-service" {
		t.Errorf("expected default ServiceName 'unknown-service', got %q", got.ServiceName)
	}
	if got.FirstSeenAt.IsZero() || got.LastSeenAt.IsZero() {
		t.Errorf("expected non-zero FirstSeenAt and LastSeenAt")
	}

	blocks, err := reg.ListBlocks(ctx)
	if err != nil || len(blocks) != 1 {
		t.Fatalf("expected 1 block in ListBlocks, got %d (err=%v)", len(blocks), err)
	}
}

func TestRegistry_ReRegistrationPreservesCountersAndClassification(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100})
	reg := chaos.NewRegistry(st)

	firstSeen := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	err := st.SaveBlock(ctx, domain.RegisteredBlock{
		BlockID:      "block_preserve",
		ServiceName:  "orders-api",
		FilePath:     "src/old.js",
		LineNumber:   10,
		FunctionName: "oldFn",
		HitCount:     15,
		InjectCount:  4,
		LatestClass:  &domain.ClassificationResult{Category: domain.CategoryResilient},
		FirstSeenAt:  firstSeen,
		LastSeenAt:   firstSeen,
	})
	if err != nil {
		t.Fatalf("SaveBlock failed: %v", err)
	}

	// Re-register with updated metadata
	err = reg.RegisterBlock(ctx, domain.RegisteredBlock{
		BlockID:      "block_preserve",
		ServiceName:  "orders-api-v2",
		FilePath:     "src/new.js",
		LineNumber:   25,
		FunctionName: "newFn",
	})
	if err != nil {
		t.Fatalf("re-RegisterBlock failed: %v", err)
	}

	got, err := reg.GetBlock(ctx, "block_preserve")
	if err != nil {
		t.Fatalf("GetBlock failed: %v", err)
	}
	if got.HitCount != 15 {
		t.Errorf("HitCount overwritten: got %d, want 15", got.HitCount)
	}
	if got.InjectCount != 4 {
		t.Errorf("InjectCount overwritten: got %d, want 4", got.InjectCount)
	}
	if got.LatestClass == nil || got.LatestClass.Category != domain.CategoryResilient {
		t.Errorf("LatestClass overwritten: got %+v, want %q", got.LatestClass, domain.CategoryResilient)
	}
	if !got.FirstSeenAt.Equal(firstSeen) {
		t.Errorf("FirstSeenAt overwritten: got %v, want %v", got.FirstSeenAt, firstSeen)
	}
	if got.FilePath != "src/new.js" || got.LineNumber != 25 || got.FunctionName != "newFn" || got.ServiceName != "orders-api-v2" {
		t.Errorf("expected metadata to be updated, got %+v", got)
	}
}

func TestRegistry_EnsureRegistered_LazyAndConcurrent(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100})
	reg := chaos.NewRegistry(st)

	if _, err := reg.EnsureRegistered(ctx, domain.TrapContext{BlockID: ""}); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty BlockID, got %v", err)
	}

	// Lazy auto-registration
	b, err := reg.EnsureRegistered(ctx, domain.TrapContext{
		BlockID:      "lazy_1",
		FilePath:     "src/lazy.js",
		LineNumber:   99,
		FunctionName: "doWork",
	})
	if err != nil {
		t.Fatalf("EnsureRegistered failed: %v", err)
	}
	if b.ServiceName != "unknown-service" {
		t.Errorf("expected default ServiceName 'unknown-service', got %q", b.ServiceName)
	}

	// Concurrent EnsureRegistered calls
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, err := reg.EnsureRegistered(ctx, domain.TrapContext{
				BlockID:     fmt.Sprintf("concurrent_%d", idx%5),
				ServiceName: "svc-a",
			})
			if err != nil {
				t.Errorf("concurrent EnsureRegistered failed: %v", err)
			}
		}(i)
	}
	wg.Wait()
}
