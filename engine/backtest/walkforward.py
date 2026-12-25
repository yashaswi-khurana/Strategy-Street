"""Walk-forward (IS/OOS) validation harness and overfit detection."""

from __future__ import annotations

import argparse
import json
import math
import statistics
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from decimal import Decimal
from pathlib import Path
from typing import Any, Literal

import pandas as pd

from engine.marketcal import Calendar
from sdk import BaseStrategy, validate_input_frame
from sdk.examples import (
    BuyAndHoldStrategy,
    EMACrossStrategy,
    RSIMeanReversionStrategy,
)

from . import event_driven, vectorized
from .param_grid import (
    DEFAULT_MAX_GRID_RUNS,
    expand_param_grid,
    parse_grid_args,
    rank_results,
)
from .types import BacktestConfig, SizingRule

SplitMode = Literal["chronological", "rolling"]
ExecutionMode = Literal["vectorized", "event_driven"]
WARMUP_CONTEXT_BARS = 256


def _with_warmup_context(
    source_df: pd.DataFrame,
    target_df: pd.DataFrame,
    strategy: BaseStrategy,
) -> tuple[pd.DataFrame, int]:
    """Prepend pre-target history so indicators warm up across fold boundaries."""
    target_start = target_df["bucket_time"].iloc[0]
    times = source_df["bucket_time"]
    cutoff = int(times.searchsorted(target_start, side="left"))
    context_bars = max(strategy.warmup_bars, WARMUP_CONTEXT_BARS)
    start = max(0, cutoff - context_bars)
    context = source_df.iloc[start:cutoff]
    if len(context) == 0:
        return target_df, 0
    combined = pd.concat([context, target_df], ignore_index=True)
    return combined, len(context)


def _session_slices(
    df: pd.DataFrame,
    calendar: Calendar | None,
) -> list[tuple[int, int]]:
    """Return contiguous [start, end) row index spans grouped by IST session date."""
    cal = calendar or Calendar()
    ts_ist = pd.to_datetime(df["bucket_time"]).dt.tz_convert("Asia/Kolkata")
    dates = ts_ist.dt.date.tolist()

    spans: list[tuple[int, int]] = []
    if not dates:
        return spans

    start = 0
    cur_date = dates[0]
    for i in range(1, len(dates)):
        if dates[i] != cur_date:
            # Verify session boundary using marketcal
            _ = cal.session(cur_date)
            spans.append((start, i))
            start = i
            cur_date = dates[i]
    _ = cal.session(cur_date)
    spans.append((start, len(dates)))
    return spans


def split(
    df: pd.DataFrame,
    is_pct: float = 0.7,
    mode: SplitMode = "chronological",
    folds: int = 1,
    *,
    by_session: bool = False,
    calendar: Calendar | None = None,
) -> list[tuple[pd.DataFrame, pd.DataFrame]]:
    """Split ``df`` into strictly chronological ``(is_df, oos_df)`` fold pairs.

    Invariants:
    - Every fold satisfies ``is_df["bucket_time"].max() < oos_df["bucket_time"].min()``.
    - Out-of-sample (OOS) segments never overlap across folds.
    - ``mode="chronological"`` uses an anchored expanding IS window.
    - ``mode="rolling"`` uses a fixed-length sliding IS window.
    - When ``by_session=True``, fold boundaries are snapped to IST trading
      sessions via ``marketcal.Calendar`` so no fold straddles a weekend/holiday.
    """
    if not (0.0 < is_pct < 1.0):
        raise ValueError(f"is_pct must be strictly between 0 and 1, got {is_pct}")
    if folds < 1:
        raise ValueError(f"folds must be >= 1, got {folds}")
    if mode not in ("chronological", "rolling"):
        raise ValueError(f"mode must be 'chronological' or 'rolling', got {mode!r}")

    validate_input_frame(df)
    n = len(df)
    if n < 2:
        raise ValueError(f"Need at least 2 rows to split, got {n}")

    if by_session:
        spans = _session_slices(df, calendar)
        n_sess = len(spans)
        if n_sess < folds + 1:
            raise ValueError(
                f"Need at least {folds + 1} trading sessions for {folds} session "
                f"folds, got {n_sess}"
            )
        is_sess = max(1, int(round(n_sess * is_pct)))
        if is_sess > n_sess - folds:
            is_sess = n_sess - folds
        oos_sess_len = (n_sess - is_sess) // folds

        result: list[tuple[pd.DataFrame, pd.DataFrame]] = []
        for f in range(folds):
            oos_s_idx = is_sess + f * oos_sess_len
            oos_e_idx = (
                n_sess if f == folds - 1 else is_sess + (f + 1) * oos_sess_len
            )
            is_s_idx = 0 if mode == "chronological" else oos_s_idx - is_sess
            is_row_start = spans[is_s_idx][0]
            is_row_end = spans[oos_s_idx - 1][1]
            oos_row_start = spans[oos_s_idx][0]
            oos_row_end = spans[oos_e_idx - 1][1]
            result.append(
                (
                    df.iloc[is_row_start:is_row_end].copy(),
                    df.iloc[oos_row_start:oos_row_end].copy(),
                )
            )
        return result

    is_len = int(round(n * is_pct))
    if is_len < 1 or is_len > n - folds:
        raise ValueError(
            f"Cannot split {n} rows with is_pct={is_pct} into {folds} folds"
        )
    oos_len = (n - is_len) // folds

    pairs: list[tuple[pd.DataFrame, pd.DataFrame]] = []
    for f in range(folds):
        oos_start = is_len + f * oos_len
        oos_end = n if f == folds - 1 else is_len + (f + 1) * oos_len
        is_start = 0 if mode == "chronological" else oos_start - is_len
        pairs.append(
            (df.iloc[is_start:oos_start].copy(), df.iloc[oos_start:oos_end].copy())
        )
    return pairs


