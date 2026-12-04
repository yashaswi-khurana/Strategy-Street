"""CLI for SS-046 confidence-model training.

Examples::

    python -m ml.train --dataset-hash <sha256> --model lightgbm
    python -m ml.train --dataset datasets/<sha>.parquet --model logistic

A rejected model prints ``"promotable": false`` and exits with status 2; no
artifact is written, so it cannot be loaded or promoted downstream.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path
from typing import Sequence

import pandas as pd

from ml.dataset import DEFAULT_ARTIFACT_DIR, _coerce_ist_timestamp
from ml.features import FEATURE_VERSION
from ml.model import ModelConfig, train_model

_HASH_PATTERN = re.compile(r"^[0-9a-f]{64}$")


def _resolve_dataset_path(args: argparse.Namespace) -> Path:
    if args.dataset is not None:
        return Path(args.dataset).expanduser()
    if args.dataset_hash is not None:
        root = Path(
            args.artifact_dir or DEFAULT_ARTIFACT_DIR
        ).expanduser().resolve()
        return root / "datasets" / f"{args.dataset_hash}.parquet"
    raise ValueError("one of --dataset or --dataset-hash is required")


def _load_dataset(path: Path) -> pd.DataFrame:
    if not path.exists():
        raise FileNotFoundError(f"dataset not found: {path}")
    if path.suffix.lower() == ".csv":
        frame = pd.read_csv(path)
        for column in ("bucket_time", "label_end_time"):
            if column in frame.columns:
                frame[column] = [
                    _coerce_ist_timestamp(value) for value in frame[column]
                ]
        return frame
    return pd.read_parquet(path)


def _dataset_hash(args: argparse.Namespace, path: Path) -> str:
    if args.dataset_hash is not None:
        return str(args.dataset_hash)
    candidate = path.stem
    if _HASH_PATTERN.match(candidate):
        return candidate
    return ""


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="python -m ml.train",
        description="Train and gate the SS-046 calibrated confidence model.",
    )
    parser.add_argument("--dataset", default=None, help="Parquet or CSV dataset.")
    parser.add_argument(
        "--dataset-hash",
        default=None,
        help="SS-045 dataset hash under ARTIFACT_DIR/datasets.",
    )
    parser.add_argument(
        "--model",
        dest="kind",
        choices=["logistic", "lightgbm"],
        default="lightgbm",
    )
    parser.add_argument("--seed", type=int, default=7)
    parser.add_argument(
        "--calibration", choices=["isotonic", "platt"], default="isotonic"
    )
    parser.add_argument("--n-splits", type=int, default=4)
    parser.add_argument("--decision-threshold", type=float, default=0.5)
    parser.add_argument("--ece-max", type=float, default=0.10)
    parser.add_argument("--dsr-min", type=float, default=0.95)
    parser.add_argument("--pbo-max", type=float, default=0.50)
    parser.add_argument("--min-trades", type=int, default=10)
    parser.add_argument(
        "--no-edge",
        action="store_true",
        help="Disable the gated-vs-ungated expectancy requirement.",
    )
    parser.add_argument(
        "--no-mintrl",
        action="store_true",
        help="Disable the minimum-track-record gate (tests/short samples).",
    )
    parser.add_argument(
        "--artifact-dir",
        default=None,
        help="Override ARTIFACT_DIR for this run.",
    )
    parser.add_argument(
        "--json",
        nargs="?",
        const="-",
        default="-",
        dest="json_out",
        help="Write the manifest to this path (default: stdout).",
    )
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = _build_parser()
    args = parser.parse_args(argv)
    try:
        path = _resolve_dataset_path(args)
        frame = _load_dataset(path)
    except (OSError, ValueError) as exc:
        parser.error(str(exc))

    config = ModelConfig(
        kind=args.kind,
        seed=args.seed,
        calibration=args.calibration,
        n_splits=args.n_splits,
        decision_threshold=args.decision_threshold,
        ece_max=args.ece_max,
        dsr_min=args.dsr_min,
        pbo_max=args.pbo_max,
        min_trades=args.min_trades,
        require_edge=not args.no_edge,
        require_mintrl=not args.no_mintrl,
    )
    result = train_model(
        frame,
        config=config,
        dataset_hash=_dataset_hash(args, path),
        feature_version=FEATURE_VERSION,
        artifact_dir=args.artifact_dir,
    )

    payload = json.dumps(result.manifest, sort_keys=True, indent=2)
    if args.json_out not in (None, "-"):
        Path(args.json_out).write_text(payload + "\n", encoding="utf-8")
    else:
        print(payload)

    if not result.promotable:
        print(
            "model rejected by overfitting gate: "
            + ", ".join(result.gate.reasons),
            file=sys.stderr,
        )
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
