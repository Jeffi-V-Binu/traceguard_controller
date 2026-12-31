package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
)

const (
	defaultSettleGracePeriod = 300 * time.Millisecond
	defaultWorkerCount       = 4
	defaultJobQueueSize      = 256
)

type pendingEntry struct {
	key        string
	traceID    string
	chaosEvent *domain.ChaosEvent
	spans      []domain.NormalizedSpan
	logs       []domain.NormalizedLog
	timer      *time.Timer
	flushed    bool
	createdAt  time.Time
	seq        uint64
}

type classifyJob struct {
	bundle domain.TraceBundle
}

// Correlator implements domain.TelemetryIngestor. It buffers normalized OTLP spans
// and logs, correlates them to injected ChaosEvents, and dispatches TraceBundles
// to a BlockClassifier on a bounded background worker pool.
type Correlator struct {
	store             domain.StateStore
	classifier        domain.BlockClassifier
	bus               domain.EventBus
	metrics           domain.MetricsRecorder
	logger            *slog.Logger
	correlationWindow time.Duration
	settleGrace       time.Duration
	maxPendingTraces  int

	mu      sync.Mutex
	pending map[string]*pendingEntry
	order   []string
	nextSeq atomic.Uint64
	closed  bool

	jobs     chan classifyJob
	workerWG sync.WaitGroup
	stopCtx  context.Context
	cancel   context.CancelFunc
	closeOnce sync.Once
}

// NewCorrelator constructs a Correlator and starts its background classification workers.
func NewCorrelator(
	store domain.StateStore,
	classifier domain.BlockClassifier,
	bus domain.EventBus,
	metrics domain.MetricsRecorder,
	logger *slog.Logger,
	cfg config.TelemetryConfig,
) *Correlator {
	if logger == nil {
		logger = slog.Default()
	}
	window := cfg.CorrelationWindow
	if window <= 0 {
		window = 5 * time.Second
	}
	maxPending := cfg.MaxPendingTraces
	if maxPending <= 0 {
		maxPending = 10000
	}

	stopCtx, cancel := context.WithCancel(context.Background())
	c := &Correlator{
		store:             store,
		classifier:        classifier,
		bus:               bus,
		metrics:           metrics,
		logger:            logger.With("component", "correlator"),
		correlationWindow: window,
		settleGrace:       defaultSettleGracePeriod,
		maxPendingTraces:  maxPending,
		pending:           make(map[string]*pendingEntry),
		jobs:              make(chan classifyJob, defaultJobQueueSize),
		stopCtx:           stopCtx,
		cancel:            cancel,
	}

	for i := 0; i < defaultWorkerCount; i++ {
		c.workerWG.Add(1)
		go c.workerLoop()
	}

	return c
}

// IngestSpans accepts normalized spans, records metrics/events, correlates them
// to ChaosEvents, and schedules asynchronous classification without blocking.
func (c *Correlator) IngestSpans(ctx context.Context, spans []domain.NormalizedSpan) error {
	if len(spans) == 0 {
		return nil
	}

	if c.metrics != nil {
		c.metrics.RecordOTLPIngestion("traces", len(spans))
	}

	for _, sp := range spans {
		if c.bus != nil {
			c.bus.Publish("otlp.span.received", sp)
		}

		chaosEvent, key := c.resolveForSpan(ctx, sp)
		if key == "" {
			continue
		}

		isServer := sp.Kind == "SERVER"
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil
		}
		entry := c.getOrCreateLocked(key, sp.TraceID)
		entry.spans = append(entry.spans, sp)
		if chaosEvent != nil && entry.chaosEvent == nil {
			evCopy := *chaosEvent
			entry.chaosEvent = &evCopy
		}
		if entry.chaosEvent != nil {
			if isServer {
				c.scheduleFlushLocked(entry, c.settleGrace)
			} else if entry.flushed {
				// Debounced re-evaluation for late-arriving spans.
				c.scheduleFlushLocked(entry, c.settleGrace)
			} else if entry.timer == nil {
				c.scheduleFlushLocked(entry, c.correlationWindow)
			}
		} else if entry.timer == nil {
			c.scheduleFlushLocked(entry, c.correlationWindow)
		}
		c.mu.Unlock()
	}

	return nil
}

