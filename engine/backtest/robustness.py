"""Walk-forward robustness: parameter sensitivity and trade-sequence bootstrap.

The walk-forward fold machinery lives in :mod:`backtest.walkforward`. This
module adds the two analyses that tell a user whether a result is robust:
how the OOS metric moves across the parameter grid, and how much of the OOS
equity curve is luck by resampling the observed trade sequence.
"""

from __future__ import annotations

import json
import math
import statistics
from collections.abc import Callable, Mapping, Sequence
from typing import Any

import numpy as np
import pandas as pd

from sdk import BaseStrategy

from .param_grid import DEFAULT_MAX_GRID_RUNS, rank_results
from .types import BacktestConfig
from .walkforward import SplitMode, run_walkforward

DEFAULT_BOOTSTRAP_ITERATIONS = 1000
MAX_BOOTSTRAP_ITERATIONS = 5000
_DEFAULT_BAND_POINTS = 60
_PERCENTILES: tuple[int, ...] = (5, 25, 50, 75, 95)


def _finite(metrics: Mapping[str, Any] | None, key: str) -> float | None:
    if metrics is None:
        return None
    raw = metrics.get(key)
    if raw is None or isinstance(raw, bool):
        return None
    value = float(raw)
    return value if math.isfinite(value) else None


def _percentiles(values: np.ndarray) -> dict[str, float]:
    return {f"p{q}": round(float(np.percentile(values, q)), 4) for q in _PERCENTILES}


def bootstrap_trade_sequence(
    trade_pnls: Sequence[float],
    *,
    iterations: int = DEFAULT_BOOTSTRAP_ITERATIONS,
    seed: int = 7,
    initial_capital: float = 100000.0,
    band_points: int = _DEFAULT_BAND_POINTS,
) -> dict[str, Any]:
    """Resample the observed OOS trades with replacement to bound luck.

    Each iteration draws ``len(trade_pnls)`` trades with replacement and
    compounds them from zero. Reported bounds are percentiles across
    iterations, so they describe the sampling distribution of the strategy's
    own trade sequence, not a forecast.
    """
    if iterations < 1 or iterations > MAX_BOOTSTRAP_ITERATIONS:
        raise ValueError(
            f"iterations must be in [1, {MAX_BOOTSTRAP_ITERATIONS}], got {iterations}"
        )
    pnls = np.asarray([float(p) for p in trade_pnls], dtype=np.float64)
    if pnls.size == 0:
        return {
            "trades": 0,
            "iterations": iterations,
            "seed": seed,
            "probability_of_profit": None,
            "net_pnl": None,
            "max_drawdown_pct": None,
            "equity_band": [],
        }

    rng = np.random.default_rng(seed)
    # Shape (iterations, trades): each row is one resampled trade sequence.
    sample = rng.choice(pnls, size=(iterations, pnls.size), replace=True)
    cumulative = np.cumsum(sample, axis=1)
    final_pnl = cumulative[:, -1]

    # Prepend the starting equity so drawdown is measured from flat.
    paths = np.concatenate(
        [np.zeros((iterations, 1), dtype=np.float64), cumulative], axis=1
    )
    equity = max(float(initial_capital), 0.0) + paths
    running_peak = np.maximum.accumulate(equity, axis=1)
    drawdown_pct = np.where(
        running_peak > 0.0,
        (running_peak - equity) / running_peak * 100.0,
        0.0,
    )
    max_drawdown_pct = drawdown_pct.max(axis=1)

    step_count = cumulative.shape[1]
    if band_points < 2 or step_count <= band_points:
        band_steps = list(range(step_count))
    else:
        band_steps = sorted(
            {
                int(round(i * (step_count - 1) / (band_points - 1)))
                for i in range(band_points)
            }
        )
    band_percentiles = np.percentile(
        cumulative[:, band_steps], list(_PERCENTILES), axis=0
    )
    equity_band: list[dict[str, Any]] = [
        {"step": 0, **{f"p{q}": 0.0 for q in _PERCENTILES}}
    ]
    for col, step in enumerate(band_steps):
        equity_band.append(
            {
                "step": step + 1,
                **{
                    f"p{q}": round(float(band_percentiles[row, col]), 4)
                    for row, q in enumerate(_PERCENTILES)
                },
            }
        )

    return {
        "trades": int(pnls.size),
        "iterations": iterations,
        "seed": seed,
        "probability_of_profit": round(float((final_pnl > 0).mean()), 4),
        "net_pnl": {
            "mean": round(float(final_pnl.mean()), 4),
            "min": round(float(final_pnl.min()), 4),
            "max": round(float(final_pnl.max()), 4),
            **_percentiles(final_pnl),
        },
        "max_drawdown_pct": {
            "mean": round(float(max_drawdown_pct.mean()), 4),
            "worst": round(float(max_drawdown_pct.max()), 4),
            **_percentiles(max_drawdown_pct),
        },
        "equity_band": equity_band,
    }


