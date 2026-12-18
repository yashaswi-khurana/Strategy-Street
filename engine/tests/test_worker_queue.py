"""Integration, chaos, load, and gRPC tests for SS-020 worker pool."""

from __future__ import annotations

import json
import multiprocessing
import os
import resource
import signal
import time
import uuid
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import grpc
import pytest
import redis

from worker import (
    LocalArtifactStore,
    RedisStreamsWorker,
    WarmJobExecutor,
    WorkerConfig,
    cancel_key,
    enqueue_job,
    progress_key,
    result_key,
    start_grpc_server,
)
from worker.pb import jobs_pb2, jobs_pb2_grpc

REDIS_URL = os.environ.get("TEST_REDIS_URL", "redis://localhost:6379/15")


def _redis_client() -> redis.Redis[Any]:
    client: redis.Redis[Any] = redis.Redis.from_url(REDIS_URL)
    try:
        client.ping()
    except redis.RedisError as exc:
        pytest.skip(f"Redis unavailable at {REDIS_URL}: {exc}")
    return client


@pytest.fixture()
def rdb() -> Iterator[redis.Redis[Any]]:
    client = _redis_client()
    client.flushdb()
    yield client
    client.flushdb()


def _make_job(
    job_id: str,
    run_id: str,
    *,
    symbol: str = "RELIANCE",
    stocks_total: int = 1,
    max_bars: int = 60,
) -> dict[str, Any]:
    return {
        "job_id": job_id,
        "run_id": run_id,
        "strategy_version_id": "v1",
        "source_ref": "ema_cross",
        "stock_id": 1,
        "symbol": symbol,
        "timeframe": "5m",
        "from": "2024-01-01T09:15:00+05:30",
        "to": "2024-01-02T15:30:00+05:30",
        "params": {"ema_fast": 5, "ema_slow": 15},
        "cost_config_version": "2024-01",
        "limits": {"timeout_seconds": 10, "memory_mb": 512, "max_bars": max_bars},
        "stocks_total": stocks_total,
    }


def _worker_process_entry(
    redis_url: str,
    stream_name: str,
    group_name: str,
    artifact_dir: str,
    sleep_s: float,
    stop_after: int,
    claim_timeout_ms: int,
    exec_counter_key: str,
) -> None:
    client: redis.Redis[Any] = redis.Redis.from_url(redis_url)
    store = LocalArtifactStore(artifact_dir)

    def _handler(job: dict[str, Any], check: Any) -> dict[str, Any]:
        client.incr(f"{exec_counter_key}:{job['job_id']}")
        if sleep_s > 0:
            time.sleep(sleep_s)
        if check():
            return {"status": "cancelled"}
        return {"status": "ok", "metrics": {"total_trades": 1}}

    executor = WarmJobExecutor(store, custom_handler=_handler)
    cfg = WorkerConfig(
        stream_name=stream_name,
        group_name=group_name,
        claim_timeout_ms=claim_timeout_ms,
        block_ms=50,
        batch_size=1,
        progress_throttle_seconds=0.0,
    )
    worker = RedisStreamsWorker(client, executor, cfg)
    if exec_counter_key:
        client.set(f"ready:{worker.consumer_name}", "1", ex=30)
    done = 0
    empty_polls = 0
    while stop_after <= 0 or done < stop_after:
        n = worker.run_once()
        done += n
        if n == 0:
            pend = client.xpending(stream_name, group_name)  # type: ignore[no-untyped-call]
            if pend and pend.get("pending", 0) == 0:
                empty_polls += 1
                if empty_polls >= 2 and not exec_counter_key.startswith("warm:"):
                    break
                if exec_counter_key.startswith("warm:") and client.exists(
                    f"stop:{stream_name}"
                ):
                    break
            else:
                empty_polls = 0
        else:
            empty_polls = 0


def _wait_for_ready(rdb: redis.Redis[Any], count: int, timeout_s: float = 10.0) -> None:
    deadline = time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        if len(rdb.keys("ready:*")) >= count:
            return
        time.sleep(0.02)
    raise TimeoutError("Workers did not become ready in time")


