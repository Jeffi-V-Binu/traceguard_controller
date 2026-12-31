# Observability, Prometheus Metrics & Logging (`internal/metrics/` & `internal/observability/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/metrics/prometheus.go`
> - `src/controller/internal/observability/logger.go`

---

## 1. Prometheus Metrics (`internal/metrics/prometheus.go`)

Implements `domain.MetricsRecorder` using `github.com/prometheus/client_golang/prometheus`. Designed directly for **Teammate 4's Prometheus & Grafana dashboards**.

### Exported Metrics

| Metric Name | Type | Labels | Purpose |
| --- | --- | --- | --- |
| `traceguard_trap_evaluations_total` | Counter | `service`, `block_id`, `injected` | Total trap hits (`true`/`false`) |
| `traceguard_chaos_injections_total` | Counter | `service`, `block_id`, `fault_type` | Faults injected by type |
| `traceguard_trap_decision_duration_seconds` | Histogram | `injected` | Hot-path latency SLA monitoring |
| `traceguard_otlp_received_total` | Counter | `signal` (`traces` / `logs`) | Incoming OTel telemetry volume |
| `traceguard_block_classifications_total` | Counter | `service`, `block_id`, `category` | Classification events over time |
| `traceguard_block_risk_status` | Gauge | `service`, `block_id`, `file_path`, `category` | Current active state (`1` for latest category, `0` for others) — powers Grafana Risk Matrix / Status Table |

### Grafana Compatibility Notes (Teammate 4)
- `traceguard_block_risk_status` resets old category labels for a `(service, block_id)` pair whenever a block's classification changes, preventing stale `1` values from showing two active categories simultaneously in Grafana.
- Uses a dedicated `prometheus.Registry` (plus standard Go runtime & process collectors) so unit tests never panic with duplicate metric registration errors.

---

## 2. Structured Logger (`internal/observability/logger.go`)

- Built on Go standard library `log/slog`.
- Supports `json` (default for Docker/production) and `text` (human-friendly for local `go run`).
- Supports dynamic level (`debug`, `info`, `warn`, `error`) from `config.LoggingConfig`.
- Attaches consistent field keys: `component`, `block_id`, `injection_id`, `trace_id`, `service_name`.
