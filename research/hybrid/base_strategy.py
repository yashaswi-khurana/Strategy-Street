"""Hybrid base: SMA trend gate + explicit ATR stop (deterministic layer).

Entry: close > entry_sma. Stop: entry - stop_atr * ATR(14), checked intrabar
against the low. Exit: stop hit or close < exit_sma. Signal executes at the
next bar's open via the platform simulator, so the realised stop fill can be
worse than the stop price on a gap - the label engine accounts for that.

The probabilistic layer (research/hybrid/hybrid_research.py) predicts whether
the +3% target is hit before the 1.5% stop using the repo's triple-barrier
labels; it gates entries, while this stop still protects every trade.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "entry_sma": 100,
        "exit_sma": 100,
        "atr_period": 14,
        "stop_atr": 2.0,       # hard stop; 0 disables it
        "warmup_bars": 110,
    }
    plot_overlays = ["entry_sma", "exit_sma"]
    plot_subcharts = ["atr"]

    def __init__(self, **overrides):
        super().__init__(**overrides)
        self._st = {"in_long": False, "stop": 0.0}

    def on_start(self):
        self._st = {"in_long": False, "stop": 0.0}

    def _atr(self, df: pd.DataFrame) -> pd.Series:
        pc = df["close"].shift(1)
        tr = pd.concat(
            [df["high"] - df["low"], (df["high"] - pc).abs(), (df["low"] - pc).abs()],
            axis=1,
        ).max(axis=1)
        period = int(self.params["atr_period"])
        return tr.rolling(period, min_periods=period).mean()

    def _indicators(self, df: pd.DataFrame):
        close = df["close"].to_numpy(dtype=float)
        entry = df["close"].rolling(int(self.params["entry_sma"]), min_periods=int(self.params["entry_sma"])).mean().to_numpy()
        exit_ = df["close"].rolling(int(self.params["exit_sma"]), min_periods=int(self.params["exit_sma"])).mean().to_numpy()
        return close, entry, exit_, self._atr(df).to_numpy(dtype=float)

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
        out["atr"] = atr
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        p = self.params
        if len(history) < int(p["warmup_bars"]):
            return Signal.HOLD
        df = pd.concat([history, current_bar.to_frame().T], ignore_index=True)
        close, entry, exit_, atr = self._indicators(df)
        i = len(df) - 1
        st = self._st
        if st["in_long"]:
            if close[i] < exit_[i] or (p["stop_atr"] > 0 and float(df["low"].iat[i]) <= st["stop"]):
                st["in_long"] = False
                return Signal.SELL
            return Signal.HOLD
        if close[i] > entry[i]:
            st["in_long"] = True
            st["stop"] = (
                close[i] - float(p["stop_atr"]) * atr[i]
                if p["stop_atr"] > 0 and np.isfinite(atr[i])
                else 0.0
            )
            return Signal.BUY
        return Signal.HOLD
