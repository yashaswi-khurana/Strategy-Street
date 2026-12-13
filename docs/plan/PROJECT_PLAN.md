# Strategy Street — Project Plan

**Status:** DRAFT — awaiting user approval. No coding starts until approved.
**Date:** 2026-12-12
**Sources:** `docs/strategy/MANAGER_PROMPT.md`, `docs/strategy/competitive-edge-2026-12-12.md`,
`docs/strategy/debate-log.md`, `research/hybrid/RESULTS.md`, `research/strategy_log.md`.
**Plan owner:** Manager/Orchestrator. **Team:** 4 worker agents. **Start:** 2026-12-15.
**Positioning:** “The Indian backtest that refuses to lie to you.”

---

## 0. Executive summary and challenges to the brief

The hybrid experiment is closed: OOS AUC 0.495 (15m) and 0.509 (1h), every
probability decile negative after costs, and the gate “improved” returns only by
trading less (`research/hybrid/RESULTS.md`). The 10%/month claim is dead. This
plan therefore builds the product around what is already true in the tree:
Indian statutory costs, point-in-time execution, a leakage-safe gate, and paper
trading. It ships three user-visible truths — **net-of-cost reality check**,
**promotion gate**, and **paper-first live eligibility** — then ships the
deterministic strategy as the honest default example.

Two parts of the brief do not survive the evidence and are flagged rather than
silently adopted:

1. **“Honest 1–2%/month target” is too high.** `research/hybrid/RESULTS.md`
   measures the deterministic daily core at roughly **+0.4%/month over the year**;
   `research/strategy_log.md` measures **+1.05%/month pooled over a 3-month 15m
   sample** and **+0.12% to +0.40%/month** on 12-month 1h/daily data. The defensible
   planning range is **~0.1–1.0%/month historical**, not 1–2%. Marketing copy must
   use the measured range and label it historical, not a promise.
2. **“Daily SMA20” is not what the file says.** `research/final_strategy.py` is a
   **15m SMA400** regime filter (200-bar fallback for short history) with a
   10×ATR catastrophe stop. The plan ships the actual file as the example and
   documents its real parameters; it does not relabel it “daily SMA20”.

A third constraint is architectural: the repo has **paper trading, not live
broker execution**. “Block live until it passes” is implemented as a hard
**live-eligibility flag with reasons**; no order routing is added. This is
consistent with the strategy brief’s explicit “do not build auto-execution”.

**Release shape.** Three two-week-ish increments: engine truth → API/UI truth →
paper eligibility. Each increment is independently releasable.

---

## 1. Work breakdown structure

Global definition of done for every story: acceptance test written and passing;
no P0/P1 review findings; contract unchanged (or bumped with a CHANGE directive);
no secrets in code or logs; existing callers/tests still pass.

### Epic E0 — Contract and guards (WP0)

| Story | Tasks | Acceptance |
|---|---|---|
| S0.1 Freeze the reality-check / promotion / drift contract | Define metric fields, report schemas, routes; add schemas and paths to `contracts/openapi.yaml`; publish v1 | Contract FROZEN; OpenAPI parses; every consumer signs off; no worker starts before freeze |

### Epic E1 — Reality Check (R1, R2, R3)

| Story | Tasks | Acceptance |
|---|---|---|
| S1.1 Engine cost truth | Add `gross_pnl`, `total_charges`, `charges_pct_of_gross` to `engine/metrics`; compute `capacity_notional` from `max_fillable(volume, cap_pct) * entry_price` (median); carry fields through `engine/worker/consumer.py`; unit tests | `gross_pnl - total_charges == net_pnl` within ₹0.01 on fixtures; `charges_pct_of_gross` is null when gross is zero; old metrics test passes |
| S1.2 Persist and expose | Migration 0025; extend `StockMetric`, upsert, results and summary; add `GET /backtests/{id}/reality-check`; tests | Migration up/down clean; endpoint returns contract shape; 404/503 paths covered |
| S1.3 Slippage sensitivity | Read `params.slippage_ticks` in the worker; Go sensitivity service creates 0/1/2-tick variant runs from the parent’s params/universe; `POST`/`GET /backtests/{id}/sensitivity`; tests | Variants reuse parent inputs; 409 on duplicate; comparison returns net return and charges once variants finish |
| S1.4 Web cards | Reality-check card; sensitivity table; capacity line; specs; accessible labels | Components render contract fixtures; keyboard/a11y labels present; build passes |

