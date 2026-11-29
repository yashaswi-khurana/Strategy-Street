from __future__ import annotations

import pandas as pd

from sdk.base_strategy import BaseStrategy, Signal


class EMACrossStrategy(BaseStrategy):
    """Reference EMA crossover strategy with optional RSI filter."""

    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "rsi_period": 14,
    }
    plot_overlays = ["ema_fast", "ema_slow"]
    plot_subcharts = ["rsi"]

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        fast = int(self.params["ema_fast"])
        slow = int(self.params["ema_slow"])
        rsi_period = int(self.params["rsi_period"])

        df["ema_fast"] = df["close"].ewm(span=fast, adjust=False).mean()
        df["ema_slow"] = df["close"].ewm(span=slow, adjust=False).mean()

        delta = df["close"].diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        rs = gain / loss.replace(0.0, float("nan"))
        df["rsi"] = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

        df["signal"] = int(Signal.HOLD)

        buy_cond = (
            (df["ema_fast"] > df["ema_slow"])
            & (df["ema_fast"].shift(1) <= df["ema_slow"].shift(1))
            & (df["rsi"] > 50.0)
        )
        sell_cond = (
            (df["ema_fast"] < df["ema_slow"])
            & (df["ema_fast"].shift(1) >= df["ema_slow"].shift(1))
        )

        df.loc[buy_cond, "signal"] = int(Signal.BUY)
        df.loc[sell_cond, "signal"] = int(Signal.SELL)
        return df
