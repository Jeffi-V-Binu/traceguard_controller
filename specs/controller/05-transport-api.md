# Transport Layer & API Contracts (`internal/transport/` & `api/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/transport/http/server.go`
> - `src/controller/internal/transport/http/trap_handler.go`
> - `src/controller/internal/transport/http/admin_handler.go`
> - `src/controller/internal/transport/http/health_handler.go`
> - `src/controller/internal/transport/grpc/trap_server.go`
> - `src/controller/api/openapi/controller.yaml`
> - `src/controller/api/proto/trap.proto`

---

## 1. HTTP Server (`internal/transport/http/server.go`)

- Uses Go 1.22+ standard `net/http` `ServeMux` (method + path routing) or lightweight router (`chi`) with zero magic.
- Middleware chain:
  1. `Recoverer` (catches panics, logs stack trace, returns `500` or safe fail-open on trap path)
  2. `RequestID` (propagates `X-Request-ID`)
  3. `AccessLogger` (debug-level on `/api/v1/trap/evaluate` to avoid flooding logs under load; info-level on admin routes)
  4. `CORS` (permissive for local Grafana/UI development)

---

## 2. Trap Endpoints (`trap_handler.go`) — Teammate 1 Integration

### `POST /api/v1/trap/evaluate`
Hot path called by `await TraceGuard.trap("block_1")` in the instrumented Node.js app.

**Request JSON:**
```json
{
  "block_id": "block_1",
  "service_name": "ticket-booking-api",
  "file_path": "src/routes/booking.js",
  "line_number": 42,
  "function_name": "reserveSeat",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "span_id": "00f067aa0ba902b7",
  "metadata": {
    "env": "local"
  }
}
```
*Note: Only `block_id` is strictly required. `service_name` defaults to `"unknown-service"` if omitted. `trace_id` / `span_id` are optional (also read from standard `traceparent` W3C HTTP header if provided!).*

**Response JSON (`200 OK`):**
```json
{
  "inject": true,
  "injection_id": "inj_01J9X7K2M4...",
  "fault": {
    "fault_type": "DB_TIMEOUT",
    "error_message": "Simulated database timeout by TraceGuard",
    "error_code": "ETIMEDOUT",
    "delay_ms": 150
  },
  "reason": "policy_match"
}
```
*When not injecting:*
```json
{
  "inject": false,
  "reason": "cooldown"
}
```

### `POST /api/v1/blocks/register` (Optional)
Allows `traceguard-cli` to register all statically discovered `try-catch` blocks at startup.

**Request JSON:**
```json
{
  "service_name": "ticket-booking-api",
  "blocks": [
    {
      "block_id": "block_1",
      "file_path": "src/routes/booking.js",
      "line_number": 42,
      "function_name": "reserveSeat"
    }
  ]
}
```
**Response (`200 OK`):** `{ "registered": 1 }`

---

## 3. Admin & Reporting Endpoints (`admin_handler.go`) — CLI & Teammate 4 UI

- `GET /api/v1/blocks` — List all registered/discovered blocks with hit counts, injection counts, and latest classification. Supports optional `?service=...` and `?category=...` filters.
- `GET /api/v1/blocks/{block_id}` — Detailed history and classifications for a single block.
- `GET /api/v1/reports` — Aggregated summary (`total_blocks`, counts per category: `silent`, `observable`, `debuggable`, `resilient`, `unclassified`, plus block list) for CLI `traceguard report` or Grafana JSON datasource.
- `GET /api/v1/policies` — List active chaos policies.
- `PUT /api/v1/policies` — Create/update a chaos policy (e.g., force-inject `"block_1"` with `"DB_TIMEOUT"`).
- `DELETE /api/v1/policies/{policy_id}` — Remove a policy.
- `POST /api/v1/experiments/reset` — Clear in-memory events/classifications for a fresh test run (keeps policies or optionally resets all via `?all=true`).

---

## 4. Health & Metrics Endpoints (`health_handler.go`)

- `GET /healthz` — Returns `200 OK` `{ "status": "ok" }` as long as process is alive.
- `GET /readyz` — Returns `200 OK` `{ "status": "ready" }` after all servers bind; returns `503 Service Unavailable` during shutdown drain.
- `GET /metrics` — Delegates to `promhttp.Handler()` for Prometheus scraping.

---

## 5. Optional gRPC Trap Service (`internal/transport/grpc/trap_server.go` & `api/proto/trap.proto`)

Provides exact parity with `POST /api/v1/trap/evaluate` and `POST /api/v1/blocks/register` for Teammate 1 if they prefer gRPC over HTTP/JSON:
```proto
service TrapService {
  rpc EvaluateTrap(EvaluateTrapRequest) returns (EvaluateTrapResponse);
  rpc RegisterBlocks(RegisterBlocksRequest) returns (RegisterBlocksResponse);
}
```
Calls the exact same `domain.ChaosDecider` and `domain.TrapRegistry` interfaces—zero duplicated business logic.

---

## 6. Non-Conflict Guarantees

- Supports **both** W3C `traceparent` header extraction and explicit `trace_id`/`span_id` JSON fields so Teammate 1's Node.js trap doesn't have to manually parse OTel internals if `@opentelemetry/api` propagates headers automatically.
- `controller.yaml` (OpenAPI 3.0) serves as the shared contract document between Go Controller, CLI, and Demo App.