// IngestLogs accepts normalized logs, records metrics, correlates them to
// ChaosEvents by trace_id, and schedules asynchronous classification/re-evaluation.
func (c *Correlator) IngestLogs(ctx context.Context, logs []domain.NormalizedLog) error {
	if len(logs) == 0 {
		return nil
	}

	if c.metrics != nil {
		c.metrics.RecordOTLPIngestion("logs", len(logs))
	}

	for _, lg := range logs {
		if lg.TraceID == "" {
			continue
		}

		chaosEvent := c.lookupByTraceID(ctx, lg.TraceID)

		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil
		}
		entry := c.getOrCreateLocked(lg.TraceID, lg.TraceID)
		entry.logs = append(entry.logs, lg)
		if chaosEvent != nil && entry.chaosEvent == nil {
			evCopy := *chaosEvent
			entry.chaosEvent = &evCopy
		}
		if entry.chaosEvent != nil {
			if entry.flushed {
				// Late-arriving log triggers debounced re-evaluation.
				c.scheduleFlushLocked(entry, c.settleGrace)
			} else if entry.timer == nil {
				c.scheduleFlushLocked(entry, c.correlationWindow)
			}
		} else if entry.timer == nil {
			c.scheduleFlushLocked(entry, c.correlationWindow)
		}
		c.mu.Unlock()
	}

	return nil
}

// Flush immediately dispatches all pending entries with a correlated ChaosEvent
// to the classification worker pool.
func (c *Correlator) Flush(ctx context.Context) error {
	c.mu.Lock()
	keys := make([]string, 0, len(c.pending))
	for k, entry := range c.pending {
		if entry.timer != nil {
			entry.timer.Stop()
			entry.timer = nil
		}
		if entry.chaosEvent != nil {
			keys = append(keys, k)
		}
	}
	bundles := make([]domain.TraceBundle, 0, len(keys))
	for _, k := range keys {
		entry := c.pending[k]
		if entry == nil || entry.chaosEvent == nil {
			continue
		}
		bundles = append(bundles, c.buildBundleLocked(entry))
		entry.flushed = true
	}
	c.mu.Unlock()

	for _, bundle := range bundles {
		c.enqueue(bundle)
	}
	return nil
}

// Close flushes pending entries, stops background workers, and waits up to ctx.
func (c *Correlator) Close(ctx context.Context) error {
	var err error
	c.closeOnce.Do(func() {
		_ = c.Flush(ctx)

		c.mu.Lock()
		c.closed = true
		for _, entry := range c.pending {
			if entry.timer != nil {
				entry.timer.Stop()
				entry.timer = nil
			}
		}
		c.mu.Unlock()

		close(c.jobs)

		done := make(chan struct{})
		go func() {
			c.workerWG.Wait()
			close(done)
		}()

		select {
		case <-done:
		case <-ctx.Done():
			c.cancel()
			err = ctx.Err()
		}
	})
	return err
}

func (c *Correlator) resolveForSpan(ctx context.Context, sp domain.NormalizedSpan) (*domain.ChaosEvent, string) {
	// 1. Primary match: trace_id
	if sp.TraceID != "" {
		if ev := c.lookupByTraceID(ctx, sp.TraceID); ev != nil {
			return ev, sp.TraceID
		}
	}

	// 2. Backup match: traceguard.injection_id or traceguard.block_id span attribute
	if sp.Attributes != nil {
		if rawID, ok := sp.Attributes["traceguard.injection_id"]; ok {
			if injID, ok := rawID.(string); ok && injID != "" && c.store != nil {
				if ev, err := c.store.GetChaosEvent(ctx, injID); err == nil {
					key := sp.TraceID
					if key == "" {
						key = "inj:" + injID
					}
					return &ev, key
				}
			}
		}
		if rawBlock, ok := sp.Attributes["traceguard.block_id"]; ok {
			if blockID, ok := rawBlock.(string); ok && blockID != "" {
				key := sp.TraceID
				if key == "" {
					key = "block:" + blockID
				}
				return &domain.ChaosEvent{
					InjectionID: fmt.Sprintf("attr-%s-%d", blockID, c.nextSeq.Add(1)),
					BlockID:     blockID,
					ServiceName: sp.ServiceName,
					TraceID:     sp.TraceID,
					SpanID:      sp.SpanID,
					Injected:    true,
					OccurredAt:  time.Now().UTC(),
				}, key
			}
		}
	}

	return nil, sp.TraceID
}

func (c *Correlator) lookupByTraceID(ctx context.Context, traceID string) *domain.ChaosEvent {
	if c.store == nil || traceID == "" {
		return nil
	}
	events, err := c.store.FindChaosEventsByTrace(ctx, traceID)
	if err != nil || len(events) == 0 {
		return nil
	}
	// Prefer the most recent injected event.
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Injected {
			ev := events[i]
			return &ev
		}
	}
	ev := events[len(events)-1]
	return &ev
}

