"""Regime-gated mean reversion — default and bar-by-bar compatible.

Active only in the RANGE-BOUND regime (strictly disabled in trends/stress):
  * RANGE (+2): ADX(14) < 20 and EMA(50) flat (10-bar change within 0.2 ATR);
  * STRESS (-2), TREND_UP (+1), TREND_DOWN (-1), NEUTRAL (0): no entries.

Regime is classified on ``regime_tf`` (default 15m, or the input timeframe
when it is already that slow or slower).

Long entry (on closed bars, executed next bar open):
  * RANGE regime;
  * close touches/pierces the lower Bollinger Band (20 SMA - 2 sigma) or the
    session VWAP - 2 sigma band;
  * RSI(2) < 10 or RSI(14) < 30.

Exit (Investment mode for long-only flat exits):
  * mean target: close reaches the 20 SMA or session VWAP;
  * hard time stop after ``max_hold_bars`` (default 5) bars in the trade;
  * catastrophe stop at ``catastrophe_atr`` (2.5) * ATR(14) from entry.

Use Product = Investment so the engine closes the trade to flat. Intraday MIS
turns SELL exits into shorts because the engine only supports long/short
signals; Intraday mode also squares off each session.

Both ``generate_signals`` (default engine) and ``on_bar`` (bar-by-bar/paper)
share the same regime filter, indicators and state machine.
Overlays: ``bb_mid``, ``bb_lower``, ``bb_upper``, ``vwap``, ``stop_level``.
Subcharts: ``adx``, ``realized_vol``, ``rsi_fast``, ``regime``.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    STRESS = -2.0
    TREND_DOWN = -1.0
    NEUTRAL = 0.0
    TREND_UP = 1.0
    RANGE = 2.0
    _TF_RULES: dict[str, tuple[str, int]] = {
        "15m": ("15min", 900),
        "30m": ("30min", 1800),
        "1h": ("1h", 3600),
        "1D": ("1D", 86400),
    }
    params = {
        "regime_tf": "15m",
        "adx_period": 14,
        "ema_period": 50,
        "atr_period": 14,
        "vol_period": 20,
        "vol_percentile_lookback": 60,
        "stress_percentile": 0.85,
        "trend_adx": 25.0,
        "range_adx": 20.0,
        "ema_clean_atr": 0.25,
        "flat_slope_lookback": 10,
        "flat_slope_atr": 0.20,
        "bb_period": 20,
        "bb_dev": 2.0,
        "rsi_fast_period": 2,
        "rsi_fast_threshold": 10.0,
        "rsi_period": 14,
        "rsi_threshold": 30.0,
        "max_hold_bars": 5,
        "catastrophe_atr": 2.5,
        "warmup_bars": 80,
        "product": "investment",
    }
    plot_overlays = [
        "bb_mid",
        "bb_lower",
        "bb_upper",
        "vwap",
        "stop_level",
    ]
    plot_subcharts = ["adx", "realized_vol", "rsi_fast", "regime"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0, "stop": float("nan"), "held": 0}

    def on_start(self) -> None:
        self._st = {"pos": 0, "stop": float("nan"), "held": 0}

    def _intraday_mode(self) -> bool:
        return str(self.params.get("product", "investment")).lower() != "investment"

    # -- causal indicators --------------------------------------------------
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

    @staticmethod
    def _rsi(close: pd.Series, period: int) -> pd.Series:
        p = max(1, period)
        delta = close.diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / p, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(alpha=1.0 / p, adjust=False).mean()
        rs = gain / loss.replace(0.0, np.nan)
        return (100.0 - (100.0 / (1.0 + rs))).fillna(50.0)

    def _regime_arrays(self, frame: pd.DataFrame) -> dict[str, np.ndarray]:
        close = pd.Series(frame["close"].to_numpy(dtype=float))
        high = pd.Series(frame["high"].to_numpy(dtype=float))
        low = pd.Series(frame["low"].to_numpy(dtype=float))
        n = len(close)
        if n == 0:
            empty = np.array([], dtype=float)
            return {
                "ema_regime": empty,
                "adx": empty,
                "realized_vol": empty,
                "regime": empty,
            }

        adx_period = max(1, int(self.params["adx_period"]))
        ema_period = max(1, int(self.params["ema_period"]))
        atr_period = max(1, int(self.params["atr_period"]))
        vol_period = max(2, int(self.params["vol_period"]))
        lookback = max(1, int(self.params["vol_percentile_lookback"]))
        slope_lookback = max(1, int(self.params["flat_slope_lookback"]))

        ema = close.ewm(span=ema_period, adjust=False).mean()
        prev_close = close.shift(1)
        tr = pd.concat(
            [high - low, (high - prev_close).abs(), (low - prev_close).abs()],
            axis=1,
        ).max(axis=1)
        atr = tr.rolling(atr_period, min_periods=atr_period).mean()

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

        ratio = (close / close.shift(1)).replace(0.0, np.nan)
        log_ret = pd.Series(np.log(ratio.to_numpy(dtype=float)), index=ratio.index)
        realized_vol = log_ret.rolling(vol_period, min_periods=vol_period).std()
        vol_threshold = realized_vol.rolling(
            lookback, min_periods=lookback
        ).quantile(float(self.params["stress_percentile"]))

        flat = (ema - ema.shift(slope_lookback)).abs() <= (
            float(self.params["flat_slope_atr"]) * atr
        )
        stress = realized_vol > vol_threshold
        up = (adx > float(self.params["trend_adx"])) & (
            close > ema + float(self.params["ema_clean_atr"]) * atr
        )
        down = (adx > float(self.params["trend_adx"])) & (
            close < ema - float(self.params["ema_clean_atr"]) * atr
        )
        ranging = (adx < float(self.params["range_adx"])) & flat

        regime = np.select(
            [stress, up, down, ranging],
            [self.STRESS, self.TREND_UP, self.TREND_DOWN, self.RANGE],
            default=self.NEUTRAL,
        )
        valid = (
            np.isfinite(ema.to_numpy(dtype=float))
            & np.isfinite(adx.to_numpy(dtype=float))
            & np.isfinite(realized_vol.to_numpy(dtype=float))
            & np.isfinite(vol_threshold.to_numpy(dtype=float))
            & np.isfinite(atr.to_numpy(dtype=float))
            & (np.arange(n) >= slope_lookback)
        )
        regime = np.where(valid, regime, np.nan)
        return {
            "ema_regime": ema.to_numpy(dtype=float),
            "adx": adx.to_numpy(dtype=float),
            "realized_vol": realized_vol.to_numpy(dtype=float),
            "regime": regime.astype(float),
        }

    @staticmethod
    def _base_step_seconds(ts: pd.Series) -> float:
        diffs = ts.diff().dt.total_seconds()
        positive = diffs[diffs > 0]
        if positive.empty:
            return 0.0
        return float(positive.median())

    def _indicators(self, df: pd.DataFrame) -> dict[str, np.ndarray]:
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert("Asia/Kolkata")
        close = df["close"].to_numpy(dtype=float)
        high = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        volume = df["volume"].to_numpy(dtype=float)
        n = len(close)

        rule_info = self._TF_RULES.get(str(self.params["regime_tf"]).strip())
        base_step = self._base_step_seconds(ts)
        if rule_info is None or base_step >= float(rule_info[1]):
            regime_ind = self._regime_arrays(df)
        else:
            rule, duration = rule_info
            work = pd.DataFrame(
                {
                    "open": df["open"].to_numpy(dtype=float),
                    "high": high,
                    "low": low,
                    "close": close,
                    "volume": volume,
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
            if htf.empty:
                nan_arr = np.full(n, np.nan, dtype=float)
                regime_ind = {
                    "ema_regime": nan_arr,
                    "adx": nan_arr,
                    "realized_vol": nan_arr,
                    "regime": nan_arr,
                }
            else:
                htf_frame = htf.reset_index()
                htf_frame = htf_frame.rename(
                    columns={htf_frame.columns[0]: "bucket_time"}
                )
                raw = self._regime_arrays(htf_frame)
                completed = htf_frame["bucket_time"] + pd.Timedelta(duration, unit="s")
                right = pd.DataFrame(
                    {
                        "completed": completed,
                        "ema_regime": raw["ema_regime"],
                        "adx": raw["adx"],
                        "realized_vol": raw["realized_vol"],
                        "regime": raw["regime"],
                    }
                )
                left = pd.DataFrame({"t": pd.DatetimeIndex(ts)})
                merged = pd.merge_asof(
                    left,
                    right.sort_values("completed"),
                    left_on="t",
                    right_on="completed",
                    direction="backward",
                )
                regime_ind = {
                    key: merged[key].to_numpy(dtype=float)
                    for key in ("ema_regime", "adx", "realized_vol", "regime")
                }

        close_s = pd.Series(close)
        bb_period = max(1, int(self.params["bb_period"]))
        bb_dev = float(self.params["bb_dev"])
        bb_mid = close_s.rolling(bb_period, min_periods=bb_period).mean()
        bb_std = close_s.rolling(bb_period, min_periods=bb_period).std(ddof=0)
        bb_lower = bb_mid - bb_dev * bb_std
        bb_upper = bb_mid + bb_dev * bb_std

        typical = pd.Series((high + low + close) / 3.0, index=df.index)
        vol_series = pd.Series(volume, index=df.index)
        day_str = ts.dt.strftime("%Y-%m-%d")
        cum_vol = vol_series.groupby(day_str).cumsum().to_numpy(dtype=float)
        cum_value = (typical * vol_series).groupby(day_str).cumsum().to_numpy(
            dtype=float
        )
        vwap = np.where(
            cum_vol > 0.0,
            cum_value / np.where(cum_vol > 0.0, cum_vol, 1.0),
            np.nan,
        )
        typical_std = typical.rolling(bb_period, min_periods=bb_period).std(ddof=0)
        vwap_lower = vwap - bb_dev * typical_std.to_numpy(dtype=float)
        vwap_upper = vwap + bb_dev * typical_std.to_numpy(dtype=float)

        rsi_fast = self._rsi(close_s, int(self.params["rsi_fast_period"]))
        rsi_slow = self._rsi(close_s, int(self.params["rsi_period"]))
        atr = self._atr(high, low, close, int(self.params["atr_period"]))
        days = day_str.to_numpy()

        return {
            "ema_regime": regime_ind["ema_regime"],
            "adx": regime_ind["adx"],
            "realized_vol": regime_ind["realized_vol"],
            "regime": regime_ind["regime"],
            "bb_mid": bb_mid.to_numpy(dtype=float),
            "bb_lower": bb_lower.to_numpy(dtype=float),
            "bb_upper": bb_upper.to_numpy(dtype=float),
            "vwap": vwap,
            "vwap_lower": vwap_lower,
            "vwap_upper": vwap_upper,
            "rsi_fast": rsi_fast.to_numpy(dtype=float),
            "rsi_slow": rsi_slow.to_numpy(dtype=float),
            "atr": atr,
            "days": days,
        }

    # -- shared decision state machine --------------------------------------
    def _next_signal(
        self,
        st: dict[str, float | int],
        *,
        close: float,
        bb_mid: float,
        bb_lower: float,
        bb_upper: float,
        vwap: float,
        vwap_lower: float,
        vwap_upper: float,
        rsi_fast: float,
        rsi_slow: float,
        atr: float,
        regime: float,
    ) -> Signal:
        if not (
            np.isfinite(close)
            and np.isfinite(bb_mid)
            and np.isfinite(bb_lower)
            and np.isfinite(bb_upper)
            and np.isfinite(vwap)
            and np.isfinite(vwap_lower)
            and np.isfinite(vwap_upper)
            and np.isfinite(rsi_fast)
            and np.isfinite(rsi_slow)
            and np.isfinite(atr)
            and atr > 0.0
            and np.isfinite(regime)
        ):
            return Signal.HOLD

        pos = int(st["pos"])
        stop = float(st["stop"])
        held = int(st["held"])

        if pos == 1:
            held += 1
            st["held"] = held
            target_hit = close >= bb_mid or close >= vwap
            stopped = close <= stop
            time_up = held >= int(self.params["max_hold_bars"])
            if stopped or target_hit or time_up:
                st["pos"] = 0
                st["stop"] = float("nan")
                st["held"] = 0
                return Signal.SELL
            return Signal.HOLD

        band_touch = close <= bb_lower or close <= vwap_lower
        rsi_ok = rsi_fast < float(
            self.params["rsi_fast_threshold"]
        ) or rsi_slow < float(self.params["rsi_threshold"])
        if regime == self.RANGE and band_touch and rsi_ok:
            st["pos"] = 1
            st["stop"] = close - float(self.params["catastrophe_atr"]) * atr
            st["held"] = 0
            return Signal.BUY
        return Signal.HOLD

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        close = out["close"].to_numpy(dtype=float)
        signal = np.zeros(n, dtype=np.int64)
        stop_level = np.full(n, np.nan, dtype=float)
        warmup = int(self.warmup_bars)
        intraday = self._intraday_mode()
        state: dict[str, float | int] = {
            "pos": 0,
            "stop": float("nan"),
            "held": 0,
        }
        for i in range(max(warmup, 1), n):
            if intraday and ind["days"][i] != ind["days"][i - 1]:
                state = {"pos": 0, "stop": float("nan"), "held": 0}
            sig = self._next_signal(
                state,
                close=float(close[i]),
                bb_mid=float(ind["bb_mid"][i]),
                bb_lower=float(ind["bb_lower"][i]),
                bb_upper=float(ind["bb_upper"][i]),
                vwap=float(ind["vwap"][i]),
                vwap_lower=float(ind["vwap_lower"][i]),
                vwap_upper=float(ind["vwap_upper"][i]),
                rsi_fast=float(ind["rsi_fast"][i]),
                rsi_slow=float(ind["rsi_slow"][i]),
                atr=float(ind["atr"][i]),
                regime=float(ind["regime"][i]),
            )
            signal[i] = int(sig)
            if int(state["pos"]) != 0:
                stop_level[i] = float(state["stop"])

        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["bb_mid"] = ind["bb_mid"]
        out["bb_lower"] = ind["bb_lower"]
        out["bb_upper"] = ind["bb_upper"]
        out["vwap"] = ind["vwap"]
        out["adx"] = ind["adx"]
        out["realized_vol"] = ind["realized_vol"]
        out["rsi_fast"] = ind["rsi_fast"]
        out["regime"] = ind["regime"]
        out["stop_level"] = stop_level
        return out

    # -- event-driven path (bar-by-bar, paper/live) -------------------------
    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        if len(combined) < int(self.warmup_bars) + 1:
            return Signal.HOLD
        ind = self._indicators(combined)
        i = len(combined) - 1
        if self._intraday_mode() and ind["days"][i] != ind["days"][i - 1]:
            self._st = {"pos": 0, "stop": float("nan"), "held": 0}
        close = combined["close"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            close=float(close[i]),
            bb_mid=float(ind["bb_mid"][i]),
            bb_lower=float(ind["bb_lower"][i]),
            bb_upper=float(ind["bb_upper"][i]),
            vwap=float(ind["vwap"][i]),
            vwap_lower=float(ind["vwap_lower"][i]),
            vwap_upper=float(ind["vwap_upper"][i]),
            rsi_fast=float(ind["rsi_fast"][i]),
            rsi_slow=float(ind["rsi_slow"][i]),
            atr=float(ind["atr"][i]),
            regime=float(ind["regime"][i]),
        )
