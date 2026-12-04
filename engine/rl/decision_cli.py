"""CLI for full buy/sell/size/stop RL training (SS-050 extension).

Example::

    python -m rl.decision_cli --dataset /tmp/dataset.parquet \
        --n-splits 4 --seed 7 --artifact-dir /tmp/strategy-street-artifacts
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from typing import Sequence

import pandas as pd

from ml.registry import ModelRegistry

from .decision_train import (
    DecisionConfig,
    make_decision_episodes,
    train_decision_policy,
)


def _parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="python -m rl.decision_cli")
    parser.add_argument("--dataset", required=True, help="SS-045 parquet dataset.")
    parser.add_argument("--n-splits", type=int, default=4)
    parser.add_argument("--seed", type=int, default=7)
    parser.add_argument("--epsilon", type=float, default=0.25)
    parser.add_argument("--epsilon-decay", type=float, default=0.995)
    parser.add_argument("--alpha", type=float, default=0.1)
    parser.add_argument("--min-trades", type=int, default=3)
    parser.add_argument("--model-id", default="rl_decision")
    parser.add_argument("--model-version", default="1")
    parser.add_argument("--artifact-dir", default=None)
    parser.add_argument(
        "--registry",
        default=None,
        help="Optional registry root; registers/promotes on pass.",
    )
    parser.add_argument("--json", default="-", dest="json_out")
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    args = _parser().parse_args(argv)
    frame = pd.read_parquet(Path(args.dataset))
    episodes = make_decision_episodes(frame, n_splits=args.n_splits)
    if len(episodes) < 2:
        raise SystemExit("need at least 2 purged folds for train/eval split")
    registry = ModelRegistry(args.registry) if args.registry else None
    result = train_decision_policy(
        episodes[:-1],
        eval_episodes=episodes[-1:],
        config=DecisionConfig(
            seed=args.seed,
            epsilon=args.epsilon,
            epsilon_decay=args.epsilon_decay,
            alpha=args.alpha,
            min_trades=args.min_trades,
            dataset_hash=Path(args.dataset).stem,
            model_id=args.model_id,
            model_version=args.model_version,
        ),
        artifact_dir=args.artifact_dir,
        registry=registry,
    )
    payload = json.dumps(result.manifest, sort_keys=True, indent=2)
    if args.json_out == "-":
        print(payload)
    else:
        Path(args.json_out).write_text(payload + "\n", encoding="utf-8")
    return 0 if result.gate.passed else 2


if __name__ == "__main__":
    raise SystemExit(main())
