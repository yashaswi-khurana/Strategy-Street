"""9/21 EMA "Trade Hunter" pullback strategy with intraday quality gates.

Port of the Pine v6 indicator "9/21 EMA Strategy by Trade Hunter" plus the
requested intraday confirmation layers. Signals are causal: computed on the
closed bar and executed at the next bar's open by the backtest engine.

Core mechanics (faithful to the Pine script):
  * EMA(9)/EMA(21) cross arms a pullback setup, rate-limited by
    ``min_bars_between_signals`` bars between crosses.
  * Swing-extreme level: from the cross bar onward the running HIGH (bull) or
    LOW (bear) is tracked; the first bar that fails to make a new extreme
    locks that extreme as the pullback line. The line is triggerable from the
    next bar until frozen by a close beyond it.
  * Setup dies after ``max_candles_pullback`` counter-direction candles, or
    if no pullback locks within ``max_after_cross`` bars. An opposite cross
    deletes pending lines older than ``inval_grace`` bars. Untouched lines are
    deleted after ``delete_untouched_after`` bars.
  * Chop / range filter: rejection pivots clustered within an ATR tolerance;
    a structural range needs valid low-side and high-side clusters within
    ``rf_max_range`` * ATR and ADX <= threshold, OR too many EMA crosses in
    the chop window. Range mode is "Require zone break" by default (entry
    close must clear the true range boundary + ATR buffer) with fail-safe
    blocking when an active range has no computable boundary.
  * Order blocks are scanned on ``ob_tf`` (causally from completed higher
    timeframe bars): displacement body > ``ob_disp_atr`` * ATR(14) that also
    breaks the prior 20-bar swing, anchored to the most recent opposite candle.
  * Liquidity zones cluster confirmed swing pivots within
    ``liq_tol_atr`` * ATR(14).

Added intraday gates (all must align for an entry):
  * Intraday bias: close above (below) session VWAP for longs (shorts).
  * Location / origin: the cross happened after price swept the opposing
    liquidity zone (green for longs, red for shorts) or tapped an unmitigated
    order block in the trade direction within ``origin_lookback`` bars.
  * Pullback quality: pullback came within ``pullback_ema_tol_atr`` * ATR of
    the 9 EMA and never broke the cross bar's swing low / high.
  * Trigger quality: strong body close with minimal adverse wick, volume >=
    ``min_volume_ratio`` x 20-bar volume SMA, and close not overextended from
    the 21 EMA by more than ``max_extension_atr`` * ATR(14).
  * Runway: nearest opposing liquidity zone or unmitigated order block above
    (below) the entry close is at least ``min_runway_r`` R away, where
    1R = distance from entry close to the cross bar's swing extreme; entries
    directly into an opposing zone/block are refused.

Defaults are tuned for 5m intraday: ``ob_tf=15m``, ``inval_grace=10``,
``stop_extend=20``, ``max_candles_pullback=5``. Stops and targets are armed by
the backtest engine from the run's Risk : Reward setting, not by this strategy.
Overlays: ema_fast, ema_slow, vwap, pb_level, range_top, range_bottom.
Subcharts: atr, adx, volume_ratio, range_active.
"""
from __future__ import annotations

