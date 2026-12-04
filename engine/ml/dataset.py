"""Leakage-safe ML dataset builder, manifest, and CLI (SS-045).

The builder combines causal features (:mod:`ml.features`) with triple-barrier
labels (:mod:`ml.labels`), drops warm-up/unresolved rows, and writes a
content-addressed parquet artifact plus a deterministic manifest under
``ARTIFACT_DIR`` (default ``/tmp/strategy-street-artifacts``).

Pinning follows SS-042/ADR-0031: the artifact lives at
``datasets/{sha256}.parquet`` and the manifest exposes both ``dataset_hash``
and the ``local://datasets/{sha256}.parquet`` URI. Unlike the raw-bar pin, the
ML hash covers features and labels too, so a feature-version or label-config
change necessarily changes the artifact identity.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import struct
import tempfile
from dataclasses import dataclass
from decimal import ROUND_HALF_UP, Decimal
from pathlib import Path
from typing import Any, Final, Literal, Sequence

import numpy as np
import pandas as pd

from engine.marketcal import Calendar
from ml.features import FEATURE_COLUMNS, FEATURE_VERSION, build_features
from ml.labels import (
    LABEL_COLUMNS,
    LabelConfig,
    default_label_config,
    triple_barrier_labels,
)
from sdk import validate_input_frame

DATASET_VERSION: Final[int] = 1
DATASET_HASH_TAG: Final[bytes] = b"strategy-street-ml-dataset/v1\n"
BARS_HASH_TAG: Final[bytes] = b"strategy-street-bars/v1\n"
MAX_ARTIFACT_BYTES: Final[int] = 256 * 1024 * 1024
DEFAULT_ARTIFACT_DIR: Final[str] = "/tmp/strategy-street-artifacts"
IST_TIMEZONE: Final[str] = "Asia/Kolkata"

DatasetMode = Literal["intraday", "long_term"]

DATASET_COLUMNS: tuple[str, ...] = (
    "bucket_time",
    "open",
    "high",
    "low",
    "close",
    "volume",
    "oi",
    *FEATURE_COLUMNS,
    *LABEL_COLUMNS,
)


@dataclass(frozen=True, slots=True)
class DatasetBuildResult:
    """Result of one deterministic dataset build."""

    manifest: dict[str, Any]
    frame: pd.DataFrame
    parquet_path: Path
    manifest_path: Path

    def to_dict(self) -> dict[str, Any]:
        return dict(self.manifest)


def _resolve_artifact_dir(artifact_dir: Path | str | None) -> Path:
    raw = (
        artifact_dir
        if artifact_dir is not None
        else os.getenv("ARTIFACT_DIR", DEFAULT_ARTIFACT_DIR)
    )
    return Path(raw).expanduser().resolve()


def _coerce_ist_timestamp(value: str | pd.Timestamp | None) -> pd.Timestamp | None:
    if value is None:
        return None
    ts = pd.Timestamp(value)
    if ts.tzinfo is None:
        return ts.tz_localize(IST_TIMEZONE)
    return ts.tz_convert(IST_TIMEZONE)


def _canonical_value(value: Any) -> str:
    if value is None:
        return ""
    try:
        if bool(pd.isna(value)):
            return ""
    except (TypeError, ValueError):
        pass
    if isinstance(value, pd.Timestamp):
        return str(int(value.value))
    if isinstance(value, (bool, np.bool_)):
        return "1" if bool(value) else "0"
    if isinstance(value, (int, np.integer)):
        return str(int(value))
    if isinstance(value, (float, np.floating)):
        return struct.pack(">d", float(value)).hex()
    return str(value)


def canonical_dataset_sha256(
    frame: pd.DataFrame,
    *,
    feature_version: str,
    label_config: dict[str, Any],
) -> str:
    """Hash the canonical dataset rows, independent of the parquet encoding."""
    digest = hashlib.sha256()
    digest.update(DATASET_HASH_TAG)
    digest.update(feature_version.encode("utf-8"))
    digest.update(b"\n")
    digest.update(
        json.dumps(
            label_config, sort_keys=True, separators=(",", ":"), allow_nan=False
        ).encode("utf-8")
    )
    digest.update(b"\n")
    digest.update("|".join(frame.columns).encode("utf-8"))
    digest.update(b"\n")
    for row in frame.itertuples(index=False, name=None):
        digest.update(
            ("|".join(_canonical_value(value) for value in row) + "\n").encode(
                "utf-8"
            )
        )
    return digest.hexdigest()


def _go_rfc3339nano(value: Any) -> str:
    """Format a timestamp like Go's ``time.RFC3339Nano`` in UTC.

    Matches the SS-042 canonical-row layout (``Z`` suffix, trimmed fractional
    zeros, no fraction when the nanosecond component is zero).
    """
    ts = pd.Timestamp(value).tz_convert("UTC")
    base = ts.strftime("%Y-%m-%dT%H:%M:%S")
    nanos = int(ts.nanosecond)
    if nanos == 0:
        return f"{base}Z"
    fraction = f"{nanos:09d}".rstrip("0")
    return f"{base}.{fraction}Z"


def canonical_bars_sha256(df: pd.DataFrame) -> str:
    """SS-042/ADR-0031-style hash over canonical OHLCV bars.

    Kept as a separate provenance field so an ML dataset can be tied back to
    the exact upstream bar snapshot that produced it. The row layout mirrors
    ``api/internal/dataset.Hash`` exactly: UTC RFC3339Nano timestamp, prices
    fixed at 4 decimals, then volume and OI as base-10 integers.
    """
    digest = hashlib.sha256()
    digest.update(BARS_HASH_TAG)
    ordered = df.sort_values("bucket_time", kind="mergesort")
    bars = ordered[["bucket_time", "open", "high", "low", "close", "volume", "oi"]]
    for row in bars.itertuples(index=False, name=None):
        (
            ts_value,
            open_value,
            high_value,
            low_value,
            close_value,
            volume_value,
            oi_value,
        ) = row
        prices = [
            Decimal(str(float(value))).quantize(
                Decimal("0.0001"), rounding=ROUND_HALF_UP
            )
            for value in (open_value, high_value, low_value, close_value)
        ]
        text = "|".join(
            [
                _go_rfc3339nano(ts_value),
                *(format(price, "f") for price in prices),
                str(int(volume_value)),
                str(int(oi_value)),
            ]
        )
        digest.update((text + "\n").encode("utf-8"))
    return digest.hexdigest()


def _parquet_bytes(frame: pd.DataFrame) -> bytes:
    try:
        import pyarrow as pa  # type: ignore[import-untyped]
        import pyarrow.parquet as pq  # type: ignore[import-untyped]
    except ImportError as exc:  # pragma: no cover - dependency is declared
        raise RuntimeError(
            "pyarrow is required to write the SS-045 parquet artifact"
        ) from exc

    table = pa.Table.from_pandas(frame, preserve_index=False)
    sink = pa.BufferOutputStream()
    pq.write_table(table, sink, compression="snappy")
    data = bytes(sink.getvalue().to_pybytes())
    if len(data) > MAX_ARTIFACT_BYTES:
        raise ValueError(
            f"dataset artifact is {len(data)} bytes, above the "
            f"{MAX_ARTIFACT_BYTES} byte cap"
        )
    return data


def _atomic_write(path: Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    descriptor, tmp_name = tempfile.mkstemp(
        dir=path.parent, prefix=f".{path.name}.", suffix=".tmp"
    )
    tmp_path = Path(tmp_name)
    try:
        with os.fdopen(descriptor, "wb") as handle:
            handle.write(data)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(tmp_path, path)
    finally:
        if tmp_path.exists():
            tmp_path.unlink()


def build_dataset(
    df: pd.DataFrame,
    *,
    symbol: str,
    tf: str,
    mode: DatasetMode = "intraday",
    from_ts: str | pd.Timestamp | None = None,
    to_ts: str | pd.Timestamp | None = None,
    feature_version: str = FEATURE_VERSION,
    label_config: LabelConfig | None = None,
    artifact_dir: Path | str | None = None,
    base_signal: Sequence[int] | pd.Series | None = None,
    calendar: Calendar | None = None,
) -> DatasetBuildResult:
    """Build a deterministic, leakage-safe ML dataset artifact.

    Rows are ordered by ``bucket_time``. Warm-up rows with incomplete features
    and tail rows whose triple-barrier label is unresolved are dropped. The
    returned manifest is JSON-safe and free of timestamps or absolute paths so
    building the same inputs twice produces the same manifest and hash.
    """
    if not symbol.strip():
        raise ValueError("symbol must not be empty")
    if not tf.strip():
        raise ValueError("tf must not be empty")
    validate_input_frame(df)

    cfg = label_config or default_label_config(mode)
    if cfg.horizon != mode:
        raise ValueError(
            f"label_config horizon {cfg.horizon!r} does not match mode {mode!r}"
        )

    work = df.copy(deep=True).sort_values("bucket_time", kind="mergesort")
    start = _coerce_ist_timestamp(from_ts)
    end = _coerce_ist_timestamp(to_ts)
    if start is not None:
        work = work[work["bucket_time"] >= start]
    if end is not None:
        work = work[work["bucket_time"] <= end]
    work = work.reset_index(drop=True)
    if work.empty:
        raise ValueError("No rows remain after applying the requested range")

    features = build_features(
        work,
        base_signal=base_signal,
        feature_version=feature_version,
        calendar=calendar,
    )
    labels = triple_barrier_labels(work, cfg, calendar=calendar)

    combined = pd.concat(
        [work, features.drop(columns=["bucket_time"]), labels], axis=1
    )
    feature_cols = list(FEATURE_COLUMNS)
    mask = (
        combined[feature_cols].notna().all(axis=1)
        & combined["label"].notna()
        & combined["label_end_time"].notna()
    )
    dataset = combined.loc[mask].reset_index(drop=True)
    if dataset.empty:
        raise ValueError(
            "No complete feature/label rows were produced; "
            "extend the requested range or reduce feature warm-up"
        )
    dataset = dataset[list(DATASET_COLUMNS)]

    source_sha256 = canonical_bars_sha256(work)
    label_dict = cfg.to_dict()
    sha256 = canonical_dataset_sha256(
        dataset, feature_version=feature_version, label_config=label_dict
    )

    root = _resolve_artifact_dir(artifact_dir)
    datasets_dir = root / "datasets"
    parquet_path = datasets_dir / f"{sha256}.parquet"
    manifest_path = datasets_dir / f"{sha256}.manifest.json"
    parquet_data = _parquet_bytes(dataset)
    artifact_sha256 = hashlib.sha256(parquet_data).hexdigest()
    _atomic_write(parquet_path, parquet_data)

    from_iso = pd.Timestamp(dataset["bucket_time"].iloc[0]).isoformat()
    to_iso = pd.Timestamp(dataset["bucket_time"].iloc[-1]).isoformat()
    manifest: dict[str, Any] = {
        "version": DATASET_VERSION,
        "kind": "ml_dataset",
        "pipeline": "ss-045",
        "symbol": symbol,
        "tf": tf,
        "from": from_iso,
        "to": to_iso,
        "mode": mode,
        "feature_version": feature_version,
        "label_config": label_dict,
        "rows": int(len(dataset)),
        "sha256": sha256,
        "dataset_hash": sha256,
        "dataset_uri": f"local://datasets/{sha256}.parquet",
        "artifact_sha256": artifact_sha256,
        "source_sha256": source_sha256,
        "artifact": f"datasets/{sha256}.parquet",
        "manifest": f"datasets/{sha256}.manifest.json",
        "columns": list(dataset.columns),
    }
    manifest_bytes = (
        json.dumps(
            manifest,
            sort_keys=True,
            indent=2,
            allow_nan=False,
        )
        + "\n"
    ).encode("utf-8")
    _atomic_write(manifest_path, manifest_bytes)

    return DatasetBuildResult(
        manifest=manifest,
        frame=dataset,
        parquet_path=parquet_path,
        manifest_path=manifest_path,
    )


def _load_csv(path: Path) -> pd.DataFrame:
    df = pd.read_csv(path)
    if "bucket_time" not in df.columns:
        raise ValueError(f"{path} is missing the 'bucket_time' column")
    ts = pd.to_datetime(df["bucket_time"])
    if ts.dt.tz is None:
        ts = ts.dt.tz_localize(IST_TIMEZONE)
    else:
        ts = ts.dt.tz_convert(IST_TIMEZONE)
    df["bucket_time"] = ts
    if "oi" not in df.columns:
        df["oi"] = 0
    return df


def _load_api(
    symbol: str, tf: str, from_iso: str, to_iso: str
) -> pd.DataFrame:
    from worker.executor import build_api_data_loader, resolve_api_url

    loader = build_api_data_loader(resolve_api_url())
    return loader(
        {
            "symbol": symbol,
            "timeframe": tf,
            "from": from_iso,
            "to": to_iso,
            "data_source": "auto",
        }
    )


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="python -m engine.ml.dataset",
        description="Build a leakage-safe SS-045 ML dataset artifact.",
    )
    parser.add_argument("--symbol", required=True, help="Trading symbol.")
    parser.add_argument("--tf", required=True, help="Bar timeframe, e.g. 5m/1d.")
    parser.add_argument(
        "--from", dest="from_iso", required=True, help="Inclusive IST start."
    )
    parser.add_argument(
        "--to", dest="to_iso", required=True, help="Inclusive IST end."
    )
    parser.add_argument(
        "--mode",
        choices=["intraday", "long_term"],
        default="intraday",
        help="Label horizon mode (default: intraday).",
    )
    parser.add_argument(
        "--csv",
        default=None,
        help="Optional local OHLCV CSV; otherwise load candles from the API.",
    )
    parser.add_argument(
        "--artifact-dir",
        default=None,
        help="Override ARTIFACT_DIR for this build.",
    )
    parser.add_argument(
        "--profit-target",
        default=None,
        help="Profit-target fraction as a decimal string, e.g. 0.01.",
    )
    parser.add_argument(
        "--stop-loss",
        default=None,
        help="Stop-loss fraction as a decimal string, e.g. 0.005.",
    )
    parser.add_argument(
        "--max-bars", type=int, default=None, help="Time barrier in bars."
    )
    parser.add_argument(
        "--notional",
        default=None,
        help="Round-trip notional in INR as a decimal string.",
    )
    parser.add_argument(
        "--side",
        choices=["long", "short"],
        default="long",
        help="Label direction (default: long).",
    )
    parser.add_argument(
        "--feature-version",
        default=FEATURE_VERSION,
        help=f"Feature version (default/supported: {FEATURE_VERSION}).",
    )
    parser.add_argument(
        "--json",
        nargs="?",
        const="-",
        default=None,
        dest="json_out",
        help="Emit the manifest JSON to stdout (default) or a file path.",
    )
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    args = _build_parser().parse_args(argv)

    base = default_label_config(args.mode)
    cfg = LabelConfig(
        horizon=args.mode,
        profit_target_pct=(
            Decimal(args.profit_target)
            if args.profit_target is not None
            else base.profit_target_pct
        ),
        stop_loss_pct=(
            Decimal(args.stop_loss)
            if args.stop_loss is not None
            else base.stop_loss_pct
        ),
        max_bars=args.max_bars if args.max_bars is not None else base.max_bars,
        side=args.side,
        notional=(
            Decimal(args.notional)
            if args.notional is not None
            else base.notional
        ),
    )

    if args.csv is not None:
        frame = _load_csv(Path(args.csv))
    else:
        frame = _load_api(args.symbol, args.tf, args.from_iso, args.to_iso)

    result = build_dataset(
        frame,
        symbol=args.symbol,
        tf=args.tf,
        mode=args.mode,
        from_ts=args.from_iso,
        to_ts=args.to_iso,
        feature_version=args.feature_version,
        label_config=cfg,
        artifact_dir=args.artifact_dir,
    )

    payload = json.dumps(
        result.manifest, sort_keys=True, indent=2, allow_nan=False
    )
    if args.json_out not in (None, "-"):
        Path(args.json_out).write_text(payload + "\n", encoding="utf-8")
    else:
        print(payload)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
