from __future__ import annotations

import pandas as pd

from sdk.base_strategy import BaseStrategy, Signal


class BuyAndHoldStrategy(BaseStrategy):
    """Reference baseline: buys on the first tradeable bar and holds thereafter."""

    params: dict[str, object] = {}
    plot_overlays: list[str] = []
    plot_subcharts: list[str] = []

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        df["signal"] = int(Signal.HOLD)
        if not df.empty:
            df.loc[df.index[0], "signal"] = int(Signal.BUY)
        return df
