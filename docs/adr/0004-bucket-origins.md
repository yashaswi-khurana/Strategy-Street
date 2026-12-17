# ADR 0004: Bucket Origins, Continuous Aggregate Refresh Policies & Retention Lifecycle

## Status
Accepted

## Amendment History
- **2026-12-01 (SS-035):** Extended raw retention to 1825 days for `candles_1m` and 35 days for `candles_1s` via [`0019_retention_extend.up.sql`](../../db/migrations/0019_retention_extend.up.sql), and added dataset provenance columns to `backtest_stock_metrics` via [`0020_data_provenance.up.sql`](../../db/migrations/0020_data_provenance.up.sql). Chunk interval (1 day) and compression policies are unchanged.
- **2026-12-03 (SS-044):** Serving/backfill interaction documented in [ADR 0032](0032-hybrid-db-upstox-serving.md). Retention horizons are unchanged: 1825 days (1m) / 35 days (1s); CAGGs remain permanent.
- **2026-12-17:** Added `candles_3m` via [`0025_add_3m_timeframe.up.sql`](../../db/migrations/0025_add_3m_timeframe.up.sql); total timeframes became 14. Existing history can be materialized with `make cagg-repair TF=3m`.

## Context
Strategy Street stores and serves market data across 14 distinct timeframes:
- Raw Hypertables: `candles_1s`, `candles_1m`
- Intraday Continuous Aggregates (from `candles_1m`): `candles_3m`, `candles_5m`, `candles_10m`, `candles_15m`, `candles_30m`, `candles_1h`, `candles_3h`
- Session-aligned Daily Continuous Aggregate (from `candles_1m`): `candles_1d`
- Macro Calendar Continuous Aggregates (from `candles_1d`): `candles_15d`, `candles_1mo`, `candles_6mo`, `candles_1y`

### The Problem: UTC vs. Wall-Clock Alignment
In PostgreSQL and TimescaleDB, the default origin for `time_bucket(INTERVAL, TIMESTAMPTZ)` is the UTC Unix epoch (`1970-01-01 00:00:00Z`). 
Because Indian Standard Time (IST) is UTC+05:30 with no Daylight Saving Time, relying on UTC origins produces severe misalignments for National Stock Exchange (NSE) trading hours (09:15 to 15:30 IST):
1. **1-Hour Buckets**: With UTC or 00:00 IST origin, hourly buckets fall on `09:00:00`, `10:00:00`, etc. The first bar of the day (09:15 to 10:00) contains only 45 minutes of trading activity, distorting volume and indicator profiles.
2. **10-Minute & 30-Minute Buckets**: 09:15 is not a multiple of 10 or 30 minutes from midnight (555 minutes from midnight = 55.5 x 10m, 18.5 x 30m). A 00:00 origin generates a 09:10-09:20 bar with only 5 minutes of data.
3. **Daily Buckets**: A midnight UTC or midnight IST origin chops intraday sessions or fails to cleanly align with the 09:15 market opening.
4. **Hierarchical Continuous Aggregates**: TimescaleDB 2.15 requires that continuous aggregates built over other continuous aggregates (e.g. `candles_15d`, `candles_1mo`, `candles_6mo`, `candles_1y` derived from `candles_1d`) share the exact same `origin` timestamp.

## Decision

### 1. Unified Bucket Origin Constant
All continuous aggregates across the entire platform use the unified bucket origin:
```sql
TIMESTAMPTZ '2015-01-01 09:15:00+05:30'  -- Equivalent to '2015-01-01 03:45:00Z'
```
This origin satisfies four simultaneous criteria:
1. **Wall-clock 09:15 IST anchor**: Hourly bars land on `09:15`, `10:15`, `11:15`, `12:15`, `13:15`, `14:15`, `15:15` IST.
2. **Session-enclosed Daily bars**: Intraday trading hours (09:15 to 15:30) fall completely within the `[09:15:00, next_day 09:15:00)` interval. Every daily bar's volume is guaranteed to equal the sum of its exactly 375 one-minute bars with zero overnight contamination.
3. **Integer Multiples**: The interval between `1970-01-01 09:15:00+05:30` and `2015-01-01 09:15:00+05:30` is exactly 16,436 days. Because $16436 \equiv 0 \pmod{1}$, $16436 \times 24 \equiv 0 \pmod{1}$, and $16436 \times 24 \times 60 \equiv 0 \pmod{5, 10, 15, 30}$, this anchor is mathematically identical to `1970-01-01 09:15:00+05:30` for all intraday and daily buckets while also providing an explicit, clean modern anchor for 15-day buckets.
4. **Hierarchical Cagg Compatibility**: `candles_1d` and all macro rollups (`candles_15d`, `candles_1mo`, `candles_6mo`, `candles_1y`) share this identical origin, permitting TimescaleDB hierarchical continuous aggregates without origin mismatch errors.

