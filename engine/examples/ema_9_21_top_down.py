"""9-21 EMA Top-Down Intraday strategy — default and bar-by-bar compatible.

Inferred from the Trade Hunter series "9-21 EMA Intraday Trading Strategy"
(Lesson 5: Top Down Analysis; captions were unavailable for direct extraction):
  * Top-down filter: both higher timeframes (default 1h and 15m, computed
    causally from completed higher-timeframe bars) must agree on the 9/21 EMA
    trend: up = EMA9 > EMA21 and close > EMA21; down = mirror.
  * Entry on the chart timeframe:
      - cross entry: EMA9 crosses above EMA21 (buy) / below (sell) while both
        higher timeframes agree with the direction;
      - pullback entry: in an aligned up-trend, the prior bar pulled back to
        or near EMA9 (within ``pullback_atr_buffer`` * ATR) and the current
        bar closes back above EMA9 and the prior high; mirror for shorts.
  * Exit: opposite 9/21 cross for Investment long-only mode, plus an
    ``atr_stop`` * ATR(14) catastrophe stop. Intraday/MIS allows shorts and
    squares off daily; stops/exits flip side there because the engine only
    supports BUY/SELL signals.

Both ``generate_signals`` (default engine) and ``on_bar`` (bar-by-bar/paper)
use the same causal higher-timeframe alignment and state machine.
Overlays: ``ema_fast``, ``ema_slow``, ``trend_high``, ``trend_mid``,
``stop_level``. Subcharts: ``atr``.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    _TF_RULES: dict[str, tuple[str, int]] = {
        "15m": ("15min", 900),
        "30m": ("30min", 1800),
        "1h": ("1h", 3600),
        "1D": ("1D", 86400),
    }
    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "trend_tf_high": "1h",
        "trend_tf_mid": "15m",
        "cross_entries": True,
        "pullback_entries": True,
        "pullback_atr_buffer": 0.25,
        "atr_period": 14,
        "atr_stop": 1.5,
        "warmup_bars": 300,
        "product": "investment",
    }
    plot_overlays = [
        "ema_fast",
        "ema_slow",
        "trend_high",
        "trend_mid",
        "stop_level",
    ]
    plot_subcharts = ["atr"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0, "stop": float("nan")}

    def on_start(self) -> None:
        self._st = {"pos": 0, "stop": float("nan")}

    def _allows_short(self) -> bool:
        return str(self.params.get("product", "investment")).lower() != "investment"

    @staticmethod
    def _atr(
        high: np.ndarray, low: np.ndarray, close: np.ndarray, period: int
    ) -> np.ndarray:
        prev_close = np.empty(len(close), dtype=float)
        prev_close[0] = close[0]
        prev_close[1:] = close[0 : len(close) - 1]
        tr = np.maximum.reduce(
            [high - low, np.abs(high - prev_close), np.abs(low - prev_close)]
        )
        out = np.full(len(close), np.nan, dtype=float)
        if period > 0 and len(close) >= period:
            out[period - 1 :] = (
                np.convolve(tr, np.ones(period, dtype=float), mode="valid") / period
            )
        return out

    def _ema_trend(self, frame: pd.DataFrame) -> np.ndarray:
        close = pd.Series(frame["close"].to_numpy(dtype=float))
        fast = close.ewm(
            span=max(1, int(self.params["ema_fast"])), adjust=False
        ).mean()
        slow = close.ewm(
            span=max(1, int(self.params["ema_slow"])), adjust=False
        ).mean()
        close_arr = close.to_numpy(dtype=float)
        fast_arr = fast.to_numpy(dtype=float)
        slow_arr = slow.to_numpy(dtype=float)
        trend = np.where(
            (fast_arr > slow_arr) & (close_arr > slow_arr),
            1.0,
            np.where((fast_arr < slow_arr) & (close_arr < slow_arr), -1.0, 0.0),
        )
        return trend.astype(float)

    @staticmethod
    def _base_step_seconds(ts: pd.Series) -> float:
        diffs = ts.diff().dt.total_seconds()
        positive = diffs[diffs > 0]
        if positive.empty:
            return 0.0
        return float(positive.median())

    def _aligned_trend(
        self,
        ts: pd.Series,
        df: pd.DataFrame,
        tf_param: str,
        base_step: float,
    ) -> np.ndarray:
        rule_info = self._TF_RULES.get(str(self.params[tf_param]).strip())
        if rule_info is None or base_step >= float(rule_info[1]):
            return self._ema_trend(df)
        rule, duration = rule_info
        work = pd.DataFrame(
            {
                "open": df["open"].to_numpy(dtype=float),
                "high": df["high"].to_numpy(dtype=float),
                "low": df["low"].to_numpy(dtype=float),
                "close": df["close"].to_numpy(dtype=float),
                "volume": df["volume"].to_numpy(dtype=float),
            },
            index=pd.DatetimeIndex(ts),
        )
        htf = work.resample(rule).agg(
            {
                "open": "first",
                "high": "max",
                "low": "min",
                "close": "last",
                "volume": "sum",
            }
        ).dropna(subset=["close"])
        n = len(df)
        if htf.empty:
            return np.full(n, np.nan, dtype=float)
        htf_frame = htf.reset_index()
        htf_frame = htf_frame.rename(
            columns={htf_frame.columns[0]: "bucket_time"}
        )
        trend = self._ema_trend(htf_frame)
        completed = pd.to_datetime(htf_frame["bucket_time"]) + pd.Timedelta(
            duration, unit="s"
        )
        right = pd.DataFrame({"completed": completed, "trend": trend})
        left = pd.DataFrame({"t": pd.DatetimeIndex(ts)})
        merged = pd.merge_asof(
            left,
            right.sort_values("completed"),
            left_on="t",
            right_on="completed",
            direction="backward",
        )
        aligned = merged["trend"].to_numpy(dtype=float)
        return np.where(np.isnan(aligned), 0.0, aligned)

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert("Asia/Kolkata")
        close_s = pd.Series(df["close"].to_numpy(dtype=float))
        high = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        close = close_s.to_numpy(dtype=float)
        fast = close_s.ewm(
            span=max(1, int(self.params["ema_fast"])), adjust=False
        ).mean()
        slow = close_s.ewm(
            span=max(1, int(self.params["ema_slow"])), adjust=False
        ).mean()
        base_step = self._base_step_seconds(ts)
        trend_high = self._aligned_trend(ts, df, "trend_tf_high", base_step)
        trend_mid = self._aligned_trend(ts, df, "trend_tf_mid", base_step)
        atr = self._atr(high, low, close, int(self.params["atr_period"]))
        high_s = pd.Series(high)
        low_s = pd.Series(low)
        prev_high = high_s.shift(1).to_numpy(dtype=float)
        prev_low = low_s.shift(1).to_numpy(dtype=float)
        day = ts.dt.strftime("%Y-%m-%d").to_numpy()
        return {
            "ema_fast": fast.to_numpy(dtype=float),
            "ema_slow": slow.to_numpy(dtype=float),
            "trend_high": trend_high,
            "trend_mid": trend_mid,
            "atr": atr,
            "prev_high": prev_high,
            "prev_low": prev_low,
            "days": day,
        }

    def _next_signal(
        self,
        st: dict[str, float | int],
        *,
        close: float,
        prev_low: float,
        prev_high: float,
        ema_fast: float,
        prev_fast: float,
        ema_slow: float,
        prev_slow: float,
        trend_high: float,
        trend_mid: float,
        atr: float,
    ) -> Signal:
        if not (
            np.isfinite(close)
            and np.isfinite(prev_low)
            and np.isfinite(prev_high)
            and np.isfinite(ema_fast)
            and np.isfinite(prev_fast)
            and np.isfinite(ema_slow)
            and np.isfinite(prev_slow)
            and np.isfinite(trend_high)
            and np.isfinite(trend_mid)
            and np.isfinite(atr)
            and atr > 0.0
        ):
            return Signal.HOLD

        allow_short = self._allows_short()
        atr_stop = float(self.params["atr_stop"])
        buffer = float(self.params["pullback_atr_buffer"]) * atr
        trend_up = trend_high == 1.0 and trend_mid == 1.0
        trend_down = trend_high == -1.0 and trend_mid == -1.0
        cross_up = ema_fast > ema_slow and prev_fast <= prev_slow
        cross_down = ema_fast < ema_slow and prev_fast >= prev_slow
        pullback_long = (
            trend_up
            and ema_fast > ema_slow
            and prev_low <= prev_fast + buffer
            and close > ema_fast
            and close > prev_high
        )
        pullback_short = (
            trend_down
            and ema_fast < ema_slow
            and prev_high >= prev_fast - buffer
            and close < ema_fast
            and close < prev_low
        )
        buy_ok = trend_up and (
            (bool(self.params["cross_entries"]) and cross_up)
            or (bool(self.params["pullback_entries"]) and pullback_long)
        )
        sell_ok = trend_down and (
            (bool(self.params["cross_entries"]) and cross_down)
            or (bool(self.params["pullback_entries"]) and pullback_short)
        )

        pos = int(st["pos"])
        stop = float(st["stop"])
        if pos == 1:
            if close <= stop:
                if allow_short:
                    st["pos"] = -1
                    st["stop"] = close + atr_stop * atr
                else:
                    st["pos"] = 0
                    st["stop"] = float("nan")
                return Signal.SELL
            if allow_short:
                if sell_ok:
                    st["pos"] = -1
                    st["stop"] = close + atr_stop * atr
                    return Signal.SELL
                return Signal.HOLD
            if cross_down:
                st["pos"] = 0
                st["stop"] = float("nan")
                return Signal.SELL
            return Signal.HOLD
        if pos == -1:
            if close >= stop:
                st["pos"] = 1
                st["stop"] = close - atr_stop * atr
                return Signal.BUY
            if buy_ok:
                st["pos"] = 1
                st["stop"] = close - atr_stop * atr
                return Signal.BUY
            return Signal.HOLD
        if buy_ok:
            st["pos"] = 1
            st["stop"] = close - atr_stop * atr
            return Signal.BUY
        if allow_short and sell_ok:
            st["pos"] = -1
            st["stop"] = close + atr_stop * atr
            return Signal.SELL
        return Signal.HOLD

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        close = out["close"].to_numpy(dtype=float)
        signal = np.zeros(n, dtype=np.int64)
        stop_level = np.full(n, np.nan, dtype=float)
        warmup = int(self.warmup_bars)
        allow_short = self._allows_short()
        state: dict[str, float | int] = {"pos": 0, "stop": float("nan")}
        for i in range(max(warmup, 1), n):
            if allow_short and ind["days"][i] != ind["days"][i - 1]:
                state = {"pos": 0, "stop": float("nan")}
            sig = self._next_signal(
                state,
                close=float(close[i]),
                prev_low=float(ind["prev_low"][i]),
                prev_high=float(ind["prev_high"][i]),
                ema_fast=float(ind["ema_fast"][i]),
                prev_fast=float(ind["ema_fast"][i - 1]),
                ema_slow=float(ind["ema_slow"][i]),
                prev_slow=float(ind["ema_slow"][i - 1]),
                trend_high=float(ind["trend_high"][i]),
                trend_mid=float(ind["trend_mid"][i]),
                atr=float(ind["atr"][i]),
            )
            signal[i] = int(sig)
            if int(state["pos"]) != 0:
                stop_level[i] = float(state["stop"])
        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["ema_fast"] = ind["ema_fast"]
        out["ema_slow"] = ind["ema_slow"]
        out["trend_high"] = ind["trend_high"]
        out["trend_mid"] = ind["trend_mid"]
        out["atr"] = ind["atr"]
        out["stop_level"] = stop_level
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        if len(combined) < int(self.warmup_bars) + 1:
            return Signal.HOLD
        ind = self._indicators(combined)
        i = len(combined) - 1
        if self._allows_short() and ind["days"][i] != ind["days"][i - 1]:
            self._st = {"pos": 0, "stop": float("nan")}
        close = combined["close"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            close=float(close[i]),
            prev_low=float(ind["prev_low"][i]),
            prev_high=float(ind["prev_high"][i]),
            ema_fast=float(ind["ema_fast"][i]),
            prev_fast=float(ind["ema_fast"][i - 1]),
            ema_slow=float(ind["ema_slow"][i]),
            prev_slow=float(ind["ema_slow"][i - 1]),
            trend_high=float(ind["trend_high"][i]),
            trend_mid=float(ind["trend_mid"][i]),
            atr=float(ind["atr"][i]),
        )
