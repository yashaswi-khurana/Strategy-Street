"""Train the full decision policy from multi-source datasets (SS-050 extension).

Each source is an SS-045-compatible parquet export:

- ``backtest``: dataset rows backing completed backtests
- ``paper``: dataset rows covering paper-trading decisions
- ``actual``: rows from actual/paper order audit windows (empty until live)

The sources are concatenated, purged folds are rebuilt, and the existing
``train_decision_policy`` gate decides whether the policy may be promoted.
Exports are intentionally explicit files: training never silently consumes a
live table without a dataset hash.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from typing import Any, Sequence

import pandas as pd

from ml.registry import ModelRegistry

from .decision_train import (
    DecisionConfig,
    make_decision_episodes,
    train_decision_policy,
)

SOURCE_NAMES: tuple[str, ...] = ("backtest", "paper", "actual")


def train_from_sources(
    *,
    backtest: Path | str | None = None,
    paper: Path | str | None = None,
    actual: Path | str | None = None,
    seed: int = 7,
    n_splits: int = 2,
    output: Path | str | None = None,
    artifact_dir: Path | str | None = None,
    registry: ModelRegistry | None = None,
    model_id: str = "rl_decision",
    model_version: str = "1",
) -> dict[str, Any]:
    paths = {"backtest": backtest, "paper": paper, "actual": actual}
    frames: list[pd.DataFrame] = []
    counts: dict[str, int] = {}
    for name in SOURCE_NAMES:
        raw = paths[name]
        if raw is None:
            counts[name] = 0
            continue
        path = Path(raw)
        if not path.exists():
            raise FileNotFoundError(f"{name} dataset not found: {path}")
        frame = pd.read_parquet(path)
        frame = frame.copy()
        frame["source"] = name
        counts[name] = int(len(frame))
        frames.append(frame)
    if not frames:
        raise ValueError("no source datasets supplied")
    combined = (
        pd.concat(frames, ignore_index=True)
        .sort_values("bucket_time", kind="mergesort")
        .drop_duplicates(subset=["bucket_time"], keep="first")
        .reset_index(drop=True)
    )
    episodes = make_decision_episodes(combined, n_splits=n_splits)
    if len(episodes) < 2:
        raise ValueError("need at least 2 purged folds for train/eval split")
    result = train_decision_policy(
        episodes[:-1],
        eval_episodes=episodes[-1:],
        config=DecisionConfig(
            seed=seed,
            dataset_hash=_combined_hash(combined),
            model_id=model_id,
            model_version=model_version,
        ),
        artifact_dir=artifact_dir,
        registry=registry,
    )
    manifest = dict(result.manifest)
    manifest["sources"] = counts
    manifest["source_list"] = [name for name in SOURCE_NAMES if counts[name] > 0]
    if output is not None:
        target = Path(output)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(
            json.dumps(manifest, sort_keys=True, indent=2, allow_nan=False) + "\n",
            encoding="utf-8",
        )
    return manifest


def _combined_hash(frame: pd.DataFrame) -> str:
    import hashlib

    payload = frame.sort_values("bucket_time", kind="mergesort").to_csv(
        index=False
    )
    return hashlib.sha256(payload.encode("utf-8")).hexdigest()


def _parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="python -m rl.train_sources")
    parser.add_argument("--backtest", default=None, help="Backtest dataset parquet.")
    parser.add_argument("--paper", default=None, help="Paper dataset parquet.")
    parser.add_argument("--actual", default=None, help="Actual-trade dataset parquet.")
    parser.add_argument("--seed", type=int, default=7)
    parser.add_argument("--n-splits", type=int, default=2)
    parser.add_argument("--output", default=None, help="Manifest output path.")
    parser.add_argument("--artifact-dir", default=None)
    parser.add_argument("--registry", default=None)
    parser.add_argument("--model-id", default="rl_decision")
    parser.add_argument("--model-version", default="1")
    parser.add_argument("--json", default="-", dest="json_out")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    args = _parser().parse_args(argv)
    registry = ModelRegistry(args.registry) if args.registry else None
    manifest = train_from_sources(
        backtest=args.backtest,
        paper=args.paper,
        actual=args.actual,
        seed=args.seed,
        n_splits=args.n_splits,
        output=args.output,
        artifact_dir=args.artifact_dir,
        registry=registry,
        model_id=args.model_id,
        model_version=args.model_version,
    )
    payload = json.dumps(manifest, sort_keys=True, indent=2)
    if args.json_out == "-":
        print(payload)
    else:
        Path(args.json_out).write_text(payload + "\n", encoding="utf-8")
    return 0 if manifest.get("promotable") else 2


if __name__ == "__main__":
    raise SystemExit(main())
