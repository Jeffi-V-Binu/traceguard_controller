package http

import (
	stdhttp "net/http"
	"sync/atomic"
)

// HealthHandler serves liveness (/healthz) and readiness (/readyz) HTTP probes.
type HealthHandler struct {
	ready atomic.Bool
}

// NewHealthHandler returns a new HealthHandler initialized as not ready.
func NewHealthHandler() *HealthHandler {
	return &HealthHandler{}
}

// SetReady updates the readiness state reported by HandleReadyz.
func (h *HealthHandler) SetReady(ready bool) {
	h.ready.Store(ready)
}

// IsReady returns the current readiness state.
func (h *HealthHandler) IsReady() bool {
	return h.ready.Load()
}

// HandleHealthz responds 200 OK as long as the controller process is alive.
func (h *HealthHandler) HandleHealthz(w stdhttp.ResponseWriter, _ *stdhttp.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(stdhttp.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

// HandleReadyz responds 200 OK when ready or 503 Service Unavailable when not ready.
func (h *HealthHandler) HandleReadyz(w stdhttp.ResponseWriter, _ *stdhttp.Request) {
	w.Header().Set("Content-Type", "application/json")
	if h != nil && h.IsReady() {
		w.WriteHeader(stdhttp.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ready"}`))
		return
	}
	w.WriteHeader(stdhttp.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"status":"not_ready"}`))
}
