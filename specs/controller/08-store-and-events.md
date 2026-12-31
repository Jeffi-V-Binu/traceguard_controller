# State Store & In-Process Event Bus (`internal/store/` & `internal/events/`)

> **Parent Spec:** [00-architecture-and-contracts.md](./00-architecture-and-contracts.md)  
> **Files Covered:**
> - `src/controller/internal/store/memory.go`
> - `src/controller/internal/events/bus.go`

---

## 1. In-Memory State Store (`internal/store/memory.go`)

Implements `domain.StateStore` using pure Go concurrency primitives (`sync.RWMutex`), eliminating external database dependencies (PostgreSQL/Redis) from `docker-compose.yml`.

### Internal Structures & Bounds
- `blocks map[string]domain.RegisteredBlock` — Keyed by `block_id`.
- `eventsByID map[string]domain.ChaosEvent` — Keyed by `injection_id`, backed by a bounded FIFO ring/slice (`max_events`, default `50,000`) and TTL (`event_ttl`, default `1h`) so long-running demos never leak memory.
- `eventsByTrace map[string][]string` — Secondary index mapping `trace_id -> []injection_id` for O(1) OTLP correlation lookup.
- `classifications map[string][]domain.ClassificationResult` — Keyed by `block_id` (capped per block, e.g., latest 100 results) + updates `RegisteredBlock.LatestClass`.
- `policies map[string]domain.ChaosPolicy` — Keyed by `policy_id`.

### Concurrency & Isolation Rules
- All `Get*` / `List*` methods return **value copies** (or cloned slices/maps) so callers cannot accidentally mutate internal store state without holding the lock.
- Periodic background cleanup ticker (e.g., every `1m`, stopped on context cancellation) prunes expired `eventsByID` and stale `eventsByTrace` keys.
- Future-proof: Because callers only see `domain.StateStore`, swapping in SQLite/Redis/Postgres later requires zero changes in `chaos`, `telemetry`, `analyst`, or `transport`.

---

## 2. In-Process Event Bus (`internal/events/bus.go`)

Implements `domain.EventBus` as a lightweight, non-blocking pub/sub fan-out bus.

### Standard Topics
| Topic | Payload Type | Publisher | Typical Subscribers |
| --- | --- | --- | --- |
| `trap.evaluated` | `domain.ChaosEvent` | `chaos.Engine` | Logger / optional live stream |
| `otlp.span.received` | `[]domain.NormalizedSpan` | `telemetry.Correlator` | Optional analyst hooks |
| `trace.correlated` | `domain.TraceBundle` | `telemetry.Correlator` | Debug/audit hooks |
| `block.classified` | `domain.ClassificationResult` | `telemetry.Correlator` | `metrics`, future SSE/WebSocket live UI |

### Non-Blocking Guarantee
- `Publish(topic, payload)` uses `select { case ch <- payload: default: }` with buffered subscriber channels (e.g., buffer size `256`).
- A slow subscriber **never** stalls the Chaos Trap hot path or OTLP ingestion.
- `Close()` cleanly drains/closes channels during graceful shutdown.
