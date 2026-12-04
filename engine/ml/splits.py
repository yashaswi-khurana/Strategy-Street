"""Purged and embargoed walk-forward splits (SS-045).

Standard walk-forward splitting is not leakage-safe for labels whose outcome
depends on future bars. This module removes:

* **purged** training rows whose label window reaches the test fold, and
* **embargoed** training rows immediately before the test fold, and
* test rows whose label window would cross into the next test fold.

When ``by_session=True`` fold boundaries are snapped to IST trading sessions
using :class:`engine.marketcal.Calendar`, so an intraday fold never straddles a
weekend, holiday, or overnight gap.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Literal, Sequence

import numpy as np
import numpy.typing as npt
import pandas as pd

from engine.marketcal import Calendar

IST_TIMEZONE = "Asia/Kolkata"

SplitMode = Literal["expanding", "rolling"]


@dataclass(frozen=True, slots=True)
class PurgedSplit:
    """One leakage-safe walk-forward fold."""

    fold: int
    train_idx: npt.NDArray[np.int64]
    test_idx: npt.NDArray[np.int64]
    train_start: pd.Timestamp
    train_end: pd.Timestamp
    test_start: pd.Timestamp
    test_end: pd.Timestamp
    embargo_bars: int

    def to_dict(self) -> dict[str, Any]:
        return {
            "fold": self.fold,
            "train_rows": int(len(self.train_idx)),
            "test_rows": int(len(self.test_idx)),
            "train_start": self.train_start.isoformat(),
            "train_end": self.train_end.isoformat(),
            "test_start": self.test_start.isoformat(),
            "test_end": self.test_end.isoformat(),
            "embargo_bars": self.embargo_bars,
            "train_idx": self.train_idx.tolist(),
            "test_idx": self.test_idx.tolist(),
        }


def _as_ist_index(
    values: Sequence[object] | pd.Series | pd.Index,
    *,
    require_sorted: bool = True,
) -> pd.DatetimeIndex:
    index = pd.DatetimeIndex(pd.to_datetime(pd.Series(values)))
    if index.tz is None:
        index = index.tz_localize(IST_TIMEZONE)
    else:
        index = index.tz_convert(IST_TIMEZONE)
    if index.hasnans:
        raise ValueError("timestamps must not contain NaT")
    if require_sorted and not index.is_monotonic_increasing:
        raise ValueError("timestamps must be sorted ascending")
    return index


def _session_spans(
    index: pd.DatetimeIndex, calendar: Calendar
) -> list[tuple[int, int]]:
    """Return contiguous ``[start, end)`` row spans grouped by IST session date."""
    dates = index.date
    spans: list[tuple[int, int]] = []
    if len(dates) == 0:
        return spans
    start = 0
    current = dates[0]
    for i in range(1, len(dates)):
        if dates[i] != current:
            _ = calendar.session(current)
            spans.append((start, i))
            start = i
            current = dates[i]
    _ = calendar.session(current)
    spans.append((start, len(dates)))
    return spans


def _validate_times(
    times: Sequence[object] | pd.Series | pd.Index,
    label_end_times: Sequence[object] | pd.Series | pd.Index,
) -> tuple[pd.DatetimeIndex, pd.DatetimeIndex]:
    t = _as_ist_index(times)
    le = _as_ist_index(label_end_times, require_sorted=False)
    if len(t) != len(le):
        raise ValueError(
            f"times and label_end_times must have equal length, "
            f"got {len(t)} and {len(le)}"
        )
    if len(t) < 2:
        raise ValueError(f"Need at least 2 rows to split, got {len(t)}")
    if bool(np.any(le.asi8 < t.asi8)):
        raise ValueError(
            "label_end_times must be >= their corresponding bar time"
        )
    # A label may legitimately resolve on a bar after the final *sample* (the
    # tail entry rows are dropped by the dataset builder), so only NaT marks an
    # unresolved label.
    return t, le


def _purge_train(
    *,
    train_start: int,
    train_stop: int,
    test_start: int,
    embargo_bars: int,
    times_ns: npt.NDArray[np.int64],
    label_end_ns: npt.NDArray[np.int64],
) -> npt.NDArray[np.int64]:
    """Return training indices with a clean embargo gap before the test fold."""
    embargo_start = max(train_start, test_start - embargo_bars)
    # Index-based embargo: no training row may sit in the gap.
    candidates = np.arange(train_start, embargo_start, dtype=np.int64)
    if len(candidates) == 0:
        return candidates
    # Label-purge: the label window must end strictly before the embargo zone.
    gate_ns = int(times_ns[embargo_start])
    keep = label_end_ns[candidates] < gate_ns
    return candidates[keep]


def _purge_test(
    *,
    test_start: int,
    test_stop: int,
    next_boundary: int,
    times_ns: npt.NDArray[np.int64],
    label_end_ns: npt.NDArray[np.int64],
) -> npt.NDArray[np.int64]:
    """Return test indices whose label windows stay inside this fold's future."""
    candidates = np.arange(test_start, test_stop, dtype=np.int64)
    if len(candidates) == 0:
        return candidates
    if next_boundary >= len(times_ns):
        return candidates
    gate_ns = int(times_ns[next_boundary])
    keep = label_end_ns[candidates] < gate_ns
    return candidates[keep]


