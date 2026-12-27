"""VWAP crossover intraday strategy: buy while price is above session VWAP.

Rules (causal, closed-bar signals; the engine executes at the next bar open):
  * Session VWAP = cumulative volume-weighted average of typical price
    ``(high + low + close) / 3``, anchored at each IST session open (the
    cumulative sums reset every day).
  * BUY when the close is above the VWAP (the price line is above the VWAP
    line) and the strategy is not already long.
  * SELL when the close is below the VWAP (the VWAP line is above the price
    line) and the strategy is not already short. In Intraday (MIS) mode this
    exits a long and flips it to a short; in Investment mode it only exits a
    long.
  * Position state prevents repeated same-direction signals while the close
    stays on one side of the VWAP. In intraday mode the state resets at each
    IST day boundary, and the engine's Product = Intraday (MIS) setting squares
    off open positions on each session's last bar.
  * Bars with no traded volume leave the VWAP undefined, so they emit HOLD.

A backtest window that starts mid-session anchors the first day's VWAP at its
first loaded bar instead of 09:15 IST.

Overlay: ``vwap``.
"""
from __future__ import annotations

import math

import numpy as np
import pandas as pd

from sdk import IST_TIMEZONE, BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "product": "intraday",
    }
    plot_overlays = ["vwap"]
    plot_subcharts = []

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

    @staticmethod
    def _session_vwap(df: pd.DataFrame) -> tuple[np.ndarray, np.ndarray]:
        """Return (vwap, day) arrays; VWAP resets at each IST date boundary."""
        high = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        close = df["close"].to_numpy(dtype=float)
        volume = df["volume"].to_numpy(dtype=float)
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert(IST_TIMEZONE)
        day = ts.dt.strftime("%Y-%m-%d")
        typical = (high + low + close) / 3.0
        vol_series = pd.Series(volume, index=df.index)
        cum_vol = vol_series.groupby(day).cumsum().to_numpy(dtype=float)
        cum_value = (
            (pd.Series(typical, index=df.index) * vol_series)
            .groupby(day)
            .cumsum()
            .to_numpy(dtype=float)
        )
        vwap = np.where(
            cum_vol > 0.0,
            cum_value / np.where(cum_vol > 0.0, cum_vol, 1.0),
            np.nan,
        )
        return vwap, day.to_numpy()

    def _next_signal(
        self, st: dict[str, int], close: float, vwap: float
    ) -> Signal:
        if not (math.isfinite(close) and math.isfinite(vwap)):
            return Signal.HOLD
        allow_short = self._allows_short()
        pos = int(st["pos"])
        if close > vwap and pos != 1:
            st["pos"] = 1
            return Signal.BUY
        if close < vwap and pos != -1:
            if pos == 1 or allow_short:
                st["pos"] = -1 if allow_short else 0
                return Signal.SELL
        return Signal.HOLD

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        vwap, days = self._session_vwap(out)
        close = out["close"].to_numpy(dtype=float)
        n = len(out)
        signals = np.zeros(n, dtype=np.int64)
        allow_short = self._allows_short()
        st: dict[str, int] = {"pos": 0}
        for i in range(n):
            # Intraday trades are squared off at each session close.
            if allow_short and i > 0 and days[i] != days[i - 1]:
                st = {"pos": 0}
            signals[i] = int(
                self._next_signal(st, float(close[i]), float(vwap[i]))
            )
        out["vwap"] = vwap
        out["signal"] = pd.Series(signals, index=out.index, dtype="int64")
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        # shortcut: VWAP anchors at the first bar inside the 500-bar default
        # history window; upgrade if a finer timeframe or shorter window is used.
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        vwap, days = self._session_vwap(combined)
        i = len(combined) - 1
        if self._allows_short() and i > 0 and days[i] != days[i - 1]:
            self._st = {"pos": 0}
        close = combined["close"].to_numpy(dtype=float)
        return self._next_signal(self._st, float(close[i]), float(vwap[i]))
