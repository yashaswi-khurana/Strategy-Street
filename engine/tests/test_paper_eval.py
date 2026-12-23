from __future__ import annotations

from datetime import datetime, timedelta
from typing import Any
from zoneinfo import ZoneInfo

import pandas as pd
import pytest

from engine.paper_eval import build_paper_decision
from sdk import BaseStrategy, Signal, StrategyContractError

_IST = ZoneInfo("Asia/Kolkata")


def _bars(n: int = 4) -> list[dict[str, Any]]:
    start = datetime(2026, 12, 23, 9, 15, tzinfo=_IST)
    bars: list[dict[str, Any]] = []
    for i in range(n):
        close = 100.0 + i
        bars.append(
            {
                "bucket_time": (start + timedelta(minutes=15 * i)).isoformat(),
                "open": str(close),
                "high": str(close + 1),
                "low": str(close - 1),
                "close": str(close),
                "volume": 1000 + i,
                "oi": 0,
            }
        )
    return bars


def _payload(n: int = 4) -> dict[str, Any]:
    return {
        "deployment_id": "dep-1",
        "strategy_version_id": "ver-1",
        "symbol": "TCS",
        "timeframe": "15m",
        "bars": _bars(n),
    }


def test_generate_signals_fallback_returns_last_signal() -> None:
    class _Vector(BaseStrategy):
        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            out = df.copy()
            out["signal"] = [0, 1, 0, -1][: len(df)]
            return out

    dec = build_paper_decision(_payload(), strategy_loader=lambda job: _Vector())
    assert dec == {"signal": -1}


def test_on_bar_preserves_state_across_bars() -> None:
    class _Stateful(BaseStrategy):
        def __init__(self) -> None:
            self.seen = 0
            self.holding = False

        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            out = df.copy()
            out["signal"] = 0
            return out

        def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
            self.seen += 1
            if not self.holding and len(history) == 1:
                self.holding = True
                return Signal.BUY
            if self.holding and len(history) >= 2:
                self.holding = False
                return Signal.SELL
            return Signal.HOLD

    ctor_calls = 0

    def loader(job: dict[str, Any]) -> BaseStrategy:
        nonlocal ctor_calls
        ctor_calls += 1
        return _Stateful()

    dec = build_paper_decision(_payload(4), strategy_loader=loader)
    assert ctor_calls == 1
    # Replayed from bar 0: bar 1 BUY, bar 2 SELL, bar 3 HOLD.
    assert dec == {"signal": 0}


def test_rejects_missing_version_and_invalid_on_bar() -> None:
    with pytest.raises(ValueError):
        build_paper_decision({"bars": _bars()}, strategy_loader=lambda job: None)

    class _Bad(BaseStrategy):
        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            out = df.copy()
            out["signal"] = 0
            return out

        def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
            return Signal.BUY if len(history) == 0 else "bad"  # type: ignore[return-value]

    with pytest.raises(StrategyContractError):
        build_paper_decision(_payload(2), strategy_loader=lambda job: _Bad())


def test_bars_before_activation_are_history_only() -> None:
    class _CrossOnce(BaseStrategy):
        def __init__(self) -> None:
            self.holding = False

        def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
            out = df.copy()
            out["signal"] = 0
            return out

        def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
            if not self.holding:
                self.holding = True
                return Signal.BUY
            self.holding = False
            return Signal.SELL

    payload = _payload(4)
    # Activation after the first three bars: only the last bar is a live event.
    payload["activated_at"] = payload["bars"][-1]["bucket_time"]
    dec = build_paper_decision(payload, strategy_loader=lambda job: _CrossOnce())
    assert dec == {"signal": 1}
