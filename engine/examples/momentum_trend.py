"""Momentum trend — the per-symbol leg of the researched momentum portfolio.

Rule (causal, next-open execution in the engine):
  * enter long when close > SMA(trend_sma) and the ``lookback``-bar return > 0;
  * exit when held for ``max_hold`` bars, or close falls below the SMA, or the
    ``lookback``-bar return turns negative.

This is the single-symbol version of the portfolio rule that was tested
bar-by-bar in ``research/monthly-5pct-search.md``. The researched portfolio
ranks all symbols weekly and holds the top 3; the UI backtests one symbol at a
time, so use this file to inspect the rule per symbol. It is not a 5%/month
promise: the point-in-time portfolio test averaged ~1.9%/month over 2025-2026
with a ~15% drawdown, and ~0.2%/month in 2025.

Parameters are deliberately small and explicit so they can be tuned in the UI.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "lookback": 60,
        "trend_sma": 100,
        "max_hold": 20,
        "warmup_bars": 101,
    }
    plot_overlays = ["trend_sma"]
    plot_subcharts = ["momentum"]

    def __init__(self, **overrides):
        super().__init__(**overrides)
        self._st = {"in_pos": False, "held": 0}

    def on_start(self):
        self._st = {"in_pos": False, "held": 0}

    # -- shared, causal indicators ------------------------------------------
    def _indicators(self, df: pd.DataFrame):
        lookback = int(self.params["lookback"])
        trend_sma = int(self.params["trend_sma"])
        close = df["close"].to_numpy(dtype=float)
        sma = (
            df["close"]
            .rolling(trend_sma, min_periods=trend_sma)
            .mean()
            .to_numpy(dtype=float)
        )
        mom = df["close"].pct_change(lookback).to_numpy(dtype=float)
        return close, sma, mom

    # -- vectorized path (backtests) ----------------------------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        lookback = int(self.params["lookback"])
        trend_sma = int(self.params["trend_sma"])
        max_hold = int(self.params["max_hold"])
        warmup = max(int(self.params["warmup_bars"]), trend_sma + 1, lookback + 1)

        close, sma, mom = self._indicators(out)
        n = len(out)
        sig = np.zeros(n, dtype=np.int64)
        in_pos = False
        held = 0

        for i in range(n):
            if i < warmup:
                continue
            if not np.isfinite(sma[i]) or not np.isfinite(mom[i]):
                continue
            if in_pos:
                held += 1
                if held >= max_hold or close[i] < sma[i] or mom[i] < 0:
                    sig[i] = int(Signal.SELL)
                    in_pos = False
                    held = 0
                continue
            if close[i] > sma[i] and mom[i] > 0:
                sig[i] = int(Signal.BUY)
                in_pos = True
                held = 0

        out["signal"] = pd.Series(sig, index=out.index, dtype="int64")
        out["trend_sma"] = sma
        out["momentum"] = mom
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        lookback = int(self.params["lookback"])
        trend_sma = int(self.params["trend_sma"])
        max_hold = int(self.params["max_hold"])
        if len(history) < max(lookback, trend_sma):
            return Signal.HOLD

        df = pd.concat([history, current_bar.to_frame().T], ignore_index=True)
        close, sma, mom = self._indicators(df)
        i = len(df) - 1
        if not np.isfinite(sma[i]) or not np.isfinite(mom[i]):
            return Signal.HOLD

        st = self._st
        if st["in_pos"]:
            st["held"] += 1
            if st["held"] >= max_hold or close[i] < sma[i] or mom[i] < 0:
                st["in_pos"] = False
                st["held"] = 0
                return Signal.SELL
            return Signal.HOLD

        if close[i] > sma[i] and mom[i] > 0:
            st["in_pos"] = True
            st["held"] = 0
            return Signal.BUY
        return Signal.HOLD
