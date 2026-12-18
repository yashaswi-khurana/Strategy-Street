"""EMA(9) + SMA(21) intraday strategy with researched confirmation filters.

Rules (all causal, signals on the closed bar, executed next bar open):
  * Sentiment score (-6..+6): six price/volume votes — close vs 200-bar SMA,
    close vs session VWAP, EMA(9) vs SMA(21), RSI(14) above 55 / below 45,
    high-volume up-candle / down-candle, and close in the top / bottom third
    of the bar's range.
  * BUY trigger: EMA(9) - SMA(21) rises above ``atr_buffer * ATR(14)`` (a
    "buffered cross", which skips shallow sideways whipsaws), close is above
    both averages, the 200-bar SMA and session VWAP, volume is at least
    ``min_volume_ratio`` times its 20-bar average, and sentiment is at least
    ``min_sentiment_score`` (strong bullish; neutral/choppy bars stay out).
  * SELL trigger: the mirror image with sentiment at most
    ``-min_sentiment_score`` (strong bearish). In intraday (MIS) mode SELL
    also opens a short, matching the engine's long/short intraday model; in
    investment mode it only exits a long.
  * Entries only between ``entry_start`` and ``entry_cutoff`` IST (the first
    15 minutes and late-session crosses are skipped).
  * Exit: reverse trigger, or an ``atr_stop`` * ATR stop from entry. Intraday
    positions are additionally squared off by the engine on each session's
    last bar. In MIS mode a stop/exit emits the opposite signal, so the engine
    flips to a short; use Product = Investment for long-only exits.

Research basis: a 6-year Nifty 15m 9/21 crossover test was profitable only
with same-day exits, while a 5-year NIFTY futures always-in flip test lost
after costs (2,270 trades, +0.2 points before costs, -7.6 after), so this
version adds trend/VWAP/volume/ATR filters and a session-aware entry window.
Set Product to "Intraday (MIS)" in the run panel for session square-off.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "ema_fast": 9,
        "sma_slow": 21,
        "atr_period": 14,
        "atr_buffer": 0.25,
        "atr_stop": 1.5,
        "rsi_period": 14,
        "trend_sma_period": 200,
        "volume_sma_period": 20,
        "min_volume_ratio": 1.0,
        "min_sentiment_score": 4,
        "entry_start": "09:45",
        "entry_cutoff": "13:30",
        "product": "intraday",
    }
    plot_overlays = ["ema_fast", "sma_slow", "trend_sma", "vwap", "stop_level"]
    plot_subcharts = ["atr", "sentiment_score"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0, "stop": float("nan")}

    def on_start(self) -> None:
        self._st = {"pos": 0, "stop": float("nan")}

    # -- shared, causal indicator computation -------------------------------
    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        close = df["close"].to_numpy(dtype=float)
        high = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        volume = df["volume"].to_numpy(dtype=float)
        n = len(close)

        ema_fast = (
            df["close"].ewm(span=int(self.params["ema_fast"]), adjust=False).mean()
        )
        sma_period = int(self.params["sma_slow"])
        sma_slow = df["close"].rolling(sma_period, min_periods=sma_period).mean()
        trend_period = int(self.params["trend_sma_period"])
        trend_sma = (
            df["close"].rolling(trend_period, min_periods=trend_period).mean()
        )
        vol_period = int(self.params["volume_sma_period"])
        vol_sma = df["volume"].rolling(vol_period, min_periods=vol_period).mean()

        atr_period = int(self.params["atr_period"])
        prev_close = np.empty(n, dtype=float)
        prev_close[0] = close[0]
        prev_close[1:] = close[0 : n - 1]
        tr = np.maximum.reduce(
            [high - low, np.abs(high - prev_close), np.abs(low - prev_close)]
        )
        atr = np.full(n, np.nan, dtype=float)
        if atr_period > 0 and n >= atr_period:
            atr[atr_period - 1 :] = (
                np.convolve(tr, np.ones(atr_period, dtype=float), mode="valid")
                / atr_period
            )

        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert("Asia/Kolkata")
        day = ts.dt.strftime("%Y-%m-%d")
        typical = pd.Series((high + low + close) / 3.0, index=df.index)
        vol_series = pd.Series(volume, index=df.index)
        cum_vol = vol_series.groupby(day).cumsum().to_numpy(dtype=float)
        cum_value = (typical * vol_series).groupby(day).cumsum().to_numpy(
            dtype=float
        )
        vwap = np.where(
            cum_vol > 0.0,
            cum_value / np.where(cum_vol > 0.0, cum_vol, 1.0),
            np.nan,
        )

        rsi_period = max(1, int(self.params["rsi_period"]))
        delta = df["close"].diff()
        gain = (
            delta.clip(lower=0.0)
            .ewm(alpha=1.0 / rsi_period, adjust=False)
            .mean()
            .to_numpy(dtype=float)
        )
        loss = (
            (-delta.clip(upper=0.0))
            .ewm(alpha=1.0 / rsi_period, adjust=False)
            .mean()
            .to_numpy(dtype=float)
        )
        rs = gain / np.where(loss > 0.0, loss, np.nan)
        rsi = np.where(np.isfinite(rs), 100.0 - (100.0 / (1.0 + rs)), 50.0)

        ema_arr = ema_fast.to_numpy(dtype=float)
        sma_arr = sma_slow.to_numpy(dtype=float)
        trend_arr = trend_sma.to_numpy(dtype=float)
        vol_sma_arr = vol_sma.to_numpy(dtype=float)
        open_arr = df["open"].to_numpy(dtype=float)

        # Sentiment votes from trend, VWAP, MA structure, RSI, volume and candle.
        trend_vote = np.where(
            close > trend_arr, 1.0, np.where(close < trend_arr, -1.0, 0.0)
        )
        vwap_vote = np.where(
            close > vwap, 1.0, np.where(close < vwap, -1.0, 0.0)
        )
        ma_vote = np.where(
            ema_arr > sma_arr, 1.0, np.where(ema_arr < sma_arr, -1.0, 0.0)
        )
        rsi_vote = np.where(rsi >= 55.0, 1.0, np.where(rsi <= 45.0, -1.0, 0.0))
        vol_ratio = np.where(
            vol_sma_arr > 0.0,
            volume / np.where(vol_sma_arr > 0.0, vol_sma_arr, 1.0),
            np.nan,
        )
        high_vol = vol_ratio >= float(self.params["min_volume_ratio"])
        vol_vote = np.where(
            high_vol & (close > open_arr),
            1.0,
            np.where(high_vol & (close < open_arr), -1.0, 0.0),
        )
        bar_range = high - low
        close_loc = np.where(
            bar_range > 0.0,
            (close - low) / np.where(bar_range > 0.0, bar_range, 1.0),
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
            & np.isfinite(sma_arr)
            & np.isfinite(ema_arr)
            & np.isfinite(vol_sma_arr)
            & np.isfinite(atr)
        )
        sentiment = np.where(valid, score, np.nan)

        return {
            "ema_fast": ema_arr,
            "sma_slow": sma_arr,
            "trend_sma": trend_arr,
            "vol_sma": vol_sma_arr,
            "atr": atr,
            "vwap": vwap,
            "sentiment": sentiment,
            "minutes": (ts.dt.hour * 60 + ts.dt.minute).to_numpy(dtype=int),
            "days": day.to_numpy(),
        }

    @staticmethod
    def _hhmm(raw: str) -> int:
        hour, minute = str(raw).split(":")
        return int(hour) * 60 + int(minute)

    def _allows_short(self) -> bool:
        return str(self.params.get("product", "intraday")).lower() != "investment"

    # -- shared decision state machine --------------------------------------
    def _next_signal(
        self,
        st: dict[str, float | int],
        *,
        minute: int,
        close: float,
        volume: float,
        ema: float,
        prev_ema: float,
        sma: float,
        prev_sma: float,
        trend: float,
        vwap: float,
        sentiment: float,
        vol_sma: float,
        atr: float,
        prev_atr: float,
    ) -> Signal:
        if not (
            np.isfinite(ema)
            and np.isfinite(prev_ema)
            and np.isfinite(sma)
            and np.isfinite(prev_sma)
            and np.isfinite(trend)
            and np.isfinite(vwap)
            and np.isfinite(sentiment)
            and np.isfinite(vol_sma)
            and np.isfinite(atr)
            and np.isfinite(prev_atr)
            and atr > 0.0
            and prev_atr > 0.0
            and vol_sma > 0.0
        ):
            return Signal.HOLD

        atr_buffer = float(self.params["atr_buffer"])
        atr_stop = float(self.params["atr_stop"])
        buffer = atr_buffer * atr
        prev_buffer = atr_buffer * prev_atr
        gap = ema - sma
        prev_gap = prev_ema - prev_sma
        vol_ok = volume >= float(self.params["min_volume_ratio"]) * vol_sma
        in_window = (
            self._hhmm(str(self.params["entry_start"]))
            <= minute
            <= self._hhmm(str(self.params["entry_cutoff"]))
        )
        allow_short = self._allows_short()
        min_score = float(self.params["min_sentiment_score"])

        long_setup = (
            in_window
            and vol_ok
            and gap > buffer
            and prev_gap <= prev_buffer
            and close > ema
            and close > sma
            and close > trend
            and close > vwap
            and sentiment >= min_score
        )
        short_setup = (
            in_window
            and vol_ok
            and gap < -buffer
            and prev_gap >= -prev_buffer
            and close < ema
            and close < sma
            and close < trend
            and close < vwap
            and sentiment <= -min_score
        )

        pos = int(st["pos"])
        stop = float(st["stop"])

        if pos == 1:
            if close <= stop:
                st["pos"] = -1 if allow_short else 0
                st["stop"] = close + atr_stop * atr if allow_short else float("nan")
                return Signal.SELL
            if short_setup:
                st["pos"] = -1 if allow_short else 0
                st["stop"] = close + atr_stop * atr if allow_short else float("nan")
                return Signal.SELL
            if not allow_short and ema < sma:
                st["pos"] = 0
                st["stop"] = float("nan")
                return Signal.SELL
            return Signal.HOLD

        if pos == -1:
            if close >= stop:
                st["pos"] = 1
                st["stop"] = close - atr_stop * atr
                return Signal.BUY
            if long_setup:
                st["pos"] = 1
                st["stop"] = close - atr_stop * atr
                return Signal.BUY
            return Signal.HOLD

        if long_setup:
            st["pos"] = 1
            st["stop"] = close - atr_stop * atr
            return Signal.BUY
        if allow_short and short_setup:
            st["pos"] = -1
            st["stop"] = close + atr_stop * atr
            return Signal.SELL
        return Signal.HOLD

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        signal = np.zeros(n, dtype=np.int64)
        stop_level = np.full(n, np.nan, dtype=float)
        warmup = int(self.warmup_bars)
        allow_short = self._allows_short()

        state: dict[str, float | int] = {"pos": 0, "stop": float("nan")}
        close = out["close"].to_numpy(dtype=float)
        volume = out["volume"].to_numpy(dtype=float)
        for i in range(max(warmup, 1), n):
            # Intraday mode squares off at each session close; start flat again.
            if allow_short and ind["days"][i] != ind["days"][i - 1]:
                state = {"pos": 0, "stop": float("nan")}
            sig = self._next_signal(
                state,
                minute=int(ind["minutes"][i]),
                close=float(close[i]),
                volume=float(volume[i]),
                ema=float(ind["ema_fast"][i]),
                prev_ema=float(ind["ema_fast"][i - 1]),
                sma=float(ind["sma_slow"][i]),
                prev_sma=float(ind["sma_slow"][i - 1]),
                trend=float(ind["trend_sma"][i]),
                vwap=float(ind["vwap"][i]),
                sentiment=float(ind["sentiment"][i]),
                vol_sma=float(ind["vol_sma"][i]),
                atr=float(ind["atr"][i]),
                prev_atr=float(ind["atr"][i - 1]),
            )
            signal[i] = int(sig)
            if int(state["pos"]) != 0:
                stop_level[i] = float(state["stop"])

        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["ema_fast"] = ind["ema_fast"]
        out["sma_slow"] = ind["sma_slow"]
        out["trend_sma"] = ind["trend_sma"]
        out["vwap"] = ind["vwap"]
        out["atr"] = ind["atr"]
        out["sentiment_score"] = ind["sentiment"]
        out["stop_level"] = stop_level
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        period_need = max(
            int(self.params["sma_slow"]),
            int(self.params["trend_sma_period"]),
            int(self.params["volume_sma_period"]),
            int(self.params["atr_period"]) + 1,
            int(self.warmup_bars) + 1,
            2,
        )
        # 400 bars covers a full 1m+ session for session VWAP accumulation.
        keep = max(period_need, 400)
        start = len(history) - (keep - 1)
        tail = history.iloc[start:] if start > 0 else history
        combined = pd.concat(
            [tail, current_bar.to_frame().T], ignore_index=True
        )
        if len(combined) < period_need:
            return Signal.HOLD
        ind = self._indicators(combined)
        i = len(combined) - 1
        if self._allows_short() and ind["days"][i] != ind["days"][i - 1]:
            self._st = {"pos": 0, "stop": float("nan")}
        close = combined["close"].to_numpy(dtype=float)
        volume = combined["volume"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            minute=int(ind["minutes"][i]),
            close=float(close[i]),
            volume=float(volume[i]),
            ema=float(ind["ema_fast"][i]),
            prev_ema=float(ind["ema_fast"][i - 1]),
            sma=float(ind["sma_slow"][i]),
            prev_sma=float(ind["sma_slow"][i - 1]),
            trend=float(ind["trend_sma"][i]),
            vwap=float(ind["vwap"][i]),
            sentiment=float(ind["sentiment"][i]),
            vol_sma=float(ind["vol_sma"][i]),
            atr=float(ind["atr"][i]),
            prev_atr=float(ind["atr"][i - 1]),
        )
