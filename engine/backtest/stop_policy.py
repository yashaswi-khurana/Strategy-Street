"""Stop-policy interface: fixed, ATR and probabilistic stops (SS-056).

The engine always enforces the user's max-loss budget. A policy returns a stop
distance as a fraction of entry price; the engine only ever tightens that
distance. Gap fills and slippage are handled by the execution simulator, so a
stop is not a guaranteed fill.
"""

from __future__ import annotations

from dataclasses import dataclass
from decimal import Decimal
from typing import Any, Mapping, Protocol

import numpy as np
import pandas as pd

from ml.stop_model import StopRecommendation, StopRiskModel


class StopPolicy(Protocol):
    """Computes a stop distance (fraction of entry price) for one entry."""

    @property
    def name(self) -> str:
        ...

    @property
    def max_loss_pct(self) -> Decimal:
        ...

    def stop_distance(
        self,
        entry_price: Decimal,
        *,
        atr: Decimal | None,
        context: Mapping[str, Any] | None,
        qty: int,
    ) -> Decimal:
        ...


def atr_series(frame: pd.DataFrame, period: int = 14) -> pd.Series:
    """Causal true-range average; warm-up rows are NaN."""
    if period < 1:
        raise ValueError("period must be >= 1")
    high = frame["high"].astype("float64")
    low = frame["low"].astype("float64")
    close = frame["close"].astype("float64")
    previous = close.shift(1)
    true_range = pd.concat(
        [high - low, (high - previous).abs(), (low - previous).abs()],
        axis=1,
    ).max(axis=1)
    return true_range.rolling(period, min_periods=period).mean()


def _clip(distance: Decimal, max_loss_pct: Decimal) -> Decimal:
    if distance <= 0:
        return max_loss_pct
    return min(distance, max_loss_pct)


@dataclass(frozen=True, slots=True)
class FixedPctStop:
    """Fixed percentage stop, clipped to the max-loss budget."""

    pct: Decimal = Decimal("0.01")
    max_loss_pct: Decimal = Decimal("0.05")
    name: str = "fixed"

    def __post_init__(self) -> None:
        if self.pct <= 0 or self.max_loss_pct <= 0:
            raise ValueError("pct and max_loss_pct must be positive")

    def stop_distance(
        self,
        entry_price: Decimal,
        *,
        atr: Decimal | None,
        context: Mapping[str, Any] | None,
        qty: int,
    ) -> Decimal:
        _ = (entry_price, atr, context, qty)
        return _clip(self.pct, self.max_loss_pct)


@dataclass(frozen=True, slots=True)
class ATRStop:
    """ATR-multiple stop, clipped to the max-loss budget."""

    multiple: Decimal = Decimal("2.0")
    max_loss_pct: Decimal = Decimal("0.05")
    name: str = "atr"

    def __post_init__(self) -> None:
        if self.multiple <= 0 or self.max_loss_pct <= 0:
            raise ValueError("multiple and max_loss_pct must be positive")

    def stop_distance(
        self,
        entry_price: Decimal,
        *,
        atr: Decimal | None,
        context: Mapping[str, Any] | None,
        qty: int,
    ) -> Decimal:
        _ = (context, qty)
        if entry_price <= 0 or atr is None or atr <= 0:
            return self.max_loss_pct
        return _clip(self.multiple * atr / entry_price, self.max_loss_pct)


@dataclass(slots=True)
class ProbabilisticStop:
    """Calibrated MAE-quantile stop with an explainable recommendation."""

    model: StopRiskModel
    max_loss_pct: Decimal = Decimal("1")
    name: str = "probabilistic"
    last_recommendation: StopRecommendation | None = None

    def __post_init__(self) -> None:
        self.max_loss_pct = min(
            self.max_loss_pct, self.model.config.max_loss_pct
        )
        if self.max_loss_pct <= 0:
            raise ValueError("max_loss_pct must be positive")

    def stop_distance(
        self,
        entry_price: Decimal,
        *,
        atr: Decimal | None,
        context: Mapping[str, Any] | None,
        qty: int,
    ) -> Decimal:
        _ = atr
        if context is None:
            return self.max_loss_pct
        recommendation = self.model.recommend(entry_price, context, qty=qty)
        self.last_recommendation = recommendation
        return _clip(recommendation.distance_pct, self.max_loss_pct)

    def explain(
        self,
        entry_price: Decimal,
        context: Mapping[str, Any],
        *,
        qty: int = 1,
    ) -> StopRecommendation:
        distance = self.stop_distance(
            entry_price, atr=None, context=context, qty=qty
        )
        recommendation = self.last_recommendation
        if recommendation is None:
            return self.model.recommend(entry_price, context, qty=qty)
        if distance < recommendation.distance_pct:
            return StopRecommendation(
                stop_price=(
                    entry_price * (Decimal("1") - distance)
                ).quantize(Decimal("0.0001")),
                distance_pct=distance,
                probability_stop_hit=recommendation.probability_stop_hit,
                expected_shortfall_pct=recommendation.expected_shortfall_pct,
                max_loss_pct=self.max_loss_pct,
                max_loss_amount=(
                    entry_price * Decimal(qty) * distance
                ).quantize(Decimal("0.01")),
                quantile=recommendation.quantile,
                top_features=recommendation.top_features,
                clipped=True,
            )
        return recommendation


def atr_value(series: pd.Series, index: int) -> Decimal | None:
    """Safe ATR lookup that returns ``None`` during warm-up."""
    if index < 0 or index >= len(series):
        return None
    value = float(series.iloc[index])
    if not np.isfinite(value) or value <= 0:
        return None
    return Decimal(str(value))
