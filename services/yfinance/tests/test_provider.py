from __future__ import annotations

from datetime import datetime, timedelta, timezone

import pandas as pd
import pytest

import provider


def _frame(rows: list[tuple[str, float]], base: datetime | None = None) -> pd.DataFrame:
    """rows = [(iso_utc, close)] -> OHLCV frame with a UTC index."""
    index = pd.DatetimeIndex([datetime.fromisoformat(ts.replace("Z", "+00:00")) for ts, _ in rows])
    frame = pd.DataFrame(
        {
            "Open": [v for _, v in rows],
            "High": [v + 1 for _, v in rows],
            "Low": [v - 1 for _, v in rows],
            "Close": [v for _, v in rows],
            "Volume": [100 for _ in rows],
        },
        index=index,
    )
    return frame


def test_ticker_mapping() -> None:
    assert provider.yahoo_ticker("reliance", "NSE") == "RELIANCE.NS"
    assert provider.yahoo_ticker("TCS", "BSE") == "TCS.BO"
    with pytest.raises(provider.ProviderError):
        provider.yahoo_ticker("X", "NYSE")


def test_1s_unsupported() -> None:
    with pytest.raises(provider.ProviderError) as exc:
        provider.fetch_candles("TCS", "NSE", "1s", datetime.now(timezone.utc) - timedelta(days=1), datetime.now(timezone.utc))
    assert exc.value.code == "unsupported_timeframe"


def test_daily_anchored_to_session_open(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _frame([("2026-12-01T00:00:00Z", 100.0)])
    monkeypatch.setattr(provider, "_fetch_raw", lambda *a, **k: frame)
    out = provider.fetch_candles("TCS", "NSE", "1d", datetime(2026, 1, 1, tzinfo=timezone.utc), datetime(2026, 12, 8, tzinfo=timezone.utc))
    assert out["bars"][0]["bucket_time"] == "2026-12-01T03:45:00Z"  # 09:15 IST


def test_5m_passthrough(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _frame([("2026-12-01T03:45:00Z", 100.0), ("2026-12-01T03:50:00Z", 101.0)])
    monkeypatch.setattr(provider, "_fetch_raw", lambda *a, **k: frame)
    out = provider.fetch_candles("TCS", "NSE", "5m", datetime.now(timezone.utc) - timedelta(days=2), datetime.now(timezone.utc))
    assert [b["bucket_time"] for b in out["bars"]] == ["2026-12-01T03:45:00Z", "2026-12-01T03:50:00Z"]


def test_3m_resampled(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _frame(
        [
            ("2026-12-01T03:45:00Z", 100.0),
            ("2026-12-01T03:46:00Z", 102.0),
            ("2026-12-01T03:47:00Z", 101.0),
            ("2026-12-01T03:48:00Z", 103.0),
        ]
    )
    seen: dict[str, str] = {}

    def fake(ticker: str, interval: str, start: datetime, end: datetime, adjust: bool) -> pd.DataFrame:
        seen["interval"] = interval
        return frame

    monkeypatch.setattr(provider, "_fetch_raw", fake)
    out = provider.fetch_candles("TCS", "NSE", "3m", datetime.now(timezone.utc) - timedelta(days=2), datetime.now(timezone.utc))
    assert seen["interval"] == "1m"
    assert [b["bucket_time"] for b in out["bars"]] == ["2026-12-01T03:45:00Z", "2026-12-01T03:48:00Z"]
    assert out["bars"][0]["open"] == 100.0 and out["bars"][0]["close"] == 101.0


def test_10m_resampled(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _frame(
        [
            ("2026-12-01T03:45:00Z", 100.0),
            ("2026-12-01T03:50:00Z", 102.0),
            ("2026-12-01T03:55:00Z", 101.0),
        ]
    )
    monkeypatch.setattr(provider, "_fetch_raw", lambda *a, **k: frame)
    out = provider.fetch_candles("TCS", "NSE", "10m", datetime.now(timezone.utc) - timedelta(days=2), datetime.now(timezone.utc))
    first = out["bars"][0]
    assert first["bucket_time"] == "2026-12-01T03:45:00Z"
    assert first["open"] == 100.0 and first["close"] == 102.0 and first["volume"] == 200


def test_30m_resampled_to_0915_anchor(monkeypatch: pytest.MonkeyPatch) -> None:
    # Yahoo 15m bars 09:15–10:00 IST -> 30m buckets must start 09:15 and 09:45.
    frame = _frame(
        [
            ("2026-12-01T03:45:00Z", 100.0),
            ("2026-12-01T04:00:00Z", 102.0),
            ("2026-12-01T04:15:00Z", 101.0),
            ("2026-12-01T04:30:00Z", 103.0),
        ]
    )
    seen: dict[str, str] = {}

    def fake(ticker: str, interval: str, start: datetime, end: datetime, adjust: bool) -> pd.DataFrame:
        seen["interval"] = interval
        return frame

    monkeypatch.setattr(provider, "_fetch_raw", fake)
    out = provider.fetch_candles("TCS", "NSE", "30m", datetime.now(timezone.utc) - timedelta(days=2), datetime.now(timezone.utc))
    assert seen["interval"] == "15m"
    assert [b["bucket_time"] for b in out["bars"]] == [
        "2026-12-01T03:45:00Z",
        "2026-12-01T04:15:00Z",
    ]
    assert out["bars"][0]["open"] == 100.0
    assert out["bars"][0]["close"] == 102.0
    assert out["bars"][0]["volume"] == 200


def test_monthly_buckets_align_to_ist_midnight(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _frame(
        [
            ("2026-01-02T03:45:00Z", 100.0),
            ("2026-01-05T03:45:00Z", 105.0),
            ("2026-02-02T03:45:00Z", 110.0),
        ]
    )
    monkeypatch.setattr(provider, "_fetch_raw", lambda *a, **k: frame)
    out = provider.fetch_candles("TCS", "NSE", "1mo", datetime(2026, 1, 1, tzinfo=timezone.utc), datetime(2026, 3, 1, tzinfo=timezone.utc))
    # candles.Timeframe.Align anchors months to 00:00 IST (previous day 18:30Z).
    assert [b["bucket_time"] for b in out["bars"]] == [
        "2025-12-31T18:30:00Z",
        "2026-01-31T18:30:00Z",
    ]


def test_1m_clipped_to_lookback(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: dict[str, datetime] = {}

    def fake(ticker: str, interval: str, start: datetime, end: datetime, adjust: bool) -> pd.DataFrame:
        seen["start"] = start
        return pd.DataFrame()

    monkeypatch.setattr(provider, "_fetch_raw", fake)
    start = datetime.now(timezone.utc) - timedelta(days=10)
    out = provider.fetch_candles("TCS", "NSE", "1m", start, datetime.now(timezone.utc))
    assert out["partial"] is True
    assert seen["start"] > start