func (c *Correlator) getOrCreateLocked(key, traceID string) *pendingEntry {
	if entry, ok := c.pending[key]; ok {
		return entry
	}
	for len(c.pending) >= c.maxPendingTraces && len(c.order) > 0 {
		oldestKey := c.order[0]
		c.order = c.order[1:]
		if oldest, ok := c.pending[oldestKey]; ok {
			if oldest.timer != nil {
				oldest.timer.Stop()
			}
			delete(c.pending, oldestKey)
		}
	}
	entry := &pendingEntry{
		key:       key,
		traceID:   traceID,
		createdAt: time.Now().UTC(),
		seq:       c.nextSeq.Add(1),
	}
	c.pending[key] = entry
	c.order = append(c.order, key)
	return entry
}

func (c *Correlator) scheduleFlushLocked(entry *pendingEntry, delay time.Duration) {
	if entry.timer != nil {
		entry.timer.Stop()
	}
	key := entry.key
	entry.timer = time.AfterFunc(delay, func() {
		c.flushKey(key)
	})
}

func (c *Correlator) flushKey(key string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	entry, ok := c.pending[key]
	if !ok {
		c.mu.Unlock()
		return
	}
	entry.timer = nil

	// If no ChaosEvent was matched by timeout, try one last lookup before dropping.
	if entry.chaosEvent == nil && entry.traceID != "" {
		c.mu.Unlock()
		ev := c.lookupByTraceID(c.stopCtx, entry.traceID)
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		entry, ok = c.pending[key]
		if !ok {
			c.mu.Unlock()
			return
		}
		if ev != nil {
			entry.chaosEvent = ev
		} else {
			delete(c.pending, key)
			c.mu.Unlock()
			return
		}
	}

	bundle := c.buildBundleLocked(entry)
	entry.flushed = true
	c.mu.Unlock()

	c.enqueue(bundle)
}

func (c *Correlator) buildBundleLocked(entry *pendingEntry) domain.TraceBundle {
	spans := make([]domain.NormalizedSpan, len(entry.spans))
	copy(spans, entry.spans)
	logs := make([]domain.NormalizedLog, len(entry.logs))
	copy(logs, entry.logs)

	var root *domain.NormalizedSpan
	for i := range spans {
		if spans[i].Kind == "SERVER" && spans[i].ParentSpanID == "" {
			cp := spans[i]
			root = &cp
			break
		}
	}
	if root == nil {
		for i := range spans {
			if spans[i].Kind == "SERVER" {
				cp := spans[i]
				root = &cp
				break
			}
		}
	}
	if root == nil && len(spans) > 0 {
		cp := spans[0]
		root = &cp
	}

	return domain.TraceBundle{
		BundleID:    fmt.Sprintf("bundle-%d", c.nextSeq.Add(1)),
		ChaosEvent:  *entry.chaosEvent,
		RootSpan:    root,
		Spans:       spans,
		Logs:        logs,
		CollectedAt: time.Now().UTC(),
	}
}

func (c *Correlator) enqueue(bundle domain.TraceBundle) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return
	}
	select {
	case c.jobs <- classifyJob{bundle: bundle}:
	default:
		c.logger.Warn("correlator job queue full, dropping bundle",
			slog.String("bundle_id", bundle.BundleID),
			slog.String("trace_id", bundle.ChaosEvent.TraceID),
		)
	}
}

func (c *Correlator) workerLoop() {
	defer c.workerWG.Done()
	for job := range c.jobs {
		c.processBundle(job.bundle)
	}
}

func (c *Correlator) processBundle(bundle domain.TraceBundle) {
	if c.classifier == nil {
		return
	}
	res, err := c.classifier.Classify(c.stopCtx, bundle)
	if err != nil {
		c.logger.Error("classification failed",
			slog.String("bundle_id", bundle.BundleID),
			slog.String("block_id", bundle.ChaosEvent.BlockID),
			slog.Any("error", err),
		)
		return
	}

	if c.store != nil {
		if err := c.store.SaveClassification(c.stopCtx, res); err != nil {
			c.logger.Error("failed to save classification",
				slog.String("block_id", res.BlockID),
				slog.Any("error", err),
			)
		}
	}
	if c.metrics != nil {
		c.metrics.RecordClassification(res)
	}
	if c.bus != nil {
		c.bus.Publish("trace.correlated", res)
	}
}