### Epic E2 — Promotion Gate (R4, R5)

| Story | Tasks | Acceptance |
|---|---|---|
| S2.1 Gate report module | `engine/ml/promotion.py`: validate OOS predictions frame (`y`, `p`, `r`), compute ECE via `ml.calibration.expected_calibration_error`, call `gate.evaluate_gate`, emit `GateResult.to_dict()` + provenance; CLI; tests | Random-probability fixture returns `passed=false` with reasons; a known-good fixture deterministic; empty/misaligned input raises |
| S2.2 API evaluation | `api/internal/mlpromote` subprocess package modelled on `mltrain`; `POST` runs `python -m ml.promotion`, persists `backtest_promotions`; `GET` reads it; tests with a fake command | Exit code 2 means “report with passed=false”, not an HTTP error; unreadable input → 422; missing command → 503 |
| S2.3 Web promotion panel | DSR/PBO/ECE, pass/fail badge, machine-readable reasons; disabled live control with reason | Reason strings are displayed verbatim; no green state on empty data |

### Epic E3 — Paper-first workflow (R6)

| Story | Tasks | Acceptance |
|---|---|---|
| S3.1 Link deployment to baseline | Migration 0026 adds `paper_deployments.backtest_run_id` and `drift_report_json`; deploy request accepts the run id | Existing deploys without a run id still work; FK uses `ON DELETE SET NULL` |
| S3.2 Drift report | Compare paper fills to the linked backtest’s trades by symbol/entry time; compute median and p95 absolute tick drift; 14-day window; 20-trade minimum; cache in `drift_report_json` | Formula unit-tested; no fabrication when trades are missing; report has explicit `insufficient_history` reason |
| S3.3 Eligibility | `live_eligible = promotion.passed && drift.passed`; `live_block_reasons`; deployment detail additive fields | Fail-closed on missing data; no broker/order-routing code added |
| S3.4 Web drift UI | Drift line, 14-day progress, blocked-live explanation | Renders from fixtures; live control is disabled with an accessible reason |

### Epic E4 — Deterministic core (R7)

| Story | Tasks | Acceptance |
|---|---|---|
| S4.1 Ship the example | Copy `research/final_strategy.py` to `engine/examples/trend_gate.py` with an honest docstring (15m SMA400, 200 fallback, 10×ATR stop, 420+ bars); validate with the SDK validator | Example imports through the SDK and passes validation; parameters documented |
| S4.2 Example docs | Data requirement, parameters, measured results and caveats | Docs say it is an example, not a return promise; synthetic demo data is labelled |

### Epic E5 — Honesty and OSS hygiene (R8, R9)

| Story | Tasks | Acceptance |
|---|---|---|
| S5.1 Experiment result page | Product docs page: OOS AUC 0.495/0.509, negative deciles, gate = “trade less”, deterministic baseline | Every number traceable to `research/hybrid/RESULTS.md`; no 10% claim |
| S5.2 Honest return range | Replace any 1–2%/10% promise with the measured 0.1–1.0%/month historical range and a “not a promise” label | Text search finds no unsupported return claim |
| S5.3 OSS attribution | Verify `lightgbm`, `scikit-learn`, `pandas-ta` import; add `pandas-ta` (MIT) to `engine/pyproject.toml`; record notices | Imports pass in the engine venv; dependency is declared; no GPL code newly imported |

### Epic E6 — Integration (WP8)

| Story | Tasks | Acceptance |
|---|---|---|
| S6.1 Full verification | `make test`, `make lint`, Playwright flows, migration replay on a disposable DB | All commands exit 0; failures reported honestly |
| S6.2 Evidence and close | Update the board; map R1–R9 to VERIFIED lines | Every requirement has evidence or is listed OPEN |

---

## 2. Dependency graph and critical path

