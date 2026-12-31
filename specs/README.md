# Specifications

Store product requirements, functional specs, and technical design documents here.

## Suggested Structure

- `00-project-overview.md` — Problem statement, scope, personas, and non-goals
- `01-architecture.md` — High-level system architecture and component boundaries
- `02-data-model.md` — Core entities, schemas, and storage contracts
- `03-api-spec.md` — Endpoints, events, or CLI interfaces
- `features/` — Individual feature specifications

## Index

| Spec | Status | Notes |
| --- | --- | --- |
| [00-project-overview.md](./00-project-overview.md) | Active | Main TraceGuard project overview, stack, and team roles |
| [controller/00-architecture-and-contracts.md](./controller/00-architecture-and-contracts.md) | Draft | Master Go Controller architecture & cross-team integration contracts |
| [controller/01-cmd-entrypoint.md](./controller/01-cmd-entrypoint.md) | Draft | `cmd/controller/main.go` composition root & lifecycle |
| [controller/02-config.md](./controller/02-config.md) | Draft | `internal/config/` & `configs/controller.example.yaml` |
| [controller/03-domain-and-contracts.md](./controller/03-domain-and-contracts.md) | Draft | `internal/domain/` models, ports & errors |
| [controller/04-chaos-engine.md](./controller/04-chaos-engine.md) | Draft | `internal/chaos/` decision engine, policies & registry |
| [controller/05-transport-api.md](./controller/05-transport-api.md) | Draft | `internal/transport/` HTTP/gRPC APIs & `api/` contracts |
| [controller/06-telemetry-receiver.md](./controller/06-telemetry-receiver.md) | Draft | `internal/telemetry/` OTLP receivers, normalizer & correlator |
| [controller/07-analyst-integration.md](./controller/07-analyst-integration.md) | Draft | `internal/analyst/` zero-conflict boundary for Telemetry Analyst |
| [controller/08-store-and-events.md](./controller/08-store-and-events.md) | Draft | `internal/store/` & `internal/events/` in-memory store & event bus |
| [controller/09-observability-metrics.md](./controller/09-observability-metrics.md) | Draft | `internal/metrics/` & `internal/observability/` Prometheus & logging |
| [controller/10-testing-and-deployment.md](./controller/10-testing-and-deployment.md) | Draft | `Dockerfile`, `Makefile`, unit & integration test specs |
