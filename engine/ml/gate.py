"""Overfitting gate: Deflated Sharpe, PBO/CSCV and MinTRL (SS-046).

A high in-sample Sharpe found after many trials is not evidence of skill. This
module implements the promotion gate from Bailey & Lopez de Prado:

* **DSR** — probability that the observed Sharpe exceeds the expected maximum
  Sharpe of ``n_trials`` independent trials (a probability in ``[0, 1]``).
* **PBO** — Combinatorially Symmetric Cross-Validation probability that the
  in-sample best configuration underperforms out of sample.
* **MinTRL** — minimum number of observations needed before the observed
  Sharpe is statistically distinguishable from the benchmark.

All three are pure functions so they can be tested without training a model.
"""

from __future__ import annotations

import itertools
import math
from dataclasses import dataclass
from statistics import NormalDist
from typing import Any, Sequence

import numpy as np
import numpy.typing as npt

_EULER_GAMMA = 0.5772156649015329
_MAX_PBO_COMBINATIONS = 200


def _clean_returns(
    returns: Sequence[float] | npt.NDArray[np.floating[Any]],
) -> npt.NDArray[np.float64]:
    values = np.asarray(returns, dtype=np.float64).reshape(-1)
    values = values[np.isfinite(values)]
    return values


def _moments(
    returns: npt.NDArray[np.float64],
) -> tuple[float, float, float, float] | None:
    """Return ``(mean, std, skew, kurtosis)`` or ``None`` if undefined."""
    if returns.size < 3:
        return None
    mean = float(returns.mean())
    std = float(returns.std(ddof=1))
    if not math.isfinite(std) or std <= 0.0:
        return None
    centred = returns - mean
    skew = float(np.mean(centred**3) / std**3)
    kurt = float(np.mean(centred**4) / std**4)
    return mean, std, skew, kurt


def sharpe_ratio(
    returns: Sequence[float] | npt.NDArray[np.floating[Any]],
) -> float | None:
    """Non-annualised per-observation Sharpe, or ``None`` if undefined."""
    values = _clean_returns(returns)
    moments = _moments(values)
    if moments is None:
        return None
    mean, std, _, _ = moments
    return float(mean / std)


def deflated_sharpe_ratio(
    returns: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    n_trials: int = 1,
) -> float:
    """Probability that the true Sharpe ratio is positive after deflation.

    ``n_trials`` is the number of configurations searched before selecting this
    one (here: the decision thresholds evaluated). With one trial the expected
    maximum is zero and DSR reduces to ``P(SR > 0)``.
    """
    if n_trials < 1:
        raise ValueError(f"n_trials must be >= 1, got {n_trials}")
    values = _clean_returns(returns)
    moments = _moments(values)
    if moments is None:
        return 0.0
    mean, std, skew, kurt = moments
    n = values.size
    sr = mean / std
    variance_term = 1.0 - skew * sr + (kurt - 1.0) / 4.0 * sr * sr
    if variance_term <= 0.0:
        return 0.0 if sr <= 0.0 else 1.0

    if n_trials > 1:
        z1 = NormalDist().inv_cdf(1.0 - 1.0 / n_trials)
        z2 = NormalDist().inv_cdf(1.0 - 1.0 / (n_trials * math.e))
        variance_sr = variance_term / (n - 1)
        expected_max = math.sqrt(max(variance_sr, 0.0)) * (
            (1.0 - _EULER_GAMMA) * z1 + _EULER_GAMMA * z2
        )
    else:
        expected_max = 0.0

    z_score = (sr - expected_max) * math.sqrt(n - 1) / math.sqrt(variance_term)
    return float(NormalDist().cdf(z_score))


def minimum_track_record_length(
    returns: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    benchmark_sr: float = 0.0,
    confidence: float = 0.95,
) -> float:
    """Observations required to reject ``SR <= benchmark_sr`` at ``confidence``."""
    if not (0.0 < confidence < 1.0):
        raise ValueError(f"confidence must be in (0, 1), got {confidence}")
    values = _clean_returns(returns)
    moments = _moments(values)
    if moments is None:
        return math.inf
    mean, std, skew, kurt = moments
    sr = mean / std
    excess = sr - benchmark_sr
    if excess <= 0.0:
        return math.inf
    z = NormalDist().inv_cdf(confidence)
    variance_term = max(1.0 - skew * sr + (kurt - 1.0) / 4.0 * sr * sr, 1e-12)
    return float(1.0 + variance_term * (z / excess) ** 2)


