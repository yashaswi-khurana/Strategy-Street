"""Confidence-provider boundary for execution-layer position sizing (SS-047).

Strategies keep their ``{-1, 0, 1}`` contract. A confidence provider is an
*execution-layer* input: it receives the closed signal bar (and, in the
event-driven engine, the point-in-time history) and returns a calibrated
probability in ``[0, 1]`` or ``None``.
"""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime
from typing import Any, Callable, Mapping, Protocol

import numpy as np
import pandas as pd


@dataclass(frozen=True, slots=True)
class ConfidenceContext:
    """Information available when the signal bar closes (no future bars)."""

    bar_index: int
    timestamp: datetime
    bar: Mapping[str, Any]
    history: pd.DataFrame | None = None


class ConfidenceProvider(Protocol):
    """Supplies a calibrated probability for the closed signal bar."""

    def confidence(self, context: ConfidenceContext) -> float | None:
        ...


@dataclass(frozen=True, slots=True)
class StaticConfidenceProvider:
    """Constant confidence, useful for tests and deterministic scenarios."""

    value: float

    def __post_init__(self) -> None:
        if not 0.0 <= float(self.value) <= 1.0:
            raise ValueError("confidence must be in [0, 1]")

    def confidence(self, context: ConfidenceContext) -> float:
        return float(self.value)


@dataclass(frozen=True, slots=True)
class CallableConfidenceProvider:
    """Adapter for a function or a model's ``predict_confidence`` callable."""

    fn: Callable[[ConfidenceContext], float | None]

    def confidence(self, context: ConfidenceContext) -> float | None:
        return self.fn(context)


@dataclass(frozen=True, slots=True)
class SeriesConfidenceProvider:
    """Look up confidence by timestamp (preferred) or bar index."""

    values: pd.Series

    def confidence(self, context: ConfidenceContext) -> float | None:
        key = pd.Timestamp(context.timestamp)
        if key in self.values.index:
            return float(self.values.loc[key])
        if context.bar_index in self.values.index:
            return float(self.values.loc[context.bar_index])
        return None


@dataclass(frozen=True, slots=True)
class ModelConfidenceProvider:
    """Model-backed provider for an SS-046 ``predict_confidence`` object.

    ``feature_fn`` builds the model feature mapping from the context. When
    omitted, the signal-bar mapping itself is passed through, which only works
    if the bar already contains the model's feature columns.
    """

    model: Any
    feature_fn: Callable[[ConfidenceContext], Mapping[str, Any]] | None = None

    def confidence(self, context: ConfidenceContext) -> float | None:
        features = (
            self.feature_fn(context)
            if self.feature_fn is not None
            else dict(context.bar)
        )
        prediction = np.asarray(
            self.model.predict_confidence(features), dtype=np.float64
        ).reshape(-1)
        if prediction.size == 0:
            return None
        return float(prediction[0])
