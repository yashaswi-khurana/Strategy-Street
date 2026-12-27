"""VWAP/EMA crossover intraday strategy.

Rules (causal, closed-bar signals; the engine executes at the next bar open):
  * Session VWAP = cumulative volume-weighted average of typical price
    ``(high + low + close) / 3``, anchored at each IST session open (the
    cumulative sums reset every day). EMA = exponential moving average of
    close over ``ema_period`` bars (seeded with the first N closes' mean, like
    the chart's built-in EMA).
  * CVD delta = the bar's change in cumulative volume delta, using the chart
    CVD study's close-position estimate:
    ``volume * (2 * close - high - low) / (high - low)``; a flat bar
    (``high == low``) falls back to the close's direction.
  * BUY: the session VWAP crosses above the EMA on the bar
    (previous VWAP <= EMA, current VWAP > EMA), the bar's CVD delta is
    positive, and the strategy is not already long.
  * SELL: the session VWAP crosses below the EMA on the bar
    (previous VWAP >= EMA, current VWAP < EMA), the bar's CVD delta is
    negative, and the strategy is not already short. In Intraday (MIS) mode
    this exits a long and flips it to a short; in Investment mode it only
    exits a long.
  * Crosses are only evaluated inside one session (a fresh VWAP at the day's
    first bar is not compared with the previous day's VWAP). Position state
    prevents repeated same-direction signals; in intraday mode it resets at
    each IST day boundary, and the engine's Product = Intraday (MIS) setting
    squares off open positions on each session's last bar.
  * Bars where VWAP or EMA is still warming up emit HOLD.

A signal on a session's last bar is queued like any other signal and executes
at the next session's open (the engine's 1-bar execution lag). A backtest
window that starts mid-session anchors the first day's VWAP at its first
loaded bar instead of 09:15 IST.

Overlays: ``vwap``, ``ema``.
Subcharts: ``cvd_delta``.
"""
from __future__ import annotations

import math

import numpy as np
import pandas as pd

from sdk import IST_TIMEZONE, BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "ema_period": 20,
        "product": "intraday",
    }
    plot_overlays = ["vwap", "ema"]
    plot_subcharts = ["cvd_delta"]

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

    @staticmethod
    def _ema(values: np.ndarray, period: int) -> np.ndarray:
        """EMA seeded with the mean of the first N finite values."""
        n = len(values)
        out = np.full(n, np.nan)
        alpha = 2.0 / (period + 1.0)
        seed = 0.0
        count = 0
        prev = math.nan
        for i in range(n):
            value = float(values[i])
            if not math.isfinite(value):
                continue
            if not math.isfinite(prev):
                seed += value
                count += 1
                if count == period:
                    prev = seed / period
                    out[i] = prev
                continue
            prev = alpha * value + (1.0 - alpha) * prev
            out[i] = prev
        return out

    @staticmethod
    def _cvd_delta(
        open_: np.ndarray,
        high: np.ndarray,
        low: np.ndarray,
        close: np.ndarray,
        volume: np.ndarray,
    ) -> np.ndarray:
        """Per-bar change in cumulative volume delta."""
        n = len(close)
        out = np.zeros(n, dtype=float)
        for i in range(n):
            vol = float(volume[i])
            if not math.isfinite(vol):
                vol = 0.0
            spread = high[i] - low[i]
            if spread > 0.0:
                out[i] = vol * (2.0 * close[i] - high[i] - low[i]) / spread
            else:
                prev = close[i - 1] if i > 0 else open_[i]
                out[i] = vol if close[i] >= prev else -vol
        return out

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        open_ = df["open"].to_numpy(dtype=float)
        high = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        close = df["close"].to_numpy(dtype=float)
        volume = df["volume"].to_numpy(dtype=float)
        vwap, days = self._session_vwap(df)
        ema = self._ema(close, max(1, int(self.params["ema_period"])))
        delta = self._cvd_delta(open_, high, low, close, volume)
        return {"vwap": vwap, "ema": ema, "cvd_delta": delta, "days": days}

    def _signal_at(
        self,
        st: dict[str, int],
        ind: dict[str, np.ndarray],
        i: int,
    ) -> Signal:
        if i < 1:
            return Signal.HOLD
        vwap = ind["vwap"]
        ema = ind["ema"]
        delta = ind["cvd_delta"]
        if not (
            math.isfinite(vwap[i])
            and math.isfinite(vwap[i - 1])
            and math.isfinite(ema[i])
            and math.isfinite(ema[i - 1])
        ):
            return Signal.HOLD
        if ind["days"][i] != ind["days"][i - 1]:
            return Signal.HOLD
        cross_up = (
            vwap[i - 1] <= ema[i - 1] and vwap[i] > ema[i] and delta[i] > 0.0
        )
        cross_down = (
            vwap[i - 1] >= ema[i - 1] and vwap[i] < ema[i] and delta[i] < 0.0
        )
        allow_short = self._allows_short()
        pos = int(st["pos"])
        if cross_up and pos != 1:
            st["pos"] = 1
            return Signal.BUY
        if cross_down and pos != -1:
            if pos == 1 or allow_short:
                st["pos"] = -1 if allow_short else 0
                return Signal.SELL
        return Signal.HOLD

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        signals = np.zeros(n, dtype=np.int64)
        allow_short = self._allows_short()
        days = ind["days"]
        st: dict[str, int] = {"pos": 0}
        for i in range(n):
            # Intraday trades are squared off at each session close.
            if allow_short and i > 0 and days[i] != days[i - 1]:
                st = {"pos": 0}
            signals[i] = int(self._signal_at(st, ind, i))
        out["vwap"] = ind["vwap"]
        out["ema"] = ind["ema"]
        out["cvd_delta"] = ind["cvd_delta"]
        out["signal"] = pd.Series(signals, index=out.index, dtype="int64")
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        # shortcut: the 500-bar default history window must cover the session
        # plus the EMA warmup; upgrade if a finer timeframe is used.
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        ind = self._indicators(combined)
        i = len(combined) - 1
        if (
            self._allows_short()
            and i > 0
            and ind["days"][i] != ind["days"][i - 1]
        ):
            self._st = {"pos": 0}
        return self._signal_at(self._st, ind, i)
