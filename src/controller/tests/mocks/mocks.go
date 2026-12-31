package mocks

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/traceguard/controller/internal/domain"
)

var (
	ErrNotFound = errors.New("not found")
)

// Compile-time interface assertions.
var (
	_ domain.StateStore      = (*MockStateStore)(nil)
	_ domain.EventBus        = (*MockEventBus)(nil)
	_ domain.MetricsRecorder = (*MockMetricsRecorder)(nil)
	_ domain.BlockClassifier = (*MockBlockClassifier)(nil)
	_ domain.ChaosDecider    = (*MockChaosDecider)(nil)
)

// MockStateStore is a thread-safe in-memory mock of domain.StateStore.
type MockStateStore struct {
	mu              sync.Mutex
	Blocks          map[string]domain.RegisteredBlock
	TrapHits        map[string]int
	InjectedHits    map[string]int
	ChaosEvents     map[string]domain.ChaosEvent
	Classifications map[string][]domain.ClassificationResult
	Policies        map[string]domain.ChaosPolicy
	Err             error
}

// NewMockStateStore creates an initialized MockStateStore.
func NewMockStateStore() *MockStateStore {
	return &MockStateStore{
		Blocks:          make(map[string]domain.RegisteredBlock),
		TrapHits:        make(map[string]int),
		InjectedHits:    make(map[string]int),
		ChaosEvents:     make(map[string]domain.ChaosEvent),
		Classifications: make(map[string][]domain.ClassificationResult),
		Policies:        make(map[string]domain.ChaosPolicy),
	}
}

func (m *MockStateStore) SaveBlock(_ context.Context, block domain.RegisteredBlock) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.Blocks[block.BlockID] = block
	return nil
}

func (m *MockStateStore) GetBlock(_ context.Context, blockID string) (domain.RegisteredBlock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return domain.RegisteredBlock{}, m.Err
	}
	b, ok := m.Blocks[blockID]
	if !ok {
		return domain.RegisteredBlock{}, ErrNotFound
	}
	return b, nil
}

func (m *MockStateStore) ListBlocks(_ context.Context) ([]domain.RegisteredBlock, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return nil, m.Err
	}
	out := make([]domain.RegisteredBlock, 0, len(m.Blocks))
	for _, b := range m.Blocks {
		out = append(out, b)
	}
	return out, nil
}

func (m *MockStateStore) RecordTrapHit(_ context.Context, blockID string, injected bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.TrapHits[blockID]++
	if injected {
		m.InjectedHits[blockID]++
	}
	return nil
}

func (m *MockStateStore) SaveChaosEvent(_ context.Context, event domain.ChaosEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.ChaosEvents[event.InjectionID] = event
	return nil
}

func (m *MockStateStore) GetChaosEvent(_ context.Context, injectionID string) (domain.ChaosEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return domain.ChaosEvent{}, m.Err
	}
	ev, ok := m.ChaosEvents[injectionID]
	if !ok {
		return domain.ChaosEvent{}, ErrNotFound
	}
	return ev, nil
}

func (m *MockStateStore) FindChaosEventsByTrace(_ context.Context, traceID string) ([]domain.ChaosEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return nil, m.Err
	}
	var out []domain.ChaosEvent
	for _, ev := range m.ChaosEvents {
		if ev.TraceID == traceID {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (m *MockStateStore) SaveClassification(_ context.Context, result domain.ClassificationResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.Classifications[result.BlockID] = append(m.Classifications[result.BlockID], result)
	return nil
}

func (m *MockStateStore) ListClassifications(_ context.Context, blockID string) ([]domain.ClassificationResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return nil, m.Err
	}
	src := m.Classifications[blockID]
	out := make([]domain.ClassificationResult, len(src))
	copy(out, src)
	return out, nil
}

func (m *MockStateStore) SavePolicy(_ context.Context, policy domain.ChaosPolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.Policies[policy.PolicyID] = policy
	return nil
}

func (m *MockStateStore) ListPolicies(_ context.Context) ([]domain.ChaosPolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return nil, m.Err
	}
	out := make([]domain.ChaosPolicy, 0, len(m.Policies))
	for _, p := range m.Policies {
		out = append(out, p)
	}
	return out, nil
}

func (m *MockStateStore) DeletePolicy(_ context.Context, policyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	if _, ok := m.Policies[policyID]; !ok {
		return ErrNotFound
	}
	delete(m.Policies, policyID)
	return nil
}

