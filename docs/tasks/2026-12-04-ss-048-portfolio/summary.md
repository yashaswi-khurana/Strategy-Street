# Summary: SS-048 — Capital-Aware Portfolio Backtest

- **Outcome:** Added `engine/backtest/portfolio.py`: a shared-cash, multi-stock
  event loop with hard max-position/exposure caps, equal/volatility/confidence
  allocation, intraday session square-off, long-term holding, portfolio
  metrics, per-symbol attribution, and a JSON artifact schema. API run params
  (`mode`, `capital`, `max_positions`, `allocation`) are validated and forwarded.
- **Key decisions:** one cash account, Decimal money, margin debited on entry,
  next-bar-open execution, master timestamp union with non-tradable gaps.
- **Verification:**
  - `cd engine && .venv/bin/ruff check .` -> All checks passed.
  - `cd engine && .venv/bin/mypy .` -> no issues (87 files).
  - `cd engine && .venv/bin/pytest -q` -> 170 passed, 2 skipped.
  - `cd api && go test ./internal/backtest/` -> ok; `go build ./...` -> ok.
- **Assumptions / gaps:** DCA is not modeled (`dca_not_modeled`). MIS leverage
  uses a margin model and is flagged; default is 1x. Full `go test ./...`
  cannot run the Docker-based metadata integration test in this environment.
  The Go orchestrator forwards portfolio params; shared-cash execution is the
  Python engine's responsibility (the existing queue remains per-stock).
- **Follow-ups (out of scope):** dedicated Go portfolio job/aggregation,
  add-down ladder (SS-049), RL (SS-050), F&O (SS-054).
