package telemetry

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/store"
)

type spyMetrics struct {
	mu              sync.Mutex
	ingested        map[string]int
	classifications []domain.ClassificationResult
}

func newSpyMetrics() *spyMetrics {
	return &spyMetrics{ingested: make(map[string]int)}
}

func (m *spyMetrics) RecordTrapEvaluation(_, _ string, _ bool, _ time.Duration) {}

func (m *spyMetrics) RecordClassification(res domain.ClassificationResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.classifications = append(m.classifications, res)
}

func (m *spyMetrics) RecordOTLPIngestion(signal string, count int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ingested[signal] += count
}

func (m *spyMetrics) classificationCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.classifications)
}

func (m *spyMetrics) ingestedCount(signal string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ingested[signal]
}

type funcClassifier struct {
	fn func(ctx context.Context, bundle domain.TraceBundle) (domain.ClassificationResult, error)
}

func (f funcClassifier) Classify(ctx context.Context, bundle domain.TraceBundle) (domain.ClassificationResult, error) {
	return f.fn(ctx, bundle)
}

func TestCorrelator_PrimaryTraceIDMatchAndSettleFlush(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100, EventTTL: time.Minute})
	bus := events.NewBus(64)
	defer bus.Close()
	met := newSpyMetrics()

	correlatedCh := bus.Subscribe("trace.correlated")
	spanCh := bus.Subscribe("otlp.span.received")

	const traceID = "0102030405060708090a0b0c0d0e0f10"
	_ = st.SaveChaosEvent(context.Background(), domain.ChaosEvent{
		InjectionID: "inj-1",
		BlockID:     "blk-1",
		ServiceName: "orders",
		TraceID:     traceID,
		Injected:    true,
		OccurredAt:  time.Now().UTC(),
	})

	var bundlesMu sync.Mutex
	var gotBundles []domain.TraceBundle
	clf := funcClassifier{fn: func(_ context.Context, b domain.TraceBundle) (domain.ClassificationResult, error) {
		bundlesMu.Lock()
		gotBundles = append(gotBundles, b)
		bundlesMu.Unlock()
		return domain.ClassificationResult{
			BlockID:     b.ChaosEvent.BlockID,
			ServiceName: b.ChaosEvent.ServiceName,
			InjectionID: b.ChaosEvent.InjectionID,
			TraceID:     b.ChaosEvent.TraceID,
			Category:    domain.CategoryDebuggable,
		}, nil
	}}

	corr := NewCorrelator(st, clf, bus, met, nil, config.TelemetryConfig{
		CorrelationWindow: 2 * time.Second,
		MaxPendingTraces:  100,
	})
	corr.settleGrace = 40 * time.Millisecond
	defer func() { _ = corr.Close(context.Background()) }()

	err := corr.IngestSpans(context.Background(), []domain.NormalizedSpan{
		{TraceID: traceID, SpanID: "1111111111111111", Kind: "SERVER", ServiceName: "orders", HTTPStatus: 500},
	})
	if err != nil {
		t.Fatalf("IngestSpans failed: %v", err)
	}
	err = corr.IngestLogs(context.Background(), []domain.NormalizedLog{
		{TraceID: traceID, SpanID: "1111111111111111", SeverityText: "ERROR", Body: "boom"},
	})
	if err != nil {
		t.Fatalf("IngestLogs failed: %v", err)
	}

	select {
	case <-spanCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for otlp.span.received event")
	}

	select {
	case <-correlatedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for trace.correlated event")
	}

	bundlesMu.Lock()
	if len(gotBundles) != 1 {
		bundlesMu.Unlock()
		t.Fatalf("expected 1 bundle, got %d", len(gotBundles))
	}
	b := gotBundles[0]
	bundlesMu.Unlock()

	if b.RootSpan == nil || b.RootSpan.HTTPStatus != 500 {
		t.Fatalf("expected root span with HTTPStatus=500, got %+v", b.RootSpan)
	}
	if len(b.Logs) != 1 || b.Logs[0].Body != "boom" {
		t.Fatalf("expected 1 correlated log, got %+v", b.Logs)
	}
	if met.ingestedCount("traces") != 1 || met.ingestedCount("logs") != 1 {
		t.Errorf("unexpected ingestion counts: traces=%d logs=%d", met.ingestedCount("traces"), met.ingestedCount("logs"))
	}
	if met.classificationCount() != 1 {
		t.Errorf("expected 1 recorded classification, got %d", met.classificationCount())
	}
}