def _finite_metric(metrics: Mapping[str, Any] | None, key: str) -> float | None:
    if metrics is None:
        return None
    val = metrics.get(key)
    if val is None or isinstance(val, bool):
        return None
    f = float(val)
    return f if math.isfinite(f) else None


def compute_degradation(
    is_metrics: Mapping[str, Any] | None,
    oos_metrics: Mapping[str, Any] | None,
) -> float | None:
    """Compute OOS/IS Sharpe degradation ratio (higher is better, < 0.5 warns)."""
    is_sharpe = _finite_metric(is_metrics, "sharpe")
    oos_sharpe = _finite_metric(oos_metrics, "sharpe")
    if is_sharpe is None or oos_sharpe is None or is_sharpe <= 0.0:
        return None
    return round(oos_sharpe / is_sharpe, 4)


def compute_overfit_flag(folds_rows: Sequence[Mapping[str, Any]]) -> bool:
    """Heuristic overfit detector across walk-forward fold rows.

    Returns True when:
    - median OOS Sharpe < 0.5 * median IS Sharpe (with median IS Sharpe > 0), OR
    - median OOS profit_factor < 1.0 while median IS profit_factor > 1.5.
    """
    is_sharpes: list[float] = []
    oos_sharpes: list[float] = []
    is_pfs: list[float] = []
    oos_pfs: list[float] = []

    for row in folds_rows:
        is_m = row.get("is_metrics")
        oos_m = row.get("oos_metrics")
        is_s = _finite_metric(is_m, "sharpe")
        oos_s = _finite_metric(oos_m, "sharpe")
        if is_s is not None and oos_s is not None:
            is_sharpes.append(is_s)
            oos_sharpes.append(oos_s)

        is_pf = _finite_metric(is_m, "profit_factor")
        oos_pf = _finite_metric(oos_m, "profit_factor")
        if is_pf is not None and oos_pf is not None:
            is_pfs.append(is_pf)
            oos_pfs.append(oos_pf)

    if is_sharpes and oos_sharpes:
        med_is_s = statistics.median(is_sharpes)
        med_oos_s = statistics.median(oos_sharpes)
        if med_is_s > 0.0 and med_oos_s < 0.5 * med_is_s:
            return True

    if is_pfs and oos_pfs:
        med_is_pf = statistics.median(is_pfs)
        med_oos_pf = statistics.median(oos_pfs)
        if med_is_pf > 1.5 and med_oos_pf < 1.0:
            return True

    return False


@dataclass(frozen=True, slots=True)
class WalkForwardResult:
    """Structured output of a walk-forward validation run."""

    status: Literal["ok"]
    mode: SplitMode
    is_pct: float
    num_folds: int
    folds: list[dict[str, Any]]
    ranked: list[dict[str, Any]]
    overfit_flag: bool
    summary: dict[str, Any]

    def to_dict(self) -> dict[str, Any]:
        return {
            "status": self.status,
            "mode": self.mode,
            "is_pct": self.is_pct,
            "num_folds": self.num_folds,
            "overfit_flag": self.overfit_flag,
            "summary": dict(self.summary),
            "folds": list(self.folds),
            "ranked": list(self.ranked),
        }

    def to_json(self, indent: int | None = None) -> str:
        return json.dumps(self.to_dict(), indent=indent, allow_nan=False)


