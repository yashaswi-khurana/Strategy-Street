"""Leakage-safe, versioned feature builder for the SS-045 ML dataset.

Every feature emitted at bar ``i`` is a function of bars ``<= i`` only. The
builder deliberately avoids forward shifts, centered rolling windows, and
full-series normalisation so a "future sentinel" mutation of bars ``> i`` can
never change row ``i``.
"""

from __future__ import annotations

from collections.abc import Sequence

import numpy as np
import pandas as pd

from engine.marketcal import Calendar
from sdk import validate_input_frame

FEATURE_VERSION = "1.0.0"

IST_TIMEZONE = "Asia/Kolkata"

# Canonical, stable column order for the parquet artifact and manifest hashes.
FEATURE_COLUMNS: tuple[str, ...] = (
    "ret_1",
    "ret_5",
    "ret_15",
    "log_ret_1",
    "realized_vol_20",
    "realized_vol_60",
    "atr_14",
    "atr_pct",
    "rsi_14",
    "ema_fast",
    "ema_slow",
    "ema_dist_fast",
    "ema_dist_slow",
    "ema_spread",
    "volume_zscore_20",
    "minute_of_day",
    "day_of_week",
    "session_progress",
    "session_bar_index",
    "is_first_bar",
    "trend_up",
    "trend_down",
    "high_vol",
    "range_expansion",
    "rsi_overbought",
    "rsi_oversold",
    "volume_spike",
    "base_signal",
    "base_signal_prev",
    "base_signal_age",
    "base_signal_flip",
)


def _safe_div(numerator: pd.Series, denominator: pd.Series) -> pd.Series:
    """Divide two series, mapping division by zero to NaN (never infinity)."""
    return numerator / denominator.replace(0.0, np.nan)


def _wilder_rsi(close: pd.Series, period: int) -> pd.Series:
    """Wilder RSI using only past/current closes (causal ``ewm``)."""
    delta = close.diff()
    gains = delta.clip(lower=0.0)
    losses = (-delta).clip(lower=0.0)
    avg_gain = gains.ewm(
        alpha=1.0 / period, adjust=False, min_periods=period
    ).mean()
    avg_loss = losses.ewm(
        alpha=1.0 / period, adjust=False, min_periods=period
    ).mean()
    rs = _safe_div(avg_gain, avg_loss)
    rsi = 100.0 - (100.0 / (1.0 + rs))
    # avg_loss == 0 => RSI 100 (or 50 when there is no movement at all).
    rsi = rsi.mask(avg_loss.eq(0.0) & avg_gain.gt(0.0), 100.0)
    rsi = rsi.mask(avg_loss.eq(0.0) & avg_gain.eq(0.0), 50.0)
    return rsi


def _true_range(df: pd.DataFrame) -> pd.Series:
    prev_close = df["close"].shift(1)
    high_low = df["high"] - df["low"]
    high_prev = (df["high"] - prev_close).abs()
    low_prev = (df["low"] - prev_close).abs()
    return pd.concat([high_low, high_prev, low_prev], axis=1).max(axis=1)


def _session_minute_bounds(
    calendar: Calendar, dates: pd.Series
) -> tuple[dict[object, int], dict[object, int]]:
    """Map each IST date to its session open/close minute-of-day."""
    opens: dict[object, int] = {}
    closes: dict[object, int] = {}
    for raw in pd.unique(dates):
        day = raw
        open_t, close_t, ok = calendar.session(day)
        if not ok:
            opens[day] = 0
            closes[day] = 1
            continue
        opens[day] = open_t.hour * 60 + open_t.minute
        closes[day] = close_t.hour * 60 + close_t.minute
    return opens, closes


def _consecutive_age(signal: pd.Series) -> pd.Series:
    """Causal run-length of the current base signal value."""
    run_id = signal.ne(signal.shift(1)).cumsum()
    return signal.groupby(run_id).cumcount().add(1).astype("int64")


