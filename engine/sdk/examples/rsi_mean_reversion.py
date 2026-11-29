from __future__ import annotations

import pandas as pd

from sdk.base_strategy import BaseStrategy, Signal


class RSIMeanReversionStrategy(BaseStrategy):
    """Reference RSI mean-reversion strategy."""

    params = {
        "rsi_period": 14,
        "oversold": 30.0,
        "overbought": 70.0,
    }
    plot_overlays: list[str] = []
    plot_subcharts = ["rsi"]

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        period = int(self.params["rsi_period"])
        oversold = float(self.params["oversold"])
        overbought = float(self.params["overbought"])

        delta = df["close"].diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / period, adjust=False).mean()
        rs = gain / loss.replace(0.0, float("nan"))
        df["rsi"] = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

        df["signal"] = int(Signal.HOLD)
        df.loc[df["rsi"] < oversold, "signal"] = int(Signal.BUY)
        df.loc[df["rsi"] > overbought, "signal"] = int(Signal.SELL)
        return df
