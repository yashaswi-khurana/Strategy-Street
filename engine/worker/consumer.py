"""Redis Streams producer and consumer group worker for backtest jobs."""

from __future__ import annotations

import json
import os
import threading
import time
import urllib.request
import uuid
from dataclasses import dataclass
from typing import Any

import redis

from .executor import ExecutedJob, WarmJobExecutor, resolve_api_url
from .stats import WorkerStatsTracker

STREAM_JOBS = "jobs:backtest"
STREAM_DEAD = "jobs:dead"
PROGRESS_PREFIX = "jobs:progress:"
RESULT_PREFIX = "jobs:result:"
PENDING_PREFIX = "jobs:pending:"
CANCEL_PREFIX = "cancel:"
ATTEMPTS_HASH = "jobs:attempts"
RUN_META_PREFIX = "jobs:run_meta:"

DEFAULT_GROUP = "engine-workers"
DEFAULT_RESULT_TTL_SECONDS = 86_400  # 24h
DEFAULT_MAX_RETRIES = 3
DEFAULT_CLAIM_TIMEOUT_MS = 5_000
DEFAULT_MAX_STREAM_LEN = 10_000
DEFAULT_PROGRESS_MAXLEN = 1_000


def progress_key(run_id: str) -> str:
    return f"{PROGRESS_PREFIX}{run_id}"


def result_key(job_id: str) -> str:
    return f"{RESULT_PREFIX}{job_id}"


def pending_key(run_id: str) -> str:
    return f"{PENDING_PREFIX}{run_id}"


def cancel_key(run_id: str) -> str:
    return f"{CANCEL_PREFIX}{run_id}"


@dataclass(frozen=True, slots=True)
class WorkerConfig:
    """Configuration for RedisStreamsWorker."""

    stream_name: str = STREAM_JOBS
    dead_stream: str = STREAM_DEAD
    group_name: str = DEFAULT_GROUP
    consumer_name: str = ""
    claim_timeout_ms: int = DEFAULT_CLAIM_TIMEOUT_MS
    max_retries: int = DEFAULT_MAX_RETRIES
    result_ttl_seconds: int = DEFAULT_RESULT_TTL_SECONDS
    block_ms: int = 200
    batch_size: int = 1
    progress_throttle_seconds: float = 1.0
    progress_maxlen: int = DEFAULT_PROGRESS_MAXLEN
    max_stream_len: int = DEFAULT_MAX_STREAM_LEN


def _active_depth(
    client: redis.Redis[Any], stream_name: str, group_name: str
) -> int:
    """Count pending plus undelivered jobs, ignoring acked stream history."""
    try:
        groups = client.xinfo_groups(stream_name)  # type: ignore[no-untyped-call]
    except redis.ResponseError:
        return int(client.xlen(stream_name))
    for raw_group in groups:
        group = _decode_map(raw_group)
        if group.get("name") != group_name:
            continue
        lag = group.get("lag")
        if lag is None:
            return int(client.xlen(stream_name))
        return int(group.get("pending") or 0) + int(lag)
    return int(client.xlen(stream_name))


def enqueue_job(
    client: redis.Redis[Any],
    job: dict[str, Any],
    *,
    stream_name: str = STREAM_JOBS,
    max_stream_len: int = DEFAULT_MAX_STREAM_LEN,
    block_on_backpressure: bool = True,
    backpressure_timeout_s: float = 5.0,
    group_name: str = DEFAULT_GROUP,
) -> str:
    """Enqueue a BacktestJob onto Redis Streams with optional backpressure."""
    deadline = time.monotonic() + backpressure_timeout_s
    while _active_depth(client, stream_name, group_name) >= max_stream_len:
        if not block_on_backpressure or time.monotonic() >= deadline:
            raise RuntimeError(
                f"Stream {stream_name!r} reached backpressure limit ({max_stream_len})"
            )
        time.sleep(0.05)

    run_id = str(job["run_id"])
    job_id = str(job["job_id"])
    client.sadd(pending_key(run_id), job_id)
    payload = json.dumps(job, separators=(",", ":"))
    msg_id = client.xadd(stream_name, {"payload": payload})
    return str(msg_id)


def _decode_field(val: Any) -> str:
    if isinstance(val, bytes):
        return val.decode("utf-8")
    return str(val)