def _param_key(params: Mapping[str, Any]) -> str:
    return json.dumps(params, sort_keys=True)


def _unique_values(values: Sequence[Any]) -> list[Any]:
    return list(dict.fromkeys(values))


def _value_sort_key(value: Any) -> tuple[int, Any]:
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        return (0, value)
    return (1, str(value))


def parameter_sensitivity(
    folds: Sequence[Mapping[str, Any]],
    *,
    metric: str = "sharpe",
) -> dict[str, Any]:
    """Aggregate OOS/IS metric by parameter combination for a heatmap.

    One parameter produces a line, two produce a heatmap, and more than two
    produce per-parameter marginals (averaged over the other parameters).
    """
    if not folds:
        return {"metric": metric, "kind": "none", "params": [], "cells": []}

    groups: dict[str, dict[str, Any]] = {}
    for row in folds:
        params = dict(row.get("params") or {})
        key = _param_key(params)
        group = groups.setdefault(
            key, {"params": params, "is": [], "oos": [], "oos_net_pnl": []}
        )
        is_val = _finite(row.get("is_metrics"), metric)
        oos_val = _finite(row.get("oos_metrics"), metric)
        net = _finite(row.get("oos_metrics"), "net_pnl")
        if is_val is not None:
            group["is"].append(is_val)
        if oos_val is not None:
            group["oos"].append(oos_val)
        if net is not None:
            group["oos_net_pnl"].append(net)

    def _mean(values: list[float]) -> float | None:
        return round(float(np.mean(values)), 4) if values else None

    cells: list[dict[str, Any]] = []
    for group in groups.values():
        cells.append(
            {
                "params": group["params"],
                "is": _mean(group["is"]),
                "oos": _mean(group["oos"]),
                "oos_net_pnl": _mean(group["oos_net_pnl"]),
            }
        )

    param_names = sorted({name for cell in cells for name in cell["params"]})
    if not param_names:
        return {"metric": metric, "kind": "none", "params": [], "cells": cells}

    # Rank parameters by how much they actually vary; stable on name ties.
    spread = {
        name: len({_param_key({name: cell["params"].get(name)}) for cell in cells})
        for name in param_names
    }
    ordered = sorted(param_names, key=lambda name: (-spread[name], name))

    if len(param_names) == 1:
        name = param_names[0]
        points = sorted(
            (
                {
                    "value": cell["params"].get(name),
                    "is": cell["is"],
                    "oos": cell["oos"],
                    "oos_net_pnl": cell["oos_net_pnl"],
                }
                for cell in cells
            ),
            key=lambda point: _value_sort_key(point["value"]),
        )
        return {
            "metric": metric,
            "kind": "line",
            "params": param_names,
            "param": name,
            "cells": cells,
            "points": points,
        }

    x_param, y_param = ordered[0], ordered[1]
    for cell in cells:
        cell["x"] = cell["params"].get(x_param)
        cell["y"] = cell["params"].get(y_param)

    if len(param_names) == 2:
        return {
            "metric": metric,
            "kind": "heatmap",
            "params": param_names,
            "x_param": x_param,
            "y_param": y_param,
            "x_values": _unique_values([cell["x"] for cell in cells]),
            "y_values": _unique_values([cell["y"] for cell in cells]),
            "cells": cells,
        }

    marginals: dict[str, list[dict[str, Any]]] = {}
    for name in ordered:
        by_value: dict[str, dict[str, Any]] = {}
        for cell in cells:
            value = cell["params"].get(name)
            bucket = by_value.setdefault(
                _param_key({name: value}), {"value": value, "oos": [], "is": []}
            )
            if cell["oos"] is not None:
                bucket["oos"].append(cell["oos"])
            if cell["is"] is not None:
                bucket["is"].append(cell["is"])
        marginals[name] = [
            {
                "value": bucket["value"],
                "oos": _mean(bucket["oos"]),
                "is": _mean(bucket["is"]),
            }
            for bucket in by_value.values()
        ]
    return {
        "metric": metric,
        "kind": "marginal",
        "params": param_names,
        "x_param": x_param,
        "y_param": y_param,
        "marginals": marginals,
        "cells": cells,
    }


