# TraceGuard

**OpenTelemetry-Driven Chaos Engineering for Exception Validation**

TraceGuard automatically and safely injects faults into a Node.js application's `try-catch` blocks, traces how the application reacts using OpenTelemetry, classifies each block's resilience risk, and exposes real-time metrics for Prometheus and Grafana.

> **Current Status:** The modular **Go Backend Controller** (`src/controller/`) is complete and verified across all 9 vertical slices (`S1`–`S9`). See [IMPLEMENTATION_LEDGER.md](./IMPLEMENTATION_LEDGER.md) for full verification details.

---

## Resilience Classification Categories

| Category | Risk | Behavior |
| --- | --- | --- |
| **Silent** | Critical | Error injected, request returned HTTP 2xx, no error logged (swallowed error). |
| **Observable** | Medium | Error injected, request returned HTTP 5xx, no useful error logs or stack trace. |
| **Debuggable** | Low | Error injected, request returned HTTP 5xx, full error/stack trace logged. |
| **Resilient** | Safe | Error injected, request returned HTTP 2xx because a fallback or retry saved it. |

---

## Tech Stack

- **Target Application:** Node.js / TypeScript / JavaScript
- **Chaos Injector (CLI):** Node.js CLI with Babel AST transformation (`traceguard-cli` — Teammate 1)
- **Chaos Brain & Telemetry Receiver:** Go `1.26` (`src/controller/` — **complete & verified**)
- **Observability:** OpenTelemetry (OTLP HTTP & gRPC), Prometheus, Grafana
- **Deployment:** Docker & Docker Compose (Teammate 4)

---

## Team Division & Integration Points

1. **Code Transformer (Node.js/AST):** Calls `POST /api/v1/trap/evaluate` (and optional `POST /api/v1/blocks/register`) documented in [controller.yaml](./src/controller/api/openapi/controller.yaml), or gRPC [trap.proto](./src/controller/api/proto/trap.proto).
2. **Controller Engine (Go Backend — `src/controller/`):** Complete. Decides when to inject faults, ingests OTLP traces & logs, correlates chaos events with telemetry, invokes the pluggable `BlockClassifier`, and exports Prometheus metrics. See [src/controller/README.md](./src/controller/README.md).
3. **Telemetry Analyst (Data/Logic):** Extends or replaces classification logic inside [internal/analyst/](./src/controller/internal/analyst/README.md) (`domain.BlockClassifier`) with zero edits required to HTTP, gRPC, OTLP, or Chaos packages.
4. **DevOps & UI:** Builds the container image via [Dockerfile](./src/controller/Dockerfile), wires ports `8080`, `4317`, `4318`, and `9091` in `docker-compose.yml`, scrapes `GET /metrics`, and builds Grafana dashboards + demo app.

---

## Repository Structure

```text
traceguard/
├── README.md                  # Project overview (this file)
├── IMPLEMENTATION_LEDGER.md   # Vertical-slice tracker & verification sign-offs (S1–S9)
├── AGENTS.md                  # Workspace rules for Implementer & Tester agents
├── docs/                      # Architecture notes and ADRs
├── specs/
│   ├── 00-project-overview.md # Master project overview
│   └── controller/            # Detailed specs (00–10) for the Go Controller
└── src/
    └── controller/            # Modular Go Backend Controller (see src/controller/README.md)
```

---

## Quick Start (Go Backend Controller)

```bash
cd src/controller
go run ./cmd/controller
```

Run tests with race detection:

```bash
cd src/controller
go vet ./...
go test -v -race -count=1 ./...
```

For full documentation on endpoints, ports, configuration, Prometheus metrics, and architecture, read [src/controller/README.md](./src/controller/README.md).

---

## Key Documents

- [Project Overview Spec](./specs/00-project-overview.md)
- [Controller Architecture & Contracts](./specs/controller/00-architecture-and-contracts.md)
- [Controller Technical Guide](./src/controller/README.md)
- [Implementation & Verification Ledger](./IMPLEMENTATION_LEDGER.md)
- [Analyst Integration Guide](./src/controller/internal/analyst/README.md)
- [HTTP OpenAPI Contract](./src/controller/api/openapi/controller.yaml)
