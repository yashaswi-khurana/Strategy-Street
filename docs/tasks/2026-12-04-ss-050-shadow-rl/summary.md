# Summary: SS-050 — RL Environment & Offline Training (Shadow-Only)

- **Outcome:** Added a deterministic, Gymnasium-style stop-management environment,
  a tabular Q-learning shadow trainer, purged OOS evaluation against fixed/ATR/
  probabilistic stops, and a promotion gate that writes no artifact unless the
  policy beats the best baseline.
- **Key decisions:** RL never chooses direction or risk appetite; the SS-056
  stop is a hard floor and the shield cannot widen it. SB3 is optional; the
  default trainer is deterministic and dependency-light. Shadow-only, no orders.
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues (97 files).
  - `cd engine && .venv/bin/pytest -q` -> 197 passed, 2 skipped.
- **Assumptions / gaps:** PPO/SAC is not a hard dependency; the environment is
  SB3-compatible for a later upgrade. Evaluation is simulation-only until SS-051
  shadow mode compares against paper trading.
- **Follow-ups (out of scope):** shadow runner/diff (SS-051), calibration
  dashboard (SS-053), model registry (SS-052).