func TestCorrelator_BackupAttributeMatch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100, EventTTL: time.Minute})

	_ = st.SaveChaosEvent(context.Background(), domain.ChaosEvent{
		InjectionID: "inj-attr-1",
		BlockID:     "blk-attr",
		ServiceName: "billing",
		Injected:    true,
		OccurredAt:  time.Now().UTC(),
	})

	var gotIDs []string
	var mu sync.Mutex
	clf := funcClassifier{fn: func(_ context.Context, b domain.TraceBundle) (domain.ClassificationResult, error) {
		mu.Lock()
		gotIDs = append(gotIDs, b.ChaosEvent.BlockID)
		mu.Unlock()
		return domain.ClassificationResult{BlockID: b.ChaosEvent.BlockID, Category: domain.CategorySilent}, nil
	}}

	corr := NewCorrelator(st, clf, nil, nil, nil, config.TelemetryConfig{
		CorrelationWindow: 2 * time.Second,
		MaxPendingTraces:  100,
	})
	corr.settleGrace = 30 * time.Millisecond

	_ = corr.IngestSpans(context.Background(), []domain.NormalizedSpan{
		{
			TraceID: "",
			SpanID:  "aaaa",
			Kind:    "SERVER",
			Attributes: map[string]any{
				"traceguard.injection_id": "inj-attr-1",
			},
		},
		{
			TraceID:     "",
			SpanID:      "bbbb",
			ServiceName: "billing",
			Kind:        "SERVER",
			Attributes: map[string]any{
				"traceguard.block_id": "blk-direct",
			},
		},
	})

	_ = corr.Close(context.Background())

	mu.Lock()
	defer mu.Unlock()
	if len(gotIDs) != 2 {
		t.Fatalf("expected 2 attribute-matched classifications, got %v", gotIDs)
	}
}

func TestCorrelator_CorrelationWindowTimeoutFlush(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100, EventTTL: time.Minute})

	const traceID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	_ = st.SaveChaosEvent(context.Background(), domain.ChaosEvent{
		InjectionID: "inj-win",
		BlockID:     "blk-win",
		ServiceName: "svc",
		TraceID:     traceID,
		Injected:    true,
	})

	var called atomic.Int32
	clf := funcClassifier{fn: func(_ context.Context, b domain.TraceBundle) (domain.ClassificationResult, error) {
		called.Add(1)
		return domain.ClassificationResult{BlockID: b.ChaosEvent.BlockID, Category: domain.CategoryObservable}, nil
	}}

	corr := NewCorrelator(st, clf, nil, nil, nil, config.TelemetryConfig{
		CorrelationWindow: 60 * time.Millisecond,
		MaxPendingTraces:  100,
	})
	defer func() { _ = corr.Close(context.Background()) }()

	// Non-SERVER span relies on correlation_window timeout.
	_ = corr.IngestSpans(context.Background(), []domain.NormalizedSpan{
		{TraceID: traceID, SpanID: "1", Kind: "INTERNAL", ServiceName: "svc"},
	})

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if called.Load() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected correlation_window timeout to trigger classification")
}

