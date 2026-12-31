package chaos

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/traceguard/controller/internal/domain"
)

const defaultServiceName = "unknown-service"

// Registry manages the catalog of known try-catch blocks across instrumented services.
type Registry struct {
	mu    sync.Mutex
	store domain.StateStore
}

// NewRegistry creates a new TrapRegistry backed by the given StateStore.
func NewRegistry(store domain.StateStore) *Registry {
	return &Registry{
		store: store,
	}
}

// RegisterBlock registers or updates a block's metadata while preserving runtime counters
// and classification state on re-registration.
func (r *Registry) RegisterBlock(ctx context.Context, block domain.RegisteredBlock) error {
	if block.BlockID == "" {
		return domain.ErrInvalidInput
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now().UTC()
	existing, err := r.store.GetBlock(ctx, block.BlockID)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if block.ServiceName == "" {
			block.ServiceName = defaultServiceName
		}
		if block.FirstSeenAt.IsZero() {
			block.FirstSeenAt = now
		}
		if block.LastSeenAt.IsZero() {
			block.LastSeenAt = block.FirstSeenAt
		}
		return r.store.SaveBlock(ctx, block)
	}

	merged := mergeBlock(existing, block, now)
	return r.store.SaveBlock(ctx, merged)
}

// EnsureRegistered lazily registers a block from a TrapContext if not already known,
// or updates its metadata and LastSeenAt timestamp while preserving counters.
func (r *Registry) EnsureRegistered(ctx context.Context, trap domain.TrapContext) (domain.RegisteredBlock, error) {
	if trap.BlockID == "" {
		return domain.RegisteredBlock{}, domain.ErrInvalidInput
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	ts := trap.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}

	incoming := domain.RegisteredBlock{
		BlockID:      trap.BlockID,
		ServiceName:  trap.ServiceName,
		FilePath:     trap.FilePath,
		LineNumber:   trap.LineNumber,
		FunctionName: trap.FunctionName,
		FirstSeenAt:  ts,
		LastSeenAt:   ts,
	}

	existing, err := r.store.GetBlock(ctx, trap.BlockID)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			return domain.RegisteredBlock{}, err
		}
		if incoming.ServiceName == "" {
			incoming.ServiceName = defaultServiceName
		}
		if err := r.store.SaveBlock(ctx, incoming); err != nil {
			return domain.RegisteredBlock{}, err
		}
		return incoming, nil
	}

	merged := mergeBlock(existing, incoming, ts)
	if err := r.store.SaveBlock(ctx, merged); err != nil {
		return domain.RegisteredBlock{}, err
	}
	return merged, nil
}

// ListBlocks returns all registered blocks from the store.
func (r *Registry) ListBlocks(ctx context.Context) ([]domain.RegisteredBlock, error) {
	return r.store.ListBlocks(ctx)
}

// GetBlock retrieves a single registered block by ID.
func (r *Registry) GetBlock(ctx context.Context, blockID string) (domain.RegisteredBlock, error) {
	if blockID == "" {
		return domain.RegisteredBlock{}, domain.ErrInvalidInput
	}
	return r.store.GetBlock(ctx, blockID)
}

func mergeBlock(existing, incoming domain.RegisteredBlock, now time.Time) domain.RegisteredBlock {
	merged := existing

	if incoming.ServiceName != "" {
		merged.ServiceName = incoming.ServiceName
	} else if merged.ServiceName == "" {
		merged.ServiceName = defaultServiceName
	}

	if incoming.FilePath != "" {
		merged.FilePath = incoming.FilePath
	}
	if incoming.LineNumber > 0 {
		merged.LineNumber = incoming.LineNumber
	}
	if incoming.FunctionName != "" {
		merged.FunctionName = incoming.FunctionName
	}

	if merged.FirstSeenAt.IsZero() {
		if !incoming.FirstSeenAt.IsZero() {
			merged.FirstSeenAt = incoming.FirstSeenAt
		} else {
			merged.FirstSeenAt = now
		}
	}

	if !incoming.LastSeenAt.IsZero() {
		merged.LastSeenAt = incoming.LastSeenAt
	} else {
		merged.LastSeenAt = now
	}

	return merged
}
