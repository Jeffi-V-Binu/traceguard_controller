# OpenTelemetry Receiver, Normalizer & Correlator (`internal/telemetry/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/telemetry/otlp_http.go`
> - `src/controller/internal/telemetry/otlp_grpc.go`
> - `src/controller/internal/telemetry/normalizer.go`
> - `src/controller/internal/telemetry/correlator.go`

---

## 1. OTLP Ingestion (`otlp_http.go` & `otlp_grpc.go`)

Uses official OpenTelemetry Protocol (`go.opentelemetry.io/proto/otlp/collector/...`) so **any standard OpenTelemetry SDK** (`@opentelemetry/sdk-node`, `@opentelemetry/exporter-trace-otlp-http`, `@opentelemetry/exporter-trace-otlp-grpc`, or an external OTel Collector) works out of the box with zero custom SDK forks.

### `otlp_http.go` (Default `:4318`)
- `POST /v1/traces`: Accepts `application/x-protobuf` (and `application/json` via `protojson`), decodes `ExportTraceServiceRequest`, passes to `normalizer.NormalizeTraces(...)`, calls `ingestor.IngestSpans(...)`, returns `ExportTraceServiceResponse` (`200 OK`).
- `POST /v1/logs`: Accepts `ExportLogsServiceRequest`, decodes logs, normalizes via `normalizer.NormalizeLogs(...)`, calls `ingestor.IngestLogs(...)`, returns `ExportLogsServiceResponse` (`200 OK`).
- Handles gzipped payloads (`Content-Encoding: gzip`) which Node.js OTLP exporters frequently send.

### `otlp_grpc.go` (Default `:4317`)
- Implements `coltracepb.TraceServiceServer` (`Export`) and `collogspb.LogsServiceServer` (`Export`).
- Delegates to the exact same `Normalizer` and `Correlator` pipeline as `otlp_http.go`.

---

## 2. Normalizer (`normalizer.go`)

Converts raw OTLP protobuf structs into clean, protocol-agnostic `domain.NormalizedSpan` and `domain.NormalizedLog` structs:
- Converts binary 16-byte `TraceID` and 8-byte `SpanID` to lowercase 32-char and 16-char hex strings (matching OTel & W3C standards).
- Extracts `service.name` from `Resource.Attributes`.
- Extracts `HTTPStatus` cleanly from either `http.response.status_code` (modern OTel semconv) OR `http.status_code` (legacy OTel semconv), so Node.js OTel package versions never break status extraction!
- Preserves **all** span attributes, span events (especially `"exception"` events with `exception.type`, `exception.message`, `exception.stacktrace`), and log attributes untouched so Teammate 3 has complete visibility.

---

## 3. Trace-Chaos Correlator (`correlator.go`)

### The Correlation Problem & Solution
When a fault is injected at `TraceGuard.trap("block_1")`, OTel spans and logs may arrive asynchronously (10ms–2000ms later, across separate `/v1/traces` and `/v1/logs` batches).

### Correlation Strategy (Multi-Signal, Non-Restrictive)
1. **Primary Match (`trace_id`):** Match `NormalizedSpan.TraceID` or `NormalizedLog.TraceID` against active `ChaosEvent.TraceID` in `StateStore`.
2. **Attribute Match (Backup):** If Teammate 1's trap attaches `traceguard.injection_id` or `traceguard.block_id` as an active OTel span attribute, extract and match directly even if `trace_id` wasn't sent in the `EvaluateTrap` call!
3. **Time-Window Buffer (`correlation_window`, default `5s`):**
   - When spans/logs arrive for a `TraceID` linked to an injected `ChaosEvent`, buffer them in a per-trace pending entry.
   - Flush and dispatch a `domain.TraceBundle` to `BlockClassifier.Classify(ctx, bundle)` when:
     - A root `SERVER` span completes AND a brief settle grace period (`~300ms`) passes for trailing logs/child spans, **OR**
     - The `correlation_window` timer expires.
   - If additional late logs/spans arrive for the same `TraceID` after an initial flush, optionally trigger a re-evaluation (debounced) so late-arriving logs can upgrade classification accuracy.

### Worker Pool
- Runs a bounded background worker pool so slow classification never blocks OTLP ingestion responses to the Node.js application.
- Emits `"otlp.span.received"` and `"trace.correlated"` events onto `EventBus` and updates `metrics.RecordOTLPIngestion(...)`.
