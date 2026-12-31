package grpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/store"
	grpctransport "github.com/traceguard/controller/internal/transport/grpc"
	httptransport "github.com/traceguard/controller/internal/transport/http"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

func startTestTrapServer(t *testing.T, decider domain.ChaosDecider, registry domain.TrapRegistry) (grpctransport.TrapServiceClient, func()) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}

	srv := grpctransport.NewTrapServer(decider, registry, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()

	conn, err := grpc.NewClient(
		ln.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		srv.Stop()
		<-done
		t.Fatalf("grpc.NewClient: %v", err)
	}

	cleanup := func() {
		_ = conn.Close()
		srv.GracefulStop()
		<-done
	}
	return grpctransport.NewTrapServiceClient(conn), cleanup
}

type stubDecider struct {
	fn func(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error)
}

func (s *stubDecider) EvaluateTrap(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error) {
	return s.fn(ctx, trap)
}

type stubRegistry struct {
	fn func(ctx context.Context, block domain.RegisteredBlock) error
}

func (s *stubRegistry) RegisterBlock(ctx context.Context, block domain.RegisteredBlock) error {
	return s.fn(ctx, block)
}

func (s *stubRegistry) ListBlocks(ctx context.Context) ([]domain.RegisteredBlock, error) {
	return nil, nil
}

func (s *stubRegistry) GetBlock(ctx context.Context, blockID string) (domain.RegisteredBlock, error) {
	return domain.RegisteredBlock{}, domain.ErrNotFound
}

