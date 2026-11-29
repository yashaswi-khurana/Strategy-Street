# ADR 0018: Vectorized Backtest Execution Model

## Status
Accepted

## Context
Vectorized backtesters frequently suffer from subtle look-ahead bias (filling at the signal bar's `close`), unrealistic partial-fill carryovers, or pyramiding ambiguities.

## Decisions

### 1. Next-Bar Open Execution (`signal_lag_bars = 1`)
- Signals generated on bar `t` are shifted forward by `signal_lag_bars` (default `1`) and executed at bar `t + 1` **`open`**.
- Never fill at the signal bar's `close` under default settings; `signal_lag_bars` is explicitly recorded in `BacktestResult.meta` for reproducibility and paper-trading parity checks (SS-028).

### 2. One Position at a Time, No Pyramiding, No Partial-Fill Carryover
- By default (`allow_short = False`), the engine is long-only and holds at most one position at a time (`flat` ↔ `long`).
- Repeated `BUY` signals while already long are ignored (no pyramiding).
- When `participation_cap_pct` clips an order below the desired quantity on a low-volume bar, the residual is dropped (not carried to subsequent bars) and `"participation_cap_clipped"` is recorded in `meta.limitations`.

### 3. Per-Order Statutory Costs & End-of-Run Settlement
- Entry and exit legs are charged separately via `costs.charges_for()` (SS-016).
- Any position still open on the final bar is closed at the final bar's `close` (recorded in `meta.limitations` as `"open_position_closed_at_end"`) so `equity[-1].value == initial_capital + Σ net_pnl` holds to the paisa.

### 4. Indicative Shorting Flag
- `allow_short = True` enables short entries on `SELL` signals, but Indian equity margin, borrow fees, and intraday square-off rules are not yet modeled; `meta.indicative` is set to `True` and `"short_margin_and_borrow_not_modeled"` is recorded in `meta.limitations`.

## Consequences

### Positive
- Eliminates signal-bar close look-ahead by construction.
- Deterministic bar-by-bar equity curve with exact paisa reconciliation.

### Negative / Trade-offs
- Cannot model multi-leg scaling or limit-order queue priority (deferred to event-driven/paper execution in SS-019/SS-026).
