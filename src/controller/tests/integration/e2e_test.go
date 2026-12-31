package integration_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	stdhttp "net/http"
	"strings"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	"github.com/traceguard/controller/internal/analyst"
	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/metrics"
	"github.com/traceguard/controller/internal/store"
	"github.com/traceguard/controller/internal/telemetry"
	grpctransport "github.com/traceguard/controller/internal/transport/grpc"
	httptransport "github.com/traceguard/controller/internal/transport/http"
)

type controllerStack struct {
	httpURL      string
	otlpHTTPURL  string
	otlpGRPCAddr string
	trapGRPCAddr string
	client       *stdhttp.Client
	closeFn      func()
}

func startControllerStack(t *testing.T) *controllerStack {
	t.Helper()

	cfg := config.Default()
	cfg.Chaos.Enabled = true
	cfg.Chaos.DefaultMode = "always"
	cfg.Chaos.DefaultFaultType = "DB_TIMEOUT"
	cfg.Chaos.Cooldown = 0
	cfg.Telemetry.CorrelationWindow = 300 * time.Millisecond

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())

	memStore := store.NewMemoryStore(ctx, cfg.Store)
	bus := events.NewBus(0)
	metricsRecorder := metrics.NewPrometheusRecorder()

	registry := chaos.NewRegistry(memStore)
	policyMgr := chaos.NewPolicyManager(memStore, cfg.Chaos)
	chaosEngine := chaos.NewEngine(registry, policyMgr, memStore, bus, metricsRecorder, cfg.Chaos, logger)
	classifier := analyst.NewClassifier(cfg.Analyst, bus, logger)
	correlator := telemetry.NewCorrelator(memStore, classifier, bus, metricsRecorder, logger, cfg.Telemetry)
	normalizer := telemetry.NewNormalizer()

	trapHandler := httptransport.NewTrapHandler(chaosEngine, registry, logger)
	adminHandler := httptransport.NewAdminHandler(memStore, registry, policyMgr, logger)
	health := httptransport.NewHealthHandler()

	httpServer := httptransport.NewServer(cfg.Server, health, logger)
	httpServer.RegisterMetricsHandler(metricsRecorder.Handler())
	httpServer.RegisterTrapRoutes(trapHandler)
	httpServer.RegisterAdminRoutes(adminHandler)

	httpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen http: %v", err)
	}
	otlpHTTPLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = httpLn.Close()
		t.Fatalf("listen otlp http: %v", err)
	}
	otlpGRPCLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = httpLn.Close()
		_ = otlpHTTPLn.Close()
		t.Fatalf("listen otlp grpc: %v", err)
	}
	trapGRPCLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = httpLn.Close()
		_ = otlpHTTPLn.Close()
		_ = otlpGRPCLn.Close()
		t.Fatalf("listen trap grpc: %v", err)
	}

	otlpHTTPServer := telemetry.NewOTLPHTTPServer(otlpHTTPLn.Addr().String(), normalizer, correlator, logger)
	otlpGRPCServer := telemetry.NewOTLPGRPCServer(normalizer, correlator, logger)
	trapGRPCServer := grpctransport.NewTrapServer(chaosEngine, registry, logger)

	go func() { _ = httpServer.Serve(httpLn) }()
	go func() { _ = otlpHTTPServer.Serve(otlpHTTPLn) }()
	go func() { _ = otlpGRPCServer.Serve(otlpGRPCLn) }()
	go func() { _ = trapGRPCServer.Serve(trapGRPCLn) }()

	health.SetReady(true)

	closeFn := func() {
		health.SetReady(false)
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutdownCancel()
		_ = httpServer.Shutdown(shutdownCtx)
		_ = otlpHTTPServer.Shutdown(shutdownCtx)
		otlpGRPCServer.GracefulStop()
		trapGRPCServer.GracefulStop()
		_ = correlator.Close(shutdownCtx)
		bus.Close()
		cancel()
	}

	return &controllerStack{
		httpURL:      "http://" + httpLn.Addr().String(),
		otlpHTTPURL:  "http://" + otlpHTTPLn.Addr().String(),
		otlpGRPCAddr: otlpGRPCLn.Addr().String(),
		trapGRPCAddr: trapGRPCLn.Addr().String(),
		client:       &stdhttp.Client{Timeout: 5 * time.Second},
		closeFn:      closeFn,
	}
}

func mustHexBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("decode hex %q: %v", s, err)
	}
	return b
}

