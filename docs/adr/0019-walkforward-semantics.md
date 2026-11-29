# ADR 0019: Point-in-Time Execution & Walk-Forward Validation Semantics

## Status
Accepted

## Context
Vectorized backtests (SS-018) are fast for parameter sweeps, but passing the entire DataFrame to user strategies risks subtle look-ahead bias or cross-bar state mutation. Furthermore, evaluating a single full-period backtest encourages parameter overfitting.

## Decisions

### 1. Shared `ExecutionSimulator` (`engine/backtest/execution.py`)
- The bar-by-bar fill, next-bar-open lag (`signal_lag_bars`), participation cap, slippage, statutory charges, and mark-to-market equity accounting logic is extracted into `ExecutionSimulator`.
- Both `engine/backtest/vectorized.py` and `engine/backtest/event_driven.py` delegate to `ExecutionSimulator` so trade lists, charges, equity curves, and metrics match identically (tolerance 0).

### 2. Point-in-Time `HistoryView` (`engine/backtest/event_driven.py`)
- `event_driven.run()` iterates bars sequentially and invokes `strategy.on_bar(current_bar, history)` only after `warmup_bars` have elapsed.
- `history` is a `HistoryView` wrapping a deep copy of `df.iloc[max(0, i - (warmup_bars + history_window)) : i]`.
- `HistoryView` never exposes `df` or `len(df)`, blocks in-place mutation (`PermissionError`), and blocks `.iloc` indexing or slicing at or beyond `len(history)` (`IndexError`).

### 3. Walk-Forward Fold Semantics (`engine/backtest/walkforward.py`)
- `split(df, is_pct, mode, folds)` enforces strict chronological ordering: `IS.bucket_time.max() < OOS.bucket_time.min()` in every fold, and OOS segments across folds never overlap.
- `mode="chronological"` uses an anchored expanding IS window; `mode="rolling"` uses a fixed-length sliding IS window.
- When `by_session=True`, fold boundaries are snapped to IST trading sessions via `marketcal.Calendar` so intraday folds do not straddle overnight or weekend gaps.

### 4. Degradation & `overfit_flag` Heuristic
- `degradation` is defined per `(fold, params)` row as `oos_sharpe / is_sharpe` (rounded to 4 decimal places) when both are finite and `is_sharpe > 0`, and `None` otherwise.
- `overfit_flag` is `True` when across the walk-forward rows either:
  - `median(oos_sharpe) < 0.5 * median(is_sharpe)` (with `median(is_sharpe) > 0`), or
  - `median(oos_profit_factor) < 1.0` while `median(is_profit_factor) > 1.5`.
- **What `overfit_flag` does and does not mean:** `overfit_flag = True` is a quantitative warning that in-sample performance did not generalize out-of-sample under the chosen splits and grid. `overfit_flag = False` does **not** prove a strategy is profitable or robust—only that it did not trigger those two degradation thresholds on the tested folds.
