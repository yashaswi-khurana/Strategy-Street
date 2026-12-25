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
from concurrent.futures import ThreadPoolExecutor, as_completed
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, cast
from urllib.parse import ParseResult, parse_qs, urlparse

import numpy as np
import pandas as pd

from backtest.execution import ExecutionSimulator
from backtest.robustness import run_robustness
from backtest.types import BacktestConfig, SizingRule
from backtest.walkforward import SplitMode
from sdk import StrategyContractError, execute_strategy
from engine.paper_eval import build_paper_decision
from worker.executor import (
    DataLoader,
    StrategyLoader,
    build_api_data_loader,
    build_api_strategy_loader,
)

logger = logging.getLogger(__name__)

_MAX_ROBUSTNESS_GRID_RUNS = 25
_MAX_ROBUSTNESS_FOLDS = 10
_SCREENER_MAX_WORKERS = 12
_SCREENER_MAX_SYMBOLS = 100
_SCREENER_TIMEOUT_SEC = 10.0
_SIGNAL_STATES = {1: "BUY", 0: "HOLD", -1: "SELL"}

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
    "3m": timedelta(days=7),
    "5m": timedelta(days=7),
    "10m": timedelta(days=7),
    "15m": timedelta(days=7),
    "30m": timedelta(days=7),
    "1h": timedelta(days=30),
    "3h": timedelta(days=30),
    "1d": timedelta(days=365),
    "15d": timedelta(days=3 * 365),
    "1mo": timedelta(days=5 * 365),
    "6mo": timedelta(days=10 * 365),
    "1y": timedelta(days=15 * 365),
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


def _build_debug_trace(
    out_df: pd.DataFrame,
    strategy: Any,
    timeframe: str,
    timestamps: list[datetime],
) -> dict[str, Any]:
    """Replay the deterministic simulator bar-by-bar for the signal inspector.

    Uses the same ``ExecutionSimulator`` as backtests, so the fills, charges and
    stop/take-profit reasons shown here are the ones a run would produce.
    """
    cfg = BacktestConfig(timeframe=timeframe)
    ts_iso = [ts.isoformat() for ts in timestamps]
    sim = ExecutionSimulator(cfg, timestamps, ts_iso, trace=True)
    signals = out_df["signal"].to_numpy(dtype=np.int64)
    opens = out_df["open"].to_numpy(dtype=np.float64)
    highs = out_df["high"].to_numpy(dtype=np.float64)
    lows = out_df["low"].to_numpy(dtype=np.float64)
    closes = out_df["close"].to_numpy(dtype=np.float64)
    volumes = out_df["volume"].to_numpy(dtype=np.int64)
    for i in range(len(out_df)):
        sim.on_bar(
            bar_idx=i,
            raw_signal=int(signals[i]),
            ref_open=float(opens[i]),
            ref_close=float(closes[i]),
            bar_vol=int(volumes[i]),
            low=float(lows[i]),
            high=float(highs[i]),
        )
    final_close = Decimal(str(closes[-1])) if len(out_df) else Decimal("0")
    sim.finalize(final_close=final_close, include_series=False)

    indicator_columns = [
        col
        for col in (*strategy.plot_overlays, *strategy.plot_subcharts)
        if col in out_df.columns and col != "signal"
    ]
    if not indicator_columns:
        reserved = {
            "bucket_time",
            "open",
            "high",
            "low",
            "close",
            "volume",
            "oi",
            "signal",
        }
        indicator_columns = [
            str(col)
            for col in out_df.columns
            if col not in reserved and pd.api.types.is_numeric_dtype(out_df[col].dtype)
        ]

    bars: list[dict[str, Any]] = []
    for i, row in enumerate(sim.trace_rows or []):
        indicators: dict[str, float | None] = {}
        for col in indicator_columns:
            try:
                value = float(out_df[col].iloc[i])
            except (TypeError, ValueError):
                continue
            indicators[col] = value if math.isfinite(value) else None
        bars.append(
            {
                "time": int(timestamps[i].timestamp()),
                "open": float(opens[i]),
                "high": float(highs[i]),
                "low": float(lows[i]),
                "close": float(closes[i]),
                "volume": int(volumes[i]),
                "indicators": indicators,
                **row,
            }
        )

    net_pnl = sum(float(trade.net_pnl) for trade in sim.trades)
    return {
        "config": {
            "timeframe": timeframe,
            "initial_capital": float(cfg.initial_capital),
            "signal_lag_bars": cfg.signal_lag_bars,
            "sizing_rule": cfg.sizing_rule.value,
            "segment": cfg.segment.value,
            "cost_config_version": cfg.cost_config.version,
        },
        "summary": {"trades": len(sim.trades), "net_pnl": round(net_pnl, 2)},
        "bars": bars,
    }


