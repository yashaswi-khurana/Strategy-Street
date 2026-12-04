"""CLI shim for ``python -m engine.ml.dataset``."""

from ml.dataset import (
    DATASET_COLUMNS,
    DATASET_VERSION,
    DatasetBuildResult,
    build_dataset,
    canonical_bars_sha256,
    canonical_dataset_sha256,
    main,
)

__all__ = [
    "DATASET_COLUMNS",
    "DATASET_VERSION",
    "DatasetBuildResult",
    "build_dataset",
    "canonical_bars_sha256",
    "canonical_dataset_sha256",
    "main",
]

if __name__ == "__main__":
    raise SystemExit(main())