func (s *controllerStack) evalTrapHTTP(t *testing.T, req domain.TrapContext) domain.InjectionDecision {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal trap request: %v", err)
	}
	resp, err := s.client.Post(s.httpURL+"/api/v1/trap/evaluate", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post trap evaluate: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("trap evaluate status = %d, body = %s", resp.StatusCode, string(raw))
	}
	var out domain.InjectionDecision
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode trap response: %v", err)
	}
	return out
}

func (s *controllerStack) evalTrapGRPC(t *testing.T, req grpctransport.EvaluateTrapRequest) grpctransport.EvaluateTrapResponse {
	t.Helper()
	conn, err := grpc.NewClient(
		s.trapGRPCAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.CallContentSubtype(grpctransport.CodecName)),
	)
	if err != nil {
		t.Fatalf("dial trap grpc: %v", err)
	}
	defer conn.Close()

	var out grpctransport.EvaluateTrapResponse
	if err := conn.Invoke(context.Background(), "/traceguard.trap.v1.TrapService/EvaluateTrap", &req, &out); err != nil {
		t.Fatalf("grpc EvaluateTrap: %v", err)
	}
	return out
}

func makeTraceRequest(t *testing.T, serviceName, traceID, spanID string, httpStatus int64, spanErr bool) *coltracepb.ExportTraceServiceRequest {
	t.Helper()
	statusCode := tracepb.Status_STATUS_CODE_OK
	if spanErr {
		statusCode = tracepb.Status_STATUS_CODE_ERROR
	}
	now := uint64(time.Now().UnixNano())
	return &coltracepb.ExportTraceServiceRequest{
		ResourceSpans: []*tracepb.ResourceSpans{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{
						{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: serviceName}}},
					},
				},
				ScopeSpans: []*tracepb.ScopeSpans{
					{
						Spans: []*tracepb.Span{
							{
								TraceId:           mustHexBytes(t, traceID),
								SpanId:            mustHexBytes(t, spanID),
								Name:              "POST /checkout",
								Kind:              tracepb.Span_SPAN_KIND_SERVER,
								StartTimeUnixNano: now - uint64(10*time.Millisecond),
								EndTimeUnixNano:   now,
								Attributes: []*commonpb.KeyValue{
									{Key: "http.response.status_code", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: httpStatus}}},
								},
								Status: &tracepb.Status{Code: statusCode},
							},
						},
					},
				},
			},
		},
	}
}

func makeLogRequest(t *testing.T, serviceName, traceID, spanID, severity, message string) *collogspb.ExportLogsServiceRequest {
	t.Helper()
	now := uint64(time.Now().UnixNano())
	return &collogspb.ExportLogsServiceRequest{
		ResourceLogs: []*logspb.ResourceLogs{
			{
				Resource: &resourcepb.Resource{
					Attributes: []*commonpb.KeyValue{
						{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: serviceName}}},
					},
				},
				ScopeLogs: []*logspb.ScopeLogs{
					{
						LogRecords: []*logspb.LogRecord{
							{
								TimeUnixNano: now,
								SeverityText: severity,
								Body:         &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: message}},
								TraceId:      mustHexBytes(t, traceID),
								SpanId:       mustHexBytes(t, spanID),
							},
						},
					},
				},
			},
		},
	}
}

func (s *controllerStack) sendOTLPTraceHTTP(t *testing.T, req *coltracepb.ExportTraceServiceRequest) {
	t.Helper()
	data, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal trace proto: %v", err)
	}
	resp, err := s.client.Post(s.otlpHTTPURL+"/v1/traces", "application/x-protobuf", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("post /v1/traces: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("post /v1/traces status = %d", resp.StatusCode)
	}
}

func (s *controllerStack) sendOTLPLogsHTTP(t *testing.T, req *collogspb.ExportLogsServiceRequest) {
	t.Helper()
	data, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal logs proto: %v", err)
	}
	resp, err := s.client.Post(s.otlpHTTPURL+"/v1/logs", "application/x-protobuf", bytes.NewReader(data))
	if err != nil {
		t.Fatalf("post /v1/logs: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("post /v1/logs status = %d", resp.StatusCode)
	}
}

func (s *controllerStack) sendOTLPGRPC(t *testing.T, traceReq *coltracepb.ExportTraceServiceRequest, logReq *collogspb.ExportLogsServiceRequest) {
	t.Helper()
	conn, err := grpc.NewClient(s.otlpGRPCAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial otlp grpc: %v", err)
	}
	defer conn.Close()

	if traceReq != nil {
		tc := coltracepb.NewTraceServiceClient(conn)
		if _, err := tc.Export(context.Background(), traceReq); err != nil {
			t.Fatalf("otlp grpc trace Export: %v", err)
		}
	}
	if logReq != nil {
		lc := collogspb.NewLogsServiceClient(conn)
		if _, err := lc.Export(context.Background(), logReq); err != nil {
			t.Fatalf("otlp grpc logs Export: %v", err)
		}
	}
}