def purged_walkforward_splits(
    times: Sequence[object] | pd.Series | pd.Index,
    label_end_times: Sequence[object] | pd.Series | pd.Index,
    *,
    n_splits: int = 4,
    is_pct: float = 0.7,
    embargo_bars: int = 0,
    by_session: bool = True,
    mode: SplitMode = "expanding",
    calendar: Calendar | None = None,
    min_train_bars: int = 1,
) -> list[PurgedSplit]:
    """Build purged/embargoed chronological walk-forward folds.

    ``label_end_times[i]`` must be the last timestamp used by sample ``i``'s
    label (normally ``label_end_time`` from :func:`ml.labels.triple_barrier_labels`).
    The function guarantees:

    * every train/test index set is disjoint;
    * test folds never overlap each other;
    * no retained training label window reaches the test fold;
    * ``embargo_bars`` rows before each test fold are excluded from training;
    * test labels do not cross into the next test fold.

    ``mode="expanding"`` keeps all history before the test fold; ``"rolling"``
    keeps an initial-length window. ``by_session=True`` snaps every fold
    boundary to an IST session boundary.
    """
    if n_splits < 1:
        raise ValueError(f"n_splits must be >= 1, got {n_splits}")
    if not (0.0 < is_pct < 1.0):
        raise ValueError(f"is_pct must be strictly between 0 and 1, got {is_pct}")
    if embargo_bars < 0:
        raise ValueError(f"embargo_bars must be >= 0, got {embargo_bars}")
    if mode not in ("expanding", "rolling"):
        raise ValueError(
            f"mode must be 'expanding' or 'rolling', got {mode!r}"
        )
    if min_train_bars < 1:
        raise ValueError(f"min_train_bars must be >= 1, got {min_train_bars}")

    idx, label_idx = _validate_times(times, label_end_times)
    cal = calendar or Calendar()
    n = len(idx)
    times_ns = idx.asi8
    label_ns = label_idx.asi8

    if by_session:
        spans = _session_spans(idx, cal)
        n_units = len(spans)
        if n_units <= n_splits:
            raise ValueError(
                f"Need more than {n_splits} sessions for purged splits, "
                f"got {n_units}"
            )
        initial_units = max(1, int(round(n_units * is_pct)))
        initial_units = min(initial_units, n_units - n_splits)
        unit_len = (n_units - initial_units) // n_splits
        if unit_len < 1:
            raise ValueError(
                f"Cannot form {n_splits} non-empty session folds from "
                f"{n_units} sessions"
            )

        def unit_start(unit: int) -> int:
            return spans[unit][0]

        def unit_stop(unit: int) -> int:
            return spans[unit][1]

        total_units = n_units
    else:
        n_units = n
        if n_units <= n_splits:
            raise ValueError(
                f"Need more than {n_splits} rows for purged splits, got {n_units}"
            )
        initial_units = max(1, int(round(n_units * is_pct)))
        initial_units = min(initial_units, n_units - n_splits)
        unit_len = (n_units - initial_units) // n_splits
        if unit_len < 1:
            raise ValueError(
                f"Cannot form {n_splits} non-empty row folds from {n_units} rows"
            )

        def unit_start(unit: int) -> int:
            return unit

        def unit_stop(unit: int) -> int:
            return unit + 1

        total_units = n_units

    folds: list[PurgedSplit] = []
    for fold in range(n_splits):
        test_unit_start = initial_units + fold * unit_len
        test_unit_stop = (
            total_units
            if fold == n_splits - 1
            else initial_units + (fold + 1) * unit_len
        )
        test_start = unit_start(test_unit_start)
        test_stop = unit_stop(test_unit_stop - 1)
        next_boundary = (
            unit_start(test_unit_stop) if test_unit_stop < total_units else n
        )

        if mode == "expanding":
            train_unit_start = 0
        else:
            train_unit_start = max(0, test_unit_start - initial_units)
        train_start = unit_start(train_unit_start)

        train_idx = _purge_train(
            train_start=train_start,
            train_stop=test_start,
            test_start=test_start,
            embargo_bars=embargo_bars,
            times_ns=times_ns,
            label_end_ns=label_ns,
        )
        test_idx = _purge_test(
            test_start=test_start,
            test_stop=test_stop,
            next_boundary=next_boundary,
            times_ns=times_ns,
            label_end_ns=label_ns,
        )

        if len(train_idx) < min_train_bars:
            raise ValueError(
                f"Fold {fold} has only {len(train_idx)} training rows after "
                f"purging/embargo (min_train_bars={min_train_bars})"
            )
        if len(test_idx) == 0:
            raise ValueError(f"Fold {fold} has no test rows after purging")
        if np.intersect1d(train_idx, test_idx).size != 0:
            raise RuntimeError(f"Fold {fold} train/test indices overlap")
        if label_ns[train_idx].max() >= times_ns[test_start]:
            raise RuntimeError(
                f"Fold {fold} contains a training label that reaches the test fold"
            )

        folds.append(
            PurgedSplit(
                fold=fold,
                train_idx=train_idx,
                test_idx=test_idx,
                train_start=idx[int(train_idx[0])],
                train_end=idx[int(train_idx[-1])],
                test_start=idx[int(test_idx[0])],
                test_end=idx[int(test_idx[-1])],
                embargo_bars=embargo_bars,
            )
        )

    return folds


def purged_split_pairs(
    times: Sequence[object] | pd.Series | pd.Index,
    label_end_times: Sequence[object] | pd.Series | pd.Index,
    **kwargs: Any,
) -> list[tuple[npt.NDArray[np.int64], npt.NDArray[np.int64]]]:
    """Convenience wrapper returning ``(train_idx, test_idx)`` pairs."""
    splits = purged_walkforward_splits(times, label_end_times, **kwargs)
    return [(fold.train_idx, fold.test_idx) for fold in splits]
