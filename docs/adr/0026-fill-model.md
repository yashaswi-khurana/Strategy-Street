# ADR 0026: Deterministic Paper-Trading Fill Model & Stated Limitations

- **Status:** Accepted
- **Date:** 2026-11-29
- **Milestone:** 4 — Paper trading (SS-026)

## Context

Live paper trading must produce the same order fills, charges, and ledger outcomes as historical backtesting (SS-016) when fed identical closed bars. Floating-point accumulation drift, non-serialised concurrent wallet mutations, or unmodeled microstructure assumptions can break replay parity.

## Decision

### 1. Single-Writer Serialised Workers & Bar-Close Trigger

- Each `ACTIVE` deployment is owned by a single goroutine (`deploymentWorker`) reading `agg.BarClosed` events from a serialised FIFO queue. Parallelism is strictly **across** deployments, never within one.
- Evaluation is keyed by `(deployment_id, bucket_time)` and deduplicated via Redis `SETNX paper:done:<deployment_id>:<unix_ts>` **and** PostgreSQL `paper_bar_evaluations` `PRIMARY KEY (deployment_id, bucket_time)`.
- Decision logic uses only bar timestamps (`bar.BucketTime`), never `time.Now()`.
- Every state change appends an immutable `paper_ledger_events` row with monotonic `seq` and SHA-256 `event_hash`.

### 2. SS-016 Fixed-Point Cost & Slippage Mirror in Go

- Money, tick rounding, statutory charges (`brokerage`, `STT`, `exchange`, `SEBI`, `stamp`, `GST`), and participation caps are implemented in `internal/paper/costs` using `shopspring/decimal` (`ROUND_HALF_UP` to paise `0.01`) mirroring `engine/costs/` (`india.py`, `slippage.py`, `participation.py`) without per-bar gRPC overhead.

### 3. Order Types & Fill Rules

- **MARKET**: Fills immediately on the triggering bar at `bar.Close` plus adverse slippage (`BUY` pays up, `SELL` receives less), rounded to `tick_size`.
- **LIMIT**:
  - `BUY`: Fills when `bar.Low <= limit_price` at `min(bar.Open, limit_price)` + adverse slippage.
  - `SELL`: Fills when `bar.High >= limit_price` at `max(bar.Open, limit_price)` + adverse slippage.
- **SL / SL-M**:
  - `SELL` triggers when `bar.Low <= trigger_price`; `BUY` triggers when `bar.High >= trigger_price`.
  - If the bar gaps past `trigger_price` at `bar.Open`, it fills immediately at the worse of `trigger_price` and `bar.Open` + adverse slippage.
  - If crossed intraday, it transitions `PENDING → TRIGGERED` on that bar and fills on the next bar's `Open` at the worse of `trigger_price` and `nextBar.Open` + adverse slippage.
- **TIF**: `DAY` orders rest across bars; `IOC` orders expire if unfilled on the evaluated bar.

### 4. Stated Limitations

1. **No Partial Fills**: Quantity is capped by `floor(bar.Volume * participation_cap_pct)` (default `10%`) as a single all-or-nothing fill; if `max_fillable == 0`, the order is rejected (`insufficient_bar_volume`).
2. **No Queue Position**: Resting `LIMIT` orders fill deterministically whenever traded through (`low <= limit` / `high >= limit`) without modeling limit-order book queue priority.
3. **No Market Impact Beyond Configured Slippage**: Orders do not move subsequent market bars or order-book depth beyond the deployment's snapshotted `slippage_config_json`.
4. **1s Timeframe Evaluator Latency**: Python strategy evaluation runs with a `2s` timeout; on timeout, the bar is skipped (`EvaluationTimeout`) so subsequent bars are never stalled.
