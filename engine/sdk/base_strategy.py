from __future__ import annotations

from abc import ABC, abstractmethod
from enum import IntEnum
from typing import Any

import pandas as pd

REQUIRED_INPUT_COLUMNS: tuple[str, ...] = (
    "bucket_time",
    "open",
    "high",
    "low",
    "close",
    "volume",
    "oi",
)

IST_TIMEZONE = "Asia/Kolkata"

_WARMUP_PARAM_KEYWORDS: tuple[str, ...] = (
    "period",
    "window",
    "length",
    "lookback",
    "slow",
    "fast",
    "span",
    "bars",
)


class Signal(IntEnum):
    """Typed trading signal emitted by strategies."""

    BUY = 1
    HOLD = 0
    SELL = -1


class StrategyContractError(ValueError):
    """Raised when a strategy input or output violates the SDK contract."""


class BaseStrategy(ABC):
    """Single contract implemented by all user and reference strategies."""

    params: dict[str, Any] = {}
    plot_overlays: list[str] = []
    plot_subcharts: list[str] = []

    def __init__(self, **overrides: Any) -> None:
        self.params: dict[str, Any] = {**self.__class__.params, **overrides}
        self.plot_overlays: list[str] = list(self.__class__.plot_overlays)
        self.plot_subcharts: list[str] = list(self.__class__.plot_subcharts)

    @abstractmethod
    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        """Vectorized signal generation over an OHLCV DataFrame.

        Input ``df`` contains sorted IST-aware ``bucket_time`` and
        ``open, high, low, close, volume, oi`` columns. Must return a DataFrame
        preserving those columns and adding integer ``signal`` in ``{-1, 0, 1}``
        plus any indicator columns listed in ``plot_overlays``/``plot_subcharts``.
        """

    def on_bar(self, current_bar: pd.Series, history: pd.DataFrame) -> Signal:
        """Event-driven bar hook for live/paper execution (SS-019).

        Strategies must opt in explicitly so point-in-time semantics are never
        silently approximated by vectorized lookahead.
        """
        raise NotImplementedError(
            f"{self.__class__.__name__} does not implement on_bar()"
        )

    def on_start(self) -> None:
        """Optional lifecycle hook called before a run begins."""

    def on_stop(self) -> None:
        """Optional lifecycle hook called after a run finishes."""

    @property
    def warmup_bars(self) -> int:
        """Minimum leading bars required before signals stabilize."""
        if "warmup_bars" in self.params:
            val = self.params["warmup_bars"]
            if isinstance(val, bool) or not isinstance(val, int) or val < 0:
                raise StrategyContractError(
                    f"Parameter 'warmup_bars' must be a non-negative int, got {val!r}"
                )
            return val

        max_warmup = 0
        for key, val in self.params.items():
            if isinstance(val, bool) or not isinstance(val, int) or val <= 0:
                continue
            key_lower = key.lower()
            if any(kw in key_lower for kw in _WARMUP_PARAM_KEYWORDS):
                if val > max_warmup:
                    max_warmup = val
        return max_warmup
