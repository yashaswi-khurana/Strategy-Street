"""Regime-filtered intraday strategy — default and bar-by-bar engine compatible.

Regime filter ("traffic controller"), computed on ``regime_tf`` (default 15m,
or the input timeframe when it is already that slow or slower):
  * STRESS (-2): realized 20-bar volatility is above the 85th percentile of
    the last 60 periods -> no new entries (open positions keep their stops and
    are squared off by intraday mode at session close).
  * TREND_UP (+1): ADX(14) > 25 and close is above EMA(50) by at least
    0.25 * ATR(14).
  * TREND_DOWN (-1): ADX(14) > 25 and close is below EMA(50) by at least
    0.25 * ATR(14).
  * RANGE (+2): ADX(14) < 20 and EMA(50) is flat (change over 10 bars is
    within 0.2 * ATR(14)).
  * NEUTRAL (0): transition; no new entries.

Entry rules by regime (signals on closed bars, executed next bar open):
  * TREND_UP: BUY on a close above the prior ``breakout_lookback`` high.
  * TREND_DOWN: SELL on a close below the prior ``breakout_lookback`` low
    (intraday/MIS shorts; disabled in investment mode).
  * RANGE: BUY when RSI(14) <= 30; SELL/short when RSI(14) >= 70.
  * Every entry arms an ``atr_stop`` * ATR(14) stop and is also exited on an
    opposite qualifying setup. In intraday MIS mode an exit emits the opposite
    signal, so the engine flips the position; investment mode exits to flat
    when the trend/range regime ends or the range RSI target is hit.

Signals are causal. Both ``generate_signals`` (vectorized/default engine) and
``on_bar`` (bar-by-bar/paper) share the same regime arrays and state machine.
Overlays: ``ema_regime``, ``stop_level``. Subcharts: ``adx``,
``realized_vol``, ``regime``.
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
        "rsi_period": 14,
        "breakout_lookback": 20,
        "range_oversold": 30.0,
        "range_overbought": 70.0,
        "range_exit": 50.0,
        "atr_stop": 1.5,
        "warmup_bars": 80,
        "product": "intraday",
    }
    plot_overlays = ["ema_regime", "stop_level"]
    plot_subcharts = ["adx", "realized_vol", "regime"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._st = {"pos": 0, "stop": float("nan"), "mode": 0}

    def on_start(self) -> None:
        self._st = {"pos": 0, "stop": float("nan"), "mode": 0}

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

        rsi_period = max(1, int(self.params["rsi_period"]))
        delta = pd.Series(close).diff()
        gain = delta.clip(lower=0.0).ewm(alpha=1.0 / rsi_period, adjust=False).mean()
        loss = (-delta.clip(upper=0.0)).ewm(
            alpha=1.0 / rsi_period, adjust=False
        ).mean()
        rs = gain / loss.replace(0.0, np.nan)
        rsi = (100.0 - (100.0 / (1.0 + rs))).fillna(50.0).to_numpy(dtype=float)

        breakout = max(1, int(self.params["breakout_lookback"]))
        high_s = pd.Series(high)
        low_s = pd.Series(low)
        prev_high = (
            high_s.rolling(breakout, min_periods=breakout)
            .max()
            .shift(1)
            .to_numpy(dtype=float)
        )
        prev_low = (
            low_s.rolling(breakout, min_periods=breakout)
            .min()
            .shift(1)
            .to_numpy(dtype=float)
        )
        atr = self._atr(high, low, close, int(self.params["atr_period"]))
        day = ts.dt.strftime("%Y-%m-%d").to_numpy()

        return {
            "ema_regime": regime_ind["ema_regime"],
            "adx": regime_ind["adx"],
            "realized_vol": regime_ind["realized_vol"],
            "regime": regime_ind["regime"],
            "rsi": rsi,
            "atr": atr,
            "prev_high": prev_high,
            "prev_low": prev_low,
            "days": day,
        }

    # -- shared decision state machine --------------------------------------
    def _next_signal(
        self,
        st: dict[str, float | int],
        *,
        close: float,
        rsi: float,
        atr: float,
        prev_high: float,
        prev_low: float,
        regime: float,
    ) -> Signal:
        if not (
            np.isfinite(close)
            and np.isfinite(rsi)
            and np.isfinite(atr)
            and atr > 0.0
            and np.isfinite(prev_high)
            and np.isfinite(prev_low)
            and np.isfinite(regime)
        ):
            return Signal.HOLD

        allow_short = self._allows_short()
        atr_stop = float(self.params["atr_stop"])
        long_trend = regime == self.TREND_UP and close > prev_high
        short_trend = regime == self.TREND_DOWN and close < prev_low
        long_range = regime == self.RANGE and rsi <= float(
            self.params["range_oversold"]
        )
        short_range = regime == self.RANGE and rsi >= float(
            self.params["range_overbought"]
        )
        long_setup = long_trend or long_range
        short_setup = short_trend or short_range

        pos = int(st["pos"])
        stop = float(st["stop"])
        mode = int(st["mode"])

        if pos == 1:
            if close <= stop:
                if allow_short:
                    st["pos"] = -1
                    st["stop"] = close + atr_stop * atr
                    st["mode"] = 0
                else:
                    st["pos"] = 0
                    st["stop"] = float("nan")
                    st["mode"] = 0
                return Signal.SELL
            if allow_short:
                if short_setup:
                    st["pos"] = -1
                    st["stop"] = close + atr_stop * atr
                    st["mode"] = 0
                    return Signal.SELL
                return Signal.HOLD
            exited = (
                (mode == 1 and regime != self.TREND_UP)
                or (
                    mode == 2
                    and (
                        regime != self.RANGE
                        or rsi >= float(self.params["range_exit"])
                    )
                )
            )
            if exited:
                st["pos"] = 0
                st["stop"] = float("nan")
                st["mode"] = 0
                return Signal.SELL
            return Signal.HOLD

        if pos == -1:
            if close >= stop:
                st["pos"] = 1
                st["stop"] = close - atr_stop * atr
                st["mode"] = 0
                return Signal.BUY
            if long_setup:
                st["pos"] = 1
                st["stop"] = close - atr_stop * atr
                st["mode"] = 0
                return Signal.BUY
            return Signal.HOLD

        if long_setup:
            st["pos"] = 1
            st["stop"] = close - atr_stop * atr
            st["mode"] = 1 if long_trend else 2
            return Signal.BUY
        if allow_short and short_setup:
            st["pos"] = -1
            st["stop"] = close + atr_stop * atr
            st["mode"] = -1 if short_trend else -2
            return Signal.SELL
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
        allow_short = self._allows_short()
        state: dict[str, float | int] = {"pos": 0, "stop": float("nan"), "mode": 0}
        for i in range(max(warmup, 1), n):
            if allow_short and ind["days"][i] != ind["days"][i - 1]:
                state = {"pos": 0, "stop": float("nan"), "mode": 0}
            sig = self._next_signal(
                state,
                close=float(close[i]),
                rsi=float(ind["rsi"][i]),
                atr=float(ind["atr"][i]),
                prev_high=float(ind["prev_high"][i]),
                prev_low=float(ind["prev_low"][i]),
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
            self._st = {"pos": 0, "stop": float("nan"), "mode": 0}
        close = combined["close"].to_numpy(dtype=float)
        return self._next_signal(
            self._st,
            close=float(close[i]),
            rsi=float(ind["rsi"][i]),
            atr=float(ind["atr"][i]),
            prev_high=float(ind["prev_high"][i]),
            prev_low=float(ind["prev_low"][i]),
            regime=float(ind["regime"][i]),
        )