```text
WP0 (contract)
 ├─> WP1 (engine metrics) ───────────────┬─> WP2 (API + DB + sensitivity) ─> WP7 (paper drift) ─> RV7 ─┐
 ├─> WP6 (slippage param) ───────────────┘                                   │                        │
 ├─> WP3 (gate report) ─────────────────────────────────────────────────────>┘                        │
 ├─> WP4 (web cards) ──────────────────────────────────────────────────────────> RV4 ────────────────┤
 └─> WP5 (example + docs) ─────────────────────────────────────────────────────> RV5 ────────────────┤
RV1 (WP1), RV3 (WP3), RV6 (WP6) ──────────────────────────────────────────────────────────────────────┤
RV2 (WP2) ────────────────────────────────────────────────────────────────────────────────────────────┤
                                                                                                      └─> WP8 (integrate)
```

**Critical path:** `WP0 → WP1 → WP2 → WP7 → RV7 → WP8`.
Secondary near-critical chains: `WP0 → WP6 → WP2`, `WP0 → WP3 → WP7`.
**Parallel work:** WP1/WP3/WP4/WP5 run together in wave 1; WP6 starts after WP1
on the same engine agent; reviews run as each build package completes.

The validator (`plan_dag.py`) reports 6 waves, 16 packages, 7 reviews, 9
requirements, and exits 0.

---

## 3. Milestones

| Milestone | Date | Releasable increment | Exit criteria |
|---|---|---|---|
| M0 — Plan approved, contract frozen | 2026-12-15 | None (guards only) | User approval; `reality-promotion` v1 FROZEN; OpenAPI additions in place |
| M1 — Truth in numbers | 2026-12-18 | Engine produces gross/net/charges/capacity; gate report from an OOS artifact; slippage parameter | WP1, WP3, WP6 complete; RV1, RV3, RV6 PASS; engine tests green |
| M2 — Truth on screen | 2026-12-23 | API + UI reality-check and promotion panels; honest docs; deterministic example | WP2, WP4, WP5 complete; RV2, RV4, RV5 PASS; `make test` green |
| M3 — Paper-first release candidate | 2026-12-30 | Paper drift + live eligibility; integrated release | WP7 complete; RV7 PASS; WP8 acceptance met; every requirement evidenced or OPEN |

**Buffer:** holiday slip through 2027-01-06. Dates are planning targets, not
commitments; a slipped date is reported, not hidden.

---

## 4. Assignment to worker agents

| Role / agent | Work packages | Inputs | Outputs | Hand-offs |
|---|---|---|---|---|
| **Engine** — `engine-agent` | WP1, WP6 | Contract v1; `engine/metrics`, `engine/worker`, `engine/costs`; `research/final_strategy.py` | Metric fields, capacity formula, `slippage_ticks`; tests | Metric payload shape → backend-agent; parameter semantics → backend-agent; RV1/RV6 reviewed by backend-agent |
| **Backend/ML** — `backend-agent` | WP2, WP7 | Contract v1; WP1/WP6/WP3 outputs; existing store/paper code | Migration 0025/0026, endpoints, `mlpromote`, drift and eligibility | API shapes → frontend-agent; drift inputs → qa-docs; RV2/RV4/RV7 reviewed by qa-docs |
| **ML** — `ml-agent` | WP3 | Existing `engine/ml/gate.py`, `calibration.py`, `model.py`; `research/hybrid/RESULTS.md` | `engine/ml/promotion.py` + CLI + tests | Report schema → backend-agent; numbers → qa-docs |
| **Frontend** — `frontend-agent` | WP4 | Contract v1; OpenAPI; existing backtest/paper features | Reality card, sensitivity table, promotion panel, drift UI | Fixtures and component contracts → qa-docs; RV5 (docs) reviewed by frontend-agent |
| **QA/Docs** — `qa-docs` | WP5, reviews | Contract v1; research results; WP2/WP4/WP7 outputs | Example strategy, docs, OSS attribution, review verdicts | Docs numbers → frontend-agent; review findings → authors; RV2/RV4/RV7 owner |
| **Orchestrator** | WP0, WP8 | All logs, contracts, board | Frozen contract, board, integration verdict | Directives and arbitration only |

Reviews are performed by a different agent than the author: engine work is
reviewed by backend-agent; backend work by qa-docs; the ML gate by engine-agent;
frontend by qa-docs; docs by frontend-agent. No self-review.

---

