"""ORB Range Breakout [NSE/BSE] (Pine) — engine-compatible strategy conversion.

Tradable rules are the Pine script's first-breakout arrows per session:
  * BUY  when a post-opening-range close is above the ORB high (first time that day);
  * SELL when a post-opening-range close is below the ORB low (first time that day).

Overlays: ORB high/low/mid and the 1x/1.5x/2x target levels for the direction
that broke. Subcharts: range/ATR quality ratio and its class (-1 narrow,
0 normal, 1 wide). The Pine session window (default 09:15-09:20 IST) is matched
on clock time, so the strategy needs an intraday timeframe; daily bars produce
no opening range and therefore no signals.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "orb_start": "09:15",
        "orb_end": "09:20",
        "atr_length": 14,
        "target_1x": 1.0,
        "target_2x": 1.5,
        "target_3x": 2.0,
        "narrow_threshold": 0.5,
        "wide_threshold": 1.2,
        "warmup_bars": 15,
    }
    plot_overlays = [
        "orb_high",
        "orb_low",
        "orb_mid",
        "orb_t1_long",
        "orb_t2_long",
        "orb_t3_long",
        "orb_t1_short",
        "orb_t2_short",
        "orb_t3_short",
    ]
    plot_subcharts = ["orb_range_atr", "orb_quality"]

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        atr_length = int(self.params["atr_length"])
        start_hour, start_minute = self._clock(str(self.params["orb_start"]))
        end_hour, end_minute = self._clock(str(self.params["orb_end"]))
        narrow = float(self.params["narrow_threshold"])
        wide = float(self.params["wide_threshold"])
        t1 = float(self.params["target_1x"])
        t2 = float(self.params["target_2x"])
        t3 = float(self.params["target_3x"])

        times = df["bucket_time"]
        close = df["close"].astype("float64")
        high = df["high"].astype("float64")
        low = df["low"].astype("float64")
        day = times.dt.tz_convert("Asia/Kolkata").dt.date
        day_series = pd.Series(day, index=df.index)

        minutes = times.dt.hour * 60 + times.dt.minute
        in_session = (minutes >= start_hour * 60 + start_minute) & (
            minutes < end_hour * 60 + end_minute
        )

        # Opening range = high/low of that day's session bars.
        keyed = pd.DataFrame(
            {"day": day_series, "high": high, "low": low, "in_session": in_session}
        )
        per_day = (
            keyed[keyed["in_session"]]
            .groupby("day")
            .agg(or_high=("high", "max"), or_low=("low", "min"))
        )
        or_high = day_series.map(per_day["or_high"]).astype("float64")
        or_low = day_series.map(per_day["or_low"]).astype("float64")

        # Pine only plots/breaks out once the session has closed.
        formed = (~in_session) & or_high.notna() & or_low.notna()
        orb_high = or_high.where(formed)
        orb_low = or_low.where(formed)
        orb_mid = (orb_high + orb_low) / 2.0
        orb_range = orb_high - orb_low

        df["orb_high"] = orb_high
        df["orb_low"] = orb_low
        df["orb_mid"] = orb_mid

        # First breakout of each day, matching Pine's per-day reset.
        above = formed & (close > orb_high)
        below = formed & (close < orb_low)
        first_above = above & (above.groupby(day_series).cumsum() == 1)
        first_below = below & (below.groupby(day_series).cumsum() == 1)

        df["signal"] = int(Signal.HOLD)
        df.loc[first_above, "signal"] = int(Signal.BUY)
        df.loc[first_below, "signal"] = int(Signal.SELL)

        # Target lines are shown from the breakout bar onward for that day.
        bull_active = above.groupby(day_series).cummax().astype(bool)
        bear_active = below.groupby(day_series).cummax().astype(bool)
        df["orb_t1_long"] = (orb_high + orb_range * t1).where(bull_active)
        df["orb_t2_long"] = (orb_high + orb_range * t2).where(bull_active)
        df["orb_t3_long"] = (orb_high + orb_range * t3).where(bull_active)
        df["orb_t1_short"] = (orb_low - orb_range * t1).where(bear_active)
        df["orb_t2_short"] = (orb_low - orb_range * t2).where(bear_active)
        df["orb_t3_short"] = (orb_low - orb_range * t3).where(bear_active)

        # Range quality: Pine compares the ORB range with ATR(atr_length).
        previous_close = close.shift(1)
        true_range = pd.concat(
            [high - low, (high - previous_close).abs(), (low - previous_close).abs()],
            axis=1,
        ).max(axis=1)
        atr = true_range.ewm(alpha=1.0 / atr_length, adjust=False).mean()
        ratio = orb_range / atr.where(atr > 0.0)

        quality = pd.Series(np.nan, index=df.index, dtype="float64")
        quality[formed & (ratio < narrow)] = -1.0
        quality[formed & (ratio >= narrow) & (ratio <= wide)] = 0.0
        quality[formed & (ratio > wide)] = 1.0
        df["orb_range_atr"] = ratio.where(formed)
        df["orb_quality"] = quality
        return df

    @staticmethod
    def _clock(value: str) -> tuple[int, int]:
        hour, minute = value.strip().split(":", 1)
        return int(hour), int(minute)
