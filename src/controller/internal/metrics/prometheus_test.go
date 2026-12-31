package metrics_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/metrics"
	transporthttp "github.com/traceguard/controller/internal/transport/http"
)

func gatherMetricFamilies(t *testing.T, r *metrics.PrometheusRecorder) map[string]*dto.MetricFamily {
	t.Helper()
	mfs, err := r.Registry().Gather()
	if err != nil {
		t.Fatalf("Gather() failed: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(mfs))
	for _, mf := range mfs {
		out[mf.GetName()] = mf
	}
	return out
}

func findMetricByLabels(t *testing.T, mf *dto.MetricFamily, want map[string]string) *dto.Metric {
	t.Helper()
	if mf == nil {
		t.Fatalf("metric family is nil")
	}
	for _, m := range mf.GetMetric() {
		if len(m.GetLabel()) != len(want) {
			continue
		}
		match := true
		for _, lp := range m.GetLabel() {
			if val, ok := want[lp.GetName()]; !ok || val != lp.GetValue() {
				match = false
				break
			}
		}
		if match {
			return m
		}
	}
	t.Fatalf("metric %s with labels %v not found", mf.GetName(), want)
	return nil
}

func TestPrometheusRecorder_AllMetricsRegisteredAndRecorded(t *testing.T) {
	r := metrics.NewPrometheusRecorder()

	// Record all metric types including boundary inputs.
	r.RecordTrapEvaluation("svc-a", "block_1", true, 12*time.Millisecond)
	r.RecordTrapEvaluation("svc-a", "block_1", false, 3*time.Millisecond)
	r.RecordChaosInjection("svc-a", "block_1", "DB_TIMEOUT")
	r.RecordChaosInjection("svc-a", "block_2", "") // defaults to "unknown"
	r.RecordOTLPIngestion("traces", 5)
	r.RecordOTLPIngestion("logs", 3)
	r.RecordOTLPIngestion("traces", 0)  // ignored
	r.RecordOTLPIngestion("traces", -2) // ignored
	r.RecordClassification(domain.ClassificationResult{
		ServiceName: "svc-a",
		BlockID:     "block_1",
		Category:    domain.CategorySilent,
		Evidence:    map[string]any{"file_path": "src/booking.js"},
	})
	r.RecordClassification(domain.ClassificationResult{
		ServiceName: "svc-a",
		BlockID:     "block_2",
		Category:    "", // defaults to "unclassified"
	})

	mfs := gatherMetricFamilies(t, r)

	// Verify all 6 required metrics are present.
	required := []string{
		"traceguard_trap_evaluations_total",
		"traceguard_chaos_injections_total",
		"traceguard_trap_decision_duration_seconds",
		"traceguard_otlp_received_total",
		"traceguard_block_classifications_total",
		"traceguard_block_risk_status",
	}
	for _, name := range required {
		if _, ok := mfs[name]; !ok {
			t.Fatalf("expected metric %q to be registered", name)
		}
	}

	// 1. traceguard_trap_evaluations_total
	m := findMetricByLabels(t, mfs["traceguard_trap_evaluations_total"], map[string]string{
		"service":  "svc-a",
		"block_id": "block_1",
		"injected": "true",
	})
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("trap_evaluations_total(injected=true) = %v, want 1", got)
	}
	m = findMetricByLabels(t, mfs["traceguard_trap_evaluations_total"], map[string]string{
		"service":  "svc-a",
		"block_id": "block_1",
		"injected": "false",
	})
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("trap_evaluations_total(injected=false) = %v, want 1", got)
	}

	// 2. traceguard_chaos_injections_total
	m = findMetricByLabels(t, mfs["traceguard_chaos_injections_total"], map[string]string{
		"service":    "svc-a",
		"block_id":   "block_1",
		"fault_type": "DB_TIMEOUT",
	})
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("chaos_injections_total(DB_TIMEOUT) = %v, want 1", got)
	}
	m = findMetricByLabels(t, mfs["traceguard_chaos_injections_total"], map[string]string{
		"service":    "svc-a",
		"block_id":   "block_2",
		"fault_type": "unknown",
	})
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("chaos_injections_total(empty->unknown) = %v, want 1", got)
	}

	// 3. traceguard_trap_decision_duration_seconds
	m = findMetricByLabels(t, mfs["traceguard_trap_decision_duration_seconds"], map[string]string{
		"injected": "true",
	})
	if got := m.GetHistogram().GetSampleCount(); got != 1 {
		t.Errorf("trap_decision_duration_seconds(injected=true) sample count = %d, want 1", got)
	}
	if got := m.GetHistogram().GetSampleSum(); got < 0.011 || got > 0.013 {
		t.Errorf("trap_decision_duration_seconds(injected=true) sum = %v, want ~0.012", got)
	}

	// 4. traceguard_otlp_received_total
	m = findMetricByLabels(t, mfs["traceguard_otlp_received_total"], map[string]string{
		"signal": "traces",
	})
	if got := m.GetCounter().GetValue(); got != 5 {
		t.Errorf("otlp_received_total(traces) = %v, want 5", got)
	}
	m = findMetricByLabels(t, mfs["traceguard_otlp_received_total"], map[string]string{
		"signal": "logs",
	})
	if got := m.GetCounter().GetValue(); got != 3 {
		t.Errorf("otlp_received_total(logs) = %v, want 3", got)
	}

	// 5. traceguard_block_classifications_total
	m = findMetricByLabels(t, mfs["traceguard_block_classifications_total"], map[string]string{
		"service":  "svc-a",
		"block_id": "block_1",
		"category": "silent",
	})
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("block_classifications_total(silent) = %v, want 1", got)
	}
	m = findMetricByLabels(t, mfs["traceguard_block_classifications_total"], map[string]string{
		"service":  "svc-a",
		"block_id": "block_2",
		"category": "unclassified",
	})
	if got := m.GetCounter().GetValue(); got != 1 {
		t.Errorf("block_classifications_total(empty->unclassified) = %v, want 1", got)
	}

	// 6. traceguard_block_risk_status
	m = findMetricByLabels(t, mfs["traceguard_block_risk_status"], map[string]string{
		"service":   "svc-a",
		"block_id":  "block_1",
		"file_path": "src/booking.js",
		"category":  "silent",
	})
	if got := m.GetGauge().GetValue(); got != 1 {
		t.Errorf("block_risk_status(block_1, silent) = %v, want 1", got)
	}
}