type reportsResponse struct {
	Counts struct {
		Silent       int `json:"silent"`
		Observable   int `json:"observable"`
		Debuggable   int `json:"debuggable"`
		Resilient    int `json:"resilient"`
		Unclassified int `json:"unclassified"`
	} `json:"counts"`
	TotalBlocks int `json:"total_blocks"`
	Blocks      []struct {
		BlockID              string `json:"block_id"`
		LatestClassification *struct {
			Category string `json:"category"`
		} `json:"latest_classification"`
	} `json:"blocks"`
}

func (s *controllerStack) getReports(t *testing.T) reportsResponse {
	t.Helper()
	resp, err := s.client.Get(s.httpURL + "/api/v1/reports")
	if err != nil {
		t.Fatalf("get /api/v1/reports: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("get /api/v1/reports status = %d", resp.StatusCode)
	}
	var out reportsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode reports: %v", err)
	}
	return out
}

func (s *controllerStack) getMetrics(t *testing.T) string {
	t.Helper()
	resp, err := s.client.Get(s.httpURL + "/metrics")
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("get /metrics status = %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read /metrics: %v", err)
	}
	return string(raw)
}

func waitForBlockClass(t *testing.T, s *controllerStack, want map[string]string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r := s.getReports(t)
		got := make(map[string]string, len(r.Blocks))
		for _, b := range r.Blocks {
			if b.LatestClassification != nil {
				got[b.BlockID] = b.LatestClassification.Category
			}
		}
		allMatch := true
		for id, cls := range want {
			if got[id] != cls {
				allMatch = false
				break
			}
		}
		if allMatch {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	r := s.getReports(t)
	t.Fatalf("timed out waiting for classifications %v; got reports=%+v", want, r)
}

func TestE2E_AllResilienceCategoriesAndMetrics(t *testing.T) {
	s := startControllerStack(t)
	defer s.closeFn()

	// Health checks
	for _, path := range []string{"/healthz", "/readyz"} {
		resp, err := s.client.Get(s.httpURL + path)
		if err != nil {
			t.Fatalf("get %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != stdhttp.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, resp.StatusCode)
		}
	}

	const service = "orders-service"

	// 1. silent: Trap HTTP -> OTLP HTTP 200, no error log
	traceSilent := "11111111111111111111111111111111"
	spanSilent := "1111111111111111"
	if dec := s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_silent",
		ServiceName: service,
		TraceID:     traceSilent,
		SpanID:      spanSilent,
	}); !dec.Inject {
		t.Fatalf("expected inject=true for block_silent, got %+v", dec)
	}
	s.sendOTLPTraceHTTP(t, makeTraceRequest(t, service, traceSilent, spanSilent, 200, false))

	// 2. observable: Trap HTTP -> OTLP HTTP 500, no error log
	traceObs := "22222222222222222222222222222222"
	spanObs := "2222222222222222"
	if dec := s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_observable",
		ServiceName: service,
		TraceID:     traceObs,
		SpanID:      spanObs,
	}); !dec.Inject {
		t.Fatalf("expected inject=true for block_observable, got %+v", dec)
	}
	s.sendOTLPTraceHTTP(t, makeTraceRequest(t, service, traceObs, spanObs, 500, true))

	// 3. debuggable: Trap gRPC -> OTLP gRPC 500 + ERROR log
	traceDbg := "33333333333333333333333333333333"
	spanDbg := "3333333333333333"
	if dec := s.evalTrapGRPC(t, grpctransport.EvaluateTrapRequest{
		BlockID:     "block_debuggable",
		ServiceName: service,
		TraceID:     traceDbg,
		SpanID:      spanDbg,
	}); !dec.Inject {
		t.Fatalf("expected inject=true for block_debuggable, got %+v", dec)
	}
	s.sendOTLPGRPC(
		t,
		makeTraceRequest(t, service, traceDbg, spanDbg, 500, true),
		makeLogRequest(t, service, traceDbg, spanDbg, "ERROR", "db timeout stacktrace at query.go:42"),
	)

	// 4. resilient: Trap HTTP -> OTLP HTTP 200 + ERROR fallback log
	traceRes := "44444444444444444444444444444444"
	spanRes := "4444444444444444"
	if dec := s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_resilient",
		ServiceName: service,
		TraceID:     traceRes,
		SpanID:      spanRes,
	}); !dec.Inject {
		t.Fatalf("expected inject=true for block_resilient, got %+v", dec)
	}
	s.sendOTLPTraceHTTP(t, makeTraceRequest(t, service, traceRes, spanRes, 200, false))
	s.sendOTLPLogsHTTP(t, makeLogRequest(t, service, traceRes, spanRes, "ERROR", "DB timeout caught; returning fallback cached response"))

	waitForBlockClass(t, s, map[string]string{
		"block_silent":     "silent",
		"block_observable": "observable",
		"block_debuggable": "debuggable",
		"block_resilient":  "resilient",
	})

	reports := s.getReports(t)
	if reports.Counts.Silent != 1 || reports.Counts.Observable != 1 ||
		reports.Counts.Debuggable != 1 || reports.Counts.Resilient != 1 {
		t.Fatalf("unexpected report counts: %+v", reports.Counts)
	}
	if reports.TotalBlocks != 4 {
		t.Fatalf("unexpected total_blocks: %d, want 4", reports.TotalBlocks)
	}

	m := s.getMetrics(t)
	for _, wantSubstr := range []string{
		"traceguard_trap_evaluations_total",
		"traceguard_chaos_injections_total",
		"traceguard_otlp_received_total",
		"traceguard_block_classifications_total",
		`traceguard_block_risk_status{block_id="block_silent",category="silent",file_path="",service="orders-service"} 1`,
		`traceguard_block_risk_status{block_id="block_observable",category="observable",file_path="",service="orders-service"} 1`,
		`traceguard_block_risk_status{block_id="block_debuggable",category="debuggable",file_path="",service="orders-service"} 1`,
		`traceguard_block_risk_status{block_id="block_resilient",category="resilient",file_path="",service="orders-service"} 1`,
	} {
		if !strings.Contains(m, wantSubstr) {
			t.Errorf("metrics output missing %q", wantSubstr)
		}
	}
}