def run_walkforward(
    df: pd.DataFrame,
    strategy_factory: Callable[..., BaseStrategy],
    param_grid: Mapping[str, Sequence[Any]],
    config: BacktestConfig | None = None,
    *,
    is_pct: float = 0.7,
    mode: SplitMode = "chronological",
    folds: int = 4,
    execution_mode: ExecutionMode = "vectorized",
    max_runs: int = DEFAULT_MAX_GRID_RUNS,
    rank_by: str = "sharpe",
    by_session: bool = False,
    calendar: Calendar | None = None,
    include_trades: bool = False,
) -> WalkForwardResult:
    """Execute walk-forward IS/OOS validation across parameter combinations.

    ``include_trades`` adds each row's OOS trade net P&Ls under ``oos_trades``
    so the robustness report can bootstrap the trade sequence. It is off by
    default to keep the canonical JSON (and its hash) unchanged.
    """
    cfg = config or BacktestConfig()
    combos = expand_param_grid(param_grid, max_runs=max_runs)
    fold_pairs = split(
        df,
        is_pct=is_pct,
        mode=mode,
        folds=folds,
        by_session=by_session,
        calendar=calendar,
    )

    runner = (
        vectorized.run if execution_mode == "vectorized" else event_driven.run
    )

    fold_rows: list[dict[str, Any]] = []
    total_is_trades = 0
    total_oos_trades = 0

    for fold_idx, (is_df, oos_df) in enumerate(fold_pairs):
        is_from = pd.Timestamp(is_df["bucket_time"].iloc[0]).isoformat()
        is_to = pd.Timestamp(is_df["bucket_time"].iloc[-1]).isoformat()
        oos_from = pd.Timestamp(oos_df["bucket_time"].iloc[0]).isoformat()
        oos_to = pd.Timestamp(oos_df["bucket_time"].iloc[-1]).isoformat()

        for params in combos:
            is_strategy = strategy_factory(**params)
            oos_strategy = strategy_factory(**params)
            is_input, is_warmup = _with_warmup_context(df, is_df, is_strategy)
            oos_input, oos_warmup = _with_warmup_context(
                df, oos_df, oos_strategy
            )
            if execution_mode == "vectorized":
                is_res = vectorized.run(
                    is_input,
                    is_strategy,
                    cfg,
                    include_series=False,
                    warmup_rows=is_warmup,
                )
                oos_res = vectorized.run(
                    oos_input,
                    oos_strategy,
                    cfg,
                    include_series=False,
                    warmup_rows=oos_warmup,
                )
            else:
                is_res = runner(
                    is_input,
                    is_strategy,
                    cfg,
                    warmup_rows=is_warmup,
                )
                oos_res = runner(
                    oos_input,
                    oos_strategy,
                    cfg,
                    warmup_rows=oos_warmup,
                )

            is_m = is_res.metrics.to_dict() if is_res.metrics is not None else None
            oos_m = oos_res.metrics.to_dict() if oos_res.metrics is not None else None

            if is_res.metrics is not None:
                total_is_trades += is_res.metrics.total_trades
            if oos_res.metrics is not None:
                total_oos_trades += oos_res.metrics.total_trades

            row: dict[str, Any] = {
                "fold": fold_idx,
                "params": dict(params),
                "is_bars": len(is_df),
                "oos_bars": len(oos_df),
                "is_from": is_from,
                "is_to": is_to,
                "oos_from": oos_from,
                "oos_to": oos_to,
                "is_metrics": is_m,
                "oos_metrics": oos_m,
                "degradation": compute_degradation(is_m, oos_m),
            }
            if include_trades:
                row["oos_trades"] = [float(t.net_pnl) for t in oos_res.trades]
            fold_rows.append(row)

    overfit_flag = compute_overfit_flag(fold_rows)
    ranked = rank_results(fold_rows, metric=rank_by, metrics_key="oos_metrics")

    is_sharpes = [
        v
        for r in fold_rows
        if (v := _finite_metric(r["is_metrics"], "sharpe")) is not None
    ]
    oos_sharpes = [
        v
        for r in fold_rows
        if (v := _finite_metric(r["oos_metrics"], "sharpe")) is not None
    ]
    is_pfs = [
        v
        for r in fold_rows
        if (v := _finite_metric(r["is_metrics"], "profit_factor")) is not None
    ]
    oos_pfs = [
        v
        for r in fold_rows
        if (v := _finite_metric(r["oos_metrics"], "profit_factor")) is not None
    ]

    summary: dict[str, Any] = {
        "total_runs": len(fold_rows),
        "grid_size": len(combos),
        "total_is_trades": total_is_trades,
        "total_oos_trades": total_oos_trades,
        "median_is_sharpe": (
            round(statistics.median(is_sharpes), 4) if is_sharpes else None
        ),
        "median_oos_sharpe": (
            round(statistics.median(oos_sharpes), 4) if oos_sharpes else None
        ),
        "median_is_profit_factor": (
            round(statistics.median(is_pfs), 4) if is_pfs else None
        ),
        "median_oos_profit_factor": (
            round(statistics.median(oos_pfs), 4) if oos_pfs else None
        ),
    }

    return WalkForwardResult(
        status="ok",
        mode=mode,
        is_pct=is_pct,
        num_folds=folds,
        folds=fold_rows,
        ranked=ranked,
        overfit_flag=overfit_flag,
        summary=summary,
    )