import numpy as np
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    _NA_TS = int(np.iinfo(np.int64).min)
    _TF_RULES: dict[str, tuple[str, float]] = {
        "1m": ("1min", 60.0),
        "3m": ("3min", 180.0),
        "5m": ("5min", 300.0),
        "10m": ("10min", 600.0),
        "15m": ("15min", 900.0),
        "30m": ("30min", 1800.0),
        "1h": ("1h", 3600.0),
        "3h": ("3h", 10800.0),
        "1D": ("1D", 86400.0),
    }

    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "atr_period": 14,
        "min_bars_between_signals": 10,
        "max_after_cross": 100,
        "inval_grace": 10,
        "max_candles_pullback": 5,
        "stop_extend": 20,
        "delete_untouched_after": 500,
        "delete_on_touch": False,
        # Liquidity zones
        "show_liquidity": True,
        "liq_pivot_len": 5,
        "liq_tol_atr": 0.25,
        "max_liq": 20,
        # Order blocks
        "show_ob": True,
        "ob_tf": "15m",
        "max_ob": 15,
        "ob_disp_atr": 1.5,
        "ob_lookback": 20,
        "hide_mitigated": False,
        # Chop / range filter
        "rf_enable": True,
        "rf_piv_len": 5,
        "rf_tol_atr": 0.35,
        "rf_min_touch": 2,
        "rf_max_range": 4.0,
        "rf_adx_len": 14,
        "rf_adx_thr": 20.0,
        "rf_chop_win": 30,
        "rf_max_cross": 3,
        "rf_mode": "Require zone break",
        "rf_buf_atr": 0.10,
        "range_lookback": 50,
        "range_fail_safe": True,
        # Added intraday quality gates
        "volume_sma_period": 20,
        "min_volume_ratio": 1.3,
        "min_body_ratio": 0.5,
        "max_wick_ratio": 0.25,
        "max_extension_atr": 1.5,
        "vwap_required": True,
        "require_origin": True,
        "origin_lookback": 5,
        "require_ema_pullback": True,
        "pullback_ema_tol_atr": 0.25,
        "require_extreme_hold": True,
        "require_runway": True,
        "min_runway_r": 1.5,
        "warmup_bars": 120,
        "product": "intraday",
    }
    plot_overlays = [
        "ema_fast",
        "ema_slow",
        "vwap",
        "pb_level",
        "range_top",
        "range_bottom",
    ]
    plot_subcharts = ["atr", "adx", "volume_ratio", "range_active"]

    def __init__(self, **overrides: object) -> None:
        super().__init__(**overrides)
        self._state: dict[str, object] | None = None
        self._last_ts_ns: int | None = None

    def on_start(self) -> None:
        self._state = None
        self._last_ts_ns = None

    def _allows_short(self) -> bool:
        return str(self.params.get("product", "intraday")).lower() != "investment"

    # ------------------------------------------------------------------
    # Causal indicators
    # ------------------------------------------------------------------
    @staticmethod
    def _atr(
        high: np.ndarray, low: np.ndarray, close: np.ndarray, period: int
    ) -> np.ndarray:
        n = len(close)
        if n == 0:
            return np.array([], dtype=float)
        prev_close = np.empty(n, dtype=float)
        prev_close[0] = close[0]
        prev_close[1:] = close[0 : n - 1]
        tr = np.maximum.reduce(
            [high - low, np.abs(high - prev_close), np.abs(low - prev_close)]
        )
        period = max(1, int(period))
        return (
            pd.Series(tr)
            .ewm(alpha=1.0 / period, adjust=False, min_periods=period)
            .mean()
            .to_numpy(dtype=float)
        )

    @staticmethod
    def _adx(
        high: np.ndarray, low: np.ndarray, close: np.ndarray, period: int
    ) -> np.ndarray:
        n = len(close)
        if n == 0:
            return np.array([], dtype=float)
        period = max(1, int(period))
        high_s = pd.Series(high)
        low_s = pd.Series(low)
        close_s = pd.Series(close)
        prev_close = close_s.shift(1)
        tr = pd.concat(
            [high_s - low_s, (high_s - prev_close).abs(), (low_s - prev_close).abs()],
            axis=1,
        ).max(axis=1)
        up_move = high_s.diff()
        down_move = -low_s.diff()
        plus_dm = np.where((up_move > down_move) & (up_move > 0), up_move, 0.0)
        minus_dm = np.where((down_move > up_move) & (down_move > 0), down_move, 0.0)
        alpha = 1.0 / period
        smooth_tr = tr.ewm(alpha=alpha, adjust=False, min_periods=period).mean()
        plus_di = (
            100.0
            * pd.Series(plus_dm)
            .ewm(alpha=alpha, adjust=False, min_periods=period)
            .mean()
            / smooth_tr
        )
        minus_di = (
            100.0
            * pd.Series(minus_dm)
            .ewm(alpha=alpha, adjust=False, min_periods=period)
            .mean()
            / smooth_tr
        )
        denom = (plus_di + minus_di).replace(0.0, np.nan)
        dx = 100.0 * (plus_di - minus_di).abs() / denom
        adx = dx.ewm(alpha=alpha, adjust=False, min_periods=period).mean()
        return adx.to_numpy(dtype=float)

    @staticmethod
    def _pivots(
        high: np.ndarray, low: np.ndarray, left: int, right: int
    ) -> tuple[np.ndarray, np.ndarray]:
        n = len(high)
        ph = np.full(n, np.nan, dtype=float)
        pl = np.full(n, np.nan, dtype=float)
        left = max(1, int(left))
        right = max(1, int(right))
        for j in range(left, n - right):
            i = j + right
            if high[j] == np.max(high[j - left : j + right + 1]):
                ph[i] = high[j]
            if low[j] == np.min(low[j - left : j + right + 1]):
                pl[i] = low[j]
        return ph, pl

    @staticmethod
    def _base_step_seconds(ts: pd.Series) -> float:
        diffs = ts.diff().dt.total_seconds()
        positive = diffs[diffs > 0]
        if positive.empty:
            return 0.0
        return float(positive.median())

    def _vwap(
        self,
        ts: pd.Series,
        high: np.ndarray,
        low: np.ndarray,
        close: np.ndarray,
        volume: np.ndarray,
    ) -> np.ndarray:
        day = pd.Series(ts.dt.strftime("%Y-%m-%d").to_numpy())
        typical = (high + low + close) / 3.0
        vol_s = pd.Series(volume)
        cum_vol = vol_s.groupby(day).cumsum().to_numpy(dtype=float)
        cum_val = (
            pd.Series(typical * volume).groupby(day).cumsum().to_numpy(dtype=float)
        )
        return np.where(
            cum_vol > 0.0,
            cum_val / np.where(cum_vol > 0.0, cum_vol, 1.0),
            np.nan,
        )

    def _ob_scan_arrays(
        self,
        o: np.ndarray,
        h: np.ndarray,
        low: np.ndarray,
        c: np.ndarray,
        ts_ns: np.ndarray,
    ) -> dict[str, np.ndarray]:
        n = len(c)
        atr = self._atr(h, low, c, int(self.params["atr_period"]))
        body = np.abs(c - o)
        mult = float(self.params["ob_disp_atr"])
        threshold = atr * mult
        dirs = np.where(
            (c > o) & (body > threshold),
            1,
            np.where((c < o) & (body > threshold), -1, 0),
        )
        lookback = max(1, int(self.params["ob_lookback"]))
        prior_high = (
            pd.Series(h)
            .rolling(lookback, min_periods=lookback)
            .max()
            .shift(1)
            .to_numpy(dtype=float)
        )
        prior_low = (
            pd.Series(low)
            .rolling(lookback, min_periods=lookback)
            .min()
            .shift(1)
            .to_numpy(dtype=float)
        )
        out_dir = np.zeros(n, dtype=np.int64)
        out_top = np.full(n, np.nan, dtype=float)
        out_bot = np.full(n, np.nan, dtype=float)
        out_time = np.full(n, self._NA_TS, dtype=np.int64)
        for i in range(n):
            d = int(dirs[i])
            if d == 0:
                continue
            if d == 1:
                if not np.isfinite(prior_high[i]) or not c[i] > prior_high[i]:
                    continue
            else:
                if not np.isfinite(prior_low[i]) or not c[i] < prior_low[i]:
                    continue
            idx = -1
            for back in range(1, min(lookback, i) + 1):
                k = i - back
                is_opp = c[k] < o[k] if d == 1 else c[k] > o[k]
                if is_opp:
                    idx = k
                    break
            if idx >= 0:
                out_dir[i] = d
                out_top[i] = h[idx]
                out_bot[i] = low[idx]
                out_time[i] = ts_ns[idx]
        return {
            "dir": out_dir,
            "top": out_top,
            "bot": out_bot,
            "time": out_time,
        }

    def _ob_signals(
        self,
        o: np.ndarray,
        h: np.ndarray,
        low: np.ndarray,
        c: np.ndarray,
        volume: np.ndarray,
        ts: pd.Series,
        ts_ns: np.ndarray,
    ) -> dict[str, np.ndarray]:
        base_step = self._base_step_seconds(ts)
        step = base_step if base_step > 0.0 else 60.0
        rule_info = self._TF_RULES.get(str(self.params["ob_tf"]).strip())
        ts_idx = pd.DatetimeIndex(ts)
        if rule_info is None or base_step >= float(rule_info[1]):
            scan = self._ob_scan_arrays(o, h, low, c, ts_ns)
            right = pd.DataFrame(
                {
                    "completed": ts_idx + pd.to_timedelta(step, unit="s"),
                    "dir": scan["dir"],
                    "top": scan["top"],
                    "bot": scan["bot"],
                    "ob_time": pd.Series(scan["time"]).astype("datetime64[ns]"),
                }
            )
        else:
            rule, duration = rule_info
            work = pd.DataFrame(
                {
                    "open": o,
                    "high": h,
                    "low": low,
                    "close": c,
                    "volume": volume,
                },
                index=ts_idx,
            )
            htf = (
                work.resample(rule)
                .agg(
                    {
                        "open": "first",
                        "high": "max",
                        "low": "min",
                        "close": "last",
                        "volume": "sum",
                    }
                )
                .dropna(subset=["close"])
            )
            hts = htf.index
            hts_ns = hts.tz_convert("UTC").astype("int64").to_numpy()
            scan = self._ob_scan_arrays(
                htf["open"].to_numpy(dtype=float),
                htf["high"].to_numpy(dtype=float),
                htf["low"].to_numpy(dtype=float),
                htf["close"].to_numpy(dtype=float),
                hts_ns,
            )
            right = pd.DataFrame(
                {
                    "completed": hts + pd.to_timedelta(duration, unit="s"),
                    "dir": scan["dir"],
                    "top": scan["top"],
                    "bot": scan["bot"],
                    "ob_time": pd.Series(scan["time"]).astype("datetime64[ns]"),
                }
            )
        left = pd.DataFrame({"t": ts_idx + pd.to_timedelta(step, unit="s")})
        merged = pd.merge_asof(
            left,
            right.sort_values("completed"),
            left_on="t",
            right_on="completed",
            direction="backward",
        )
        shifted_time = pd.Series(merged["ob_time"]).shift(1)
        time_ns = (
            shifted_time.astype("datetime64[ns]")
            .to_numpy()
            .astype("int64")
        )
        return {
            "dir": pd.Series(merged["dir"].to_numpy(dtype=float))
            .shift(1)
            .to_numpy(dtype=float),
            "top": pd.Series(merged["top"].to_numpy(dtype=float))
            .shift(1)
            .to_numpy(dtype=float),
            "bot": pd.Series(merged["bot"].to_numpy(dtype=float))
            .shift(1)
            .to_numpy(dtype=float),
            "time": time_ns,
        }

    def _compute_arrays(self, df: pd.DataFrame) -> dict[str, object]:
        ts = pd.to_datetime(df["bucket_time"])
        if ts.dt.tz is not None:
            ts = ts.dt.tz_convert("Asia/Kolkata")
            ts_ns = (
                ts.dt.tz_convert("UTC")
                .astype("int64")
                .to_numpy(dtype=np.int64)
            )
        else:
            ts_ns = (
                ts.dt.tz_localize("UTC").astype("int64").to_numpy(dtype=np.int64)
            )
        o = df["open"].to_numpy(dtype=float)
        h = df["high"].to_numpy(dtype=float)
        low = df["low"].to_numpy(dtype=float)
        c = df["close"].to_numpy(dtype=float)
        v = df["volume"].to_numpy(dtype=float)
        n = len(c)

        ema_fast = (
            pd.Series(c)
            .ewm(span=max(1, int(self.params["ema_fast"])), adjust=False)
            .mean()
            .to_numpy(dtype=float)
        )
        ema_slow = (
            pd.Series(c)
            .ewm(span=max(1, int(self.params["ema_slow"])), adjust=False)
            .mean()
            .to_numpy(dtype=float)
        )
        atr = self._atr(h, low, c, int(self.params["atr_period"]))
        adx = self._adx(h, low, c, int(self.params["rf_adx_len"]))
        vol_period = max(1, int(self.params["volume_sma_period"]))
        vol_sma = (
            pd.Series(v)
            .rolling(vol_period, min_periods=vol_period)
            .mean()
            .to_numpy(dtype=float)
        )
        vwap = self._vwap(ts, h, low, c, v)
        ph_liq, pl_liq = self._pivots(
            h, low, int(self.params["liq_pivot_len"]), int(self.params["liq_pivot_len"])
        )
        ph_rf, pl_rf = self._pivots(
            h, low, int(self.params["rf_piv_len"]), int(self.params["rf_piv_len"])
        )
        range_lb = max(1, int(self.params["range_lookback"]))
        hh_look = (
            pd.Series(h)
            .rolling(range_lb, min_periods=range_lb)
            .max()
            .to_numpy(dtype=float)
        )
        ll_look = (
            pd.Series(low)
            .rolling(range_lb, min_periods=range_lb)
            .min()
            .to_numpy(dtype=float)
        )
        ob = self._ob_signals(o, h, low, c, v, ts, ts_ns)
        day = ts.dt.strftime("%Y-%m-%d").to_numpy()
        if n == 0:
            empty = np.array([], dtype=float)
            return {
                "open": empty,
                "high": empty,
                "low": empty,
                "close": empty,
                "volume": empty,
                "ema_fast": empty,
                "ema_slow": empty,
                "atr": empty,
                "adx": empty,
                "vwap": empty,
                "vol_sma": empty,
                "ph_liq": empty,
                "pl_liq": empty,
                "ph_rf": empty,
                "pl_rf": empty,
                "hh_look": empty,
                "ll_look": empty,
                "ob_dir": empty,
                "ob_top": empty,
                "ob_bot": empty,
                "ob_time": np.array([], dtype=np.int64),
                "day": np.array([], dtype=object),
                "ts_ns": np.array([], dtype=np.int64),
            }
        return {
            "open": o,
            "high": h,
            "low": low,
            "close": c,
            "volume": v,
            "ema_fast": ema_fast,
            "ema_slow": ema_slow,
            "atr": atr,
            "adx": adx,
            "vwap": vwap,
            "vol_sma": vol_sma,
            "ph_liq": ph_liq,
            "pl_liq": pl_liq,
            "ph_rf": ph_rf,
            "pl_rf": pl_rf,
            "hh_look": hh_look,
            "ll_look": ll_look,
            "ob_dir": ob["dir"],
            "ob_top": ob["top"],
            "ob_bot": ob["bot"],
            "ob_time": ob["time"],
            "day": day,
            "ts_ns": ts_ns,
        }

    @staticmethod
    def _bar_inputs(ind: dict[str, object], idx: int) -> dict[str, object]:
        prev = idx - 1
        return {
            "open": float(ind["open"][idx]),
            "high": float(ind["high"][idx]),
            "low": float(ind["low"][idx]),
            "close": float(ind["close"][idx]),
            "volume": float(ind["volume"][idx]),
            "ema_fast": float(ind["ema_fast"][idx]),
            "ema_slow": float(ind["ema_slow"][idx]),
            "prev_ema_fast": float(ind["ema_fast"][prev]) if prev >= 0 else np.nan,
            "prev_ema_slow": float(ind["ema_slow"][prev]) if prev >= 0 else np.nan,
            "atr": float(ind["atr"][idx]),
            "adx": float(ind["adx"][idx]),
            "vwap": float(ind["vwap"][idx]),
            "vol_sma": float(ind["vol_sma"][idx]),
            "ph_liq": float(ind["ph_liq"][idx]),
            "pl_liq": float(ind["pl_liq"][idx]),
            "ph_rf": float(ind["ph_rf"][idx]),
            "pl_rf": float(ind["pl_rf"][idx]),
            "hh_look": float(ind["hh_look"][idx]),
            "ll_look": float(ind["ll_look"][idx]),
            "ob_dir": float(ind["ob_dir"][idx]),
            "ob_top": float(ind["ob_top"][idx]),
            "ob_bot": float(ind["ob_bot"][idx]),
            "ob_time": int(ind["ob_time"][idx]),
            "day": str(ind["day"][idx]),
        }

    # ------------------------------------------------------------------
    # Incremental engine state
    # ------------------------------------------------------------------
    @staticmethod
    def _new_state() -> dict[str, object]:
        return {
            "bar_idx": 0,
            "last_sig_bar": None,
            "setup": None,
            "lines": [],
            "rf_clusters": [],
            "liq_clusters": [],
            "obs": [],
            "last_ob_time": None,
            "recent": [],
            "pos": 0,
            "prev_day": None,
            "cross_window": [],
        }

    @staticmethod
    def _add_cluster(
        clusters: list[dict[str, object]],
        px: float,
        side: int,
        born: int,
        tol: float,
        max_count: int,
    ) -> None:
        for cluster in clusters:
            if cluster["side"] == side and abs(float(cluster["level"]) - px) <= tol:
                count = int(cluster["cnt"])
                cluster["level"] = (float(cluster["level"]) * count + px) / (count + 1)
                cluster["cnt"] = count + 1
                return
        clusters.append(
            {"level": px, "tol": tol, "side": side, "cnt": 1, "born": born}
        )
        while len(clusters) > max_count:
            clusters.pop(0)

    def _update_liquidity(
        self, st: dict[str, object], b: dict[str, object]
    ) -> None:
        if not bool(self.params["show_liquidity"]):
            return
        atr = float(b["atr"])
        if not np.isfinite(atr) or atr <= 0.0:
            return
        tol = atr * float(self.params["liq_tol_atr"])
        max_liq = max(1, int(self.params["max_liq"]))
        born = int(st["bar_idx"]) - int(self.params["liq_pivot_len"])
        clusters = st["liq_clusters"]
        if np.isfinite(float(b["ph_liq"])):
            self._add_cluster(
                clusters, float(b["ph_liq"]), 1, born, tol, max_liq
            )
        if np.isfinite(float(b["pl_liq"])):
            self._add_cluster(
                clusters, float(b["pl_liq"]), -1, born, tol, max_liq
            )

    def _update_obs(self, st: dict[str, object], b: dict[str, object]) -> None:
        i = int(st["bar_idx"])
        obs = st["obs"]
        sig_time = int(b["ob_time"])
        if sig_time != self._NA_TS and (
            st["last_ob_time"] is None or sig_time != st["last_ob_time"]
        ):
            st["last_ob_time"] = sig_time
            if bool(self.params["show_ob"]):
                top = float(b["ob_top"])
                bot = float(b["ob_bot"])
                direction = int(b["ob_dir"])
                if (
                    direction in (1, -1)
                    and np.isfinite(top)
                    and np.isfinite(bot)
                    and top >= bot
                ):
                    obs.append(
                        {
                            "top": top,
                            "bot": bot,
                            "dir": direction,
                            "born": i,
                            "mitigated": False,
                        }
                    )
                    max_ob = max(1, int(self.params["max_ob"]))
                    while len(obs) > max_ob:
                        obs.pop(0)
        low = float(b["low"])
        high = float(b["high"])
        hide = bool(self.params["hide_mitigated"])
        kept = []
        for ob in obs:
            if not ob["mitigated"] and i > int(ob["born"]):
                if ob["dir"] == 1:
                    mitigated = low <= float(ob["top"])
                else:
                    mitigated = high >= float(ob["bot"])
                if mitigated:
                    if hide:
                        continue
                    ob["mitigated"] = True
            kept.append(ob)
        st["obs"] = kept

    def _update_range(
        self,
        st: dict[str, object],
        b: dict[str, object],
        cross_event: bool,
    ) -> dict[str, object]:
        p = self.params
        i = int(st["bar_idx"])
        close = float(b["close"])
        atr = float(b["atr"])
        atr_ok = np.isfinite(atr) and atr > 0.0
        clusters = st["rf_clusters"]
        rf_enable = bool(p["rf_enable"])
        if rf_enable and atr_ok:
            tol = atr * float(p["rf_tol_atr"])
            max_clus = 40
            born = i - int(p["rf_piv_len"])
            if np.isfinite(float(b["ph_rf"])):
                self._add_cluster(
                    clusters, float(b["ph_rf"]), 1, born, tol, max_clus
                )
            if np.isfinite(float(b["pl_rf"])):
                self._add_cluster(
                    clusters, float(b["pl_rf"]), -1, born, tol, max_clus
                )
        min_touch = int(p["rf_min_touch"])
        rf_up_bot = np.nan
        rf_lo_top = np.nan
        for cluster in clusters:
            if int(cluster["cnt"]) < min_touch:
                continue
            level = float(cluster["level"])
            tol = float(cluster["tol"])
            if cluster["side"] == 1:
                zb = level - tol
                if zb >= close:
                    rf_up_bot = (
                        zb if not np.isfinite(rf_up_bot) else min(rf_up_bot, zb)
                    )
            else:
                zt = level + tol
                if zt <= close:
                    rf_lo_top = (
                        zt if not np.isfinite(rf_lo_top) else max(rf_lo_top, zt)
                    )
        structural = (
            np.isfinite(rf_up_bot)
            and np.isfinite(rf_lo_top)
            and atr_ok
            and (rf_up_bot - rf_lo_top) <= float(p["rf_max_range"]) * atr
        )
        chop_win = max(1, int(p["rf_chop_win"]))
        window = st["cross_window"]
        window.append(1 if cross_event else 0)
        if len(window) > chop_win:
            window.pop(0)
        chop_by_cross = (
            len(window) >= chop_win and sum(window) >= int(p["rf_max_cross"])
        )
        adx = float(b["adx"])
        range_active = rf_enable and (
            (structural and np.isfinite(adx) and adx <= float(p["rf_adx_thr"]))
            or chop_by_cross
        )
        raw_top = np.nan
        raw_bot = np.nan
        for cluster in clusters:
            if int(cluster["cnt"]) < min_touch:
                continue
            level = float(cluster["level"])
            tol = float(cluster["tol"])
            if cluster["side"] == 1:
                top = level + tol
                raw_top = top if not np.isfinite(raw_top) else max(raw_top, top)
            else:
                bot = level - tol
                raw_bot = bot if not np.isfinite(raw_bot) else min(raw_bot, bot)
        range_top = np.nan
        range_bot = np.nan
        if range_active:
            hh = float(b["hh_look"])
            ll = float(b["ll_look"])
            range_top = raw_top if np.isfinite(raw_top) else hh
            range_bot = raw_bot if np.isfinite(raw_bot) else ll
        buf = atr * float(p["rf_buf_atr"]) if atr_ok else 0.0
        return {
            "active": bool(range_active),
            "top": range_top,
            "bot": range_bot,
            "buf": buf,
        }

    def _origin_ok(
        self, st: dict[str, object], b: dict[str, object], direction: int
    ) -> bool:
        if not bool(self.params["require_origin"]):
            return True
        lookback = max(1, int(self.params["origin_lookback"]))
        high = float(b["high"])
        low = float(b["low"])
        c = float(b["close"])
        recent = list(st["recent"])
        seq = recent + [(high, low, c)]
        start = max(0, len(seq) - lookback)
        window = seq[start:]
        if direction == 1:
            for cluster in st["liq_clusters"]:
                if cluster["side"] != -1:
                    continue
                level = float(cluster["level"])
                tol = float(cluster["tol"])
                for bh, bl, bc in window:
                    if bl <= level - tol and bc >= level - tol:
                        return True
            for ob in st["obs"]:
                if ob["mitigated"] or ob["dir"] != 1:
                    continue
                top = float(ob["top"])
                bot = float(ob["bot"])
                for bh, bl, bc in window:
                    if bl <= top and bh >= bot and bc >= bot:
                        return True
        else:
            for cluster in st["liq_clusters"]:
                if cluster["side"] != 1:
                    continue
                level = float(cluster["level"])
                tol = float(cluster["tol"])
                for bh, bl, bc in window:
                    if bh >= level + tol and bc <= level + tol:
                        return True
            for ob in st["obs"]:
                if ob["mitigated"] or ob["dir"] != -1:
                    continue
                top = float(ob["top"])
                bot = float(ob["bot"])
                for bh, bl, bc in window:
                    if bh >= bot and bl <= top and bc <= top:
                        return True
        return False

    def _update_quality(
        self, target: dict[str, object], b: dict[str, object], direction: int
    ) -> None:
        high = float(b["high"])
        low = float(b["low"])
        ema_fast = float(b["ema_fast"])
        atr = float(b["atr"])
        tol = (
            atr * float(self.params["pullback_ema_tol_atr"])
            if np.isfinite(atr) and atr > 0.0
            else np.nan
        )
        if direction == 1:
            if low < float(target["cross_low"]):
                target["extreme_held"] = False
            if (
                np.isfinite(tol)
                and np.isfinite(ema_fast)
                and low <= ema_fast + tol
            ):
                target["ema_touched"] = True
        else:
            if high > float(target["cross_high"]):
                target["extreme_held"] = False
            if (
                np.isfinite(tol)
                and np.isfinite(ema_fast)
                and high >= ema_fast - tol
            ):
                target["ema_touched"] = True

    def _close_beyond(
        self,
        line: dict[str, object],
        b: dict[str, object],
        range_state: dict[str, object],
    ) -> bool:
        p = self.params
        close = float(b["close"])
        level = float(line["level"])
        direction = int(line["dir"])
        if not range_state["active"]:
            return close > level if direction == 1 else close < level
        if str(p["rf_mode"]).strip().lower() == "block all entries":
            return False
        bound = float(
            range_state["top"] if direction == 1 else range_state["bot"]
        )
        if bool(p["range_fail_safe"]) and not np.isfinite(bound):
            return False
        if direction == 1:
            gate = max(level, bound) if np.isfinite(bound) else level
        else:
            gate = min(level, bound) if np.isfinite(bound) else level
        buf = float(range_state["buf"])
        if not np.isfinite(buf):
            return False
        if direction == 1:
            return close > gate + buf
        return close < gate - buf

    def _runway_ok(
        self, st: dict[str, object], line: dict[str, object], close: float
    ) -> bool:
        direction = int(line["dir"])
        if direction == 1:
            risk = close - float(line["cross_low"])
        else:
            risk = float(line["cross_high"]) - close
        if not np.isfinite(risk) or risk <= 0.0:
            return False
        nearest = np.inf
        inside = False
        for cluster in st["liq_clusters"]:
            level = float(cluster["level"])
            tol = float(cluster["tol"])
            if direction == 1 and cluster["side"] == 1:
                bottom = level - tol
                top = level + tol
                if bottom <= close <= top:
                    inside = True
                elif bottom > close:
                    nearest = min(nearest, bottom - close)
            elif direction == -1 and cluster["side"] == -1:
                bottom = level - tol
                top = level + tol
                if bottom <= close <= top:
                    inside = True
                elif top < close:
                    nearest = min(nearest, close - top)
        for ob in st["obs"]:
            if ob["mitigated"]:
                continue
            top = float(ob["top"])
            bot = float(ob["bot"])
            if direction == 1 and ob["dir"] == -1:
                if bot <= close <= top:
                    inside = True
                elif bot > close:
                    nearest = min(nearest, bot - close)
            elif direction == -1 and ob["dir"] == 1:
                if bot <= close <= top:
                    inside = True
                elif top < close:
                    nearest = min(nearest, close - top)
        if inside:
            return False
        if np.isfinite(nearest):
            return nearest >= float(self.params["min_runway_r"]) * risk
        return True

    def _entry_gates(
        self, st: dict[str, object], line: dict[str, object], b: dict[str, object]
    ) -> bool:
        p = self.params
        direction = int(line["dir"])
        o = float(b["open"])
        high = float(b["high"])
        low = float(b["low"])
        c = float(b["close"])
        if not bool(line["origin_ok"]):
            return False
        if bool(p["require_extreme_hold"]) and not bool(line["extreme_held"]):
            return False
        if bool(p["require_ema_pullback"]) and not bool(line["ema_touched"]):
            return False
        if bool(p["vwap_required"]):
            vwap = float(b["vwap"])
            if not np.isfinite(vwap):
                return False
            if direction == 1 and not c > vwap:
                return False
            if direction == -1 and not c < vwap:
                return False
        vol_sma = float(b["vol_sma"])
        if not np.isfinite(vol_sma) or vol_sma <= 0.0:
            return False
        if float(b["volume"]) < float(p["min_volume_ratio"]) * vol_sma:
            return False
        bar_range = high - low
        if bar_range <= 0.0:
            return False
        min_body = float(p["min_body_ratio"])
        max_wick = float(p["max_wick_ratio"])
        if direction == 1:
            if c <= o or (c - o) / bar_range < min_body:
                return False
            if (high - c) / bar_range > max_wick:
                return False
        else:
            if c >= o or (o - c) / bar_range < min_body:
                return False
            if (c - low) / bar_range > max_wick:
                return False
        atr = float(b["atr"])
        if not np.isfinite(atr) or atr <= 0.0:
            return False
        ema_slow = float(b["ema_slow"])
        if not np.isfinite(ema_slow):
            return False
        extension = c - ema_slow if direction == 1 else ema_slow - c
        if extension >= float(p["max_extension_atr"]) * atr:
            return False
        if bool(p["require_runway"]) and not self._runway_ok(st, line, c):
            return False
        return True

    def _step(
        self, st: dict[str, object], b: dict[str, object]
    ) -> tuple[int, float, float, float, float]:
        p = self.params
        i = int(st["bar_idx"])
        o = float(b["open"])
        high = float(b["high"])
        low = float(b["low"])
        c = float(b["close"])
        fast = float(b["ema_fast"])
        slow = float(b["ema_slow"])
        prev_fast = float(b["prev_ema_fast"])
        prev_slow = float(b["prev_ema_slow"])

        valid_cross = (
            np.isfinite(fast)
            and np.isfinite(slow)
            and np.isfinite(prev_fast)
            and np.isfinite(prev_slow)
        )
        raw_bull = valid_cross and fast > slow and prev_fast <= prev_slow
        raw_bear = valid_cross and fast < slow and prev_fast >= prev_slow
        last_sig = st["last_sig_bar"]
        sig_gate = last_sig is None or (
            i - int(last_sig) >= int(p["min_bars_between_signals"])
        )
        bull_sig = raw_bull and sig_gate
        bear_sig = raw_bear and sig_gate

        self._update_liquidity(st, b)
        self._update_obs(st, b)
        range_state = self._update_range(st, b, bull_sig or bear_sig)

        lines = st["lines"]
        if bull_sig or bear_sig:
            st["last_sig_bar"] = i
            direction = 1 if bull_sig else -1
            st["setup"] = {
                "dir": direction,
                "cross_bar": i,
                "run_ext": high if direction == 1 else low,
                "peak_bar": i,
                "start": None,
                "level": np.nan,
                "count": 0,
                "cross_low": low,
                "cross_high": high,
                "ema_touched": False,
                "extreme_held": True,
                "origin_ok": self._origin_ok(st, b, direction),
            }
            grace = int(p["inval_grace"])
            lines = [
                ln
                for ln in lines
                if not (
                    int(ln["dir"]) != direction
                    and not bool(ln["conf"])
                    and not bool(ln["frozen"])
                    and (i - int(ln["created"])) >= grace
                )
            ]
            st["lines"] = lines

        setup = st["setup"]
        if setup is not None:
            direction = int(setup["dir"])
            if int(setup["cross_bar"]) < i:
                self._update_quality(setup, b, direction)
            since = i - int(setup["cross_bar"])
            is_pb_candle = c < o if direction == 1 else c > o
            if setup["start"] is None:
                if since > 0:
                    new_ext = (
                        high >= float(setup["run_ext"])
                        if direction == 1
                        else low <= float(setup["run_ext"])
                    )
                    if new_ext:
                        setup["run_ext"] = high if direction == 1 else low
                        setup["peak_bar"] = i
                    else:
                        setup["start"] = i
                        setup["level"] = float(setup["run_ext"])
                        setup["count"] = 1
                        lines.append(
                            {
                                "level": float(setup["level"]),
                                "dir": direction,
                                "created": i,
                                "touched": False,
                                "conf": False,
                                "frozen": False,
                                "cross_low": float(setup["cross_low"]),
                                "cross_high": float(setup["cross_high"]),
                                "ema_touched": bool(setup["ema_touched"]),
                                "extreme_held": bool(setup["extreme_held"]),
                                "origin_ok": bool(setup["origin_ok"]),
                            }
                        )
                        if len(lines) > 490:
                            for idx, ln in enumerate(lines):
                                if not bool(ln["frozen"]):
                                    lines.pop(idx)
                                    break
                if (
                    setup["start"] is None
                    and since > int(p["max_after_cross"])
                ):
                    st["setup"] = None
            else:
                if is_pb_candle and int(setup["count"]) < int(
                    p["max_candles_pullback"]
                ):
                    setup["count"] = int(setup["count"]) + 1
                else:
                    st["setup"] = None

        bull_entry = False
        bear_entry = False
        kept: list[dict[str, object]] = []
        for ln in st["lines"]:
            kill = False
            if not bool(ln["frozen"]):
                if i > int(ln["created"]):
                    self._update_quality(ln, b, int(ln["dir"]))
                    if not bool(ln["touched"]):
                        touch_now = (
                            high >= float(ln["level"])
                            if int(ln["dir"]) == 1
                            else low <= float(ln["level"])
                        )
                        if touch_now:
                            ln["touched"] = True
                            if bool(p["delete_on_touch"]):
                                kill = True
                    if not kill and not bool(ln["conf"]):
                        if self._close_beyond(ln, b, range_state) and self._entry_gates(
                            st, ln, b
                        ):
                            ln["conf"] = True
                            ln["frozen"] = True
                            if int(ln["dir"]) == 1:
                                bull_entry = True
                            else:
                                bear_entry = True
                    if (
                        not kill
                        and not bool(ln["frozen"])
                        and not bool(ln["touched"])
                        and (i - int(ln["created"]))
                        > int(p["delete_untouched_after"])
                    ):
                        kill = True
            if not kill:
                kept.append(ln)
        st["lines"] = kept

        signal = 0
        if i >= int(self.warmup_bars):
            allow_short = self._allows_short()
            if (
                allow_short
                and st["prev_day"] is not None
                and str(b["day"]) != str(st["prev_day"])
            ):
                st["pos"] = 0
            pos = int(st["pos"])
            if allow_short:
                if bull_entry and pos != 1:
                    signal = 1
                    st["pos"] = 1
                elif bear_entry and pos != -1:
                    signal = -1
                    st["pos"] = -1
            else:
                if pos == 1:
                    if bear_entry:
                        signal = -1
                        st["pos"] = 0
                elif bull_entry:
                    signal = 1
                    st["pos"] = 1
        st["prev_day"] = str(b["day"])

        st["recent"].append((high, low, c))
        recent_keep = max(1, int(p["origin_lookback"]))
        if len(st["recent"]) > recent_keep:
            recent_start = len(st["recent"]) - recent_keep
            st["recent"] = st["recent"][recent_start:]

        pb_level = (
            float(st["lines"][-1]["level"]) if st["lines"] else np.nan
        )
        range_active = 1.0 if range_state["active"] else 0.0
        st["bar_idx"] = i + 1
        return (
            signal,
            pb_level,
            float(range_state["top"]),
            float(range_state["bot"]),
            range_active,
        )

    # ------------------------------------------------------------------
    # Public strategy contract
    # ------------------------------------------------------------------
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        out = df.copy()
        ind = self._compute_arrays(out)
        n = len(out)
        signals = np.zeros(n, dtype=np.int64)
        pb_levels = np.full(n, np.nan, dtype=float)
        range_tops = np.full(n, np.nan, dtype=float)
        range_bots = np.full(n, np.nan, dtype=float)
        range_active = np.zeros(n, dtype=float)
        state = self._new_state()
        for i in range(n):
            bar = self._bar_inputs(ind, i)
            sig, pb, rt, rb, active = self._step(state, bar)
            signals[i] = sig
            pb_levels[i] = pb
            range_tops[i] = rt
            range_bots[i] = rb
            range_active[i] = active
        out["signal"] = pd.Series(signals, index=out.index, dtype="int64")
        out["ema_fast"] = pd.Series(
            ind["ema_fast"], index=out.index, dtype=float
        )
        out["ema_slow"] = pd.Series(
            ind["ema_slow"], index=out.index, dtype=float
        )
        out["vwap"] = pd.Series(ind["vwap"], index=out.index, dtype=float)
        out["pb_level"] = pd.Series(pb_levels, index=out.index, dtype=float)
        out["range_top"] = pd.Series(range_tops, index=out.index, dtype=float)
        out["range_bottom"] = pd.Series(
            range_bots, index=out.index, dtype=float
        )
        out["atr"] = pd.Series(ind["atr"], index=out.index, dtype=float)
        out["adx"] = pd.Series(ind["adx"], index=out.index, dtype=float)
        vol_sma = ind["vol_sma"]
        out["volume_ratio"] = pd.Series(
            np.where(vol_sma > 0.0, ind["volume"] / vol_sma, np.nan),
            index=out.index,
            dtype=float,
        )
        out["range_active"] = pd.Series(
            range_active, index=out.index, dtype=float
        )
        return out

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        combined = pd.concat(
            [history, current_bar.to_frame().T], ignore_index=True
        )
        if self._state is None:
            self._state = self._new_state()
        if self._last_ts_ns is None:
            work = combined.reset_index(drop=True)
        else:
            keep = max(
                600,
                int(self.warmup_bars) + 60,
                int(self.params["range_lookback"]) + 60,
            )
            work = combined.iloc[max(0, len(combined) - keep) :].reset_index(
                drop=True
            )
        ind = self._compute_arrays(work)
        if self._last_ts_ns is None:
            start_idx = 0
        else:
            mask = np.asarray(ind["ts_ns"], dtype=np.int64) > int(
                self._last_ts_ns
            )
            if not mask.any():
                return Signal.HOLD
            start_idx = int(np.argmax(mask))
        last_signal = 0
        for idx in range(start_idx, len(work)):
            bar = self._bar_inputs(ind, idx)
            sig, _, _, _, _ = self._step(self._state, bar)
            self._last_ts_ns = int(np.asarray(ind["ts_ns"])[idx])
            last_signal = sig
        return Signal(last_signal)
