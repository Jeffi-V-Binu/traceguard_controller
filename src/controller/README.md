# TraceGuard Go Backend Controller

The **TraceGuard Controller** (`src/controller/`) is the central Go backend ("Chaos Brain & Telemetry Receiver") built using **Ports and Adapters (Hexagonal) Architecture**. It runs standalone with zero external database dependencies and exposes clean, non-conflicting boundaries for all other TraceGuard modules.

---

## 1. End-to-End Request Flow

```text
Node.js App (TraceGuard.trap)
   │
   │  POST /api/v1/trap/evaluate  (or gRPC EvaluateTrap on :9091)
   ▼
internal/transport/{http,grpc} ──► internal/chaos/engine.go
                                      │  1. Auto-register block (lazy)
                                      │  2. Check kill-switch, policy, cooldown, mode
                                      │  3. Save ChaosEvent + publish "trap.evaluated"
                                      ▼
                            { inject: true, injection_id, fault }
                                      │
Node.js App throws fault & handles it in catch (e)
   │
   │  OTLP traces & logs (:4317 gRPC / :4318 HTTP)
   ▼
internal/telemetry/{otlp_http,otlp_grpc}.go
   │  Decode protobuf / JSON / gzip
   ▼
internal/telemetry/normalizer.go ──► internal/telemetry/correlator.go
                                      │  Match via trace_id (or traceguard.* attrs)
                                      │  Buffer until settle grace / correlation_window
                                      ▼
                            internal/analyst/default_classifier.go
                            (Teammate 3 plugs in here via domain.BlockClassifier)
                                      │
                                      ▼
                   StateStore  +  GET /api/v1/reports  +  GET /metrics (Prometheus)
```

---

## 2. Folder & File Guide

```text
src/controller/
├── go.mod / go.sum                # Go 1.26 module (yaml.v3, prometheus, otlp, grpc)
├── Makefile                       # build, run, test, lint, proto, docker-build, clean
├── Dockerfile                     # Multi-stage static build (distroless non-root runtime)
├── api/
│   ├── openapi/controller.yaml    # OpenAPI 3.0.3 HTTP API contract
│   └── proto/trap.proto           # Optional gRPC TrapService definition
├── cmd/controller/main.go         # Composition root, listener startup, graceful shutdown
├── configs/controller.example.yaml# Example YAML configuration matching built-in defaults
├── internal/
│   ├── domain/                    # Stdlib-only shared models, port interfaces, errors
│   │   ├── errors.go              # ErrNotFound, ErrInvalidInput, ErrConflict, ErrStoreFull
│   │   ├── models.go              # TrapContext, InjectionDecision, ChaosEvent, TraceBundle, etc.
│   │   └── ports.go               # ChaosDecider, BlockClassifier, StateStore, EventBus, etc.
│   ├── config/config.go           # Defaults → YAML → TRACEGUARD_* env vars + validation
│   ├── observability/logger.go    # Structured log/slog logger (json/text, component helper)
│   ├── store/memory.go            # Thread-safe in-memory store (FIFO cap, TTL cleanup, deep copies)
│   ├── events/bus.go              # Non-blocking buffered in-process pub/sub bus
│   ├── chaos/
│   │   ├── registry.go            # Upfront & lazy block registration preserving counters
│   │   ├── policy.go              # Policy precedence & built-in/custom fault presets
│   │   └── engine.go              # Low-latency trap decision engine
│   ├── analyst/
│   │   ├── default_classifier.go  # Baseline 5-category classifier (swappable by Teammate 3)
│   │   └── README.md              # Teammate 3 onboarding guide & TraceBundle fixtures
│   ├── metrics/prometheus.go      # Dedicated Prometheus registry & /metrics handler
│   ├── telemetry/
│   │   ├── normalizer.go          # OTLP → NormalizedSpan/Log (modern & legacy HTTP semconv)
│   │   ├── correlator.go          # Async trace-chaos correlation & worker pool
│   │   ├── otlp_http.go           # :4318 /v1/traces & /v1/logs (protobuf, JSON, gzip)
│   │   └── otlp_grpc.go           # :4317 OTLP/gRPC TraceService & LogsService
│   └── transport/
│       ├── http/
│       │   ├── server.go          # ServeMux + Recoverer, RequestID, AccessLogger, CORS
│       │   ├── health_handler.go  # GET /healthz, GET /readyz
│       │   ├── trap_handler.go    # POST /api/v1/trap/evaluate, POST /api/v1/blocks/register
│       │   └── admin_handler.go   # Blocks, reports, policies, experiment reset
│       └── grpc/trap_server.go    # Optional :9091 gRPC TrapServer (traceguard-json codec)
└── tests/
    ├── mocks/mocks.go             # Shared thread-safe mocks for domain ports
    └── integration/e2e_test.go    # Full A–Z in-process E2E test suite
```

