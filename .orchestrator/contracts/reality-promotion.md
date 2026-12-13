# CONTRACT: reality-promotion v1   status: FROZEN
- producer: WP1 (engine metrics), WP2 (Go API), WP3 (gate report), WP7 (drift)
- consumers: WP2, WP4, WP7, WP8
- shared paths: `contracts/openapi.yaml`, `web/src/app/core/api/generated/**`
- frozen: 2026-12-12 by orchestrator

## Interface

### 1. Reality-check metrics (engine -> worker -> API)
Added to `engine.metrics.Metrics.to_dict()` and the worker metric payload, and
stored on `backtest_stock_metrics`:

| field | type | definition |
|---|---|---|
| `gross_pnl` | number | sum of `Trade.gross_pnl` over closed trades (before statutory charges) |
| `total_charges` | number | sum of `Trade.charges` over closed trades |
| `charges_pct_of_gross` | number | `total_charges / abs(gross_pnl) * 100`; `null` when `gross_pnl == 0` |
| `capacity_notional` | number | median over trades of `max_fillable(entry_bar_volume, participation_cap_pct) * entry_price` |

Invariant: `gross_pnl - total_charges == net_pnl` within 0.01 INR. All money is
INR, 2 dp; ratios 4 dp.

### 2. API routes (additive; all require the existing dev-auth middleware)
- `GET /api/v1/backtests/{run_id}/reality-check`
  - 200: `{ "run_id": uuid, "symbols": [ { "symbol", "gross_pnl", "net_pnl", "total_charges", "charges_pct_of_gross", "capacity_notional" } ], "totals": { same fields }, "cost_config_version": string }`
  - 404 `not_found` when the run does not exist; 503 `service_unavailable` when the store is not configured.
- `POST /api/v1/backtests/{run_id}/sensitivity`
  - 202: `{ "run_id": uuid, "variants": [ { "slippage_ticks": 0|1|2, "run_id": uuid } ] }`
  - Creates three child runs reusing the parent run's strategy version, universe, timeframe and params, overriding `params.slippage_ticks`.
  - 409 `sensitivity_exists` if the parent already has variants; 404 when the parent does not exist.
- `GET /api/v1/backtests/{run_id}/sensitivity`
  - 200: `{ "run_id", "variants": [ { "slippage_ticks", "run_id", "status", "net_return_pct", "total_charges" } ] }`
  - `net_return_pct`/`total_charges` are `null` until the variant run finishes.
- `POST /api/v1/backtests/{run_id}/promotion`
  - Body: `{ "predictions_uri": "string", "model_version": "string" }` (`predictions_uri` required).
  - 200: the stored report (schema below), including `passed: false` (a failed gate is a valid result, not an HTTP error).
  - 422 `promotion_input_missing` when `predictions_uri` is empty or unreadable; 503 `service_unavailable` when the Python command is not configured.
  - Runs `python -m ml.promotion --predictions <uri> --model-version <v> --output <tmp>` in the engine working dir (same subprocess pattern as `mltrain`), reads the JSON, persists it.
- `GET /api/v1/backtests/{run_id}/promotion`
  - 200: the stored report; 404 `not_found` when it has not been evaluated.

### 3. Promotion report
Exactly `engine.ml.gate.GateResult.to_dict()` plus provenance:

```json
{
  "passed": false,
  "reasons": ["ace..."] ,
  "ece": 0.0, "dsr": 0.0, "pbo": 0.0, "mintrl": null,
  "observations": 0, "trades": 0,
  "gated_mean_return": 0.0, "ungated_mean_return": 0.0,
  "model_version": "string", "evaluated_at": "RFC3339", "dataset_hash": "string"
}
```
`reasons` uses the existing machine-readable strings from `gate.py`
(`ece_above_threshold`, `insufficient_trades`,
`deflated_sharpe_below_threshold`, `pbo_above_threshold`, `mintrl_not_met`,
`gated_expectancy_not_better`). A missing/empty predictions artifact is an
error, never a pass.

### 4. Paper drift and live eligibility (deployment detail, additive)
Added to `GET /api/v1/paper-trading/deployments/{id}`:

```json
{
  "promotion": { "passed": false, "reasons": [], "model_version": "", "evaluated_at": "" },
  "drift": {
    "window_days": 14, "trades_compared": 0,
    "median_fill_drift_ticks": null, "p95_fill_drift_ticks": null,
    "threshold_ticks": 1.0, "passed": false, "reasons": ["insufficient_history"]
  },
  "live_eligible": false,
  "live_block_reasons": ["promotion_not_passed"]
}
```
Rules: `drift.passed` requires `window_days >= 14` and `trades_compared >= 20`
and `median_fill_drift_ticks <= threshold_ticks`. `live_eligible` requires
`promotion.passed && drift.passed`. Ties go against promotion (fail closed).
"Live" here means eligibility only; no broker/order-routing code is added.

### 5. Persistence
- `backtest_stock_metrics` (+ migration 0025): `gross_pnl DOUBLE PRECISION NOT NULL DEFAULT 0`, `total_charges ... DEFAULT 0`, `charges_pct_of_gross ... DEFAULT 0`, `capacity_notional ... DEFAULT 0`.
- `backtest_promotions` (migration 0025): `backtest_run_id UUID PRIMARY KEY REFERENCES backtest_runs(id) ON DELETE CASCADE`, `report_json JSONB NOT NULL`, `passed BOOLEAN NOT NULL`, `evaluated_at TIMESTAMPTZ NOT NULL`.
- `paper_deployments` (migration 0026): `backtest_run_id UUID NULL REFERENCES backtest_runs(id) ON DELETE SET NULL`, `drift_report_json JSONB NULL`.
- Migration down scripts must drop exactly what up added; no data loss on re-up.

## Errors and edge cases
- Additive JSON only: older web builds must keep working; new fields are nullable/zero-defaulted.
- `charges_pct_of_gross` is `null` for zero gross PnL, never `Infinity`.
- Sensitivity variants inherit the parent's user and are fanned out with the existing orchestrator; no partial variant blocks the parent.
- Promotion/drift never returns `passed: true` on empty input, fewer than the configured minimum observations/trades, or a missing artifact.
- Blob/report reads are user-scoped exactly like the existing backtest endpoints.

## Change rule
Only the Orchestrator edits this file. A change bumps the version and issues a
CHANGE directive to every consumer (WP2, WP4, WP7, WP8).