def _decode_map(raw: dict[Any, Any]) -> dict[str, str]:
    return {_decode_field(k): _decode_field(v) for k, v in raw.items()}


def build_metric_payload(job: dict[str, Any], outcome: ExecutedJob) -> dict[str, Any]:
    """Build the /internal/runs/{run_id}/metrics payload, including provenance."""
    metrics = outcome.metrics or {}
    payload: dict[str, Any] = {
        "stock_id": int(job.get("stock_id") or 0),
        "symbol": str(job.get("symbol") or ""),
        "timeframe": str(job.get("timeframe") or "5m"),
        "params": job.get("params") or {},
        "rules_version": str(job.get("rules_version") or "1.0.0"),
        "cost_config_version": str(job.get("cost_config_version") or "v1"),
        "total_trades": int(metrics.get("total_trades") or 0),
        "win_rate_pct": float(metrics.get("win_rate_pct") or 0.0),
        "net_pnl": float(metrics.get("net_pnl") or 0.0),
        "return_pct": float(metrics.get("return_pct") or 0.0),
        "profit_factor": float(metrics.get("profit_factor") or 0.0),
        # Engine metrics use short keys (sharpe/sortino/calmar); the API's
        # StockMetric fields are *_ratio. Accept both for custom handlers.
        "sharpe_ratio": float(
            metrics.get("sharpe", metrics.get("sharpe_ratio")) or 0.0
        ),
        "sortino_ratio": float(
            metrics.get("sortino", metrics.get("sortino_ratio")) or 0.0
        ),
        "calmar_ratio": float(
            metrics.get("calmar", metrics.get("calmar_ratio")) or 0.0
        ),
        "max_drawdown_pct": float(metrics.get("max_drawdown_pct") or 0.0),
        "expectancy": float(metrics.get("expectancy") or 0.0),
        "cagr": float(metrics.get("cagr") or 0.0),
        "avg_holding_period": float(metrics.get("avg_holding_period") or 0.0),
        "trades_uri": outcome.trades_uri,
        "dataset_hash": outcome.dataset_hash,
        "dataset_uri": outcome.dataset_uri,
        "data_source": outcome.data_source,
    }
    # Empty string is not a valid RFC3339 timestamp; omit it for legacy jobs.
    if outcome.data_as_of:
        payload["data_as_of"] = outcome.data_as_of
    if outcome.data_from:
        payload["data_from"] = outcome.data_from
    if outcome.rl_meta:
        payload["rl_meta"] = outcome.rl_meta
    return payload


