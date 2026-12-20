"""Zippo Ecloud 8/13 filtered — default and bar-by-bar engine compatible.

Base signal (translated Pine):
  ana_ema = EMA(close, 8); ema_based_ma = EMA(ana_ema, 13)
  BUY on ana_ema crossing over ema_based_ma; SELL on crossing under.

Online trader/community consensus filters added to the raw cross:
  * Trade with trend: close above a rising EMA(50) for BUY, below a falling
    EMA(50) for SELL (counter-trend signals are skipped).
  * Avoid sideways whipsaw: ADX(14) >= 20.
  * Volume confirmation: volume >= 1.2x its 20-bar average.
  * Intraday bias: close above session VWAP for BUY, below for SELL.
  * Momentum without chasing: entry RSI(14) between 50-75 (BUY) or 25-50
    (SELL).
  * Sentiment score (-6..+6 from trend, VWAP, EMA alignment, RSI, volume and
    candle location): require >= +4 for BUY and <= -4 for SELL.
  * 1.5x ATR(14) protective stop.

Investment mode is long-only (SELL exits a long). Intraday/MIS mode allows
shorts on SELL signals and squares off daily; stops reverse side there because
the engine only supports BUY/SELL signals. Both ``generate_signals`` and
``on_bar`` share the same causal indicators and state machine.
Overlays: ``ana_ema``, ``ema_based_ma``, ``trend_ema``, ``vwap``, ``stop_level``.
Subcharts: ``adx``, ``rsi``, ``sentiment_score``, ``volume_ratio``.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "ema_length": 8,
        "ema_based_length": 13,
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
        "min_sentiment_score": 4,
        "atr_period": 14,
        "atr_stop": 1.5,
        "warmup_bars": 80,
        "product": "investment",
    }
    plot_overlays = [
        "ana_ema",
        "ema_based_ma",
        "trend_ema",
        "vwap",
        "stop_level",
    ]
    plot_subcharts = ["adx", "rsi", "sentiment_score", "volume_ratio"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0, "stop": float("nan")}

    def on_start(self) -> None:
        self._st = {"pos": 0, "stop": float("nan")}

    def _allows_short(self) -> bool:
        return str(self.params.get("product", "investment")).lower() != "investment"

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert("Asia/Kolkata")
        close = pd.Series(df["close"].to_numpy(dtype=float))
        open_ = pd.Series(df["open"].to_numpy(dtype=float))
        high = pd.Series(df["high"].to_numpy(dtype=float))
        low = pd.Series(df["low"].to_numpy(dtype=float))
        volume = pd.Series(df["volume"].to_numpy(dtype=float))

        ana_ema = close.ewm(span=int(self.params["ema_length"]), adjust=False).mean()
        ema_based = ana_ema.ewm(
            span=int(self.params["ema_based_length"]), adjust=False
        ).mean()
        trend_period = max(1, int(self.params["trend_ema_period"]))
        trend_ema = close.ewm(span=trend_period, adjust=False).mean()
        trend_prev = trend_ema.shift(max(1, int(self.params["trend_slope_lookback"])))

        prev_close = close.shift(1)
        tr = pd.concat(
            [high - low, (high - prev_close).abs(), (low - prev_close).abs()],
            axis=1,
        ).max(axis=1)
        atr_period = max(1, int(self.params["atr_period"]))
        atr = tr.rolling(atr_period, min_periods=atr_period).mean()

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
        vol_mult = float(self.params["min_volume_ratio"])
        high_vol = volume_ratio >= vol_mult

        typical = (high + low + close) / 3.0
        day = ts.dt.strftime("%Y-%m-%d")
        cumulative_vol = volume.groupby(day).cumsum()
        cumulative_value = (typical * volume).groupby(day).cumsum()
        vwap = (cumulative_value / cumulative_vol.replace(0.0, np.nan)).to_numpy(
            dtype=float
        )

        close_arr = close.to_numpy(dtype=float)
        open_arr = open_.to_numpy(dtype=float)
        high_arr = high.to_numpy(dtype=float)
        low_arr = low.to_numpy(dtype=float)
        ana_arr = ana_ema.to_numpy(dtype=float)
        based_arr = ema_based.to_numpy(dtype=float)
        trend_arr = trend_ema.to_numpy(dtype=float)
        adx_arr = adx.to_numpy(dtype=float)
        rsi_arr = rsi.to_numpy(dtype=float)
        vol_sma_arr = vol_sma.to_numpy(dtype=float)

        trend_vote = np.where(
            close_arr > trend_arr, 1.0, np.where(close_arr < trend_arr, -1.0, 0.0)
        )
        vwap_vote = np.where(
            close_arr > vwap, 1.0, np.where(close_arr < vwap, -1.0, 0.0)
        )
        ma_vote = np.where(
            ana_arr > based_arr, 1.0, np.where(ana_arr < based_arr, -1.0, 0.0)
        )
        rsi_vote = np.where(
            rsi_arr >= 55.0, 1.0, np.where(rsi_arr <= 45.0, -1.0, 0.0)
        )
        high_vol_arr = high_vol.to_numpy(dtype=bool)
        vol_vote = np.where(
            high_vol_arr & (close_arr > open_arr),
            1.0,
            np.where(high_vol_arr & (close_arr < open_arr), -1.0, 0.0),
        )
        bar_range = high_arr - low_arr
        close_loc = np.where(
            bar_range > 0.0,
            (close_arr - low_arr) / np.where(bar_range > 0.0, bar_range, 1.0),
            0.5,
        )
        candle_vote = np.where(
            close_loc >= 2.0 / 3.0,
            1.0,
            np.where(close_loc <= 1.0 / 3.0, -1.0, 0.0),
        )
        score = trend_vote + vwap_vote + ma_vote + rsi_vote + vol_vote + candle_vote
        valid = (
            np.isfinite(trend_arr)
            & np.isfinite(vwap)
            & np.isfinite(ana_arr)
            & np.isfinite(based_arr)
            & np.isfinite(adx_arr)
            & np.isfinite(vol_sma_arr)
            & np.isfinite(atr.to_numpy(dtype=float))
        )
        sentiment = np.where(valid, score, np.nan)

        return {
            "ana_ema": ana_arr,
            "ema_based_ma": based_arr,
            "trend_ema": trend_arr,
            "trend_rising": (trend_arr > trend_prev.to_numpy(dtype=float)),
            "trend_falling": (trend_arr < trend_prev.to_numpy(dtype=float)),
            "vwap": vwap,
            "adx": adx_arr,
            "rsi": rsi_arr,
            "volume_ratio": volume_ratio.to_numpy(dtype=float),
            "volume_sma": vol_sma_arr,
            "atr": atr.to_numpy(dtype=float),
            "sentiment": sentiment,
            "days": day.to_numpy(),
        }

    def _next_signal(
        self,
        st: dict[str, float | int],
        *,
        close: float,
        ana_ema: float,
        prev_ana: float,
        ema_based: float,
        prev_based: float,
        trend_ema: float,
        trend_rising: bool,
        trend_falling: bool,
        vwap: float,
        adx: float,
        rsi: float,
        volume: float,
        volume_sma: float,
        atr: float,
        sentiment: float,
    ) -> Signal:
        if not (
            np.isfinite(close)
            and np.isfinite(ana_ema)
            and np.isfinite(prev_ana)
            and np.isfinite(ema_based)
            and np.isfinite(prev_based)
            and np.isfinite(trend_ema)
            and np.isfinite(vwap)
            and np.isfinite(adx)
            and np.isfinite(rsi)
            and np.isfinite(volume_sma)
            and volume_sma > 0.0
            and np.isfinite(atr)
            and atr > 0.0
            and np.isfinite(sentiment)
        ):
            return Signal.HOLD

        allow_short = self._allows_short()
        atr_stop = float(self.params["atr_stop"])
        min_score = float(self.params["min_sentiment_score"])
        vol_ok = volume >= float(self.params["min_volume_ratio"]) * volume_sma
        cross_up = ana_ema > ema_based and prev_ana <= prev_based
        cross_down = ana_ema < ema_based and prev_ana >= prev_based

        buy_ok = (
            cross_up
            and close > trend_ema
            and trend_rising
            and close > vwap
            and adx >= float(self.params["min_adx"])
            and float(self.params["rsi_long_min"])
            <= rsi
            <= float(self.params["rsi_long_max"])
            and vol_ok
            and sentiment >= min_score
        )
        sell_ok = (
            cross_down
            and close < trend_ema
            and trend_falling
            and close < vwap
            and adx >= float(self.params["min_adx"])
            and float(self.params["rsi_short_min"])
            <= rsi
            <= float(self.params["rsi_short_max"])
            and vol_ok
            and sentiment <= -min_score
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
            if sell_ok:
                st["pos"] = -1 if allow_short else 0
                st["stop"] = close + atr_stop * atr if allow_short else float("nan")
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
        volume = out["volume"].to_numpy(dtype=float)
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
                ana_ema=float(ind["ana_ema"][i]),
                prev_ana=float(ind["ana_ema"][i - 1]),
                ema_based=float(ind["ema_based_ma"][i]),
                prev_based=float(ind["ema_based_ma"][i - 1]),
                trend_ema=float(ind["trend_ema"][i]),
                trend_rising=bool(ind["trend_rising"][i]),
                trend_falling=bool(ind["trend_falling"][i]),
                vwap=float(ind["vwap"][i]),
                adx=float(ind["adx"][i]),
                rsi=float(ind["rsi"][i]),
                volume=float(volume[i]),
                volume_sma=float(ind["volume_sma"][i]),
                atr=float(ind["atr"][i]),
                sentiment=float(ind["sentiment"][i]),
            )
            signal[i] = int(sig)
            if int(state["pos"]) != 0:
                stop_level[i] = float(state["stop"])

        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["ana_ema"] = ind["ana_ema"]
        out["ema_based_ma"] = ind["ema_based_ma"]
        out["trend_ema"] = ind["trend_ema"]
        out["vwap"] = ind["vwap"]
        out["adx"] = ind["adx"]
        out["rsi"] = ind["rsi"]
        out["sentiment_score"] = ind["sentiment"]
        out["volume_ratio"] = ind["volume_ratio"]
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
        volume = combined["volume"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            close=float(close[i]),
            ana_ema=float(ind["ana_ema"][i]),
            prev_ana=float(ind["ana_ema"][i - 1]),
            ema_based=float(ind["ema_based_ma"][i]),
            prev_based=float(ind["ema_based_ma"][i - 1]),
            trend_ema=float(ind["trend_ema"][i]),
            trend_rising=bool(ind["trend_rising"][i]),
            trend_falling=bool(ind["trend_falling"][i]),
            vwap=float(ind["vwap"][i]),
            adx=float(ind["adx"][i]),
            rsi=float(ind["rsi"][i]),
            volume=float(volume[i]),
            volume_sma=float(ind["volume_sma"][i]),
            atr=float(ind["atr"][i]),
            sentiment=float(ind["sentiment"][i]),
        )
