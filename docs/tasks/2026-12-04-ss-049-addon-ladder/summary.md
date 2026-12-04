# Summary: SS-049 — Optional Bounded Add-On Ladder + Risk-of-Ruin

- **Outcome:** Added a disabled-by-default, four-way-bounded add-down ladder
  (`max_steps`, capped multiplier, total-exposure cap, time + hard stops) that
  refuses to add without an SS-056 validity callback. Added worst-case loss and
  deterministic risk-of-ruin Monte Carlo for ₹1k/₹10k/₹1L.
- **Key decisions:** `size_multiplier >= 2` and `max_steps > 5` are rejected;
  the ladder is integrated into the portfolio simulator and reuses its cash and
  exposure caps; risk is reported before the run, not hidden.
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues.
  - `cd engine && .venv/bin/pytest -q` -> 182 passed, 2 skipped.
- **Assumptions / gaps:** Averaging down changes the loss distribution; it is
  not marketed as loss avoidance. The SS-056 stop model is represented by a
  callback and will be wired when SS-056 lands.
- **Follow-ups (out of scope):** primary probabilistic stop policy (SS-056), RL
  stop management (SS-050), calibration dashboard (SS-053).
