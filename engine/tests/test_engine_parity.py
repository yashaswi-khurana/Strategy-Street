"""Parity and causality guard tests for vectorized vs event-driven engines."""

from __future__ import annotations

import json
import math
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path

import pandas as pd
import pytest

from backtest import event_driven, vectorized
from backtest.event_driven import HistoryView, ReadOnlyBar
from backtest.types import BacktestConfig, SizingRule, validate_backtest_result_schema
from costs import fixed_ticks
from sdk import BaseStrategy, Signal
from sdk.examples import BuyAndHoldStrategy, EMACrossStrategy, RSIMeanReversionStrategy

IST = timezone(timedelta(hours=5, minutes=30))
FIXTURE_CSV = Path(__file__).parent / "fixtures" / "ohlcv.csv"


def _load_fixture_csv() -> pd.DataFrame:
    df = pd.read_csv(FIXTURE_CSV)
    ts = pd.to_datetime(df["bucket_time"])
    if ts.dt.tz is None:
        ts = ts.dt.tz_localize("Asia/Kolkata")
    else:
        ts = ts.dt.tz_convert("Asia/Kolkata")
    df["bucket_time"] = ts
    if "oi" not in df.columns:
        df["oi"] = 0
    return df


def _make_trending_df(n: int = 120) -> pd.DataFrame:
    ts = [
        datetime(2024, 2, 1, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(n)
    ]
    closes = [100.0 + 0.4 * i + 2.0 * math.sin(i / 5.0) for i in range(n)]
    opens = [closes[0]] + [closes[i - 1] + 0.05 for i in range(1, n)]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": [max(o, c) + 0.8 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 0.8 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": [15_000 + (i % 7) * 500 for i in range(n)],
            "oi": [0] * n,
        }
    )


def _make_oscillating_df(n: int = 120) -> pd.DataFrame:
    ts = [
        datetime(2024, 3, 1, 9, 15, tzinfo=IST) + timedelta(minutes=5 * i)
        for i in range(n)
    ]
    closes = [200.0 + 10.0 * math.sin(i / 4.0) for i in range(n)]
    opens = [closes[0]] + closes[:-1]
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": opens,
            "high": [max(o, c) + 1.0 for o, c in zip(opens, closes)],
            "low": [min(o, c) - 1.0 for o, c in zip(opens, closes)],
            "close": closes,
            "volume": [20_000] * n,
            "oi": [0] * n,
        }
    )


class _DualBuyAndHold(BuyAndHoldStrategy):
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        return Signal.BUY if len(history) == 0 else Signal.HOLD


class _DualEMACross(EMACrossStrategy):
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        fast = int(self.params["ema_fast"])
        slow = int(self.params["ema_slow"])
        rsi_period = int(self.params["rsi_period"])

        closes = pd.concat(
            [history["close"], pd.Series([current_bar["close"]])],
            ignore_index=True,
        )
        if len(closes) < 2:
            return Signal.HOLD

        ema_fast = closes.ewm(span=fast, adjust=False).mean()
        ema_slow = closes.ewm(span=slow, adjust=False).mean()

        delta = closes.diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        rs = gain / loss.replace(0.0, float("nan"))
        rsi = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

        f_cur, f_prev = float(ema_fast.iloc[-1]), float(ema_fast.iloc[-2])
        s_cur, s_prev = float(ema_slow.iloc[-1]), float(ema_slow.iloc[-2])
        r_cur = float(rsi.iloc[-1])

        if f_cur > s_cur and f_prev <= s_prev and r_cur > 50.0:
            return Signal.BUY
        if f_cur < s_cur and f_prev >= s_prev:
            return Signal.SELL
        return Signal.HOLD


class _DualRSIMeanReversion(RSIMeanReversionStrategy):
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        period = int(self.params["rsi_period"])
        oversold = float(self.params["oversold"])
        overbought = float(self.params["overbought"])

        closes = pd.concat(
            [history["close"], pd.Series([current_bar["close"]])],
            ignore_index=True,
        )
        delta = closes.diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / period, adjust=False).mean()
        rs = gain / loss.replace(0.0, float("nan"))
        rsi = float((100.0 - (100.0 / (1.0 + rs))).fillna(50.0).iloc[-1])

        if rsi < oversold:
            return Signal.BUY
        if rsi > overbought:
            return Signal.SELL
        return Signal.HOLD


