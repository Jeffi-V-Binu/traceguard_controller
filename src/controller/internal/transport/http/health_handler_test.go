package http_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/config"
	httptransport "github.com/traceguard/controller/internal/transport/http"
)

func TestHealthz(t *testing.T) {
	srv := httptransport.NewServer(config.Default().Server, httptransport.NewHealthHandler(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	req := httptest.NewRequest(stdhttp.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != stdhttp.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode /healthz JSON: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("body.status = %q, want ok", body["status"])
	}

	// Non-GET method should be rejected by Go 1.22+ ServeMux method routing.
	postReq := httptest.NewRequest(stdhttp.MethodPost, "/healthz", nil)
	postRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(postRec, postReq)
	if postRec.Code != stdhttp.StatusMethodNotAllowed {
		t.Errorf("POST /healthz status = %d, want 405", postRec.Code)
	}
}

func TestReadyz_StateTransitionsAndNilSafety(t *testing.T) {
	health := httptransport.NewHealthHandler()
	srv := httptransport.NewServer(config.Default().Server, health, slog.New(slog.NewTextHandler(io.Discard, nil)))

	checkReadyz := func(wantCode int, wantStatus string) {
		t.Helper()
		req := httptest.NewRequest(stdhttp.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != wantCode {
			t.Fatalf("GET /readyz status = %d, want %d (body=%s)", rec.Code, wantCode, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /readyz JSON: %v", err)
		}
		if body["status"] != wantStatus {
			t.Errorf("body.status = %q, want %q", body["status"], wantStatus)
		}
	}

	if health.IsReady() {
		t.Fatal("new HealthHandler must start unready")
	}
	checkReadyz(stdhttp.StatusServiceUnavailable, "not_ready")

	health.SetReady(true)
	if !health.IsReady() {
		t.Fatal("IsReady() = false after SetReady(true)")
	}
	checkReadyz(stdhttp.StatusOK, "ready")

	health.SetReady(false)
	if health.IsReady() {
		t.Fatal("IsReady() = true after SetReady(false)")
	}
	checkReadyz(stdhttp.StatusServiceUnavailable, "not_ready")

	// Nil receiver guard should return 503 without panicking.
	var nilHealth *httptransport.HealthHandler
	rec := httptest.NewRecorder()
	nilHealth.HandleReadyz(rec, httptest.NewRequest(stdhttp.MethodGet, "/readyz", nil))
	if rec.Code != stdhttp.StatusServiceUnavailable {
		t.Errorf("nil HealthHandler status = %d, want 503", rec.Code)
	}
}

func TestReadyz_ConcurrentRace(t *testing.T) {
	health := httptransport.NewHealthHandler()
	srv := httptransport.NewServer(config.Default().Server, health, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				health.SetReady((i+id)%2 == 0)
				_ = health.IsReady()
				req := httptest.NewRequest(stdhttp.MethodGet, "/readyz", nil)
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, req)
				if rec.Code != stdhttp.StatusOK && rec.Code != stdhttp.StatusServiceUnavailable {
					t.Errorf("unexpected status %d", rec.Code)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestRecoverer_CatchesPanicsAndLogsStack(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	panicking := stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		panic("boom-panic")
	})

	chain := httptransport.Recoverer(logger)(panicking)

	req := httptest.NewRequest(stdhttp.MethodGet, "/boom", nil)
	rec := httptest.NewRecorder()
	chain.ServeHTTP(rec, req)

	if rec.Code != stdhttp.StatusInternalServerError {
		t.Fatalf("status after panic = %d, want 500", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var errBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("decode error JSON: %v", err)
	}
	if errBody["error"] == "" {
		t.Errorf("expected non-empty error field in 500 response, got %v", errBody)
	}

	var logEntry map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logEntry); err != nil {
		t.Fatalf("decode panic log: %v (raw=%s)", err, logBuf.String())
	}
	if logEntry["level"] != "ERROR" {
		t.Errorf("panic log level = %v, want ERROR", logEntry["level"])
	}
	if logEntry["panic"] != "boom-panic" {
		t.Errorf("panic field = %v, want boom-panic", logEntry["panic"])
	}
	stack, _ := logEntry["stack"].(string)
	if !strings.Contains(stack, "goroutine") {
		t.Errorf("expected stack trace in panic log, got %q", stack)
	}

	// Panic after header already written should not call WriteHeader(500) again.
	logBuf.Reset()
	partial := httptransport.Recoverer(logger)(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.WriteHeader(stdhttp.StatusAccepted)
		_, _ = w.Write([]byte("partial"))
		panic(errors.New("late panic"))
	}))
	rec2 := httptest.NewRecorder()
	partial.ServeHTTP(rec2, httptest.NewRequest(stdhttp.MethodGet, "/partial", nil))
	if rec2.Code != stdhttp.StatusAccepted {
		t.Errorf("status after partial write panic = %d, want 202", rec2.Code)
	}
	if rec2.Body.String() != "partial" {
		t.Errorf("body = %q, want partial", rec2.Body.String())
	}

	// Recoverer(nil) should not panic.
	nilRec := httptest.NewRecorder()
	httptransport.Recoverer(nil)(panicking).ServeHTTP(nilRec, httptest.NewRequest(stdhttp.MethodGet, "/nil", nil))
	if nilRec.Code != stdhttp.StatusInternalServerError {
		t.Errorf("Recoverer(nil) status = %d, want 500", nilRec.Code)
	}
}

func TestRequestID_GenerationAndPropagation(t *testing.T) {
	var seenCtxID string
	h := httptransport.RequestID()(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		seenCtxID = httptransport.RequestIDFromContext(r.Context())
		w.WriteHeader(stdhttp.StatusOK)
	}))

	// Generated ID when absent.
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(stdhttp.MethodGet, "/test", nil))
	id1 := rec1.Header().Get("X-Request-ID")
	if len(id1) != 32 {
		t.Errorf("generated X-Request-ID %q len = %d, want 32 hex chars", id1, len(id1))
	}
	if _, err := hex.DecodeString(id1); err != nil {
		t.Errorf("generated X-Request-ID %q is not valid hex: %v", id1, err)
	}
	if seenCtxID != id1 {
		t.Errorf("context request ID %q != response header %q", seenCtxID, id1)
	}

	// Second call generates distinct ID.
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(stdhttp.MethodGet, "/test", nil))
	id2 := rec2.Header().Get("X-Request-ID")
	if id2 == id1 {
		t.Errorf("expected unique request IDs, got duplicate %q", id1)
	}

	// Incoming X-Request-ID is trimmed and propagated.
	req3 := httptest.NewRequest(stdhttp.MethodGet, "/test", nil)
	req3.Header.Set("X-Request-ID", "  client-req-999  ")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if got := rec3.Header().Get("X-Request-ID"); got != "client-req-999" {
		t.Errorf("propagated X-Request-ID = %q, want client-req-999", got)
	}
	if seenCtxID != "client-req-999" {
		t.Errorf("context propagated ID = %q, want client-req-999", seenCtxID)
	}

	// Helper nil/empty safety.
	if got := httptransport.RequestIDFromContext(nil); got != "" {
		t.Errorf("RequestIDFromContext(nil) = %q, want empty", got)
	}
	if got := httptransport.RequestIDFromContext(context.Background()); got != "" {
		t.Errorf("RequestIDFromContext(bg) = %q, want empty", got)
	}
}

