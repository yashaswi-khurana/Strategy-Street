# Summary: Full Decision RL — Buy/Sell + Size + Stop

- **Outcome:** Added an offline RL policy that chooses buy/hold/sell, size
  (25/50/100%) and stop management (none/tighten/trail), with a deterministic
  safety shield, statutory costs/slippage, drawdown/turnover penalties, purged
  OOS evaluation, promotion gate, artifact and registry integration.
- **Key decisions:** the agent never bypasses cash/exposure/loss caps and can
  never widen a stop; the SS-056 stop distance is the initial risk floor; the
  policy is promoted only if it beats the deterministic + probabilistic baseline
  OOS; no online learning.
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues (109 files).
  - `cd engine && .venv/bin/pytest -q` -> 232 passed, 2 skipped.
- **How to run:**
  ```bash
  cd engine
  python -m rl.decision_cli --dataset /tmp/dataset.parquet \
    --n-splits 4 --seed 7 \
    --registry /tmp/strategy-street-artifacts/registry
  ```
  Exit `0` means the policy beat the baseline and was written/registered;
  exit `2` means it was rejected.
- **Assumptions / gaps:** this is a deterministic tabular Q-learning fallback;
  PPO/SAC remains optional. It is shadow/paper-first and not wired to live
  execution (SS-055 gate). Beating the baseline on a small synthetic fold is
  not evidence of live edge. On the synthetic demo dataset the policy trained
  but was rejected by the gate (it did not beat hold), which is the intended
  behavior rather than promoting a no-edge model.
- **Follow-ups (out of scope):** PPO/SAC trainer, richer state (portfolio-level),
  shadow-to-paper promotion wiring, live compliance sign-off.
