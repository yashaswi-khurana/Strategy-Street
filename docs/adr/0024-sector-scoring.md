# ADR 0024: Sector Composite Scoring, Normalisation & Minimum-Sample Rules

- **Status:** Accepted
- **Date:** 2026-11-29
- **Milestone:** 3 — Orchestration (SS-024)

## Context

Ranking sectors or strategies using a single raw average (e.g., mean return or mean Sharpe) is fragile:
1. One extreme outlier stock (e.g., Sharpe 40 on a tiny sample) skews min-max scaling for every other sector.
2. A 1-trade fluke with 100% win rate and 0% drawdown can outrank statistically robust sectors.
3. Mean Sharpe is sensitive to fat-tailed outliers, whereas median Sharpe (`percentile_cont(0.5)`) is robust.

## Decision

### 1. Composite Formula (Spec §8.1)

For each sector within a single finalised backtest run:

```text
SectorScore = clamp(
    0.35 * norm(avg_win_rate_pct)
  + 0.35 * norm(median_sharpe)
  + 0.30 * norm(avg_profit_factor)
  - 0.50 * norm(avg_max_drawdown_pct),
  0, 100
)
```

All weights and bounds live in `internal/analytics/scoring.DefaultConfig()` and are exposed read-only at `GET /api/v1/analytics/scoring-config`.

### 2. Winsorised Min-Max Normalisation

- When a run has **≥ 5 adequate sectors**, each component's `[low, high]` bounds are computed across the adequate sectors of that run at the **5th and 95th percentiles** (`p5` / `p95`) via linear interpolation.
- Values are clamped to `[p5, p95]` and mapped linearly to `[0, 100]` (with `50.0` when `p95 == p5`).
- When a run has **< 5 adequate sectors**, normalisation falls back to fixed global bounds (`GlobalBounds`) so small sector-filtered runs remain meaningfully scaled.
- Drawdown penalty `0.50 * norm(max_drawdown_pct)` deducts up to 50 points, with the final score clamped to `[0, 100]`.

### 3. Minimum-Sample Rule (`insufficient_data`)

- Stocks with `total_trades < 20` (`MinTradesFloor`, configurable) or degenerate flags (`no_trades`, `no_losses`: `win_rate >= 100 && max_drawdown == 0`) are excluded from computing run normalisation bounds and `adequate_stock_count`.
- Any sector with `adequate_stock_count == 0` or `total_trades < 20` is marked `insufficient_data = true` and is deterministically ranked **strictly after** all adequate sectors.

### 4. Deterministic Tie-Breaks & Reproducibility

- Tie-break order: `insufficient_data ASC`, `composite_score DESC`, `median_sharpe DESC`, `sector_id ASC`.
- Normalisation parameters and constants are persisted in `backtest_sector_summary.scoring_meta` (JSONB), and per-component contributions are persisted in `score_breakdown` (JSONB).
- Scores are **per-run** and are never compared across different runs without explicit run metadata (`run_id`, `strategy_version_id`, `timeframe`, `from`, `to`).
- On run finalisation, `mv_best_strategy_per_stock` is refreshed to support `GET /api/v1/analytics/stocks/{symbol}/best-strategies` using `(stock_id, timeframe, composite_score DESC)`.
