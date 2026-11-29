# ADR 0025: Paper Deployment State Machine & Config Snapshotting

- **Status:** Accepted
- **Date:** 2026-11-29
- **Milestone:** 4 — Paper trading (SS-025)

## Context

A paper deployment represents a live simulated trading unit combining an immutable `strategy_version_id`, `stock_id`, `timeframe`, virtual wallet, and position-sizing rules. Multiple subsystems depend on its lifecycle:

1. **Market Data Subscription Hub (SS-012)** subscribes/unsubscribes based on `DeploymentActivated` / `DeploymentKilled` events.
2. **Paper Execution Engine (SS-026)** warms up candle history on activation, halts new entries while paused, and force-flattens on kill.
3. **Analytics & Audit Trail** compares live paper win rates (`paper_deployments.win_rate_pct`) against backtest win rates. Silent restarts of a killed deployment would corrupt historical win-rate attribution.

## Decision

### 1. Four-State Lifecycle (`DRAFT → ACTIVE ⇄ PAUSED → KILLED`)

```text
DRAFT  ──activate──▶ ACTIVE ──pause──▶ PAUSED
  │                     │                 │
  └───────kill──────────┴──────kill───────┴──▶ KILLED (terminal)
```

Legal transitions:
- `DRAFT → ACTIVE`, `DRAFT → KILLED`
- `ACTIVE → PAUSED`, `ACTIVE → KILLED`
- `PAUSED → ACTIVE`, `PAUSED → KILLED`
- `KILLED → *`: **forbidden** (terminal state; users must create a new deployment to restart).

All other pairs (including self-transitions such as `ACTIVE → ACTIVE`) are rejected with `409 Conflict` naming both `current_state` and `attempted_state`.

### 2. Concurrency & Database Enforcement

State transitions are enforced at **two layers**:
1. **Transaction with `SELECT ... FOR UPDATE`**: `PostgresStore.transition` locks the `paper_deployments` row before checking `CanTransition` and issuing `UPDATE`. Under concurrent `activate` calls, exactly one caller observes `DRAFT → ACTIVE` and commits; the second observes `ACTIVE → ACTIVE` and receives `409 Conflict`, preventing duplicate `DeploymentActivated` events.
2. **PostgreSQL `BEFORE UPDATE OF status` Trigger** (`enforce_paper_deployment_transition`): prevents illegal status mutations even from out-of-band SQL updates.
3. **Partial Unique Index** (`idx_paper_deployments_one_active` on `(strategy_version_id, stock_id, timeframe) WHERE status = 'ACTIVE'`): guarantees at most one `ACTIVE` deployment per tuple to avoid double-counting.

Lifecycle events (`DeploymentActivated`, `DeploymentPaused`, `DeploymentResumed`, `DeploymentKilled`) are published on `paper.EventBus` **only after `tx.Commit` succeeds**.

### 3. Config Snapshotting

At creation (`POST /api/v1/paper-trading/deploy`), `paper_deployments` snapshots:
- `cost_config_version`
- `slippage_config_json`
- `risk_config_json`

Subsequent changes to global platform defaults never mutate an existing deployment's cost, slippage, or risk behaviour.

### 4. Per-User Guardrails & Idempotent Wallet Mutations

- Minimum initial capital: `₹10,000` (`422` below floor).
- Per-user active deployment count cap and notional capital budget across non-`KILLED` deployments prevent unbounded simulated portfolio inflation.
- All wallet mutations flow through `PostgresStore.ApplyFill`, keyed by `(deployment_id, fill_id)` in `paper_wallet_fills` (`ON CONFLICT DO NOTHING`) so duplicate fill deliveries are idempotent.
