package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	stdhttp "net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/traceguard/controller/internal/config"
)

const (
	headerRequestID = "X-Request-ID"
	trapEvalPath    = "/api/v1/trap/evaluate"
)

type requestIDKey struct{}

var fallbackReqCounter atomic.Uint64

// RequestIDFromContext retrieves the request ID stored in ctx by RequestID middleware.
func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// responseWriter wraps stdhttp.ResponseWriter to track whether headers were written
// and capture the response status code.
type responseWriter struct {
	stdhttp.ResponseWriter
	status      int
	wroteHeader bool
}

func newResponseWriter(w stdhttp.ResponseWriter) *responseWriter {
	return &responseWriter{
		ResponseWriter: w,
		status:         stdhttp.StatusOK,
	}
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.wroteHeader {
		return
	}
	rw.status = code
	rw.wroteHeader = true
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(stdhttp.StatusOK)
	}
	return rw.ResponseWriter.Write(b)
}

func (rw *responseWriter) Unwrap() stdhttp.ResponseWriter {
	return rw.ResponseWriter
}

// Recoverer recovers panics from downstream handlers, logs the stack trace at Error level,
// and writes a 500 JSON error response if headers have not already been written.
func Recoverer(logger *slog.Logger) func(stdhttp.Handler) stdhttp.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			rw := newResponseWriter(w)
			defer func() {
				if rec := recover(); rec != nil {
					stack := string(debug.Stack())
					logger.Error("http panic recovered",
						slog.Any("panic", rec),
						slog.String("stack", stack),
						slog.String("method", r.Method),
						slog.String("path", r.URL.Path),
						slog.String("request_id", RequestIDFromContext(r.Context())),
					)
					if !rw.wroteHeader {
						rw.Header().Set("Content-Type", "application/json")
						rw.WriteHeader(stdhttp.StatusInternalServerError)
						_, _ = rw.Write([]byte(`{"error":"internal server error"}`))
					}
				}
			}()
			next.ServeHTTP(rw, r)
		})
	}
}

// RequestID propagates an incoming X-Request-ID header if non-empty, or generates a unique
// hex request ID via crypto/rand, sets X-Request-ID on the response, and stores it in context.
func RequestID() func(stdhttp.Handler) stdhttp.Handler {
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			reqID := strings.TrimSpace(r.Header.Get(headerRequestID))
			if reqID == "" {
				reqID = generateRequestID()
			}
			w.Header().Set(headerRequestID, reqID)
			ctx := context.WithValue(r.Context(), requestIDKey{}, reqID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func generateRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	n := fallbackReqCounter.Add(1)
	return fmt.Sprintf("%016x%016x", time.Now().UnixNano(), n)
}

// AccessLogger logs HTTP request method, path, status code, duration, and request ID.
// Requests to /api/v1/trap/evaluate are logged at Debug level; all others at Info level.
func AccessLogger(logger *slog.Logger) func(stdhttp.Handler) stdhttp.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			start := time.Now()
			rw := newResponseWriter(w)

			next.ServeHTTP(rw, r)

			level := slog.LevelInfo
			if r.URL.Path == trapEvalPath {
				level = slog.LevelDebug
			}

			logger.Log(r.Context(), level, "http request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rw.status),
				slog.Duration("duration", time.Since(start)),
				slog.String("request_id", RequestIDFromContext(r.Context())),
			)
		})
	}
}

// CORS applies permissive CORS headers for local UI/Grafana development and responds
// 204 No Content to preflight OPTIONS requests.
func CORS() func(stdhttp.Handler) stdhttp.Handler {
	return func(next stdhttp.Handler) stdhttp.Handler {
		return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-ID, traceparent")

			if r.Method == stdhttp.MethodOptions {
				w.WriteHeader(stdhttp.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// Server wraps the controller HTTP server, ServeMux, and middleware chain.
type Server struct {
	httpServer *stdhttp.Server
	handler    stdhttp.Handler
	mux        *stdhttp.ServeMux
}

// NewServer constructs an HTTP Server with health routes and the standard middleware chain.
func NewServer(cfg config.ServerConfig, health *HealthHandler, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	if health == nil {
		health = NewHealthHandler()
	}

	mux := stdhttp.NewServeMux()
	mux.HandleFunc("GET /healthz", health.HandleHealthz)
	mux.HandleFunc("GET /readyz", health.HandleReadyz)

	var handler stdhttp.Handler = mux
	handler = CORS()(handler)
	handler = AccessLogger(logger)(handler)
	handler = RequestID()(handler)
	handler = Recoverer(logger)(handler)

	return &Server{
		httpServer: &stdhttp.Server{
			Addr:         cfg.Addr,
			Handler:      handler,
			ReadTimeout:  cfg.ReadTimeout,
			WriteTimeout: cfg.WriteTimeout,
		},
		handler: handler,
		mux:     mux,
	}
}

// RegisterTrapRoutes mounts the Chaos Trap and block registration endpoints.
func (s *Server) RegisterTrapRoutes(trap *TrapHandler) {
	if trap == nil {
		return
	}
	s.mux.HandleFunc("POST /api/v1/trap/evaluate", trap.HandleEvaluate)
	s.mux.HandleFunc("POST /api/v1/blocks/register", trap.HandleRegisterBlocks)
}

// RegisterAdminRoutes mounts the admin control plane and reporting endpoints.
func (s *Server) RegisterAdminRoutes(admin *AdminHandler) {
	if admin == nil {
		return
	}
	s.mux.HandleFunc("GET /api/v1/blocks", admin.HandleListBlocks)
	s.mux.HandleFunc("GET /api/v1/blocks/{block_id}", admin.HandleGetBlock)
	s.mux.HandleFunc("GET /api/v1/reports", admin.HandleGetReports)
	s.mux.HandleFunc("GET /api/v1/policies", admin.HandleListPolicies)
	s.mux.HandleFunc("PUT /api/v1/policies", admin.HandleUpsertPolicy)
	s.mux.HandleFunc("DELETE /api/v1/policies/{policy_id}", admin.HandleDeletePolicy)
	s.mux.HandleFunc("POST /api/v1/experiments/reset", admin.HandleResetExperiments)
}

// RegisterMetricsHandler mounts the Prometheus metrics scrape endpoint at GET /metrics.
func (s *Server) RegisterMetricsHandler(handler stdhttp.Handler) {
	if handler == nil {
		return
	}
	s.mux.Handle("GET /metrics", handler)
}

// Handler returns the middleware-wrapped HTTP handler.
func (s *Server) Handler() stdhttp.Handler {
	return s.handler
}

// Start starts the HTTP server on its configured address.
func (s *Server) Start() error {
	return s.ListenAndServe()
}

// ListenAndServe listens on the configured TCP address and serves HTTP requests.
func (s *Server) ListenAndServe() error {
	return s.httpServer.ListenAndServe()
}

// Serve accepts incoming connections on ln and serves HTTP requests.
func (s *Server) Serve(ln net.Listener) error {
	return s.httpServer.Serve(ln)
}

// Shutdown gracefully shuts down the HTTP server without interrupting active connections.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}
