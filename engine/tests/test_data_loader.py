from __future__ import annotations

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any
from urllib.parse import parse_qs, urlparse

import pytest

from worker.artifacts import LocalArtifactStore
from worker.consumer import build_metric_payload
from worker.executor import (
    ExecutedJob,
    JobCancelled,
    WarmJobExecutor,
    build_api_data_loader,
)


class _CandleServer:
    def __init__(self, responses: list[tuple[int, dict[str, Any]]]) -> None:
        self._responses = responses
        self.calls = 0
        self.queries: list[str] = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self) -> None:  # noqa: N802 - stdlib API
                outer.queries.append(self.path)
                index = min(outer.calls, len(outer._responses) - 1)
                status, payload = outer._responses[index]
                outer.calls += 1
                body = json.dumps(payload).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_args: Any) -> None:
                return

        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)

    def __enter__(self) -> _CandleServer:
        self._thread.start()
        return self

    def __exit__(self, *_exc: object) -> None:
        self._server.shutdown()
        self._server.server_close()


def test_loader_honours_per_job_timeout_override() -> None:
    with _CandleServer(
        [
            (
                202,
                {
                    "candles": [],
                    "partial": True,
                    "job_id": 9,
                    "status": "pending",
                    "retry_after_seconds": 0.05,
                },
            )
        ]
    ) as server:
        loader = build_api_data_loader(
            f"http://127.0.0.1:{server._server.server_port}", timeout_sec=30
        )
        started = time.monotonic()
        with pytest.raises(TimeoutError):
            loader(_job(timeout_sec=0.3))
        elapsed = time.monotonic() - started

    assert elapsed < 3.0


def test_metric_payload_maps_engine_ratio_keys() -> None:
    outcome = ExecutedJob(
        job_id="run-2:1",
        run_id="run-2",
        status="ok",
        metrics={
            "total_trades": 95,
            "sharpe": -1.3035,
            "sortino": -1.6624,
            "calmar": -0.8249,
        },
        trades_uri="",
        error="",
        usage={},
    )
    payload = build_metric_payload({"stock_id": 7, "symbol": "HDFCBANK"}, outcome)

    assert payload["sharpe_ratio"] == pytest.approx(-1.3035)
    assert payload["sortino_ratio"] == pytest.approx(-1.6624)
    assert payload["calmar_ratio"] == pytest.approx(-0.8249)


def _candle() -> dict[str, Any]:
    return {
        "bucket_time": "2024-01-02T03:45:00Z",
        "open": 100,
        "high": 101,
        "low": 99,
        "close": 100.5,
        "volume": 1234,
        "oi": 0,
    }


def _job(**overrides: Any) -> dict[str, Any]:
    job: dict[str, Any] = {
        "symbol": "TCS",
        "timeframe": "1m",
        "from": "2024-01-01T00:00:00Z",
        "to": "2024-02-01T00:00:00Z",
        "data_source": "auto",
    }
    job.update(overrides)
    return job


def test_loader_sends_db_first_params_and_polls_202() -> None:
    with _CandleServer(
        [
            (
                202,
                {
                    "candles": [],
                    "partial": True,
                    "job_id": 7,
                    "status": "pending",
                    "retry_after_seconds": 0.01,
                },
            ),
            (
                200,
                {
                    "candles": [_candle()],
                    "partial": False,
                    "source": "auto",
                    "dataset_hash": "abc123",
                    "dataset_uri": "local://datasets/abc123.json",
                    "data_as_of": "2024-02-01T00:00:00Z",
                },
            ),
        ]
    ) as server:
        progress: list[str] = []
        job = _job(_progress=progress.append)
        frame = build_api_data_loader(
            f"http://127.0.0.1:{server._server.server_port}", timeout_sec=10
        )(job)

    assert len(frame) == 1
    assert server.calls == 2
    assert progress == ["PREPARING"]
    assert frame.attrs["dataset_hash"] == "abc123"
    assert frame.attrs["dataset_uri"] == "local://datasets/abc123.json"
    assert frame.attrs["data_as_of"] == "2024-02-01T00:00:00Z"
    assert frame.attrs["data_source"] == "auto"

    query = parse_qs(urlparse(server.queries[0]).query)
    assert query["source"] == ["smart"]
    assert query["persist"] == ["1"]
    assert query["adjust"] == ["1"]
    assert query["pin"] == ["1"]
    assert query["tf"] == ["1m"]
    assert query["from"] == ["2024-01-01T00:00:00Z"]
    assert query["to"] == ["2024-02-01T00:00:00Z"]


def test_loader_strict_mode_requests_db_only() -> None:
    with _CandleServer([(200, {"candles": [_candle()]})]) as server:
        frame = build_api_data_loader(
            f"http://127.0.0.1:{server._server.server_port}", timeout_sec=10
        )(_job(data_source="strict"))

    assert len(frame) == 1
    query = parse_qs(urlparse(server.queries[0]).query)
    assert query["source"] == ["db"]
    assert query["persist"] == ["1"]
    assert query["adjust"] == ["1"]


def test_loader_stops_polling_when_cancelled() -> None:
    with _CandleServer(
        [
            (
                202,
                {
                    "candles": [],
                    "partial": True,
                    "job_id": 9,
                    "status": "running",
                    "retry_after_seconds": 0.01,
                },
            )
        ]
    ) as server:
        checks = {"count": 0}

        def cancel() -> bool:
            checks["count"] += 1
            return checks["count"] > 2

        with pytest.raises(JobCancelled):
            build_api_data_loader(
                f"http://127.0.0.1:{server._server.server_port}", timeout_sec=5
            )(_job(_cancel_check=cancel))

    assert server.calls >= 1


def test_executor_maps_prep_cancellation_to_cancelled(tmp_path: Path) -> None:
    def cancelled_loader(_job: dict[str, Any]) -> Any:
        raise JobCancelled("cancelled during data preparation")

    executor = WarmJobExecutor(
        LocalArtifactStore(tmp_path),
        data_loader=cancelled_loader,
        strategy_loader=lambda _job: pytest.fail("strategy must not load"),
    )
    outcome = executor.execute(
        {
            "job_id": "run-1:1",
            "run_id": "run-1",
            "symbol": "TCS",
            "timeframe": "1m",
            "from": "2024-01-01T00:00:00Z",
            "to": "2024-02-01T00:00:00Z",
        },
        cancel_check=lambda: False,
    )

    assert outcome.status == "cancelled"
    assert "data preparation" in outcome.error


def test_metric_payload_forwards_dataset_provenance() -> None:
    outcome = ExecutedJob(
        job_id="run-1:1",
        run_id="run-1",
        status="ok",
        metrics={"total_trades": 3, "net_pnl": 10.5},
        trades_uri="local://run-1/trades.json",
        error="",
        usage={},
        dataset_hash="deadbeef",
        dataset_uri="local://datasets/deadbeef.json",
        data_as_of="2024-02-01T00:00:00Z",
        data_source="auto",
    )
    payload = build_metric_payload(
        {
            "stock_id": 42,
            "symbol": "TCS",
            "timeframe": "1m",
            "run_id": "run-1",
        },
        outcome,
    )

    assert payload["dataset_hash"] == "deadbeef"
    assert payload["dataset_uri"] == "local://datasets/deadbeef.json"
    assert payload["data_as_of"] == "2024-02-01T00:00:00Z"
    assert payload["data_source"] == "auto"
    assert payload["total_trades"] == 3
