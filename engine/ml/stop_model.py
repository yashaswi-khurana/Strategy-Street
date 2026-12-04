"""Calibrated probabilistic stop model over MAE/MFE labels (SS-056).

The stop is derived from the conditional maximum-adverse-excursion (MAE)
distribution, not from a raw neural-network price. Quantile LightGBM models
predict the MAE magnitude; conformal residuals calibrate the chosen risk
quantile. A candidate stop grid reports P(stop hit before target), expected
shortfall and max loss. The selected distance is capped by the user's max-loss
budget and can only tighten, never widen, that budget.

This module is the primary exit policy. SS-050 (RL) may only manage the stop on
top of it; it may never choose a wider risk appetite.
"""

from __future__ import annotations

import json
import os
from dataclasses import dataclass, field
from decimal import Decimal
from pathlib import Path
from typing import Any, Mapping

import lightgbm as lgb
import numpy as np
import numpy.typing as npt
import pandas as pd

from ml.features import FEATURE_COLUMNS, FEATURE_VERSION
from ml.model import artifact_sha256, context_to_matrix

STOP_MODEL_VERSION: str = "1.0.0"
DEFAULT_STOP_ARTIFACT_DIR = "/tmp/strategy-street-artifacts"


@dataclass(frozen=True, slots=True)
class StopModelConfig:
    """Risk appetite and training configuration for the stop model."""

    risk_quantile: float = 0.90
    max_loss_pct: Decimal = Decimal("0.05")
    quantiles: tuple[float, ...] = (0.5, 0.75, 0.9, 0.95)
    stop_grid: tuple[Decimal, ...] = field(
        default_factory=lambda: tuple(
            Decimal(str(round(value, 6)))
            for value in np.linspace(0.0025, 0.05, 20)
        )
    )
    calibration_fraction: float = 0.2
    risk_aversion: float = 0.5
    seed: int = 7
    n_estimators: int = 100

    def __post_init__(self) -> None:
        if not (0.0 < self.risk_quantile < 1.0):
            raise ValueError("risk_quantile must be in (0, 1)")
        if self.risk_quantile not in self.quantiles:
            raise ValueError("risk_quantile must be one of quantiles")
        if not (Decimal("0") < self.max_loss_pct < Decimal("1")):
            raise ValueError("max_loss_pct must be in (0, 1)")
        if not self.stop_grid:
            raise ValueError("stop_grid must not be empty")
        if any(value <= 0 for value in self.stop_grid):
            raise ValueError("stop_grid values must be positive")
        if max(self.stop_grid) > self.max_loss_pct:
            raise ValueError("stop_grid must not exceed max_loss_pct")
        if not (0.0 < self.calibration_fraction < 1.0):
            raise ValueError("calibration_fraction must be in (0, 1)")
        if self.risk_aversion < 0.0:
            raise ValueError("risk_aversion must be >= 0")
        if self.n_estimators < 1:
            raise ValueError("n_estimators must be >= 1")

    def to_dict(self) -> dict[str, Any]:
        return {
            "version": STOP_MODEL_VERSION,
            "risk_quantile": self.risk_quantile,
            "max_loss_pct": str(self.max_loss_pct),
            "quantiles": list(self.quantiles),
            "stop_grid": [str(value) for value in self.stop_grid],
            "calibration_fraction": self.calibration_fraction,
            "risk_aversion": self.risk_aversion,
            "seed": self.seed,
            "n_estimators": self.n_estimators,
        }


@dataclass(frozen=True, slots=True)
class StopRecommendation:
    """Explainable stop recommendation for one entry."""

    stop_price: Decimal
    distance_pct: Decimal
    probability_stop_hit: float
    expected_shortfall_pct: float
    max_loss_pct: Decimal
    max_loss_amount: Decimal
    quantile: float
    top_features: tuple[str, ...]
    clipped: bool

    def to_dict(self) -> dict[str, Any]:
        return {
            "stop_price": str(self.stop_price),
            "distance_pct": str(self.distance_pct),
            "probability_stop_hit": self.probability_stop_hit,
            "expected_shortfall_pct": self.expected_shortfall_pct,
            "max_loss_pct": str(self.max_loss_pct),
            "max_loss_amount": str(self.max_loss_amount),
            "quantile": self.quantile,
            "top_features": list(self.top_features),
            "clipped": self.clipped,
        }


def _chronological_split(
    rows: int, fraction: float
) -> tuple[npt.NDArray[np.int64], npt.NDArray[np.int64]]:
    if rows < 2:
        raise ValueError("need at least 2 rows to train and calibrate")
    calibration_rows = max(1, int(round(rows * fraction)))
    calibration_rows = min(calibration_rows, rows - 1)
    stop = rows - calibration_rows
    return (
        np.arange(0, stop, dtype=np.int64),
        np.arange(stop, rows, dtype=np.int64),
    )


