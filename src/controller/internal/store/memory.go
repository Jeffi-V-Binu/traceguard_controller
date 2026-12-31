package store

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
)

const (
	defaultMaxEvents           = 50000
	defaultEventTTL            = 1 * time.Hour
	defaultCleanupInterval     = 1 * time.Minute
	maxClassificationsPerBlock = 100
)

// Compile-time check that MemoryStore implements domain.StateStore.
var _ domain.StateStore = (*MemoryStore)(nil)

// MemoryStore is a thread-safe in-memory implementation of domain.StateStore
// with bounded event retention, TTL-based expiration, and deep-copy semantics.
type MemoryStore struct {
	mu sync.RWMutex

	maxEvents int
	eventTTL  time.Duration

	blocks          map[string]domain.RegisteredBlock
	eventsByID      map[string]domain.ChaosEvent
	eventOrder      []string
	eventsByTrace   map[string][]string
	classifications map[string][]domain.ClassificationResult
	policies        map[string]domain.ChaosPolicy

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewMemoryStore creates a new MemoryStore and starts a background cleanup goroutine
// that evicts expired chaos events until ctx is cancelled or Close is called.
func NewMemoryStore(ctx context.Context, cfg config.StoreConfig) *MemoryStore {
	if ctx == nil {
		ctx = context.Background()
	}

	maxEvents := cfg.MaxEvents
	if maxEvents <= 0 {
		maxEvents = defaultMaxEvents
	}

	eventTTL := cfg.EventTTL
	if eventTTL <= 0 {
		eventTTL = defaultEventTTL
	}

	cleanupInterval := defaultCleanupInterval
	if half := eventTTL / 2; half > 0 && half < cleanupInterval {
		cleanupInterval = half
	}

	runCtx, cancel := context.WithCancel(ctx)

	s := &MemoryStore{
		maxEvents:       maxEvents,
		eventTTL:        eventTTL,
		blocks:          make(map[string]domain.RegisteredBlock),
		eventsByID:      make(map[string]domain.ChaosEvent),
		eventOrder:      make([]string, 0),
		eventsByTrace:   make(map[string][]string),
		classifications: make(map[string][]domain.ClassificationResult),
		policies:        make(map[string]domain.ChaosPolicy),
		cancel:          cancel,
	}

	s.wg.Add(1)
	go s.cleanupLoop(runCtx, cleanupInterval)

	return s
}

// Close stops the background cleanup goroutine and waits for it to exit.
func (s *MemoryStore) Close() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

func (s *MemoryStore) cleanupLoop(ctx context.Context, interval time.Duration) {
	defer s.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.evictExpired(now)
		}
	}
}

func (s *MemoryStore) evictExpired(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.eventOrder) == 0 {
		return
	}

	kept := s.eventOrder[:0]
	for _, id := range s.eventOrder {
		ev, ok := s.eventsByID[id]
		if !ok {
			continue
		}
		if !ev.OccurredAt.IsZero() && now.Sub(ev.OccurredAt) > s.eventTTL {
			delete(s.eventsByID, id)
			s.removeTraceIndexLocked(ev.TraceID, id)
			continue
		}
		kept = append(kept, id)
	}
	s.eventOrder = kept
}

// SaveBlock stores or updates a registered block.
func (s *MemoryStore) SaveBlock(_ context.Context, block domain.RegisteredBlock) error {
	if block.BlockID == "" {
		return domain.ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.blocks[block.BlockID] = cloneBlock(block)
	return nil
}

// GetBlock retrieves a registered block by ID.
func (s *MemoryStore) GetBlock(_ context.Context, blockID string) (domain.RegisteredBlock, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	block, ok := s.blocks[blockID]
	if !ok {
		return domain.RegisteredBlock{}, domain.ErrNotFound
	}
	return cloneBlock(block), nil
}

// ListBlocks returns deep copies of all registered blocks.
func (s *MemoryStore) ListBlocks(_ context.Context) ([]domain.RegisteredBlock, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]domain.RegisteredBlock, 0, len(s.blocks))
	for _, block := range s.blocks {
		out = append(out, cloneBlock(block))
	}
	return out, nil
}

// RecordTrapHit increments hit (and optionally inject) counters for an existing block.
func (s *MemoryStore) RecordTrapHit(_ context.Context, blockID string, injected bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	block, ok := s.blocks[blockID]
	if !ok {
		return domain.ErrNotFound
	}

	block.HitCount++
	if injected {
		block.InjectCount++
	}
	block.LastSeenAt = time.Now().UTC()
	s.blocks[blockID] = block
	return nil
}

