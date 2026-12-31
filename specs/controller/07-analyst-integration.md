# Telemetry Analyst Integration Boundary (`internal/analyst/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Primary Owner:** Teammate 3 (The Telemetry Analyst — Data/Logic Engineer)  
> **Files Covered:**
> - `src/controller/internal/analyst/default_classifier.go`
> - `src/controller/internal/analyst/README.md`

---

## 1. Purpose: Zero-Conflict Ownership for Teammate 3

Per [00-project-overview.md](../00-project-overview.md) (Section 4 & Section 7), the **Telemetry Analyst** works inside the Go backend to classify each `try-catch` block into one of four categories:
- 🔴 **`silent` (Critical Risk):** Error injected, trace returned HTTP 2xx (e.g. `200`), and no error was logged.
- 🟡 **`observable` (Medium Risk):** Error injected, trace returned HTTP 5xx (e.g. `500`), but no useful logs were recorded.
- 🟢 **`debuggable` (Low Risk):** Error injected, trace returned HTTP 5xx (e.g. `500`), and full error/stack trace was logged.
- 🔵 **`resilient` (Perfect):** Error injected, trace returned HTTP 2xx (e.g. `200`), and a fallback/retry mechanism saved the operation (e.g., error/fallback was logged or fallback span succeeded).

`internal/analyst/` is **Teammate 3's dedicated sandbox**. The rest of the Controller communicates with it **only** through `domain.BlockClassifier`.

---

## 2. Interface Contract (`domain.BlockClassifier`)

```go
type BlockClassifier interface {
    Classify(ctx context.Context, bundle TraceBundle) (ClassificationResult, error)
}
```

### Constructor Contract (Called in `cmd/controller/main.go`)
```go
func NewClassifier(
    cfg config.AnalystConfig,
    bus domain.EventBus,
    logger *slog.Logger,
) domain.BlockClassifier
```
Teammate 3 can add any helper files (`rules.go`, `heuristics.go`, `fallback_detector.go`, `scoring.go`) inside `internal/analyst/` and wire them inside `NewClassifier(...)` without touching `main.go` or any other package!

---

## 3. What `TraceBundle` Gives Teammate 3

Every call to `Classify` provides:
- `bundle.ChaosEvent`: `BlockID`, `InjectionID`, `Fault` (`FaultType`, `ErrorMessage`), `OccurredAt`.
- `bundle.RootSpan`: Convenience pointer to the entry `SERVER` span (may be `nil` for non-HTTP background jobs!).
- `bundle.Spans`: All normalized spans for the trace (child DB/HTTP/retry spans, span `Events` containing `"exception"` stack traces, span `StatusCode`).
- `bundle.Logs`: All OTel logs correlated to the trace (`SeverityText`, `SeverityNum`, `Body`, `Attributes`).

### Non-Restrictive Guarantees for Teammate 3
1. **Not restricted to HTTP-only:** Even if `RootSpan.HTTPStatus == 0` (e.g., CLI script, queue worker, gRPC service), Teammate 3 still receives full span `StatusCode` (`ERROR`/`OK`) and `Events` to classify gracefully.
2. **Custom Evidence Payload:** `ClassificationResult.Evidence` (`map[string]any`) allows Teammate 3 to attach arbitrary diagnostic metadata (matched log patterns, fallback span names, confidence breakdown) that is automatically preserved in `StateStore` and `/api/v1/reports`.
3. **Config Extension:** `cfg.Analyst.Params` passes any custom YAML/env thresholds (e.g., fallback keywords, minimum stacktrace length) straight to `NewClassifier`.
4. **Baseline Fallback (`default_classifier.go`):** Ships with a clean baseline implementation of the 4-category rule matrix so the Controller builds, runs, and demos end-to-end on Day 1—and can be iteratively enhanced or replaced by Teammate 3 without blocking anyone.

---

## 4. `internal/analyst/README.md` Contents

Documents for Teammate 3:
- How `Classify` is invoked by the Correlator.
- Example `TraceBundle` JSON payloads for each of the 4 categories.
- How to run `go test ./internal/analyst/...` with mock `TraceBundle` fixtures.
- How to surface custom evidence fields in `/api/v1/reports`.