func (m *MockStateStore) Reset(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Err != nil {
		return m.Err
	}
	m.Blocks = make(map[string]domain.RegisteredBlock)
	m.TrapHits = make(map[string]int)
	m.InjectedHits = make(map[string]int)
	m.ChaosEvents = make(map[string]domain.ChaosEvent)
	m.Classifications = make(map[string][]domain.ClassificationResult)
	m.Policies = make(map[string]domain.ChaosPolicy)
	return nil
}

// PublishedEvent represents a single event recorded by MockEventBus.
type PublishedEvent struct {
	Topic   string
	Payload any
}

// MockEventBus is a thread-safe mock of domain.EventBus that records published events.
type MockEventBus struct {
	mu          sync.Mutex
	Events      []PublishedEvent
	Subscribers map[string][]chan any
}

// NewMockEventBus creates an initialized MockEventBus.
func NewMockEventBus() *MockEventBus {
	return &MockEventBus{
		Subscribers: make(map[string][]chan any),
	}
}

func (m *MockEventBus) Publish(topic string, payload any) {
	m.mu.Lock()
	m.Events = append(m.Events, PublishedEvent{Topic: topic, Payload: payload})
	subs := make([]chan any, len(m.Subscribers[topic]))
	copy(subs, m.Subscribers[topic])
	m.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- payload:
		default:
		}
	}
}

func (m *MockEventBus) Subscribe(topic string) <-chan any {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan any, 16)
	m.Subscribers[topic] = append(m.Subscribers[topic], ch)
	return ch
}

// PublishedCount returns the number of published events in a thread-safe manner.
func (m *MockEventBus) PublishedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.Events)
}

// TrapEvaluationCall records a call to RecordTrapEvaluation.
type TrapEvaluationCall struct {
	Service  string
	BlockID  string
	Injected bool
	Duration time.Duration
}

// OTLPIngestionCall records a call to RecordOTLPIngestion.
type OTLPIngestionCall struct {
	Signal string
	Count  int
}

// MockMetricsRecorder is a thread-safe mock of domain.MetricsRecorder.
type MockMetricsRecorder struct {
	mu              sync.Mutex
	TrapEvaluations []TrapEvaluationCall
	Classifications []domain.ClassificationResult
	OTLPIngestions  []OTLPIngestionCall
}

// NewMockMetricsRecorder creates an initialized MockMetricsRecorder.
func NewMockMetricsRecorder() *MockMetricsRecorder {
	return &MockMetricsRecorder{}
}

func (m *MockMetricsRecorder) RecordTrapEvaluation(service, blockID string, injected bool, duration time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.TrapEvaluations = append(m.TrapEvaluations, TrapEvaluationCall{
		Service:  service,
		BlockID:  blockID,
		Injected: injected,
		Duration: duration,
	})
}

func (m *MockMetricsRecorder) RecordClassification(result domain.ClassificationResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Classifications = append(m.Classifications, result)
}

func (m *MockMetricsRecorder) RecordOTLPIngestion(signal string, count int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.OTLPIngestions = append(m.OTLPIngestions, OTLPIngestionCall{
		Signal: signal,
		Count:  count,
	})
}

// MockBlockClassifier is a thread-safe mock of domain.BlockClassifier.
type MockBlockClassifier struct {
	mu            sync.Mutex
	ClassifyFn    func(ctx context.Context, bundle domain.TraceBundle) (domain.ClassificationResult, error)
	DefaultResult domain.ClassificationResult
	Calls         []domain.TraceBundle
}

func (m *MockBlockClassifier) Classify(ctx context.Context, bundle domain.TraceBundle) (domain.ClassificationResult, error) {
	m.mu.Lock()
	m.Calls = append(m.Calls, bundle)
	fn := m.ClassifyFn
	def := m.DefaultResult
	m.mu.Unlock()

	if fn != nil {
		return fn(ctx, bundle)
	}
	return def, nil
}

// MockChaosDecider is a thread-safe mock of domain.ChaosDecider.
type MockChaosDecider struct {
	mu              sync.Mutex
	EvaluateFn      func(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error)
	DefaultDecision domain.InjectionDecision
	Calls           []domain.TrapContext
}

func (m *MockChaosDecider) EvaluateTrap(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error) {
	m.mu.Lock()
	m.Calls = append(m.Calls, trap)
	fn := m.EvaluateFn
	def := m.DefaultDecision
	m.mu.Unlock()

	if fn != nil {
		return fn(ctx, trap)
	}
	return def, nil
}
