# Implementation Log: SS-049 — Guarded Add-On Ladder

## T1: Policy and validation
- Added `engine/backtest/addon.py` with `AddOnPolicy`, `AddOnContext`,
  `AddOnDecision`, `WorstCaseLoss`.
- Rejects `size_multiplier >= 2` (unbounded doubling/martingale) and
  `max_steps > 5`; caps exposure and requires a validity callback.

## T2: Portfolio integration
- `PortfolioConfig.addon_policy`; positions track initial qty/bar, add steps,
  last add price and total entry notional.
- Adds respect cash, participation and `max_total_exposure_pct`; hard/time stops
  close the whole ladder. End-of-test close now re-snapshots final cash/equity.

## T3: Risk of ruin
- `simulate_risk_of_ruin`: fixed-fractional vectorised Monte Carlo, deterministic
  by seed, P(ruin) for ₹1k/₹10k/₹1L.
- `risk_of_ruin_from_trades` derives win rate and payoff from observed trades.
- `policy.worst_case_loss` reports the bounded loss before a run.

## T4: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues.
- `cd engine && .venv/bin/pytest -q` -> 182 passed, 2 skipped.
- New add-on suite: 12 passed.

## Plan check
Matches plan. Review fix: margin was debited on an add but not accumulated in
the position, understating equity; fixed by adding the new margin. Final equity
now reflects end-of-test exit charges.