def build_indicator_payload(
    version_id: str,
    symbol: str,
    timeframe: str,
    from_iso: str = "",
    to_iso: str = "",
    *,
    data_loader: DataLoader,
    strategy_loader: StrategyLoader,
    include_trace: bool = False,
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

    # One marker per signal transition, so the chart shows where the strategy
    # actually enters/exits instead of an arrow on every bar it wants to be long.
    signals: list[dict[str, Any]] = []
    prev_signal = 0
    for ts, sig, close in zip(
        timestamps,
        out_df["signal"].to_numpy(),
        out_df["close"].to_numpy(),
    ):
        signal = int(sig)
        if signal != 0 and signal != prev_signal:
            signals.append(
                {
                    "time": int(ts.timestamp()),
                    "side": "BUY" if signal > 0 else "SELL",
                    "price": float(close),
                }
            )
        prev_signal = signal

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

    payload: dict[str, Any] = {
        "version_id": version_id,
        "symbol": symbol,
        "timeframe": timeframe,
        "from": start_iso,
        "to": end_iso,
        "bars": len(out_df),
        "warmup_bars": int(getattr(strategy, "warmup_bars", 0) or 0),
        "overlays": overlays,
        "subcharts": subcharts,
        "signals": signals,
        "skipped": skipped,
    }
    if include_trace:
        payload["debug"] = _build_debug_trace(out_df, strategy, timeframe, timestamps)
    return payload


def build_screener_payload(
    version_id: str,
    symbols: list[str],
    timeframe: str,
    from_iso: str = "",
    to_iso: str = "",
    *,
    data_loader: DataLoader,
    strategy_loader: StrategyLoader,
    timeout_sec: float = _SCREENER_TIMEOUT_SEC,
    max_workers: int = _SCREENER_MAX_WORKERS,
) -> dict[str, Any]:
    """Evaluate one saved strategy on the latest bar of each requested symbol."""
    version_id = version_id.strip()
    timeframe = timeframe.strip() or "5m"
    if not version_id:
        raise ValueError("version_id is required")
    normalized: list[str] = []
    seen: set[str] = set()
    for raw in symbols:
        symbol = raw.strip().upper()
        if symbol and symbol not in seen:
            seen.add(symbol)
            normalized.append(symbol)
    if not normalized:
        raise ValueError("symbols are required")
    if len(normalized) > _SCREENER_MAX_SYMBOLS:
        raise ValueError(
            f"at most {_SCREENER_MAX_SYMBOLS} symbols can be scanned per request"
        )

    # Fail fast on an unreadable strategy/version before touching market data.
    strategy_loader({"strategy_version_id": version_id})

    start_iso, end_iso = _resolve_range(timeframe, from_iso, to_iso)
    order = {symbol: idx for idx, symbol in enumerate(normalized)}

    def _scan(symbol: str) -> dict[str, Any]:
        df = data_loader(
            {
                "symbol": symbol,
                "timeframe": timeframe,
                "from": start_iso,
                "to": end_iso,
                "timeout_sec": timeout_sec,
            }
        )
        if df is None or len(df) == 0:
            raise ValueError(f"no candles found for {symbol} ({timeframe})")
        strategy = strategy_loader({"strategy_version_id": version_id})
        out = execute_strategy(strategy, df, check_causality=False)
        signal = int(out["signal"].iloc[-1])
        return {
            "symbol": symbol,
            "signal": signal,
            "state": _SIGNAL_STATES.get(signal, "HOLD"),
            "price": float(out["close"].iloc[-1]),
            "bar_time": pd.Timestamp(out["bucket_time"].iloc[-1]).isoformat(),
            "bars": int(len(out)),
        }

    results: list[dict[str, Any]] = []
    errors: list[dict[str, str]] = []
    workers = max(1, min(max_workers, len(normalized)))
    with ThreadPoolExecutor(max_workers=workers) as pool:
        futures = {pool.submit(_scan, symbol): symbol for symbol in normalized}
        for future in as_completed(futures):
            symbol = futures[future]
            try:
                results.append(future.result())
            except Exception as exc:  # noqa: BLE001 - partial scan reports per-symbol failures
                errors.append({"symbol": symbol, "error": str(exc)})

    results.sort(key=lambda row: order[str(row["symbol"])])
    errors.sort(key=lambda row: order[str(row["symbol"])])
    return {
        "version_id": version_id,
        "timeframe": timeframe,
        "generated_at": datetime.now(timezone.utc).isoformat(),
        "results": results,
        "errors": errors,
    }


class _IndicatorsHandler(BaseHTTPRequestHandler):
    server: "_IndicatorsServer"

    def do_POST(self) -> None:  # noqa: N802 - stdlib handler API
        parsed = urlparse(self.path)
        if parsed.path != "/paper/evaluate":
            self._write_json(404, {"error": "not found"})
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
        except ValueError:
            length = 0
        if length <= 0 or length > 10 * 1024 * 1024:
            self._write_json(400, {"error": "invalid request body size"})
            return
        try:
            payload = json.loads(self.rfile.read(length).decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            self._write_json(400, {"error": f"invalid JSON: {exc}"})
            return
        try:
            decision = build_paper_decision(
                payload, strategy_loader=self.server.strategy_loader
            )
        except (ValueError, StrategyContractError) as exc:
            self._write_json(400, {"error": str(exc)})
            return
        except Exception as exc:  # noqa: BLE001 - surface strategy errors to caller
            logger.warning("paper evaluation failed: %s", exc)
            self._write_json(502, {"error": str(exc)})
            return
        self._write_json(200, decision)

    def do_GET(self) -> None:  # noqa: N802 - stdlib handler API
        parsed = urlparse(self.path)
        if parsed.path == "/healthz":
            self._write_json(200, {"status": "ok"})
            return
        if parsed.path == "/robustness":
            self._handle_robustness(parsed)
            return
        if parsed.path == "/screener":
            self._handle_screener(parsed)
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
                include_trace=one("trace") in ("1", "true", "yes"),
            )
        except Exception as exc:  # noqa: BLE001 - surface strategy errors to caller
            logger.warning("indicator computation failed: %s", exc)
            self._write_json(502, {"error": str(exc)})
            return

        payload["elapsed_ms"] = int((time.perf_counter() - started) * 1000)
        self._write_json(200, payload)

    def _handle_robustness(self, parsed: ParseResult) -> None:
        """Run walk-forward validation plus sensitivity and trade bootstrap."""
        query = parse_qs(parsed.query)

        def one(key: str, default: str = "") -> str:
            values = query.get(key)
            if not values:
                return default
            return values[0].strip()

        version_id = one("version_id") or one("vid")
        symbol = one("symbol").upper()
        timeframe = one("tf", "5m") or "5m"
        if not version_id or not symbol:
            self._write_json(
                400, {"error": "version_id and symbol query parameters are required"}
            )
            return

        raw_grid = one("grid")
        if not raw_grid:
            self._write_json(
                400, {"error": "grid query parameter is required (JSON object)"}
            )
            return
        try:
            grid_obj = json.loads(raw_grid)
        except json.JSONDecodeError as exc:
            self._write_json(400, {"error": f"invalid grid JSON: {exc}"})
            return
        if not isinstance(grid_obj, dict) or not grid_obj:
            self._write_json(400, {"error": "grid must be a non-empty JSON object"})
            return
        grid: dict[str, list[Any]] = {}
        for key, values in grid_obj.items():
            vals = list(values) if isinstance(values, list) else [values]
            if not vals:
                self._write_json(
                    400, {"error": f"grid entry {key!r} must not be empty"}
                )
                return
            grid[str(key)] = vals

        try:
            is_pct = float(one("is_pct", "0.7"))
            folds = int(one("folds", "4"))
            iterations = int(one("iterations", "1000"))
            seed = int(one("seed", "7"))
            capital = Decimal(one("capital", "100000"))
        except ValueError as exc:
            self._write_json(400, {"error": f"invalid numeric parameter: {exc}"})
            return
        mode_raw = one("mode", "chronological") or "chronological"
        if not (0.1 <= is_pct <= 0.95):
            self._write_json(400, {"error": "is_pct must be in [0.1, 0.95]"})
            return
        if not (1 <= folds <= _MAX_ROBUSTNESS_FOLDS):
            self._write_json(
                400, {"error": f"folds must be in [1, {_MAX_ROBUSTNESS_FOLDS}]"}
            )
            return
        if not (100 <= iterations <= 5000):
            self._write_json(400, {"error": "iterations must be in [100, 5000]"})
            return
        if capital <= 0:
            self._write_json(400, {"error": "capital must be positive"})
            return
        if mode_raw not in ("chronological", "rolling"):
            self._write_json(
                400, {"error": "mode must be 'chronological' or 'rolling'"}
            )
            return
        mode = cast(SplitMode, mode_raw)

        from_iso = one("from")
        to_iso = one("to")
        started = time.perf_counter()
        try:
            df = self.server.data_loader(
                {
                    "symbol": symbol,
                    "timeframe": timeframe,
                    "from": from_iso,
                    "to": to_iso,
                    # A sweep multiplies bars by grid x folds; keep it bounded.
                    "limits": {"max_bars": 20000},
                    # Fail fast on a cold range instead of hanging the request;
                    # the API's backfill keeps running, so a retry is warm.
                    "timeout_sec": 45,
                }
            )
            if df is None or len(df) == 0:
                raise ValueError(f"no candles found for {symbol} ({timeframe})")
            cfg = BacktestConfig(
                timeframe=timeframe,
                initial_capital=capital,
                sizing_rule=SizingRule.FIXED_CAPITAL,
                sizing_value=capital,
            )
            strategy_loader = self.server.strategy_loader

            def factory(**params: Any) -> Any:
                return strategy_loader(
                    {"strategy_version_id": version_id, "params": params}
                )

            payload = run_robustness(
                df,
                factory,
                grid,
                cfg,
                is_pct=is_pct,
                mode=mode,
                folds=folds,
                rank_by=one("rank_by", "sharpe") or "sharpe",
                sensitivity_metric=one("metric", "sharpe") or "sharpe",
                bootstrap_iterations=iterations,
                bootstrap_seed=seed,
                max_runs=_MAX_ROBUSTNESS_GRID_RUNS,
                by_session=one("by_session") in ("1", "true", "yes"),
            )
        except TimeoutError:
            self._write_json(
                503,
                {
                    "error": (
                        "market data for this range is still being prepared; "
                        "retry in about a minute"
                    ),
                    "code": "data_preparing",
                },
            )
            return
        except (ValueError, TypeError) as exc:
            self._write_json(400, {"error": str(exc)})
            return
        except Exception as exc:  # noqa: BLE001 - surface strategy errors to caller
            logger.warning("robustness computation failed: %s", exc)
            self._write_json(502, {"error": str(exc)})
            return

        payload["version_id"] = version_id
        payload["symbol"] = symbol
        payload["timeframe"] = timeframe
        payload["from"] = from_iso
        payload["to"] = to_iso
        payload["elapsed_ms"] = int((time.perf_counter() - started) * 1000)
        self._write_json(200, payload)

    def _handle_screener(self, parsed: ParseResult) -> None:
        query = parse_qs(parsed.query)

        def one(key: str, default: str = "") -> str:
            values = query.get(key)
            if not values:
                return default
            return values[0].strip()

        version_id = one("version_id") or one("vid")
        symbols_raw = one("symbols")
        timeframe = one("tf", "5m") or "5m"
        if not version_id or not symbols_raw:
            self._write_json(
                400, {"error": "version_id and symbols query parameters are required"}
            )
            return
        symbols = [part for part in symbols_raw.split(",") if part.strip()]
        started = time.perf_counter()
        try:
            payload = build_screener_payload(
                version_id,
                symbols,
                timeframe,
                one("from"),
                one("to"),
                data_loader=self.server.data_loader,
                strategy_loader=self.server.strategy_loader,
            )
        except ValueError as exc:
            self._write_json(400, {"error": str(exc)})
            return
        except Exception as exc:  # noqa: BLE001 - surface engine errors to caller
            logger.warning("screener computation failed: %s", exc)
            self._write_json(502, {"error": str(exc)})
            return
        errors = payload.get("errors") or []
        if (
            not payload.get("results")
            and errors
            and all("timed out" in str(row.get("error", "")).lower() for row in errors)
        ):
            self._write_json(
                503,
                {
                    "error": (
                        "market data for these symbols is still being prepared; "
                        "retry in about a minute"
                    ),
                    "code": "data_preparing",
                },
            )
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
