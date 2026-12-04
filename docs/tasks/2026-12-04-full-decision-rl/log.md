# Implementation Log: Full Decision RL

## T1: Environment
- Added `engine/rl/decision_env.py`: 27-action direction/size/stop env,
  deterministic shield, statutory costs + slippage, drawdown/turnover reward,
  hard stop/time stop, and a deterministic signal baseline.

## T2: Trainer
- Added `engine/rl/decision_train.py`: offline tabular Q-learning, purged-fold
  episode builder, OOS evaluation vs the deterministic + probabilistic
  baseline, artifact + gate, optional registry register/promote.
- Extended `TabularPolicy` with a configurable action count.
- Added `engine/rl/decision_cli.py`.

## T3: Registry
- `ml.registry` now loads `rl_decision_policy` artifacts.

## T4: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (109 files).
- `cd engine && .venv/bin/pytest -q` -> 232 passed, 2 skipped.
- New decision suite: 10 passed.

## Plan check
Matches plan. Review fixes:
- Buy sizing reserves statutory charges before opening (reduce quantity until
  `notional + charges <= cash`), so a full-cash buy no longer silently no-ops.
- The policy state includes `ret_1`, `ret_5` and `trend_up` buckets; without
  them the agent could not distinguish an uptrend from a downtrend.
- The gate now requires `min_trades` and strictly beats the hold baseline; a
  no-trade policy is rejected even if the deterministic baseline lost money.

Demo on a synthetic random-walk dataset: policy trained but the gate rejected it
(`does_not_beat_hold`), which is the intended safe outcome.
