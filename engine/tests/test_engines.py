"""Engine registry and external-adapter tests."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from decimal import Decimal

import numpy as np
import pandas as pd
import pytest

from backtest import ENGINE_NAMES, run_engine
from backtest.engines import normalize_engine
from backtest.types import BacktestConfig, validate_backtest_result_schema
from sdk.base_strategy import BaseStrategy, Signal
from sdk.examples import BuyAndHoldStrategy

IST = timezone(timedelta(hours=5, minutes=30))


def _bars(n: int = 40, start_minute: int = 16) -> pd.DataFrame:
    ts = [
        datetime(2024, 2, 1, 9, start_minute, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(n)
    ]
    closes = [100.0 + 0.3 * i for i in range(n)]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": closes,
            "high": [c + 0.5 for c in closes],
            "low": [c - 0.5 for c in closes],
            "close": closes,
            "volume": np.full(n, 20_000),
            "oi": np.zeros(n),
        }
    )


class _BarStrategy(BaseStrategy):
    params: dict[str, object] = {}

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        raise NotImplementedError("event-driven only")

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        if len(history) == 0:
            return Signal.BUY
        if len(history) == 20:
            return Signal.SELL
        return Signal.HOLD


def test_normalize_engine() -> None:
    assert ENGINE_NAMES == ("default", "bar-by-bar", "backtrader", "zipline")
    assert normalize_engine(None) == "default"
    assert normalize_engine("") == "default"
    assert normalize_engine("bar_by_bar") == "bar-by-bar"
    assert normalize_engine("vectorized") == "default"
    with pytest.raises(ValueError):
        normalize_engine("quantopian")


def test_signal_series_falls_back_to_on_bar() -> None:
    from backtest.engines import strategy_signal_series

    signals = strategy_signal_series(_bars(), _BarStrategy())
    assert signals[0] == 1
    assert signals[20] == -1


@pytest.mark.parametrize("engine", ["default", "bar-by-bar"])
def test_in_tree_engines_dispatch(engine: str) -> None:
    strategy = _BarStrategy() if engine == "bar-by-bar" else BuyAndHoldStrategy()
    result = run_engine(engine, _bars(), strategy, BacktestConfig())
    assert result.status == "ok"
    assert result.meta["engine"] == engine
    assert len(result.equity) == 40
    validate_backtest_result_schema(result.to_dict())


def test_backtrader_engine() -> None:
    pytest.importorskip("backtrader")
    result = run_engine(
        "backtrader", _bars(), BuyAndHoldStrategy(), BacktestConfig()
    )
    assert result.status == "ok"
    assert result.meta["engine"] == "backtrader"
    assert len(result.trades) == 1
    trade = result.trades[0]
    assert trade.entry_price == Decimal("100.3")
    assert trade.qty > 0
    assert result.metrics is not None and result.metrics.net_pnl is not None


def test_zipline_engine() -> None:
    zipline = pytest.importorskip("zipline")
    from zipline.utils.calendar_utils import get_calendar_names

    assert zipline is not None
    if "XBOM" not in get_calendar_names():
        pytest.skip("zipline build lacks the XBOM calendar")
    result = run_engine(
        "zipline",
        _bars(),
        BuyAndHoldStrategy(),
        BacktestConfig(),
        symbol="TEST",
    )
    assert result.status == "ok"
    assert result.meta["engine"] == "zipline"
    assert len(result.trades) == 1
    assert result.trades[0].qty > 0
    assert len(result.equity) == 40