def probability_of_backtest_overfitting(
    returns_matrix: Sequence[Sequence[float]]
    | npt.NDArray[np.floating[Any]],
    *,
    n_blocks: int = 8,
) -> float:
    """CSCV PBO over a ``(trials, observations)`` return matrix.

    Each block split trains on half the blocks and tests on the rest. PBO is
    the fraction of splits where the in-sample best trial ranks below the OOS
    median. Degenerate inputs (fewer than two trials or four observations)
    return ``0.0`` because no selection choice exists to overfit.
    """
    matrix = np.asarray(returns_matrix, dtype=np.float64)
    if matrix.ndim != 2:
        raise ValueError("returns_matrix must be two-dimensional")
    n_trials, n_obs = matrix.shape
    if n_trials < 2 or n_obs < 4:
        return 0.0
    matrix = np.where(np.isfinite(matrix), matrix, 0.0)

    blocks = min(n_blocks, n_obs)
    if blocks % 2 == 1:
        blocks -= 1
    if blocks < 4:
        return 0.0
    index_blocks = np.array_split(np.arange(n_obs), blocks)
    combinations = list(itertools.combinations(range(blocks), blocks // 2))
    if len(combinations) > _MAX_PBO_COMBINATIONS:
        picks = np.linspace(
            0, len(combinations) - 1, _MAX_PBO_COMBINATIONS, dtype=np.int64
        )
        combinations = [combinations[int(i)] for i in picks]

    overfit = 0
    for combo in combinations:
        is_idx = np.concatenate([index_blocks[i] for i in combo])
        oos_mask = np.ones(n_obs, dtype=bool)
        oos_mask[is_idx] = False
        is_perf = matrix[:, is_idx].mean(axis=1)
        oos_perf = matrix[:, oos_mask].mean(axis=1)
        best = int(np.argmax(is_perf))
        rank = int(np.sum(oos_perf < oos_perf[best]))
        relative_rank = (rank + 1.0) / (n_trials + 1.0)
        relative_rank = min(max(relative_rank, 1e-9), 1.0 - 1e-9)
        logit = math.log(relative_rank / (1.0 - relative_rank))
        if logit <= 0.0:
            overfit += 1
    return float(overfit / len(combinations))


@dataclass(frozen=True, slots=True)
class GateConfig:
    """Promotion thresholds. ``None`` disables an individual check."""

    ece_max: float = 0.10
    dsr_min: float = 0.95
    pbo_max: float = 0.50
    min_trades: int = 10
    mintrl_confidence: float = 0.95
    require_edge: bool = True
    require_mintrl: bool = True

    def __post_init__(self) -> None:
        if not (0.0 <= self.ece_max <= 1.0):
            raise ValueError("ece_max must be in [0, 1]")
        if not (0.0 <= self.dsr_min <= 1.0):
            raise ValueError("dsr_min must be in [0, 1]")
        if not (0.0 <= self.pbo_max <= 1.0):
            raise ValueError("pbo_max must be in [0, 1]")
        if self.min_trades < 0:
            raise ValueError("min_trades must be >= 0")
        if not (0.0 < self.mintrl_confidence < 1.0):
            raise ValueError("mintrl_confidence must be in (0, 1)")


@dataclass(frozen=True, slots=True)
class GateResult:
    """Outcome of the promotion gate with machine-readable failure reasons."""

    passed: bool
    reasons: tuple[str, ...]
    ece: float
    dsr: float
    pbo: float
    mintrl: float
    observations: int
    trades: int
    gated_mean_return: float
    ungated_mean_return: float

    def to_dict(self) -> dict[str, Any]:
        return {
            "passed": self.passed,
            "reasons": list(self.reasons),
            "ece": self.ece,
            "dsr": self.dsr,
            "pbo": self.pbo,
            "mintrl": self.mintrl if math.isfinite(self.mintrl) else None,
            "observations": self.observations,
            "trades": self.trades,
            "gated_mean_return": self.gated_mean_return,
            "ungated_mean_return": self.ungated_mean_return,
        }


def evaluate_gate(
    y_true: Sequence[int] | npt.NDArray[np.integer[Any]],
    probabilities: Sequence[float] | npt.NDArray[np.floating[Any]],
    label_returns: Sequence[float] | npt.NDArray[np.floating[Any]],
    *,
    config: GateConfig,
    decision_threshold: float = 0.5,
    ece: float,
) -> GateResult:
    """Evaluate DSR/PBO/MinTRL plus calibration and edge on OOS rows.

    The PBO matrix is built by varying the decision threshold over the OOS
    sample, because the threshold is the only free parameter left at promotion
    time. That keeps PBO honest without re-training a grid of models.
    """
    y = np.asarray(y_true, dtype=np.int64).reshape(-1)
    p = np.asarray(probabilities, dtype=np.float64).reshape(-1)
    r = np.asarray(label_returns, dtype=np.float64).reshape(-1)
    if not (y.shape == p.shape == r.shape):
        raise ValueError("y_true, probabilities and label_returns must align")
    if y.size == 0:
        raise ValueError("cannot evaluate a gate on zero observations")
    if not (0.0 <= decision_threshold <= 1.0):
        raise ValueError("decision_threshold must be in [0, 1]")

    selected = p >= decision_threshold
    trades = int(selected.sum())
    gated = r[selected] if trades else np.asarray([], dtype=np.float64)
    gated_mean = float(gated.mean()) if gated.size else 0.0
    ungated_mean = float(r.mean())

    strategy_returns = np.where(selected, r, 0.0)
    thresholds = sorted({0.5, 0.55, 0.6, 0.65, decision_threshold})
    returns_matrix = np.vstack(
        [np.where(p >= threshold, r, 0.0) for threshold in thresholds]
    )

    dsr = deflated_sharpe_ratio(strategy_returns, n_trials=len(thresholds))
    pbo = probability_of_backtest_overfitting(returns_matrix)
    mintrl = minimum_track_record_length(
        strategy_returns, confidence=config.mintrl_confidence
    )

    reasons: list[str] = []
    if ece > config.ece_max:
        reasons.append("ece_above_threshold")
    if trades < config.min_trades:
        reasons.append("insufficient_trades")
    if dsr < config.dsr_min:
        reasons.append("deflated_sharpe_below_threshold")
    if pbo > config.pbo_max:
        reasons.append("pbo_above_threshold")
    if config.require_mintrl and y.size < mintrl:
        reasons.append("mintrl_not_met")
    if config.require_edge and gated_mean <= ungated_mean:
        reasons.append("gated_expectancy_not_better")

    return GateResult(
        passed=not reasons,
        reasons=tuple(reasons),
        ece=float(ece),
        dsr=float(dsr),
        pbo=float(pbo),
        mintrl=float(mintrl),
        observations=int(y.size),
        trades=trades,
        gated_mean_return=gated_mean,
        ungated_mean_return=ungated_mean,
    )
