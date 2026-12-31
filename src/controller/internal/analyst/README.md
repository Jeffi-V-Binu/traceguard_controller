# Telemetry Analyst (`internal/analyst/`)

This package is the dedicated sandbox for **Teammate 3 (The Telemetry Analyst)**.
The rest of the TraceGuard Go Controller interacts with it **only** through the `domain.BlockClassifier` interface:

```go
type BlockClassifier interface {
    Classify(ctx context.Context, bundle TraceBundle) (ClassificationResult, error)
}
```

## Entry Point

`cmd/controller/main.go` calls:

```go
analyst.NewClassifier(cfg.Analyst, bus, baseLogger)
```

You can add helper files (e.g., `rules.go`, `heuristics.go`, `scoring.go`) inside `internal/analyst/` and wire them inside `NewClassifier` without modifying any other package.

> **Boundary rule:** Do **not** import `internal/chaos`, `internal/telemetry`, `internal/store`, or `internal/transport`.

## Resilience Categories

| Category | Meaning |
| --- | --- |
| `silent` | HTTP 2xx (or non-error span) + no error log, no stack trace, no fallback evidence |
| `observable` | HTTP 5xx (or span `ERROR`) + no error log or stack trace |
| `debuggable` | HTTP 5xx (or span `ERROR`) + error log and/or stack trace recorded |
| `resilient` | HTTP 2xx (or non-error span) + fallback or retry evidence |
| `unclassified` | Insufficient telemetry (both `Spans` and `Logs` empty) |

## Configuration Overrides (`analyst.params`)

The baseline `DefaultClassifier` supports optional overrides in YAML under `analyst.params`:

```yaml
analyst:
  mode: default
  params:
    min_stack_length: 16
    error_severity_min: 17
    fallback_keywords:
      - fallback
      - retry
      - cache
      - degraded
```

## Example `TraceBundle` Fixtures

### `silent`
```json
{
  "chaos_event": { "block_id": "block_1", "service_name": "ticket-api", "injection_id": "inj_1", "injected": true },
  "root_span": { "name": "POST /book", "kind": "SERVER", "status_code": "OK", "http_status": 200 },
  "spans": [{ "name": "POST /book", "kind": "SERVER", "status_code": "OK", "http_status": 200 }],
  "logs": []
}
```

### `observable`
```json
{
  "chaos_event": { "block_id": "block_2", "service_name": "ticket-api", "injection_id": "inj_2", "injected": true },
  "root_span": { "name": "POST /book", "kind": "SERVER", "status_code": "ERROR", "http_status": 500 },
  "spans": [{ "name": "POST /book", "kind": "SERVER", "status_code": "ERROR", "http_status": 500 }],
  "logs": []
}
```

### `debuggable`
```json
{
  "chaos_event": { "block_id": "block_3", "service_name": "ticket-api", "injection_id": "inj_3", "injected": true },
  "root_span": { "name": "POST /book", "kind": "SERVER", "status_code": "ERROR", "http_status": 500 },
  "spans": [{ "name": "POST /book", "kind": "SERVER", "status_code": "ERROR", "http_status": 500 }],
  "logs": [{ "severity_text": "ERROR", "severity_number": 17, "body": "DB_TIMEOUT at repo.js:42\n    at bookSeat (service.js:18)" }]
}
```

### `resilient`
```json
{
  "chaos_event": { "block_id": "block_4", "service_name": "ticket-api", "injection_id": "inj_4", "injected": true },
  "root_span": { "name": "POST /book", "kind": "SERVER", "status_code": "OK", "http_status": 200 },
  "spans": [
    { "name": "POST /book", "kind": "SERVER", "status_code": "OK", "http_status": 200 },
    { "name": "fallback_cache_read", "kind": "INTERNAL", "status_code": "OK" }
  ],
  "logs": [{ "severity_text": "WARN", "severity_number": 13, "body": "Using fallback cache after DB timeout" }]
}
```

## Custom Evidence & Reports

Any key/value pairs placed in `ClassificationResult.Evidence` (`map[string]any`) are automatically persisted by `StateStore` and surfaced in `GET /api/v1/reports` and `GET /api/v1/blocks/{block_id}`.

## Running Tests

```powershell
cd src/controller
go test -v -race ./internal/analyst/...
```
