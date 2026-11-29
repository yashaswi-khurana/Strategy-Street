"""Prometheus text-format /metrics HTTP server for the Python engine worker."""

from __future__ import annotations

import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any

from .stats import WorkerStatsTracker


class EngineMetricsRegistry:
    """Collects engine worker and sandbox metrics in Prometheus text format."""

    def __init__(self, stats: WorkerStatsTracker | None = None) -> None:
        self._stats = stats or WorkerStatsTracker()
        self._lock = threading.Lock()
        self._sandbox_timeouts = 0
        self._queue_depth = 0
        self._up = 1

    @property
    def stats(self) -> WorkerStatsTracker:
        return self._stats

    def inc_sandbox_timeout(self) -> None:
        with self._lock:
            self._sandbox_timeouts += 1

    def set_queue_depth(self, depth: int) -> None:
        with self._lock:
            self._queue_depth = max(0, depth)

    def set_up(self, up: bool) -> None:
        with self._lock:
            self._up = 1 if up else 0

    def render_prometheus_text(self) -> str:
        snap = self._stats.snapshot()
        with self._lock:
            sandbox_timeouts = self._sandbox_timeouts
            queue_depth = self._queue_depth
            up = self._up

        avg_sec = round(snap.avg_duration_ms / 1000.0, 6)
        lines = [
            "# HELP engine_up Whether the Python engine worker is up (1=up, 0=down).",
            "# TYPE engine_up gauge",
            f"engine_up {up}",
            "# HELP engine_jobs_in_flight Current jobs executing in the worker.",
            "# TYPE engine_jobs_in_flight gauge",
            f"engine_jobs_in_flight {snap.in_flight}",
            "# HELP engine_jobs_completed_total Total backtest jobs completed.",
            "# TYPE engine_jobs_completed_total counter",
            f"engine_jobs_completed_total {snap.completed}",
            "# HELP engine_jobs_failed_total Total backtest jobs failed.",
            "# TYPE engine_jobs_failed_total counter",
            f"engine_jobs_failed_total {snap.failed}",
            "# HELP engine_job_duration_avg_seconds Average job duration in seconds.",
            "# TYPE engine_job_duration_avg_seconds gauge",
            f"engine_job_duration_avg_seconds {avg_sec}",
            "# HELP engine_sandbox_timeouts_total Total sandbox execution timeouts.",
            "# TYPE engine_sandbox_timeouts_total counter",
            f"engine_sandbox_timeouts_total {sandbox_timeouts}",
            "# HELP engine_queue_depth Observed Redis job stream depth.",
            "# TYPE engine_queue_depth gauge",
            f"engine_queue_depth {queue_depth}",
        ]
        return "\n".join(lines) + "\n"


def start_metrics_server(
    registry: EngineMetricsRegistry,
    host: str = "0.0.0.0",
    port: int = 9101,
) -> ThreadingHTTPServer:
    """Start a background HTTP server exposing GET /metrics and GET /healthz."""

    class MetricsHandler(BaseHTTPRequestHandler):
        def do_GET(self) -> None:  # noqa: N802
            if self.path == "/metrics":
                body = registry.render_prometheus_text().encode("utf-8")
                self.send_response(200)
                ctype = "text/plain; version=0.0.4; charset=utf-8"
                self.send_header("Content-Type", ctype)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            if self.path == "/healthz":
                body = b'{"status":"ok"}\n'
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.send_response(404)
            self.end_headers()

        def log_message(self, format: str, *args: Any) -> None:
            return

    server = ThreadingHTTPServer((host, port), MetricsHandler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server