### 2. Timeframe-to-Relation Resolution in Go
The Go candle repository resolves any `Timeframe` enum directly to its database relation name via `Timeframe.TableName()` and `Timeframe.RelationName()`:
- `1s` $\rightarrow$ `candles_1s`
- `1m` $\rightarrow$ `candles_1m`
- `3m` $\rightarrow$ `candles_3m`
- `5m` $\rightarrow$ `candles_5m`
- `10m` $\rightarrow$ `candles_10m`
- `15m` $\rightarrow$ `candles_15m`
- `30m` $\rightarrow$ `candles_30m`
- `1h` $\rightarrow$ `candles_1h`
- `3h` $\rightarrow$ `candles_3h`
- `1d` $\rightarrow$ `candles_1d`
- `15d` $\rightarrow$ `candles_15d`
- `1mo` $\rightarrow$ `candles_1mo`
- `6mo` $\rightarrow$ `candles_6mo`
- `1y` $\rightarrow$ `candles_1y`

`IsWritable()` strictly forbids application writes to continuous aggregates (`3m` through `1y`). The database engine autonomously maintains higher timeframes via refresh policies.

### 3. Continuous Aggregate Refresh Windows
All refresh policies are declared in `db/migrations/0004_policies.up.sql`:

| View | Source | Bucket Interval | Schedule Interval | `start_offset` | `end_offset` | Refresh Window Span |
|---|---|---|---|---|---|---|
| `candles_3m` | `candles_1m` | 3 min | 1 min | 2 hours | 1 min | 40 buckets |
| `candles_5m` | `candles_1m` | 5 min | 1 min | 2 hours | 1 min | 24 buckets |
| `candles_10m` | `candles_1m` | 10 min | 2 min | 4 hours | 1 min | 24 buckets |
| `candles_15m` | `candles_1m` | 2 min | 6 hours | 1 min | 24 buckets |
| `candles_30m` | `candles_1m` | 30 min | 5 min | 12 hours | 1 min | 24 buckets |
| `candles_1h` | `candles_1m` | 1 hour | 10 min | 24 hours | 1 min | 24 buckets |
| `candles_3h` | `candles_1m` | 3 hours | 15 min | 3 days | 1 min | 24 buckets |
| `candles_1d` | `candles_1m` | 1 day | 1 hour | 7 days | 1 hour | 7 buckets |
| `candles_15d` | `candles_1d` | 15 days | 1 day | 60 days | 1 day | 4 buckets |
| `candles_1mo` | `candles_1d` | 1 month | 1 day | 90 days | 1 day | ~3 buckets |
| `candles_6mo` | `candles_1d` | 6 months | 1 day | 500 days | 1 day | > 2 buckets |
| `candles_1y` | `candles_1d` | 1 year | 1 day | 1000 days | 1 day | > 2 buckets |

`end_offset => INTERVAL '1 minute'` ensures the currently open unclosed minute bar is not locked or partially baked into higher aggregates, while keeping refresh latency under 60 seconds.

### 4. Compression & Retention Policies
Aligned with architectural specification §5.2:

| Relation | Type | Compression Policy | Retention Policy | Notes |
|---|---|---|---|---|
| `candles_1s` | Hypertable | 7 days | 35 days (SS-035) | High-velocity raw tick aggregate; extended from 7 days by 0019 |
| `candles_1m` | Hypertable | 30 days | 1825 days / 5 years (SS-035) | Raw minute bars backing 5-year backtests and corporate-action write-back |
| `candles_3m` | Cont. Aggregate | 90 days | None (Permanent) | Segmentby `stock_id`, Orderby `bucket_time DESC` |
| `candles_5m` | Cont. Aggregate | 90 days | None (Permanent) | Segmentby `stock_id`, Orderby `bucket_time DESC` |
| `candles_10m` | Cont. Aggregate | 90 days | None (Permanent) | Segmentby `stock_id`, Orderby `bucket_time DESC` |
| `candles_15m` | Cont. Aggregate | 90 days | None (Permanent) | Segmentby `stock_id`, Orderby `bucket_time DESC` |
| `candles_30m` | Cont. Aggregate | 180 days | None (Permanent) | Segmentby `stock_id`, Orderby `bucket_time DESC` |
| `candles_1h` | Cont. Aggregate | None | None (Permanent) | Standard indexed |
| `candles_3h` | Cont. Aggregate | None | None (Permanent) | Standard indexed |
| `candles_1d`..`1y` | Cont. Aggregate | None | None (Permanent) | Permanent uncompressed daily and macro series |

Raw retention is amended by [`db/migrations/0019_retention_extend.up.sql`](../../db/migrations/0019_retention_extend.up.sql), which drops the two 0004 retention policies with `if_exists => true` and re-adds them at the new horizons. Its `.down.sql` restores 30 days / 7 days. Compression policies are explicitly untouched.

