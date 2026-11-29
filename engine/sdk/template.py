"""Default Python strategy template shared by engine, API, and Monaco editor."""

STRATEGY_TEMPLATE: str = '''from sdk.base_strategy import BaseStrategy
import pandas as pd
import pandas_ta as ta


class UserStrategy(BaseStrategy):

    # Optional tunable parameters
    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "rsi_period": 14
    }

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        """
        Input df columns:
        ['bucket_time', 'open', 'high', 'low', 'close', 'volume']

        Must return df with:
          - 'signal': 1 (BUY / LONG), -1 (SELL / EXIT / SHORT), 0 (HOLD)
          - Optional indicator columns to plot on the Angular chart
        """

        df["ema_fast"] = ta.ema(
            df["close"],
            length=self.params["ema_fast"]
        )

        df["ema_slow"] = ta.ema(
            df["close"],
            length=self.params["ema_slow"]
        )

        df["rsi"] = ta.rsi(
            df["close"],
            length=self.params["rsi_period"]
        )

        df["signal"] = 0

        buy_cond = (
            (df["ema_fast"] > df["ema_slow"]) &
            (df["ema_fast"].shift(1) <= df["ema_slow"].shift(1)) &
            (df["rsi"] > 50)
        )

        sell_cond = (
            (df["ema_fast"] < df["ema_slow"]) &
            (df["ema_fast"].shift(1) >= df["ema_slow"].shift(1))
        )

        df.loc[buy_cond, "signal"] = 1
        df.loc[sell_cond, "signal"] = -1

        # Specify which columns should be overlaid on the stock chart
        self.plot_overlays = ["ema_fast", "ema_slow"]
        self.plot_subcharts = ["rsi"]

        return df
'''
