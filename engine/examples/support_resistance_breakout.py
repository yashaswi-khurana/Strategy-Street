"""Previous-day support/resistance narrow-range breakout strategy.

Rules (causal, closed-bar signals; the engine executes at the next bar open):
  * Resistance = previous IST trading session's high; support = its low.
  * The setup is active only while ``(resistance - support) / support * 100``
    is strictly below ``max_range_pct`` (default 1.0%), i.e. the prior day was
    narrow. The parameter makes the threshold configurable; wider prior days
    produce no signals.
  * BUY when a bar closes above resistance (previous-day high).
  * SELL when a bar closes below support (previous-day low). In Intraday (MIS)
    mode this also opens a short on a flat book and flips a long; in Investment
    mode it only exits a long.
  * Position state prevents repeated same-direction entries on consecutive
    breakouts; in intraday mode the state resets at each IST day boundary.
    Stops/targets come from the engine's Risk : Reward setting, and intraday
    positions are squared off by the engine on each session's last bar.
  * The first session in the data has no previous day, so it stays flat.

Overlays: ``prev_day_high``, ``prev_day_low``.
Subchart: ``day_range_pct`` (previous day's range as a percent of support).
"""
from __future__ import annotations

import math

import numpy as np
import pandas as pd

from sdk import IST_TIMEZONE, BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "max_range_pct": 1.0,
        "product": "intraday",
    }
    plot_overlays = ["prev_day_high", "prev_day_low"]
    plot_subcharts = ["day_range_pct"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        max_range = float(self.params["max_range_pct"])
        if not math.isfinite(max_range) or max_range <= 0.0:
            raise ValueError("max_range_pct must be a positive finite number")
        self._reset_state()

    def on_start(self) -> None:
        self._reset_state()

    def _reset_state(self) -> None:
        self._pos = 0
        self._day = ""
        self._day_high = math.nan
        self._day_low = math.nan
        self._prev_high = math.nan
        self._prev_low = math.nan

    def _allows_short(self) -> bool:
        return (
            str(self.params.get("product", "intraday")).strip().lower()
            != "investment"
        )

    @staticmethod
    def _day_key(value: str | pd.Timestamp) -> str:
        stamp = pd.Timestamp(value)
        if stamp.tzinfo is not None:
            stamp = stamp.tz_convert(IST_TIMEZONE)
        return stamp.strftime("%Y-%m-%d")

    def _step(
        self, pos: int, close: float, prev_high: float, prev_low: float
    ) -> tuple[int, int]:
        """Return (signal, next_pos) for one bar at the previous-day levels."""
        if not (
            math.isfinite(prev_high)
            and math.isfinite(prev_low)
            and prev_low > 0.0
        ):
            return 0, pos
        day_range_pct = (prev_high - prev_low) / prev_low * 100.0
        if day_range_pct >= float(self.params["max_range_pct"]):
            return 0, pos
        allow_short = self._allows_short()
        if close > prev_high and pos != 1:
            return 1, 1
        if close < prev_low and pos != -1:
            if pos == 1 or allow_short:
                return -1, (-1 if allow_short else 0)
        return 0, pos

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        n = len(out)
        close = out["close"].to_numpy(dtype=np.float64)
        high = out["high"].to_numpy(dtype=np.float64)
        low = out["low"].to_numpy(dtype=np.float64)

        times = pd.to_datetime(out["bucket_time"])
        if times.dt.tz is not None:
            times = times.dt.tz_convert(IST_TIMEZONE)
        day = times.dt.strftime("%Y-%m-%d")
        day_series = pd.Series(day.to_numpy(), index=out.index)

        daily = (
            pd.DataFrame({"day": day_series, "high": high, "low": low})
            .groupby("day", sort=True)
            .agg(high=("high", "max"), low=("low", "min"))
        )
        prev_high_by_day = daily["high"].shift(1)
        prev_low_by_day = daily["low"].shift(1)
        prev_high = day_series.map(prev_high_by_day).to_numpy(dtype=np.float64)
        prev_low = day_series.map(prev_low_by_day).to_numpy(dtype=np.float64)

        day_range_pct = np.full(n, np.nan, dtype=np.float64)
        valid_levels = (
            np.isfinite(prev_high) & np.isfinite(prev_low) & (prev_low > 0.0)
        )
        day_range_pct[valid_levels] = (
            (prev_high[valid_levels] - prev_low[valid_levels])
            / prev_low[valid_levels]
            * 100.0
        )

        max_range = float(self.params["max_range_pct"])
        active = (
            valid_levels
            & np.isfinite(day_range_pct)
            & (day_range_pct < max_range)
        )

        signals = np.zeros(n, dtype=np.int64)
        allow_short = self._allows_short()
        days = [str(value) for value in day]
        pos = 0
        last_day = ""
        for i in range(n):
            if days[i] != last_day:
                if last_day and allow_short:
                    pos = 0
                last_day = days[i]
            if active[i]:
                signals[i], pos = self._step(
                    pos, close[i], prev_high[i], prev_low[i]
                )

        out["prev_day_high"] = prev_high
        out["prev_day_low"] = prev_low
        out["day_range_pct"] = day_range_pct
        out["signal"] = signals
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        _ = history
        day = self._day_key(current_bar["bucket_time"])
        high = float(current_bar["high"])
        low = float(current_bar["low"])
        close = float(current_bar["close"])

        if day != self._day:
            if self._day:
                self._prev_high = self._day_high
                self._prev_low = self._day_low
                if self._allows_short():
                    self._pos = 0
            self._day = day
            self._day_high = high
            self._day_low = low
        else:
            self._day_high = max(self._day_high, high)
            self._day_low = min(self._day_low, low)

        signal, self._pos = self._step(
            self._pos, close, self._prev_high, self._prev_low
        )
        return Signal(signal)
