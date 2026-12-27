"""Tests for the VWAP/EMA crossover intraday strategy example."""

from __future__ import annotations

import importlib.util
import math
from datetime import timedelta
from pathlib import Path
from typing import Any

import numpy as np
import pandas as pd
import pytest

from backtest import BacktestConfig, run_engine
from backtest.event_driven import HistoryView, ReadOnlyBar
from sandbox import validate_source
from sdk import execute_strategy

EXAMPLE = Path(__file__).parents[1] / "examples" / "vwap_ema_cross_intraday.py"
IST = "Asia/Kolkata"
EMA_PERIOD = 3

SMALL_PARAMS: dict[str, object] = {"ema_period": EMA_PERIOD}


def _load_strategy(**overrides: object) -> Any:
    spec = importlib.util.spec_from_file_location("vwap_ema_cross", EXAMPLE)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.UserStrategy(**{**SMALL_PARAMS, **overrides})


def _bars(
    days: list[tuple[str, list[tuple[float, float, float, float]]]],
    volumes: list[float] | None = None,
) -> pd.DataFrame:
    """Build 15m bars: each day is (YYYY-MM-DD, [(o,h,l,c), ...])."""
    stamps: list[pd.Timestamp] = []
    opens: list[float] = []
    highs: list[float] = []
    lows: list[float] = []
    closes: list[float] = []
    for date, rows in days:
        day_open = pd.Timestamp(f"{date} 09:15", tz=IST)
        for idx, (op, high, low, close) in enumerate(rows):
            stamps.append(day_open + timedelta(minutes=15 * idx))
            opens.append(op)
            highs.append(high)
            lows.append(low)
            closes.append(close)
    n = len(stamps)
    return pd.DataFrame(
        {
            "bucket_time": pd.DatetimeIndex(stamps),
            "open": np.array(opens, dtype=float),
            "high": np.array(highs, dtype=float),
            "low": np.array(lows, dtype=float),
            "close": np.array(closes, dtype=float),
            "volume": np.array(
                volumes if volumes is not None else [1000.0] * n, dtype=float
            ),
            "oi": np.zeros(n, dtype=np.int64),
        }
    )


def _flat(day: str, closes: list[float]) -> tuple[str, list[tuple[float, ...]]]:
    return (day, [(c, c, c, c) for c in closes])


def _wave_closes() -> list[float]:
    """24 flat-bar closes that swing VWAP above and below the 3-bar EMA."""
    return [round(100 + 8 * math.sin(0.9 * i), 2) for i in range(24)]


def _frame() -> pd.DataFrame:
    return _bars([_flat("2026-01-05", _wave_closes())])


def _two_day_frame() -> pd.DataFrame:
    closes = _wave_closes()
    return _bars([_flat("2026-01-05", closes), _flat("2026-01-06", closes)])


def test_source_passes_sandbox_validator() -> None:
    result = validate_source(EXAMPLE.read_text(encoding="utf-8"))
    assert result.valid, [d.message for d in result.diagnostics]


def test_buys_on_vwap_ema_cross_up_and_sells_on_cross_down() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    expected[[3, 8, 11, 15, 18, 22]] = [1, -1, 1, -1, 1, -1]
    assert np.array_equal(signals, expected), signals.tolist()

    # Every BUY bar has VWAP crossing up through EMA, every SELL crossing down.
    vwap = out["vwap"].to_numpy(dtype=float)
    ema = out["ema"].to_numpy(dtype=float)
    for i in range(1, len(out)):
        crossed_up = vwap[i - 1] <= ema[i - 1] and vwap[i] > ema[i]
        crossed_down = vwap[i - 1] >= ema[i - 1] and vwap[i] < ema[i]
        if int(signals[i]) == 1:
            assert crossed_up, i
        elif int(signals[i]) == -1:
            assert crossed_down, i


def test_ema_is_seeded_with_first_closes_mean() -> None:
    out = execute_strategy(_load_strategy(), _frame())
    closes = out["close"].to_numpy(dtype=float)
    ema = out["ema"].to_numpy(dtype=float)

    assert np.isnan(ema[: EMA_PERIOD - 1]).all()
    seed = float(np.mean(closes[:EMA_PERIOD]))
    assert ema[EMA_PERIOD - 1] == pytest.approx(seed)
    alpha = 2.0 / (EMA_PERIOD + 1.0)
    assert ema[EMA_PERIOD] == pytest.approx(
        alpha * closes[EMA_PERIOD] + (1.0 - alpha) * seed
    )