## 5. Technical design per initiative

### 5.1 Reality Check (R1, R2, R3)

**Data model.** Extend `backtest_stock_metrics` (migration 0025) with
`gross_pnl`, `total_charges`, `charges_pct_of_gross`, `capacity_notional`
(`DOUBLE PRECISION NOT NULL DEFAULT 0`). `Trade` already stores `gross_pnl` and
`charges`; no new trade model. `capacity_notional` uses the existing
`costs.participation.max_fillable(bar_volume, cap_pct)` and the entry price.

**Artifacts.** None new. `trades.json` already contains the per-trade truth; the
API aggregates it at write time. A reconciliation test sums `trades.json` and
compares to the persisted metric.

**API.** `GET /api/v1/backtests/{run_id}/reality-check` returns per-symbol and
totals. `POST /api/v1/backtests/{run_id}/sensitivity` creates three variant runs
with `params.slippage_ticks ∈ {0,1,2}` reusing the parent strategy version,
universe, timeframe, date range and params; `GET` returns the comparison.
Variants use the existing orchestrator/queue path, so no new execution engine.

**Slippage.** The worker reads `params.slippage_ticks` (integer, 0–2) and selects
`costs.fixed_ticks(n)`; omitted keeps today’s 0-tick default. This is a one-line
mapping behind the existing `BacktestConfig.slippage_model`.

**Cost.** Three extra backtest runs per sensitivity request; on-demand only.
The reality-check endpoint is indexed aggregates (existing
`(run_id, net_pnl)` index plus a run-id scan for totals); target p95 < 150 ms at
250 symbols.

**UI.** Backtest detail gains a “Reality Check” card (gross, charges, charges %
of gross, net, capacity) and a sensitivity table (0/1/2 ticks → net return,
charges). Paper detail gains a drift line and a disabled live control.

### 5.2 Promotion Gate (R4, R5)

**Input artifact.** An OOS predictions parquet/CSV with columns `y` (0/1),
`p` (calibrated probability), `r` (label return after costs), optionally
`bucket_time`, `symbol`, `model_version`, `dataset_hash`. The research pipeline
(`research/hybrid/hybrid_research.py`) already produces this frame; the
promotion CLI consumes it.

**Module.** `engine/ml/promotion.py`:
1. load and validate columns/alignment/non-emptiness;
2. `ece = ml.calibration.expected_calibration_error(y, p)`;
3. `gate.evaluate_gate(y, p, r, config=GateConfig(), decision_threshold=0.5, ece=ece)`;
4. merge `GateResult.to_dict()` with `model_version`, `evaluated_at`,
   `dataset_hash`; exit 2 when `passed == false` (matching `ml/train.py`’s
   rejected convention).

**API.** `api/internal/mlpromote` runs the module as a subprocess with
`exec.Command` (argument list, never a shell string), mirroring `mltrain`’s
config (`ML_PROMOTE_PYTHON`, `ML_PROMOTE_WORKDIR`). `POST
/backtests/{id}/promotion` persists the report in `backtest_promotions` and
returns it; `GET` reads it. A gate failure is a 200 with `passed=false`, not a
server error.

**No retraining** in this milestone. The gate is a referee over an existing OOS
artifact; in-product training remains the existing `/ml/train` path.

**Cost.** Subprocess start + parquet read, seconds; no queue or worker changes.

### 5.3 Paper-first workflow (R6, R5)

**Data model.** Migration 0026 adds `paper_deployments.backtest_run_id`
(nullable, `ON DELETE SET NULL`) and `drift_report_json JSONB`. Deployment
creation optionally links the baseline run; existing deployments keep working.

**Drift.** For the linked run and deployment symbol/timeframe, match paper trades
to backtest trades by side and entry time (same bar; nearest within one bar).
Drift = `|paper_fill - backtest_fill| / tick_size` (NSE equity tick ₹0.05).
Report: `window_days`, `trades_compared`, `median_fill_drift_ticks`,
`p95_fill_drift_ticks`, `threshold_ticks` (1.0), `passed`, `reasons`.
Pass requires ≥14 days elapsed, ≥20 matched trades, median ≤1.0 tick.
Cache the report; recompute when new trades arrive or on demand.

