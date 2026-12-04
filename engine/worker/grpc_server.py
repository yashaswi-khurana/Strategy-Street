"""gRPC EngineService server streaming Progress and JobResult events."""

from __future__ import annotations

import json
import time
from collections.abc import Iterator
from concurrent import futures
from typing import Any

import grpc

from .executor import WarmJobExecutor
from .pb import jobs_pb2, jobs_pb2_grpc
from .stats import WorkerStatsTracker


def _job_proto_to_dict(job: jobs_pb2.BacktestJob) -> dict[str, Any]:
    params: dict[str, Any] = {}
    if job.params_json:
        params = json.loads(job.params_json)
    return {
        "job_id": job.job_id,
        "run_id": job.run_id,
        "strategy_version_id": job.strategy_version_id,
        "strategy_id": job.strategy_id,
        "source_ref": job.source_ref,
        "stock_id": job.stock_id,
        "symbol": job.symbol,
        "timeframe": job.timeframe or "5m",
        "from": getattr(job, "from"),
        "to": job.to,
        "params": params,
        "cost_config_version": job.cost_config_version,
        "limits": {
            "timeout_seconds": job.limits.timeout_seconds,
            "memory_mb": job.limits.memory_mb,
            "max_bars": job.limits.max_bars,
        },
    }


class EngineServiceServicer(jobs_pb2_grpc.EngineServiceServicer):
    """gRPC EngineService implementation backed by WarmJobExecutor."""

    def __init__(
        self,
        executor: WarmJobExecutor,
        stats: WorkerStatsTracker | None = None,
    ) -> None:
        self._exec = executor
        self._stats = stats or WorkerStatsTracker()

    @property
    def stats(self) -> WorkerStatsTracker:
        return self._stats

    def RunBacktest(
        self,
        request_iterator: Iterator[jobs_pb2.BacktestJob],
        context: grpc.ServicerContext,
    ) -> Iterator[jobs_pb2.BacktestEvent]:
        jobs = list(request_iterator)
        total = max(1, len(jobs))
        for idx, job_pb in enumerate(jobs):
            job = _job_proto_to_dict(job_pb)
            self._stats.start_job()
            t0 = time.perf_counter()
            failed = False
            try:
                yield jobs_pb2.BacktestEvent(
                    progress=jobs_pb2.Progress(
                        job_id=job_pb.job_id,
                        run_id=job_pb.run_id,
                        stocks_done=idx,
                        stocks_total=total,
                        percent=round((idx / total) * 100.0, 2),
                        current_symbol=job_pb.symbol,
                        eta_seconds=1.0,
                        status="running",
                    )
                )
                outcome = self._exec.execute(
                    job,
                    cancel_check=lambda: not context.is_active(),
                )
                if outcome.status == "failed":
                    failed = True
                done = idx + 1
                yield jobs_pb2.BacktestEvent(
                    progress=jobs_pb2.Progress(
                        job_id=job_pb.job_id,
                        run_id=job_pb.run_id,
                        stocks_done=done,
                        stocks_total=total,
                        percent=round((done / total) * 100.0, 2),
                        current_symbol=job_pb.symbol,
                        eta_seconds=0.0,
                        status=outcome.status,
                    )
                )
                yield jobs_pb2.BacktestEvent(
                    result=jobs_pb2.JobResult(
                        job_id=outcome.job_id,
                        run_id=outcome.run_id,
                        status=outcome.status,
                        metrics_json=(
                            json.dumps(outcome.metrics)
                            if outcome.metrics is not None
                            else "null"
                        ),
                        trades_uri=outcome.trades_uri,
                        error=outcome.error,
                        usage=jobs_pb2.ResourceUsage(
                            cpu_ms=int(outcome.usage.get("cpu_ms", 0)),
                            peak_rss_mb=float(outcome.usage.get("peak_rss_mb", 0.0)),
                            duration_ms=int(outcome.usage.get("duration_ms", 0)),
                        ),
                    )
                )
            except Exception as exc:
                failed = True
                yield jobs_pb2.BacktestEvent(
                    result=jobs_pb2.JobResult(
                        job_id=job_pb.job_id,
                        run_id=job_pb.run_id,
                        status="failed",
                        metrics_json="null",
                        trades_uri="",
                        error=f"{type(exc).__name__}: {exc}",
                    )
                )
            finally:
                dur_ms = (time.perf_counter() - t0) * 1000.0
                self._stats.finish_job(dur_ms, failed=failed)

    def Health(
        self,
        request: jobs_pb2.HealthRequest,
        context: grpc.ServicerContext,
    ) -> jobs_pb2.HealthResponse:
        snap = self._stats.snapshot()
        return jobs_pb2.HealthResponse(
            ok=True,
            warm_pool_ready=self._exec.warm_ready,
            stats=jobs_pb2.WorkerStats(
                in_flight=snap.in_flight,
                completed=snap.completed,
                failed=snap.failed,
                avg_duration_ms=snap.avg_duration_ms,
            ),
        )


def start_grpc_server(
    executor: WarmJobExecutor,
    address: str = "127.0.0.1:0",
    max_workers: int = 4,
    stats: WorkerStatsTracker | None = None,
) -> tuple[grpc.Server, int]:
    """Start a gRPC EngineService server and return ``(server, bound_port)``."""
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=max_workers))
    servicer = EngineServiceServicer(executor, stats=stats)
    jobs_pb2_grpc.add_EngineServiceServicer_to_server(  # type: ignore[no-untyped-call]
        servicer, server
    )
    port = server.add_insecure_port(address)
    server.start()
    return server, port
