"""Calibrated confidence model, stop head and artifact (SS-046).

Trains a binary "profitable trade" model on an SS-045 dataset, calibrates it on
a held-out chronological tail, evaluates it with purged walk-forward folds, and
refuses to write a promotable artifact unless the overfitting gate passes.

The public inference surface is :meth:`TrainedModel.predict_confidence`, which
accepts either a one-row mapping or a feature DataFrame. The artifact is a
deterministic JSON document; the same dataset + seed + parameters produce the
same ``artifact_sha256``.
"""

from __future__ import annotations

import hashlib
import json
import os
import tempfile
from dataclasses import dataclass, field, fields
from pathlib import Path
from typing import Any, Mapping, Protocol

import lightgbm as lgb
import numpy as np
import numpy.typing as npt
import pandas as pd
from sklearn.linear_model import LogisticRegression

from ml.calibration import (
    CalibrationMethod,
    Calibrator,
    calibration_summary,
    expected_calibration_error,
)
from ml.features import FEATURE_COLUMNS, FEATURE_VERSION
from ml.gate import GateConfig, GateResult, evaluate_gate
from ml.splits import purged_walkforward_splits

MODEL_VERSION: str = "1.0.0"
DEFAULT_ARTIFACT_DIR: str = "/tmp/strategy-street-artifacts"
MAX_ARTIFACT_BYTES: int = 256 * 1024 * 1024
_EPS = 1e-6


class BaseModel(Protocol):
    """Minimal binary classifier contract shared by all model kinds."""

    def predict_proba(
        self, features: npt.NDArray[np.float64]
    ) -> npt.NDArray[np.float64]:
        ...

    def to_payload(self) -> dict[str, Any]:
        ...


@dataclass(slots=True)
class _ConstantModel:
    probability: float

    def predict_proba(
        self, features: npt.NDArray[np.float64]
    ) -> npt.NDArray[np.float64]:
        return np.full(features.shape[0], self.probability, dtype=np.float64)

    def to_payload(self) -> dict[str, Any]:
        return {"kind": "constant", "probability": self.probability}


