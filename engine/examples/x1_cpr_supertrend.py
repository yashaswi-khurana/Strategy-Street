"""X-1 & CPR & Dev V5 (Pine) — engine-compatible strategy conversion.

Tradable rules are the Pine script's SuperTrend cross arrows:
  * BUY  when close crosses above the SuperTrend line;
  * SELL when close crosses below it.

Overlays kept from the Pine indicator: EMA(21), SuperTrend, the previous day's
CPR/pivots (PP, TC, BC, S1, R1), the developing intraday CPR (PP, TC, BC) and
the supply/demand volume-profile levels.

The supply/demand profile is an OHLCV approximation: Pine counts lower-timeframe
intrabars over the chart's visible range, while this engine only receives one
timeframe of bars. Each bar's volume is spread uniformly across its high-low
range, then the same binning, threshold and average logic runs over the loaded
window (the backtest equivalent of Pine's visible range). It is display-only and
never feeds the signals, so no lookahead enters trading.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "st_factor": 2.5,
        "st_length": 7,
        "ema_length": 21,
        "profile_threshold": 10.0,
        "profile_bins": 50,
        "warmup_bars": 21,
    }
    plot_overlays = [
        "ema",
        "supertrend",
        "day_pp",
        "day_tc",
        "day_bc",
        "day_s1",
        "day_r1",
        "dev_pp",
        "dev_tc",
        "dev_bc",
        "sd_supply_level",
        "sd_supply_avg",
        "sd_supply_wavg",
        "sd_demand_level",
        "sd_demand_avg",
        "sd_demand_wavg",
        "sd_equilibrium",
        "sd_weighted_equilibrium",
    ]
    plot_subcharts: list[str] = []

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        factor = float(self.params["st_factor"])
        length = int(self.params["st_length"])
        ema_length = int(self.params["ema_length"])

        close = df["close"].astype("float64")
        high = df["high"].astype("float64")
        low = df["low"].astype("float64")

        df["ema"] = close.ewm(span=ema_length, adjust=False).mean()

        # --- SuperTrend, following the Pine recursion exactly ---
        prev_close = close.shift(1)
        true_range = pd.concat(
            [high - low, (high - prev_close).abs(), (low - prev_close).abs()],
            axis=1,
        ).max(axis=1)
        atr = true_range.ewm(alpha=1.0 / length, adjust=False).mean()

        hl2 = (high + low) / 2.0
        basic_upper = (hl2 - factor * atr).to_numpy(dtype=np.float64)
        basic_lower = (hl2 + factor * atr).to_numpy(dtype=np.float64)
        closes = close.to_numpy(dtype=np.float64)

        n = len(df)
        supertrend = np.empty(n, dtype=np.float64)
        prev_upper = np.nan
        prev_lower = np.nan
        prev_trend = 1
        for i in range(n):
            if i == 0 or not np.isfinite(prev_upper) or not np.isfinite(prev_lower):
                final_upper = basic_upper[i]
                final_lower = basic_lower[i]
                trend = 1
            else:
                final_upper = (
                    max(basic_upper[i], prev_upper)
                    if closes[i - 1] > prev_upper
                    else basic_upper[i]
                )
                final_lower = (
                    min(basic_lower[i], prev_lower)
                    if closes[i - 1] < prev_lower
                    else basic_lower[i]
                )
                if closes[i] > prev_lower:
                    trend = 1
                elif closes[i] < prev_upper:
                    trend = -1
                else:
                    trend = prev_trend
            supertrend[i] = final_upper if trend == 1 else final_lower
            prev_upper, prev_lower, prev_trend = final_upper, final_lower, trend
        df["supertrend"] = supertrend

        # --- previous session CPR & pivots (Pine uses the completed daily bar) ---
        day = df["bucket_time"].dt.tz_convert("Asia/Kolkata").dt.date
        daily = df.groupby(day).agg(
            day_high=("high", "max"),
            day_low=("low", "min"),
            day_close=("close", "last"),
        )
        dh, dl, dc = daily["day_high"], daily["day_low"], daily["day_close"]
        pp = (dh + dl + dc) / 3.0
        bc = (dh + dl) / 2.0
        tc = pp - bc + pp
        previous = {
            "day_pp": pp,
            "day_tc": tc,
            "day_bc": bc,
            "day_s1": pp * 2 - dh,
            "day_r1": pp * 2 - dl,
        }
        for name, series in previous.items():
            df[name] = day.map(series.shift(1))

        # --- developing CPR from today's bars so far (causal, no lookahead) ---
        run_high = df.groupby(day)["high"].cummax()
        run_low = df.groupby(day)["low"].cummin()
        dev_pp = (run_high + run_low + close) / 3.0
        dev_bc = (run_high + run_low) / 2.0
        dev_tc = dev_pp - dev_bc + dev_pp
        df["dev_pp"] = dev_pp
        df["dev_tc"] = np.maximum(dev_tc, dev_bc)
        df["dev_bc"] = np.minimum(dev_tc, dev_bc)

        # --- supply/demand volume profile over the loaded window ---
        for name, value in self._volume_profile(high, low, df["volume"]).items():
            df[name] = value

        # --- signals: Pine's close/SuperTrend cross arrows ---
        previous_st = pd.Series(supertrend, index=df.index).shift(1)
        cross_up = (close > df["supertrend"]) & (close.shift(1) <= previous_st)
        cross_down = (close < df["supertrend"]) & (close.shift(1) >= previous_st)

        df["signal"] = int(Signal.HOLD)
        df.loc[cross_up, "signal"] = int(Signal.BUY)
        df.loc[cross_down, "signal"] = int(Signal.SELL)
        return df

    def _volume_profile(
        self, high: pd.Series, low: pd.Series, volume: pd.Series
    ) -> dict[str, float]:
        """Pine's supply/demand bins, with each bar's volume spread over its range."""
        threshold = float(self.params["profile_threshold"])
        bins = int(self.params["profile_bins"])
        high_values = high.to_numpy(dtype=np.float64)
        low_values = low.to_numpy(dtype=np.float64)
        volumes = volume.to_numpy(dtype=np.float64)
        window_high = float(np.max(high_values))
        window_low = float(np.min(low_values))
        total = float(volumes.sum())
        span = high_values - low_values
        nan = float("nan")
        names = (
            "sd_supply_level",
            "sd_supply_avg",
            "sd_supply_wavg",
            "sd_demand_level",
            "sd_demand_avg",
            "sd_demand_wavg",
            "sd_equilibrium",
            "sd_weighted_equilibrium",
        )
        step = (window_high - window_low) / bins if bins > 0 else 0.0
        if step <= 0.0 or total <= 0.0:
            return dict.fromkeys(names, nan)

        non_zero = span > 0.0

        def volume_in(upper: float, lower: float) -> float:
            overlap = np.clip(
                np.minimum(high_values, upper) - np.maximum(low_values, lower),
                0.0,
                None,
            )
            share = np.where(
                non_zero,
                overlap / np.where(non_zero, span, 1.0),
                ((high_values > lower) & (high_values < upper)).astype(np.float64),
            )
            return float((volumes * share).sum())

        supply_level = nan
        supply_wavg = nan
        accumulated = 0.0
        weighted = 0.0
        for i in range(bins):
            upper = window_high - i * step
            lower = upper - step
            bin_volume = volume_in(upper, lower)
            if bin_volume <= 0.0:
                continue
            accumulated += bin_volume
            weighted += lower * bin_volume
            if accumulated / total * 100.0 > threshold:
                supply_level = lower
                supply_wavg = weighted / accumulated
                break

        demand_level = nan
        demand_wavg = nan
        accumulated = 0.0
        weighted = 0.0
        for i in range(bins):
            lower = window_low + i * step
            upper = lower + step
            bin_volume = volume_in(upper, lower)
            if bin_volume <= 0.0:
                continue
            accumulated += bin_volume
            weighted += upper * bin_volume
            if accumulated / total * 100.0 > threshold:
                demand_level = upper
                demand_wavg = weighted / accumulated
                break

        both = np.isfinite(supply_level) and np.isfinite(demand_level)
        return {
            "sd_supply_level": supply_level,
            "sd_supply_avg": (
                (window_high + supply_level) / 2.0 if np.isfinite(supply_level) else nan
            ),
            "sd_supply_wavg": supply_wavg,
            "sd_demand_level": demand_level,
            "sd_demand_avg": (
                (window_low + demand_level) / 2.0 if np.isfinite(demand_level) else nan
            ),
            "sd_demand_wavg": demand_wavg,
            "sd_equilibrium": (window_high + window_low) / 2.0 if both else nan,
            "sd_weighted_equilibrium": (
                (supply_wavg + demand_wavg) / 2.0 if both else nan
            ),
        }
