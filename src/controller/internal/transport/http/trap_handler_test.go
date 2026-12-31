package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/store"
	httptransport "github.com/traceguard/controller/internal/transport/http"
)

func newTestTrapServer() (*httptest.Server, *store.MemoryStore) {
	st := store.NewMemoryStore(context.Background(), config.StoreConfig{MaxEvents: 100})
	reg := chaos.NewRegistry(st)
	cfg := config.ChaosConfig{
		Enabled:          true,
		DefaultMode:      "always",
		DefaultFaultType: "DB_TIMEOUT",
	}
	pm := chaos.NewPolicyManager(st, cfg)
	bus := events.NewBus(32)
	eng := chaos.NewEngine(reg, pm, st, bus, nil, cfg, nil)

	trapHandler := httptransport.NewTrapHandler(eng, reg, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/trap/evaluate", trapHandler.HandleEvaluate)
	mux.HandleFunc("POST /api/v1/blocks/register", trapHandler.HandleRegisterBlocks)
	return httptest.NewServer(mux), st
}

func TestTrapHandler_Evaluate_ValidAndTraceparent(t *testing.T) {
	ts, st := newTestTrapServer()
	defer ts.Close()

	// 1. W3C traceparent extraction when trace_id/span_id omitted from JSON
	body := `{"block_id":"block_tp","file_path":"src/a.js","line_number":12,"function_name":"fnA"}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/trap/evaluate", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/trap/evaluate failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var dec domain.InjectionDecision
	if err := json.NewDecoder(resp.Body).Decode(&dec); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	if !dec.Inject || dec.InjectionID == "" || dec.Fault == nil || dec.Fault.FaultType != "DB_TIMEOUT" {
		t.Fatalf("unexpected decision: %+v", dec)
	}

	ev, err := st.GetChaosEvent(context.Background(), dec.InjectionID)
	if err != nil {
		t.Fatalf("GetChaosEventByInjectionID failed: %v", err)
	}
	if ev.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || ev.SpanID != "00f067aa0ba902b7" {
		t.Errorf("traceparent not extracted: got trace=%q span=%q", ev.TraceID, ev.SpanID)
	}
	if ev.ServiceName != "unknown-service" {
		t.Errorf("expected default service_name 'unknown-service', got %q", ev.ServiceName)
	}

	// 2. Explicit trace_id/span_id takes precedence over traceparent
	bodyExplicit := `{"block_id":"block_exp","service_name":"orders","trace_id":"explicit-trace","span_id":"explicit-span"}`
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/trap/evaluate", bytes.NewBufferString(bodyExplicit))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")

	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("POST /api/v1/trap/evaluate failed: %v", err)
	}
	defer resp2.Body.Close()

	var dec2 domain.InjectionDecision
	_ = json.NewDecoder(resp2.Body).Decode(&dec2)
	ev2, _ := st.GetChaosEvent(context.Background(), dec2.InjectionID)
	if ev2.TraceID != "explicit-trace" || ev2.SpanID != "explicit-span" {
		t.Errorf("explicit trace/span should override traceparent: got trace=%q span=%q", ev2.TraceID, ev2.SpanID)
	}
}

func TestTrapHandler_Evaluate_ValidationErrors(t *testing.T) {
	ts, _ := newTestTrapServer()
	defer ts.Close()

	cases := []struct {
		name string
		body string
	}{
		{"malformed_json", `{"block_id":`},
		{"missing_block_id", `{"service_name":"orders"}`},
		{"blank_block_id", `{"block_id":"   "}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := http.Post(ts.URL+"/api/v1/trap/evaluate", "application/json", bytes.NewBufferString(tc.body))
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("expected 400 Bad Request, got %d", resp.StatusCode)
			}
		})
	}
}

func TestTrapHandler_RegisterBlocks(t *testing.T) {
	ts, st := newTestTrapServer()
	defer ts.Close()

	// Malformed JSON -> 400
	respBad, err := http.Post(ts.URL+"/api/v1/blocks/register", "application/json", bytes.NewBufferString(`{bad`))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", respBad.StatusCode)
	}

	// Valid batch registration (skips empty block_id items)
	payload := `{
		"service_name": "ticket-booking-api",
		"blocks": [
			{"block_id": "b1", "file_path": "src/a.js", "line_number": 10, "function_name": "fn1"},
			{"block_id": "", "file_path": "src/skip.js"},
			{"block_id": "b2", "file_path": "src/b.js", "line_number": 20, "function_name": "fn2"}
		]
	}`
	resp, err := http.Post(ts.URL+"/api/v1/blocks/register", "application/json", bytes.NewBufferString(payload))
	if err != nil {
		t.Fatalf("POST /api/v1/blocks/register failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var out map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if out["registered"] != 2 {
		t.Errorf("expected registered=2, got %d", out["registered"])
	}

	b1, err := st.GetBlock(context.Background(), "b1")
	if err != nil || b1.ServiceName != "ticket-booking-api" {
		t.Errorf("expected b1 registered with service_name 'ticket-booking-api', got %+v (err=%v)", b1, err)
	}
}