func TestCORS_HeadersAndPreflight(t *testing.T) {
	called := false
	h := httptransport.CORS()(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		called = true
		w.WriteHeader(stdhttp.StatusOK)
	}))

	// OPTIONS preflight returns 204 and short-circuits next handler.
	optReq := httptest.NewRequest(stdhttp.MethodOptions, "/api/v1/trap/evaluate", nil)
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)

	if called {
		t.Fatal("CORS OPTIONS preflight must not call next handler")
	}
	if optRec.Code != stdhttp.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", optRec.Code)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Allow-Origin = %q, want *", got)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "OPTIONS") || !strings.Contains(got, "POST") {
		t.Errorf("Allow-Methods = %q, missing expected methods", got)
	}
	if got := optRec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "traceparent") || !strings.Contains(got, "X-Request-ID") {
		t.Errorf("Allow-Headers = %q, missing traceparent/X-Request-ID", got)
	}

	// Regular GET passes through and still carries CORS headers.
	getReq := httptest.NewRequest(stdhttp.MethodGet, "/healthz", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if !called {
		t.Fatal("CORS GET must call next handler")
	}
	if getRec.Code != stdhttp.StatusOK {
		t.Errorf("GET status = %d, want 200", getRec.Code)
	}
	if got := getRec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("GET Allow-Origin = %q, want *", got)
	}
}