@pytest.mark.parametrize(
    ("fixture_name", "strategy_cls"),
    [
        ("csv", _DualBuyAndHold),
        ("csv", _DualEMACross),
        ("trending", _DualEMACross),
        ("trending", _DualRSIMeanReversion),
        ("oscillating", _DualEMACross),
        ("oscillating", _DualRSIMeanReversion),
    ],
)
def test_vectorized_vs_event_driven_exact_parity(
    fixture_name: str,
    strategy_cls: type[BaseStrategy],
) -> None:
    if fixture_name == "csv":
        df = _load_fixture_csv()
    elif fixture_name == "trending":
        df = _make_trending_df()
    else:
        df = _make_oscillating_df()

    cfg = BacktestConfig(
        timeframe="5m",
        initial_capital=Decimal("100000.00"),
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=Decimal("100000.00"),
        slippage_model=fixed_ticks(1),
        participation_cap_pct=Decimal("0.25"),
        allow_short=False,
    )

    vec_res = vectorized.run(df, strategy_cls(), cfg)
    evt_res = event_driven.run(
        df,
        strategy_cls(),
        cfg,
        warmup_bars=0,
        history_window=len(df),
    )

    assert vec_res.status == "ok"
    assert evt_res.status == "ok"
    assert evt_res.trades == vec_res.trades
    assert evt_res.metrics == vec_res.metrics
    assert evt_res.equity == vec_res.equity
    assert evt_res.drawdown == vec_res.drawdown
    assert evt_res.meta["limitations"] == vec_res.meta["limitations"]


def test_history_view_blocks_future_read_and_mutation() -> None:
    df = _make_trending_df(20)
    hv = HistoryView.from_dataframe(df.iloc[:5])
    assert isinstance(hv, pd.DataFrame)
    assert len(hv) == 5

    # Reading valid historical bars works
    _ = hv.iloc[0]
    _ = hv.iloc[4]
    _ = hv.iloc[-1]
    _ = hv.iloc[0:5]

    # Trying to read row i (len) or i+1 raises IndexError
    with pytest.raises(IndexError):
        _ = hv.iloc[5]
    with pytest.raises(IndexError):
        _ = hv.iloc[6]
    with pytest.raises(IndexError):
        _ = hv.iloc[-6]
    with pytest.raises(IndexError):
        _ = hv.iloc[0:6]
    with pytest.raises(IndexError):
        _ = hv.iloc[5:6]

    # Trying to mutate raises PermissionError
    with pytest.raises(PermissionError):
        hv["close"] = 999.0
    with pytest.raises(PermissionError):
        hv.iloc[0, 1] = 999.0
    with pytest.raises(PermissionError):
        hv.loc[0, "close"] = 999.0
    with pytest.raises(PermissionError):
        hv.at[0, "close"] = 999.0
    with pytest.raises(PermissionError):
        hv.iat[0, 1] = 999.0
    with pytest.raises(PermissionError):
        hv.insert(0, "extra", 1.0)
    with pytest.raises(PermissionError):
        hv.pop("close")
    with pytest.raises(PermissionError):
        hv.drop(columns=["close"], inplace=True)

    # Underlying numpy buffer is read-only
    arr = hv["close"].to_numpy()
    assert arr.flags.writeable is False
    with pytest.raises(ValueError):
        arr[0] = 999.0

    # Source df was never mutated
    assert df["close"].iloc[0] != 999.0

    # ReadOnlyBar blocks mutation
    bar = ReadOnlyBar.from_series(df.iloc[5])
    with pytest.raises(PermissionError):
        bar["close"] = 999.0


def test_on_bar_strictly_causal_window_and_warmup() -> None:
    df = _make_trending_df(40)
    observed: list[tuple[int, pd.Timestamp]] = []

    class _SpyStrategy(BaseStrategy):
        params = {"ema_fast": 5}

        def generate_signals(self, frame: pd.DataFrame) -> pd.DataFrame:
            out = frame.copy()
            out["signal"] = 0
            return out

        def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
            assert isinstance(history, HistoryView)
            assert isinstance(current_bar, ReadOnlyBar)
            # History must strictly precede current_bar
            if len(history) > 0:
                assert history["bucket_time"].max() < current_bar["bucket_time"]
            # History length must not exceed warmup_bars + history_window (5 + 10 = 15)
            assert len(history) <= 15
            # Attempting to read index len(history) (current bar) must raise
            with pytest.raises(IndexError):
                _ = history.iloc[len(history)]
            observed.append((len(history), current_bar["bucket_time"]))
            return Signal.HOLD

    res = event_driven.run(df, _SpyStrategy(), history_window=10)
    assert res.status == "ok"
    # warmup_bars=5 => first 5 bars (0..4) skipped, remaining 35 bars (5..39) called
    assert len(observed) == 35
    assert observed[0][0] == 5
    assert observed[-1][0] == 15


def test_event_driven_cli_json_output(tmp_path: Path) -> None:
    out_file = tmp_path / "evt.json"
    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "engine.backtest.event_driven",
            "--csv",
            str(FIXTURE_CSV),
            "--strategy",
            "ema_cross",
            "--tf",
            "5m",
            "--capital",
            "100000",
            "--json",
            str(out_file),
        ],
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    payload = json.loads(out_file.read_text(encoding="utf-8"))
    validate_backtest_result_schema(payload)
    assert payload["status"] == "ok"
    assert payload["meta"]["timeframe"] == "5m"
