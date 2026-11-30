"""On-demand strategy indicator computation for Angular chart overlays.

The chart asks for a strategy version's declared ``plot_overlays`` and
``plot_subcharts`` columns over a symbol/timeframe window. This module loads
candles and the saved strategy code through the same loaders the backtest
worker uses, executes the strategy once, and returns lightweight-charts-ready
series.
"""

from __future__ import annotations

import json
import logging
import math
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import parse_qs, urlparse

import pandas as pd

from sdk import execute_strategy
from worker.executor import (
    DataLoader,
    StrategyLoader,
    build_api_data_loader,
    build_api_strategy_loader,
)

logger = logging.getLogger(__name__)

_SERIES_COLORS: tuple[str, ...] = (
    "#38bdf8",
    "#f59e0b",
    "#a78bfa",
    "#22c55e",
    "#f472b6",
    "#facc15",
    "#2dd4bf",
)

_DEFAULT_LOOKBACKS: dict[str, timedelta] = {
    "1s": timedelta(minutes=30),
    "1m": timedelta(days=7),
    "5m": timedelta(days=7),
    "10m": timedelta(days=7),
    "15m": timedelta(days=7),
    "30m": timedelta(days=7),
    "1h": timedelta(days=30),
    "3h": timedelta(days=30),
    "1d": timedelta(days=365),
}


def _resolve_range(timeframe: str, from_iso: str, to_iso: str) -> tuple[str, str]:
    """Fill missing bounds with a timeframe-appropriate default window."""
    end = datetime.now(timezone.utc)
    if to_iso.strip():
        parsed = _parse_iso(to_iso)
        if parsed is not None:
            end = parsed
    start = end - _DEFAULT_LOOKBACKS.get(timeframe, timedelta(days=7))
    if from_iso.strip():
        parsed = _parse_iso(from_iso)
        if parsed is not None:
            start = parsed
    return start.isoformat(), end.isoformat()


def _parse_iso(raw: str) -> datetime | None:
    try:
        parsed = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=timezone.utc)
    return parsed.astimezone(timezone.utc)


def _extract_series(
    name: str,
    values: Any,
    timestamps: list[datetime],
    color: str,
) -> dict[str, Any]:
    """Convert one indicator column into finite ``{time, value}`` points."""
    points: list[dict[str, Any]] = []
    for ts, raw in zip(timestamps, values):
        try:
            value = float(raw)
        except (TypeError, ValueError):
            continue
        if not math.isfinite(value):
            continue
        points.append({"time": int(ts.timestamp()), "value": value})
    return {"id": name, "name": name, "color": color, "data": points}


def build_indicator_payload(
    version_id: str,
    symbol: str,
    timeframe: str,
    from_iso: str = "",
    to_iso: str = "",
    *,
    data_loader: DataLoader,
    strategy_loader: StrategyLoader,
) -> dict[str, Any]:
    """Execute a saved strategy and return chart-ready overlay/subchart series."""
    version_id = version_id.strip()
    symbol = symbol.strip().upper()
    timeframe = timeframe.strip() or "5m"
    if not version_id:
        raise ValueError("version_id is required")
    if not symbol:
        raise ValueError("symbol is required")

    start_iso, end_iso = _resolve_range(timeframe, from_iso, to_iso)
    df = data_loader(
        {
            "symbol": symbol,
            "timeframe": timeframe,
            "from": start_iso,
            "to": end_iso,
        }
    )
    if df is None or len(df) == 0:
        raise ValueError(f"no candles found for {symbol} ({timeframe})")

    strategy = strategy_loader({"strategy_version_id": version_id})
    out_df = execute_strategy(strategy, df)
    timestamps = pd.DatetimeIndex(out_df["bucket_time"]).to_pydatetime().tolist()

    overlays: list[dict[str, Any]] = []
    subcharts: list[dict[str, Any]] = []
    skipped: list[str] = []

    color_idx = 0
    for name in strategy.plot_overlays:
        if name == "signal" or name not in out_df.columns:
            skipped.append(name)
            continue
        series = _extract_series(
            name,
            out_df[name].to_numpy(),
            timestamps,
            _SERIES_COLORS[color_idx % len(_SERIES_COLORS)],
        )
        color_idx += 1
        if series["data"]:
            overlays.append(series)
        else:
            skipped.append(name)

    for name in strategy.plot_subcharts:
        if name == "signal" or name not in out_df.columns:
            skipped.append(name)
            continue
        series = _extract_series(
            name,
            out_df[name].to_numpy(),
            timestamps,
            _SERIES_COLORS[(color_idx + len(subcharts)) % len(_SERIES_COLORS)],
        )
        if series["data"]:
            subcharts.append(series)
        else:
            skipped.append(name)

    return {
        "version_id": version_id,
        "symbol": symbol,
        "timeframe": timeframe,
        "from": start_iso,
        "to": end_iso,
        "bars": len(out_df),
        "warmup_bars": int(getattr(strategy, "warmup_bars", 0) or 0),
        "overlays": overlays,
        "subcharts": subcharts,
        "skipped": skipped,
    }


class _IndicatorsHandler(BaseHTTPRequestHandler):
    server: "_IndicatorsServer"

    def do_GET(self) -> None:  # noqa: N802 - stdlib handler API
        parsed = urlparse(self.path)
        if parsed.path == "/healthz":
            self._write_json(200, {"status": "ok"})
            return
        if parsed.path != "/indicators":
            self._write_json(404, {"error": "not found"})
            return

        query = parse_qs(parsed.query)

        def one(key: str, default: str = "") -> str:
            values = query.get(key)
            if not values:
                return default
            return values[0].strip()

        version_id = one("version_id") or one("vid")
        symbol = one("symbol")
        timeframe = one("tf", "5m") or "5m"
        if not version_id or not symbol:
            self._write_json(
                400, {"error": "version_id and symbol query parameters are required"}
            )
            return

        started = time.perf_counter()
        try:
            payload = build_indicator_payload(
                version_id,
                symbol,
                timeframe,
                one("from"),
                one("to"),
                data_loader=self.server.data_loader,
                strategy_loader=self.server.strategy_loader,
            )
        except Exception as exc:  # noqa: BLE001 - surface strategy errors to caller
            logger.warning("indicator computation failed: %s", exc)
            self._write_json(502, {"error": str(exc)})
            return

        payload["elapsed_ms"] = int((time.perf_counter() - started) * 1000)
        self._write_json(200, payload)

    def log_message(self, fmt: str, *args: Any) -> None:
        logger.info("%s - %s", self.address_string(), fmt % args)

    def _write_json(self, status: int, payload: dict[str, Any]) -> None:
        body = json.dumps(payload, allow_nan=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class _IndicatorsServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, address: tuple[str, int], api_url: str) -> None:
        self.api_url = api_url
        self.data_loader = build_api_data_loader(api_url)
        self.strategy_loader = build_api_strategy_loader(api_url)
        super().__init__(address, _IndicatorsHandler)


def start_indicators_server(
    api_url: str,
    host: str = "0.0.0.0",
    port: int = 9102,
) -> ThreadingHTTPServer:
    """Start the chart indicator HTTP service in a background thread."""
    server = _IndicatorsServer((host, port), api_url)
    import threading

    thread = threading.Thread(
        target=server.serve_forever,
        name="engine-indicators-server",
        daemon=True,
    )
    thread.start()
    logger.info("indicators server listening on %s:%s", host, port)
    return server
