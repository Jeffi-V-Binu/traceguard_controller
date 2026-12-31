package metrics

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/traceguard/controller/internal/domain"
)

type blockRiskKey struct {
	service  string
	blockID  string
	filePath string
}

// PrometheusRecorder implements domain.MetricsRecorder using a dedicated
// Prometheus registry to avoid duplicate-registration panics across tests.
type PrometheusRecorder struct {
	registry *prometheus.Registry

	trapEvaluationsTotal *prometheus.CounterVec
	chaosInjectionsTotal *prometheus.CounterVec
	trapDecisionDuration *prometheus.HistogramVec
	otlpReceivedTotal    *prometheus.CounterVec
	blockClassifications *prometheus.CounterVec
	blockRiskStatus      *prometheus.GaugeVec

	mu           sync.Mutex
	lastCategory map[blockRiskKey]string
}

// NewPrometheusRecorder creates a new PrometheusRecorder with a dedicated
// registry containing Go runtime, process, and TraceGuard metrics.
func NewPrometheusRecorder() *PrometheusRecorder {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	r := &PrometheusRecorder{
		registry: reg,
		trapEvaluationsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "traceguard_trap_evaluations_total",
			Help: "Total number of trap evaluations by service, block ID, and injection decision.",
		}, []string{"service", "block_id", "injected"}),
		chaosInjectionsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "traceguard_chaos_injections_total",
			Help: "Total number of faults injected by service, block ID, and fault type.",
		}, []string{"service", "block_id", "fault_type"}),
		trapDecisionDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "traceguard_trap_decision_duration_seconds",
			Help:    "Duration of trap evaluation decisions in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"injected"}),
		otlpReceivedTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "traceguard_otlp_received_total",
			Help: "Total number of OTLP telemetry items received by signal type.",
		}, []string{"signal"}),
		blockClassifications: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "traceguard_block_classifications_total",
			Help: "Total number of block classification events by service, block ID, and category.",
		}, []string{"service", "block_id", "category"}),
		blockRiskStatus: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "traceguard_block_risk_status",
			Help: "Current active resilience category for a block (1 for latest category, 0 for others).",
		}, []string{"service", "block_id", "file_path", "category"}),
		lastCategory: make(map[blockRiskKey]string),
	}

	reg.MustRegister(
		r.trapEvaluationsTotal,
		r.chaosInjectionsTotal,
		r.trapDecisionDuration,
		r.otlpReceivedTotal,
		r.blockClassifications,
		r.blockRiskStatus,
	)

	return r
}

// Compile-time check that PrometheusRecorder satisfies domain.MetricsRecorder.
var _ domain.MetricsRecorder = (*PrometheusRecorder)(nil)

// Handler returns an HTTP handler exposing this recorder's metrics in Prometheus exposition format.
func (r *PrometheusRecorder) Handler() http.Handler {
	return promhttp.HandlerFor(r.registry, promhttp.HandlerOpts{})
}

// Registry returns the dedicated Prometheus registry backing this recorder.
func (r *PrometheusRecorder) Registry() *prometheus.Registry {
	return r.registry
}

// RecordTrapEvaluation records a trap evaluation hit and its decision duration.
func (r *PrometheusRecorder) RecordTrapEvaluation(service, blockID string, injected bool, duration time.Duration) {
	injectedStr := strconv.FormatBool(injected)
	r.trapEvaluationsTotal.WithLabelValues(service, blockID, injectedStr).Inc()
	r.trapDecisionDuration.WithLabelValues(injectedStr).Observe(duration.Seconds())
	if injected {
		r.chaosInjectionsTotal.WithLabelValues(service, blockID, "unknown").Inc()
	}
}

// RecordChaosInjection increments the chaos injections counter for a specific fault type.
func (r *PrometheusRecorder) RecordChaosInjection(service, blockID, faultType string) {
	if faultType == "" {
		faultType = "unknown"
	}
	r.chaosInjectionsTotal.WithLabelValues(service, blockID, faultType).Inc()
}

// RecordOTLPIngestion increments the OTLP received counter for the given signal ("traces" or "logs").
func (r *PrometheusRecorder) RecordOTLPIngestion(signal string, count int) {
	if count <= 0 {
		return
	}
	r.otlpReceivedTotal.WithLabelValues(signal).Add(float64(count))
}

// RecordClassification records a block classification event and updates the risk status gauge,
// resetting the previous category label to 0 when a block transitions categories.
func (r *PrometheusRecorder) RecordClassification(result domain.ClassificationResult) {
	service := result.ServiceName
	blockID := result.BlockID
	category := string(result.Category)
	if category == "" {
		category = string(domain.CategoryUnclassified)
	}

	var filePath string
	if result.Evidence != nil {
		if fp, ok := result.Evidence["file_path"].(string); ok {
			filePath = fp
		}
	}

	r.blockClassifications.WithLabelValues(service, blockID, category).Inc()

	key := blockRiskKey{
		service:  service,
		blockID:  blockID,
		filePath: filePath,
	}

	r.mu.Lock()
	if prev, ok := r.lastCategory[key]; ok && prev != category {
		r.blockRiskStatus.WithLabelValues(service, blockID, filePath, prev).Set(0)
	}
	r.lastCategory[key] = category
	r.mu.Unlock()

	r.blockRiskStatus.WithLabelValues(service, blockID, filePath, category).Set(1)
}
