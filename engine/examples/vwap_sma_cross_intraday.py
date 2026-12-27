"""Filtered VWAP/SMA crossover intraday strategy.

Rules (causal, closed-bar signals; the engine executes at the next bar open):
  * Session VWAP = cumulative volume-weighted typical price, anchored at each
    IST session open (resets every day). SMA = simple moving average of close
    over ``sma_period`` bars.
  * BUY: the session VWAP crosses above the SMA on the bar, RSI is rising
    (``rsi[t] > rsi[t - 1]``) and ATR is low — ``atr[t] <= atr_sma[t] *
    atr_max_ratio`` where ``atr_sma`` is the SMA of ATR over
    ``atr_sma_period`` bars.
  * SELL: the session VWAP crosses below the SMA, RSI is falling and ATR is
    low. In Intraday (MIS) mode SELL also opens a short and flips a long; in
    Investment mode it only exits a long.
  * Crosses are only evaluated inside one session (a fresh VWAP at the day's
    first bar is not compared with the previous day's VWAP). Position state
    prevents repeated same-direction signals; in intraday mode it resets at
    each IST day boundary, and the engine's Product = Intraday (MIS) setting
    squares off open positions on each session's last bar.
  * Bars where any indicator is still warming up emit HOLD.

A signal on a session's last bar is queued like any other signal and executes
at the next session's open (the engine's 1-bar execution lag). A backtest
window that starts mid-session anchors the first day's VWAP at its first
loaded bar instead of 09:15 IST.

Overlays: ``vwap``, ``sma``.
Subcharts: ``rsi``, ``atr``, ``atr_sma``.
"""
from __future__ import annotations

import math

import numpy as np
import pandas as pd

from sdk import IST_TIMEZONE, BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "sma_period": 20,
        "rsi_period": 14,
        "atr_period": 14,
        "atr_sma_period": 20,
        "atr_max_ratio": 0.8,
        "product": "intraday",
        "warmup_bars": 40,
    }
    plot_overlays = ["vwap", "sma"]
    plot_subcharts = ["rsi", "atr", "atr_sma"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        ratio = float(self.params["atr_max_ratio"])
        if not math.isfinite(ratio) or ratio <= 0.0:
            raise ValueError("atr_max_ratio must be a positive finite number")
        self._st: dict[str, int] = {"pos": 0}

    def on_start(self) -> None:
        self._st = {"pos": 0}

    def _allows_short(self) -> bool:
        return (
            str(self.params.get("product", "intraday")).strip().lower()
            != "investment"
        )

    @staticmethod
    def _wilder(values: np.ndarray, period: int) -> np.ndarray:
        """Wilder moving average seeded with the mean of the first N values."""
        n = len(values)
        out = np.full(n, np.nan)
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
            prev = (prev * (period - 1) + value) / period
            out[i] = prev
        return out

    @classmethod
    def _rsi(cls, close: np.ndarray, period: int) -> np.ndarray:
        n = len(close)
        gains = np.full(n, np.nan)
        losses = np.full(n, np.nan)
        for i in range(1, n):
            delta = close[i] - close[i - 1]
            gains[i] = max(0.0, delta)
            losses[i] = max(0.0, -delta)
        avg_gain = cls._wilder(gains, period)
        avg_loss = cls._wilder(losses, period)
        out = np.full(n, np.nan)
        for i in range(n):
            gain = avg_gain[i]
            loss = avg_loss[i]
            if not (math.isfinite(gain) and math.isfinite(loss)):
                continue
            if loss == 0.0:
                out[i] = 50.0 if gain == 0.0 else 100.0
            else:
                out[i] = 100.0 - 100.0 / (1.0 + gain / loss)
        return out

    @classmethod
    def _atr(
        cls,
        high: np.ndarray,
        low: np.ndarray,
        close: np.ndarray,
        period: int,
    ) -> np.ndarray:
        n = len(close)
        tr = np.empty(n, dtype=float)
        for i in range(n):
            prev = close[i - 1] if i > 0 else close[i]
            tr[i] = max(
                high[i] - low[i],
                abs(high[i] - prev),
                abs(low[i] - prev),
            )
        return cls._wilder(tr, period)

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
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

        sma_period = max(1, int(self.params["sma_period"]))
        sma = (
            pd.Series(close, index=df.index)
            .rolling(sma_period, min_periods=sma_period)
            .mean()
            .to_numpy(dtype=float)
        )

        rsi = self._rsi(close, max(1, int(self.params["rsi_period"])))

        atr_period = max(1, int(self.params["atr_period"]))
        atr = self._atr(high, low, close, atr_period)
        atr_sma_period = max(1, int(self.params["atr_sma_period"]))
        atr_sma = (
            pd.Series(atr, index=df.index)
            .rolling(atr_sma_period, min_periods=atr_sma_period)
            .mean()
            .to_numpy(dtype=float)
        )

        return {
            "vwap": vwap,
            "sma": sma,
            "rsi": rsi,
            "atr": atr,
            "atr_sma": atr_sma,
            "days": day.to_numpy(),
        }

    def _signal_at(
        self,
        st: dict[str, int],
        ind: dict[str, np.ndarray],
        i: int,
    ) -> Signal:
        if i < 1:
            return Signal.HOLD
        vwap = ind["vwap"]
        sma = ind["sma"]
        rsi = ind["rsi"]
        atr = ind["atr"]
        atr_sma = ind["atr_sma"]
        if not (
            math.isfinite(vwap[i])
            and math.isfinite(vwap[i - 1])
            and math.isfinite(sma[i])
            and math.isfinite(sma[i - 1])
            and math.isfinite(rsi[i])
            and math.isfinite(rsi[i - 1])
            and math.isfinite(atr[i])
            and math.isfinite(atr_sma[i])
        ):
            return Signal.HOLD
        if ind["days"][i] != ind["days"][i - 1]:
            return Signal.HOLD
        ratio = float(self.params["atr_max_ratio"])
        if atr[i] > atr_sma[i] * ratio:
            return Signal.HOLD
        cross_up = vwap[i - 1] <= sma[i - 1] and vwap[i] > sma[i]
        cross_down = vwap[i - 1] >= sma[i - 1] and vwap[i] < sma[i]
        allow_short = self._allows_short()
        pos = int(st["pos"])
        if cross_up and rsi[i] > rsi[i - 1] and pos != 1:
            st["pos"] = 1
            return Signal.BUY
        if cross_down and rsi[i] < rsi[i - 1] and pos != -1:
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
        out["sma"] = ind["sma"]
        out["rsi"] = ind["rsi"]
        out["atr"] = ind["atr"]
        out["atr_sma"] = ind["atr_sma"]
        out["signal"] = pd.Series(signals, index=out.index, dtype="int64")
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        # shortcut: the 500-bar default history window must cover the session
        # plus warmup_bars; upgrade if a finer timeframe is used.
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
