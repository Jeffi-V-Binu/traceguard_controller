# Chaos Decision Engine, Policy Manager & Registry (`internal/chaos/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/chaos/engine.go`
> - `src/controller/internal/chaos/policy.go`
> - `src/controller/internal/chaos/registry.go`

---

## 1. `engine.go` — Chaos Decision Engine (`domain.ChaosDecider`)

### Responsibilities
Evaluates incoming `TrapContext` hits on the **critical low-latency path** and returns an `InjectionDecision`.

### `EvaluateTrap(ctx, trap)` Execution Flow
1. **Validate Input:** Require non-empty `trap.BlockID` (return `domain.ErrInvalidInput` if missing; transport layer translates this safely).
2. **Auto-Discovery / Registration:** Call `registry.EnsureRegistered(ctx, trap)` so Teammate 1 never has to pre-register blocks unless they want to.
3. **Global Kill-Switch Check:** If `cfg.Chaos.Enabled == false`, return `{ Inject: false, Reason: "chaos_disabled" }`.
4. **Resolve Policy:** Call `policyMgr.ResolvePolicy(ctx, trap.BlockID, trap.ServiceName)`.
5. **Evaluate Mode & Cooldown:**
   - `disabled`: Return `Inject: false, Reason: "policy_disabled"`.
   - Cooldown check: If `now - lastInjection[blockID] < policy.Cooldown`, return `Inject: false, Reason: "cooldown"`.
   - `once_per_block`: If `block.InjectCount > 0`, return `Inject: false, Reason: "already_injected"`.
   - `always`: Proceed to inject.
   - `probabilistic`: Draw from thread-safe PRNG (`rand/v2`); inject if `< policy.Probability`.
   - `targeted`: Inject only if `policy.BlockID == trap.BlockID` (useful for re-testing a specific block).
6. **Build Decision & Record Event:**
   - Generate unique `InjectionID` (UUIDv4 / ULID).
   - Construct `ChaosEvent` with `TraceID`, `SpanID`, `BlockID`, `Fault`, `OccurredAt`.
   - Persist `ChaosEvent` in `StateStore` and update block hit/inject counters.
   - Publish `"trap.evaluated"` on `EventBus` (non-blocking) and call `metrics.RecordTrapEvaluation(...)`.
   - Return `InjectionDecision{ Inject: true, InjectionID: id, Fault: &policy.Fault, Reason: "policy_match" }`.

### Latency & Safety Guarantees
- **Zero external I/O** on the hot path (pure in-memory reads/writes + non-blocking event publish).
- **Concurrency safe:** Cooldown map protected via mutex or `sync.Map` / atomic timestamps per `block_id`.
- **Fail-safe:** Any internal panic or unexpected error recovers safely at the transport boundary or returns `Inject: false` so the target Node.js app is never corrupted.

---

## 2. `policy.go` — Policy Manager (`domain.PolicyManager`)

### Precedence Order (`ResolvePolicy`)
When evaluating `(blockID, serviceName)`, resolve the most specific enabled policy:
1. Exact match: `policy.BlockID == blockID && policy.ServiceName == serviceName`
2. Block-only match: `policy.BlockID == blockID && policy.ServiceName == ""`
3. Service-only match: `policy.BlockID == "" && policy.ServiceName == serviceName`
4. Global fallback policy constructed from `cfg.Chaos` defaults (`default_mode`, `default_probability`, `default_fault_type`).

### Supported Built-in Fault Presets (Extensible)
- `GENERIC_ERROR` — Standard JS `Error("TraceGuard injected fault")`
- `DB_TIMEOUT` — Database timeout simulation (`ETIMEDOUT`)
- `NETWORK_ERROR` — Upstream connection failure (`ECONNREFUSED`)
- `NULL_REFERENCE` — Unexpected null/undefined payload error
- **Custom Faults:** Any string `fault_type` and `error_message` accepted via API/config without an allowlist restriction.

---

## 3. `registry.go` — Trap Registry (`domain.TrapRegistry`)

### Responsibilities
- Maintains the catalog of known `try-catch` blocks across instrumented services.
- Supports **two non-conflicting workflows**:
  1. **Upfront Registration:** Teammate 1's CLI parses AST and posts all discovered `try-catch` blocks to `/api/v1/blocks/register` before starting the app (so Grafana shows `100%` of discovered blocks, even unhit ones!).
  2. **Lazy Auto-Registration:** If CLI skips upfront registration, `EnsureRegistered` automatically creates a `RegisteredBlock` entry the first time `EvaluateTrap` sees a `block_id`.
- Merges metadata cleanly without overwriting `HitCount`, `InjectCount`, or `LatestClass` on re-registration.
