# MASTER BOARD
<!-- owner: orchestrator. Workers read only. Status columns are mirrors of worker logs; logs are the truth for agent state. -->
- updated: 2026-12-12T14:50:00Z
- stale_after_minutes: 15
- prior board archived: `.orchestrator/archive/2026-12-04-rl-wiring/` (completed; not live)

## OBJECTIVE
Ship the honesty wedge: net-of-cost reality check, promotion gate, and paper-first live eligibility, plus the deterministic example strategy and honest product docs.

## REQUIREMENTS
| id | requirement | acceptance | covered_by |
|---|---|---|---|
| R1 | Every backtest exposes gross vs net PnL, total charges and charges % of gross | Engine metrics include gross_pnl, total_charges, charges_pct_of_gross; worker posts them; results and summary return them; tests pass | WP1, WP2, WP4 |
| R2 | Slippage sensitivity at 0/1/2 ticks per backtest | executor honours slippage_ticks; POST sensitivity creates variants; GET returns comparison; tests pass | WP2, WP4, WP6 |
| R3 | Capacity estimate per backtest result | capacity_notional from participation cap in metrics, API and UI; formula unit-tested | WP1, WP2, WP4 |
| R4 | Promotion-gate report per backtest (DSR/PBO/ECE/pass/reasons) | engine/ml/promotion.py report matches GateResult.to_dict; POST stores, GET returns; tests pass | WP3, WP4, WP7 |
| R5 | Live eligibility blocked until promotion passes | deployment detail exposes live_eligible=false + reasons when not promotable; no broker execution added | WP4, WP7 |
| R6 | Two weeks paper with bounded live-vs-backtest drift before live eligibility | drift report (window, trades, median/p95 ticks, pass); >=14 days and median <=1 tick required | WP4, WP7 |
| R7 | Deterministic strategy ships as default example | engine/examples/trend_gate.py imports and passes SDK validator; params and data needs documented; no 10% claim | WP5 |
| R8 | Docs state experiment result and honest return range | docs show AUC 0.495/0.509, negative deciles after costs, measured range; no 10%/month promise | WP5 |
| R9 | OSS dependencies are declared and attributed | lightgbm, scikit-learn, pandas-ta import; pandas-ta in engine/pyproject.toml with MIT attribution; no new GPL code | WP5 |

## CONSTRAINTS
| rule | source | effect on plan |
|---|---|---|
| Stack fixed: Python 3.12 engine, Go API, Angular web, TimescaleDB, Redis | `docs/strategy/MANAGER_PROMPT.md` | No new services; reuse existing engine, API and web layers |
| Team = 4 agents: Backend/ML, Engine, Frontend, QA/Docs | `docs/strategy/MANAGER_PROMPT.md` | Four worker roles + orchestrator; reviews drawn from those roles, never the author |
| Do not fabricate history; label synthetic demo symbols | `docs/strategy/MANAGER_PROMPT.md`, `research/strategy_log.md` | Docs and examples must state which data is synthetic; no synthetic performance claims |
| No leverage/options promise; no copying competitor code/text/design | `docs/strategy/MANAGER_PROMPT.md` | Docs and UI must not imply leverage or options; OSS only per license review |
| Reuse `engine/ml/` and `engine/backtest/confidence.py` before new code | `docs/strategy/MANAGER_PROMPT.md` | Gate report wraps `engine/ml/gate.py`; no new model stack |
| Honesty: report net-of-cost OOS; kill the 10% claim if it fails | `docs/strategy/MANAGER_PROMPT.md`, `research/hybrid/RESULTS.md` | The 10% claim is dead; docs and UI show the honest range only |
| No coding before plan approval | `docs/strategy/MANAGER_PROMPT.md` | Board stays PENDING until the user approves |
| Frozen contract before dispatch; disjoint write scopes; independent review per build WP | project-orchestrator | `plan_dag.py` exits 0; one contract; 7 reviews by non-authors |

## CAPABILITY MATRIX
| WP | needed capability | assigned skill/agent | fit | reason if generic over specialist |
|---|---|---|---|---|
| WP0 | Contract freeze | orchestrator | OK | Orchestrator-owned contract |
| WP1 | Python engine metrics | `lazy-senior-engineer` via engine-agent | CLOSE (7.78, top) | — |
| WP2 | Go API + PostgreSQL migration | `pessimistic-minimalist-backend` via backend-agent | CLOSE (8.83, top) | — |
| WP3 | Python ML/statistical gate report | `lazy-senior-engineer` via ml-agent | CLOSE (7.78) | No ML-statistics specialist in index; work is a pure-Python report over existing `gate.py` |
| WP4 | Angular UI cards | `pessimistic-minimalist-frontend-engineer` via frontend-agent | CLOSE (7.25) | Chose #2 over architecture-heavy `master-frontend-engineer` (11.69): smallest-change card work, not a frontend architecture redesign |
| WP5 | Example strategy + product docs | ADHOC documentation writer via qa-docs | ADHOC | `egm-style` is the top docs match but is read-only; no writable docs specialist exists |
| WP6 | Python worker param | `lazy-senior-engineer` via engine-agent | CLOSE (7.78, top) | — |
| WP7 | Go paper promotion + drift | `pessimistic-minimalist-backend` via backend-agent | CLOSE (8.83, top) | — |
| RV1, RV2, RV3, RV4, RV6, RV7 | Independent code review | `precision-code-reviewer` via reviewer-1/2/3 | CLOSE / STRONG | — |
| RV5 | Independent docs review | `egm-style` via reviewer-4 | STRONG (9.02, top) | — |
| WP8 | Integration verification | orchestrator | OK | Orchestrator-owned integration |