**Architecture rule:** `internal/domain` imports only the Go standard library. Sibling `internal/*` packages communicate only through `internal/domain` interfaces wired in `cmd/controller/main.go`.

---

## 3. Ports & Endpoints

| Port | Protocol | Endpoint | Purpose |
| --- | --- | --- | --- |
| `:8080` | HTTP | `POST /api/v1/trap/evaluate` | Hot-path fault-injection decision (supports `traceparent` header or JSON `trace_id`/`span_id`) |
| `:8080` | HTTP | `POST /api/v1/blocks/register` | Optional upfront batch block registration from CLI |
| `:8080` | HTTP | `GET /api/v1/blocks` | List blocks (filters: `?service=`, `?category=`) |
| `:8080` | HTTP | `GET /api/v1/blocks/{block_id}` | Block details & classification history |
| `:8080` | HTTP | `GET /api/v1/reports` | Aggregated counts per category + block list |
| `:8080` | HTTP | `GET /api/v1/policies` | List active chaos policies |
| `:8080` | HTTP | `PUT /api/v1/policies` | Create or update a chaos policy |
| `:8080` | HTTP | `DELETE /api/v1/policies/{policy_id}` | Delete a chaos policy |
| `:8080` | HTTP | `POST /api/v1/experiments/reset` | Clear events/classifications (`?all=true` also clears policies) |
| `:8080` | HTTP | `GET /healthz` | Liveness probe (`200 {"status":"ok"}`) |
| `:8080` | HTTP | `GET /readyz` | Readiness probe (`200` ready / `503` draining) |
| `:8080` | HTTP | `GET /metrics` | Prometheus metrics scrape endpoint |
| `:4317` | gRPC | OTLP `TraceService` / `LogsService` | Standard OTLP/gRPC telemetry ingestion |
| `:4318` | HTTP | `POST /v1/traces`, `POST /v1/logs` | Standard OTLP/HTTP ingestion (protobuf, JSON, gzip) |
| `:9091` | gRPC | `TrapService` (`EvaluateTrap`, `RegisterBlocks`) | Optional gRPC trap server (`traceguard-json` codec) |

---

## 4. Prometheus Metrics (`GET /metrics`)

| Metric | Type | Labels |
| --- | --- | --- |
| `traceguard_trap_evaluations_total` | Counter | `service`, `block_id`, `injected` |
| `traceguard_chaos_injections_total` | Counter | `service`, `block_id`, `fault_type` |
| `traceguard_trap_decision_duration_seconds` | Histogram | `injected` |
| `traceguard_otlp_received_total` | Counter | `signal` (`traces` / `logs`) |
| `traceguard_block_classifications_total` | Counter | `service`, `block_id`, `category` |
| `traceguard_block_risk_status` | Gauge | `service`, `block_id`, `file_path`, `category` (old category resets to `0` on transition) |

---

## 5. Configuration

Precedence (highest → lowest): **Environment Variables (`TRACEGUARD_*`) → YAML file (`--config` / `TRACEGUARD_CONFIG`) → Built-in Defaults**.

The controller starts cleanly with **no YAML file**. Key defaults (full list in [configs/controller.example.yaml](./configs/controller.example.yaml)):