def test_vwap_is_volume_weighted_typical_price_anchored_per_session() -> None:
    df = _bars(
        [
            ("2026-01-05", [(12.0, 14.0, 8.0, 12.0), (16.0, 18.0, 12.0, 16.0)]),
            ("2026-01-06", [(20.0, 22.0, 18.0, 20.0)]),
        ],
        volumes=[100.0, 300.0, 500.0],
    )
    out = execute_strategy(_load_strategy(), df)
    tp0 = (14.0 + 8.0 + 12.0) / 3.0
    tp1 = (18.0 + 12.0 + 16.0) / 3.0
    assert out["vwap"].iloc[0] == pytest.approx(tp0)
    assert out["vwap"].iloc[1] == pytest.approx(
        (tp0 * 100.0 + tp1 * 300.0) / 400.0
    )
    # New session: the next day's VWAP does not carry yesterday's volume.
    assert out["vwap"].iloc[2] == pytest.approx((22.0 + 18.0 + 20.0) / 3.0)


def test_zero_volume_bars_hold_and_do_not_break_later_vwap() -> None:
    df = _bars(
        [
            (
                "2026-01-05",
                [
                    (100.0, 100.0, 100.0, 100.0),
                    (105.0, 105.0, 105.0, 105.0),
                    (101.0, 102.0, 100.0, 101.0),
                    (105.0, 105.0, 105.0, 105.0),
                ],
            )
        ],
        volumes=[0.0, 0.0, 100.0, 1000.0],
    )
    out = execute_strategy(_load_strategy(), df)
    assert out["vwap"].iloc[:2].isna().all()
    assert (out["signal"].iloc[:3] == 0).all()
    assert out["vwap"].iloc[2] == pytest.approx(101.0)
    assert out["vwap"].iloc[3] == pytest.approx(
        (101.0 * 100.0 + 105.0 * 1000.0) / 1100.0
    )
    # VWAP crosses above the EMA once the first non-zero volume bar closes.
    assert int(out["signal"].iloc[3]) == 1


def test_day_boundary_is_not_a_cross_and_intraday_resets() -> None:
    out = execute_strategy(_load_strategy(), _two_day_frame())
    signals = out["signal"].to_numpy(dtype=np.int64)

    expected = np.zeros(len(out), dtype=np.int64)
    expected[[3, 8, 11, 15, 18, 22]] = [1, -1, 1, -1, 1, -1]
    expected[[28, 32, 35, 39, 42, 46]] = [1, -1, 1, -1, 1, -1]
    assert np.array_equal(signals, expected), signals.tolist()
    # The first bar of day 2 is not a cross against day 1's VWAP.
    assert int(signals[24]) == 0
    assert out["vwap"].iloc[24] == pytest.approx(_wave_closes()[0])


def test_investment_mode_never_shorts() -> None:
    # Day opens with VWAP below EMA then crossing down: intraday shorts it,
    # investment stays flat until the first up-cross.
    closes = [
        100, 100, 100, 104, 108, 112, 106, 100, 94, 90, 94, 100, 106, 112, 106,
        100, 94,
    ]
    df = _bars([_flat("2026-01-05", closes)])

    intraday = execute_strategy(_load_strategy(), df)
    intra = intraday["signal"].to_numpy(dtype=np.int64)
    expected_intra = np.zeros(len(intra), dtype=np.int64)
    expected_intra[[3, 7, 12, 16]] = [-1, 1, -1, 1]
    assert np.array_equal(intra, expected_intra), intra.tolist()

    investment = execute_strategy(
        _load_strategy(product="investment"), df
    )
    inv = investment["signal"].to_numpy(dtype=np.int64)
    expected_inv = np.zeros(len(inv), dtype=np.int64)
    expected_inv[[7, 12, 16]] = [1, -1, 1]
    assert np.array_equal(inv, expected_inv), inv.tolist()


def test_vectorized_and_bar_by_bar_signals_match() -> None:
    df = _two_day_frame()
    vectorized = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    event_strategy = _load_strategy()
    event_strategy.on_start()
    try:
        for i in range(len(df)):
            history = HistoryView.from_dataframe(df.iloc[max(0, i - 500) : i])
            bar = ReadOnlyBar.from_series(df.iloc[i])
            got = int(event_strategy.on_bar(bar, history))
            assert got == int(vectorized[i]), f"bar {i}"
    finally:
        event_strategy.on_stop()


def test_future_bars_do_not_change_earlier_signals() -> None:
    df = _frame()
    baseline = execute_strategy(_load_strategy(), df)["signal"].to_numpy(
        dtype=np.int64
    )
    mutated = df.copy()
    mutated.loc[12:, ["open", "high", "low", "close"]] *= 1.5
    changed = execute_strategy(_load_strategy(), mutated)["signal"].to_numpy(
        dtype=np.int64
    )
    assert np.array_equal(baseline[:12], changed[:12])


def test_intraday_engines_run_and_square_off_every_session() -> None:
    df = _two_day_frame()
    cfg = BacktestConfig(timeframe="15m", intraday=True, allow_short=True)
    for engine_name in ("default", "bar-by-bar"):
        result = run_engine(engine_name, df, _load_strategy(), cfg)
        assert result.status == "ok"
        assert result.meta["engine"] == engine_name
        assert len(result.trades) > 0
        for trade in result.trades:
            assert trade.entry_time.date() == trade.exit_time.date()