## WAVES AND WORK PACKAGES
| wave | WP | agent-id | depends_on | write_scope | state (mirror) | synced |
|---|---|---|---|---|---|---|
| 0 | WP0 | orchestrator | none | `.orchestrator/contracts/reality-promotion.md`, `contracts/openapi.yaml` | PENDING (contract doc FROZEN; OpenAPI additions due at dispatch) | n/a |
| 1 | WP1 | engine-agent | WP0 | `engine/metrics/**`, `engine/worker/consumer.py`, `engine/tests/test_metrics_reality.py` | PENDING | no |
| 1 | WP3 | ml-agent | WP0 | `engine/ml/promotion.py`, `engine/tests/test_promotion.py` | PENDING | no |
| 1 | WP4 | frontend-agent | WP0 | `web/src/app/features/backtests/**`, `web/src/app/features/paper/**`, `web/src/app/core/api/generated/**` | PENDING | no |
| 1 | WP5 | qa-docs | WP0 | `engine/examples/**`, `engine/docs/**`, `web/src/app/features/docs/**`, `docs/**`, `engine/pyproject.toml` | PENDING | no |
| 1 | WP6 | engine-agent | WP0 | `engine/worker/executor.py`, `engine/tests/test_slippage_param.py` | PENDING (starts after WP1) | no |
| 2 | WP2 | backend-agent | WP0, WP1, WP6 | `db/migrations/0025_*`, `api/internal/store/backtestresults/**`, `api/internal/httpx/backtest_results*.go`, `api/internal/httpx/backtest_sensitivity*.go`, `api/internal/backtest/sensitivity*.go`, `api/internal/mlpromote/**`, `api/internal/httpx/router.go`, `api/cmd/api/main.go` | PENDING | no |
| 2 | RV1 | reviewer-1 | WP1 | `.orchestrator/reviews/RV1/**` | PENDING | no |
| 2 | RV3 | reviewer-3 | WP3 | `.orchestrator/reviews/RV3/**` | PENDING | no |
| 2 | RV4 | reviewer-2 | WP4 | `.orchestrator/reviews/RV4/**` | PENDING | no |
| 2 | RV5 | reviewer-4 | WP5 | `.orchestrator/reviews/RV5/**` | PENDING | no |
| 2 | RV6 | reviewer-1 | WP6 | `.orchestrator/reviews/RV6/**` | PENDING | no |
| 3 | WP7 | backend-agent | WP2, WP3 | `db/migrations/0026_*`, `api/internal/store/paper/**`, `api/internal/httpx/paper.go`, `api/internal/httpx/paper_test.go`, `api/internal/paper/**` | PENDING | no |
| 3 | RV2 | reviewer-2 | WP2 | `.orchestrator/reviews/RV2/**` | PENDING | no |
| 4 | RV7 | reviewer-2 | WP7 | `.orchestrator/reviews/RV7/**` | PENDING | no |
| 5 | WP8 | orchestrator | RV1..RV7 | `.orchestrator/master-board.md` | PENDING | no |

## CONTRACTS
| name | version | path | status (DRAFT / FROZEN) |
|---|---|---|---|
| reality-promotion | 1 | `.orchestrator/contracts/reality-promotion.md` | FROZEN (doc); OpenAPI additions pending WP0 |

## RESOURCE REGISTRY
| resource (port, db, env key) | value or name | owner |
|---|---|---|
| Migration 0025 | `db/migrations/0025_reality_check.{up,down}.sql` | backend-agent |
| Migration 0026 | `db/migrations/0026_paper_promotion.{up,down}.sql` | backend-agent |
| Metric columns | `gross_pnl`, `total_charges`, `charges_pct_of_gross`, `capacity_notional` on `backtest_stock_metrics` | backend-agent |
| Promotion table | `backtest_promotions(backtest_run_id PK, report_json, passed, evaluated_at)` | backend-agent |
| Paper link | `paper_deployments.backtest_run_id`, `paper_deployments.drift_report_json` | backend-agent |
| Worker param | `params.slippage_ticks` (0/1/2; omitted = 0) | engine-agent |
| API routes | `/backtests/{run_id}/reality-check`, `/sensitivity`, `/promotion` (all under `/api/v1`) | backend-agent |
| Feature flag | `SS_REALITY_CHECK_ENABLED` (UI panels; default true in dev) | frontend-agent |
| Feature flag | `SS_PROMOTION_GATE_ENABLED` (API gate evaluation; default true) | backend-agent |
| Promotion command | `ML_PROMOTE_PYTHON` (default `../engine/.venv/bin/python`), `ML_PROMOTE_WORKDIR` (default `../engine`) | backend-agent |
| Promotion module | `python -m ml.promotion --predictions <uri> --model-version <v> --output <json>` | ml-agent |

## DIRECTIVES
| id | target agent | directive (HALT / RESUME / CHANGE) | detail | issued |
|---|---|---|---|---|
| — | — | — | No directives yet; no work dispatched | — |

## ARBITRATION LOG
<!-- append-only -->
- 2026-12-12T14:50:00Z A0 | action: prior completed board (rl-wiring) archived to `.orchestrator/archive/2026-12-04-rl-wiring/` before creating this board | evidence: prior board showed every WP COMPLETED and `done.txt` contained WP0/WP4 | decision: archive, do not delete | why: skill forbids regenerating over a live board and deleting without approval | directives: none
