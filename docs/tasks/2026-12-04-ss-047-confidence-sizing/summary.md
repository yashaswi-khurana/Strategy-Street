# Summary: SS-047 — Confidence-Gated Position Sizing & Risk Budget

- **Outcome:** Added `SizingRule.CONFIDENCE_SCALED`, a `ConfidenceProvider`
  boundary, and hard-capped risk-budget sizing shared by the vectorized and
  event-driven engines. Low confidence skips the entry; missing/invalid
  confidence logs a warning and falls back to unscaled sizing.
- **Key decisions:** confidence is evaluated on the signal bar and lagged with
  the signal; base budget is FIXED_CAPITAL semantics so confidence 1.0 is exact
  parity; caps are `min()` terms (position %, cash, risk budget / stop distance).
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues.
  - `cd engine && .venv/bin/pytest -q` -> 162 passed, 2 skipped.
- **Assumptions / gaps:** `stop_distance_pct` is explicit config (the issue did
  not name it but the risk formula needs it). Charges are outside the cash cap,
  matching legacy behaviour.
- **Follow-ups (out of scope):** portfolio risk aggregation (SS-048), add-down
  ladder (SS-049), RL stop management (SS-050).
