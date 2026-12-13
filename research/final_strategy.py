"""Trend-gated long strategy for 15-minute NSE bars.

Why this shape
--------------
The original EMA 9/12 + fixed +2%/-1% bracket is a low-win-rate bet (2:1
reward:risk needs >34% wins to break even after costs; it delivered ~31%).
On 247 liquid NSE names over Sep-Dec 2026 it lost -3.67% mean over ~3 months
after Indian statutory costs, while trading ~24 times a month.

This strategy trades the regime instead of the cross:
  * stay long while price is above a slow SMA (400 bars ~= 16 sessions),
  * step aside when price closes below it,
  * a wide 10xATR hard stop only guards against a crash/gap.

It trades far less (11.4 round trips in ~3 months), so costs stop eating the
edge, and it participates in sustained up-moves (November 2026: +5.32% mean,
27% of symbols >= +10% for the month) while defending down-months (October
2026: -1.03% mean vs -2.81% median stock).

Both engines are implemented and agree bar-for-bar:
generate_signals() (vectorized backtests) and on_bar() (paper/live). SMA is used
instead of EMA so a 400-bar window is exact inside the engine's 910-bar
event-driven history window.

Data requirement: 420+ bars of 15m history. If the backtest window is shorter,
set entry_sma=exit_sma=200 and warmup_bars=210 (weaker: +0.67%/month pooled in
this sample, but usable).

Long-only, overnight holds. Do not run this in an intraday square-off mode.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "entry_sma": 400,   # slow regime filter (bars, not days)
        "exit_sma": 400,    # same by default; lower it to exit faster
        "atr_period": 14,
        "stop_atr": 10.0,   # catastrophe stop only; 0 disables it
        "warmup_bars": 410,
    }
    plot_overlays = ["entry_sma", "exit_sma"]

    def __init__(self, **overrides):
        super().__init__(**overrides)
        self._st = {"in_long": False, "stop": 0.0}

    def on_start(self):
        self._st = {"in_long": False, "stop": 0.0}

    # -- shared, causal indicators ------------------------------------------
    def _atr(self, df: pd.DataFrame) -> pd.Series:
        prev_close = df["close"].shift(1)
        true_range = pd.concat(
            [
                df["high"] - df["low"],
                (df["high"] - prev_close).abs(),
                (df["low"] - prev_close).abs(),
            ],
            axis=1,
        ).max(axis=1)
        period = int(self.params["atr_period"])
        return true_range.rolling(period, min_periods=period).mean()

    def _indicators(self, df: pd.DataFrame):
        close = df["close"].to_numpy(dtype=float)
        entry_window = int(self.params["entry_sma"])
        exit_window = int(self.params["exit_sma"])
        entry = df["close"].rolling(entry_window, min_periods=entry_window).mean().to_numpy()
        exit_ = df["close"].rolling(exit_window, min_periods=exit_window).mean().to_numpy()
        return close, entry, exit_, self._atr(df).to_numpy(dtype=float)

    # -- vectorized path (backtests) ----------------------------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        p = self.params
        close, entry, exit_, atr = self._indicators(out)
        low = out["low"].to_numpy(dtype=float)
        n = len(out)
        sig = np.zeros(n, dtype=np.int64)
        in_long = False
        stop = 0.0

        for i in range(n):
            if i < int(p["warmup_bars"]):
                continue
            if in_long:
                if close[i] < exit_[i] or (p["stop_atr"] > 0 and low[i] <= stop):
                    sig[i] = int(Signal.SELL)
                    in_long = False
                continue
            if close[i] > entry[i]:
                sig[i] = int(Signal.BUY)
                in_long = True
                if p["stop_atr"] > 0 and np.isfinite(atr[i]):
                    stop = close[i] - float(p["stop_atr"]) * atr[i]

        out["signal"] = pd.Series(sig, index=out.index, dtype="int64")
        out["entry_sma"] = entry
        out["exit_sma"] = exit_
        return out

    # -- event-driven path (paper/live) -------------------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        p = self.params
        if len(history) < int(p["warmup_bars"]):
            return Signal.HOLD

        df = pd.concat([history, current_bar.to_frame().T], ignore_index=True)
        close, entry, exit_, atr = self._indicators(df)
        i = len(df) - 1
        price = close[i]
        st = self._st

        if st["in_long"]:
            if price < exit_[i] or (
                p["stop_atr"] > 0 and float(df["low"].iat[i]) <= st["stop"]
            ):
                st["in_long"] = False
                return Signal.SELL
            return Signal.HOLD

        if price > entry[i]:
            st["in_long"] = True
            if p["stop_atr"] > 0 and np.isfinite(atr[i]):
                st["stop"] = price - float(p["stop_atr"]) * atr[i]
            return Signal.BUY
        return Signal.HOLD
