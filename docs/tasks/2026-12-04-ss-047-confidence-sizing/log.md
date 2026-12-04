# Implementation Log: SS-047 — Confidence-Gated Position Sizing

## T1: Config and sizing rule
- Added `SizingRule.CONFIDENCE_SCALED` and config fields with validation in
  `engine/backtest/types.py`. Defaults leave legacy rules untouched.

## T2: Provider boundary
- Added `engine/backtest/confidence.py`: `ConfidenceContext`,
  `ConfidenceProvider`, static, callable, series and model-backed providers.

## T3: Sizing math
- `engine/backtest/execution.py`: `_desired_qty` now takes confidence;
  risk/position/cash caps are `min()` constraints. Confidence is lagged with
  the signal via `_pending_confidence`. Missing/invalid confidence falls back
  to unscaled sizing and records a limitation. Result meta now reports sizing
  configuration.

## T4: Engine wiring
- `engine/backtest/vectorized.py` and `engine/backtest/event_driven.py` accept
  `confidence_provider` and evaluate it on the closed signal bar only.

## T5: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues.
- `cd engine && .venv/bin/pytest -q` -> 162 passed, 2 skipped.
- New sizing suite: 12 passed.
- Existing vectorized/event-driven parity: 20 passed.

## Plan check
Matches plan. Deviation: added `stop_distance_pct` (not named in the issue's
field list) because the risk budget `risk_per_trade_pct / stop_distance` needs
an explicit stop distance; it is config, versioned in result meta.