def _wait_for_run_done(
    rdb: redis.Redis[Any], run_id: str, timeout_s: float = 30.0
) -> None:
    deadline = time.monotonic() + timeout_s
    pkey = f"jobs:pending:{run_id}"
    while time.monotonic() < deadline:
        if rdb.scard(pkey) == 0:
            return
        time.sleep(0.01)
    raise TimeoutError(f"Run {run_id} did not drain in time")


def test_100_jobs_2_workers_speedup_and_exactly_once(
    rdb: redis.Redis[Any], tmp_path: Path
) -> None:
    ctx = multiprocessing.get_context("spawn")
    n_jobs = 100
    sleep_s = 0.02

    # Baseline: 1 warm worker
    s1 = "jobs:bench1"
    run1 = "run-bench-1"
    p1 = ctx.Process(
        target=_worker_process_entry,
        args=(REDIS_URL, s1, "g1", str(tmp_path / "a1"), sleep_s, 0, 5000, "warm:cnt1"),
    )
    p1.start()
    _wait_for_ready(rdb, 1)

    t0 = time.perf_counter()
    for i in range(n_jobs):
        enqueue_job(
            rdb,
            _make_job(f"j1-{i}", run1, stocks_total=n_jobs),
            stream_name=s1,
        )
    _wait_for_run_done(rdb, run1)
    t_single = time.perf_counter() - t0
    rdb.set(f"stop:{s1}", "1")
    p1.join(timeout=10)
    assert p1.exitcode == 0

    # 2 warm workers
    rdb.flushdb()
    s2 = "jobs:bench2"
    run2 = "run-bench-2"
    w1 = ctx.Process(
        target=_worker_process_entry,
        args=(REDIS_URL, s2, "g2", str(tmp_path / "a2"), sleep_s, 0, 5000, "warm:cnt2"),
    )
    w2 = ctx.Process(
        target=_worker_process_entry,
        args=(REDIS_URL, s2, "g2", str(tmp_path / "a2"), sleep_s, 0, 5000, "warm:cnt2"),
    )
    w1.start()
    w2.start()
    _wait_for_ready(rdb, 2)

    t1 = time.perf_counter()
    for i in range(n_jobs):
        enqueue_job(
            rdb,
            _make_job(f"j2-{i}", run2, stocks_total=n_jobs),
            stream_name=s2,
        )
    _wait_for_run_done(rdb, run2)
    t_double = time.perf_counter() - t1
    rdb.set(f"stop:{s2}", "1")
    w1.join(timeout=10)
    w2.join(timeout=10)
    assert w1.exitcode == 0 and w2.exitcode == 0

    speedup = t_single / t_double
    assert speedup >= 1.7, f"Expected >= 1.7x speedup, got {speedup:.2f}x"

    # Verify exactly-once execution and cached results for all 100 jobs
    for i in range(n_jobs):
        jid = f"j2-{i}"
        cnt = rdb.get(f"warm:cnt2:{jid}")
        assert cnt == b"1", f"Job {jid} executed {cnt!r} times"
        cached = rdb.hgetall(result_key(jid))
        assert cached[b"status"] == b"ok"


def test_chaos_kill9_worker_redelivers_via_xautoclaim(
    rdb: redis.Redis[Any], tmp_path: Path
) -> None:
    ctx = multiprocessing.get_context("spawn")
    stream = "jobs:chaos"
    group = "g-chaos"
    run_id = "run-chaos"
    n_jobs = 10

    for i in range(n_jobs):
        enqueue_job(
            rdb,
            _make_job(f"c-{i}", run_id, stocks_total=n_jobs),
            stream_name=stream,
        )

    # Start Worker A with slow sleep so we can SIGKILL it mid-flight
    wa = ctx.Process(
        target=_worker_process_entry,
        args=(REDIS_URL, stream, group, str(tmp_path / "ac"), 0.25, 0, 300, "cntc"),
    )
    wa.start()
    time.sleep(0.35)
    assert wa.pid is not None
    os.kill(wa.pid, signal.SIGKILL)
    wa.join(timeout=5)

    # Wait past claim_timeout_ms (300ms), then start Worker B to reclaim and finish
    time.sleep(0.4)
    wb = ctx.Process(
        target=_worker_process_entry,
        args=(REDIS_URL, stream, group, str(tmp_path / "ac"), 0.01, 0, 300, "cntc"),
    )
    wb.start()
    wb.join(timeout=15)
    assert wb.exitcode == 0

    for i in range(n_jobs):
        jid = f"c-{i}"
        cached = rdb.hgetall(result_key(jid))
        assert cached[b"status"] == b"ok", f"Missing ok result for {jid}"


