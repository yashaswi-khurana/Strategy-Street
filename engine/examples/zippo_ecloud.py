"""Zippo Ecloud (EMA 8 + EMA-based MA 13) — default and bar-by-bar compatible.

Pine source translated:
  ana_ema       = ta.ema(close, 8)
  ema_based_ma  = ta.ema(ana_ema, 13)
  BUY  when ana_ema crosses over ema_based_ma
  SELL when ana_ema crosses under ema_based_ma

The cloud colour (green when ana_ema > ema_based_ma, red otherwise) and the
arrows are represented by the two EMA overlays and the emitted signals.
Investment mode is long-only (SELL exits a long); Intraday/MIS mode allows
the SELL cross to open a short. Intraday mode squares off daily.
Overlays: ``ana_ema``, ``ema_based_ma``. Subcharts: none.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "ema_length": 8,
        "ema_based_length": 13,
        "product": "investment",
    }
    plot_overlays = ["ana_ema", "ema_based_ma"]
    plot_subcharts: list[str] = []

    def _emas(self, close: pd.Series) -> tuple[pd.Series, pd.Series]:
        fast = int(self.params["ema_length"])
        based = int(self.params["ema_based_length"])
        ana_ema = close.ewm(span=fast, adjust=False).mean()
        ema_based_ma = ana_ema.ewm(span=based, adjust=False).mean()
        return ana_ema, ema_based_ma

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        close = out["close"]
        ana_ema, ema_based_ma = self._emas(close)

        prev_ana = ana_ema.shift(1)
        prev_based = ema_based_ma.shift(1)
        cross_up = (ana_ema > ema_based_ma) & (prev_ana <= prev_based)
        cross_down = (ana_ema < ema_based_ma) & (prev_ana >= prev_based)

        signal = np.zeros(len(out), dtype=np.int64)
        warmup = int(self.warmup_bars)
        signal[cross_up.to_numpy() & (np.arange(len(out)) >= warmup)] = int(
            Signal.BUY
        )
        signal[cross_down.to_numpy() & (np.arange(len(out)) >= warmup)] = int(
            Signal.SELL
        )

        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["ana_ema"] = ana_ema.to_numpy(dtype=float)
        out["ema_based_ma"] = ema_based_ma.to_numpy(dtype=float)
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        if len(combined) < 2:
            return Signal.HOLD
        ana_ema, ema_based_ma = self._emas(combined["close"])
        a = ana_ema.to_numpy(dtype=float)
        b = ema_based_ma.to_numpy(dtype=float)
        a0 = float(a[-1])
        a1 = float(a[-2])
        b0 = float(b[-1])
        b1 = float(b[-2])
        if a0 > b0 and a1 <= b1:
            return Signal.BUY
        if a0 < b0 and a1 >= b1:
            return Signal.SELL
        return Signal.HOLD
