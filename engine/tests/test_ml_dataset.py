"""Tests for SS-045 leakage-safe ML dataset pipeline."""

from __future__ import annotations

import hashlib
import json
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path

import numpy as np
import pandas as pd

from costs import Segment
from ml.dataset import build_dataset, canonical_bars_sha256
from ml.features import FEATURE_COLUMNS, FEATURE_VERSION, build_features
from ml.labels import LabelConfig, triple_barrier_labels
from ml.splits import purged_walkforward_splits

IST = timezone(timedelta(hours=5, minutes=30))
ENGINE_ROOT = Path(__file__).resolve().parents[1]


def _make_session_bars(
    days: int = 15,
    bars_per_day: int = 30,
    start: datetime | None = None,
) -> pd.DataFrame:
    """Deterministic multi-session OHLCV with non-zero volume variance."""
    rows: list[dict[str, object]] = []
    day = start or datetime(2024, 1, 2, 9, 15, tzinfo=IST)
    idx = 0
    added = 0
    while added < days:
        if day.weekday() < 5:
            for b in range(bars_per_day):
                close = 100.0 + 0.05 * idx + 0.6 * np.sin(idx / 3.0)
                rows.append(
                    {
                        "bucket_time": day + timedelta(minutes=5 * b),
                        "open": close - 0.05,
                        "high": close + 0.4,
                        "low": close - 0.4,
                        "close": close,
                        "volume": 10_000 + (idx % 7) * 750,
                        "oi": 0,
                    }
                )
                idx += 1
            added += 1
        day += timedelta(days=1)
    return pd.DataFrame(rows)


def test_features_are_causal_under_future_sentinel() -> None:
    df = _make_session_bars(days=12, bars_per_day=30)
    cut = len(df) // 2

    baseline = build_features(df)
    mutated = df.copy()
    future = mutated.index > cut
    for column in ("open", "high", "low", "close"):
        mutated.loc[future, column] = mutated.loc[future, column] * 7.0 + 13.0
    mutated.loc[future, "volume"] = mutated.loc[future, "volume"] * 11 + 1
    sentinel = build_features(mutated)

    pd.testing.assert_frame_equal(
        baseline.loc[:cut, ["bucket_time", *FEATURE_COLUMNS]],
        sentinel.loc[:cut, ["bucket_time", *FEATURE_COLUMNS]],
        check_exact=True,
    )
    assert baseline.attrs["feature_version"] == FEATURE_VERSION


def test_barrier_first_and_hand_computed_cost_label() -> None:
    ts = [
        datetime(2024, 1, 2, 9, 15, tzinfo=IST),
        datetime(2024, 1, 2, 9, 20, tzinfo=IST),
        datetime(2024, 1, 2, 9, 25, tzinfo=IST),
    ]
    df = pd.DataFrame(
        {
            "bucket_time": ts,
            "open": [100.0, 100.0, 102.0],
            "high": [101.0, 103.0, 102.5],
            "low": [99.0, 99.5, 101.0],
            "close": [100.0, 102.0, 102.0],
            "volume": [10_000, 12_000, 11_000],
            "oi": [0, 0, 0],
        }
    )
    cfg = LabelConfig(
        horizon="intraday",
        profit_target_pct=Decimal("0.02"),
        stop_loss_pct=Decimal("0.01"),
        max_bars=2,
        notional=Decimal("100000"),
        segment=Segment.EQUITY_INTRADAY,
    )
    labels = triple_barrier_labels(df, cfg)
    row = labels.loc[0]

    # Entry at bar 1 open=100, profit barrier=102, qty=1000.
    # Gross = (102-100)*1000 = 2000.00
    # Entry buy intraday charges = 30.22; exit sell 1,02,000 = 52.79.
    # Net = 2000.00 - 83.01 = 1916.99; return = 1916.99 / 100000.
    assert row["barrier"] == "profit_target"
    assert row["entry_price"] == "100.00"
    assert row["exit_price"] == "102.00"
    assert row["gross_pnl"] == "2000.00"
    assert row["charges"] == "83.01"
    assert row["net_pnl"] == "1916.99"
    assert row["label"] == 1
    assert Decimal(str(row["label_return"])) == Decimal("0.0191699000")
    assert row["entry_index"] == 1
    assert row["exit_index"] == 1
    assert row["label_end_time"] == ts[1]

    # Both barriers in the same bar: conservative stop-first convention.
    both = df.copy()
    both.loc[1, "high"] = 105.0
    both.loc[1, "low"] = 98.0
    both_labels = triple_barrier_labels(both, cfg)
    assert both_labels.loc[0, "barrier"] == "stop_loss"
    assert both_labels.loc[0, "exit_price"] == "99.00"


def test_long_term_horizon_uses_delivery_segment() -> None:
    cfg = LabelConfig(horizon="long_term")
    assert cfg.resolved_segment is Segment.EQUITY_DELIVERY
    assert cfg.to_dict()["cost_config_version"] == "1.0.0"


