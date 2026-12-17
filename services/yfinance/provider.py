"""yfinance-backed OHLCV provider.

Yahoo's history is delayed and shallow for intraday data; callers (the Go
router) treat this as a best-effort source and fall back to DB/Upstox.
Bars are resampled to the platform's Origin2015IST (2015-01-01 09:15 +05:30)
so the Go API's bucket-alignment validation passes.
"""

from __future__ import annotations

import os
import threading
from datetime import datetime, timedelta, timezone
from typing import Any

import pandas as pd

try:  # optional at import so tests can inject a fake frame
    import yfinance as yf
except ImportError:  # pragma: no cover
    yf = None  # type: ignore[assignment]

IST = timezone(timedelta(hours=5, minutes=30))
ORIGIN = datetime(2015, 1, 1, 9, 15, tzinfo=IST)

# tf -> (native Yahoo interval, resample rule). rule None means passthrough.
_INTERVAL: dict[str, tuple[str, str | None]] = {
    "1m": ("1m", None),
    "3m": ("1m", "3min"),
    "5m": ("5m", None),
    "10m": ("5m", "10min"),
    "15m": ("15m", None),
    # Yahoo labels native 30m bars on :00/:30 (09:00 IST), which fails the
    # platform's Origin2015IST (09:15) alignment; resample from 15m instead.
    "30m": ("15m", "30min"),
    "1h": ("1h", None),
    "3h": ("1h", "3h"),
    "1d": ("1d", None),
    # month-ish buckets are built from daily to match Origin2015IST exactly
    "15d": ("1d", "15d-manual"),
    "1mo": ("1d", "1mo-manual"),
    "6mo": ("1d", "6mo-manual"),
    "1y": ("1d", "1y-manual"),
}

_LOOKBACK_DAYS: dict[str, int] = {
    "1m": 7,
    "3m": 7,
    "5m": 60,
    "10m": 60,
    "15m": 60,
    "30m": 60,
    "1h": 730,
    "3h": 730,
}

_WORKERS = int(os.getenv("YFINANCE_WORKERS", "8"))
_semaphore = threading.Semaphore(max(1, _WORKERS))