**Eligibility.** `live_eligible = promotion.passed && drift.passed`;
`live_block_reasons` lists `promotion_not_passed`, `drift_not_passed`,
`insufficient_history`, `no_backtest_baseline`. “Live” is eligibility only — no
broker routing, no order placement. This is deliberate: the strategy brief
forbids auto-execution and the repo has no live path.

**Cost.** One indexed query over `paper_trades` plus one over the backtest
`trades.json`; cache in JSONB. p95 < 100 ms.

### 5.4 Deterministic core (R7)

Ship `engine/examples/trend_gate.py` as a copy of `research/final_strategy.py`
with an honest docstring: 15m bars, SMA(400) regime filter (200 for short
history), 10×ATR catastrophe stop, 420+ bars required, long-only, overnight
holds. It must pass the existing SDK AST validator. Do **not** change
`engine/sdk/template.py`: the Go constant `DefaultStrategyTemplate` duplicates it,
and changing both is unrelated scope. Docs explain how to load the example.

### 5.5 Documentation (R8, R9)

Product docs (`web/src/app/features/docs/**` and `docs/**`) gain an “Experiment
result” page stating: OOS AUC 0.495/0.509; every 1h decile negative after costs;
the gate improved results by trading less; deterministic baseline ~0.1–1.0%/month
historical depending on window; 10%/month is not supported. Synthetic demo
symbols are labelled. `pandas-ta` (MIT) is declared in `engine/pyproject.toml`
with attribution; LightGBM/sklearn are already declared (MIT/BSD-3).

---

## 6. Quality plan

| Layer | What | Command / evidence |
|---|---|---|
| Unit — engine | metrics fields, capacity formula, slippage param, promotion validation/gate, example validator | `cd engine && .venv/bin/pytest tests/test_metrics_reality.py tests/test_slippage_param.py tests/test_promotion.py` |
| Unit — Go | store upsert/query, reality/sensitivity/promotion handlers, promotion subprocess fake, drift and eligibility | `cd api && go test ./internal/httpx/... ./internal/store/backtestresults/... ./internal/store/paper/... ./internal/backtest/... ./internal/mlpromote/...` |
| Unit — web | cards, reason rendering, disabled live control, a11y | `cd web && npm test -- --watch=false` |
| Integration | migration up/down on a clean DB; API contract fixtures; parent→variant run creation | `make migrate-down && make migrate-up` on disposable DB; handler tests |
| E2E | run backtest → reality card; promotion panel with a passing and failing fixture; paper drift + blocked live | `cd web && npm run e2e` (Playwright) |
| Performance | reality endpoint p95 <150 ms at 250 symbols; drift p95 <100 ms; promotion evaluation <5 s excluding artifact read; no new bundle chunk >50 KB | k6/bench or handler benchmark; `ng build` budget report |
| Security | user scoping on every new endpoint; no shell string interpolation (argument arrays); predictions URI validated and read-only; no secrets in reports/logs; existing presigned-artifact flow unchanged | code review + tests for 403/404 paths |
| Rollout | additive migrations and nullable fields; flags `SS_REALITY_CHECK_ENABLED`, `SS_PROMOTION_GATE_ENABLED` default on in dev, off in prod until smoke | flag off = old behaviour; old clients ignore new fields |
| Rollback | disable flags; `migrate-down 0026` then `0025`; new tables/columns drop without touching existing rows | down scripts tested; data-loss scope is only the new fields |

---

## 7. Validation plan

| ID | Validation | Method | Pass/fail threshold |
|---|---|---|---|
| V1 | Gate reproducibility | Run `ml.promotion` on the stored hybrid OOS frame | Reproduces OOS AUC within ±0.02 of 0.495 (15m) / 0.509 (1h), and yields `passed=false` on the negative-decile data |
| V2 | Cost sensitivity | Run `trend_gate` on the documented 15m sample at 0/1/2 ticks | PASS if net return stays positive at 1 tick on the documented sample; FAIL labels the example illustrative only and blocks any return claim |
| V3 | Paper drift | 2 weeks (≥14 days) paper on a linked run, ≥20 matched trades | PASS if median drift ≤1.0 tick and p95 ≤2.0 ticks; insufficient history = FAIL (extend, do not promote) |
| V4 | Reconciliation | Sum `trades.json` gross and charges vs persisted metric | PASS if `gross - charges == net` within ₹0.01 and totals match within ₹0.01 |
| V5 | Promotion honesty | Random-probability fixture and empty input | Random fixture returns `passed=false`; empty input raises, never passes |

