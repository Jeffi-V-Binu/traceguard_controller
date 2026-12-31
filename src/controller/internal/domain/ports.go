package domain

import (
	"context"
	"time"
)

// ChaosDecider evaluates incoming trap hits and decides whether to inject a fault.
type ChaosDecider interface {
	EvaluateTrap(ctx context.Context, trap TrapContext) (InjectionDecision, error)
}

// TrapRegistry manages registration and lookup of instrumented try-catch blocks.
type TrapRegistry interface {
	RegisterBlock(ctx context.Context, block RegisteredBlock) error
	ListBlocks(ctx context.Context) ([]RegisteredBlock, error)
	GetBlock(ctx context.Context, blockID string) (RegisteredBlock, error)
}

// PolicyManager manages chaos injection policies and resolves the active policy for a trap.
type PolicyManager interface {
	ListPolicies(ctx context.Context) ([]ChaosPolicy, error)
	UpsertPolicy(ctx context.Context, policy ChaosPolicy) error
	DeletePolicy(ctx context.Context, policyID string) error
	ResolvePolicy(ctx context.Context, blockID, serviceName string) (ChaosPolicy, error)
}

// BlockClassifier is the primary integration interface for Teammate 3 (Telemetry Analyst).
type BlockClassifier interface {
	Classify(ctx context.Context, bundle TraceBundle) (ClassificationResult, error)
}

// TelemetryIngestor ingests normalized OpenTelemetry spans and logs into the controller.
type TelemetryIngestor interface {
	IngestSpans(ctx context.Context, spans []NormalizedSpan) error
	IngestLogs(ctx context.Context, logs []NormalizedLog) error
}

// StateStore provides persistence operations for blocks, chaos events, classifications, and policies.
type StateStore interface {
	SaveBlock(ctx context.Context, block RegisteredBlock) error
	GetBlock(ctx context.Context, blockID string) (RegisteredBlock, error)
	ListBlocks(ctx context.Context) ([]RegisteredBlock, error)
	RecordTrapHit(ctx context.Context, blockID string, injected bool) error

	SaveChaosEvent(ctx context.Context, event ChaosEvent) error
	GetChaosEvent(ctx context.Context, injectionID string) (ChaosEvent, error)
	FindChaosEventsByTrace(ctx context.Context, traceID string) ([]ChaosEvent, error)

	SaveClassification(ctx context.Context, result ClassificationResult) error
	ListClassifications(ctx context.Context, blockID string) ([]ClassificationResult, error)

	SavePolicy(ctx context.Context, policy ChaosPolicy) error
	ListPolicies(ctx context.Context) ([]ChaosPolicy, error)
	DeletePolicy(ctx context.Context, policyID string) error
	Reset(ctx context.Context) error
}

// EventBus decouples publishers and subscribers for asynchronous in-process events.
type EventBus interface {
	Publish(topic string, payload any)
	Subscribe(topic string) <-chan any
}

// MetricsRecorder records controller operational and resilience metrics.
type MetricsRecorder interface {
	RecordTrapEvaluation(service, blockID string, injected bool, duration time.Duration)
	RecordClassification(result ClassificationResult)
	RecordOTLPIngestion(signal string, count int)
}
