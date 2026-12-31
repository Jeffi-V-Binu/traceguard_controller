package domain

import "time"

// TrapContext represents a single execution hit from an instrumented try-catch block.
type TrapContext struct {
	BlockID      string            `json:"block_id"`
	ServiceName  string            `json:"service_name"`
	FilePath     string            `json:"file_path,omitempty"`
	LineNumber   int               `json:"line_number,omitempty"`
	FunctionName string            `json:"function_name,omitempty"`
	TraceID      string            `json:"trace_id,omitempty"` // 32-char hex OTel TraceID if active
	SpanID       string            `json:"span_id,omitempty"`  // 16-char hex OTel SpanID if active
	Metadata     map[string]string `json:"metadata,omitempty"` // Extensible tags from CLI/SDK
	Timestamp    time.Time         `json:"timestamp"`
}

// FaultSpec describes the fault the Node.js trap should throw when Inject is true.
type FaultSpec struct {
	FaultType    string            `json:"fault_type"` // e.g., "DB_TIMEOUT", "NETWORK_ERROR", "GENERIC_ERROR"
	ErrorMessage string            `json:"error_message"`
	ErrorCode    string            `json:"error_code,omitempty"`
	DelayMs      int               `json:"delay_ms,omitempty"` // Optional artificial latency before throwing
	Attributes   map[string]string `json:"attributes,omitempty"`
}

// InjectionDecision is returned synchronously to the calling Chaos Trap.
type InjectionDecision struct {
	Inject      bool       `json:"inject"`
	InjectionID string     `json:"injection_id,omitempty"` // Unique ID for telemetry correlation
	Fault       *FaultSpec `json:"fault,omitempty"`
	Reason      string     `json:"reason,omitempty"` // e.g., "policy_match", "cooldown", "disabled"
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

// NormalizedSpan represents an OpenTelemetry span normalized into TraceGuard's internal model.
type NormalizedSpan struct {
	TraceID       string         `json:"trace_id"`
	SpanID        string         `json:"span_id"`
	ParentSpanID  string         `json:"parent_span_id,omitempty"`
	ServiceName   string         `json:"service_name"`
	Name          string         `json:"name"`
	Kind          string         `json:"kind"` // SERVER, CLIENT, INTERNAL, etc.
	StartTime     time.Time      `json:"start_time"`
	EndTime       time.Time      `json:"end_time"`
	StatusCode    string         `json:"status_code"` // UNSET, OK, ERROR
	StatusMessage string         `json:"status_message,omitempty"`
	HTTPStatus    int            `json:"http_status,omitempty"` // Extracted from http.status_code / http.response.status_code
	Attributes    map[string]any `json:"attributes,omitempty"`
	Events        []SpanEvent    `json:"events,omitempty"` // Includes OTel "exception" events & stacktraces
}

// SpanEvent represents a timestamped event attached to a NormalizedSpan.
type SpanEvent struct {
	Name       string         `json:"name"`
	Timestamp  time.Time      `json:"timestamp"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

// NormalizedLog represents an OpenTelemetry log record normalized into TraceGuard's internal model.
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

// ResilienceCategory classifies how a code block behaved under injected fault conditions.
type ResilienceCategory string

const (
	CategorySilent       ResilienceCategory = "silent"       // Critical Risk: HTTP 200 + no error logged
	CategoryObservable   ResilienceCategory = "observable"   // Medium Risk: HTTP 500 + no useful logs
	CategoryDebuggable   ResilienceCategory = "debuggable"   // Low Risk: HTTP 500 + stack trace/error logged
	CategoryResilient    ResilienceCategory = "resilient"    // Perfect: HTTP 200 via fallback/retry
	CategoryUnclassified ResilienceCategory = "unclassified" // Insufficient telemetry
)

// ClassificationResult holds the resilience classification output for a chaos injection.
type ClassificationResult struct {
	BlockID      string             `json:"block_id"`
	ServiceName  string             `json:"service_name"`
	InjectionID  string             `json:"injection_id"`
	TraceID      string             `json:"trace_id,omitempty"`
	Category     ResilienceCategory `json:"category"`
	HTTPStatus   int                `json:"http_status,omitempty"`
	HasErrorLog  bool               `json:"has_error_log"`
	HasStack     bool               `json:"has_stack_trace"`
	Confidence   float64            `json:"confidence"` // 0.0 - 1.0
	Reason       string             `json:"reason"`
	Evidence     map[string]any     `json:"evidence,omitempty"` // Extensible findings from Teammate 3
	ClassifiedAt time.Time          `json:"classified_at"`
}

// RegisteredBlock tracks metadata, counters, and latest classification for an instrumented block.
type RegisteredBlock struct {
	BlockID      string                `json:"block_id"`
	ServiceName  string                `json:"service_name"`
	FilePath     string                `json:"file_path,omitempty"`
	LineNumber   int                   `json:"line_number,omitempty"`
	FunctionName string                `json:"function_name,omitempty"`
	FirstSeenAt  time.Time             `json:"first_seen_at"`
	LastSeenAt   time.Time             `json:"last_seen_at"`
	HitCount     int64                 `json:"hit_count"`
	InjectCount  int64                 `json:"inject_count"`
	LatestClass  *ClassificationResult `json:"latest_classification,omitempty"`
}

// ChaosPolicy configures when and how faults should be injected for matching blocks or services.
type ChaosPolicy struct {
	PolicyID    string    `json:"policy_id"`
	BlockID     string    `json:"block_id,omitempty"`     // Empty = wildcard/global default
	ServiceName string    `json:"service_name,omitempty"` // Empty = all services
	Mode        string    `json:"mode"`                   // disabled, always, probabilistic, once_per_block
	Probability float64   `json:"probability"`            // 0.0 - 1.0
	Fault       FaultSpec `json:"fault"`
	CooldownMs  int       `json:"cooldown_ms,omitempty"`
	Enabled     bool      `json:"enabled"`
}
