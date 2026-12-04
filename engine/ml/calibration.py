"""Probability calibration and binary-classification metrics (SS-046).

The confidence shown to a trader must be truthful: a calibrated ``0.70`` should
win about 70% of the time. This module provides the two standard post-hoc
calibrators (isotonic and Platt) plus the metrics used to audit them: Brier
score, log loss, expected calibration error (ECE), a reliability table, AUC,
precision at a threshold, and win-rate/expectancy buckets.

Only the SS-045 label contract is assumed: ``y = 1`` means the trade was
profitable after costs, and ``label_return`` is the per-trade net return.
"""

from __future__ import annotations

import math
from dataclasses import dataclass, field
from typing import Any, Literal, Sequence

import numpy as np
import numpy.typing as npt
from sklearn.isotonic import IsotonicRegression
from sklearn.linear_model import LogisticRegression
from sklearn.metrics import roc_auc_score as _sklearn_roc_auc

CalibrationMethod = Literal["isotonic", "platt"]

_EPS = 1e-6


def _sigmoid(values: npt.NDArray[np.float64]) -> npt.NDArray[np.float64]:
    clipped = np.clip(values, -50.0, 50.0)
    return np.asarray(1.0 / (1.0 + np.exp(-clipped)), dtype=np.float64)


def _logit(probabilities: npt.NDArray[np.float64]) -> npt.NDArray[np.float64]:
    clipped = np.clip(probabilities, _EPS, 1.0 - _EPS)
    return np.asarray(np.log(clipped / (1.0 - clipped)), dtype=np.float64)


def _as_arrays(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
) -> tuple[npt.NDArray[np.int64], npt.NDArray[np.float64]]:
    y = np.asarray(y_true, dtype=np.int64).reshape(-1)
    p = np.asarray(probabilities, dtype=np.float64).reshape(-1)
    if y.shape != p.shape:
        raise ValueError(
            f"y_true and probabilities must have equal length, "
            f"got {y.size} and {p.size}"
        )
    if y.size == 0:
        raise ValueError("y_true and probabilities must not be empty")
    if np.any((p < 0.0) | (p > 1.0) | ~np.isfinite(p)):
        raise ValueError("probabilities must be finite values in [0, 1]")
    if not np.all((y == 0) | (y == 1)):
        raise ValueError("y_true must be binary (0/1)")
    return y, p