func TestTrapServer_EvaluateTrapParityWithHTTP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.Default()
	cfg.Chaos.Enabled = true
	cfg.Chaos.DefaultMode = "always"
	cfg.Chaos.DefaultFaultType = "DB_TIMEOUT"

	memStore := store.NewMemoryStore(ctx, cfg.Store)
	bus := events.NewBus(16)
	defer bus.Close()
	registry := chaos.NewRegistry(memStore)
	policyMgr := chaos.NewPolicyManager(memStore, cfg.Chaos)
	engine := chaos.NewEngine(registry, policyMgr, memStore, bus, nil, cfg.Chaos, nil)

	client, cleanup := startTestTrapServer(t, engine, registry)
	defer cleanup()

	// Also mount the HTTP trap handler on the same engine.
	trapHandler := httptransport.NewTrapHandler(engine, registry, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/trap/evaluate", trapHandler.HandleEvaluate)
	httpSrv := httptest.NewServer(mux)
	defer httpSrv.Close()

	// Call gRPC EvaluateTrap over real loopback listener with traceguard-json codec.
	grpcResp, err := client.EvaluateTrap(ctx, &grpctransport.EvaluateTrapRequest{
		BlockID:      "block_parity_1",
		ServiceName:  "booking-api",
		FilePath:     "src/booking.js",
		LineNumber:   42,
		FunctionName: "reserve",
		TraceID:      "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:       "00f067aa0ba902b7",
		Metadata:     map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatalf("gRPC EvaluateTrap error: %v", err)
	}

	// Call HTTP POST /api/v1/trap/evaluate for a separate block with identical policy.
	body, err := json.Marshal(map[string]any{
		"block_id":      "block_parity_2",
		"service_name":  "booking-api",
		"file_path":     "src/booking.js",
		"line_number":   42,
		"function_name": "reserve",
		"trace_id":      "4bf92f3577b34da6a3ce929d0e0e4736",
		"span_id":       "00f067aa0ba902b7",
		"metadata":      map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatalf("marshal http request: %v", err)
	}
	httpRes, err := http.Post(httpSrv.URL+"/api/v1/trap/evaluate", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("HTTP POST /api/v1/trap/evaluate: %v", err)
	}
	defer httpRes.Body.Close()
	if httpRes.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", httpRes.StatusCode)
	}

	var httpResp struct {
		Inject      bool   `json:"inject"`
		InjectionID string `json:"injection_id"`
		Reason      string `json:"reason"`
		Fault       *struct {
			FaultType    string `json:"fault_type"`
			ErrorMessage string `json:"error_message"`
			ErrorCode    string `json:"error_code"`
			DelayMs      int    `json:"delay_ms"`
		} `json:"fault"`
	}
	if err := json.NewDecoder(httpRes.Body).Decode(&httpResp); err != nil {
		t.Fatalf("decode http response: %v", err)
	}

	if grpcResp.Inject != httpResp.Inject || !grpcResp.Inject {
		t.Fatalf("inject mismatch: grpc=%v http=%v", grpcResp.Inject, httpResp.Inject)
	}
	if grpcResp.Reason != httpResp.Reason {
		t.Fatalf("reason mismatch: grpc=%q http=%q", grpcResp.Reason, httpResp.Reason)
	}
	if grpcResp.InjectionID == "" || httpResp.InjectionID == "" {
		t.Fatalf("expected non-empty injection_id: grpc=%q http=%q", grpcResp.InjectionID, httpResp.InjectionID)
	}
	if grpcResp.Fault == nil || httpResp.Fault == nil {
		t.Fatalf("expected non-nil fault on both responses: grpc=%v http=%v", grpcResp.Fault, httpResp.Fault)
	}
	if grpcResp.Fault.FaultType != httpResp.Fault.FaultType ||
		grpcResp.Fault.ErrorMessage != httpResp.Fault.ErrorMessage ||
		grpcResp.Fault.ErrorCode != httpResp.Fault.ErrorCode ||
		int(grpcResp.Fault.DelayMS) != httpResp.Fault.DelayMs {
		t.Fatalf("fault mismatch: grpc=%+v http=%+v", grpcResp.Fault, httpResp.Fault)
	}
}

func TestTrapServer_RegisterBlocksPreservesCounters(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.Default()
	cfg.Chaos.Enabled = true
	cfg.Chaos.DefaultMode = "always"
	memStore := store.NewMemoryStore(ctx, cfg.Store)
	bus := events.NewBus(16)
	defer bus.Close()
	registry := chaos.NewRegistry(memStore)
	policyMgr := chaos.NewPolicyManager(memStore, cfg.Chaos)
	engine := chaos.NewEngine(registry, policyMgr, memStore, bus, nil, cfg.Chaos, nil)

	client, cleanup := startTestTrapServer(t, engine, registry)
	defer cleanup()

	// Initial batch registration (skips empty block_id).
	regResp, err := client.RegisterBlocks(ctx, &grpctransport.RegisterBlocksRequest{
		ServiceName: "orders-api",
		Blocks: []grpctransport.RegisterBlockItem{
			{BlockID: "b1", FilePath: "a.js", LineNumber: 10, FunctionName: "fn1"},
			{BlockID: "   ", FilePath: "skip.js", LineNumber: 1, FunctionName: "skip"},
			{BlockID: "b2", FilePath: "b.js", LineNumber: 20, FunctionName: "fn2"},
		},
	})
	if err != nil {
		t.Fatalf("RegisterBlocks: %v", err)
	}
	if regResp.Registered != 2 {
		t.Fatalf("expected 2 registered blocks, got %d", regResp.Registered)
	}

	// Hit b1 twice so counters are non-zero.
	for range 2 {
		if _, err := client.EvaluateTrap(ctx, &grpctransport.EvaluateTrapRequest{
			BlockID:     "b1",
			ServiceName: "orders-api",
		}); err != nil {
			t.Fatalf("EvaluateTrap b1: %v", err)
		}
	}

	before, err := memStore.GetBlock(ctx, "b1")
	if err != nil {
		t.Fatalf("GetBlock b1 before re-register: %v", err)
	}
	if before.HitCount != 2 || before.InjectCount < 1 {
		t.Fatalf("expected hit=2 inject>=1 before re-register, got hit=%d inject=%d", before.HitCount, before.InjectCount)
	}

	// Re-register b1 with updated metadata.
	regResp, err = client.RegisterBlocks(ctx, &grpctransport.RegisterBlocksRequest{
		ServiceName: "orders-api",
		Blocks: []grpctransport.RegisterBlockItem{
			{BlockID: "b1", FilePath: "a_updated.js", LineNumber: 99, FunctionName: "fn1_new"},
		},
	})
	if err != nil {
		t.Fatalf("re-RegisterBlocks: %v", err)
	}
	if regResp.Registered != 1 {
		t.Fatalf("expected 1 re-registered block, got %d", regResp.Registered)
	}

	after, err := memStore.GetBlock(ctx, "b1")
	if err != nil {
		t.Fatalf("GetBlock b1 after re-register: %v", err)
	}
	if after.HitCount != before.HitCount || after.InjectCount != before.InjectCount {
		t.Fatalf("counters not preserved on re-register: before=(%d,%d) after=(%d,%d)",
			before.HitCount, before.InjectCount, after.HitCount, after.InjectCount)
	}
}

func TestTrapServer_InvalidInputsMapToInvalidArgument(t *testing.T) {
	ctx := context.Background()
	srv := grpctransport.NewTrapServer(
		&stubDecider{fn: func(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error) {
			return domain.InjectionDecision{}, domain.ErrInvalidInput
		}},
		&stubRegistry{fn: func(ctx context.Context, block domain.RegisteredBlock) error {
			return domain.ErrInvalidInput
		}},
		nil,
	)

	// Direct nil requests.
	if _, err := srv.EvaluateTrap(ctx, nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("EvaluateTrap(nil): expected InvalidArgument, got %v", err)
	}
	if _, err := srv.RegisterBlocks(ctx, nil); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("RegisterBlocks(nil): expected InvalidArgument, got %v", err)
	}

	// Empty / whitespace block_id.
	if _, err := srv.EvaluateTrap(ctx, &grpctransport.EvaluateTrapRequest{BlockID: "   "}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("EvaluateTrap(empty block_id): expected InvalidArgument, got %v", err)
	}

	// domain.ErrInvalidInput propagation.
	if _, err := srv.EvaluateTrap(ctx, &grpctransport.EvaluateTrapRequest{BlockID: "b1"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("EvaluateTrap(ErrInvalidInput): expected InvalidArgument, got %v", err)
	}
	if _, err := srv.RegisterBlocks(ctx, &grpctransport.RegisterBlocksRequest{
		ServiceName: "svc",
		Blocks:      []grpctransport.RegisterBlockItem{{BlockID: "b1"}},
	}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("RegisterBlocks(ErrInvalidInput): expected InvalidArgument, got %v", err)
	}
}

func TestTrapServer_InternalDeciderErrorFailsOpen(t *testing.T) {
	ctx := context.Background()
	client, cleanup := startTestTrapServer(
		t,
		&stubDecider{fn: func(ctx context.Context, trap domain.TrapContext) (domain.InjectionDecision, error) {
			return domain.InjectionDecision{}, errors.New("boom")
		}},
		&stubRegistry{fn: func(ctx context.Context, block domain.RegisteredBlock) error { return nil }},
	)
	defer cleanup()

	resp, err := client.EvaluateTrap(ctx, &grpctransport.EvaluateTrapRequest{
		BlockID:     "block_err",
		ServiceName: "svc",
	})
	if err != nil {
		t.Fatalf("expected fail-open nil gRPC error, got %v", err)
	}
	if resp.Inject {
		t.Fatalf("expected inject=false on internal decider error, got true")
	}
	if resp.Reason != "internal_error" {
		t.Fatalf("expected reason=internal_error, got %q", resp.Reason)
	}
}

func TestTrapServer_ConcurrentEvaluateAndRegisterRace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := config.Default()
	cfg.Chaos.Enabled = true
	cfg.Chaos.DefaultMode = "always"
	memStore := store.NewMemoryStore(ctx, cfg.Store)
	bus := events.NewBus(64)
	defer bus.Close()
	registry := chaos.NewRegistry(memStore)
	policyMgr := chaos.NewPolicyManager(memStore, cfg.Chaos)
	engine := chaos.NewEngine(registry, policyMgr, memStore, bus, nil, cfg.Chaos, nil)

	client, cleanup := startTestTrapServer(t, engine, registry)
	defer cleanup()

	const workers = 10
	const iters = 15
	var wg sync.WaitGroup
	wg.Add(workers * 2)

	for i := range workers {
		go func(id int) {
			defer wg.Done()
			for j := range iters {
				callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
				_, err := client.EvaluateTrap(callCtx, &grpctransport.EvaluateTrapRequest{
					BlockID:     "concurrent_block",
					ServiceName: "race-svc",
					LineNumber:  int32(id*100 + j),
				})
				callCancel()
				if err != nil {
					t.Errorf("concurrent EvaluateTrap failed: %v", err)
				}
			}
		}(i)

		go func(id int) {
			defer wg.Done()
			for range iters {
				callCtx, callCancel := context.WithTimeout(ctx, 2*time.Second)
				_, err := client.RegisterBlocks(callCtx, &grpctransport.RegisterBlocksRequest{
					ServiceName: "race-svc",
					Blocks: []grpctransport.RegisterBlockItem{
						{BlockID: "concurrent_block", FilePath: "race.js", LineNumber: int32(id)},
					},
				})
				callCancel()
				if err != nil {
					t.Errorf("concurrent RegisterBlocks failed: %v", err)
				}
			}
		}(i)
	}

	wg.Wait()

	state, err := memStore.GetBlock(ctx, "concurrent_block")
	if err != nil {
		t.Fatalf("GetBlock concurrent_block: %v", err)
	}
	if state.HitCount <= 0 {
		t.Fatalf("expected positive hit count, got %d", state.HitCount)
	}
}

func TestTrapGRPCConfigCanBeDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.TrapGRPC.Enabled = false
	if cfg.TrapGRPC.Enabled {
		t.Fatalf("expected trap_grpc.enabled=false after disabling")
	}
}
