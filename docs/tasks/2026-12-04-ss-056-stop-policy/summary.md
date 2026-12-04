# Summary: SS-056 — Probabilistic Stop Policy

- **Outcome:** Added a calibrated MAE-quantile stop model, fixed/ATR/
  probabilistic stop policies, intrabar stop execution with gap fills, and an
  OOS comparison gate that rejects the probabilistic stop unless it beats the
  baselines. Recommendations are explainable (price, distance, P(stop), expected
  shortfall, max loss, top features).
- **Key decisions:** the stop is a risk constraint from a distribution, not a
  price prediction; the hard max-loss cap is enforced in both policy and engine;
  a stop is not a guaranteed fill (gap fills at the open).
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues (91 files).
  - `cd engine && .venv/bin/pytest -q` -> 189 passed, 2 skipped.
- **Assumptions / gaps:** probabilistic execution needs the signal-bar row to
  include SS-045 feature columns; missing features fail loudly. The model is
  sample-sensitive and may be rejected by the comparison gate, which is allowed.
- **Follow-ups (out of scope):** RL stop management (SS-050), shadow promotion
  (SS-051), add-down fallback (SS-049), UI (SS-053).
