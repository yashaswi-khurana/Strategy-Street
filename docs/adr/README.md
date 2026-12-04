# Architecture Decision Records (ADR) Index

| ADR | Title |
|---|---|
| [0002](0002-symbol-vs-instrument-key.md) | Symbol vs. Instrument Key Identification |
| [0003](0003-numeric-vs-float.md) | NUMERIC(12,4) Fixed-Point Storage vs. float64 Python Computation |
| [0004](0004-bucket-origins.md) | Bucket Origins, Continuous Aggregate Refresh Policies & Retention Lifecycle |
| [0005](0005-session-boundaries.md) | Market Session Boundaries, Deterministic Bar-Close & Read-Time Missing-Bar Policy |
| [0006](0006-adjustment-method.md) | Corporate Actions Backward Adjustment & Dividend Method |
| [0007](0007-token-storage.md) | Upstox OAuth2 Daily Token Lifecycle & Storage |
| [0008](0008-rate-limit-budget.md) | Upstox Historical REST Rate-Limit Budget, Priority Queue & Nightly Backfill Math |
| [0009](0009-backfill-scope.md) | Backfill Scope, Canonical `candles_1m` Target, Gap Detection & Scheduler Resilience |
| [0014](0014-numeric-libraries-whitelist.md) | Numeric Libraries Whitelist for Sandboxed Strategies |
| [0015](0015-sandbox-isolation.md) | Ephemeral Strategy Sandbox Isolation & Threat Model |
| [0016](0016-cost-model-assumptions.md) | Indian Cost Model Assumptions & Precision Boundaries |
| [0018](0018-execution-model.md) | Vectorized Backtest Execution Model |
| [0019](0019-walkforward-semantics.md) | Point-in-Time Execution & Walk-Forward Validation Semantics |
| [0020](0020-grpc-vs-streams.md) | Redis Streams (Default Queue) vs gRPC EngineService |
| [0024](0024-sector-scoring.md) | Sector Composite Scoring, Normalisation & Minimum-Sample Rules |
| [0025](0025-deployment-states.md) | Paper Deployment State Machine & Config Snapshotting |
| [0026](0026-fill-model.md) | Deterministic Paper-Trading Fill Model & Stated Limitations |
| [0027](0027-risk-priority.md) | Risk Guard Rule Priority, Resize vs Reject & Intrabar Ambiguity |
| [0028](0028-determinism-contract.md) | Paper-Trading Determinism Contract & Replay Gate |
| [0029](0029-frontend-state.md) | Frontend State Management & Intent-Based WebSocket Architecture |
| [0030](0030-backtest-cold-data-budget.md) | Backtest Data Source, DB-First Reads & Cold-Run Budget |
| [0031](0031-pinned-dataset-replay.md) | Pinned Dataset Replay (`source=pin&hash=...`) — Future Design |
| [0032](0032-hybrid-db-upstox-serving.md) | Hybrid TimescaleDB + Upstox Candle Serving |
| [0033](0033-confidence-model-gate.md) | Calibrated Confidence Model & Overfitting Promotion Gate |
