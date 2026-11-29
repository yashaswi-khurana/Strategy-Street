from __future__ import annotations

import urllib.request

from worker.metrics import EngineMetricsRegistry, start_metrics_server
from worker.stats import WorkerStatsTracker


def test_engine_metrics_server_serves_prometheus_text() -> None:
    stats = WorkerStatsTracker()
    stats.start_job()
    stats.finish_job(duration_ms=250.0, failed=False)
    stats.start_job()
    stats.finish_job(duration_ms=500.0, failed=True)

    reg = EngineMetricsRegistry(stats=stats)
    reg.inc_sandbox_timeout()
    reg.set_queue_depth(4)

    server = start_metrics_server(reg, host="127.0.0.1", port=0)
    try:
        port = server.server_address[1]
        url = f"http://127.0.0.1:{port}/metrics"
        with urllib.request.urlopen(url, timeout=2) as resp:
            assert resp.status == 200
            body = resp.read().decode("utf-8")
        assert "engine_up 1" in body
        assert "engine_jobs_completed_total 1" in body
        assert "engine_jobs_failed_total 1" in body
        assert "engine_sandbox_timeouts_total 1" in body
        assert "engine_queue_depth 4" in body
    finally:
        server.shutdown()
        server.server_close()
