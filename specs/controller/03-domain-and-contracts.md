# Domain Models, Ports & Errors Specification (`internal/domain/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/domain/models.go`
> - `src/controller/internal/domain/ports.go`
> - `src/controller/internal/domain/errors.go`

`internal/domain` is the **shared contract layer** of the backend. It imports **only the Go standard library** (no third-party SDKs, no OTel proto types, no HTTP types).

---

## 1. Core Models (`internal/domain/models.go`)

### 1.1 Trap & Chaos Models
```go
// TrapContext represents a single execution hit from an instrumented try-catch block.
type TrapContext struct {
    BlockID      string            `json:"block_id"`
    ServiceName  string            `json:"service_name"`
    FilePath     string            `json:"file_path,omitempty"`
    LineNumber   int               `json:"line_number,omitempty"`
    FunctionName string            `json:"function_name,omitempty"`
    TraceID      string            `json:"trace_id,omitempty"`      // 32-char hex OTel TraceID if active
    SpanID       string            `json:"span_id,omitempty"`       // 16-char hex OTel SpanID if active
    Metadata     map[string]string `json:"metadata,omitempty"`      // Extensible tags from CLI/SDK
    Timestamp    time.Time         `json:"timestamp"`
}

// FaultSpec describes the fault the Node.js trap should throw when Inject is true.
type FaultSpec struct {
    FaultType    string            `json:"fault_type"`              // e.g., "DB_TIMEOUT", "NETWORK_ERROR", "GENERIC_ERROR"
    ErrorMessage string            `json:"error_message"`
    ErrorCode    string            `json:"error_code,omitempty"`
    DelayMs      int               `json:"delay_ms,omitempty"`      // Optional artificial latency before throwing
    Attributes   map[string]string `json:"attributes,omitempty"`
}

// InjectionDecision is returned synchronously to the calling Chaos Trap.
type InjectionDecision struct {
    Inject      bool       `json:"inject"`
    InjectionID string     `json:"injection_id,omitempty"` // Unique ID for telemetry correlation
    Fault       *FaultSpec `json:"fault,omitempty"`
    Reason      string     `json:"reason,omitempty"`       // e.g., "policy_match", "cooldown", "disabled"
}

// ChaosEvent records a trap evaluation (and whether a fault was injected).
type ChaosEvent struct {
    InjectionID string            `json:"injection_id"`
    BlockID     string            `json:"block_id"`
    ServiceName string            `json:"service_name"`
    TraceID     string            `json:"trace_id,omitempty"`
    SpanID      string            `json:"span_id,omitempty"`
    Injected    bool              `json:"injected"`
    Fault       *FaultSpec        `json:"fault,omitempty"`
    Metadata    map[string]string `json:"metadata,omitempty"`
    OccurredAt  time.Time         `json:"occurred_at"`
}
```

### 1.2 Telemetry Normalization Models
```go
type NormalizedSpan struct {
    TraceID       string            `json:"trace_id"`
    SpanID        string            `json:"span_id"`
    ParentSpanID  string            `json:"parent_span_id,omitempty"`
    ServiceName   string            `json:"service_name"`
    Name          string            `json:"name"`
    Kind          string            `json:"kind"` // SERVER, CLIENT, INTERNAL, etc.
    StartTime     time.Time         `json:"start_time"`
    EndTime       time.Time         `json:"end_time"`
    StatusCode    string            `json:"status_code"`    // UNSET, OK, ERROR
    StatusMessage string            `json:"status_message,omitempty"`
    HTTPStatus    int               `json:"http_status,omitempty"` // Extracted from http.status_code / http.response.status_code
    Attributes    map[string]any    `json:"attributes,omitempty"`
    Events        []SpanEvent       `json:"events,omitempty"`      // Includes OTel "exception" events & stacktraces
}

type SpanEvent struct {
    Name       string         `json:"name"`
    Timestamp  time.Time      `json:"timestamp"`
    Attributes map[string]any `json:"attributes,omitempty"`
}

type NormalizedLog struct {
    TraceID      string         `json:"trace_id,omitempty"`
    SpanID       string         `json:"span_id,omitempty"`
    ServiceName  string         `json:"service_name"`
    Timestamp    time.Time      `json:"timestamp"`
    SeverityText string         `json:"severity_text"` // INFO, WARN, ERROR, FATAL
    SeverityNum  int32          `json:"severity_number"`
    Body         string         `json:"body"`
    Attributes   map[string]any `json:"attributes,omitempty"`
}

// TraceBundle is the correlated package delivered to the Telemetry Analyst.
type TraceBundle struct {
    BundleID    string           `json:"bundle_id"`
    ChaosEvent  ChaosEvent       `json:"chaos_event"`
    RootSpan    *NormalizedSpan  `json:"root_span,omitempty"`
    Spans       []NormalizedSpan `json:"spans"`
    Logs        []NormalizedLog  `json:"logs"`
    CollectedAt time.Time        `json:"collected_at"`
}
```