def run_robustness(
    df: pd.DataFrame,
    strategy_factory: Callable[..., BaseStrategy],
    param_grid: Mapping[str, Sequence[Any]],
    config: BacktestConfig | None = None,
    *,
    is_pct: float = 0.7,
    mode: SplitMode = "chronological",
    folds: int = 4,
    rank_by: str = "sharpe",
    sensitivity_metric: str = "sharpe",
    bootstrap_iterations: int = DEFAULT_BOOTSTRAP_ITERATIONS,
    bootstrap_seed: int = 7,
    max_runs: int = DEFAULT_MAX_GRID_RUNS,
    by_session: bool = False,
) -> dict[str, Any]:
    """Run walk-forward validation plus OOS sensitivity and bootstrap bounds."""
    cfg = config or BacktestConfig()
    walk = run_walkforward(
        df,
        strategy_factory,
        param_grid,
        cfg,
        is_pct=is_pct,
        mode=mode,
        folds=folds,
        rank_by=rank_by,
        max_runs=max_runs,
        by_session=by_session,
        include_trades=True,
    )

    # Walk-forward optimisation: pick parameters on each fold's IS segment,
    # then judge that pick on the same fold's OOS segment.
    selection: list[dict[str, Any]] = []
    for fold in sorted({int(row.get("fold", 0)) for row in walk.folds}):
        fold_rows = [row for row in walk.folds if int(row.get("fold", 0)) == fold]
        pick = rank_results(fold_rows, metric=rank_by, metrics_key="is_metrics")[0]
        selection.append(
            {
                "fold": fold,
                "params": dict(pick.get("params") or {}),
                "is_metrics": pick.get("is_metrics"),
                "oos_metrics": pick.get("oos_metrics"),
                "degradation": pick.get("degradation"),
                "oos_from": pick.get("oos_from"),
                "oos_to": pick.get("oos_to"),
                "_oos_trades": list(pick.get("oos_trades") or []),
            }
        )

    oos_pnls: list[float] = []
    for row in selection:
        oos_pnls.extend(float(p) for p in row.pop("_oos_trades", []))

    selected_oos = [
        value
        for row in selection
        if (value := _finite(row.get("oos_metrics"), rank_by)) is not None
    ]
    selected_net = [
        value
        for row in selection
        if (value := _finite(row.get("oos_metrics"), "net_pnl")) is not None
    ]
    param_counts: dict[str, int] = {}
    param_lookup: dict[str, dict[str, Any]] = {}
    for row in selection:
        key = _param_key(row["params"])
        param_counts[key] = param_counts.get(key, 0) + 1
        param_lookup[key] = row["params"]
    modal_key = (
        sorted(param_counts.items(), key=lambda item: (-item[1], item[0]))[0][0]
        if param_counts
        else ""
    )
    modal_params = dict(param_lookup.get(modal_key, {}))
    selection_summary: dict[str, Any] = {
        "metric": rank_by,
        "folds": len(selection),
        "median_oos_metric": (
            round(statistics.median(selected_oos), 4) if selected_oos else None
        ),
        "total_oos_net_pnl": (
            round(float(np.sum(selected_net)), 4) if selected_net else None
        ),
        "most_common_params": modal_params,
        "stability": (
            round(param_counts.get(modal_key, 0) / len(selection), 4)
            if selection
            else None
        ),
    }

    best = walk.ranked[0] if walk.ranked else None
    best_params = modal_params or (dict(best["params"]) if best is not None else {})

    bootstrap = bootstrap_trade_sequence(
        oos_pnls,
        iterations=bootstrap_iterations,
        seed=bootstrap_seed,
        initial_capital=float(cfg.initial_capital),
    )
    sensitivity = parameter_sensitivity(walk.folds, metric=sensitivity_metric)

    oos_windows: list[dict[str, Any]] = []
    seen_folds: set[int] = set()
    for row in walk.folds:
        fold = int(row.get("fold", 0))
        if fold in seen_folds:
            continue
        seen_folds.add(fold)
        oos_windows.append(
            {
                "fold": fold,
                "from": row.get("oos_from"),
                "to": row.get("oos_to"),
            }
        )

    # OOS trade lists were only needed for the bootstrap; drop them so the
    # response (folds + ranked) does not duplicate every trade sequence.
    for row in walk.folds:
        row.pop("oos_trades", None)
    for row in walk.ranked:
        row.pop("oos_trades", None)

    payload: dict[str, Any] = {
        "status": "ok",
        "walkforward": walk.to_dict(),
        "selection": selection,
        "selection_summary": selection_summary,
        "best_params": best_params,
        "sensitivity": sensitivity,
        "bootstrap": bootstrap,
        "oos_windows": oos_windows,
    }
    return payload


__all__ = [
    "DEFAULT_BOOTSTRAP_ITERATIONS",
    "MAX_BOOTSTRAP_ITERATIONS",
    "bootstrap_trade_sequence",
    "parameter_sensitivity",
    "run_robustness",
]
