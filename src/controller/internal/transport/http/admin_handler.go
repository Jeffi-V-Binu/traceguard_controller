package http

import (
	"encoding/json"
	"errors"
	"log/slog"
	stdhttp "net/http"
	"strings"

	"github.com/traceguard/controller/internal/domain"
)

// AdminHandler handles admin control plane and resilience reporting endpoints.
type AdminHandler struct {
	store    domain.StateStore
	registry domain.TrapRegistry
	policies domain.PolicyManager
	logger   *slog.Logger
}

// NewAdminHandler constructs an AdminHandler with a nil-safe logger.
func NewAdminHandler(
	store domain.StateStore,
	registry domain.TrapRegistry,
	policies domain.PolicyManager,
	logger *slog.Logger,
) *AdminHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &AdminHandler{
		store:    store,
		registry: registry,
		policies: policies,
		logger:   logger,
	}
}

// ReportCounts holds aggregated block counts per resilience category.
type ReportCounts struct {
	Silent       int `json:"silent"`
	Observable   int `json:"observable"`
	Debuggable   int `json:"debuggable"`
	Resilient    int `json:"resilient"`
	Unclassified int `json:"unclassified"`
}

// HandleListBlocks handles GET /api/v1/blocks with optional ?service= and ?category= filters.
func (h *AdminHandler) HandleListBlocks(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	blocks, err := h.registry.ListBlocks(r.Context())
	if err != nil {
		h.logger.Error("failed to list blocks", slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to list blocks")
		return
	}

	serviceFilter := strings.TrimSpace(r.URL.Query().Get("service"))
	categoryFilter := strings.TrimSpace(r.URL.Query().Get("category"))

	filtered := make([]domain.RegisteredBlock, 0, len(blocks))
	for _, b := range blocks {
		if serviceFilter != "" && !strings.EqualFold(strings.TrimSpace(b.ServiceName), serviceFilter) {
			continue
		}
		if categoryFilter != "" {
			cat := string(domain.CategoryUnclassified)
			if b.LatestClass != nil && strings.TrimSpace(string(b.LatestClass.Category)) != "" {
				cat = strings.TrimSpace(string(b.LatestClass.Category))
			}
			if !strings.EqualFold(cat, categoryFilter) {
				continue
			}
		}
		filtered = append(filtered, b)
	}

	writeJSON(w, stdhttp.StatusOK, map[string]any{
		"blocks": filtered,
	})
}

// HandleGetBlock handles GET /api/v1/blocks/{block_id}.
func (h *AdminHandler) HandleGetBlock(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	blockID := r.PathValue("block_id")
	block, err := h.registry.GetBlock(r.Context(), blockID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeJSONError(w, stdhttp.StatusNotFound, "block not found")
			return
		}
		if errors.Is(err, domain.ErrInvalidInput) {
			writeJSONError(w, stdhttp.StatusBadRequest, err.Error())
			return
		}
		h.logger.Error("failed to get block", slog.String("block_id", blockID), slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to get block")
		return
	}

	classifications, err := h.store.ListClassifications(r.Context(), blockID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		h.logger.Error("failed to list classifications", slog.String("block_id", blockID), slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to list classifications")
		return
	}
	if classifications == nil {
		classifications = []domain.ClassificationResult{}
	}

	writeJSON(w, stdhttp.StatusOK, map[string]any{
		"block":           block,
		"classifications": classifications,
	})
}

// HandleGetReports handles GET /api/v1/reports.
func (h *AdminHandler) HandleGetReports(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	blocks, err := h.registry.ListBlocks(r.Context())
	if err != nil {
		h.logger.Error("failed to list blocks for report", slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to generate report")
		return
	}
	if blocks == nil {
		blocks = []domain.RegisteredBlock{}
	}

	var counts ReportCounts
	for _, b := range blocks {
		if b.LatestClass == nil {
			counts.Unclassified++
			continue
		}
		switch b.LatestClass.Category {
		case domain.CategorySilent:
			counts.Silent++
		case domain.CategoryObservable:
			counts.Observable++
		case domain.CategoryDebuggable:
			counts.Debuggable++
		case domain.CategoryResilient:
			counts.Resilient++
		default:
			counts.Unclassified++
		}
	}

	writeJSON(w, stdhttp.StatusOK, map[string]any{
		"total_blocks": len(blocks),
		"counts":       counts,
		"blocks":       blocks,
	})
}

// HandleListPolicies handles GET /api/v1/policies.
func (h *AdminHandler) HandleListPolicies(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	policies, err := h.policies.ListPolicies(r.Context())
	if err != nil {
		h.logger.Error("failed to list policies", slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to list policies")
		return
	}
	if policies == nil {
		policies = []domain.ChaosPolicy{}
	}

	writeJSON(w, stdhttp.StatusOK, map[string]any{
		"policies": policies,
	})
}

// HandleUpsertPolicy handles PUT /api/v1/policies.
func (h *AdminHandler) HandleUpsertPolicy(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	var policy domain.ChaosPolicy
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&policy); err != nil {
		writeJSONError(w, stdhttp.StatusBadRequest, "invalid JSON body")
		return
	}

	if err := h.policies.UpsertPolicy(r.Context(), policy); err != nil {
		if errors.Is(err, domain.ErrInvalidInput) {
			writeJSONError(w, stdhttp.StatusBadRequest, err.Error())
			return
		}
		h.logger.Error("failed to upsert policy", slog.String("policy_id", policy.PolicyID), slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to save policy")
		return
	}

	writeJSON(w, stdhttp.StatusOK, policy)
}

// HandleDeletePolicy handles DELETE /api/v1/policies/{policy_id}.
func (h *AdminHandler) HandleDeletePolicy(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	policyID := r.PathValue("policy_id")
	if err := h.policies.DeletePolicy(r.Context(), policyID); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeJSONError(w, stdhttp.StatusNotFound, "policy not found")
			return
		}
		if errors.Is(err, domain.ErrInvalidInput) {
			writeJSONError(w, stdhttp.StatusBadRequest, err.Error())
			return
		}
		h.logger.Error("failed to delete policy", slog.String("policy_id", policyID), slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to delete policy")
		return
	}

	writeJSON(w, stdhttp.StatusOK, map[string]any{
		"deleted": policyID,
	})
}

// HandleResetExperiments handles POST /api/v1/experiments/reset.
func (h *AdminHandler) HandleResetExperiments(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	all := strings.EqualFold(r.URL.Query().Get("all"), "true")

	var preserved []domain.ChaosPolicy
	if !all {
		policies, err := h.policies.ListPolicies(r.Context())
		if err != nil {
			h.logger.Error("failed to list policies before reset", slog.Any("error", err))
			writeJSONError(w, stdhttp.StatusInternalServerError, "failed to reset experiments")
			return
		}
		preserved = policies
	}

	if err := h.store.Reset(r.Context()); err != nil {
		h.logger.Error("failed to reset store", slog.Any("error", err))
		writeJSONError(w, stdhttp.StatusInternalServerError, "failed to reset experiments")
		return
	}

	if all {
		policies, err := h.policies.ListPolicies(r.Context())
		if err != nil {
			h.logger.Error("failed to list policies for reset", slog.Any("error", err))
			writeJSONError(w, stdhttp.StatusInternalServerError, "failed to reset experiments")
			return
		}
		for _, p := range policies {
			if err := h.policies.DeletePolicy(r.Context(), p.PolicyID); err != nil && !errors.Is(err, domain.ErrNotFound) {
				h.logger.Error("failed to delete policy during reset", slog.String("policy_id", p.PolicyID), slog.Any("error", err))
				writeJSONError(w, stdhttp.StatusInternalServerError, "failed to reset policies")
				return
			}
		}
	} else {
		for _, p := range preserved {
			if err := h.policies.UpsertPolicy(r.Context(), p); err != nil {
				h.logger.Error("failed to restore policy after reset", slog.String("policy_id", p.PolicyID), slog.Any("error", err))
				writeJSONError(w, stdhttp.StatusInternalServerError, "failed to restore policies after reset")
				return
			}
		}
	}

	writeJSON(w, stdhttp.StatusOK, map[string]any{
		"reset":              true,
		"policies_preserved": !all,
	})
}
