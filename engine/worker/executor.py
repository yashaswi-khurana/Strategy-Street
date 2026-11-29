"""Warm backtest job executor with preloaded pandas/numpy and artifact storage."""

from __future__ import annotations

import json
import resource
import time
from collections.abc import Callable
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from typing import Any

# Preloaded at module import so per-job overhead stays well under 200 ms.
import numpy as np  # noqa: F401
import pandas as pd

from backtest import BacktestConfig, SizingRule
from backtest import run as run_backtest
from sdk import BaseStrategy
from sdk.examples import (
    BuyAndHoldStrategy,
    EMACrossStrategy,
    RSIMeanReversionStrategy,
)

from .artifacts import ArtifactStore

_IST = timezone(timedelta(hours=5, minutes=30))

_BUILTIN_STRATEGIES: dict[str, type[BaseStrategy]] = {
    "buy_and_hold": BuyAndHoldStrategy,
    "ema_cross": EMACrossStrategy,
    "rsi_mean_reversion": RSIMeanReversionStrategy,
}

DataLoader = Callable[[dict[str, Any]], pd.DataFrame]
JobHandler = Callable[[dict[str, Any], Callable[[], bool]], dict[str, Any]]


@dataclass(frozen=True, slots=True)
class ExecutedJob:
    """Normalized outcome of executing a single BacktestJob."""

    job_id: str
    run_id: str
    status: str  # "ok" | "failed" | "cancelled"
    metrics: dict[str, Any] | None
    trades_uri: str
    error: str
    usage: dict[str, Any]

    def to_dict(self) -> dict[str, Any]:
        return {
            "job_id": self.job_id,
            "run_id": self.run_id,
            "status": self.status,
            "metrics": self.metrics,
            "trades_uri": self.trades_uri,
            "error": self.error,
            "usage": self.usage,
        }


def _default_data_loader(job: dict[str, Any]) -> pd.DataFrame:
    limits = job.get("limits") or {}
    n_bars = int(limits.get("max_bars") or 120)
    n_bars = max(30, n_bars)
    t0 = datetime(2024, 1, 1, 9, 15, tzinfo=_IST)
    ts = [t0 + timedelta(minutes=5 * i) for i in range(n_bars)]
    idx = np.arange(n_bars, dtype=np.float64)
    closes = 100.0 + 0.05 * idx + 2.0 * np.sin(idx / 5.0)
    opens = np.empty_like(closes)
    opens[0] = closes[0]
    opens[1:] = closes[:-1]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": np.maximum(opens, closes) + 0.5,
            "low": np.minimum(opens, closes) - 0.5,
            "close": closes,
            "volume": np.full(n_bars, 25_000, dtype=np.int64),
            "oi": np.zeros(n_bars, dtype=np.int64),
        }
    )


def _resolve_strategy(job: dict[str, Any]) -> BaseStrategy:
    ref = str(job.get("source_ref") or job.get("strategy_version_id") or "ema_cross")
    params = dict(job.get("params") or {})
    if ref in _BUILTIN_STRATEGIES:
        return _BUILTIN_STRATEGIES[ref](**params)
    # Default fallback to EMACrossStrategy for unknown demo refs
    if ref.startswith("builtin:"):
        name = ref.split(":", 1)[1]
        if name in _BUILTIN_STRATEGIES:
            return _BUILTIN_STRATEGIES[name](**params)
    return EMACrossStrategy(**params)


def _peak_rss_mb() -> float:
    usage = resource.getrusage(resource.RUSAGE_SELF)
    return round(usage.ru_maxrss / 1024.0, 3)


class WarmJobExecutor:
    """Executes BacktestJobs in-process with preloaded scientific stack."""

    def __init__(
        self,
        artifact_store: ArtifactStore,
        *,
        data_loader: DataLoader | None = None,
        custom_handler: JobHandler | None = None,
    ) -> None:
        self._artifacts = artifact_store
        self._data_loader = data_loader or _default_data_loader
        self._custom_handler = custom_handler
        self._warm_ready = True

    @property
    def warm_ready(self) -> bool:
        return self._warm_ready

    def execute(
        self,
        job: dict[str, Any],
        cancel_check: Callable[[], bool] | None = None,
    ) -> ExecutedJob:
        job_id = str(job["job_id"])
        run_id = str(job["run_id"])
        t0 = time.perf_counter()
        cpu0 = time.process_time()
        check = cancel_check or (lambda: False)

        if check():
            dur_ms = int((time.perf_counter() - t0) * 1000)
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status="cancelled",
                metrics=None,
                trades_uri="",
                error="",
                usage={
                    "cpu_ms": 0,
                    "peak_rss_mb": _peak_rss_mb(),
                    "duration_ms": dur_ms,
                },
            )

        if self._custom_handler is not None:
            raw = self._custom_handler(job, check)
            dur_ms = int((time.perf_counter() - t0) * 1000)
            cpu_ms = int((time.process_time() - cpu0) * 1000)
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status=str(raw.get("status", "ok")),
                metrics=raw.get("metrics"),
                trades_uri=str(raw.get("trades_uri", "")),
                error=str(raw.get("error", "")),
                usage={
                    "cpu_ms": cpu_ms,
                    "peak_rss_mb": _peak_rss_mb(),
                    "duration_ms": dur_ms,
                },
            )

        df = self._data_loader(job)
        strategy = _resolve_strategy(job)
        cfg = BacktestConfig(
            timeframe=str(job.get("timeframe") or "5m"),
            initial_capital=Decimal("100000.00"),
            sizing_rule=SizingRule.FIXED_CAPITAL,
            sizing_value=Decimal("100000.00"),
        )
        res = run_backtest(df, strategy, cfg, cancel_check=check)

        dur_ms = int((time.perf_counter() - t0) * 1000)
        cpu_ms = int((time.process_time() - cpu0) * 1000)
        usage = {
            "cpu_ms": cpu_ms,
            "peak_rss_mb": _peak_rss_mb(),
            "duration_ms": dur_ms,
        }

        if res.status == "cancelled":
            return ExecutedJob(
                job_id=job_id,
                run_id=run_id,
                status="cancelled",
                metrics=None,
                trades_uri="",
                error="",
                usage=usage,
            )

        payload_dict = res.to_dict()
        blob = json.dumps(
            {
                "trades": payload_dict["trades"],
                "equity": payload_dict["equity"],
                "drawdown": payload_dict["drawdown"],
            },
            allow_nan=False,
        ).encode("utf-8")
        trades_uri = self._artifacts.save(job_id, "trades.json", blob)

        return ExecutedJob(
            job_id=job_id,
            run_id=run_id,
            status="ok",
            metrics=payload_dict["metrics"],
            trades_uri=trades_uri,
            error="",
            usage=usage,
        )