@dataclass(slots=True)
class StopRiskModel:
    """Quantile MAE model plus calibrated stop-selection metadata."""

    config: StopModelConfig
    feature_version: str
    dataset_hash: str
    model_strings: dict[str, str]
    residual_quantiles: dict[str, float]
    coverage: dict[str, float]
    grid: tuple[Decimal, ...]
    p_stop: tuple[float, ...]
    expected_shortfall: tuple[float, ...]
    utility: tuple[float, ...]
    selected_distance: Decimal
    top_features: tuple[str, ...]
    metrics: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def train(
        cls,
        frame: pd.DataFrame,
        *,
        config: StopModelConfig | None = None,
        dataset_hash: str = "",
        feature_version: str = FEATURE_VERSION,
    ) -> StopRiskModel:
        cfg = config or StopModelConfig()
        required = [*FEATURE_COLUMNS, "mae_pct", "label_return"]
        missing = [column for column in required if column not in frame.columns]
        if missing:
            raise ValueError(f"stop dataset is missing columns: {missing}")
        data = frame.dropna(subset=["mae_pct", "label_return"]).reset_index(
            drop=True
        )
        if data.shape[0] < 40:
            raise ValueError("need at least 40 resolved rows to train a stop model")

        features = data[list(FEATURE_COLUMNS)].to_numpy(dtype=np.float64)
        if not np.isfinite(features).all():
            raise ValueError("feature matrix contains NaN or infinite values")
        mae = np.abs(data["mae_pct"].to_numpy(dtype=np.float64))
        returns = data["label_return"].to_numpy(dtype=np.float64)
        fit_idx, calibration_idx = _chronological_split(
            int(data.shape[0]), cfg.calibration_fraction
        )
        x_fit, x_cal = features[fit_idx], features[calibration_idx]
        mae_fit, mae_cal = mae[fit_idx], mae[calibration_idx]
        returns_cal = returns[calibration_idx]

        model_strings: dict[str, str] = {}
        residual_quantiles: dict[str, float] = {}
        coverage: dict[str, float] = {}
        models: dict[str, lgb.LGBMRegressor] = {}
        for quantile in cfg.quantiles:
            regressor = lgb.LGBMRegressor(
                objective="quantile",
                alpha=quantile,
                n_estimators=cfg.n_estimators,
                learning_rate=0.05,
                num_leaves=15,
                min_child_samples=20,
                random_state=cfg.seed,
                n_jobs=1,
                deterministic=True,
                force_row_wise=True,
                verbosity=-1,
            )
            regressor.fit(x_fit, mae_fit)
            predictions = np.asarray(regressor.predict(x_cal), dtype=np.float64)
            residuals = mae_cal - predictions
            residual = float(np.quantile(residuals, quantile))
            key = f"{quantile:.4f}"
            model_strings[key] = regressor.booster_.model_to_string()
            residual_quantiles[key] = residual
            coverage[key] = float(
                np.mean(mae_cal <= predictions + residual)
            )
            models[key] = regressor

        grid = tuple(sorted(set(cfg.stop_grid)))
        p_stop: list[float] = []
        shortfall: list[float] = []
        utilities: list[float] = []
        for distance in grid:
            d = float(distance)
            stopped = mae_cal >= d
            p_stop.append(float(np.mean(stopped)))
            shortfall.append(float(np.mean(mae_cal[stopped])) if stopped.any() else 0.0)
            synthetic = np.where(stopped, -d, returns_cal)
            utilities.append(
                float(np.mean(synthetic) - cfg.risk_aversion * np.std(synthetic))
            )

        feasible = [
            index
            for index, distance in enumerate(grid)
            if distance <= cfg.max_loss_pct
            and p_stop[index] <= 1.0 - cfg.risk_quantile
        ]
        if feasible:
            selected = max(feasible, key=lambda index: utilities[index])
        else:
            selected = min(
                range(len(grid)),
                key=lambda index: abs(float(grid[index] - cfg.max_loss_pct)),
            )
        selected_key = f"{cfg.risk_quantile:.4f}"
        importance = models[selected_key].feature_importances_
        order = np.argsort(importance)[::-1][:5]
        top_features = tuple(FEATURE_COLUMNS[int(index)] for index in order)

        metrics = {
            "risk_quantile": cfg.risk_quantile,
            "calibration_coverage": coverage[selected_key],
            "calibration_rows": int(calibration_idx.size),
            "fit_rows": int(fit_idx.size),
            "selected_distance": str(grid[selected]),
            "selected_probability_stop": p_stop[selected],
            "selected_expected_shortfall": shortfall[selected],
            "selected_utility": utilities[selected],
            "feasible": bool(feasible),
        }
        return cls(
            config=cfg,
            feature_version=feature_version,
            dataset_hash=dataset_hash,
            model_strings=model_strings,
            residual_quantiles=residual_quantiles,
            coverage=coverage,
            grid=grid,
            p_stop=tuple(p_stop),
            expected_shortfall=tuple(shortfall),
            utility=tuple(utilities),
            selected_distance=grid[selected],
            top_features=top_features,
            metrics=metrics,
        )

    def predict_mae_quantile(
        self,
        context: Mapping[str, Any] | pd.DataFrame,
        *,
        quantile: float | None = None,
    ) -> float:
        """Predict the MAE magnitude quantile for one context."""
        q = self.config.risk_quantile if quantile is None else quantile
        key = f"{q:.4f}"
        if key not in self.model_strings:
            raise ValueError(f"no model for quantile {q}")
        features = context_to_matrix(context)
        booster = lgb.Booster(model_str=self.model_strings[key])
        prediction = float(np.asarray(booster.predict(features))[0])
        return max(0.0, prediction) + max(0.0, self.residual_quantiles[key])

    def recommend(
        self,
        entry_price: Decimal,
        context: Mapping[str, Any] | pd.DataFrame,
        *,
        qty: int = 1,
    ) -> StopRecommendation:
        """Return a calibrated, hard-capped stop recommendation."""
        if entry_price <= 0:
            raise ValueError("entry_price must be positive")
        if qty < 1:
            raise ValueError("qty must be >= 1")
        raw_distance = Decimal(str(self.predict_mae_quantile(context)))
        minimum = min(self.grid)
        distance = max(raw_distance, minimum)
        clipped = distance > self.config.max_loss_pct
        distance = min(distance, self.config.max_loss_pct)
        distance = max(distance, minimum)
        p_stop = float(
            np.interp(
                float(distance),
                [float(value) for value in self.grid],
                list(self.p_stop),
            )
        )
        shortfall = float(
            np.interp(
                float(distance),
                [float(value) for value in self.grid],
                list(self.expected_shortfall),
            )
        )
        notional = entry_price * Decimal(qty)
        return StopRecommendation(
            stop_price=(entry_price * (Decimal("1") - distance)).quantize(
                Decimal("0.0001")
            ),
            distance_pct=distance,
            probability_stop_hit=p_stop,
            expected_shortfall_pct=shortfall,
            max_loss_pct=self.config.max_loss_pct,
            max_loss_amount=(notional * distance).quantize(Decimal("0.01")),
            quantile=self.config.risk_quantile,
            top_features=self.top_features,
            clipped=clipped,
        )

    def to_payload(self) -> dict[str, Any]:
        return {
            "version": STOP_MODEL_VERSION,
            "kind": "ml_stop_model",
            "pipeline": "ss-056",
            "feature_version": self.feature_version,
            "dataset_hash": self.dataset_hash,
            "config": self.config.to_dict(),
            "model_strings": self.model_strings,
            "residual_quantiles": self.residual_quantiles,
            "coverage": self.coverage,
            "grid": [str(value) for value in self.grid],
            "p_stop": list(self.p_stop),
            "expected_shortfall": list(self.expected_shortfall),
            "utility": list(self.utility),
            "selected_distance": str(self.selected_distance),
            "top_features": list(self.top_features),
            "metrics": self.metrics,
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> StopRiskModel:
        raw_config = {
            key: value
            for key, value in payload["config"].items()
            if key != "version"
        }
        raw_config["max_loss_pct"] = Decimal(raw_config["max_loss_pct"])
        raw_config["stop_grid"] = tuple(
            Decimal(value) for value in raw_config["stop_grid"]
        )
        raw_config["quantiles"] = tuple(raw_config["quantiles"])
        return cls(
            config=StopModelConfig(**raw_config),
            feature_version=str(payload["feature_version"]),
            dataset_hash=str(payload["dataset_hash"]),
            model_strings=dict(payload["model_strings"]),
            residual_quantiles=dict(payload["residual_quantiles"]),
            coverage=dict(payload["coverage"]),
            grid=tuple(Decimal(value) for value in payload["grid"]),
            p_stop=tuple(float(value) for value in payload["p_stop"]),
            expected_shortfall=tuple(
                float(value) for value in payload["expected_shortfall"]
            ),
            utility=tuple(float(value) for value in payload["utility"]),
            selected_distance=Decimal(payload["selected_distance"]),
            top_features=tuple(payload["top_features"]),
            metrics=dict(payload["metrics"]),
        )


@dataclass(frozen=True, slots=True)
class StopModelResult:
    """Model plus its deterministic artifact manifest."""

    model: StopRiskModel
    manifest: dict[str, Any]
    artifact_sha256: str
    artifact_path: Path | None

    def to_dict(self) -> dict[str, Any]:
        return dict(self.manifest)


def save_stop_model(
    model: StopRiskModel,
    *,
    artifact_dir: Path | str | None = None,
) -> StopModelResult:
    payload = model.to_payload()
    sha = artifact_sha256(payload)
    payload["artifact_sha256"] = sha
    manifest = {key: value for key, value in payload.items() if key != "model_strings"}
    root = Path(
        artifact_dir
        if artifact_dir is not None
        else os.getenv("ARTIFACT_DIR", DEFAULT_STOP_ARTIFACT_DIR)
    ).expanduser().resolve()
    path = root / "stop_models" / f"{sha}.json"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(
        json.dumps(payload, sort_keys=True, indent=2, allow_nan=False) + "\n",
        encoding="utf-8",
    )
    return StopModelResult(
        model=model,
        manifest=manifest,
        artifact_sha256=sha,
        artifact_path=path,
    )


def load_stop_model(path: Path | str) -> StopRiskModel:
    payload = json.loads(Path(path).read_text(encoding="utf-8"))
    return StopRiskModel.from_payload(payload)
