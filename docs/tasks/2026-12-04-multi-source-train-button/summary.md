# Summary: Multi-Source Training + Train Button

- **Outcome:** Added a Train button in the Strategy Studio ML panel that starts
  an async offline training job over selected **Backtest**, **Paper trade** and
  **Actual trade** exports. The API exposes job start/status; the policy still
  passes the same OOS gate before it is written or registered.
- **Key decisions:** explicit SS-045-compatible parquet exports per source; fixed
  Python command (no arbitrary shell); async subprocess so training never blocks
  the API; `actual` is empty/unavailable while the platform is paper-only.
- **Verification:**
  - Engine: ruff clean, mypy clean (110 files), **233 passed / 2 skipped**.
  - Go: `mltrain`, `httpx`, `broker`, `derivatives` tests pass; `go build ./...`.
  - Web: **81 tests pass**, app/spec `tsc` clean.
- **Demo training result:** pass (`behavior_clone`, OOS +₹496.04, 3 trades).
- **How to use:**
  ```bash
  export ML_TRAIN_BACKTEST_DATASET=/path/backtest.parquet
  export ML_TRAIN_PAPER_DATASET=/path/paper.parquet
  # ML_TRAIN_ACTUAL_DATASET=/path/actual.parquet (when available)
  ```
  Then open Strategy Studio → ML Controls → select sources → **Train**.
- **Assumptions / gaps:** the job registry is in-process (single API instance);
  a restart loses status, though the artifact/manifest remains. Actual-trade
  training requires a real exported dataset; it is not fabricated from paper
  trades.
- **Follow-ups (out of scope):** durable job queue/status, automatic source
  export from backtest/paper/order-audit tables, retraining schedule.