// SaveChaosEvent stores a chaos event, enforcing maxEvents via FIFO eviction
// and maintaining the trace_id secondary index.
func (s *MemoryStore) SaveChaosEvent(_ context.Context, event domain.ChaosEvent) error {
	if event.InjectionID == "" {
		return domain.ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cloned := cloneChaosEvent(event)

	if existing, exists := s.eventsByID[cloned.InjectionID]; exists {
		if existing.TraceID != cloned.TraceID {
			s.removeTraceIndexLocked(existing.TraceID, cloned.InjectionID)
			s.addTraceIndexLocked(cloned.TraceID, cloned.InjectionID)
		}
		s.eventsByID[cloned.InjectionID] = cloned
		return nil
	}

	for len(s.eventOrder) >= s.maxEvents {
		oldestID := s.eventOrder[0]
		s.eventOrder = s.eventOrder[1:]
		if oldest, ok := s.eventsByID[oldestID]; ok {
			delete(s.eventsByID, oldestID)
			s.removeTraceIndexLocked(oldest.TraceID, oldestID)
		}
	}

	s.eventsByID[cloned.InjectionID] = cloned
	s.eventOrder = append(s.eventOrder, cloned.InjectionID)
	s.addTraceIndexLocked(cloned.TraceID, cloned.InjectionID)
	return nil
}

// GetChaosEvent retrieves a chaos event by injection ID.
func (s *MemoryStore) GetChaosEvent(_ context.Context, injectionID string) (domain.ChaosEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ev, ok := s.eventsByID[injectionID]
	if !ok {
		return domain.ChaosEvent{}, domain.ErrNotFound
	}
	return cloneChaosEvent(ev), nil
}

// FindChaosEventsByTrace returns all chaos events associated with the given trace ID.
func (s *MemoryStore) FindChaosEventsByTrace(_ context.Context, traceID string) ([]domain.ChaosEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if traceID == "" {
		return []domain.ChaosEvent{}, nil
	}

	ids := s.eventsByTrace[traceID]
	out := make([]domain.ChaosEvent, 0, len(ids))
	for _, id := range ids {
		if ev, ok := s.eventsByID[id]; ok {
			out = append(out, cloneChaosEvent(ev))
		}
	}
	return out, nil
}

// SaveClassification stores a classification result for a block (capped at maxClassificationsPerBlock)
// and updates the block's LatestClass if the block is registered.
func (s *MemoryStore) SaveClassification(_ context.Context, result domain.ClassificationResult) error {
	if result.BlockID == "" {
		return domain.ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cloned := cloneClassification(result)
	list := append(s.classifications[cloned.BlockID], cloned)
	if len(list) > maxClassificationsPerBlock {
		list = list[len(list)-maxClassificationsPerBlock:]
	}
	s.classifications[cloned.BlockID] = list

	if block, ok := s.blocks[cloned.BlockID]; ok {
		latest := cloneClassification(cloned)
		block.LatestClass = &latest
		s.blocks[cloned.BlockID] = block
	}

	return nil
}

// ListClassifications returns deep copies of stored classification results for a block.
func (s *MemoryStore) ListClassifications(_ context.Context, blockID string) ([]domain.ClassificationResult, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	list := s.classifications[blockID]
	out := make([]domain.ClassificationResult, 0, len(list))
	for _, res := range list {
		out = append(out, cloneClassification(res))
	}
	return out, nil
}

// SavePolicy stores or updates a chaos policy.
func (s *MemoryStore) SavePolicy(_ context.Context, policy domain.ChaosPolicy) error {
	if policy.PolicyID == "" {
		return domain.ErrInvalidInput
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.policies[policy.PolicyID] = clonePolicy(policy)
	return nil
}

// ListPolicies returns deep copies of all stored chaos policies.
func (s *MemoryStore) ListPolicies(_ context.Context) ([]domain.ChaosPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]domain.ChaosPolicy, 0, len(s.policies))
	for _, p := range s.policies {
		out = append(out, clonePolicy(p))
	}
	return out, nil
}

// DeletePolicy removes a chaos policy by ID.
func (s *MemoryStore) DeletePolicy(_ context.Context, policyID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.policies[policyID]; !ok {
		return domain.ErrNotFound
	}
	delete(s.policies, policyID)
	return nil
}

// Reset clears blocks, chaos events, trace indices, and classifications while preserving policies.
func (s *MemoryStore) Reset(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.blocks = make(map[string]domain.RegisteredBlock)
	s.eventsByID = make(map[string]domain.ChaosEvent)
	s.eventOrder = make([]string, 0)
	s.eventsByTrace = make(map[string][]string)
	s.classifications = make(map[string][]domain.ClassificationResult)
	return nil
}

func (s *MemoryStore) addTraceIndexLocked(traceID, injectionID string) {
	if traceID == "" {
		return
	}
	s.eventsByTrace[traceID] = append(s.eventsByTrace[traceID], injectionID)
}

func (s *MemoryStore) removeTraceIndexLocked(traceID, injectionID string) {
	if traceID == "" {
		return
	}
	ids, ok := s.eventsByTrace[traceID]
	if !ok {
		return
	}
	filtered := ids[:0]
	for _, id := range ids {
		if id != injectionID {
			filtered = append(filtered, id)
		}
	}
	if len(filtered) == 0 {
		delete(s.eventsByTrace, traceID)
	} else {
		s.eventsByTrace[traceID] = filtered
	}
}

func cloneFaultSpec(f *domain.FaultSpec) *domain.FaultSpec {
	if f == nil {
		return nil
	}
	cp := *f
	cp.Attributes = maps.Clone(f.Attributes)
	return &cp
}

func cloneBlock(b domain.RegisteredBlock) domain.RegisteredBlock {
	cp := b
	if b.LatestClass != nil {
		c := cloneClassification(*b.LatestClass)
		cp.LatestClass = &c
	}
	return cp
}

func cloneChaosEvent(e domain.ChaosEvent) domain.ChaosEvent {
	cp := e
	cp.Fault = cloneFaultSpec(e.Fault)
	cp.Metadata = maps.Clone(e.Metadata)
	return cp
}

func cloneClassification(c domain.ClassificationResult) domain.ClassificationResult {
	cp := c
	cp.Evidence = maps.Clone(c.Evidence)
	return cp
}

func clonePolicy(p domain.ChaosPolicy) domain.ChaosPolicy {
	cp := p
	cp.Fault.Attributes = maps.Clone(p.Fault.Attributes)
	return cp
}
