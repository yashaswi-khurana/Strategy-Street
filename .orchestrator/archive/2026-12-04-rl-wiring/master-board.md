# MASTER BOARD
<!-- owner: orchestrator. Workers read only. Status columns are mirrors of worker logs; logs are the truth for agent state. -->
- updated: 2026-12-04T12:38:30Z
- stale_after_minutes: 15

## OBJECTIVE
Wire HybridPolicy/model_version, gRPC strategy_id, FileStrategyRLStore locking, and RL metadata persistence into the backtest worker and engine.

## REQUIREMENTS
| id | requirement | acceptance | covered_by |
|---|---|---|---|
| R1 | HybridPolicy and model_version wired in WarmJobExecutor | When params.model_version is set, executor loads TabularPolicy from ModelRegistry and passes HybridPolicy to backtest.vectorized.run; missing model raises explicit job error; unit test passes | WP3 |
| R2 | gRPC BacktestJob propagates strategy_id | contracts/jobs.proto includes strategy_id=13, make proto regenerates Go/Python stubs cleanly, grpc_client.go sends StrategyID, grpc_server.py _job_proto_to_dict extracts strategy_id; Go and Python tests pass | WP1 |
| R3 | FileStrategyRLStore is concurrency-safe across workers | FileStrategyRLStore uses fcntl.flock locking around read-modify-write so concurrent updates for the same strategy_id never lose updates; concurrent unit test passes | WP2 |
| R4 | RL runtime and hybrid metadata persisted in worker output | WarmJobExecutor preserves rl_runtime/hybrid_* metadata from BacktestResult.meta into ExecutedJob.rl_meta and trades.json; unit test passes | WP3 |

## CONSTRAINTS
| rule | source | effect on plan |
|---|---|---|
| Read target, tests, callers before editing | gravitas-invariants.md | Every worker must inspect target + tests before modifying |
| Smallest complete change | ponytail/AGENTS.md | No unrequested abstractions or wrappers; keep existing interfaces |
| Independent review per build WP | project-orchestrator | reviewer-1 (precision-code-reviewer) reviews WP1, WP2, WP3 |
| Disjoint write scopes in parallel wave | project-orchestrator | WP1, WP2, WP3 have zero overlapping write paths |

## CAPABILITY MATRIX
| WP | needed capability | assigned skill/agent | fit (OK / ADHOC / GAP) | reason if generic over specialist |
|---|---|---|---|---|
| WP0 | Contract Freeze | orchestrator | OK | Orchestrator-owned contract |
| WP1 | Go gRPC + Protobuf + Python server | `self` + `pessimistic-minimalist-backend` | OK | Top Go/backend skill (`CLOSE` 2.95) |
| WP2 | Python RL runtime file locking | `self` + `gravitas` | OK | Top Python/reliability skill (`STRONG` 5.28) |
| WP3 | Python worker HybridPolicy & metadata | `self` + `gravitas` | OK | Top Python/reliability skill (`STRONG` 5.28) |
| RV1..3 | Independent Code Review | `self` + `precision-code-reviewer` | OK | Top code/security review skill (`CLOSE` 9.24) |
| WP4 | Integration & Final Verification | orchestrator | OK | Orchestrator-owned integration |

## WAVES AND WORK PACKAGES
| wave | WP | agent-id | depends_on | write_scope | state (mirror) | synced |
|---|---|---|---|---|---|---|
| 0 | WP0 | orchestrator | none | `.orchestrator/contracts/rl-wiring.md` | COMPLETED | yes |
| 1 | WP1 | proto-go-engineer | WP0 | `contracts/jobs.proto`, `api/internal/queue/pb/**`, `api/internal/queue/grpc_client.go`, `api/internal/queue/queue_test.go`, `engine/worker/pb/**`, `engine/worker/grpc_server.py` | COMPLETED | yes |
| 1 | WP2 | rl-runtime-engineer | WP0 | `engine/rl/runtime.py`, `engine/tests/test_rl_runtime.py` | COMPLETED | yes |
| 1 | WP3 | worker-rl-engineer | WP0 | `engine/worker/executor.py`, `engine/worker/consumer.py`, `engine/tests/test_worker_rl_wiring.py` | COMPLETED | yes |
| 2 | RV1 | reviewer-1 | WP1 | `.orchestrator/reviews/RV1/**` | COMPLETED (PASS) | yes |
| 2 | RV2 | reviewer-1 | WP2 | `.orchestrator/reviews/RV2/**` | COMPLETED (PASS) | yes |
| 2 | RV3 | reviewer-1 | WP3 | `.orchestrator/reviews/RV3/**` | COMPLETED (PASS) | yes |
| 3 | WP4 | orchestrator | RV1, RV2, RV3 | `.orchestrator/master-board.md` | COMPLETED | yes |

## CONTRACTS
| name | version | path | status (DRAFT / FROZEN) |
|---|---|---|---|
| rl-wiring | 2 | `.orchestrator/contracts/rl-wiring.md` | FROZEN |

## RESOURCE REGISTRY
| resource (port, db, env key) | value or name | owner |
|---|---|---|
| Proto field | `BacktestJob.strategy_id = 13` | proto-go-engineer |
| RL lockfile | `<RL_STATE_DIR>/<strategy_id>.json.lock` | rl-runtime-engineer |
| Artifact field | `trades.json["rl_meta"]` | worker-rl-engineer |

## DIRECTIVES
| id | target agent | directive (HALT / RESUME / CHANGE) | detail | issued |
|---|---|---|---|---|
| D1 | proto-go-engineer | CHANGE | Use field tag `13` (`string strategy_id = 13;`) in `contracts/jobs.proto` per `rl-wiring` v2 | 2026-12-04T12:34:30Z |

## ARBITRATION LOG
<!-- append-only -->
- 2026-12-04T12:34:30Z A1 | conflict: tag 12 already used by `JobLimits limits` in `contracts/jobs.proto` | evidence: `proto-go-engineer` blocker in `.orchestrator/logs/proto-go-engineer.state.md` | decision: bump `rl-wiring` to v2 with `string strategy_id = 13;` | why: preserves wire compatibility and avoids duplicate proto tag | directives: D1
