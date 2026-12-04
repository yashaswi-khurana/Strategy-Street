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
Matches plan. Review fix: buy sizing reserved statutory charges before opening
(loop reduces quantity until `notional + charges <= cash`), so a full-cash buy
can no longer silently no-op.
