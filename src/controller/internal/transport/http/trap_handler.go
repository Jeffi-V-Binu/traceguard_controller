package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/traceguard/controller/internal/domain"
)

// TrapHandler handles HTTP requests for trap evaluation and block registration.
type TrapHandler struct {
	decider  domain.ChaosDecider
	registry domain.TrapRegistry
	logger   *slog.Logger
}

// NewTrapHandler creates a new TrapHandler with a nil-safe logger.
func NewTrapHandler(decider domain.ChaosDecider, registry domain.TrapRegistry, logger *slog.Logger) *TrapHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &TrapHandler{
		decider:  decider,
		registry: registry,
		logger:   logger,
	}
}

// HandleEvaluate handles POST /api/v1/trap/evaluate.
func (h *TrapHandler) HandleEvaluate(w http.ResponseWriter, r *http.Request) {
	var trap domain.TrapContext
	if err := json.NewDecoder(r.Body).Decode(&trap); err != nil {
		writeJSONError(w, http.StatusBadRequest, "malformed JSON request body")
		return
	}

	if strings.TrimSpace(trap.BlockID) == "" {
		writeJSONError(w, http.StatusBadRequest, "block_id is required")
		return
	}

	if strings.TrimSpace(trap.ServiceName) == "" {
		trap.ServiceName = "unknown-service"
	}

	if trap.TraceID == "" || trap.SpanID == "" {
		traceID, spanID := parseTraceparent(r.Header.Get("traceparent"))
		if trap.TraceID == "" && traceID != "" {
			trap.TraceID = traceID
		}
		if trap.SpanID == "" && spanID != "" {
			trap.SpanID = spanID
		}
	}

	if trap.Timestamp.IsZero() {
		trap.Timestamp = time.Now().UTC()
	}

	decision, err := h.decider.EvaluateTrap(r.Context(), trap)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidInput) {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		h.logger.Error("trap evaluation failed, failing open",
			"block_id", trap.BlockID,
			"service_name", trap.ServiceName,
			"error", err,
		)
		writeJSON(w, http.StatusOK, domain.InjectionDecision{
			Inject: false,
			Reason: "internal_error",
		})
		return
	}

	writeJSON(w, http.StatusOK, decision)
}

type registerBlockItem struct {
	BlockID      string `json:"block_id"`
	FilePath     string `json:"file_path,omitempty"`
	LineNumber   int    `json:"line_number,omitempty"`
	FunctionName string `json:"function_name,omitempty"`
}

type registerBlocksRequest struct {
	ServiceName string              `json:"service_name"`
	Blocks      []registerBlockItem `json:"blocks"`
}

// HandleRegisterBlocks handles POST /api/v1/blocks/register.
func (h *TrapHandler) HandleRegisterBlocks(w http.ResponseWriter, r *http.Request) {
	var req registerBlocksRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "malformed JSON request body")
		return
	}

	serviceName := strings.TrimSpace(req.ServiceName)
	if serviceName == "" {
		serviceName = "unknown-service"
	}

	registered := 0
	for _, item := range req.Blocks {
		if strings.TrimSpace(item.BlockID) == "" {
			continue
		}
		block := domain.RegisteredBlock{
			BlockID:      item.BlockID,
			ServiceName:  serviceName,
			FilePath:     item.FilePath,
			LineNumber:   item.LineNumber,
			FunctionName: item.FunctionName,
		}
		if err := h.registry.RegisterBlock(r.Context(), block); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				writeJSONError(w, http.StatusBadRequest, err.Error())
				return
			}
			h.logger.Error("failed to register block",
				"block_id", item.BlockID,
				"service_name", serviceName,
				"error", err,
			)
			writeJSONError(w, http.StatusInternalServerError, "failed to register blocks")
			return
		}
		registered++
	}

	writeJSON(w, http.StatusOK, map[string]int{"registered": registered})
}

// parseTraceparent extracts trace_id and span_id from a W3C traceparent header:
// 00-<32-hex-trace_id>-<16-hex-span_id>-<2-hex-flags>
func parseTraceparent(header string) (string, string) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", ""
	}
	parts := strings.Split(header, "-")
	if len(parts) != 4 {
		return "", ""
	}
	version, traceID, spanID, flags := parts[0], parts[1], parts[2], parts[3]
	if len(version) != 2 || len(traceID) != 32 || len(spanID) != 16 || len(flags) != 2 {
		return "", ""
	}
	if !isHexString(version) || !isHexString(traceID) || !isHexString(spanID) || !isHexString(flags) {
		return "", ""
	}
	return strings.ToLower(traceID), strings.ToLower(spanID)
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
