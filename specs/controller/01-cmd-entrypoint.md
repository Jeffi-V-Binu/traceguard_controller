# Entrypoint & Lifecycle Specification (`cmd/controller/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Folder:** `src/controller/cmd/controller/`

## 1. Files Covered

- `cmd/controller/main.go`

---

## 2. Responsibilities of `cmd/controller/main.go`

`main.go` is strictly the **composition root** and **lifecycle manager**. It contains **no business logic**.

### Startup Sequence
1. **Load Configuration:** Call `config.Load()` (reads optional YAML path via `-config` flag or `TRACEGUARD_CONFIG` env var, then applies environment variable overrides).
2. **Initialize Logger:** Construct `observability.NewLogger(cfg.Logging)` (`log/slog`).
3. **Initialize Core Infrastructure:**
   - `store := store.NewMemoryStore(cfg.Store)`
   - `bus := events.NewBus(cfg.Events)`
   - `metrics := metrics.NewPrometheusRecorder()`
4. **Initialize Pluggable Analyst (Teammate 3 Hook):**
   - `classifier := analyst.NewClassifier(cfg.Analyst, bus, logger)`
   - Satisfies `domain.BlockClassifier`. Swapping Teammate 3's implementation only changes this constructor or code inside `internal/analyst/`.
5. **Initialize Domain Services:**
   - `registry := chaos.NewRegistry(store)`
   - `policyMgr := chaos.NewPolicyManager(store, cfg.Chaos)`
   - `chaosEngine := chaos.NewEngine(registry, policyMgr, store, bus, metrics, logger)`
   - `correlator := telemetry.NewCorrelator(store, classifier, bus, metrics, logger, cfg.Telemetry)`
   - `normalizer := telemetry.NewNormalizer()`
6. **Start Servers Concurrently (via `errgroup` or `sync.WaitGroup` + error channel):**
   - HTTP Server (`internal/transport/http`): Trap API, Admin API, `/healthz`, `/readyz`, `/metrics`.
   - OTLP/HTTP Receiver (`internal/telemetry/otlp_http.go`): `/v1/traces`, `/v1/logs` (unless `cfg.OTLP.HTTP.Enabled == false`).
   - OTLP/gRPC Receiver (`internal/telemetry/otlp_grpc.go`) (unless `cfg.OTLP.GRPC.Enabled == false`).
   - Optional gRPC Trap Server (`internal/transport/grpc`) (only if `cfg.TrapGRPC.Enabled == true`).
7. **Mark Readiness:** Once all listeners bind successfully, mark `/readyz` ready.
8. **Graceful Shutdown:**
   - Listen for `os.Interrupt` / `syscall.SIGTERM`.
   - Mark `/readyz` unready immediately so load balancers / Docker stop routing new requests.
   - Shut down servers with `cfg.Server.ShutdownTimeout` (default `10s`).
   - Flush pending `correlator` buffers and close `bus` cleanly before exiting `0` (or `1` on startup/fatal error).

---

## 3. Non-Conflict Guarantees

- If optional listeners (like `TrapGRPC`) are disabled in config, they are skipped without error.
- Port conflicts fail fast at startup with a clear log message identifying the conflicting address/port.
- Does not assume running inside Docker vs. directly on host OS (`localhost`).