@dataclass(slots=True)
class Calibrator:
    """Isotonic or Platt calibrator with a deterministic JSON payload.

    ``method="identity"`` is used when a fold contains a single class; it maps
    every score to the observed base rate instead of raising.
    """

    method: CalibrationMethod | Literal["identity"] = "isotonic"
    _iso_x: npt.NDArray[np.float64] = field(
        default_factory=lambda: np.asarray([], dtype=np.float64)
    )
    _iso_y: npt.NDArray[np.float64] = field(
        default_factory=lambda: np.asarray([], dtype=np.float64)
    )
    _platt_coef: float = 0.0
    _platt_intercept: float = 0.0
    _constant: float = 0.5

    def __post_init__(self) -> None:
        if self.method not in ("isotonic", "platt", "identity"):
            raise ValueError(f"Unsupported calibration method: {self.method!r}")

    def fit(
        self,
        scores: Sequence[float] | npt.NDArray[np.floating[Any]],
        y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    ) -> Calibrator:
        """Fit the calibrator on out-of-fold scores (never in-sample scores)."""
        s = np.clip(np.asarray(scores, dtype=np.float64).reshape(-1), _EPS, 1 - _EPS)
        y = np.asarray(y_true, dtype=np.int64).reshape(-1)
        if s.shape != y.shape:
            raise ValueError("scores and y_true must have equal length")
        if s.size == 0:
            raise ValueError("scores and y_true must not be empty")
        classes = np.unique(y)
        if classes.size < 2:
            self.method = "identity"
            self._constant = float(classes[0]) if classes.size else 0.5
            return self

        if self.method == "isotonic":
            iso = IsotonicRegression(
                out_of_bounds="clip", y_min=0.0, y_max=1.0
            )
            iso.fit(s, y)
            self._iso_x = np.asarray(iso.X_thresholds_, dtype=np.float64)
            self._iso_y = np.asarray(iso.y_thresholds_, dtype=np.float64)
        else:
            platt = LogisticRegression(
                C=1e6, solver="lbfgs", max_iter=1000, random_state=0
            )
            platt.fit(_logit(s).reshape(-1, 1), y)
            self._platt_coef = float(platt.coef_[0, 0])
            self._platt_intercept = float(platt.intercept_[0])
        return self

    def transform(
        self, scores: Sequence[float] | npt.NDArray[np.floating[Any]]
    ) -> npt.NDArray[np.float64]:
        """Map raw scores to calibrated probabilities in ``[0, 1]``."""
        s = np.clip(np.asarray(scores, dtype=np.float64).reshape(-1), _EPS, 1 - _EPS)
        if s.size == 0:
            return np.asarray([], dtype=np.float64)
        if self.method == "identity":
            return np.full(s.shape, self._constant, dtype=np.float64)
        if self.method == "isotonic":
            if self._iso_x.size == 0:
                return np.full(s.shape, self._constant, dtype=np.float64)
            return np.clip(
                np.interp(s, self._iso_x, self._iso_y),
                0.0,
                1.0,
            )
        return _sigmoid(self._platt_coef * _logit(s) + self._platt_intercept)

    def to_payload(self) -> dict[str, Any]:
        return {
            "method": self.method,
            "iso_x": [float(v) for v in self._iso_x],
            "iso_y": [float(v) for v in self._iso_y],
            "platt_coef": self._platt_coef,
            "platt_intercept": self._platt_intercept,
            "constant": self._constant,
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> Calibrator:
        return cls(
            method=payload["method"],
            _iso_x=np.asarray(payload["iso_x"], dtype=np.float64),
            _iso_y=np.asarray(payload["iso_y"], dtype=np.float64),
            _platt_coef=float(payload["platt_coef"]),
            _platt_intercept=float(payload["platt_intercept"]),
            _constant=float(payload["constant"]),
        )


def brier_score(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
) -> float:
    """Mean squared error between predicted probabilities and outcomes."""
    y, p = _as_arrays(y_true, probabilities)
    return float(np.mean((p - y) ** 2))


def log_loss_score(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
) -> float:
    """Binary cross-entropy (lower is better); probabilities are clipped."""
    y, p = _as_arrays(y_true, probabilities)
    clipped = np.clip(p, _EPS, 1.0 - _EPS)
    return float(
        -np.mean(y * np.log(clipped) + (1 - y) * np.log(1.0 - clipped))
    )


def expected_calibration_error(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    n_bins: int = 10,
) -> float:
    """Equal-width ECE: weighted mean of ``|accuracy - confidence|`` per bin."""
    if n_bins < 1:
        raise ValueError(f"n_bins must be >= 1, got {n_bins}")
    y, p = _as_arrays(y_true, probabilities)
    edges = np.linspace(0.0, 1.0, n_bins + 1)
    bins = np.clip(np.digitize(p, edges[1:-1], right=False), 0, n_bins - 1)
    total = float(y.size)
    error = 0.0
    for index in range(n_bins):
        mask = bins == index
        count = int(mask.sum())
        if count == 0:
            continue
        confidence = float(p[mask].mean())
        accuracy = float(y[mask].mean())
        error += (count / total) * abs(accuracy - confidence)
    return float(error)


def reliability_table(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    n_bins: int = 10,
) -> list[dict[str, float | int]]:
    """Reliability-diagram rows: bin range, count, mean confidence, win rate."""
    if n_bins < 1:
        raise ValueError(f"n_bins must be >= 1, got {n_bins}")
    y, p = _as_arrays(y_true, probabilities)
    edges = np.linspace(0.0, 1.0, n_bins + 1)
    bins = np.clip(np.digitize(p, edges[1:-1], right=False), 0, n_bins - 1)
    rows: list[dict[str, float | int]] = []
    for index in range(n_bins):
        mask = bins == index
        count = int(mask.sum())
        rows.append(
            {
                "bin": index,
                "lower": float(edges[index]),
                "upper": float(edges[index + 1]),
                "count": count,
                "mean_confidence": float(p[mask].mean()) if count else 0.0,
                "win_rate": float(y[mask].mean()) if count else 0.0,
            }
        )
    return rows


def roc_auc(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
) -> float | None:
    """Rank-based AUC, or ``None`` when only one class is present."""
    y, p = _as_arrays(y_true, probabilities)
    positives = int((y == 1).sum())
    negatives = int((y == 0).sum())
    if positives == 0 or negatives == 0:
        return None
    return float(_sklearn_roc_auc(y, p))


def precision_at_threshold(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
    threshold: float,
) -> float | None:
    """Fraction of positively classified rows that win; ``None`` if no rows."""
    if not (0.0 <= threshold <= 1.0):
        raise ValueError(f"threshold must be in [0, 1], got {threshold}")
    y, p = _as_arrays(y_true, probabilities)
    selected = p >= threshold
    count = int(selected.sum())
    if count == 0:
        return None
    return float(y[selected].mean())


def win_rate_wilson_ci(
    successes: int, total: int, *, z: float = 1.96
) -> tuple[float, float]:
    """Wilson score interval for a binomial win rate."""
    if total < 0 or successes < 0 or successes > total:
        raise ValueError("requires 0 <= successes <= total")
    if total == 0:
        return 0.0, 0.0
    p = successes / total
    denominator = 1.0 + z * z / total
    centre = (p + z * z / (2.0 * total)) / denominator
    margin = (
        z
        * math.sqrt(p * (1.0 - p) / total + z * z / (4.0 * total * total))
        / denominator
    )
    return max(0.0, centre - margin), min(1.0, centre + margin)


@dataclass(frozen=True, slots=True)
class ConfidenceBucket:
    """Win rate and expectancy for one quantile bucket of confidence."""

    bucket: int
    count: int
    mean_confidence: float
    win_rate: float
    expectancy: float
    ci_low: float
    ci_high: float

    def to_dict(self) -> dict[str, float | int]:
        return {
            "bucket": self.bucket,
            "count": self.count,
            "mean_confidence": self.mean_confidence,
            "win_rate": self.win_rate,
            "expectancy": self.expectancy,
            "ci_low": self.ci_low,
            "ci_high": self.ci_high,
        }


def confidence_buckets(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
    returns: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    n_buckets: int = 5,
) -> list[ConfidenceBucket]:
    """Split rows into equal-count confidence buckets.

    The lowest bucket is the least-confident one. Returns are net per-trade
    returns used to report cost-aware expectancy.
    """
    if n_buckets < 1:
        raise ValueError(f"n_buckets must be >= 1, got {n_buckets}")
    y, p = _as_arrays(y_true, probabilities)
    r = np.asarray(returns, dtype=np.float64).reshape(-1)
    if r.shape != y.shape:
        raise ValueError("returns must have the same length as y_true")

    unique = np.unique(p)
    if unique.size < 2:
        buckets = np.zeros(p.size, dtype=np.int64)
        n_buckets = 1
    else:
        quantiles = np.linspace(0.0, 1.0, n_buckets + 1)
        edges = np.quantile(p, quantiles)
        interior = np.unique(edges[1:-1])
        if interior.size == 0:
            buckets = np.zeros(p.size, dtype=np.int64)
            n_buckets = 1
        else:
            bounds = np.concatenate(([-np.inf], interior, [np.inf]))
            buckets = np.digitize(p, interior, right=True)
            n_buckets = bounds.size - 1

    out: list[ConfidenceBucket] = []
    for index in range(n_buckets):
        mask = buckets == index
        count = int(mask.sum())
        if count == 0:
            continue
        successes = int(y[mask].sum())
        low, high = win_rate_wilson_ci(successes, count)
        out.append(
            ConfidenceBucket(
                bucket=index,
                count=count,
                mean_confidence=float(p[mask].mean()),
                win_rate=float(y[mask].mean()),
                expectancy=float(r[mask].mean()),
                ci_low=low,
                ci_high=high,
            )
        )
    return out


def buckets_monotonic(
    buckets: Sequence[ConfidenceBucket], *, tolerance: float = 1e-9
) -> bool:
    """True when win rate is non-decreasing across confidence buckets."""
    wins = [bucket.win_rate for bucket in buckets]
    return all(
        later + tolerance >= earlier for earlier, later in zip(wins, wins[1:])
    )


def calibration_summary(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
    returns: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    threshold: float,
    n_bins: int = 10,
    n_buckets: int = 5,
) -> dict[str, Any]:
    """Bundle every calibration metric used by the manifest and CLI."""
    y, p = _as_arrays(y_true, probabilities)
    buckets = confidence_buckets(y, p, returns, n_buckets=n_buckets)
    return {
        "rows": int(y.size),
        "positives": int((y == 1).sum()),
        "brier": brier_score(y, p),
        "log_loss": log_loss_score(y, p),
        "ece": expected_calibration_error(y, p, n_bins=n_bins),
        "auc": roc_auc(y, p),
        "precision_at_threshold": precision_at_threshold(y, p, threshold),
        "threshold": threshold,
        "reliability": reliability_table(y, p, n_bins=n_bins),
        "buckets": [bucket.to_dict() for bucket in buckets],
        "buckets_monotonic": buckets_monotonic(buckets),
    }