| Env Var | Default | Description |
| --- | --- | --- |
| `TRACEGUARD_SERVER_ADDR` | `:8080` | HTTP API, `/metrics`, `/healthz`, `/readyz` |
| `TRACEGUARD_TRAP_GRPC_ENABLED` / `_ADDR` | `true` / `:9091` | Optional gRPC Trap server |
| `TRACEGUARD_OTLP_GRPC_ENABLED` / `_ADDR` | `true` / `:4317` | OTLP/gRPC receiver |
| `TRACEGUARD_OTLP_HTTP_ENABLED` / `_ADDR` | `true` / `:4318` | OTLP/HTTP receiver |
| `TRACEGUARD_CHAOS_ENABLED` | `true` | Global chaos kill-switch |
| `TRACEGUARD_CHAOS_DEFAULT_MODE` | `probabilistic` | `disabled`, `always`, `probabilistic`, `targeted`, `once_per_block` |
| `TRACEGUARD_CHAOS_DEFAULT_PROBABILITY` | `0.25` | Injection probability `[0.0, 1.0]` |
| `TRACEGUARD_CHAOS_DEFAULT_FAULT_TYPE` | `GENERIC_ERROR` | Built-ins: `GENERIC_ERROR`, `DB_TIMEOUT`, `NETWORK_ERROR`, `NULL_REFERENCE`, or custom string |
| `TRACEGUARD_CHAOS_COOLDOWN` | `2s` | Min interval between injections on the same block |
| `TRACEGUARD_TELEMETRY_CORRELATION_WINDOW` | `5s` | Max wait to correlate spans & logs for a trace |
| `TRACEGUARD_STORE_EVENT_TTL` / `_MAX_EVENTS` | `1h` / `50000` | In-memory event retention & FIFO cap |
| `TRACEGUARD_LOG_LEVEL` / `_FORMAT` | `info` / `json` | `debug`/`info`/`warn`/`error` & `json`/`text` |

**Policy precedence:** `(block_id + service_name)` → `(block_id)` → `(service_name)` → global defaults.

---

## 6. Running, Testing & Building

```bash
cd src/controller

# Run locally with defaults
go run ./cmd/controller

# Run with an explicit YAML config
go run ./cmd/controller --config configs/controller.example.yaml

# Vet, build, and run all unit + E2E tests with the race detector
go vet ./...
go build -o bin/traceguard-controller ./cmd/controller
go test -v -race -count=1 ./...

# Build Docker image (requires Docker)
make docker-build
```

**Windows note for `-race`:** On this dev machine, a 64-bit MinGW-w64 GCC was placed at `C:\winlibs64\bin\x86_64-w64-mingw32-gcc.exe` (space-free path, separate from the 32-bit `C:\MinGW`). Set `$env:CC = "C:\winlibs64\bin\x86_64-w64-mingw32-gcc.exe"` and prepend `C:\Program Files\Go\bin;C:\winlibs64\bin;` to `$env:Path` before running `go test -race`.

---

## 7. Teammate Integration Notes

- **Teammate 1 (`traceguard-cli` / Node.js):** Use `POST /api/v1/trap/evaluate` (set a short client timeout like 50–100ms and fail-open as `{ "inject": false }`). Block IDs can be any non-empty string, and pre-registration is optional. For gRPC, `trap_server.go` currently uses a `traceguard-json` codec because `protoc` was unavailable on this machine; run `make proto` once `protoc` is installed if protobuf wire stubs are needed.
- **Teammate 3 (Telemetry Analyst):** Implement `domain.BlockClassifier` in `internal/analyst/` (see [internal/analyst/README.md](./internal/analyst/README.md)). Custom thresholds can be passed via `analyst.params` in YAML without editing `internal/config/config.go`.
- **Teammate 4 (DevOps & UI):** Run `make docker-build` on a host with Docker (Docker is not installed on this dev machine, so the `Dockerfile` was statically verified only). Expose ports `8080`, `4317`, `4318`, and `9091`, configure healthchecks on `/healthz` and `/readyz`, and scrape `:8080/metrics` from Prometheus.
