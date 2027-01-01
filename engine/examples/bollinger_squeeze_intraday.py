"""Bollinger Band squeeze breakout intraday strategy.

Rules (causal, closed-bar signals; the engine executes at the next bar open):
  * Bollinger Bands: 20-bar SMA basis (the middle gray line) with upper and
    lower bands at 2 population standard deviations (``bb_period``,
    ``bb_std``). Band width is ``upper - lower``.
  * Narrow band: the previous bar's width is at or below the rolling
    ``squeeze_percentile`` quantile of width over ``squeeze_lookback`` bars.
  * Widening from narrow: the current bar's width is greater than the previous
    bar's width (the squeeze releases).
  * BUY: the close crosses above the basis (previous close <= previous basis,
    current close > basis) on a bar where the bands widen from narrow.
  * SELL/short: the close crosses below the basis (previous close >= previous
    basis, current close < basis) on a bar where the bands widen from narrow.
  * Profit booking for a long: the bar touches the upper band in its high, or
    the close comes back to/below the basis.
  * Profit booking for a short: the bar touches the lower band in its low, or
    the close comes back to/above the basis.

In intraday (MIS) mode the engine only supports long and short signals, so an
exit emits the opposite signal and flips the side. In Investment mode a long
exit closes to flat and shorts are not opened. In intraday mode position state
resets at each IST day boundary, and the engine squares off open positions on
each session's last bar. Bars where the bands or squeeze threshold are still
warming up emit HOLD.

Overlays: ``bb_mid``, ``bb_upper``, ``bb_lower``.
Subchart: ``bb_width``.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import IST_TIMEZONE, BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "bb_period": 20,
        "bb_std": 2.0,
        "squeeze_lookback": 60,
        "squeeze_percentile": 0.25,
        "warmup_bars": 80,
        "product": "intraday",
    }
    plot_overlays = ["bb_mid", "bb_upper", "bb_lower"]
    plot_subcharts = ["bb_width"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st: dict[str, int] = {"pos": 0}

    def on_start(self) -> None:
        self._st = {"pos": 0}

    def _allows_short(self) -> bool:
        return (
            str(self.params.get("product", "intraday")).strip().lower()
            != "investment"
        )

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        period = max(2, int(self.params["bb_period"]))
        lookback = max(2, int(self.params["squeeze_lookback"]))
        std_mult = float(self.params["bb_std"])
        percentile = float(self.params["squeeze_percentile"])

        close = df["close"].astype("float64")
        high = df["high"].astype("float64")
        low = df["low"].astype("float64")

        basis = close.rolling(period, min_periods=period).mean()
        sigma = close.rolling(period, min_periods=period).std(ddof=0)
        upper = basis + std_mult * sigma
        lower = basis - std_mult * sigma
        width = upper - lower
        threshold = width.rolling(lookback, min_periods=lookback).quantile(
            percentile
        )

        prev_width = width.shift(1)
        prev_threshold = threshold.shift(1)
        prev_close = close.shift(1)
        prev_basis = basis.shift(1)

        expanding = (prev_width <= prev_threshold) & (width > prev_width)
        cross_up = (prev_close <= prev_basis) & (close > basis)
        cross_down = (prev_close >= prev_basis) & (close < basis)
        exit_long = (high >= upper) | (close <= basis)
        exit_short = (low <= lower) | (close >= basis)

        times = pd.to_datetime(df["bucket_time"])
        if times.dt.tz is not None:
            times = times.dt.tz_convert(IST_TIMEZONE)
        days = times.dt.strftime("%Y-%m-%d").to_numpy()

        return {
            "bb_mid": basis.to_numpy(dtype=float),
            "bb_upper": upper.to_numpy(dtype=float),
            "bb_lower": lower.to_numpy(dtype=float),
            "bb_width": width.to_numpy(dtype=float),
            "long_setup": (expanding & cross_up).to_numpy(dtype=bool),
            "short_setup": (expanding & cross_down).to_numpy(dtype=bool),
            "exit_long": exit_long.to_numpy(dtype=bool),
            "exit_short": exit_short.to_numpy(dtype=bool),
            "days": days,
        }

    def _next_signal(
        self, st: dict[str, int], ind: dict[str, np.ndarray], i: int
    ) -> Signal:
        if i < 1:
            return Signal.HOLD
        allow_short = self._allows_short()
        if allow_short and ind["days"][i] != ind["days"][i - 1]:
            st["pos"] = 0
        pos = int(st["pos"])

        if pos == 0:
            if bool(ind["long_setup"][i]):
                st["pos"] = 1
                return Signal.BUY
            if allow_short and bool(ind["short_setup"][i]):
                st["pos"] = -1
                return Signal.SELL
            return Signal.HOLD

        if pos == 1:
            if bool(ind["exit_long"][i]):
                st["pos"] = -1 if allow_short else 0
                return Signal.SELL
            return Signal.HOLD

        if bool(ind["exit_short"][i]):
            st["pos"] = 1 if allow_short else 0
            return Signal.BUY
        return Signal.HOLD

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        signals = np.zeros(n, dtype=np.int64)
        st: dict[str, int] = {"pos": 0}
        for i in range(max(int(self.warmup_bars), 1), n):
            signals[i] = int(self._next_signal(st, ind, i))

        out["signal"] = pd.Series(signals, index=out.index, dtype="int64")
        out["bb_mid"] = ind["bb_mid"]
        out["bb_upper"] = ind["bb_upper"]
        out["bb_lower"] = ind["bb_lower"]
        out["bb_width"] = ind["bb_width"]
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        if len(history) < int(self.warmup_bars):
            return Signal.HOLD
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        ind = self._indicators(combined)
        return self._next_signal(self._st, ind, len(combined) - 1)