class RedisStreamsWorker:
    """Redis Streams consumer-group worker with XAUTOCLAIM, retries, DLQ, and cache."""

    def __init__(
        self,
        client: redis.Redis[Any],
        executor: WarmJobExecutor,
        config: WorkerConfig | None = None,
        stats: WorkerStatsTracker | None = None,
    ) -> None:
        self._r = client
        self._exec = executor
        self._cfg = config or WorkerConfig()
        self._consumer = (
            self._cfg.consumer_name
            or f"worker-{os.getpid()}-{uuid.uuid4().hex[:6]}"
        )
        self._stats = stats or WorkerStatsTracker()
        self._stop_event = threading.Event()
        self._last_progress_ts: dict[str, float] = {}
        self._last_claim_ts = 0.0
        self._cancel_cache: dict[str, tuple[float, bool]] = {}
        self.ensure_group()

    @property
    def consumer_name(self) -> str:
        return self._consumer

    @property
    def stats(self) -> WorkerStatsTracker:
        return self._stats

    def ensure_group(self) -> None:
        try:
            self._r.xgroup_create(
                self._cfg.stream_name,
                self._cfg.group_name,
                id="0",
                mkstream=True,
            )
        except redis.ResponseError as exc:
            if "BUSYGROUP" not in str(exc):
                raise

    def stop(self) -> None:
        self._stop_event.set()

    def _is_cancelled(self, run_id: str) -> bool:
        # Cache briefly so per-bar engine checks do not hammer Redis.
        now = time.monotonic()
        cached = self._cancel_cache.get(run_id)
        if cached is not None and now - cached[0] < 0.25:
            return cached[1]
        cancelled = bool(self._r.exists(cancel_key(run_id)))
        self._cancel_cache[run_id] = (now, cancelled)
        return cancelled

    def _get_cached_result(self, job_id: str) -> dict[str, str] | None:
        raw = self._r.hgetall(result_key(job_id))
        if not raw:
            return None
        decoded = _decode_map(raw)
        if decoded.get("status") in ("ok", "cancelled"):
            return decoded
        return None

    def _cache_result(self, outcome: ExecutedJob) -> None:
        mapping: dict[str | bytes, bytes | float | int | str] = {
            "job_id": outcome.job_id,
            "run_id": outcome.run_id,
            "status": outcome.status,
            "metrics_json": json.dumps(outcome.metrics)
            if outcome.metrics is not None
            else "null",
            "trades_uri": outcome.trades_uri,
            "error": outcome.error,
            "usage_json": json.dumps(outcome.usage),
        }
        key = result_key(outcome.job_id)
        pipe = self._r.pipeline()
        pipe.hset(key, mapping=mapping)
        pipe.expire(key, self._cfg.result_ttl_seconds)
        pipe.srem(pending_key(outcome.run_id), outcome.job_id)
        pipe.execute()

    def _emit_progress(
        self,
        job: dict[str, Any],
        status: str,
        *,
        force: bool = False,
    ) -> None:
        run_id = str(job["run_id"])
        now = time.monotonic()
        last = self._last_progress_ts.get(run_id, 0.0)
        if not force and (now - last) < self._cfg.progress_throttle_seconds:
            return
        self._last_progress_ts[run_id] = now

        total = int(job.get("stocks_total") or 1)
        if total < 1:
            total = 1

        # Atomically track completed count per run_id in a Redis hash
        meta_key = f"{RUN_META_PREFIX}{run_id}"
        if status in ("ok", "failed", "cancelled"):
            done = int(self._r.hincrby(meta_key, "done", 1))
            self._r.expire(meta_key, self._cfg.result_ttl_seconds)
            if done > total:
                done = total
            pct = round((done / total) * 100.0, 2)
        else:
            cur_done = self._r.hget(meta_key, "done")
            done = int(_decode_field(cur_done)) if cur_done else 0
            pct = round((done / total) * 100.0, 2)

        fields: dict[str, str] = {
            "job_id": str(job["job_id"]),
            "run_id": run_id,
            "stocks_done": str(done),
            "stocks_total": str(total),
            "percent": str(pct),
            "current_symbol": str(job.get("symbol") or ""),
            "eta_seconds": "0.0" if done >= total else "1.0",
            "status": status,
        }
        self._r.xadd(
            progress_key(run_id),
            fields,
            maxlen=self._cfg.progress_maxlen,
            approximate=True,
        )

    def _send_to_dead_letter(
        self,
        job_id: str,
        run_id: str,
        payload_str: str,
        error: str,
        attempts: int,
    ) -> None:
        self._r.xadd(
            self._cfg.dead_stream,
            {
                "job_id": job_id,
                "run_id": run_id,
                "payload": payload_str,
                "error": error,
                "attempts": str(attempts),
            },
        )
        self._r.srem(pending_key(run_id), job_id)
        # Cache failed terminal state so progress listeners see failure
        self._r.hset(
            result_key(job_id),
            mapping={
                "job_id": job_id,
                "run_id": run_id,
                "status": "failed",
                "metrics_json": "null",
                "trades_uri": "",
                "error": error,
                "usage_json": "{}",
            },
        )
        self._r.expire(result_key(job_id), self._cfg.result_ttl_seconds)

    def _post_metric(self, run_id: str, payload_obj: dict[str, Any]) -> None:
        api_url = resolve_api_url()
        req = urllib.request.Request(
            f"{api_url.rstrip('/')}/internal/runs/{run_id}/metrics",
            data=json.dumps(payload_obj).encode("utf-8"),
            headers={"Content-Type": "application/json"},
            method="POST",
        )
        try:
            with urllib.request.urlopen(req, timeout=2):
                pass
        except Exception:
            pass

    def _report_completion(self, job: dict[str, Any], outcome: ExecutedJob) -> None:
        self._post_metric(
            str(job["run_id"]), build_metric_payload(job, outcome)
        )

    def _report_failure(self, job: dict[str, Any], error: str) -> None:
        self._post_metric(
            str(job["run_id"]),
            {
                "stock_id": int(job.get("stock_id") or 0),
                "symbol": str(job.get("symbol") or ""),
                "timeframe": str(job.get("timeframe") or "5m"),
                "params": job.get("params") or {},
                "error": error,
            },
        )

    def _ack_delete(self, msg_id: str) -> None:
        pipe = self._r.pipeline()
        pipe.xack(self._cfg.stream_name, self._cfg.group_name, msg_id)
        pipe.xdel(self._cfg.stream_name, msg_id)
        pipe.execute()

    def _process_message(self, msg_id: str, raw_fields: dict[Any, Any]) -> None:
        fields = _decode_map(raw_fields)
        payload_str = fields.get("payload", "{}")
        job = json.loads(payload_str)
        job_id = str(job["job_id"])
        run_id = str(job["run_id"])

        # Idempotency: duplicate delivery returns cached result immediately
        cached = self._get_cached_result(job_id)
        if cached is not None:
            self._ack_delete(msg_id)
            return

        self._stats.start_job()
        t0 = time.perf_counter()
        failed = False
        job["_progress"] = lambda phase: self._emit_progress(job, phase, force=True)
        try:
            outcome = self._exec.execute(
                job,
                cancel_check=lambda: self._is_cancelled(run_id),
            )
            if outcome.status == "failed":
                raise RuntimeError(outcome.error or "job failed")
            if outcome.status == "cancelled":
                self._r.srem(pending_key(run_id), job_id)
                self._ack_delete(msg_id)
                return

            self._cache_result(outcome)
            self._report_completion(job, outcome)
            self._emit_progress(job, outcome.status, force=True)
            self._ack_delete(msg_id)
        except Exception as exc:
            failed = True
            attempts = int(self._r.hincrby(ATTEMPTS_HASH, job_id, 1))
            err_msg = f"{type(exc).__name__}: {exc}"
            if attempts >= self._cfg.max_retries:
                self._report_failure(job, err_msg)
                self._send_to_dead_letter(
                    job_id, run_id, payload_str, err_msg, attempts
                )
                self._emit_progress(job, "failed", force=True)
                self._ack_delete(msg_id)
            else:
                # Ack and remove current message before re-enqueueing it
                self._ack_delete(msg_id)
                self._r.xadd(self._cfg.stream_name, {"payload": payload_str})
        finally:
            dur_ms = (time.perf_counter() - t0) * 1000.0
            self._stats.finish_job(dur_ms, failed=failed)

    def _claim_stale(self) -> int:
        now = time.monotonic()
        claim_interval = max(0.05, self._cfg.claim_timeout_ms / 2000.0)
        if (now - self._last_claim_ts) < claim_interval:
            return 0
        self._last_claim_ts = now

        claimed = self._r.xautoclaim(
            self._cfg.stream_name,
            self._cfg.group_name,
            self._consumer,
            min_idle_time=self._cfg.claim_timeout_ms,
            start_id="0-0",
            count=self._cfg.batch_size,
        )
        # redis-py returns (next_start_id, [(msg_id, fields), ...], deleted_ids)
        messages = (
            claimed[1]
            if isinstance(claimed, (list, tuple)) and len(claimed) >= 2
            else []
        )
        processed = 0
        for item in messages:
            if not isinstance(item, (list, tuple)) or len(item) != 2:
                continue
            msg_id, raw_fields = item
            self._process_message(_decode_field(msg_id), raw_fields)
            processed += 1
        return processed

    def run_once(self) -> int:
        """Process at most one batch (reclaiming stale jobs first). Returns count."""
        processed = self._claim_stale()
        resp = self._r.xreadgroup(
            self._cfg.group_name,
            self._consumer,
            {self._cfg.stream_name: ">"},
            count=self._cfg.batch_size,
            block=self._cfg.block_ms,
        )
        if not resp:
            return processed
        for _stream, entries in resp:
            for msg_id, raw_fields in entries:
                self._process_message(_decode_field(msg_id), raw_fields)
                processed += 1
        return processed

    def run_forever(self) -> None:
        """Run the consumer loop until ``stop()`` is called."""
        while not self._stop_event.is_set():
            self.run_once()
