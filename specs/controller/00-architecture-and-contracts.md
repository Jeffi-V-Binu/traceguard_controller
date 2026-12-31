# Controller Architecture & Integration Contracts

> **Reference:** [00-project-overview.md](../00-project-overview.md)  
> **Owner:** Controller Engine (Go-lang Engineer)  
> **Target Location:** `src/controller/`

## 1. Purpose & Design Philosophy

The **TraceGuard Controller** is the central Go backend ("Chaos Brain & Telemetry Receiver") responsible for:
1. Deciding **when and what fault to inject** when instrumented Node.js `try-catch` traps (`TraceGuard.trap(...)`) call in.
2. Ingesting **OpenTelemetry (OTLP)** traces and logs from the target Node.js application.
3. Correlating OTel telemetry with fault-injection events and passing clean, normalized bundles to the **Telemetry Analyst** module.
4. Publishing **resilience metrics** to Prometheus and exposing a lightweight HTTP control/report API for the CLI and Grafana.

To avoid blocking or restricting teammates' modules, the controller follows **Ports and Adapters (Hexagonal) Architecture** using standard Go project layout:
- **Zero hard coupling** to Teammate 1's AST naming or transport preference (HTTP/JSON and gRPC both supported; lazy & upfront registration both supported).
- **Zero hard coupling** to Teammate 3's classification algorithm (isolated behind a Go interface in `internal/analyst/`).
- **Zero external database dependencies** by default (thread-safe in-memory store with TTL/ring-buffer eviction so Teammate 4's `docker-compose.yml` remains minimal).

---

## 2. Folder & File Layout (`src/controller/`)

```text
src/controller/
├── go.mod
├── go.sum
├── Makefile
├── Dockerfile
├── api/
│   ├── openapi/
│   │   └── controller.yaml         # HTTP REST/Trap API spec
│   └── proto/
│       └── trap.proto              # Optional gRPC Trap service definition
├── cmd/
│   └── controller/
│       └── main.go                 # Composition root & graceful shutdown
├── configs/
│   └── controller.example.yaml     # Default/example configuration
├── internal/
│   ├── analyst/                    # [Teammate 3 Boundary] Classification plugin
│   │   ├── default_classifier.go   # Baseline 4-category classifier (swappable)
│   │   └── README.md               # Integration guide for Telemetry Analyst
│   ├── chaos/                      # Chaos decision engine & block registry
│   │   ├── engine.go
│   │   ├── policy.go
│   │   └── registry.go
│   ├── config/                     # YAML + env var configuration loader
│   │   └── config.go
│   ├── domain/                     # Pure Go models, ports (interfaces), errors
│   │   ├── errors.go
│   │   ├── models.go
│   │   └── ports.go
│   ├── events/                     # Async non-blocking in-process event bus
│   │   └── bus.go
│   ├── metrics/                    # Prometheus metrics exporter
│   │   └── prometheus.go
│   ├── observability/              # Structured logger (log/slog)
│   │   └── logger.go
│   ├── store/                      # Thread-safe in-memory state store
│   │   └── memory.go
│   ├── telemetry/                  # OTLP receivers, normalizer, correlator
│   │   ├── correlator.go
│   │   ├── normalizer.go
│   │   ├── otlp_grpc.go
│   │   └── otlp_http.go
│   └── transport/
│       ├── grpc/                   # gRPC Trap server
│       │   └── trap_server.go
│       └── http/                   # HTTP Trap, Admin, Health & Metrics server
│           ├── admin_handler.go
│           ├── health_handler.go
│           ├── server.go
│           └── trap_handler.go
└── tests/
    ├── integration/                # End-to-end controller + OTLP + trap tests
    └── mocks/                      # Interface mocks for isolated unit testing
```

---

## 3. Dependency Rules (Preventing Circular Imports & Conflicts)

```text
cmd/controller ──► wires all concrete implementations
       │
       ├──► internal/transport/{http,grpc} ──► internal/domain (ports)
       ├──► internal/telemetry             ──► internal/domain (ports)
       ├──► internal/chaos                 ──► internal/domain (ports)
       ├──► internal/analyst               ──► internal/domain (models & ports)
       ├──► internal/store                 ──► internal/domain (models & ports)
       ├──► internal/metrics               ──► internal/domain (models & events)
       └──► internal/events                ──► internal/domain (models)
```

**Strict Rule:** No `internal/*` package imports another sibling `internal/*` implementation package directly except through `internal/domain` interfaces (wired in `cmd/controller/main.go`). This guarantees that Teammate 3 can edit `internal/analyst/` without ever breaking or touching `chaos`, `telemetry`, or `transport`.

---

## 4. Non-Conflicting Integration Contracts Across the Team

### 4.1 Teammate 1 — Code Transformer (`traceguard-cli` / Node.js)
- **Trap Hot Path:** `POST /api/v1/trap/evaluate` (HTTP/JSON) or `TrapService.Evaluate` (gRPC).
- **Fail-Open Guarantee:** Controller responds in `< 5ms` (in-memory decision). Clients are encouraged to set a short timeout (e.g., 50–100ms) and treat unreachable/timeout as `{ "inject": false }`.
- **Flexible Block IDs:** Accepts any non-empty string for `block_id` (e.g., `"block_1"`, `"orderService.ts:45"`). Does **not** require pre-registration; unknown blocks are auto-registered on first trap call.
- **Flexible Fault Catalog:** Returns generic fault fields (`fault_type`, `error_message`, `error_code`, `delay_ms`, `metadata`) so the Node.js trap runtime decides how to instantiate/throw JS `Error` subclasses.

### 4.2 Teammate 3 — Telemetry Analyst (Go Module inside Backend)
- **Single Extension Point:** Implements `domain.BlockClassifier` inside `internal/analyst/`.
- **Rich, Unfiltered Telemetry:** The `telemetry.Correlator` attaches correlated spans, child spans, exception events, and logs into a `domain.TraceBundle` **without pre-filtering** fields Teammate 3 might want to inspect (e.g., span attributes, resource attributes, log severity, log body, HTTP status codes, duration).
- **Non-Restrictive Output:** `ClassificationResult` supports the 4 core categories (`silent`, `observable`, `debuggable`, `resilient`), plus `unclassified`/`pending`, a human-readable `reason`, `confidence`, and extensible `evidence` map.
- **Optional Event Subscription:** If Teammate 3 needs raw spans or trap events before trace completion, they can subscribe to `domain.EventBus` topics (`trap.evaluated`, `otlp.span.received`, `trace.correlated`).

### 4.3 Teammate 4 — DevOps & UI (Docker Compose, Prometheus, Grafana, Demo App)
- **Standard Ports (all configurable via env vars):**
  - `8080`: HTTP API (Trap API, Admin/Report API, `/healthz`, `/readyz`, `/metrics`)
  - `4317`: OTLP/gRPC Receiver (standard OpenTelemetry SDK default)
  - `4318`: OTLP/HTTP Receiver (standard OpenTelemetry SDK default)
  - `9091`: Optional gRPC Trap Server
- **Prometheus Ready:** `GET /metrics` exposes standard Prometheus text format for scraping.
- **Container Ready:** Non-root minimal Docker image, `/healthz` and `/readyz` probes for `docker-compose` `depends_on: condition: service_healthy`.

---

## 5. Spec Index for All Controller Folders & Files

| File | Scope |
| --- | --- |
| [01-cmd-entrypoint.md](./01-cmd-entrypoint.md) | `cmd/controller/main.go` |
| [02-config.md](./02-config.md) | `internal/config/config.go`, `configs/controller.example.yaml` |
| [03-domain-and-contracts.md](./03-domain-and-contracts.md) | `internal/domain/{models,ports,errors}.go` |
| [04-chaos-engine.md](./04-chaos-engine.md) | `internal/chaos/{engine,policy,registry}.go` |
| [05-transport-api.md](./05-transport-api.md) | `internal/transport/{http,grpc}/*`, `api/*` |
| [06-telemetry-receiver.md](./06-telemetry-receiver.md) | `internal/telemetry/*` |
| [07-analyst-integration.md](./07-analyst-integration.md) | `internal/analyst/*` (Teammate 3 integration) |
| [08-store-and-events.md](./08-store-and-events.md) | `internal/store/memory.go`, `internal/events/bus.go` |
| [09-observability-metrics.md](./09-observability-metrics.md) | `internal/metrics/prometheus.go`, `internal/observability/logger.go` |
| [10-testing-and-deployment.md](./10-testing-and-deployment.md) | `Dockerfile`, `Makefile`, `tests/*` |
