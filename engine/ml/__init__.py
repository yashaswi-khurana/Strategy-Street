"""Leakage-safe ML dataset pipeline (SS-045)."""

from .dataset import (
    DATASET_COLUMNS,
    DATASET_VERSION,
    DatasetBuildResult,
    build_dataset,
    canonical_bars_sha256,
    canonical_dataset_sha256,
)
from .features import FEATURE_COLUMNS, FEATURE_VERSION, FeatureBuilder, build_features
from .labels import (
    LABEL_COLUMNS,
    LABEL_VERSION,
    LabelConfig,
    default_label_config,
    triple_barrier_labels,
)
from .splits import (
    PurgedSplit,
    purged_split_pairs,
    purged_walkforward_splits,
)

__all__ = [
    "DATASET_COLUMNS",
    "DATASET_VERSION",
    "DatasetBuildResult",
    "FEATURE_COLUMNS",
    "FEATURE_VERSION",
    "FeatureBuilder",
    "LABEL_COLUMNS",
    "LABEL_VERSION",
    "LabelConfig",
    "PurgedSplit",
    "build_dataset",
    "build_features",
    "canonical_bars_sha256",
    "canonical_dataset_sha256",
    "default_label_config",
    "purged_split_pairs",
    "purged_walkforward_splits",
    "triple_barrier_labels",
]
