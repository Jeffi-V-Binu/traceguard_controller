# Testing, Build & Deployment Specification (`tests/`, `Makefile`, `Dockerfile`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/Makefile`
> - `src/controller/Dockerfile`
> - `src/controller/tests/mocks/`
> - `src/controller/tests/integration/`

---

## 1. Unit & Contract Testing Strategy

Every `internal/*` package contains co-located `*_test.go` unit tests using `internal/domain` mocks:
- `internal/chaos/*_test.go`: Policy precedence, cooldown enforcement, `once_per_block`, probabilistic bounds, lazy vs. upfront registration, concurrent `EvaluateTrap` race tests (`-race`).
- `internal/telemetry/*_test.go`: OTLP HTTP/gRPC protobuf & JSON decoding, gzip handling, `http.status_code` vs `http.response.status_code` extraction, correlation window expiry, late log arrival.
- `internal/analyst/*_test.go`: Dedicated test suite for Teammate 3 validating all 4 resilience categories (`silent`, `observable`, `debuggable`, `resilient`) + edge cases (missing `RootSpan`, empty logs, retry spans).
- `internal/store/*_test.go`: Ring buffer eviction, TTL cleanup, concurrent read/write safety (`go test -race`).
- `internal/transport/http/*_test.go`: `httptest` coverage for `/api/v1/trap/evaluate`, `/api/v1/blocks/register`, `/api/v1/reports`, `/healthz`, `/readyz`, `/metrics`.

---

## 2. Integration Tests (`src/controller/tests/integration/`)

Spins up the full Controller in-process (ephemeral ports `:0`) and simulates the complete A-to-Z workflow from [00-project-overview.md](../00-project-overview.md):
1. Target Node.js app (simulated client) calls `POST /api/v1/trap/evaluate` with `block_id: "block_1"` and active `trace_id`.
2. Controller responds `inject: true` with `injection_id` and `DB_TIMEOUT`.
3. Simulated OTel SDK sends OTLP/HTTP trace (`POST /v1/traces`) with HTTP 200 and no error log.
4. Correlator matches trace + `ChaosEvent`, invokes `BlockClassifier`, stores `ClassificationResult{ Category: "silent" }`.
5. Integration test polls `GET /api/v1/reports` and `GET /metrics` and asserts `silent` classification and `traceguard_block_risk_status{category="silent"} == 1`.

---

## 3. `src/controller/Makefile` Targets

- `make build` — Compiles `bin/traceguard-controller`
- `make run` — Runs `go run ./cmd/controller` locally
- `make test` — Runs `go test -race ./...`
- `make lint` — Runs `go vet ./...` (and `golangci-lint` if installed)
- `make docker-build` — Builds `traceguard-controller:local` image

---

## 4. `src/controller/Dockerfile` (Teammate 4 `docker-compose.yml` Compatible)

- **Multi-stage build:**
  - Builder stage: `golang:1.23-alpine` (or current Go LTS), `CGO_ENABLED=0`, static binary build.
  - Runtime stage: `gcr.io/distroless/static:nonroot` (or `alpine` with `wget`/`curl` if Teammate 4 wants HTTP healthcheck inside container—note: adding a tiny `--healthcheck` subcommand or flag to the binary itself works even in `distroless`!).
- **Exposed Ports:** `8080` (HTTP/Metrics), `4317` (OTLP gRPC), `4318` (OTLP HTTP), `9091` (Trap gRPC).
- **Zero required volume mounts:** Starts immediately with defaults or `TRACEGUARD_*` env vars.
