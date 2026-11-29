# ADR 0020: Redis Streams (Default Queue) vs gRPC EngineService

## Status
Accepted

## Context
Running backtests across hundreds of stocks synchronously inside an HTTP handler will time out. Strategy Street needs an asynchronous, fault-tolerant job transport between the Go API (`api/internal/queue`) and the Python worker pool (`engine/worker`), with live progress streaming, cooperative cancellation, retries, and dead-letter handling.

## Decisions

### 1. Default Transport: Redis 7 Streams (`jobs:backtest`)
We choose **Redis Streams consumer groups** (`XADD`, `XREADGROUP`, `XACK`, `XAUTOCLAIM`) as the **default** production transport for asynchronous backtest fan-out:
- **Durability & Crash Recovery:** Pending entries remain in the consumer group PEL until acknowledged; if a Python worker is `SIGKILL`ed mid-job, another worker reclaims and completes the job via `XAUTOCLAIM` after `claim_timeout_ms`.
- **Idempotency:** Completed job outcomes are cached in `jobs:result:<job_id>` (TTL 24h), so duplicate deliveries return the cached result without recomputing.
- **Retries & DLQ:** Transient failures retry up to 3 attempts; poisoned jobs are moved to `jobs:dead` with the error message and attempt count preserved.
- **Cooperative Cancellation:** Go writes `cancel:<run_id>` with a TTL; workers poll it via `cancel_check` every N bars and acknowledge cleanly.
- **Throttled Monotonic Progress:** Workers emit `jobs:progress:<run_id>` (capped with `MAXLEN ~ 1000` and throttled to `<= 1 update/sec` per run, plus immediate terminal events). Go enforces monotonic `stocks_done` / `percent` before fanning out to WebSocket clients.

### 2. Alternative Transport: gRPC `EngineService` (`contracts/jobs.proto`)
We also implement `EngineService` (`RunBacktest(stream BacktestJob) returns (stream BacktestEvent)` and `Health`):
- Useful for direct, low-latency interactive single-stock runs or deployments that prefer direct Go-to-Python streaming without Redis Streams.
- Shares the exact same `WarmJobExecutor`, `ArtifactStore`, and `WorkerStatsTracker` as the Redis Streams consumer.

### 3. Artifact Storage (`ArtifactStore`)
- Large `trades`, `equity`, and `drawdown` JSON blobs are written to `ArtifactStore` (`LocalArtifactStore` by default; S3-compatible pluggable interface) and referenced by `trades_uri` in `JobResult` so Redis hashes and gRPC messages stay small.

## Consequences

### Positive
- Zero HTTP timeouts on multi-hundred-stock backtests.
- Crash-safe (`XAUTOCLAIM`) with exactly-once result semantics via `jobs:result:<job_id>`.
- Preloaded `pandas`/`numpy` in `WarmJobExecutor` keeps per-job overhead well under 200 ms.

### Negative / Trade-offs
- Operating both Redis Streams and gRPC adds a second transport surface; Redis Streams is the primary path for multi-stock runs (SS-022), while gRPC serves direct streaming and health checks.