func TestE2E_PolicyOverrideAndReset(t *testing.T) {
	s := startControllerStack(t)
	defer s.closeFn()

	// Default mode is "always", so block injects.
	dec := s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_policy",
		ServiceName: "checkout-service",
	})
	if !dec.Inject {
		t.Fatalf("expected default inject=true, got %+v", dec)
	}

	// Override policy to disable chaos for block_policy.
	policyPayload := `{
		"policy_id": "pol-disable-block",
		"block_id": "block_policy",
		"service_name": "checkout-service",
		"mode": "disabled",
		"enabled": true
	}`
	req, err := stdhttp.NewRequest(stdhttp.MethodPut, s.httpURL+"/api/v1/policies", strings.NewReader(policyPayload))
	if err != nil {
		t.Fatalf("build PUT policy req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/v1/policies: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("PUT /api/v1/policies status = %d, want 200", resp.StatusCode)
	}

	dec = s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_policy",
		ServiceName: "checkout-service",
	})
	if dec.Inject {
		t.Fatalf("expected inject=false after policy override, got %+v", dec)
	}

	// Reset without ?all=true clears blocks but preserves policies.
	resp, err = s.client.Post(s.httpURL+"/api/v1/experiments/reset", "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/v1/experiments/reset: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /api/v1/experiments/reset status = %d, want 200", resp.StatusCode)
	}

	if r := s.getReports(t); len(r.Blocks) != 0 {
		t.Fatalf("expected 0 blocks after reset, got %d", len(r.Blocks))
	}

	// Policy should still be active.
	dec = s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_policy",
		ServiceName: "checkout-service",
	})
	if dec.Inject {
		t.Fatalf("expected policy to persist after reset, got %+v", dec)
	}

	// Reset with ?all=true clears policies too.
	resp, err = s.client.Post(fmt.Sprintf("%s/api/v1/experiments/reset?all=true", s.httpURL), "application/json", nil)
	if err != nil {
		t.Fatalf("POST /api/v1/experiments/reset?all=true: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Fatalf("POST /api/v1/experiments/reset?all=true status = %d, want 200", resp.StatusCode)
	}

	// Default "always" mode applies again.
	dec = s.evalTrapHTTP(t, domain.TrapContext{
		BlockID:     "block_policy",
		ServiceName: "checkout-service",
	})
	if !dec.Inject {
		t.Fatalf("expected inject=true after reset?all=true, got %+v", dec)
	}
}
