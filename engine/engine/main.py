import json
import logging
import os
import signal
import sys
import threading
import time
from typing import Any

import redis

from engine.indicators import start_indicators_server
from worker.artifacts import LocalArtifactStore
from worker.consumer import RedisStreamsWorker
from worker.executor import (
    WarmJobExecutor,
    build_api_data_loader,
    build_api_strategy_loader,
    resolve_api_url,
)
from worker.metrics import EngineMetricsRegistry, start_metrics_server

logging.basicConfig(
    level=os.getenv("LOG_LEVEL", "INFO").upper(),
    format="%(message)s",
)


def log_json(level: str, message: str, **kwargs: Any) -> None:
    payload = {
        "level": level,
        "message": message,
        "timestamp": time.time(),
        "service": "engine",
        **kwargs,
    }
    sys.stdout.write(json.dumps(payload) + "\n")
    sys.stdout.flush()


def run() -> None:
    running = True
    worker: RedisStreamsWorker | None = None

    def _sig_handler(signum: int, frame: Any) -> None:
        nonlocal running
        log_json(
            "info",
            "Received termination signal, shutting down engine worker",
            signal=signum,
        )
        running = False
        if worker is not None:
            worker.stop()

    signal.signal(signal.SIGINT, _sig_handler)
    signal.signal(signal.SIGTERM, _sig_handler)

    log_json("info", "Starting Strategy Street Python Engine worker")

    metrics_port = int(os.getenv("ENGINE_METRICS_PORT", "9101"))
    metrics_reg = EngineMetricsRegistry()
    metrics_server = start_metrics_server(
        metrics_reg, host="0.0.0.0", port=metrics_port
    )
    log_json("info", "Engine /metrics server started", port=metrics_port)

    indicators_port = int(os.getenv("ENGINE_INDICATORS_PORT", "9102"))
    indicators_server = None
    try:
        indicators_server = start_indicators_server(
            resolve_api_url(), host="0.0.0.0", port=indicators_port
        )
        log_json(
            "info", "Engine indicators server started", port=indicators_port
        )
    except Exception as exc:
        log_json(
            "error",
            "Failed to start indicators server; chart overlays will be unavailable",
            error=str(exc),
        )

    redis_url = os.getenv("REDIS_URL", "redis://localhost:6379/0")
    artifact_dir = os.getenv("ARTIFACT_DIR", "/tmp/strategy-street-artifacts")
    try:
        redis_client: redis.Redis[Any] = redis.from_url(redis_url)
        redis_client.ping()
        api_url = resolve_api_url()
        executor = WarmJobExecutor(
            LocalArtifactStore(artifact_dir),
            data_loader=build_api_data_loader(api_url),
            strategy_loader=build_api_strategy_loader(api_url),
        )
        worker = RedisStreamsWorker(
            redis_client,
            executor,
            stats=metrics_reg.stats,
        )
        worker_thread = threading.Thread(
            target=worker.run_forever,
            name="redis-streams-worker",
            daemon=True,
        )
        worker_thread.start()
        log_json(
            "info",
            "Engine RedisStreamsWorker started",
            consumer=worker.consumer_name,
        )
    except Exception as exc:
        log_json(
            "error",
            "Failed to start RedisStreamsWorker; running in metrics-only mode",
            error=str(exc),
        )

    while running:
        time.sleep(1)

    metrics_reg.set_up(False)
    metrics_server.shutdown()
    metrics_server.server_close()
    if indicators_server is not None:
        indicators_server.shutdown()
        indicators_server.server_close()
    log_json("info", "Engine worker shut down cleanly")


if __name__ == "__main__":
    run()
