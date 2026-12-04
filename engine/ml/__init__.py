"""Leakage-safe ML dataset (SS-045) and confidence model (SS-046)."""

from .calibration import (
    Calibrator,
    ConfidenceBucket,
    calibration_summary,
    confidence_buckets,
    expected_calibration_error,
)
from .dataset import (
    DATASET_COLUMNS,
    DATASET_VERSION,
    DatasetBuildResult,
    build_dataset,
    canonical_bars_sha256,
    canonical_dataset_sha256,
)
from .features import FEATURE_COLUMNS, FEATURE_VERSION, FeatureBuilder, build_features
from .gate import (
    GateConfig,
    GateResult,
    deflated_sharpe_ratio,
    minimum_track_record_length,
    probability_of_backtest_overfitting,
)
from .labels import (
    LABEL_COLUMNS,
    LABEL_VERSION,
    LabelConfig,
    default_label_config,
    triple_barrier_labels,
)
from .model import (
    ModelConfig,
    TrainedModel,
    load_trained_model,
    train_model,
)
from .registry import ABRouter, ModelRegistry, ModelVersion, RegistryError
from .splits import (
    PurgedSplit,
    purged_split_pairs,
    purged_walkforward_splits,
)
from .stop_model import (
    StopModelConfig,
    StopRiskModel,
    load_stop_model,
    save_stop_model,
)

__all__ = [
    "Calibrator",
    "ConfidenceBucket",
    "DATASET_COLUMNS",
    "DATASET_VERSION",
    "DatasetBuildResult",
    "FEATURE_COLUMNS",
    "FEATURE_VERSION",
    "FeatureBuilder",
    "GateConfig",
    "GateResult",
    "LABEL_COLUMNS",
    "LABEL_VERSION",
    "LabelConfig",
    "ABRouter",
    "ModelConfig",
    "ModelRegistry",
    "ModelVersion",
    "PurgedSplit",
    "RegistryError",
    "StopModelConfig",
    "StopRiskModel",
    "TrainedModel",
    "build_dataset",
    "build_features",
    "canonical_bars_sha256",
    "calibration_summary",
    "canonical_bars_sha256",
    "canonical_dataset_sha256",
    "confidence_buckets",
    "deflated_sharpe_ratio",
    "default_label_config",
    "expected_calibration_error",
    "load_stop_model",
    "load_trained_model",
    "minimum_track_record_length",
    "probability_of_backtest_overfitting",
    "save_stop_model",
    "purged_split_pairs",
    "purged_walkforward_splits",
    "train_model",
    "triple_barrier_labels",
]
