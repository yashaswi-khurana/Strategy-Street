"""Live closed-bar evaluation for paper-trading deployments."""

from __future__ import annotations

from typing import Any

import numpy as np
import pandas as pd

from sdk import (
    BaseStrategy,
    Signal,
    StrategyContractError,
    execute_strategy,
    validate_input_frame,
)
from worker.executor import StrategyLoader

_IST = "Asia/Kolkata"
_OHLC = ("open", "high", "low", "close")
_INTS = ("volume", "oi")


def _normalize_signal(raw: Any) -> int:
    if isinstance(raw, bool):
        raise StrategyContractError(f"on_bar() returned bool {raw!r}; expected Signal or int")
    if isinstance(raw, Signal):
        return int(raw)
    if isinstance(raw, (int, np.integer)) and int(raw) in (-1, 0, 1):
        return int(raw)
    raise StrategyContractError(
        f"on_bar() returned invalid signal {raw!r}; expected one of {{-1, 0, 1}}"
    )


def _build_frame(raw_bars: Any) -> pd.DataFrame:
    if not isinstance(raw_bars, list) or not raw_bars:
        raise ValueError("bars are required")
    rows: list[dict[str, Any]] = []
    for bar in raw_bars:
        if not isinstance(bar, dict):
            raise ValueError("each bar must be an object")
        rows.append(
            {
                "bucket_time": bar.get("bucket_time"),
                "open": bar.get("open"),
                "high": bar.get("high"),
                "low": bar.get("low"),
                "close": bar.get("close"),
                "volume": bar.get("volume", 0),
                "oi": bar.get("oi", 0),
            }
        )
    df = pd.DataFrame(rows)
    df["bucket_time"] = pd.to_datetime(
        df["bucket_time"], utc=True, errors="coerce"
    ).dt.tz_convert(_IST)
    for col in _OHLC:
        df[col] = pd.to_numeric(df[col], errors="coerce").astype("float64")
    for col in _INTS:
        df[col] = pd.to_numeric(df[col], errors="coerce").fillna(0).astype("int64")
    df = (
        df.dropna(subset=["bucket_time"])
        .sort_values("bucket_time")
        .drop_duplicates("bucket_time", keep="last")
        .reset_index(drop=True)
    )
    validate_input_frame(df)
    return df


def build_paper_decision(
    payload: dict[str, Any],
    strategy_loader: StrategyLoader,
) -> dict[str, Any]:
    """Evaluate the latest closed bar for one paper deployment."""
    if not isinstance(payload, dict):
        raise ValueError("request body must be a JSON object")
    version_id = str(payload.get("strategy_version_id") or "").strip()
    if not version_id:
        raise ValueError("strategy_version_id is required")
    df = _build_frame(payload.get("bars"))
    strategy = strategy_loader({"strategy_version_id": version_id})

    if type(strategy).on_bar is BaseStrategy.on_bar:
        out = execute_strategy(strategy, df)
        signal = int(out["signal"].iloc[-1])
        return {"signal": signal}

    activated_at = payload.get("activated_at")
    start_ts = None
    if activated_at:
        parsed = pd.to_datetime(activated_at, utc=True, errors="coerce")
        if not pd.isna(parsed):
            start_ts = parsed

    strategy.on_start()
    try:
        signal = 0
        for i in range(len(df)):
            bar_ts = df["bucket_time"].iloc[i]
            if i < len(df) - 1 and start_ts is not None:
                # Bars before activation are warmup context, not live events.
                if bar_ts < start_ts.tz_convert(_IST):
                    continue
            raw = strategy.on_bar(df.iloc[i], df.iloc[:i])
            if i == len(df) - 1:
                signal = _normalize_signal(raw)
    finally:
        strategy.on_stop()
    return {"signal": signal}
