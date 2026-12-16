"""Tests for the live strategy screener payload builder."""

from __future__ import annotations

from pathlib import Path
from typing import Any

import pandas as pd
import pytest

from engine.indicators import build_screener_payload
from sdk import BaseStrategy

FIXTURE_PATH = Path(__file__).parent / "fixtures" / "ohlcv.csv"


class _LastCloseSignal(BaseStrategy):
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        last = float(df["close"].iloc[-1])
        df["signal"] = 1 if last > 100 else (-1 if last < 100 else 0)
        return df


def _frame(last_close: float) -> pd.DataFrame:
    df = pd.read_csv(FIXTURE_PATH).head(3).copy()
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    df["close"] = [100.0, 100.0, last_close]
    return df


def test_screener_reports_latest_signal_per_symbol_and_per_symbol_errors() -> None:
    frames = {
        "TCS": _frame(101.0),
        "INFY": _frame(99.0),
        "WIPRO": _frame(100.0),
    }
    jobs: list[dict[str, Any]] = []

    def data_loader(job: dict[str, Any]) -> pd.DataFrame:
        jobs.append(job)
        symbol = str(job["symbol"])
        if symbol == "FAIL":
            raise ValueError("no candles found for FAIL (5m)")
        return frames[symbol]

    def strategy_loader(job: dict[str, Any]) -> BaseStrategy:
        assert job["strategy_version_id"] == "ver-1"
        return _LastCloseSignal()

    payload = build_screener_payload(
        "ver-1",
        ["tcs", "INFY", "WIPRO", "FAIL"],
        "5m",
        data_loader=data_loader,
        strategy_loader=strategy_loader,
        timeout_sec=7.0,
    )

    assert payload["version_id"] == "ver-1"
    assert payload["timeframe"] == "5m"
    assert [row["symbol"] for row in payload["results"]] == ["TCS", "INFY", "WIPRO"]
    by_symbol = {row["symbol"]: row for row in payload["results"]}
    assert by_symbol["TCS"]["signal"] == 1
    assert by_symbol["TCS"]["state"] == "BUY"
    assert by_symbol["TCS"]["price"] == 101.0
    assert by_symbol["TCS"]["bars"] == 3
    assert by_symbol["TCS"]["bar_time"]
    assert by_symbol["INFY"]["state"] == "SELL"
    assert by_symbol["WIPRO"]["state"] == "HOLD"
    assert payload["errors"] == [
        {"symbol": "FAIL", "error": "no candles found for FAIL (5m)"}
    ]
    assert all(job["timeout_sec"] == 7.0 for job in jobs)


def test_screener_passes_lookback_window_to_data_loader() -> None:
    jobs: list[dict[str, Any]] = []

    def data_loader(job: dict[str, Any]) -> pd.DataFrame:
        jobs.append(job)
        return _frame(101.0)

    payload = build_screener_payload(
        "ver-1",
        ["TCS"],
        "5m",
        "2024-01-01T00:00:00+00:00",
        "2024-01-02T00:00:00+00:00",
        data_loader=data_loader,
        strategy_loader=lambda _job: _LastCloseSignal(),
    )

    assert len(payload["results"]) == 1
    assert jobs[0]["from"] == "2024-01-01T00:00:00+00:00"
    assert jobs[0]["to"] == "2024-01-02T00:00:00+00:00"


def test_screener_rejects_empty_or_oversized_symbol_lists() -> None:
    def loader(_job: dict[str, Any]) -> pd.DataFrame:
        return _frame(100.0)

    with pytest.raises(ValueError, match="symbols"):
        build_screener_payload(
            "ver-1",
            [],
            "5m",
            data_loader=loader,
            strategy_loader=lambda _job: _LastCloseSignal(),
        )
    with pytest.raises(ValueError, match="at most"):
        build_screener_payload(
            "ver-1",
            [f"S{i}" for i in range(101)],
            "5m",
            data_loader=loader,
            strategy_loader=lambda _job: _LastCloseSignal(),
        )


def test_screener_validates_strategy_before_scanning_symbols() -> None:
    called = False

    def loader(_job: dict[str, Any]) -> pd.DataFrame:
        nonlocal called
        called = True
        return _frame(100.0)

    def bad_strategy_loader(_job: dict[str, Any]) -> BaseStrategy:
        raise ValueError("strategy version missing")

    with pytest.raises(ValueError, match="strategy version missing"):
        build_screener_payload(
            "ver-1",
            ["TCS"],
            "5m",
            data_loader=loader,
            strategy_loader=bad_strategy_loader,
        )
    assert called is False