class ProviderError(Exception):
    """Maps to a service HTTP status via ``code``."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(message)
        self.code = code
        self.message = message


def yahoo_ticker(symbol: str, exchange: str) -> str:
    suffix = {"NSE": ".NS", "BSE": ".BO"}.get(exchange.upper())
    if suffix is None:
        raise ProviderError("invalid_request", f"unsupported exchange {exchange!r}")
    return f"{symbol.upper()}{suffix}"


def lookback_days(tf: str) -> int | None:
    return _LOOKBACK_DAYS.get(tf)


def _fetch_raw(
    ticker: str, interval: str, start: datetime, end: datetime, adjust: bool
) -> pd.DataFrame:
    if yf is None:  # pragma: no cover - exercised when the dep is missing
        raise ProviderError("upstream_unavailable", "yfinance is not installed")
    with _semaphore:
        try:
            frame = yf.Ticker(ticker).history(
                start=start,
                end=end,
                interval=interval,
                auto_adjust=adjust,
                prepost=False,
                actions=False,
            )
        except Exception as exc:  # Yahoo raises plain exceptions
            msg = str(exc).lower()
            if "429" in msg or "rate" in msg:
                raise ProviderError("upstream_rate_limited", str(exc)) from exc
            raise ProviderError("upstream_unavailable", str(exc)) from exc
    if frame is None or frame.empty:
        return pd.DataFrame()
    return frame


def _to_ist(frame: pd.DataFrame) -> pd.DataFrame:
    idx = pd.DatetimeIndex(frame.index)
    if idx.tz is None:
        idx = idx.tz_localize("UTC")
    frame = frame.copy()
    frame.index = idx.tz_convert("Asia/Kolkata")
    return frame


def _anchor_daily(frame: pd.DataFrame) -> pd.DataFrame:
    # Daily bars open at the NSE session start, matching candles_1d.
    frame = frame.copy()
    frame.index = frame.index.normalize() + pd.Timedelta(hours=9, minutes=15)
    return frame


def _aggregate(frame: pd.DataFrame, keys: Any, starts: list[datetime]) -> pd.DataFrame:
    grouped = frame.groupby(keys)
    out = pd.DataFrame(
        {
            "Open": grouped["Open"].first(),
            "High": grouped["High"].max(),
            "Low": grouped["Low"].min(),
            "Close": grouped["Close"].last(),
            "Volume": grouped["Volume"].sum(),
        }
    )
    out.index = pd.DatetimeIndex(starts)
    return out


def _resample_manual(frame: pd.DataFrame, rule: str) -> pd.DataFrame:
    """Month/year/15-day buckets anchored to ORIGIN.

    shortcut: manual bins only cover daily input; extend if Yahoo adds these
    intervals natively.
    """
    if frame.empty:
        return frame
    idx = frame.index
    if rule == "15d-manual":
        keys = ((idx.normalize() - ORIGIN.normalize()).days // 15).to_numpy()
        starts = [ORIGIN + timedelta(days=int(k) * 15) for k in sorted(set(keys))]
        return _aggregate(frame, keys, starts)

    months = {"1mo-manual": 1, "6mo-manual": 6, "1y-manual": 12}[rule]
    keys = ((idx.year - ORIGIN.year) * 12 + (idx.month - ORIGIN.month)) // months
    keys = keys.to_numpy()
    starts = []
    for k in sorted(set(keys)):
        total = int(k) * months
        year = ORIGIN.year + total // 12
        month = (ORIGIN.month - 1 + total % 12) + 1
        # Month/year buckets align to 00:00 IST (candles.Timeframe.Align).
        starts.append(datetime(year, month, 1, 0, 0, tzinfo=IST))
    return _aggregate(frame, keys, starts)


def _resample_fixed(frame: pd.DataFrame, rule: str) -> pd.DataFrame:
    if frame.empty:
        return frame
    agg = {"Open": "first", "High": "max", "Low": "min", "Close": "last", "Volume": "sum"}
    out = frame.resample(rule, origin=ORIGIN, label="left", closed="left").agg(agg)
    return out.dropna(subset=["Open"])


def _bars(frame: pd.DataFrame, adjust: bool) -> list[dict[str, Any]]:
    bars: list[dict[str, Any]] = []
    for ts, row in frame.iterrows():
        try:
            o, h, l, c = (float(row["Open"]), float(row["High"]), float(row["Low"]), float(row["Close"]))
        except (TypeError, ValueError, KeyError):
            continue
        if not all(pd.notna(v) for v in (o, h, l, c)) or h < l:
            continue
        volume = row.get("Volume", 0)
        bars.append(
            {
                "bucket_time": ts.astimezone(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
                "open": o,
                "high": h,
                "low": l,
                "close": c,
                "volume": int(volume) if pd.notna(volume) else 0,
                "oi": 0,
                "is_adjusted": bool(adjust),
                "is_filled": False,
            }
        )
    return bars


def fetch_candles(
    symbol: str,
    exchange: str,
    tf: str,
    start: datetime,
    end: datetime,
    adjust: bool = True,
) -> dict[str, Any]:
    if tf == "1s":
        raise ProviderError("unsupported_timeframe", "yfinance has no 1s data")
    if tf not in _INTERVAL:
        raise ProviderError("unsupported_timeframe", tf)
    ticker = yahoo_ticker(symbol, exchange)
    interval, rule = _INTERVAL[tf]

    partial = False
    days = lookback_days(tf)
    if days is not None:
        floor = datetime.now(timezone.utc) - timedelta(days=days)
        if start < floor:
            start = floor
            partial = True

    frame = _to_ist(_fetch_raw(ticker, interval, start, end, adjust))
    if frame.empty:
        return {
            "bars": [],
            "source": "yfinance",
            "data_as_of": None,
            "partial": partial,
            "coverage": {"from": None, "to": None, "max_lookback_days": days},
        }

    if tf == "1d":
        frame = _anchor_daily(frame)
    elif rule and rule.endswith("-manual"):
        frame = _resample_manual(frame, rule)
    elif rule:
        frame = _resample_fixed(frame, rule)

    bars = _bars(frame, adjust)
    return {
        "bars": bars,
        "source": "yfinance",
        "data_as_of": bars[-1]["bucket_time"] if bars else None,
        "partial": partial,
        "coverage": {
            "from": bars[0]["bucket_time"] if bars else None,
            "to": bars[-1]["bucket_time"] if bars else None,
            "max_lookback_days": days,
        },
    }