def test_poisoned_job_retries_3x_then_dead_letter(
    rdb: redis.Redis[Any], tmp_path: Path
) -> None:
    attempts_seen = 0

    def _always_fail(job: dict[str, Any], check: Any) -> dict[str, Any]:
        nonlocal attempts_seen
        attempts_seen += 1
        raise ValueError("poisoned payload")

    executor = WarmJobExecutor(
        LocalArtifactStore(tmp_path), custom_handler=_always_fail
    )
    worker = RedisStreamsWorker(
        rdb,
        executor,
        WorkerConfig(max_retries=3, block_ms=20, progress_throttle_seconds=0.0),
    )

    enqueue_job(rdb, _make_job("poison-1", "run-poison"))
    for _ in range(5):
        worker.run_once()

    assert attempts_seen == 3
    dead = rdb.xrange("jobs:dead", "-", "+")
    assert len(dead) == 1
    fields = {k.decode(): v.decode() for k, v in dead[0][1].items()}
    assert fields["job_id"] == "poison-1"
    assert fields["attempts"] == "3"
    assert "poisoned payload" in fields["error"]


def test_cooperative_cancel_stops_inflight_under_2s(
    rdb: redis.Redis[Any], tmp_path: Path
) -> None:
    run_id = "run-cancel-1"

    def _cancellable(job: dict[str, Any], check: Any) -> dict[str, Any]:
        for _ in range(100):
            if check():
                return {"status": "cancelled"}
            time.sleep(0.02)
        return {"status": "ok"}

    executor = WarmJobExecutor(
        LocalArtifactStore(tmp_path), custom_handler=_cancellable
    )
    worker = RedisStreamsWorker(
        rdb,
        executor,
        WorkerConfig(block_ms=20, progress_throttle_seconds=0.0),
    )
    enqueue_job(rdb, _make_job("jc-1", run_id))

    import threading

    t0 = time.perf_counter()
    th = threading.Thread(target=worker.run_once)
    th.start()
    time.sleep(0.08)
    rdb.set(cancel_key(run_id), "1", ex=60)
    th.join(timeout=2.0)
    elapsed = time.perf_counter() - t0

    assert not th.is_alive()
    assert elapsed < 2.0
    assert rdb.hgetall(result_key("jc-1")) == {}
    assert rdb.scard("jobs:pending:run-cancel-1") == 0
    assert rdb.xlen("jobs:backtest") == 0


def test_idempotency_and_monotonic_progress(
    rdb: redis.Redis[Any], tmp_path: Path
) -> None:
    calls = 0

    def _count_handler(job: dict[str, Any], check: Any) -> dict[str, Any]:
        nonlocal calls
        calls += 1
        return {"status": "ok", "metrics": {"net_pnl": 123.45}}

    executor = WarmJobExecutor(
        LocalArtifactStore(tmp_path), custom_handler=_count_handler
    )
    worker = RedisStreamsWorker(
        rdb,
        executor,
        WorkerConfig(block_ms=20, progress_throttle_seconds=0.0),
    )

    run_id = "run-prog"
    enqueue_job(rdb, _make_job("dup-1", run_id, stocks_total=2))
    enqueue_job(rdb, _make_job("dup-1", run_id, stocks_total=2))
    enqueue_job(rdb, _make_job("dup-2", run_id, stocks_total=2))

    for _ in range(4):
        worker.run_once()

    assert calls == 2
    events = rdb.xrange(progress_key(run_id), "-", "+")
    pcts = [float(ev[1][b"percent"]) for ev in events]
    assert pcts == sorted(pcts)
    assert pcts[-1] == 100.0