### 1.3 Classification & Reporting Models
```go
type ResilienceCategory string

const (
    CategorySilent       ResilienceCategory = "silent"       // Critical Risk: HTTP 200 + no error logged
    CategoryObservable   ResilienceCategory = "observable"   // Medium Risk: HTTP 500 + no useful logs
    CategoryDebuggable   ResilienceCategory = "debuggable"   // Low Risk: HTTP 500 + stack trace/error logged
    CategoryResilient    ResilienceCategory = "resilient"    // Perfect: HTTP 200 via fallback/retry
    CategoryUnclassified ResilienceCategory = "unclassified" // Insufficient telemetry
)

type ClassificationResult struct {
    BlockID     string             `json:"block_id"`
    ServiceName string             `json:"service_name"`
    InjectionID string             `json:"injection_id"`
    TraceID     string             `json:"trace_id,omitempty"`
    Category    ResilienceCategory `json:"category"`
    HTTPStatus  int                `json:"http_status,omitempty"`
    HasErrorLog bool               `json:"has_error_log"`
    HasStack    bool               `json:"has_stack_trace"`
    Confidence  float64            `json:"confidence"` // 0.0 - 1.0
    Reason      string             `json:"reason"`
    Evidence    map[string]any     `json:"evidence,omitempty"` // Extensible findings from Teammate 3
    ClassifiedAt time.Time         `json:"classified_at"`
}

type RegisteredBlock struct {
    BlockID      string            `json:"block_id"`
    ServiceName  string            `json:"service_name"`
    FilePath     string            `json:"file_path,omitempty"`
    LineNumber   int               `json:"line_number,omitempty"`
    FunctionName string            `json:"function_name,omitempty"`
    FirstSeenAt  time.Time         `json:"first_seen_at"`
    LastSeenAt   time.Time         `json:"last_seen_at"`
    HitCount     int64             `json:"hit_count"`
    InjectCount  int64             `json:"inject_count"`
    LatestClass  *ClassificationResult `json:"latest_classification,omitempty"`
}

type ChaosPolicy struct {
    PolicyID    string     `json:"policy_id"`
    BlockID     string     `json:"block_id,omitempty"`     // Empty = wildcard/global default
    ServiceName string     `json:"service_name,omitempty"` // Empty = all services
    Mode        string     `json:"mode"`                   // disabled, always, probabilistic, once_per_block
    Probability float64    `json:"probability"`            // 0.0 - 1.0
    Fault       FaultSpec  `json:"fault"`
    CooldownMs  int        `json:"cooldown_ms,omitempty"`
    Enabled     bool       `json:"enabled"`
}
```

---

## 2. Port Interfaces (`internal/domain/ports.go`)

```go
type ChaosDecider interface {
    EvaluateTrap(ctx context.Context, trap TrapContext) (InjectionDecision, error)
}

type TrapRegistry interface {
    RegisterBlock(ctx context.Context, block RegisteredBlock) error
    ListBlocks(ctx context.Context) ([]RegisteredBlock, error)
    GetBlock(ctx context.Context, blockID string) (RegisteredBlock, error)
}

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

type TelemetryIngestor interface {
    IngestSpans(ctx context.Context, spans []NormalizedSpan) error
    IngestLogs(ctx context.Context, logs []NormalizedLog) error
}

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

type EventBus interface {
    Publish(topic string, payload any)
    Subscribe(topic string) <-chan any
}

type MetricsRecorder interface {
    RecordTrapEvaluation(service, blockID string, injected bool, duration time.Duration)
    RecordClassification(result ClassificationResult)
    RecordOTLPIngestion(signal string, count int)
}
```

---

## 3. Typed Errors (`internal/domain/errors.go`)

- `ErrNotFound`: Requested block, event, or policy does not exist.
- `ErrInvalidInput`: Malformed trap context or policy parameters.
- `ErrConflict`: Duplicate policy ID where overwrite wasn't requested.
- `ErrStoreFull`: Optional error if bounded buffer rejects writes (in-memory store should evict oldest instead of failing).
