"""UT Bot Alerts (Pine v4) — default and bar-by-bar compatible.

Pine translation:
  xATR = ATR(atr_period); nLoss = key_value * xATR
  src = close (or Heikin-Ashi close when use_heikin_ashi is true)
  xATRTrailingStop ratchets from src +/- nLoss (same nested iff logic)
  ema = EMA(src, 1) == src
  BUY:  src > trailing stop and EMA crosses above trailing stop
  SELL: src < trailing stop and EMA crosses below trailing stop

The trailing stop line is plotted as ``xatr_trailing_stop``; ``pos`` (1 long,
-1 short, 0 initial) is emitted for inspection. In Investment mode SELL exits
a long; Intraday/MIS mode allows shorts and squares off daily. Both
``generate_signals`` and ``on_bar`` share the same causal calculation.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "key_value": 1.0,
        "atr_period": 10,
        "use_heikin_ashi": False,
        "warmup_bars": 10,
        "product": "investment",
    }
    plot_overlays = ["xatr_trailing_stop"]
    plot_subcharts: list[str] = []

    def _calculate(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        open_arr = df["open"].to_numpy(dtype=float)
        high = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        close = df["close"].to_numpy(dtype=float)
        if bool(self.params["use_heikin_ashi"]):
            src = (open_arr + high + low + close) / 4.0
        else:
            src = close

        prev_close = np.empty(len(close), dtype=float)
        prev_close[0] = close[0]
        prev_close[1:] = close[0 : len(close) - 1]
        tr = np.maximum.reduce(
            [high - low, np.abs(high - prev_close), np.abs(low - prev_close)]
        )
        period = max(1, int(self.params["atr_period"]))
        atr = pd.Series(tr).ewm(
            alpha=1.0 / period, adjust=False, min_periods=period
        ).mean().to_numpy(dtype=float)

        key_value = float(self.params["key_value"])
        n = len(close)
        trailing_stop = np.full(n, np.nan, dtype=float)
        pos = np.zeros(n, dtype=float)
        buy = np.zeros(n, dtype=bool)
        sell = np.zeros(n, dtype=bool)
        prev_pos = 0.0
        for i in range(n):
            prev_stop_raw = float(trailing_stop[i - 1]) if i > 0 else float("nan")
            prev_stop = prev_stop_raw if np.isfinite(prev_stop_raw) else 0.0
            prev_src = float(src[i - 1]) if i > 0 else float("nan")
            if not np.isfinite(atr[i]):
                trailing_stop[i] = float("nan")
                pos[i] = prev_pos
                prev_pos = float(pos[i])
                continue
            n_loss = key_value * float(atr[i])
            src_i = float(src[i])
            if (
                i > 0
                and np.isfinite(prev_src)
                and src_i > prev_stop
                and prev_src > prev_stop
            ):
                trailing_stop[i] = max(prev_stop, src_i - n_loss)
            elif (
                i > 0
                and np.isfinite(prev_src)
                and src_i < prev_stop
                and prev_src < prev_stop
            ):
                trailing_stop[i] = min(prev_stop, src_i + n_loss)
            elif src_i > prev_stop:
                trailing_stop[i] = src_i - n_loss
            else:
                trailing_stop[i] = src_i + n_loss

            if (
                i > 0
                and np.isfinite(prev_src)
                and prev_src < prev_stop
                and src_i > prev_stop
            ):
                pos_i = 1.0
            elif (
                i > 0
                and np.isfinite(prev_src)
                and prev_src > prev_stop
                and src_i < prev_stop
            ):
                pos_i = -1.0
            else:
                pos_i = prev_pos
            pos[i] = pos_i
            prev_pos = pos_i

            stop_i = float(trailing_stop[i])
            if (
                i > 0
                and np.isfinite(prev_src)
                and np.isfinite(prev_stop_raw)
                and np.isfinite(stop_i)
            ):
                if src_i > stop_i and prev_src <= prev_stop_raw:
                    buy[i] = True
                if src_i < stop_i and prev_src >= prev_stop_raw:
                    sell[i] = True

        return {
            "xatr_trailing_stop": trailing_stop,
            "pos": pos,
            "buy": buy,
            "sell": sell,
        }

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._calculate(out)
        warmup = int(self.warmup_bars)
        signal = np.zeros(len(out), dtype=np.int64)
        buy = ind["buy"].copy()
        sell = ind["sell"].copy()
        mask = np.arange(len(out)) >= warmup
        signal[buy & mask] = int(Signal.BUY)
        signal[sell & mask] = int(Signal.SELL)
        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["xatr_trailing_stop"] = ind["xatr_trailing_stop"]
        out["pos"] = ind["pos"]
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        if len(combined) < int(self.warmup_bars) + 1:
            return Signal.HOLD
        ind = self._calculate(combined)
        i = len(combined) - 1
        if bool(ind["buy"][i]):
            return Signal.BUY
        if bool(ind["sell"][i]):
            return Signal.SELL
        return Signal.HOLD