func TestPrometheusRecorder_CategoryTransitionResetsPreviousGauge(t *testing.T) {
	r := metrics.NewPrometheusRecorder()

	r.RecordClassification(domain.ClassificationResult{
		ServiceName: "ticket-api",
		BlockID:     "block_1",
		Category:    domain.CategorySilent,
		Evidence:    map[string]any{"file_path": "src/routes/booking.js"},
	})
	r.RecordClassification(domain.ClassificationResult{
		ServiceName: "ticket-api",
		BlockID:     "block_1",
		Category:    domain.CategoryResilient,
		Evidence:    map[string]any{"file_path": "src/routes/booking.js"},
	})

	// Re-recording the same category should keep resilient=1.
	r.RecordClassification(domain.ClassificationResult{
		ServiceName: "ticket-api",
		BlockID:     "block_1",
		Category:    domain.CategoryResilient,
		Evidence:    map[string]any{"file_path": "src/routes/booking.js"},
	})

	// Another block should not affect block_1.
	r.RecordClassification(domain.ClassificationResult{
		ServiceName: "ticket-api",
		BlockID:     "block_2",
		Category:    domain.CategoryObservable,
		Evidence:    map[string]any{"file_path": "src/routes/payment.js"},
	})

	mfs := gatherMetricFamilies(t, r)

	silentGauge := findMetricByLabels(t, mfs["traceguard_block_risk_status"], map[string]string{
		"service":   "ticket-api",
		"block_id":  "block_1",
		"file_path": "src/routes/booking.js",
		"category":  "silent",
	})
	if got := silentGauge.GetGauge().GetValue(); got != 0 {
		t.Errorf("block_risk_status(block_1, silent) = %v, want 0", got)
	}

	resilientGauge := findMetricByLabels(t, mfs["traceguard_block_risk_status"], map[string]string{
		"service":   "ticket-api",
		"block_id":  "block_1",
		"file_path": "src/routes/booking.js",
		"category":  "resilient",
	})
	if got := resilientGauge.GetGauge().GetValue(); got != 1 {
		t.Errorf("block_risk_status(block_1, resilient) = %v, want 1", got)
	}

	resilientCounter := findMetricByLabels(t, mfs["traceguard_block_classifications_total"], map[string]string{
		"service":  "ticket-api",
		"block_id": "block_1",
		"category": "resilient",
	})
	if got := resilientCounter.GetCounter().GetValue(); got != 2 {
		t.Errorf("block_classifications_total(block_1, resilient) = %v, want 2", got)
	}
}