def test_200_sequential_jobs_flat_rss_and_low_overhead(tmp_path: Path) -> None:
    store = LocalArtifactStore(tmp_path)
    executor = WarmJobExecutor(store)

    # Warm-up 1 job
    executor.execute(_make_job("warm-0", "run-rss", max_bars=40))
    rss_before = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss

    t0 = time.perf_counter()
    for i in range(200):
        res = executor.execute(_make_job(f"rss-{i}", "run-rss", max_bars=40))
        assert res.status == "ok"
    elapsed_ms = (time.perf_counter() - t0) * 1000.0
    per_job_ms = elapsed_ms / 200.0
    rss_after = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
    rss_growth_mb = (rss_after - rss_before) / 1024.0

    assert per_job_ms < 200.0, f"Per-job overhead too high: {per_job_ms:.2f}ms"
    assert rss_growth_mb < 30.0, f"RSS grew by {rss_growth_mb:.2f} MB"


def test_grpc_engine_service_stream_and_health(tmp_path: Path) -> None:
    store = LocalArtifactStore(tmp_path)
    executor = WarmJobExecutor(store)
    server, port = start_grpc_server(executor, address="127.0.0.1:0")
    try:
        with grpc.insecure_channel(f"127.0.0.1:{port}") as ch:
            stub = jobs_pb2_grpc.EngineServiceStub(ch)  # type: ignore[no-untyped-call]
            health = stub.Health(jobs_pb2.HealthRequest())
            assert health.ok is True
            assert health.warm_pool_ready is True

            run_id = f"grpc-{uuid.uuid4().hex[:6]}"
            reqs = [
                jobs_pb2.BacktestJob(
                    job_id=f"gj-{i}",
                    run_id=run_id,
                    source_ref="ema_cross",
                    symbol="TCS",
                    timeframe="5m",
                    params_json=json.dumps({"ema_fast": 5, "ema_slow": 15}),
                    limits=jobs_pb2.JobLimits(max_bars=60),
                )
                for i in range(3)
            ]
            events = list(stub.RunBacktest(iter(reqs)))
            progress_pcts = [
                ev.progress.percent
                for ev in events
                if ev.WhichOneof("payload") == "progress"
            ]
            results = [
                ev.result
                for ev in events
                if ev.WhichOneof("payload") == "result"
            ]
            assert progress_pcts == sorted(progress_pcts)
            assert progress_pcts[-1] == 100.0
            assert len(results) == 3
            assert all(r.status == "ok" for r in results)
            # Artifact URI is readable via LocalArtifactStore
            blob = store.load(results[0].trades_uri)
            assert b"trades" in blob
    finally:
        server.stop(grace=1)


def test_compile_strategy_class_and_custom_loader_failure(tmp_path: Path) -> None:
    from worker.executor import _compile_strategy_class

    code = """
from sdk import BaseStrategy
import pandas as pd

class AlwaysBuy(BaseStrategy):
    params = {"qty": 1}
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        out["signal"] = 1
        return out
"""
    cls = _compile_strategy_class(code, "ver-123")
    store = LocalArtifactStore(tmp_path)
    executor = WarmJobExecutor(store, strategy_loader=lambda _job: cls())
    res = executor.execute(_make_job("j-compile", "run-compile", max_bars=40))
    assert res.status == "ok"

    def _bad_loader(_job: dict[str, object]) -> object:
        raise ValueError("no candles found for FAKE")

    failing_exec = WarmJobExecutor(store, data_loader=_bad_loader)  # type: ignore[arg-type]
    failed = failing_exec.execute(_make_job("j-fail", "run-fail"))
    assert failed.status == "failed"
    assert "no candles found" in failed.error


def test_worker_removes_acked_entries_from_stream(
    rdb: redis.Redis[Any], tmp_path: Path
) -> None:
    stream = "jobs:prune"
    run_id = "run-prune"

    def _handler(job: dict[str, Any], check: Any) -> dict[str, Any]:
        return {"status": "ok", "metrics": {"total_trades": 1}}

    enqueue_job(rdb, _make_job("prune-1", run_id), stream_name=stream)
    worker = RedisStreamsWorker(
        rdb,
        WarmJobExecutor(LocalArtifactStore(str(tmp_path)), custom_handler=_handler),
        WorkerConfig(
            stream_name=stream,
            group_name="g-prune",
            block_ms=10,
            progress_throttle_seconds=0.0,
        ),
    )
    assert worker.run_once() == 1
    assert rdb.xlen(stream) == 0

