"""Trendline breakout strategy — default and bar-by-bar engine compatible.

Fits a least-squares trendline to the last ``lookback`` closes on every bar and
trades only when the trendline has a meaningful slope relative to ATR:

  * BUY  when price is above a rising trendline (slope >= ``min_slope_atr`` ATR
    over the window);
  * SELL when price is below a falling trendline (mirror condition);
  * exits long on a close below the trendline or when the slope turns negative,
    and exits short on the mirror conditions.

Both ``generate_signals`` (vectorized/default engine, indicators, screener) and
``on_bar`` (bar-by-bar/paper/live) use the same causal regression, ATR and
state machine, so they emit identical signals. Overlay: ``trendline``.
Subchart: ``trend_slope_atr`` (projected slope change across the window in
ATR units).
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "lookback": 20,
        "atr_period": 14,
        "min_slope_atr": 0.5,
        "warmup_bars": 21,
    }
    plot_overlays = ["trendline"]
    plot_subcharts = ["trend_slope_atr"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._state = 0

    def on_start(self) -> None:
        self._state = 0

    # -- shared causal indicators -------------------------------------------
    def _atr(self, high: np.ndarray, low: np.ndarray, close: np.ndarray) -> np.ndarray:
        period = int(self.params["atr_period"])
        prev_close = np.empty_like(close)
        prev_close[0] = close[0]
        prev_close[1:] = close[0 : len(close) - 1]
        true_range = np.maximum.reduce(
            [high - low, np.abs(high - prev_close), np.abs(low - prev_close)]
        )
        out = np.full(len(close), np.nan, dtype=float)
        if period > 0 and len(close) >= period:
            sums = np.convolve(true_range, np.ones(period, dtype=float), mode="valid")
            out[period - 1 :] = sums / period
        return out

    def _trendline(
        self, window: np.ndarray
    ) -> tuple[float, float]:
        """Return (line value at the current bar, slope per bar)."""
        n = len(window)
        if n < 2 or not np.all(np.isfinite(window)):
            return float("nan"), float("nan")
        x = np.arange(n, dtype=float)
        x_mean = (n - 1) / 2.0
        y_mean = float(window.mean())
        denom = float(np.sum((x - x_mean) ** 2))
        if denom <= 0.0:
            return float("nan"), float("nan")
        slope = float(np.sum((x - x_mean) * (window - y_mean)) / denom)
        line = y_mean + slope * x_mean
        return line, slope

    def _next_signal(
        self,
        close: float,
        line: float,
        slope_atr: float,
        state: int,
    ) -> tuple[Signal, int]:
        if not (np.isfinite(line) and np.isfinite(slope_atr)):
            return Signal.HOLD, state
        min_slope = float(self.params["min_slope_atr"])
        bearish = slope_atr <= -min_slope and close < line
        bullish = slope_atr >= min_slope and close > line

        if state == 1:
            if close < line or slope_atr < 0.0:
                return Signal.SELL, (-1 if bearish else 0)
            return Signal.HOLD, 1
        if state == -1:
            if close > line or slope_atr > 0.0:
                return Signal.BUY, (1 if bullish else 0)
            return Signal.HOLD, -1
        if bullish:
            return Signal.BUY, 1
        if bearish:
            return Signal.SELL, -1
        return Signal.HOLD, 0

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        lookback = int(self.params["lookback"])
        warmup = max(int(self.params["warmup_bars"]), lookback, 2)
        close = out["close"].to_numpy(dtype=float)
        high = out["high"].to_numpy(dtype=float)
        low = out["low"].to_numpy(dtype=float)
        atr = self._atr(high, low, close)

        n = len(out)
        trendline = np.full(n, np.nan, dtype=float)
        slope_atr = np.full(n, np.nan, dtype=float)
        signals = np.zeros(n, dtype=np.int64)
        state = 0

        for i in range(n):
            if i < lookback - 1:
                continue
            line, slope = self._trendline(close[i - lookback + 1 : i + 1])
            if np.isfinite(line):
                trendline[i] = line
            if (
                np.isfinite(line)
                and np.isfinite(slope)
                and np.isfinite(atr[i])
                and atr[i] > 0.0
            ):
                slope_atr[i] = slope * (lookback - 1) / atr[i]
            if i < warmup:
                continue
            sig, state = self._next_signal(close[i], trendline[i], slope_atr[i], state)
            signals[i] = int(sig)

        out["signal"] = pd.Series(signals, index=out.index, dtype="int64")
        out["trendline"] = trendline
        out["trend_slope_atr"] = slope_atr
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        lookback = int(self.params["lookback"])
        atr_period = int(self.params["atr_period"])
        warmup = max(int(self.params["warmup_bars"]), lookback, 2)
        need = max(lookback, atr_period + 1, 2)
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        if len(combined) < need or len(combined) <= warmup:
            return Signal.HOLD
        keep = max(need, warmup + 1)
        tail = combined.iloc[len(combined) - keep :]
        close = tail["close"].to_numpy(dtype=float)
        high = tail["high"].to_numpy(dtype=float)
        low = tail["low"].to_numpy(dtype=float)
        atr = self._atr(high, low, close)
        line, slope = self._trendline(close[len(close) - lookback :])
        atr_last = float(atr[len(atr) - 1])
        slope_atr = (
            slope * (lookback - 1) / atr_last
            if np.isfinite(slope) and np.isfinite(atr_last) and atr_last > 0.0
            else float("nan")
        )
        sig, self._state = self._next_signal(
            float(close[len(close) - 1]), line, slope_atr, self._state
        )
        return sig
