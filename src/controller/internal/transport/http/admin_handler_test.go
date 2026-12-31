package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/traceguard/controller/internal/chaos"
	"github.com/traceguard/controller/internal/config"
	"github.com/traceguard/controller/internal/domain"
	"github.com/traceguard/controller/internal/events"
	"github.com/traceguard/controller/internal/store"
	httptransport "github.com/traceguard/controller/internal/transport/http"
)

func newTestAdminServer(defaultMode string) (*httptest.Server, *store.MemoryStore, domain.TrapRegistry, domain.PolicyManager) {
	st := store.NewMemoryStore(context.Background(), config.StoreConfig{MaxEvents: 100})
	reg := chaos.NewRegistry(st)
	cfg := config.ChaosConfig{
		Enabled:          true,
		DefaultMode:      defaultMode,
		DefaultFaultType: "DB_TIMEOUT",
	}
	pm := chaos.NewPolicyManager(st, cfg)
	bus := events.NewBus(32)
	eng := chaos.NewEngine(reg, pm, st, bus, nil, cfg, nil)

	trapHandler := httptransport.NewTrapHandler(eng, reg, nil)
	adminHandler := httptransport.NewAdminHandler(st, reg, pm, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/trap/evaluate", trapHandler.HandleEvaluate)
	mux.HandleFunc("POST /api/v1/blocks/register", trapHandler.HandleRegisterBlocks)
	mux.HandleFunc("GET /api/v1/blocks", adminHandler.HandleListBlocks)
	mux.HandleFunc("GET /api/v1/blocks/{block_id}", adminHandler.HandleGetBlock)
	mux.HandleFunc("GET /api/v1/reports", adminHandler.HandleGetReports)
	mux.HandleFunc("GET /api/v1/policies", adminHandler.HandleListPolicies)
	mux.HandleFunc("PUT /api/v1/policies", adminHandler.HandleUpsertPolicy)
	mux.HandleFunc("DELETE /api/v1/policies/{policy_id}", adminHandler.HandleDeletePolicy)
	mux.HandleFunc("POST /api/v1/experiments/reset", adminHandler.HandleResetExperiments)

	return httptest.NewServer(mux), st, reg, pm
}

func TestAdminHandler_ListAndGetBlocks(t *testing.T) {
	ts, st, reg, _ := newTestAdminServer("always")
	defer ts.Close()
	ctx := context.Background()

	// 1. Empty list returns [] not null
	resp, err := http.Get(ts.URL + "/api/v1/blocks")
	if err != nil {
		t.Fatalf("GET /api/v1/blocks failed: %v", err)
	}
	var listRes struct {
		Blocks []domain.RegisteredBlock `json:"blocks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&listRes); err != nil {
		t.Fatalf("decode empty blocks failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || listRes.Blocks == nil || len(listRes.Blocks) != 0 {
		t.Fatalf("expected empty non-nil blocks slice, got status=%d blocks=%v", resp.StatusCode, listRes.Blocks)
	}

	// Seed blocks with different services and categories
	for _, b := range []domain.RegisteredBlock{
		{BlockID: "b1", ServiceName: "orders", FilePath: "orders.go", LineNumber: 10},
		{BlockID: "b2", ServiceName: "orders", FilePath: "orders.go", LineNumber: 20},
		{BlockID: "b3", ServiceName: "payments", FilePath: "pay.go", LineNumber: 30},
	} {
		_ = reg.RegisterBlock(ctx, b)
	}
	_ = st.SaveClassification(ctx, domain.ClassificationResult{
		BlockID: "b1", ServiceName: "orders", Category: domain.CategorySilent, ClassifiedAt: time.Now(),
	})
	_ = st.SaveClassification(ctx, domain.ClassificationResult{
		BlockID: "b2", ServiceName: "orders", Category: domain.CategoryResilient, ClassifiedAt: time.Now(),
	})
	// b3 remains unclassified

	// 2. Filter by ?service=orders
	resp, err = http.Get(ts.URL + "/api/v1/blocks?service=orders")
	if err != nil {
		t.Fatalf("GET /api/v1/blocks?service=orders failed: %v", err)
	}
	listRes.Blocks = nil
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	resp.Body.Close()
	if len(listRes.Blocks) != 2 {
		t.Fatalf("expected 2 orders blocks, got %d", len(listRes.Blocks))
	}

	// 3. Filter by ?category=unclassified
	resp, err = http.Get(ts.URL + "/api/v1/blocks?category=unclassified")
	if err != nil {
		t.Fatalf("GET /api/v1/blocks?category=unclassified failed: %v", err)
	}
	listRes.Blocks = nil
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	resp.Body.Close()
	if len(listRes.Blocks) != 1 || listRes.Blocks[0].BlockID != "b3" {
		t.Fatalf("expected 1 unclassified block b3, got %+v", listRes.Blocks)
	}

	// 4. Combined ?service=orders&category=silent
	resp, err = http.Get(ts.URL + "/api/v1/blocks?service=orders&category=silent")
	if err != nil {
		t.Fatalf("GET /api/v1/blocks?service=orders&category=silent failed: %v", err)
	}
	listRes.Blocks = nil
	_ = json.NewDecoder(resp.Body).Decode(&listRes)
	resp.Body.Close()
	if len(listRes.Blocks) != 1 || listRes.Blocks[0].BlockID != "b1" {
		t.Fatalf("expected 1 block b1, got %+v", listRes.Blocks)
	}

	// 5. GET /api/v1/blocks/{block_id} found with classification history
	resp, err = http.Get(ts.URL + "/api/v1/blocks/b1")
	if err != nil {
		t.Fatalf("GET /api/v1/blocks/b1 failed: %v", err)
	}
	var getRes struct {
		Block           domain.RegisteredBlock        `json:"block"`
		Classifications []domain.ClassificationResult `json:"classifications"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&getRes)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || getRes.Block.BlockID != "b1" || len(getRes.Classifications) != 1 {
		t.Fatalf("unexpected GET /api/v1/blocks/b1 response: status=%d res=%+v", resp.StatusCode, getRes)
	}

	// 6. GET /api/v1/blocks/{block_id} not found -> 404
	resp, err = http.Get(ts.URL + "/api/v1/blocks/does-not-exist")
	if err != nil {
		t.Fatalf("GET /api/v1/blocks/does-not-exist failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown block_id, got %d", resp.StatusCode)
	}
}

func TestAdminHandler_ReportsAggregation(t *testing.T) {
	ts, st, reg, _ := newTestAdminServer("always")
	defer ts.Close()
	ctx := context.Background()

	for _, b := range []domain.RegisteredBlock{
		{BlockID: "b1", ServiceName: "svc"},
		{BlockID: "b2", ServiceName: "svc"},
		{BlockID: "b3", ServiceName: "svc"},
		{BlockID: "b4", ServiceName: "svc"},
		{BlockID: "b5", ServiceName: "svc"},
		{BlockID: "b6", ServiceName: "svc"},
	} {
		_ = reg.RegisterBlock(ctx, b)
	}
	_ = st.SaveClassification(ctx, domain.ClassificationResult{BlockID: "b1", Category: domain.CategorySilent})
	_ = st.SaveClassification(ctx, domain.ClassificationResult{BlockID: "b2", Category: domain.CategoryObservable})
	_ = st.SaveClassification(ctx, domain.ClassificationResult{BlockID: "b3", Category: domain.CategoryDebuggable})
	_ = st.SaveClassification(ctx, domain.ClassificationResult{BlockID: "b4", Category: domain.CategoryResilient})
	_ = st.SaveClassification(ctx, domain.ClassificationResult{BlockID: "b5", Category: domain.CategorySilent})
	// b6 is unclassified

	resp, err := http.Get(ts.URL + "/api/v1/reports")
	if err != nil {
		t.Fatalf("GET /api/v1/reports failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	var report struct {
		TotalBlocks int                        `json:"total_blocks"`
		Counts      httptransport.ReportCounts `json:"counts"`
		Blocks      []domain.RegisteredBlock   `json:"blocks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		t.Fatalf("decode report failed: %v", err)
	}
	if report.TotalBlocks != 6 {
		t.Errorf("expected total_blocks=6, got %d", report.TotalBlocks)
	}
	if report.Counts.Silent != 2 || report.Counts.Observable != 1 || report.Counts.Debuggable != 1 || report.Counts.Resilient != 1 || report.Counts.Unclassified != 1 {
		t.Errorf("unexpected report counts: %+v", report.Counts)
	}
}

func TestAdminHandler_PoliciesLifecycleAndTrapEffect(t *testing.T) {
	// Default mode "never" -> trap/evaluate should not inject initially
	ts, _, _, _ := newTestAdminServer("never")
	defer ts.Close()

	// 1. Malformed JSON -> 400
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/policies", bytes.NewBufferString(`{bad json`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT malformed failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed JSON, got %d", resp.StatusCode)
	}

	// 2. Invalid policy (missing policy_id) -> 400
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/v1/policies", bytes.NewBufferString(`{"mode":"always"}`))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT invalid policy failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing policy_id, got %d", resp.StatusCode)
	}

	// 3. Upsert valid policy for block "b_pol" with mode "always"
	polBody := `{"policy_id":"pol-1","block_id":"b_pol","mode":"always","fault_type":"DB_TIMEOUT","probability":1.0,"enabled":true}`
	req, _ = http.NewRequest(http.MethodPut, ts.URL+"/api/v1/policies", bytes.NewBufferString(polBody))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT valid policy failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid PUT policy, got %d", resp.StatusCode)
	}

	// Verify GET /api/v1/policies lists it
	resp, err = http.Get(ts.URL + "/api/v1/policies")
	if err != nil {
		t.Fatalf("GET /api/v1/policies failed: %v", err)
	}
	var polList struct {
		Policies []domain.ChaosPolicy `json:"policies"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&polList)
	resp.Body.Close()
	if len(polList.Policies) != 1 || polList.Policies[0].PolicyID != "pol-1" {
		t.Fatalf("expected 1 policy pol-1, got %+v", polList.Policies)
	}

	// Verify POST /api/v1/trap/evaluate now injects for b_pol
	evalResp, err := http.Post(ts.URL+"/api/v1/trap/evaluate", "application/json", bytes.NewBufferString(`{"block_id":"b_pol"}`))
	if err != nil {
		t.Fatalf("POST trap/evaluate failed: %v", err)
	}
	var dec domain.InjectionDecision
	_ = json.NewDecoder(evalResp.Body).Decode(&dec)
	evalResp.Body.Close()
	if !dec.Inject {
		t.Fatalf("expected Inject=true after policy upsert, got false")
	}

	// 4. DELETE missing policy -> 404
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/policies/missing-id", nil)
	resp, err = http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE missing policy failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing policy, got %d", resp.StatusCode)
	}

	// 5. DELETE pol-1 -> 200 and restores fallback ("never")
	delReq, _ = http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/policies/pol-1", nil)
	resp, err = http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE pol-1 failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on DELETE pol-1, got %d", resp.StatusCode)
	}

	evalResp, err = http.Post(ts.URL+"/api/v1/trap/evaluate", "application/json", bytes.NewBufferString(`{"block_id":"b_pol"}`))
	if err != nil {
		t.Fatalf("POST trap/evaluate after delete failed: %v", err)
	}
	_ = json.NewDecoder(evalResp.Body).Decode(&dec)
	evalResp.Body.Close()
	if dec.Inject {
		t.Fatalf("expected Inject=false after policy delete (fallback to never), got true")
	}
}

func TestAdminHandler_ResetExperiments(t *testing.T) {
	ts, _, reg, pm := newTestAdminServer("always")
	defer ts.Close()
	ctx := context.Background()

	_ = reg.RegisterBlock(ctx, domain.RegisteredBlock{BlockID: "b1", ServiceName: "svc"})
	_ = pm.UpsertPolicy(ctx, domain.ChaosPolicy{
		PolicyID: "pol-keep", BlockID: "b1", Mode: "always", Enabled: true,
	})

	// 1. Default reset preserves policies, clears blocks
	resp, err := http.Post(ts.URL+"/api/v1/experiments/reset", "application/json", nil)
	if err != nil {
		t.Fatalf("POST reset failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on reset, got %d", resp.StatusCode)
	}

	blocks, _ := reg.ListBlocks(ctx)
	policies, _ := pm.ListPolicies(ctx)
	if len(blocks) != 0 {
		t.Fatalf("expected 0 blocks after reset, got %d", len(blocks))
	}
	if len(policies) != 1 {
		t.Fatalf("expected 1 preserved policy after default reset, got %d", len(policies))
	}

	// 2. ?all=true clears policies too
	resp, err = http.Post(ts.URL+"/api/v1/experiments/reset?all=true", "application/json", nil)
	if err != nil {
		t.Fatalf("POST reset?all=true failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on reset?all=true, got %d", resp.StatusCode)
	}
	policies, _ = pm.ListPolicies(ctx)
	if len(policies) != 0 {
		t.Fatalf("expected 0 policies after reset?all=true, got %d", len(policies))
	}
}

func TestOpenAPIContract_Sanity(t *testing.T) {
	specPath := filepath.Join("..", "..", "..", "api", "openapi", "controller.yaml")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("failed to read %s: %v", specPath, err)
	}
	content := string(data)
	if !strings.Contains(content, "openapi: 3.0.") {
		t.Errorf("expected openapi: 3.0.x in %s", specPath)
	}

	requiredPaths := []string{
		"/healthz:",
		"/readyz:",
		"/api/v1/trap/evaluate:",
		"/api/v1/blocks/register:",
		"/api/v1/blocks:",
		"/api/v1/blocks/{block_id}:",
		"/api/v1/reports:",
		"/api/v1/policies:",
		"/api/v1/policies/{policy_id}:",
		"/api/v1/experiments/reset:",
	}
	for _, p := range requiredPaths {
		if !strings.Contains(content, p) {
			t.Errorf("OpenAPI spec missing required path %q", p)
		}
	}
}
