# Implementation Log: SS-050 — Shadow RL Stop Management

## T1: Environment
- Added `engine/rl/env.py`: Gymnasium-style `reset`/`step` (5-tuple), deterministic
  by seed, `action_masks`, no future data, fees + slippage + drawdown/turnover
  penalties, hard stop floor and automatic stop/time exit.

## T2: Training
- Added `engine/rl/policy.py` (discretized Q-table) and `engine/rl/train.py`
  (`train_shadow_policy`, `make_episodes`, OOS gate). SB3 is optional; the
  manifest records `trainer="tabular_q"`.

## T3: Evaluation and gate
- Shadow reports compare RL against fixed, ATR and probabilistic-distance
  baselines on purged OOS episodes. A policy is promoted only if its score
  (Sharpe, fallback net PnL) beats the best baseline; otherwise no artifact.

## T4: Verification
- `cd engine && .venv/bin/ruff check .` -> All checks passed.
- `cd engine && .venv/bin/mypy .` -> no issues (97 files).
- `cd engine && .venv/bin/pytest -q` -> 197 passed, 2 skipped.
- New RL suite: 8 passed.

## Plan check
Matches plan. Review fix: removed a broken private-state access in training and
used the public `state_key`; added an optional `eval_episodes` argument so
training folds and OOS gate folds can be separated.