class FeatureBuilder:
    """Versioned, causal OHLCV feature builder.

    Parameters are fixed for the current ``FEATURE_VERSION``. Bump the version
    (and add a migration note) before changing any definition, because the
    manifest records the version and the dataset hash depends on the values.
    """

    def __init__(
        self,
        *,
        version: str = FEATURE_VERSION,
        rsi_period: int = 14,
        atr_period: int = 14,
        volume_window: int = 20,
        ema_fast: int = 9,
        ema_slow: int = 21,
        regime_window: int = 60,
    ) -> None:
        if version != FEATURE_VERSION:
            raise ValueError(
                f"Unsupported feature_version {version!r}; "
                f"this build supports {FEATURE_VERSION!r}"
            )
        for name, value in (
            ("rsi_period", rsi_period),
            ("atr_period", atr_period),
            ("volume_window", volume_window),
            ("ema_fast", ema_fast),
            ("ema_slow", ema_slow),
            ("regime_window", regime_window),
        ):
            if value < 1:
                raise ValueError(f"{name} must be >= 1, got {value}")
        if ema_fast >= ema_slow:
            raise ValueError(
                f"ema_fast ({ema_fast}) must be < ema_slow ({ema_slow})"
            )
        self.version = version
        self.rsi_period = rsi_period
        self.atr_period = atr_period
        self.volume_window = volume_window
        self.ema_fast = ema_fast
        self.ema_slow = ema_slow
        self.regime_window = regime_window

    @property
    def columns(self) -> tuple[str, ...]:
        return FEATURE_COLUMNS

    def transform(
        self,
        df: pd.DataFrame,
        *,
        base_signal: pd.Series | np.ndarray | Sequence[int] | None = None,
        calendar: Calendar | None = None,
    ) -> pd.DataFrame:
        """Return ``bucket_time`` plus causal feature columns for ``df``.

        ``df`` must satisfy the SDK OHLCV contract. The returned frame has the
        same row order/length as ``df``; warm-up rows contain NaN and are later
        dropped by :func:`ml.dataset.build_dataset`.
        """
        validate_input_frame(df)
        cal = calendar or Calendar()

        close = df["close"].astype("float64")
        volume = df["volume"].astype("float64")

        out = pd.DataFrame(index=df.index)
        out["bucket_time"] = df["bucket_time"]

        # Returns and realised volatility (close_i / close_{i-k}).
        out["ret_1"] = close.pct_change(1)
        out["ret_5"] = close.pct_change(5)
        out["ret_15"] = close.pct_change(15)
        log_ret = pd.Series(
            np.log(close / close.shift(1)), index=df.index, dtype="float64"
        )
        out["log_ret_1"] = log_ret
        out["realized_vol_20"] = log_ret.rolling(
            20, min_periods=20
        ).std(ddof=0)
        out["realized_vol_60"] = log_ret.rolling(
            60, min_periods=60
        ).std(ddof=0)

        # ATR / RSI.
        tr = _true_range(df)
        atr = tr.rolling(self.atr_period, min_periods=self.atr_period).mean()
        out["atr_14"] = atr
        out["atr_pct"] = _safe_div(atr, close)
        out["rsi_14"] = _wilder_rsi(close, self.rsi_period)

        # EMA distances.
        ema_fast = close.ewm(
            span=self.ema_fast, adjust=False, min_periods=self.ema_fast
        ).mean()
        ema_slow = close.ewm(
            span=self.ema_slow, adjust=False, min_periods=self.ema_slow
        ).mean()
        out["ema_fast"] = ema_fast
        out["ema_slow"] = ema_slow
        out["ema_dist_fast"] = _safe_div(close - ema_fast, ema_fast)
        out["ema_dist_slow"] = _safe_div(close - ema_slow, ema_slow)
        out["ema_spread"] = _safe_div(ema_fast - ema_slow, ema_slow)

        # Volume z-score strictly over the trailing window.
        vol_mean = volume.rolling(
            self.volume_window, min_periods=self.volume_window
        ).mean()
        vol_std = volume.rolling(
            self.volume_window, min_periods=self.volume_window
        ).std(ddof=0)
        out["volume_zscore_20"] = _safe_div(volume - vol_mean, vol_std)

        # Session / time-of-day (uses only the current timestamp).
        ts = pd.to_datetime(df["bucket_time"]).dt.tz_convert(IST_TIMEZONE)
        dates = ts.dt.date
        opens, closes = _session_minute_bounds(cal, dates)
        minute_of_day = (
            ts.dt.hour.astype("float64") * 60.0
            + ts.dt.minute.astype("float64")
            + ts.dt.second.astype("float64") / 60.0
        )
        open_minutes = dates.map(opens).astype("float64")
        close_minutes = dates.map(closes).astype("float64")
        span = (close_minutes - open_minutes).replace(0.0, np.nan)
        out["minute_of_day"] = minute_of_day
        out["day_of_week"] = ts.dt.day_of_week.astype("int8")
        out["session_progress"] = ((minute_of_day - open_minutes) / span).clip(
            0.0, 1.0
        )
        out["session_bar_index"] = (
            ts.groupby(dates).cumcount().astype("int64")
        )
        out["is_first_bar"] = (out["session_bar_index"] == 0).astype("int8")

        # Regime flags: all thresholds are trailing statistics or current values.
        trend_up = (ema_fast > ema_slow) & (close > ema_slow)
        trend_down = (ema_fast < ema_slow) & (close < ema_slow)
        out["trend_up"] = trend_up.astype("int8")
        out["trend_down"] = trend_down.astype("int8")

        vol_median = out["realized_vol_20"].rolling(
            self.regime_window, min_periods=max(5, self.regime_window // 2)
        ).median()
        out["high_vol"] = (
            out["realized_vol_20"] > vol_median
        ).astype("int8")
        atr_median = atr.rolling(
            self.regime_window, min_periods=max(5, self.regime_window // 2)
        ).median()
        out["range_expansion"] = (atr > atr_median).astype("int8")
        out["rsi_overbought"] = (out["rsi_14"] >= 70.0).astype("int8")
        out["rsi_oversold"] = (out["rsi_14"] <= 30.0).astype("int8")
        out["volume_spike"] = (out["volume_zscore_20"] >= 2.0).astype("int8")

        # Base-signal context. If the caller supplies a signal it must already
        # be causal; otherwise derive a transparent EMA-cross base signal.
        if base_signal is None:
            signal = pd.Series(
                np.where(ema_fast > ema_slow, 1, -1),
                index=df.index,
                dtype="int64",
            )
            signal = signal.where(ema_fast.notna() & ema_slow.notna())
        else:
            signal = pd.Series(base_signal, index=df.index)
            if signal.isna().any():
                raise ValueError("base_signal must not contain NaN values")
            if not signal.isin((-1, 0, 1)).all():
                raise ValueError("base_signal values must be in {-1, 0, 1}")
            signal = signal.astype("int64")

        out["base_signal"] = signal.astype("Int64")
        out["base_signal_prev"] = signal.shift(1).astype("Int64")
        out["base_signal_age"] = _consecutive_age(signal.fillna(0).astype("int64"))
        out["base_signal_flip"] = signal.ne(signal.shift(1)).astype("int8")

        # Guarantee the documented, hash-stable column set/order.
        out = out[["bucket_time", *FEATURE_COLUMNS]]
        out.attrs["feature_version"] = self.version
        return out


def build_features(
    df: pd.DataFrame,
    *,
    base_signal: pd.Series | np.ndarray | Sequence[int] | None = None,
    feature_version: str = FEATURE_VERSION,
    calendar: Calendar | None = None,
) -> pd.DataFrame:
    """Build causal features for ``df`` using the requested version."""
    builder = FeatureBuilder(version=feature_version)
    return builder.transform(df, base_signal=base_signal, calendar=calendar)