The OOS experiment (section 9 of the strategy document) is **already done**; no
new 10%/month experiment is planned. The gate is a product feature, not a return
engine.

---

## 8. Metrics and instrumentation

**Prometheus (existing `metrics.Registry`):**
- `ss_reality_check_requests_total{status}`
- `ss_reality_check_duration_seconds` (histogram)
- `ss_promotion_evaluations_total{verdict="passed|failed|error"}`
- `ss_promotion_duration_seconds`
- `ss_paper_drift_ticks` (histogram)
- `ss_live_eligibility_blocked_total{reason}`

**Product events (structured logs):**
`reality_check_viewed{run_id}`, `sensitivity_started{run_id,ticks}`,
`promotion_evaluated{run_id,passed,reasons}`, `live_eligibility_blocked{
deployment_id,reason}`.

**Dashboard:** one “Truth” dashboard (reality-check usage, promotion pass rate,
drift distribution, blocked-live reasons). **Targets:** 100% of completed
backtests have a cost breakdown; every promotion evaluation has a verdict;
median paper drift <1 tick; no live-eligible strategy with a failed gate.
**Review cadence:** weekly during build; monthly after release.

---

## 9. Risk register (top 10)

| # | Risk | L | I | Mitigation | Owner |
|---|---|---|---|---|---|
| 1 | Deterministic strategy is negative OOS on some windows; docs overclaim | H | H | Ship it as an example, not a promise; V2 threshold; docs use measured range | qa-docs |
| 2 | Gate is mistaken for alpha; users read “passed” as a return forecast | M | H | Report wording: “validation gate, not a return forecast”; reasons visible; no green on empty | frontend-agent |
| 3 | Synthetic demo data leaks into performance claims | M | H | Label synthetic symbols in docs/UI; reconciliation tests; no synthetic numbers in marketing | qa-docs |
| 4 | Sensitivity triples compute and floods the queue | M | M | On-demand only; 409 duplicate guard; per-run max; no automatic fan-out | backend-agent |
| 5 | Migration 0025/0026 breaks existing data or rollback | L | H | Additive defaults; up/down replay on a disposable DB; rollback tested | backend-agent |
| 6 | Promotion subprocess is a shell-injection or path-traversal risk | L | H | `exec.Command` argument array; validated/read-only URI; fixed work dir; timeout | backend-agent |
| 7 | Paper drift has too few trades in 2 weeks | M | M | 20-trade minimum; extend window; explicit `insufficient_history`; never pass by default | backend-agent |
| 8 | OpenAPI additions diverge from Go handlers | M | M | WP0 freezes spec; `npm run api:gen` in CI; contract tests in WP2/WP4 | backend-agent / frontend-agent |
| 9 | Reviewer bottleneck stalls the critical path | M | M | Reviews run per package as soon as it completes; 3 repair attempts then escalate | orchestrator |
| 10 | Scope creep into live execution, leverage or options | M | H | Explicit out-of-scope list; “live” means eligibility only; change needs user approval | orchestrator |

---

## 10. OSS adoption tasks

| Dependency | License | Status now | Task | Owner |
|---|---|---|---|---|
| LightGBM | MIT | declared `>=4.3.0`, installed | Verify import and version; keep attribution in notices | qa-docs |
| scikit-learn | BSD-3-Clause | declared `>=1.5.0`, installed | Verify import; keep attribution | qa-docs |
| pandas-ta | MIT | used by the SDK template but **not declared** | Add `pandas-ta` to `engine/pyproject.toml`; verify import; record MIT notice | qa-docs |
| QuantConnect LEAN | Apache-2.0 | reference only | Borrow patterns only; no code copied; no attribution obligation triggered | orchestrator |
| vectorbt | NOASSERTION | rejected | Do not embed or copy | orchestrator |
| freqtrade / backtrader | GPL-3.0 | freqtrade rejected; backtrader optional engine | No new use or code import; keep optional and isolated | orchestrator |

