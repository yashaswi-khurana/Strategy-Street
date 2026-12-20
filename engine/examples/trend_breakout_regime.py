"""Regime-gated trend-following breakout — default and bar-by-bar compatible.

Active only in a trending regime, classified on ``regime_tf`` (default 15m):
  * TREND_UP (+1): ADX(14) > 25 and close above EMA(50) by 0.25 * ATR(14).
  * TREND_DOWN (-1): ADX(14) > 25 and close below EMA(50) by 0.25 * ATR(14).
  * STRESS (-2): realized volatility above its 85th percentile over 60 bars.
  * RANGE (+2) / NEUTRAL (0): no new entries.

Entry (only in trend direction, on closed bars, executed next bar open):
  * BUY: TREND_UP and close breaks the prior 20-period Donchian high, with
    volume >= 1.5x its 20-period average.
  * SELL/short: TREND_DOWN and close breaks the prior 20-period Donchian low,
    with the same volume confirmation (short side needs Intraday/MIS mode).

Exit:
  * Trailing stop of 2 * ATR(14) from the highest high (long) / lowest low
    (short) since entry, ratcheted in the position's favour;
  * or close breaking the prior 10-period low (long) / 10-period high (short).
  * Intraday mode squares off at session close; in MIS, an exit emits the
    opposite signal because the engine only supports long/short signals, so a
    stop reverses the side. Use Investment mode for long-only exits to flat.

Both ``generate_signals`` (default engine) and ``on_bar`` (bar-by-bar/paper)
share the same regime filter, indicators and state machine.
Overlays: ``ema_regime``, ``donchian_high``, ``donchian_low``, ``stop_level``.
Subcharts: ``adx``, ``realized_vol``, ``regime``.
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
        "donchian_period": 20,
        "volume_sma_period": 20,
        "volume_multiplier": 1.5,
        "exit_low_period": 10,
        "trail_atr": 2.0,
        "warmup_bars": 80,
        "product": "intraday",
    }
    plot_overlays = [
        "ema_regime",
        "donchian_high",
        "donchian_low",
        "stop_level",
    ]
    plot_subcharts = ["adx", "realized_vol", "regime"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0, "stop": float("nan"), "extreme": float("nan")}

    def on_start(self) -> None:
        self._st = {"pos": 0, "stop": float("nan"), "extreme": float("nan")}

    def _allows_short(self) -> bool:
        return str(self.params.get("product", "intraday")).lower() != "investment"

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

        donchian = max(1, int(self.params["donchian_period"]))
        exit_period = max(1, int(self.params["exit_low_period"]))
        vol_period = max(1, int(self.params["volume_sma_period"]))
        high_s = pd.Series(high)
        low_s = pd.Series(low)
        donchian_high = (
            high_s.rolling(donchian, min_periods=donchian)
            .max()
            .shift(1)
            .to_numpy(dtype=float)
        )
        donchian_low = (
            low_s.rolling(donchian, min_periods=donchian)
            .min()
            .shift(1)
            .to_numpy(dtype=float)
        )
        exit_low = (
            low_s.rolling(exit_period, min_periods=exit_period)
            .min()
            .shift(1)
            .to_numpy(dtype=float)
        )
        exit_high = (
            high_s.rolling(exit_period, min_periods=exit_period)
            .max()
            .shift(1)
            .to_numpy(dtype=float)
        )
        volume_sma = (
            pd.Series(volume)
            .rolling(vol_period, min_periods=vol_period)
            .mean()
            .to_numpy(dtype=float)
        )
        atr = self._atr(high, low, close, int(self.params["atr_period"]))
        day = ts.dt.strftime("%Y-%m-%d").to_numpy()

        return {
            "ema_regime": regime_ind["ema_regime"],
            "adx": regime_ind["adx"],
            "realized_vol": regime_ind["realized_vol"],
            "regime": regime_ind["regime"],
            "donchian_high": donchian_high,
            "donchian_low": donchian_low,
            "exit_low": exit_low,
            "exit_high": exit_high,
            "volume_sma": volume_sma,
            "atr": atr,
            "days": day,
        }

    # -- shared decision state machine --------------------------------------
    def _next_signal(
        self,
        st: dict[str, float | int],
        *,
        close: float,
        high: float,
        low: float,
        volume: float,
        volume_sma: float,
        atr: float,
        donchian_high: float,
        donchian_low: float,
        exit_low: float,
        exit_high: float,
        regime: float,
    ) -> Signal:
        if not (
            np.isfinite(close)
            and np.isfinite(high)
            and np.isfinite(low)
            and np.isfinite(volume_sma)
            and volume_sma > 0.0
            and np.isfinite(atr)
            and atr > 0.0
            and np.isfinite(donchian_high)
            and np.isfinite(donchian_low)
            and np.isfinite(exit_low)
            and np.isfinite(exit_high)
            and np.isfinite(regime)
        ):
            return Signal.HOLD

        allow_short = self._allows_short()
        trail_atr = float(self.params["trail_atr"])
        vol_ok = volume >= float(self.params["volume_multiplier"]) * volume_sma
        long_setup = (
            regime == self.TREND_UP and close > donchian_high and vol_ok
        )
        short_setup = (
            regime == self.TREND_DOWN and close < donchian_low and vol_ok
        )

        pos = int(st["pos"])
        stop = float(st["stop"])
        extreme = float(st["extreme"])

        if pos == 1:
            extreme = max(extreme, high)
            stop = max(stop, extreme - trail_atr * atr)
            st["extreme"] = extreme
            st["stop"] = stop
            if close <= stop or close < exit_low:
                if allow_short:
                    st["pos"] = -1
                    st["stop"] = close + trail_atr * atr
                    st["extreme"] = close
                else:
                    st["pos"] = 0
                    st["stop"] = float("nan")
                    st["extreme"] = float("nan")
                return Signal.SELL
            if allow_short and short_setup:
                st["pos"] = -1
                st["stop"] = close + trail_atr * atr
                st["extreme"] = close
                return Signal.SELL
            return Signal.HOLD

        if pos == -1:
            extreme = min(extreme, low)
            stop = min(stop, extreme + trail_atr * atr)
            st["extreme"] = extreme
            st["stop"] = stop
            if close >= stop or close > exit_high:
                st["pos"] = 1
                st["stop"] = close - trail_atr * atr
                st["extreme"] = close
                return Signal.BUY
            if long_setup:
                st["pos"] = 1
                st["stop"] = close - trail_atr * atr
                st["extreme"] = close
                return Signal.BUY
            return Signal.HOLD

        if long_setup:
            st["pos"] = 1
            st["stop"] = close - trail_atr * atr
            st["extreme"] = close
            return Signal.BUY
        if allow_short and short_setup:
            st["pos"] = -1
            st["stop"] = close + trail_atr * atr
            st["extreme"] = close
            return Signal.SELL
        return Signal.HOLD

    # -- vectorized path (default engine, indicators) -----------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._indicators(out)
        n = len(out)
        close = out["close"].to_numpy(dtype=float)
        high = out["high"].to_numpy(dtype=float)
        low = out["low"].to_numpy(dtype=float)
        volume = out["volume"].to_numpy(dtype=float)
        signal = np.zeros(n, dtype=np.int64)
        stop_level = np.full(n, np.nan, dtype=float)
        warmup = int(self.warmup_bars)
        allow_short = self._allows_short()
        state: dict[str, float | int] = {
            "pos": 0,
            "stop": float("nan"),
            "extreme": float("nan"),
        }
        for i in range(max(warmup, 1), n):
            if allow_short and ind["days"][i] != ind["days"][i - 1]:
                state = {"pos": 0, "stop": float("nan"), "extreme": float("nan")}
            sig = self._next_signal(
                state,
                close=float(close[i]),
                high=float(high[i]),
                low=float(low[i]),
                volume=float(volume[i]),
                volume_sma=float(ind["volume_sma"][i]),
                atr=float(ind["atr"][i]),
                donchian_high=float(ind["donchian_high"][i]),
                donchian_low=float(ind["donchian_low"][i]),
                exit_low=float(ind["exit_low"][i]),
                exit_high=float(ind["exit_high"][i]),
                regime=float(ind["regime"][i]),
            )
            signal[i] = int(sig)
            if int(state["pos"]) != 0:
                stop_level[i] = float(state["stop"])

        out["signal"] = pd.Series(signal, index=out.index, dtype="int64")
        out["ema_regime"] = ind["ema_regime"]
        out["adx"] = ind["adx"]
        out["realized_vol"] = ind["realized_vol"]
        out["regime"] = ind["regime"]
        out["donchian_high"] = ind["donchian_high"]
        out["donchian_low"] = ind["donchian_low"]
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
        if self._allows_short() and ind["days"][i] != ind["days"][i - 1]:
            self._st = {
                "pos": 0,
                "stop": float("nan"),
                "extreme": float("nan"),
            }
        close = combined["close"].to_numpy(dtype=float)
        high = combined["high"].to_numpy(dtype=float)
        low = combined["low"].to_numpy(dtype=float)
        volume = combined["volume"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            close=float(close[i]),
            high=float(high[i]),
            low=float(low[i]),
            volume=float(volume[i]),
            volume_sma=float(ind["volume_sma"][i]),
            atr=float(ind["atr"][i]),
            donchian_high=float(ind["donchian_high"][i]),
            donchian_low=float(ind["donchian_low"][i]),
            exit_low=float(ind["exit_low"][i]),
            exit_high=float(ind["exit_high"][i]),
            regime=float(ind["regime"][i]),
        )