### 5. Extended Raw Retention, Storage Budget & Dataset Provenance (SS-035)

#### 5.1 Retention horizons

| Relation | Chunk interval | Compression | Retention | Rationale |
|---|---|---|---|---|
| `candles_1m` | 1 day | 30 days | **1825 days (5 years)** | Maximum supported backtest lookback and corporate-action write-back source |
| `candles_1s` | 1 day | 7 days | **35 days (5 weeks)** | Bounded tick history for replay, debugging and short-horizon validation |
| `candles_3m`..`candles_1y` | 1 day | per 0004 | None (permanent) | Derived series already retained indefinitely |

The 1-day chunk interval from 0002 is unchanged. Keeping chunks at 1 day preserves cheap chunk exclusion and lets retention drop whole days atomically.

#### 5.2 Storage estimate

For 500 NSE stocks over 5 years of 1-minute bars, assuming 375 bars per session and ~250 sessions per year:

- 500 stocks × 5 years × 375 bars/day × 250 days/year ≈ **234 million rows** in `candles_1m`.
- At typical TimescaleDB compressed widths of ~25–45 bytes/row, steady state is **~5–10 GB** after the 30-day compression policy applies.

The 35-day `candles_1s` window is bounded separately: roughly 22,500 seconds per session × ~25 sessions × 500 stocks ≈ 280 million rows, or **~3–7 GB compressed** at ~10–25 bytes/row. These are planning estimates; measure the real footprint with `hypertable_size()` and set `DB_DISK_BUDGET_BYTES` from the actual volume/quota. The `DatabaseDiskHigh` alert fires when `db_disk_usage_ratio > 0.80` for 5 minutes, i.e. above 80% of that budget.

#### 5.3 Why write-back needs the raw bars

Corporate actions (splits, bonuses) require restating historical adjusted OHLC (`is_adjusted`, `ca-recompute`). Recomputing an adjustment factor for a stock whose history spans years needs the raw 1-minute bars for that entire horizon, not just the last 30 days. Five years matches the backtest lookback, so write-back can rebuild adjusted series and re-derive the continuous aggregates without re-downloading history from the provider. The 1-second window is for replay/debug only and is not a write-back source.

Write-back must **not** run inside a migration. After an operator applies adjustment, continuous aggregates are brought current by the existing refresh policies (or an explicit operator-triggered `refresh_continuous_aggregate`); the retention migration only changes policy horizons.

#### 5.4 Dataset provenance

[`db/migrations/0020_data_provenance.up.sql`](../../db/migrations/0020_data_provenance.up.sql) adds four nullable/defaulted columns to `backtest_stock_metrics`:

| Column | Type | Purpose |
|---|---|---|
| `data_source` | `TEXT NOT NULL DEFAULT ''` | Provider/feed identifier (for example `upstox`) |
| `data_as_of` | `TIMESTAMPTZ` | Freshness of the input dataset at run time; `NULL` for legacy rows |
| `dataset_hash` | `TEXT NOT NULL DEFAULT ''` | Deterministic hash of the exact input bars used |
| `dataset_uri` | `TEXT NOT NULL DEFAULT ''` | Pointer to the archived dataset/snapshot |

Together they make a stored result reproducible: the same strategy version, parameters and `dataset_hash`/`dataset_uri` should reproduce the same metrics. Legacy rows keep the empty-string defaults and a `NULL` `data_as_of` so the migration is non-destructive and online.

## Consequences
- **Positive**:
  - Live ingestion writes once to `candles_1m` (and `candles_1s`); all 11 higher timeframes update automatically with zero application write amplification.
  - Backtest queries reading `candles_1h` or `candles_1d` execute orders of magnitude faster without ad-hoc group-by calculations.
  - 1h bars land cleanly at 09:15, 10:15, etc., matching trader expectations and charting libraries.
  - Disk consumption is bounded by automated chunk compression and the 5-year / 35-day raw retention horizons.
  - Five years of raw 1m bars support corporate-action write-back and the full backtest lookback without provider re-ingestion.
  - Provenance columns let any stored backtest metric be traced back to the exact dataset that produced it.
- **Negative / Operational Considerations**:
  - Continuous aggregate definitions must be dropped and recreated if aggregation SQL logic changes.
  - Test suite must use `CALL refresh_continuous_aggregate(...)` to force immediate synchronization during deterministic integration tests.
  - `candles_1m` now grows to roughly 5–10 GB for 500 stocks over 5 years; capacity planning must include this and the `DB_DISK_BUDGET_BYTES` budget / 80% disk alert documented in the runbook.
  - Applying 0019 recreates the retention background jobs with new job IDs; operators should verify `drop_after` values (1825 days / 35 days) after deploying, and the `.down.sql` restores 30 days / 7 days.
  - Provenance is only populated for runs executed after 0020; legacy rows carry empty defaults and cannot be retroactively hashed.

