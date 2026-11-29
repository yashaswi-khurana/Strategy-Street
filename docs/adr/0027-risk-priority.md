# ADR 0027: Risk Guard Rule Priority, Resize vs Reject & Intrabar Ambiguity

- **Status:** Accepted
- **Date:** 2026-11-29
- **Milestone:** 4 — Paper trading (SS-027)

## Context

Unbounded paper deployments can silently oversize positions, trade through consecutive losing streaks, or accumulate catastrophic daily drawdowns. Additionally, OHLC bar data does not reveal whether a stop-loss or take-profit level was crossed first within a single bar.

## Decision

### 1. On-Bar Evaluation Order

On each closed bar (`OnBarClosed`), `PaperEngine` executes risk guards in a strict deterministic order:
1. **IST Session Reset**: When `marketcal.ISTDateString(bar.BucketTime)` advances to a new trading day, daily counters (`day_pnl`, `trades_today`, `killed_today`, `cooldown_remaining`) reset; open-position `high_water_marks` and stops persist across overnight holds.
2. **Cooldown Tick**: Decrement `cooldown_remaining` by 1 bar if active.
3. **Mark-to-Market**: Compute open-position `unrealized_pnl` at `bar.Close` and update `day_pnl = realized_day_pnl + unrealized_pnl`.
4. **Stop Evaluator (`SL > Trailing Stop > TP`)**:
   - **Conservative Intrabar Priority**: When both `stop_loss` and `take_profit` are crossed on the same bar, **`stop_loss` always wins**.
   - **Trailing Stop**: Updates `high_water_mark = max(hwm, bar.High)` on each bar; once optional `activation` is reached, the trailing stop sits at `hwm * (1 - pct/100)` (or `hwm - abs`).
   - Stop exits execute through SS-026's fill path with slippage and SS-016 statutory charges.
5. **Daily Max-Loss Kill Switch**:
   - When `day_pnl <= -threshold` (`max_daily_loss_pct` or `max_daily_loss_abs`):
     - Flatten open positions via `MARKET` orders through SS-026's fill path (charges applied; if participation caps prevent full exit, record a `flatten_degraded` `risk_events` row).
     - Transition deployment `ACTIVE → PAUSED` with `kill_reason = 'DAILY_MAX_LOSS'`.
     - Emit `RiskBreach` on the bus and block new entries until the next IST trading session.

### 2. Pre-Trade Entry Check: Resize vs Reject

`PreTradeCheck` is a pure function of `(RiskState, Status, inSession, OrderInput, RiskConfig)`:
- **Reject** (logged to `risk_events` with `action = 'REJECT'`):
  - `status != ACTIVE`
  - outside trading session
  - `killed_today == true` (`daily_max_loss`)
  - `cooldown_remaining > 0` (`cooldown_active`)
  - `trades_today >= max_trades_per_day`
  - `open_positions >= max_open_positions`
- **Resize** (logged to `risk_events` with `action = 'RESIZE'`):
  - When `qty * price > equity * (max_position_value_pct / 100)`, quantity is **resized down** to the largest whole `lot_size` multiple that fits within the cap (rejecting only if `< 1` lot fits).
