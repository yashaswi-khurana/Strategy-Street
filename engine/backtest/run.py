"""CLI runner for single-stock vectorized backtests."""

from __future__ import annotations

import argparse
from decimal import Decimal
from pathlib import Path

import pandas as pd

from sdk.base_strategy import BaseStrategy
from sdk.examples import (
    BuyAndHoldStrategy,
    EMACrossStrategy,
    RSIMeanReversionStrategy,
)

from .types import BacktestConfig, SizingRule
from .vectorized import run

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
        prog="python -m engine.backtest.run",
        description="Run a single-stock vectorized backtest from an OHLCV CSV.",
    )
    parser.add_argument("--csv", required=True, help="Path to OHLCV CSV file.")
    parser.add_argument(
        "--strategy",
        required=True,
        choices=sorted(_STRATEGIES.keys()),
        help="Built-in reference strategy name.",
    )
    parser.add_argument("--tf", default="15m", help="Bar timeframe (e.g. 1m, 5m, 1d).")
    parser.add_argument(
        "--capital",
        default="100000",
        help="Initial capital in INR (Decimal string).",
    )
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
    strategy = _STRATEGIES[args.strategy]()
    capital = Decimal(str(args.capital))
    cfg = BacktestConfig(
        timeframe=args.tf,
        initial_capital=capital,
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=capital,
    )
    result = run(df, strategy, cfg)

    if args.json_out is not None:
        payload = result.to_json(indent=2)
        if args.json_out == "-":
            print(payload)
        else:
            Path(args.json_out).write_text(payload, encoding="utf-8")
    else:
        m = result.metrics
        net = m.net_pnl if m is not None else None
        trades = m.total_trades if m is not None else 0
        print(
            f"status={result.status} strategy={args.strategy} tf={args.tf} "
            f"bars={len(df)} trades={trades} net_pnl={net}"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
