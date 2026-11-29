"""Deterministic parameter grid expansion and result ranking."""

from __future__ import annotations

import itertools
import json
import math
from collections.abc import Mapping, Sequence
from typing import Any

DEFAULT_MAX_GRID_RUNS = 100


def expand_param_grid(
    param_grid: Mapping[str, Sequence[Any]],
    max_runs: int | None = DEFAULT_MAX_GRID_RUNS,
) -> list[dict[str, Any]]:
    """Expand a parameter dictionary into a deterministic list of combinations.

    Keys are sorted alphabetically and values preserve their input order.
    Raises ``ValueError`` if any value list is empty or total runs exceed
    ``max_runs``.
    """
    if max_runs is not None and max_runs <= 0:
        raise ValueError(f"max_runs must be positive, got {max_runs}")

    if not param_grid:
        return [{}]

    keys = sorted(param_grid.keys())
    value_lists: list[list[Any]] = []
    total = 1
    for k in keys:
        vals = param_grid[k]
        if isinstance(vals, (str, bytes)) or not isinstance(vals, Sequence):
            raise TypeError(
                f"Grid entry for {k!r} must be a non-string sequence, "
                f"got {type(vals).__name__}"
            )
        if len(vals) == 0:
            raise ValueError(f"Grid entry for {k!r} must not be empty")
        total *= len(vals)
        if max_runs is not None and total > max_runs:
            raise ValueError(
                f"Parameter grid size ({total}+) exceeds max_runs cap ({max_runs})"
            )
        value_lists.append(list(vals))

    return [dict(zip(keys, combo)) for combo in itertools.product(*value_lists)]


def _coerce_scalar(raw: str) -> Any:
    s = raw.strip()
    low = s.lower()
    if low == "true":
        return True
    if low == "false":
        return False
    try:
        return int(s)
    except ValueError:
        pass
    try:
        return float(s)
    except ValueError:
        return s


def parse_grid_args(grid_args: Sequence[str]) -> dict[str, list[Any]]:
    """Parse CLI ``key=v1,v2,...`` arguments into a parameter grid dict."""
    grid: dict[str, list[Any]] = {}
    for item in grid_args:
        if "=" not in item:
            raise ValueError(f"Invalid --grid item {item!r}; expected key=v1,v2")
        key, raw_vals = item.split("=", 1)
        key = key.strip()
        if not key:
            raise ValueError(f"Empty parameter name in --grid item {item!r}")
        parts = [p for p in raw_vals.split(",") if p.strip() != ""]
        if not parts:
            raise ValueError(f"No values provided for --grid parameter {key!r}")
        grid[key] = [_coerce_scalar(p) for p in parts]
    return grid


def _numeric_or_none(metrics: Mapping[str, Any] | None, key: str) -> float | None:
    if metrics is None:
        return None
    val = metrics.get(key)
    if val is None or isinstance(val, bool):
        return None
    f = float(val)
    return f if math.isfinite(f) else None


def rank_results(
    rows: Sequence[Mapping[str, Any]],
    metric: str = "sharpe",
    *,
    metrics_key: str = "oos_metrics",
    ascending: bool = False,
) -> list[dict[str, Any]]:
    """Rank result rows by ``metric`` with deterministic tie-breaks.

    Missing or non-finite metric values always sort last. Tie-breaks use
    ``net_pnl`` (descending), ``profit_factor`` (descending), ``fold``
    (ascending), and canonical JSON of ``params`` (ascending).
    """

    def _sort_key(row: Mapping[str, Any]) -> tuple[Any, ...]:
        m = row.get(metrics_key)
        primary = _numeric_or_none(m, metric)
        if primary is None:
            is_missing = 1
            primary_key = 0.0
        else:
            is_missing = 0
            primary_key = primary if ascending else -primary

        net_pnl = _numeric_or_none(m, "net_pnl")
        pf = _numeric_or_none(m, "profit_factor")
        fold = int(row.get("fold", 0))
        params_json = json.dumps(row.get("params", {}), sort_keys=True)
        return (
            is_missing,
            primary_key,
            1 if net_pnl is None else 0,
            0.0 if net_pnl is None else -net_pnl,
            1 if pf is None else 0,
            0.0 if pf is None else -pf,
            fold,
            params_json,
        )

    return [dict(r) for r in sorted(rows, key=_sort_key)]