func TestPrometheusRecorder_HTTPMetricsEndpoint(t *testing.T) {
	r := metrics.NewPrometheusRecorder()
	srv := transporthttp.NewServer(config.ServerConfig{Addr: ":0"}, nil, nil)
	srv.RegisterMetricsHandler(r.Handler())

	r.RecordTrapEvaluation("checkout-svc", "blk_pay", true, 5*time.Millisecond)
	r.RecordChaosInjection("checkout-svc", "blk_pay", "NETWORK_ERROR")

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	resp := rec.Result()
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "text/plain") {
		t.Errorf("GET /metrics Content-Type = %q, want text/plain", ct)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading /metrics body failed: %v", err)
	}
	body := string(bodyBytes)

	wantSubstrings := []string{
		"# HELP traceguard_trap_evaluations_total",
		"# TYPE traceguard_trap_evaluations_total counter",
		`traceguard_trap_evaluations_total{block_id="blk_pay",injected="true",service="checkout-svc"} 1`,
		`traceguard_chaos_injections_total{block_id="blk_pay",fault_type="NETWORK_ERROR",service="checkout-svc"} 1`,
		"# TYPE traceguard_trap_decision_duration_seconds histogram",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(body, want) {
			t.Errorf("GET /metrics body missing %q", want)
		}
	}
}

func TestPrometheusRecorder_MultipleInstancesParallelNoPanic(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := metrics.NewPrometheusRecorder()
			r.RecordTrapEvaluation("svc", "blk", false, time.Millisecond)
			if _, err := r.Registry().Gather(); err != nil {
				t.Errorf("Gather() failed: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestPrometheusRecorder_ConcurrentUpdatesRaceSafe(t *testing.T) {
	r := metrics.NewPrometheusRecorder()
	categories := []domain.ResilienceCategory{
		domain.CategorySilent,
		domain.CategoryObservable,
		domain.CategoryDebuggable,
		domain.CategoryResilient,
	}

	var wg sync.WaitGroup
	const workers = 12
	const iters = 100

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < iters; j++ {
				r.RecordTrapEvaluation("svc", "blk_race", j%2 == 0, time.Duration(j)*time.Microsecond)
				r.RecordChaosInjection("svc", "blk_race", "DB_TIMEOUT")
				r.RecordOTLPIngestion("traces", 1)
				r.RecordClassification(domain.ClassificationResult{
					ServiceName: "svc",
					BlockID:     "blk_race",
					Category:    categories[(id+j)%len(categories)],
					Evidence:    map[string]any{"file_path": "src/app.js"},
				})
			}
		}(i)
	}
	wg.Wait()

	mfs := gatherMetricFamilies(t, r)
	totalEvals := 0.0
	for _, m := range mfs["traceguard_trap_evaluations_total"].GetMetric() {
		totalEvals += m.GetCounter().GetValue()
	}
	if want := float64(workers * iters); totalEvals != want {
		t.Errorf("total trap evaluations = %v, want %v", totalEvals, want)
	}

	totalClassifications := 0.0
	for _, m := range mfs["traceguard_block_classifications_total"].GetMetric() {
		totalClassifications += m.GetCounter().GetValue()
	}
	if want := float64(workers * iters); totalClassifications != want {
		t.Errorf("total classifications = %v, want %v", totalClassifications, want)
	}

	activeCount := 0
	for _, m := range mfs["traceguard_block_risk_status"].GetMetric() {
		if m.GetGauge().GetValue() == 1 {
			activeCount++
		}
	}
	if activeCount != 1 {
		t.Errorf("active risk status gauges = %d, want 1", activeCount)
	}
}
