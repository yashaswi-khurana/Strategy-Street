# ADR 0031: Pinned Dataset Replay (`source=pin&hash=...`) — Future Design

## Status
Proposed (SS-042 design note; replay is **not implemented**)

## Context
SS-042 pins the exact bars used by a backtest as a content-addressed JSON object
at `datasets/{sha256}.json` and stores `dataset_hash` / `dataset_uri` on each
`backtest_stock_metrics` row. Re-running a backtest today re-reads the DB/vendor
and can differ if data or adjustments changed. A deterministic replay mode would
re-execute against the archived bars instead.

## Proposed contract (not built)
`GET /api/v1/candles/{symbol}?source=pin&hash={sha256}`:

1. Reject malformed hashes (`400 invalid_hash`; 64 lowercase hex chars).
2. Look up `datasets/{hash}.json`; `404 dataset_not_found` if absent.
3. Recompute the canonical bar hash from the artifact and require it to equal
   `hash` (`409 dataset_hash_mismatch` on corruption).
4. Return the artifact bars with `source="pin"`, `dataset_hash`, `dataset_uri`,
   and `data_as_of` from the stored bars/request.
5. Never call the DB/vendor, never pin again, and never trigger backfill.

Engine/normal backtest flows would opt in with `source=pin&hash=<row.dataset_hash>`
when a run is marked as a replay. The existing `source=db|auto|upstox` parser
stays unchanged until this lands.

## Why this shape
- Content addressing makes the artifact immutable and naturally deduped.
- Recomputing the hash on read detects truncated/tampered artifacts.
- Replay bypasses live-provider drift, which is the point of provenance.
- No schema change is needed: `dataset_hash`/`dataset_uri` already identify the
  snapshot per stock result.

## Risks to resolve before implementing
- Artifact retention/GC must never delete a dataset referenced by a run.
- Large 1m snapshots need the raised dataset-store size cap (256 MiB) and a
  presigned/local read path compatible with the deployment's blob backend.
- Multi-stock runs need a per-symbol hash map, not one run-level hash.
- Corporate-action adjustment must be applied before hashing (it already is in
  the SS-042 pin path), so replay is adjustment-stable by construction.
