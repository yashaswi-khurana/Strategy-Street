# Summary: SS-046 — Calibrated Confidence Model & Overfitting Gate

- **Outcome:** Added `engine/ml/calibration.py`, `engine/ml/gate.py`,
  `engine/ml/model.py` and `engine/ml/train.py`. Signals can now be scored with
  a calibrated probability of a profitable trade; models that fail ECE, DSR,
  PBO, MinTRL, minimum-trade or gated-expectancy checks are rejected and no
  artifact is written.
- **Key decisions:** reuse the SS-045 feature/split contract; calibrate on a
  chronological tail; evaluate the gate on concatenated purged walk-forward OOS;
  use decision thresholds as the PBO trial matrix; deterministic JSON artifact
  whose hash covers config, dataset hash, model string and metrics.
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> Success, 83 source files.
  - `cd engine && .venv/bin/pytest -q` -> 149 passed, 2 skipped.
  - `cd engine && uv run pytest tests/test_ml_model.py -q` -> 13 passed.
- **Assumptions / gaps:** the gate's PBO treats decision thresholds as the
  search space because no model grid is re-trained at promotion time. LightGBM
  is CPU-only and pinned. Real market datasets must be large enough for four
  purged folds; short samples will fail MinTRL by design.
- **Follow-ups (out of scope):** model registry/reproducibility service
  (SS-052), shadow mode (SS-051), RL stop policy (SS-050), UI calibration
  dashboard (SS-053). Caching the parsed booster is deferred until profiling
  shows a hotspot.
