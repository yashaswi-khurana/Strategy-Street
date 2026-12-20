"""Supertrend 10/3 with researched filters — default and bar-by-bar compatible.

Pine v4 Supertrend translation:
  src = hl2; ATR = RMA(tr, 10) (or SMA when change_atr is false)
  up = src - multiplier * ATR, ratcheted up while close[1] > up[1]
  dn = src + multiplier * ATR, ratcheted down while close[1] < dn[1]
  trend flips to +1 when close > dn[1], to -1 when close < up[1]
  BUY on trend flip -1 -> +1; SELL on flip +1 -> -1

Research-based filters (AlgoTest / community consensus to avoid whipsaws):
  * Trade with the bigger trend: close above rising EMA(50) for BUY, below
    falling EMA(50) for SELL.
  * ADX(14) >= 20 to skip weak/sideways phases.
  * Momentum without chasing: RSI(14) 50-75 for BUY, 25-50 for SELL.
  * Volume confirmation: volume >= 1.2x its 20-bar average.
  * Intraday bias: close above session VWAP for BUY, below for SELL.
  * The SuperTrend line itself is the trailing stop: in Investment mode any
    bearish flip exits a long (even if the entry filters fail), then waits
    for the next filtered bullish flip. Intraday/MIS allows shorts on filtered
    flips and squares off daily; exits flip side due to BUY/SELL-only signals.

Both ``generate_signals`` (default engine) and ``on_bar`` (bar-by-bar/paper)
share the same causal indicators and state machine.
Overlays: ``supertrend``, ``trend_ema``, ``vwap``. Subcharts: ``adx``, ``rsi``,
``trend``, ``volume_ratio``.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "atr_period": 10,
        "multiplier": 3.0,
        "change_atr": True,
        "trend_ema_period": 50,
        "trend_slope_lookback": 5,
        "adx_period": 14,
        "min_adx": 20.0,
        "volume_sma_period": 20,
        "min_volume_ratio": 1.2,
        "rsi_period": 14,
        "rsi_long_min": 50.0,
        "rsi_long_max": 75.0,
        "rsi_short_min": 25.0,
        "rsi_short_max": 50.0,
        "warmup_bars": 80,
        "product": "investment",
    }
    plot_overlays = ["supertrend", "trend_ema", "vwap"]
    plot_subcharts = ["adx", "rsi", "trend", "volume_ratio"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0}

    def on_start(self) -> None:
        self._st = {"pos": 0}

    def _allows_short(self) -> bool:
        return str(self.params.get("product", "investment")).lower() != "investment"

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert("Asia/Kolkata")
        close = pd.Series(df["close"].to_numpy(dtype=float))
        high = pd.Series(df["high"].to_numpy(dtype=float))
        low = pd.Series(df["low"].to_numpy(dtype=float))
        volume = pd.Series(df["volume"].to_numpy(dtype=float))

        close_arr = close.to_numpy(dtype=float)
        high_arr = high.to_numpy(dtype=float)
        low_arr = low.to_numpy(dtype=float)
        prev_close_s = close.shift(1)
        tr = pd.concat(
            [high - low, (high - prev_close_s).abs(), (low - prev_close_s).abs()],
            axis=1,
        ).max(axis=1)
        atr_period = max(1, int(self.params["atr_period"]))
        if bool(self.params["change_atr"]):
            atr = tr.ewm(
                alpha=1.0 / atr_period, adjust=False, min_periods=atr_period
            ).mean()
        else:
            atr = tr.rolling(atr_period, min_periods=atr_period).mean()
        atr_arr = atr.to_numpy(dtype=float)
        src = (high_arr + low_arr) / 2.0
        multiplier = float(self.params["multiplier"])

        n = len(close_arr)
        up_arr = np.full(n, np.nan, dtype=float)
        dn_arr = np.full(n, np.nan, dtype=float)
        trend_arr = np.full(n, np.nan, dtype=float)
        prev_trend_arr = np.full(n, np.nan, dtype=float)
        for i in range(n):
            if not np.isfinite(atr_arr[i]):
                continue
            raw_up = src[i] - multiplier * atr_arr[i]
            raw_dn = src[i] + multiplier * atr_arr[i]
            prev_up = (
                float(up_arr[i - 1])
                if i > 0 and np.isfinite(up_arr[i - 1])
                else raw_up
            )
            prev_dn = (
                float(dn_arr[i - 1])
                if i > 0 and np.isfinite(dn_arr[i - 1])
                else raw_dn
            )
            prev_close = float(close_arr[i - 1]) if i > 0 else float(close_arr[i])
            up_arr[i] = max(raw_up, prev_up) if prev_close > prev_up else raw_up
            dn_arr[i] = min(raw_dn, prev_dn) if prev_close < prev_dn else raw_dn
            prev_trend = (
                float(trend_arr[i - 1])
                if i > 0 and np.isfinite(trend_arr[i - 1])
                else 1.0
            )
            trend = prev_trend
            if trend == -1.0 and close_arr[i] > prev_dn:
                trend = 1.0
            elif trend == 1.0 and close_arr[i] < prev_up:
                trend = -1.0
            prev_trend_arr[i] = prev_trend
            trend_arr[i] = trend

        supertrend = np.where(trend_arr == 1.0, up_arr, dn_arr)
        buy_flip = (trend_arr == 1.0) & (prev_trend_arr == -1.0)
        sell_flip = (trend_arr == -1.0) & (prev_trend_arr == 1.0)

        trend_period = max(1, int(self.params["trend_ema_period"]))
        trend_ema = close.ewm(span=trend_period, adjust=False).mean()
        trend_prev = trend_ema.shift(max(1, int(self.params["trend_slope_lookback"])))
        trend_ema_arr = trend_ema.to_numpy(dtype=float)
        trend_rising = trend_ema_arr > trend_prev.to_numpy(dtype=float)
        trend_falling = trend_ema_arr < trend_prev.to_numpy(dtype=float)

        adx_period = max(1, int(self.params["adx_period"]))
        up_move = high.diff()
        down_move = -low.diff()
        plus_dm = np.where((up_move > down_move) & (up_move > 0), up_move, 0.0)
        minus_dm = np.where((down_move > up_move) & (down_move > 0), down_move, 0.0)
        alpha = 1.0 / adx_period
        smooth_tr = tr.ewm(alpha=alpha, adjust=False, min_periods=adx_period).mean()
        plus_di = (
            100.0
            * pd.Series(plus_dm).ewm(
                alpha=alpha, adjust=False, min_periods=adx_period
            ).mean()
            / smooth_tr
        )
        minus_di = (
            100.0
            * pd.Series(minus_dm).ewm(
                alpha=alpha, adjust=False, min_periods=adx_period
            ).mean()
            / smooth_tr
        )
        denom = (plus_di + minus_di).replace(0.0, np.nan)
        dx = 100.0 * (plus_di - minus_di).abs() / denom
        adx = dx.ewm(alpha=alpha, adjust=False, min_periods=adx_period).mean()

        rsi_period = max(1, int(self.params["rsi_period"]))
        delta = close.diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(
            alpha=1.0 / rsi_period, adjust=False
        ).mean()
        rs = gain / loss.replace(0.0, np.nan)
        rsi = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

        vol_period = max(1, int(self.params["volume_sma_period"]))
        vol_sma = volume.rolling(vol_period, min_periods=vol_period).mean()
        volume_ratio = volume / vol_sma.replace(0.0, np.nan)

        typical = (high + low + close) / 3.0
        day = ts.dt.strftime("%Y-%m-%d")
        cumulative_vol = volume.groupby(day).cumsum()
        cumulative_value = (typical * volume).groupby(day).cumsum()
        vwap = (cumulative_value / cumulative_vol.replace(0.0, np.nan)).to_numpy(
            dtype=float
        )

        return {
            "supertrend": supertrend,
            "trend": trend_arr,
            "buy_flip": buy_flip,
            "sell_flip": sell_flip,
            "trend_ema": trend_ema_arr,
            "trend_rising": trend_rising,
            "trend_falling": trend_falling,
            "vwap": vwap,
            "adx": adx.to_numpy(dtype=float),
            "rsi": rsi.to_numpy(dtype=float),
            "volume_ratio": volume_ratio.to_numpy(dtype=float),
            "days": day.to_numpy(),
        }

    def _next_signal(
        self,
        st: dict[str, int],
        *,
        close: float,
        buy_flip: bool,
        sell_flip: bool,
        trend_ema: float,
        trend_rising: bool,
        trend_falling: bool,
        vwap: float,
        adx: float,
        rsi: float,
        volume_ratio: float,
    ) -> Signal:
        if not (
            np.isfinite(close)
            and np.isfinite(trend_ema)
            and np.isfinite(vwap)
            and np.isfinite(adx)
            and np.isfinite(rsi)
            and np.isfinite(volume_ratio)
        ):
            return Signal.HOLD
        if not (buy_flip or sell_flip):
            return Signal.HOLD

        allow_short = self._allows_short()
        vol_ok = volume_ratio >= float(self.params["min_volume_ratio"])
        buy_ok = (
            buy_flip
            and close > trend_ema
            and trend_rising
            and close > vwap
            and adx >= float(self.params["min_adx"])
            and float(self.params["rsi_long_min"])
            <= rsi
            <= float(self.params["rsi_long_max"])
            and vol_ok
        )
        sell_ok = (
            sell_flip
            and close < trend_ema
            and trend_falling
            and close < vwap
            and adx >= float(self.params["min_adx"])
            and float(self.params["rsi_short_min"])
            <= rsi
            <= float(self.params["rsi_short_max"])
            and vol_ok
        )
        pos = int(st["pos"])

        if allow_short:
            if buy_ok and pos != 1:
                st["pos"] = 1
                return Signal.BUY
            if sell_ok and pos != -1:
                st["pos"] = -1
                return Signal.SELL
            return Signal.HOLD

        if pos == 1:
            if sell_flip:
                st["pos"] = 0
                return Signal.SELL
            return Signal.HOLD
        if buy_ok:
            st["pos"] = 1
            return Signal.BUY
        return Signal.HOLD

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        close = out["close"].to_numpy(dtype=float)
        signal = np.zeros(n, dtype=np.int64)
        warmup = int(self.warmup_bars)
        allow_short = self._allows_short()
        state = {"pos": 0}
        for i in range(max(warmup, 1), n):
            if allow_short and ind["days"][i] != ind["days"][i - 1]:
                state = {"pos": 0}
            sig = self._next_signal(
                state,
                close=float(close[i]),
                buy_flip=bool(ind["buy_flip"][i]),
                sell_flip=bool(ind["sell_flip"][i]),
                trend_ema=float(ind["trend_ema"][i]),
                trend_rising=bool(ind["trend_rising"][i]),
                trend_falling=bool(ind["trend_falling"][i]),
                vwap=float(ind["vwap"][i]),
                adx=float(ind["adx"][i]),
                rsi=float(ind["rsi"][i]),
                volume_ratio=float(ind["volume_ratio"][i]),
            )
            signal[i] = int(sig)

        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["supertrend"] = ind["supertrend"]
        out["trend_ema"] = ind["trend_ema"]
        out["vwap"] = ind["vwap"]
        out["adx"] = ind["adx"]
        out["rsi"] = ind["rsi"]
        out["trend"] = ind["trend"]
        out["volume_ratio"] = ind["volume_ratio"]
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
            self._st = {"pos": 0}
        close = combined["close"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            close=float(close[i]),
            buy_flip=bool(ind["buy_flip"][i]),
            sell_flip=bool(ind["sell_flip"][i]),
            trend_ema=float(ind["trend_ema"][i]),
            trend_rising=bool(ind["trend_rising"][i]),
            trend_falling=bool(ind["trend_falling"][i]),
            vwap=float(ind["vwap"][i]),
            adx=float(ind["adx"][i]),
            rsi=float(ind["rsi"][i]),
            volume_ratio=float(ind["volume_ratio"][i]),
        )