@dataclass(slots=True)
class _LogisticModel:
    seed: int = 7
    c: float = 1.0
    _mean: npt.NDArray[np.float64] = field(
        default_factory=lambda: np.asarray([], dtype=np.float64)
    )
    _scale: npt.NDArray[np.float64] = field(
        default_factory=lambda: np.asarray([], dtype=np.float64)
    )
    _coef: npt.NDArray[np.float64] = field(
        default_factory=lambda: np.asarray([], dtype=np.float64)
    )
    _intercept: float = 0.0

    def fit(
        self,
        features: npt.NDArray[np.float64],
        target: npt.NDArray[np.int64],
    ) -> _LogisticModel:
        self._mean = features.mean(axis=0)
        scale = features.std(axis=0)
        scale[scale == 0.0] = 1.0
        self._scale = scale
        scaled = (features - self._mean) / self._scale
        clf = LogisticRegression(
            C=self.c, solver="lbfgs", max_iter=2000, random_state=self.seed
        )
        clf.fit(scaled, target)
        self._coef = np.asarray(clf.coef_[0], dtype=np.float64)
        self._intercept = float(clf.intercept_[0])
        return self

    def predict_proba(
        self, features: npt.NDArray[np.float64]
    ) -> npt.NDArray[np.float64]:
        scaled = (features - self._mean) / self._scale
        logits = scaled @ self._coef + self._intercept
        return np.asarray(
            1.0 / (1.0 + np.exp(-np.clip(logits, -50.0, 50.0))),
            dtype=np.float64,
        )

    def to_payload(self) -> dict[str, Any]:
        return {
            "kind": "logistic",
            "seed": self.seed,
            "c": self.c,
            "mean": [float(v) for v in self._mean],
            "scale": [float(v) for v in self._scale],
            "coef": [float(v) for v in self._coef],
            "intercept": self._intercept,
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> _LogisticModel:
        return cls(
            seed=int(payload["seed"]),
            c=float(payload["c"]),
            _mean=np.asarray(payload["mean"], dtype=np.float64),
            _scale=np.asarray(payload["scale"], dtype=np.float64),
            _coef=np.asarray(payload["coef"], dtype=np.float64),
            _intercept=float(payload["intercept"]),
        )


@dataclass(slots=True)
class _LightGBMModel:
    seed: int = 7
    learning_rate: float = 0.05
    n_estimators: int = 200
    _model_string: str = ""

    def fit(
        self,
        features: npt.NDArray[np.float64],
        target: npt.NDArray[np.int64],
    ) -> _LightGBMModel:
        clf = lgb.LGBMClassifier(
            objective="binary",
            n_estimators=self.n_estimators,
            learning_rate=self.learning_rate,
            num_leaves=15,
            min_child_samples=20,
            subsample=0.9,
            subsample_freq=1,
            colsample_bytree=0.9,
            reg_lambda=1.0,
            random_state=self.seed,
            n_jobs=1,
            deterministic=True,
            force_row_wise=True,
            verbosity=-1,
        )
        clf.fit(features, target)
        booster = clf.booster_
        self._model_string = booster.model_to_string()
        return self

    def predict_proba(
        self, features: npt.NDArray[np.float64]
    ) -> npt.NDArray[np.float64]:
        if not self._model_string:
            raise RuntimeError("LightGBM model has not been fitted or loaded")
        booster = lgb.Booster(model_str=self._model_string)
        return np.asarray(booster.predict(features), dtype=np.float64)

    def to_payload(self) -> dict[str, Any]:
        return {
            "kind": "lightgbm",
            "seed": self.seed,
            "learning_rate": self.learning_rate,
            "n_estimators": self.n_estimators,
            "model_str": self._model_string,
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> _LightGBMModel:
        return cls(
            seed=int(payload["seed"]),
            learning_rate=float(payload["learning_rate"]),
            n_estimators=int(payload["n_estimators"]),
            _model_string=str(payload["model_str"]),
        )


def _load_base(payload: dict[str, Any]) -> BaseModel:
    kind = payload.get("kind")
    if kind == "constant":
        return _ConstantModel(probability=float(payload["probability"]))
    if kind == "logistic":
        return _LogisticModel.from_payload(payload)
    if kind == "lightgbm":
        return _LightGBMModel.from_payload(payload)
    raise ValueError(f"Unsupported model payload kind: {kind!r}")


def _fit_base(
    kind: str,
    features: npt.NDArray[np.float64],
    target: npt.NDArray[np.int64],
    *,
    seed: int,
    learning_rate: float,
    n_estimators: int,
) -> BaseModel:
    classes = np.unique(target)
    if classes.size < 2:
        probability = float(classes[0]) if classes.size else 0.5
        return _ConstantModel(probability=probability)
    if kind == "logistic":
        return _LogisticModel(seed=seed).fit(features, target)
    return _LightGBMModel(
        seed=seed,
        learning_rate=learning_rate,
        n_estimators=n_estimators,
    ).fit(features, target)


@dataclass(frozen=True, slots=True)
class ModelConfig:
    """Training and promotion configuration for the confidence model."""

    kind: str = "lightgbm"
    seed: int = 7
    calibration: CalibrationMethod = "isotonic"
    n_splits: int = 4
    is_pct: float = 0.7
    embargo_bars: int = 6
    calibration_fraction: float = 0.2
    decision_threshold: float = 0.5
    ece_max: float = 0.10
    dsr_min: float = 0.95
    pbo_max: float = 0.50
    min_trades: int = 10
    require_edge: bool = True
    require_mintrl: bool = True
    learning_rate: float = 0.05
    n_estimators: int = 200

    def __post_init__(self) -> None:
        if self.kind not in ("logistic", "lightgbm"):
            raise ValueError(f"kind must be logistic or lightgbm, got {self.kind}")
        if self.calibration not in ("isotonic", "platt"):
            raise ValueError(
                f"calibration must be isotonic or platt, got {self.calibration}"
            )
        if self.n_splits < 1:
            raise ValueError("n_splits must be >= 1")
        if not (0.0 < self.is_pct < 1.0):
            raise ValueError("is_pct must be in (0, 1)")
        if not (0.0 < self.calibration_fraction < 1.0):
            raise ValueError("calibration_fraction must be in (0, 1)")
        if self.embargo_bars < 0:
            raise ValueError("embargo_bars must be >= 0")
        if not (0.0 <= self.decision_threshold <= 1.0):
            raise ValueError("decision_threshold must be in [0, 1]")
        if self.n_estimators < 1:
            raise ValueError("n_estimators must be >= 1")
        if self.learning_rate <= 0.0:
            raise ValueError("learning_rate must be positive")

    def gate_config(self) -> GateConfig:
        return GateConfig(
            ece_max=self.ece_max,
            dsr_min=self.dsr_min,
            pbo_max=self.pbo_max,
            min_trades=self.min_trades,
            require_edge=self.require_edge,
            require_mintrl=self.require_mintrl,
        )

    def to_dict(self) -> dict[str, Any]:
        return {
            "version": MODEL_VERSION,
            "kind": self.kind,
            "seed": self.seed,
            "calibration": self.calibration,
            "n_splits": self.n_splits,
            "is_pct": self.is_pct,
            "embargo_bars": self.embargo_bars,
            "calibration_fraction": self.calibration_fraction,
            "decision_threshold": self.decision_threshold,
            "ece_max": self.ece_max,
            "dsr_min": self.dsr_min,
            "pbo_max": self.pbo_max,
            "min_trades": self.min_trades,
            "require_edge": self.require_edge,
            "require_mintrl": self.require_mintrl,
            "learning_rate": self.learning_rate,
            "n_estimators": self.n_estimators,
        }


def _chronological_split(
    rows: int, calibration_fraction: float
) -> tuple[npt.NDArray[np.int64], npt.NDArray[np.int64]]:
    if rows < 2:
        raise ValueError("need at least 2 rows to fit and calibrate")
    calibration_rows = max(1, int(round(rows * calibration_fraction)))
    calibration_rows = min(calibration_rows, rows - 1)
    fit_stop = rows - calibration_rows
    fit_idx = np.arange(0, fit_stop, dtype=np.int64)
    calibration_idx = np.arange(fit_stop, rows, dtype=np.int64)
    return fit_idx, calibration_idx


def _fit_with_calibration(
    cfg: ModelConfig,
    features: npt.NDArray[np.float64],
    target: npt.NDArray[np.int64],
) -> tuple[BaseModel, Calibrator]:
    fit_idx, calibration_idx = _chronological_split(
        int(features.shape[0]), cfg.calibration_fraction
    )
    model = _fit_base(
        cfg.kind,
        features[fit_idx],
        target[fit_idx],
        seed=cfg.seed,
        learning_rate=cfg.learning_rate,
        n_estimators=cfg.n_estimators,
    )
    calibrator = Calibrator(cfg.calibration).fit(
        model.predict_proba(features[calibration_idx]),
        target[calibration_idx],
    )
    return model, calibrator


def _feature_matrix(frame: pd.DataFrame) -> npt.NDArray[np.float64]:
    missing = [column for column in FEATURE_COLUMNS if column not in frame.columns]
    if missing:
        raise ValueError(f"dataset is missing feature columns: {missing}")
    features = frame[list(FEATURE_COLUMNS)].to_numpy(dtype=np.float64)
    if not np.isfinite(features).all():
        raise ValueError("feature matrix contains NaN or infinite values")
    return features


def context_to_matrix(
    context: Mapping[str, Any] | pd.DataFrame,
) -> npt.NDArray[np.float64]:
    """Convert a one-row mapping or feature frame into a validated matrix."""
    if isinstance(context, pd.DataFrame):
        frame = context
    else:
        frame = pd.DataFrame([dict(context)])
    if frame.empty:
        raise ValueError("context must contain at least one row")
    return _feature_matrix(frame)


def _validate_training_frame(frame: pd.DataFrame) -> None:
    required = [
        "bucket_time",
        "label",
        "label_return",
        "label_end_time",
        "barrier",
        "entry_price",
        "stop_price",
        "mae_pct",
        *FEATURE_COLUMNS,
    ]
    missing = [column for column in required if column not in frame.columns]
    if missing:
        raise ValueError(f"dataset is missing required columns: {missing}")
    if frame.empty:
        raise ValueError("dataset must contain at least one row")
    if frame["label"].isna().any():
        raise ValueError("dataset contains unresolved labels")
    if frame["label_return"].isna().any():
        raise ValueError("dataset contains missing label_return values")
    if not pd.api.types.is_datetime64_any_dtype(frame["bucket_time"]):
        raise ValueError("bucket_time must be a datetime column")


@dataclass(slots=True)
class StopHead:
    """P(stop hit before target) classifier with its own calibration."""

    classifier: BaseModel
    calibrator: Calibrator
    seed: int
    metrics: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def train(
        cls,
        frame: pd.DataFrame,
        *,
        seed: int = 7,
        calibration: CalibrationMethod = "isotonic",
    ) -> StopHead | None:
        columns = ["barrier", "entry_price", "stop_price", *FEATURE_COLUMNS]
        available = frame[frame["barrier"].isin(("stop_loss", "profit_target"))]
        data = available[columns].reset_index(drop=True)
        target = np.asarray(data["barrier"] == "stop_loss", dtype=np.int64)
        if data.shape[0] < 40 or np.unique(target).size < 2:
            return None
        features = _stop_features(data)
        fit_idx, calibration_idx = _chronological_split(
            int(features.shape[0]), 0.2
        )
        model = _fit_base(
            "lightgbm",
            features[fit_idx],
            target[fit_idx],
            seed=seed,
            learning_rate=0.05,
            n_estimators=100,
        )
        calibrator = Calibrator(calibration).fit(
            model.predict_proba(features[calibration_idx]),
            target[calibration_idx],
        )
        probabilities = calibrator.transform(model.predict_proba(features))
        metrics = {
            "rows": int(target.size),
            "stop_rate": float(target.mean()),
            "ece": expected_calibration_error(target, probabilities),
            "brier": float(np.mean((probabilities - target) ** 2)),
        }
        return cls(
            classifier=model,
            calibrator=calibrator,
            seed=seed,
            metrics=metrics,
        )

    def predict_stop_probability(
        self,
        context: Mapping[str, Any] | pd.DataFrame,
        *,
        stop_distance_pct: float = 0.005,
    ) -> npt.NDArray[np.float64]:
        features = context_to_matrix(context)
        if stop_distance_pct <= 0.0:
            raise ValueError("stop_distance_pct must be positive")
        distance = np.full(
            (features.shape[0], 1), float(stop_distance_pct), dtype=np.float64
        )
        combined = np.hstack([features, distance])
        return self.calibrator.transform(self.classifier.predict_proba(combined))

    def to_payload(self) -> dict[str, Any]:
        return {
            "classifier": self.classifier.to_payload(),
            "calibrator": self.calibrator.to_payload(),
            "seed": self.seed,
            "metrics": self.metrics,
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> StopHead:
        return cls(
            classifier=_load_base(payload["classifier"]),
            calibrator=Calibrator.from_payload(payload["calibrator"]),
            seed=int(payload["seed"]),
            metrics=dict(payload["metrics"]),
        )


def _stop_features(frame: pd.DataFrame) -> npt.NDArray[np.float64]:
    base = _feature_matrix(frame)
    entry = frame["entry_price"].astype("float64").abs().replace(0.0, np.nan)
    stop = frame["stop_price"].astype("float64")
    distance = ((entry - stop).abs() / entry).fillna(0.005)
    return np.column_stack([base, distance.to_numpy(dtype=np.float64)])


@dataclass(slots=True)
class MaeQuantileHead:
    """LightGBM quantile regression head for adverse excursion (MAE)."""

    model_string: str
    quantile: float
    metrics: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def train(
        cls,
        frame: pd.DataFrame,
        *,
        quantile: float = 0.90,
        seed: int = 7,
    ) -> MaeQuantileHead | None:
        if not (0.0 < quantile < 1.0):
            raise ValueError("quantile must be in (0, 1)")
        data = frame[frame["mae_pct"].notna()].reset_index(drop=True)
        if data.shape[0] < 40:
            return None
        features = _feature_matrix(data)
        target = data["mae_pct"].to_numpy(dtype=np.float64)
        fit_idx, holdout_idx = _chronological_split(int(features.shape[0]), 0.2)
        regressor = lgb.LGBMRegressor(
            objective="quantile",
            alpha=quantile,
            n_estimators=100,
            learning_rate=0.05,
            num_leaves=15,
            min_child_samples=20,
            random_state=seed,
            n_jobs=1,
            deterministic=True,
            force_row_wise=True,
            verbosity=-1,
        )
        regressor.fit(features[fit_idx], target[fit_idx])
        predictions = np.asarray(
            regressor.predict(features[holdout_idx]), dtype=np.float64
        )
        coverage = float(np.mean(target[holdout_idx] <= predictions))
        metrics = {
            "rows": int(target.size),
            "quantile": quantile,
            "coverage": coverage,
            "holdout_rows": int(holdout_idx.size),
        }
        return cls(
            model_string=regressor.booster_.model_to_string(),
            quantile=quantile,
            metrics=metrics,
        )

    def predict_mae_quantile(
        self, context: Mapping[str, Any] | pd.DataFrame
    ) -> npt.NDArray[np.float64]:
        features = context_to_matrix(context)
        booster = lgb.Booster(model_str=self.model_string)
        return np.asarray(booster.predict(features), dtype=np.float64)

    def to_payload(self) -> dict[str, Any]:
        return {
            "model_str": self.model_string,
            "quantile": self.quantile,
            "metrics": self.metrics,
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> MaeQuantileHead:
        return cls(
            model_string=str(payload["model_str"]),
            quantile=float(payload["quantile"]),
            metrics=dict(payload["metrics"]),
        )


@dataclass(slots=True)
class TrainedModel:
    """Serializable inference bundle: base model, calibrator, optional heads."""

    config: ModelConfig
    feature_version: str
    dataset_hash: str
    base_model: BaseModel
    calibrator: Calibrator
    stop_head: StopHead | None = None
    mae_head: MaeQuantileHead | None = None

    def predict_confidence(
        self, context: Mapping[str, Any] | pd.DataFrame
    ) -> npt.NDArray[np.float64]:
        features = context_to_matrix(context)
        raw = self.base_model.predict_proba(features)
        return self.calibrator.transform(raw)

    def predict_stop_probability(
        self,
        context: Mapping[str, Any] | pd.DataFrame,
        *,
        stop_distance_pct: float = 0.005,
    ) -> npt.NDArray[np.float64]:
        if self.stop_head is None:
            raise ValueError("this artifact has no stop head")
        return self.stop_head.predict_stop_probability(
            context, stop_distance_pct=stop_distance_pct
        )

    def predict_mae_quantile(
        self, context: Mapping[str, Any] | pd.DataFrame
    ) -> npt.NDArray[np.float64]:
        if self.mae_head is None:
            raise ValueError("this artifact has no MAE quantile head")
        return self.mae_head.predict_mae_quantile(context)

    def to_payload(self) -> dict[str, Any]:
        return {
            "version": MODEL_VERSION,
            "feature_version": self.feature_version,
            "dataset_hash": self.dataset_hash,
            "config": self.config.to_dict(),
            "base_model": self.base_model.to_payload(),
            "calibrator": self.calibrator.to_payload(),
            "stop_head": (
                self.stop_head.to_payload() if self.stop_head is not None else None
            ),
            "mae_head": (
                self.mae_head.to_payload() if self.mae_head is not None else None
            ),
        }

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> TrainedModel:
        allowed = {item.name for item in fields(ModelConfig)}
        raw_config = {
            key: value
            for key, value in payload["config"].items()
            if key in allowed
        }
        config = ModelConfig(**raw_config)
        stop_head = payload.get("stop_head")
        mae_head = payload.get("mae_head")
        return cls(
            config=config,
            feature_version=str(payload["feature_version"]),
            dataset_hash=str(payload["dataset_hash"]),
            base_model=_load_base(payload["base_model"]),
            calibrator=Calibrator.from_payload(payload["calibrator"]),
            stop_head=(
                StopHead.from_payload(stop_head)
                if isinstance(stop_head, dict)
                else None
            ),
            mae_head=(
                MaeQuantileHead.from_payload(mae_head)
                if isinstance(mae_head, dict)
                else None
            ),
        )


@dataclass(frozen=True, slots=True)
class TrainingResult:
    """Manifest, trained bundle and gate outcome for one training run."""

    manifest: dict[str, Any]
    model: TrainedModel
    gate: GateResult
    artifact_sha256: str
    artifact_path: Path | None
    manifest_path: Path | None

    @property
    def promotable(self) -> bool:
        return self.gate.passed

    def to_dict(self) -> dict[str, Any]:
        return dict(self.manifest)


def _canonical_json(payload: Mapping[str, Any]) -> str:
    return json.dumps(
        payload, sort_keys=True, separators=(",", ":"), allow_nan=False
    )


def artifact_sha256(payload: Mapping[str, Any]) -> str:
    """Hash the full payload; the payload must not contain its own hash."""
    return hashlib.sha256(_canonical_json(payload).encode("utf-8")).hexdigest()


def _resolve_artifact_dir(artifact_dir: Path | str | None) -> Path:
    raw = (
        artifact_dir
        if artifact_dir is not None
        else os.getenv("ARTIFACT_DIR", DEFAULT_ARTIFACT_DIR)
    )
    return Path(raw).expanduser().resolve()


def _atomic_write(path: Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    descriptor, temporary = tempfile.mkstemp(
        dir=path.parent, prefix=f".{path.name}.", suffix=".tmp"
    )
    temporary_path = Path(temporary)
    try:
        with os.fdopen(descriptor, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary_path, path)
    finally:
        if temporary_path.exists():
            temporary_path.unlink()


def train_model(
    frame: pd.DataFrame,
    *,
    config: ModelConfig | None = None,
    dataset_hash: str = "",
    feature_version: str = FEATURE_VERSION,
    artifact_dir: Path | str | None = None,
) -> TrainingResult:
    """Train, calibrate and gate a confidence model on an SS-045 dataset."""
    cfg = config or ModelConfig()
    _validate_training_frame(frame)
    data = frame.sort_values("bucket_time", kind="mergesort").reset_index(drop=True)
    features = _feature_matrix(data)
    target = (data["label"].to_numpy(dtype=np.int64) > 0).astype(np.int64)
    returns = data["label_return"].to_numpy(dtype=np.float64)

    splits = purged_walkforward_splits(
        data["bucket_time"],
        data["label_end_time"],
        n_splits=cfg.n_splits,
        is_pct=cfg.is_pct,
        embargo_bars=cfg.embargo_bars,
        by_session=True,
    )

    thresholds = sorted({0.5, 0.55, 0.6, 0.65, cfg.decision_threshold})
    threshold_returns: dict[float, list[float]] = {
        threshold: [] for threshold in thresholds
    }
    oos_target: list[int] = []
    oos_probability: list[float] = []
    oos_return: list[float] = []
    fold_rows: list[dict[str, Any]] = []

    for fold in splits:
        fold_model, fold_calibrator = _fit_with_calibration(
            cfg, features[fold.train_idx], target[fold.train_idx]
        )
        probabilities = fold_calibrator.transform(
            fold_model.predict_proba(features[fold.test_idx])
        )
        fold_target = target[fold.test_idx]
        fold_returns = returns[fold.test_idx]

        oos_target.extend(int(value) for value in fold_target)
        oos_probability.extend(float(value) for value in probabilities)
        oos_return.extend(float(value) for value in fold_returns)
        for threshold in thresholds:
            gated = np.where(probabilities >= threshold, fold_returns, 0.0)
            threshold_returns[threshold].extend(float(value) for value in gated)

        fold_rows.append(
            {
                "fold": fold.fold,
                "train_rows": int(fold.train_idx.size),
                "test_rows": int(fold.test_idx.size),
                "test_start": fold.test_start.isoformat(),
                "test_end": fold.test_end.isoformat(),
                "ece": expected_calibration_error(fold_target, probabilities),
            }
        )

    y_oos = np.asarray(oos_target, dtype=np.int64)
    p_oos = np.asarray(oos_probability, dtype=np.float64)
    r_oos = np.asarray(oos_return, dtype=np.float64)

    calibration = calibration_summary(
        y_oos,
        p_oos,
        r_oos,
        threshold=cfg.decision_threshold,
    )
    gate = evaluate_gate(
        y_oos,
        p_oos,
        r_oos,
        config=cfg.gate_config(),
        decision_threshold=cfg.decision_threshold,
        ece=float(calibration["ece"]),
    )

    final_model, final_calibrator = _fit_with_calibration(cfg, features, target)
    stop_head = StopHead.train(data, seed=cfg.seed, calibration=cfg.calibration)
    mae_head = MaeQuantileHead.train(data, seed=cfg.seed)

    model = TrainedModel(
        config=cfg,
        feature_version=feature_version,
        dataset_hash=dataset_hash,
        base_model=final_model,
        calibrator=final_calibrator,
        stop_head=stop_head,
        mae_head=mae_head,
    )

    manifest: dict[str, Any] = {
        "version": MODEL_VERSION,
        "kind": "ml_confidence_model",
        "pipeline": "ss-046",
        "feature_version": feature_version,
        "dataset_hash": dataset_hash,
        "rows": int(data.shape[0]),
        "model_type": cfg.kind,
        "seed": cfg.seed,
        "config": cfg.to_dict(),
        "metrics": calibration,
        "gate": gate.to_dict(),
        "folds": fold_rows,
        "stop_head": stop_head.metrics if stop_head is not None else None,
        "mae_head": mae_head.metrics if mae_head is not None else None,
        "promotable": gate.passed,
    }

    full_payload: dict[str, Any] = dict(manifest)
    full_payload["model"] = model.to_payload()
    sha = artifact_sha256(full_payload)
    full_payload["artifact_sha256"] = sha
    manifest["artifact_sha256"] = sha
    manifest["artifact_uri"] = f"local://models/{sha}.json"

    artifact_path: Path | None = None
    manifest_path: Path | None = None
    if gate.passed:
        root = _resolve_artifact_dir(artifact_dir)
        models_dir = root / "models"
        artifact_path = models_dir / f"{sha}.json"
        manifest_path = models_dir / f"{sha}.manifest.json"
        artifact_bytes = (
            json.dumps(full_payload, sort_keys=True, indent=2, allow_nan=False)
            + "\n"
        ).encode("utf-8")
        if len(artifact_bytes) > MAX_ARTIFACT_BYTES:
            raise ValueError(
                f"model artifact is {len(artifact_bytes)} bytes, above the "
                f"{MAX_ARTIFACT_BYTES} byte cap"
            )
        manifest_bytes = (
            json.dumps(manifest, sort_keys=True, indent=2, allow_nan=False) + "\n"
        ).encode("utf-8")
        _atomic_write(artifact_path, artifact_bytes)
        _atomic_write(manifest_path, manifest_bytes)

    return TrainingResult(
        manifest=manifest,
        model=model,
        gate=gate,
        artifact_sha256=sha,
        artifact_path=artifact_path,
        manifest_path=manifest_path,
    )


def load_trained_model(path: Path | str) -> TrainedModel:
    """Load the inference bundle from a saved artifact JSON."""
    payload = json.loads(Path(path).read_text(encoding="utf-8"))
    model_payload = payload.get("model")
    if not isinstance(model_payload, dict):
        raise ValueError(f"{path} is not a full model artifact")
    return TrainedModel.from_payload(model_payload)