def test_source_hash_matches_ss042_canonical_layout() -> None:
    df = pd.DataFrame(
        {
            "bucket_time": [datetime(2024, 1, 2, 9, 15, tzinfo=IST)],
            "open": [100.0],
            "high": [101.0],
            "low": [99.0],
            "close": [100.5],
            "volume": [1234],
            "oi": [0],
        }
    )
    row = "2024-01-02T03:45:00Z|100.0000|101.0000|99.0000|100.5000|1234|0\n"
    expected = hashlib.sha256(
        b"strategy-street-bars/v1\n" + row.encode("utf-8")
    ).hexdigest()
    assert canonical_bars_sha256(df) == expected


def test_purged_walkforward_folds_are_disjoint_and_session_aware(
    tmp_path: Path,
) -> None:
    df = _make_session_bars(days=20, bars_per_day=30)
    built = build_dataset(
        df,
        symbol="TCS",
        tf="5m",
        artifact_dir=tmp_path,
    )
    frame = built.frame
    times = pd.DatetimeIndex(frame["bucket_time"])
    label_ends = pd.DatetimeIndex(frame["label_end_time"])
    times_ns = times.asi8
    label_ns = label_ends.asi8

    folds = purged_walkforward_splits(
        frame["bucket_time"],
        frame["label_end_time"],
        n_splits=3,
        embargo_bars=4,
        by_session=True,
    )
    assert len(folds) == 3

    all_test: list[int] = []
    for fold in folds:
        train = fold.train_idx
        test = fold.test_idx
        assert np.intersect1d(train, test).size == 0
        assert len(train) > 0 and len(test) > 0

        # Purge: no retained training label may reach the test fold.
        assert label_ns[train].max() < times_ns[int(test[0])]
        # Embargo: a clean row gap immediately before the test fold.
        assert int(train.max()) < int(test[0]) - 4
        # Session snapping: train and test live on different IST dates.
        assert times[int(train[-1])].date() < times[int(test[0])].date()

        all_test.extend(int(i) for i in test)

    # Test folds are pairwise disjoint.
    assert len(all_test) == len(set(all_test))

    # Test labels do not cross into the next test fold.
    for current, following in zip(folds, folds[1:]):
        assert label_ns[current.test_idx].max() < times_ns[int(following.test_idx[0])]


def test_build_twice_hash_and_manifest_are_reproducible(tmp_path: Path) -> None:
    df = _make_session_bars(days=16, bars_per_day=30)
    kwargs = {
        "symbol": "TCS",
        "tf": "5m",
        "mode": "intraday",
    }
    first = build_dataset(df, artifact_dir=tmp_path / "a", **kwargs)  # type: ignore[arg-type]
    second = build_dataset(df, artifact_dir=tmp_path / "b", **kwargs)  # type: ignore[arg-type]

    assert first.manifest == second.manifest
    assert first.manifest["sha256"] == second.manifest["sha256"]
    assert first.parquet_path.read_bytes() == second.parquet_path.read_bytes()

    manifest = first.manifest
    required = {
        "symbol",
        "tf",
        "from",
        "to",
        "feature_version",
        "label_config",
        "rows",
        "sha256",
    }
    assert required.issubset(manifest)
    sha = manifest["sha256"]
    assert isinstance(sha, str) and len(sha) == 64
    assert manifest["dataset_hash"] == sha
    assert manifest["dataset_uri"] == f"local://datasets/{sha}.parquet"
    assert manifest["feature_version"] == FEATURE_VERSION
    assert manifest["rows"] == len(first.frame)
    assert len(manifest["source_sha256"]) == 64
    assert manifest["artifact_sha256"] == hashlib.sha256(
        first.parquet_path.read_bytes()
    ).hexdigest()

    assert first.parquet_path == (
        tmp_path / "a" / "datasets" / f"{sha}.parquet"
    )
    assert first.manifest_path.exists()
    stored = pd.read_parquet(first.parquet_path)
    assert len(stored) == manifest["rows"]
    assert list(stored.columns) == manifest["columns"]
    assert stored["label"].notna().all()


def test_dataset_cli_writes_manifest_and_artifact(tmp_path: Path) -> None:
    df = _make_session_bars(days=12, bars_per_day=30)
    csv_path = tmp_path / "bars.csv"
    df.to_csv(csv_path, index=False)
    artifact_dir = tmp_path / "artifacts"
    from_iso = pd.Timestamp(df["bucket_time"].iloc[0]).isoformat()
    to_iso = pd.Timestamp(df["bucket_time"].iloc[-1]).isoformat()

    proc = subprocess.run(
        [
            sys.executable,
            "-m",
            "engine.ml.dataset",
            "--symbol",
            "TCS",
            "--tf",
            "5m",
            "--from",
            from_iso,
            "--to",
            to_iso,
            "--mode",
            "intraday",
            "--csv",
            str(csv_path),
            "--artifact-dir",
            str(artifact_dir),
        ],
        cwd=ENGINE_ROOT,
        capture_output=True,
        text=True,
        check=False,
    )
    assert proc.returncode == 0, proc.stderr
    manifest = json.loads(proc.stdout)
    assert manifest["symbol"] == "TCS"
    assert manifest["rows"] > 0
    sha = manifest["sha256"]
    assert (artifact_dir / "datasets" / f"{sha}.parquet").exists()
    assert (artifact_dir / "datasets" / f"{sha}.manifest.json").exists()