func TestCorrelator_BoundedMaxPendingTraces(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100, EventTTL: time.Minute})

	corr := NewCorrelator(st, nil, nil, nil, nil, config.TelemetryConfig{
		CorrelationWindow: 5 * time.Second,
		MaxPendingTraces:  3,
	})
	defer func() { _ = corr.Close(context.Background()) }()

	for i := 0; i < 10; i++ {
		_ = corr.IngestSpans(context.Background(), []domain.NormalizedSpan{
			{TraceID: fmt.Sprintf("trace-%02d", i), SpanID: "1", Kind: "INTERNAL"},
		})
	}

	corr.mu.Lock()
	n := len(corr.pending)
	corr.mu.Unlock()
	if n > 3 {
		t.Fatalf("expected pending size <= 3, got %d", n)
	}
}

func TestCorrelator_LateLogDebouncedReclassification(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 100, EventTTL: time.Minute})
	met := newSpyMetrics()

	const traceID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	_ = st.SaveChaosEvent(context.Background(), domain.ChaosEvent{
		InjectionID: "inj-late",
		BlockID:     "blk-late",
		ServiceName: "svc",
		TraceID:     traceID,
		Injected:    true,
	})

	var calls atomic.Int32
	clf := funcClassifier{fn: func(_ context.Context, b domain.TraceBundle) (domain.ClassificationResult, error) {
		calls.Add(1)
		cat := domain.CategoryObservable
		if len(b.Logs) > 0 {
			cat = domain.CategoryDebuggable
		}
		return domain.ClassificationResult{
			BlockID:  b.ChaosEvent.BlockID,
			Category: cat,
		}, nil
	}}

	corr := NewCorrelator(st, clf, nil, met, nil, config.TelemetryConfig{
		CorrelationWindow: 2 * time.Second,
		MaxPendingTraces:  100,
	})
	corr.settleGrace = 30 * time.Millisecond
	defer func() { _ = corr.Close(context.Background()) }()

	_ = corr.IngestSpans(context.Background(), []domain.NormalizedSpan{
		{TraceID: traceID, SpanID: "1", Kind: "SERVER", HTTPStatus: 500},
	})

	waitFor := func(want int32) {
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if calls.Load() >= want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d classifier calls, got %d", want, calls.Load())
	}

	waitFor(1)

	// Late-arriving log after initial flush triggers re-evaluation.
	_ = corr.IngestLogs(context.Background(), []domain.NormalizedLog{
		{TraceID: traceID, SeverityText: "ERROR", Body: "late stacktrace"},
	})
	waitFor(2)

	res, err := st.ListClassifications(context.Background(), "blk-late")
	if err != nil || len(res) < 2 {
		t.Fatalf("expected >= 2 saved classifications, got %d (err=%v)", len(res), err)
	}
	if res[len(res)-1].Category != domain.CategoryDebuggable {
		t.Errorf("expected latest category debuggable, got %s", res[len(res)-1].Category)
	}
}

func TestCorrelator_WorkerBackpressureAndConcurrentRace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := store.NewMemoryStore(ctx, config.StoreConfig{MaxEvents: 200, EventTTL: time.Minute})

	clf := funcClassifier{fn: func(_ context.Context, b domain.TraceBundle) (domain.ClassificationResult, error) {
		time.Sleep(1 * time.Millisecond)
		return domain.ClassificationResult{BlockID: b.ChaosEvent.BlockID, Category: domain.CategorySilent}, nil
	}}

	corr := NewCorrelator(st, clf, nil, nil, nil, config.TelemetryConfig{
		CorrelationWindow: 200 * time.Millisecond,
		MaxPendingTraces:  50,
	})
	corr.settleGrace = 10 * time.Millisecond

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				tid := fmt.Sprintf("t-%d-%d", id, i)
				_ = corr.IngestSpans(context.Background(), []domain.NormalizedSpan{
					{TraceID: tid, SpanID: "s1", Kind: "SERVER"},
				})
				_ = corr.IngestLogs(context.Background(), []domain.NormalizedLog{
					{TraceID: tid, SeverityText: "INFO", Body: "ok"},
				})
			}
		}(g)
	}
	wg.Wait()

	if err := corr.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}
