# Multi-Source Training + Train Button
**Date:** 2026-12-04 | **Status:** Done | **Footprint:** Medium

## Goal & Done Criteria
Train the full decision policy from backtest, paper and actual-trade exports,
and expose a **Train** button in the ML controls that starts an offline job and
shows its status.

## Non-Goals (YAGNI Fence)
- No online learning during a backtest or live request.
- No live broker adapter; `actual` is unavailable until real trade data exists.
- No silent DB scraping: each source is an explicit SS-045-compatible export.

## Data / Type Design
- `rl.train_sources.train_from_sources(backtest, paper, actual, ...)` — concat,
  dedupe by timestamp, rebuild purged folds, train/gate, record per-source row
  counts and combined dataset hash.
- Go `mltrain.Trainer` job state: `running|passed|rejected|failed`, sources,
  output, artifact manifest.
- API: `POST /api/v1/ml/train` (202 job), `GET /api/v1/ml/train/{job_id}`.
- Angular `MlTrainService` + source checkboxes + Train/Refresh buttons.

## Approach & Trade-offs
The API starts a fixed Python command (`rl.train_sources`) with configured
dataset paths; it never accepts an arbitrary shell command. The job runs in a
background context so it survives the HTTP response. The UI shows the job id and
status; a rejected policy is a normal `rejected` status, not an error.
Alternative (train synchronously in the request) rejected: training is long and
would block the API.

## Edge Cases & Failure Modes
| # | Scenario | Expected Behaviour | Test |
|---|----------|--------------------|------|
| 1 | no sources selected | 422, button disabled | component test |
| 2 | source path unset | 422 `source dataset is not configured` | `TestStartRequiresConfiguredSource` |
| 3 | unknown source | 400 | same |
| 4 | training rejected | job `rejected`, no artifact | trainer status test |
| 5 | HTTP response returns | job keeps running | background context |
| 6 | source overlap | dedupe by timestamp | train_sources test |
| 7 | actual unavailable | clear 422 / disabled until live | docs |

## Principles Check
| Principle | Applies? | Decision |
|-----------|----------|----------|
| DRY | yes | Reuses `train_decision_policy`, registry, artifact hash |
| Worst case | yes | Fixed command, source allow-list, max body, job status |
| Scalability | yes | Async job; in-memory job registry (single process) |
| Performance | yes | Training off the request path |
| Async | yes | Subprocess + job status |
| Fault tolerance | yes | Failed/rejected status; no artifact on rejection |
| Degradation | yes | Missing source is explicit; paper-only actual |
| CAP | no | Local single-process trainer |
| Checks | yes | pytest, ruff, mypy, go test, Karma |

## Task Breakdown
- [x] T1: Multi-source Python trainer.
- [x] T2: Async trainer + API endpoints.
- [x] T3: Angular Train button/status.
- [x] T4: Tests + docs.

## Requirement Traceability
| Requirement | Verification |
|-------------|--------------|
| Backtest source | `test_train_from_sources` |
| Paper source | same |
| Actual source (available path) | source config + counts |
| Train button | component test posts sources |
| Job status | Go trainer + Angular status |
| No online learning | training is a separate subprocess |

## Blast Radius, Risks & Rollback
- **Risk:** arbitrary command execution -> **Mitigation:** fixed Python module,
  allow-listed sources, no user command/args.
- **Risk:** training blocks API -> **Mitigation:** async subprocess.
- **Rollback:** endpoint/button are additive; existing backtest path untouched.