**Monitoring:** monthly `pip-audit`/`npm audit`/`govulncheck` where available;
Dependabot or equivalent for the three declared ML packages; re-check licenses
before any new dependency. **No new heavy framework** is adopted.

---

## 11. Validation tasks before heavy build

Do these before WP2/WP4/WP7 commit to the full implementation:

1. **V1 gate reproducibility (timebox 0.5 day, ml-agent).** Pass: AUC within
   ±0.02 and `passed=false` on the stored hybrid frame. If it does not
   reproduce, stop and re-open the gate design with the user.
2. **V2 cost sensitivity (timebox 0.5 day, engine-agent).** Pass: the example
   stays net-positive at 1 tick on the documented sample. If it fails, the
   example is labelled illustrative and no return claim ships.
3. **V4 reconciliation (timebox 0.5 day, engine-agent).** Pass: `gross - charges
   == net` within ₹0.01 on three real symbol runs. If fields cannot be recovered
   from `trades.json`, extend the artifact before building the UI.
4. **V5 promotion honesty (timebox 0.25 day, ml-agent).** Pass: random fixture
   fails, empty raises.
5. **Subprocess feasibility (timebox 0.25 day, backend-agent).** Pass: a fake
   `python -m ml.promotion` command returns a report and exit code 2 handling is
   correct. If the engine venv is not available to the API process, use a
   configurable command and document the deployment requirement.

V3 (paper drift) cannot be validated before the feature exists; it is validated
during the first two weeks of the M3 release candidate.

---

## 12. Open questions and assumptions

**Questions for approval (blocking only where noted):**

1. **“Live” semantics (blocking for R5 wording).** Confirm that “live” means a
   live-eligibility flag only, with broker execution explicitly out of scope.
   Assumption: yes, per the strategy brief’s “do not build auto-execution”.
2. **Honest return number (blocking for R8 copy).** The brief says “1–2%/month”;
   the evidence says ~0.1–1.0%/month depending on window. Which wording ships?
   Recommendation: measured range + “historical, not a promise”.
3. **Deterministic strategy descriptor.** The brief says “daily SMA20”; the file
   is 15m SMA400 with a 200 fallback. Confirm shipping the actual file as the
   example (no daily SMA20 rewrite) — recommendation: yes.
4. **Promotion input ownership.** The gate needs an OOS predictions artifact.
   Assumption: it is produced by the existing research pipeline and supplied per
   run; no in-product retraining in this milestone. Confirm.
5. **Sensitivity compute.** Assumption: on-demand only, 3 variant runs, no
   automatic fan-out for every backtest. Confirm acceptable.
6. **Docs location.** Assumption: product docs live in the web docs feature and
   `docs/`; `docs/plan/PROJECT_PLAN.md` is this plan, not user documentation.

**Assumptions:** 4 agents available from 2026-12-15; the local Docker
TimescaleDB (port 5433) is the test DB; NSE equity tick is ₹0.05; the promotion
Python command is available to the API process via config; no new external
services or paid data.

**Explicitly out of scope:** live broker execution, in-product hybrid
retraining, leverage/options as a product promise, cross-sectional portfolio,
RL as the primary edge, alt-data ingestion, multi-asset/mobile/social features.

---

## 13. Acceptance evidence map

| Requirement | Evidence command or artifact |
|---|---|
| R1 | `cd engine && .venv/bin/pytest tests/test_metrics_reality.py`; `cd api && go test ./internal/httpx/...`; reality card fixture |
| R2 | `tests/test_slippage_param.py`; `api/internal/backtest/sensitivity_test.go`; sensitivity table fixture |
| R3 | capacity formula unit test; metric persisted and returned |
| R4 | `tests/test_promotion.py`; `api/internal/mlpromote` tests; promotion panel fixture |
| R5 | paper handler tests for `live_eligible=false` + reasons |
| R6 | drift unit test + fixture; 2-week observation in the M3 candidate |
| R7 | example validator test; docs link |
| R8 | docs page with traceable numbers; text search for unsupported claims |
| R9 | import check + `pyproject.toml` diff + notice entry |

This plan is submitted for approval. Coding begins only after the user signs
off on the open questions above.
