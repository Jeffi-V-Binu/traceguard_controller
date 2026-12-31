# Configuration Specification (`internal/config/` & `configs/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/config/config.go`
> - `src/controller/configs/controller.example.yaml`

---

## 1. Configuration Precedence

1. **Built-in Defaults** (works out of the box with zero config file—ideal for `traceguard init` / local dev).
2. **YAML Config File** (optional; path via `--config` CLI flag or `TRACEGUARD_CONFIG` env var).
3. **Environment Variables** (prefix `TRACEGUARD_`, overrides YAML & defaults for Docker Compose compatibility).

---

## 2. Config Schema (`internal/config/config.go`)

```go
type Config struct {
    Server    ServerConfig    `yaml:"server"`
    TrapGRPC  GRPCConfig      `yaml:"trap_grpc"`
    OTLP      OTLPConfig      `yaml:"otlp"`
    Chaos     ChaosConfig     `yaml:"chaos"`
    Telemetry TelemetryConfig `yaml:"telemetry"`
    Analyst   AnalystConfig   `yaml:"analyst"`
    Store     StoreConfig     `yaml:"store"`
    Logging   LoggingConfig   `yaml:"logging"`
}
```

### Field Details & Defaults

| Section | Field | Default | Env Var | Purpose |
| --- | --- | --- | --- | --- |
| `server` | `addr` | `:8080` | `TRACEGUARD_SERVER_ADDR` | HTTP API, `/metrics`, `/healthz` |
| `server` | `read_timeout` | `5s` | `TRACEGUARD_SERVER_READ_TIMEOUT` | HTTP read timeout |
| `server` | `write_timeout` | `10s` | `TRACEGUARD_SERVER_WRITE_TIMEOUT` | HTTP write timeout |
| `server` | `shutdown_timeout` | `10s` | `TRACEGUARD_SERVER_SHUTDOWN_TIMEOUT` | Graceful drain timeout |
| `trap_grpc` | `enabled` | `true` | `TRACEGUARD_TRAP_GRPC_ENABLED` | Enable optional gRPC trap server |
| `trap_grpc` | `addr` | `:9091` | `TRACEGUARD_TRAP_GRPC_ADDR` | gRPC trap listen address |
| `otlp.grpc` | `enabled` | `true` | `TRACEGUARD_OTLP_GRPC_ENABLED` | Enable OTLP gRPC receiver |
| `otlp.grpc` | `addr` | `:4317` | `TRACEGUARD_OTLP_GRPC_ADDR` | Standard OTLP gRPC port |
| `otlp.http` | `enabled` | `true` | `TRACEGUARD_OTLP_HTTP_ENABLED` | Enable OTLP HTTP receiver |
| `otlp.http` | `addr` | `:4318` | `TRACEGUARD_OTLP_HTTP_ADDR` | Standard OTLP HTTP port |
| `chaos` | `enabled` | `true` | `TRACEGUARD_CHAOS_ENABLED` | Global chaos kill-switch |
| `chaos` | `default_mode` | `probabilistic` | `TRACEGUARD_CHAOS_DEFAULT_MODE` | `disabled`, `always`, `probabilistic`, `targeted`, `once_per_block` |
| `chaos` | `default_probability` | `0.25` | `TRACEGUARD_CHAOS_DEFAULT_PROBABILITY` | Injection probability `[0.0, 1.0]` |
| `chaos` | `default_fault_type` | `GENERIC_ERROR` | `TRACEGUARD_CHAOS_DEFAULT_FAULT_TYPE` | Default fault identifier |
| `chaos` | `cooldown` | `2s` | `TRACEGUARD_CHAOS_COOLDOWN` | Min interval between injections on same block |
| `telemetry` | `correlation_window` | `5s` | `TRACEGUARD_TELEMETRY_CORRELATION_WINDOW` | Max wait to correlate spans & logs for a trace |
| `telemetry` | `max_pending_traces` | `10000` | `TRACEGUARD_TELEMETRY_MAX_PENDING_TRACES` | Bound memory for incomplete traces |
| `analyst` | `mode` | `default` | `TRACEGUARD_ANALYST_MODE` | Allows Teammate 3 to toggle modes/strategies |
| `store` | `event_ttl` | `1h` | `TRACEGUARD_STORE_EVENT_TTL` | Retention for chaos events in memory |
| `store` | `max_events` | `50000` | `TRACEGUARD_STORE_MAX_EVENTS` | Ring buffer cap |
| `logging` | `level` | `info` | `TRACEGUARD_LOG_LEVEL` | `debug`, `info`, `warn`, `error` |
| `logging` | `format` | `json` | `TRACEGUARD_LOG_FORMAT` | `json` or `text` |

---

## 3. Validation Rules (`Load()`)

- `default_probability` must be between `0.0` and `1.0`.
- `default_mode` must be one of the supported modes.
- Listen addresses must be non-empty when their listener is enabled; enabled listeners must not share the exact same port.
- Return descriptive validation errors before starting any network listener.

---

## 4. Non-Conflict Guarantees

- Teammate 4 can run the controller in `docker-compose.yml` using **only environment variables**, without mounting a YAML file.
- Teammate 1 (`traceguard init`) can generate an optional `controller.yaml` or rely purely on defaults.
- `AnalystConfig` can include a `Params map[string]any` (`yaml:"params"`) so Teammate 3 can add custom analyst tuning parameters without modifying `config.go` struct definitions.