_STRATEGIES: dict[str, type[BaseStrategy]] = {
    "buy_and_hold": BuyAndHoldStrategy,
    "ema_cross": EMACrossStrategy,
    "rsi_mean_reversion": RSIMeanReversionStrategy,
}


def _load_csv(csv_path: Path) -> pd.DataFrame:
    df = pd.read_csv(csv_path)
    ts = pd.to_datetime(df["bucket_time"])
    if ts.dt.tz is None:
        ts = ts.dt.tz_localize("Asia/Kolkata")
    else:
        ts = ts.dt.tz_convert("Asia/Kolkata")
    df["bucket_time"] = ts
    if "oi" not in df.columns:
        df["oi"] = 0
    return df


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        prog="python -m engine.backtest.walkforward",
        description="Run a walk-forward (IS/OOS) validation harness.",
    )
    parser.add_argument("--csv", required=True, help="Path to OHLCV CSV file.")
    parser.add_argument(
        "--strategy",
        default="ema_cross",
        choices=sorted(_STRATEGIES.keys()),
        help="Built-in reference strategy name (default: ema_cross).",
    )
    parser.add_argument(
        "--grid",
        action="append",
        default=[],
        help="Parameter grid item, e.g. --grid ema_fast=9,21 (repeatable).",
    )
    parser.add_argument("--folds", type=int, default=4, help="Number of OOS folds.")
    parser.add_argument(
        "--is-pct",
        type=float,
        default=0.7,
        help="In-sample fraction in (0, 1) (default: 0.7).",
    )
    parser.add_argument(
        "--mode",
        default="chronological",
        choices=["chronological", "rolling"],
        help="Walk-forward split mode.",
    )
    parser.add_argument(
        "--by-session",
        action="store_true",
        help="Snap fold boundaries to marketcal IST sessions.",
    )
    parser.add_argument("--tf", default="5m", help="Bar timeframe (e.g. 1m, 5m, 1d).")
    parser.add_argument("--capital", default="100000", help="Initial capital in INR.")
    parser.add_argument(
        "--json",
        nargs="?",
        const="-",
        default=None,
        dest="json_out",
        help="Emit JSON (to stdout if no path given, or write to file path).",
    )
    args = parser.parse_args(argv)

    df = _load_csv(Path(args.csv))
    grid = parse_grid_args(args.grid)
    capital = Decimal(str(args.capital))
    cfg = BacktestConfig(
        timeframe=args.tf,
        initial_capital=capital,
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=capital,
    )
    strat_cls = _STRATEGIES[args.strategy]
    res = run_walkforward(
        df,
        lambda **kw: strat_cls(**kw),
        grid,
        cfg,
        is_pct=args.is_pct,
        mode=args.mode,
        folds=args.folds,
        by_session=args.by_session,
    )

    if args.json_out is not None:
        payload = res.to_json(indent=2)
        if args.json_out == "-":
            print(payload)
        else:
            Path(args.json_out).write_text(payload, encoding="utf-8")
    else:
        print(
            f"status={res.status} strategy={args.strategy} folds={res.num_folds} "
            f"runs={len(res.folds)} overfit_flag={res.overfit_flag}"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