func TestAccessLogger_LevelsAndFields(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	h := httptransport.RequestID()(httptransport.AccessLogger(logger)(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if r.URL.Path == "/created" {
			w.WriteHeader(stdhttp.StatusCreated)
		}
		_, _ = w.Write([]byte("ok"))
	})))

	// Trap evaluate logs at DEBUG.
	reqTrap := httptest.NewRequest(stdhttp.MethodPost, "/api/v1/trap/evaluate", nil)
	reqTrap.Header.Set("X-Request-ID", "trap-req-1")
	h.ServeHTTP(httptest.NewRecorder(), reqTrap)

	var trapLog map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &trapLog); err != nil {
		t.Fatalf("unmarshal trap access log: %v", err)
	}
	if trapLog["level"] != "DEBUG" {
		t.Errorf("trap log level = %v, want DEBUG", trapLog["level"])
	}
	if trapLog["path"] != "/api/v1/trap/evaluate" || trapLog["request_id"] != "trap-req-1" {
		t.Errorf("unexpected trap log fields: %v", trapLog)
	}
	if trapLog["status"] != float64(200) {
		t.Errorf("trap log status = %v, want 200", trapLog["status"])
	}

	// Other routes log at INFO.
	logBuf.Reset()
	reqOther := httptest.NewRequest(stdhttp.MethodPost, "/created", nil)
	reqOther.Header.Set("X-Request-ID", "admin-req-2")
	h.ServeHTTP(httptest.NewRecorder(), reqOther)

	var otherLog map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &otherLog); err != nil {
		t.Fatalf("unmarshal admin access log: %v", err)
	}
	if otherLog["level"] != "INFO" {
		t.Errorf("admin log level = %v, want INFO", otherLog["level"])
	}
	if otherLog["status"] != float64(201) || otherLog["request_id"] != "admin-req-2" {
		t.Errorf("unexpected admin log fields: %v", otherLog)
	}
}

func TestServer_ServeAndGracefulShutdown(t *testing.T) {
	health := httptransport.NewHealthHandler()
	cfg := config.Default().Server
	cfg.Addr = "127.0.0.1:0"

	srv := httptransport.NewServer(cfg, health, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	baseURL := "http://" + ln.Addr().String()
	client := &stdhttp.Client{Timeout: 2 * time.Second}

	resp, err := client.Get(baseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != stdhttp.StatusOK {
		t.Errorf("/healthz status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("X-Request-ID") == "" {
		t.Errorf("expected X-Request-ID header on live server response")
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("expected CORS header on live server response")
	}

	health.SetReady(true)
	readyResp, err := client.Get(baseURL + "/readyz")
	if err != nil {
		t.Fatalf("GET /readyz: %v", err)
	}
	_ = readyResp.Body.Close()
	if readyResp.StatusCode != stdhttp.StatusOK {
		t.Errorf("/readyz status = %d, want 200", readyResp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	serveErr := <-errCh
	if serveErr != nil && !errors.Is(serveErr, stdhttp.ErrServerClosed) {
		t.Fatalf("unexpected Serve error: %v", serveErr)
	}
}
