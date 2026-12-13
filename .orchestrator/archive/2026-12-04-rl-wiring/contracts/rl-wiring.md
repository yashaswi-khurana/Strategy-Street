# CONTRACT: rl-wiring v2   status: FROZEN
- producer: orchestrator   consumers: proto-go-engineer, rl-runtime-engineer, worker-rl-engineer
- shared paths: contracts/jobs.proto, engine/rl/runtime.py, engine/worker/executor.py

## Interface
1. **gRPC `BacktestJob` (`contracts/jobs.proto`)**:
   - Add `string strategy_id = 13;` to `message BacktestJob` (tag 12 is already `JobLimits limits`).
   - Go client (`api/internal/queue/grpc_client.go`) sets `StrategyId: job.StrategyID`.
   - Python gRPC server (`engine/worker/grpc_server.py` `_job_proto_to_dict`) sets `"strategy_id": job.strategy_id`.
2. **Locked `FileStrategyRLStore` & `RLRuntime` (`engine/rl/runtime.py`)**:
   - `FileStrategyRLStore` uses an advisory `fcntl.flock` lockfile (`<strategy_id>.json.lock`) around `load`, `save`, and a `locked_update(strategy_id, fn)` / `RLRuntime` atomic update helper so concurrent workers do not clobber each other's learned weights.
3. **Offline `HybridPolicy` via `model_version` (`engine/worker/executor.py`)**:
   - When `params["model_version"]` is non-empty, `WarmJobExecutor.execute` resolves the RL `TabularPolicy` from `ModelRegistry` (`RL_MODEL_REGISTRY_PATH` / `ML_REGISTRY_PATH` / default `artifacts/models/registry.json`), constructs `HybridPolicy(policy=..., strategy_weight=1.0 - rl_weight, rl_weight=rl_weight, model_version=...)` (defaulting `rl_weight` to `0.5` if `rl_weight == 0.0` when `model_version` is explicitly requested, or respecting `rl_weight` if > 0), and passes `hybrid_policy=...` to `run_backtest`.
   - When `model_version` is absent and `rl_weight > 0.0`, `RLRuntime` is used as before.
4. **RL Metadata Persistence (`engine/worker/executor.py`, `engine/worker/consumer.py`)**:
   - `ExecutedJob` includes `rl_meta: dict[str, Any] | None = None` (populated from `res.meta` keys `rl_runtime`, `rl_counts`, `hybrid_model_version`, `hybrid_counts`, `hybrid_weights` when present).
   - `trades.json` artifact includes `"rl_meta": rl_meta` when non-empty.
   - `build_metric_payload` remains compatible with the Go `/internal/runs/{run_id}/metrics` schema (does not break existing required fields).

## Errors and edge cases
- If `model_version` is specified in `params` but not found in the registry (or registry file is missing), fail the job cleanly with a descriptive error rather than silently ignoring `model_version`.
- If `rl_weight == 0.0` and `model_version` is empty, neither `RLRuntime` nor `HybridPolicy` is active.
- Lockfiles in `FileStrategyRLStore` must be cleaned or reused safely across processes without deadlocks.

## Change rule
Only the Orchestrator edits this file. A change bumps the version and issues a CHANGE directive to every consumer.
