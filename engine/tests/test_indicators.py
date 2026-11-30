from __future__ import annotations

from datetime import datetime
from typing import Any
from zoneinfo import ZoneInfo

import pandas as pd
import pytest

from engine.indicators import build_indicator_payload
from sdk import BaseStrategy

_IST = ZoneInfo("Asia/Kolkata")


class _OverlayStrategy(BaseStrategy):
    plot_overlays = ["ema_fast"]
    plot_subcharts = ["rsi"]

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        out["ema_fast"] = out["close"].ewm(span=3, adjust=False).mean()
        out["rsi"] = 55.0
        out["rsi"] = out["rsi"].mask(out.index < 2)
        out["signal"] = 0
        return out


def _candles() -> pd.DataFrame:
    start = datetime(2024, 1, 1, 9, 15, tzinfo=_IST)
    rows: list[dict[str, Any]] = []
    for i in range(5):
        close = 100.0 + i
        rows.append(
            {
                "bucket_time": start.replace(minute=15 + i),
                "open": close,
                "high": close + 1,
                "low": close - 1,
                "close": close,
                "volume": 1000 + i,
                "oi": 0,
            }
        )
    return pd.DataFrame(rows)


def test_build_indicator_payload_returns_finite_overlay_and_subchart_points() -> None:
    payload = build_indicator_payload(
        "version-1",
        "tcs",
        "5m",
        "2024-01-01T00:00:00Z",
        "2024-01-02T00:00:00Z",
        data_loader=lambda job: _candles(),
        strategy_loader=lambda job: _OverlayStrategy(),
    )

    assert payload["symbol"] == "TCS"
    assert payload["timeframe"] == "5m"
    assert payload["bars"] == 5
    assert [o["name"] for o in payload["overlays"]] == ["ema_fast"]
    assert [s["name"] for s in payload["subcharts"]] == ["rsi"]

    overlay = payload["overlays"][0]
    assert len(overlay["data"]) == 5
    assert overlay["color"].startswith("#")
    assert all(isinstance(p["time"], int) for p in overlay["data"])
    assert all(isinstance(p["value"], float) for p in overlay["data"])

    # Leading NaN warmup values are dropped, not sent to lightweight-charts.
    subchart = payload["subcharts"][0]
    assert len(subchart["data"]) == 3


def test_build_indicator_payload_requires_version_and_symbol() -> None:
    with pytest.raises(ValueError):
        build_indicator_payload(
            "",
            "TCS",
            "5m",
            data_loader=lambda job: _candles(),
            strategy_loader=lambda job: _OverlayStrategy(),
        )
    with pytest.raises(ValueError):
        build_indicator_payload(
            "version-1",
            "",
            "5m",
            data_loader=lambda job: _candles(),
            strategy_loader=lambda job: _OverlayStrategy(),
        )
