"""CLI for the SS-052 model registry.

Examples::

    python -m ml.registry_cli --root /tmp/registry list --model-id confidence
    python -m ml.registry_cli --root /tmp/registry promote \
        --model-id confidence --version 2
    python -m ml.registry_cli --root /tmp/registry rollback --model-id confidence
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from typing import Sequence

from ml.registry import ModelRegistry


def _parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="python -m ml.registry_cli")
    parser.add_argument("--root", default=None, help="Registry root directory.")
    sub = parser.add_subparsers(dest="command", required=True)

    register = sub.add_parser("register", help="Register an artifact.")
    register.add_argument("--artifact", required=True)
    register.add_argument("--model-id", required=True)
    register.add_argument("--version", required=True)
    register.add_argument("--dataset-hash", required=True)
    register.add_argument("--feature-version", required=True)
    register.add_argument(
        "--stage", choices=["shadow", "active", "retired"], default="shadow"
    )
    register.add_argument("--metrics", default="{}")
    register.add_argument("--hyperparameters", default="{}")

    list_cmd = sub.add_parser("list", help="List versions.")
    list_cmd.add_argument("--model-id", required=True)

    promote = sub.add_parser("promote", help="Promote a version to active.")
    promote.add_argument("--model-id", required=True)
    promote.add_argument("--version", required=True)

    rollback = sub.add_parser(
        "rollback", help="Roll back to the latest retired version."
    )
    rollback.add_argument("--model-id", required=True)

    diff = sub.add_parser("diff", help="Diff two versions.")
    diff.add_argument("--model-id", required=True)
    diff.add_argument("--left", required=True)
    diff.add_argument("--right", required=True)
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    args = _parser().parse_args(argv)
    registry = ModelRegistry(args.root)
    if args.command == "register":
        record = registry.register(
            Path(args.artifact),
            model_id=args.model_id,
            version=args.version,
            dataset_hash=args.dataset_hash,
            feature_version=args.feature_version,
            hyperparameters=json.loads(args.hyperparameters),
            metrics=json.loads(args.metrics),
            stage=args.stage,
        )
        print(json.dumps(record.to_dict(), indent=2, sort_keys=True))
    elif args.command == "list":
        print(
            json.dumps(
                [record.to_dict() for record in registry.list_versions(args.model_id)],
                indent=2,
                sort_keys=True,
            )
        )
    elif args.command == "promote":
        print(
            json.dumps(
                registry.promote(args.model_id, args.version).to_dict(),
                indent=2,
                sort_keys=True,
            )
        )
    elif args.command == "rollback":
        print(
            json.dumps(
                registry.rollback(args.model_id).to_dict(),
                indent=2,
                sort_keys=True,
            )
        )
    else:
        print(
            json.dumps(
                registry.diff(args.model_id, args.left, args.right),
                indent=2,
                sort_keys=True,
            )
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
