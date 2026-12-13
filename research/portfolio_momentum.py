"""Portfolio momentum research reproduction (bar-by-bar, shared cash).

The UI backtests one symbol per job, so this script is the portfolio version:
point-in-time liquid top 100, weekly rebalance, rank by 60-day return among
symbols above SMA100, hold the top 3 equally, force exit after 20 bars.

Run from the repo root with the engine venv:

    engine/.venv/bin/python research/portfolio_momentum.py \
        --data /tmp/ss_research/data/yf_2y_1d.csv

It prints 2025, 2026 and full-period returns. This is research code, not a
product path, and it is not a 5%/month promise.
"""
from __future__ import annotations

import argparse
import math
from decimal import Decimal
from pathlib import Path
import sys

import numpy as np
import pandas as pd

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "engine"))

from backtest.portfolio import PortfolioConfig, run_portfolio  # noqa: E402
from costs import Segment, fixed_ticks  # noqa: E402

CAP = Decimal("100000")
DROP = {"VEDL", "HEGAM", "TRENT", "POLICYBZR", "INDUSINDBK"}


def load_bars(path: Path) -> dict[str, pd.DataFrame]:
    df = pd.read_csv(path, parse_dates=["bucket_time"])
    df = df[~df.symbol.isin(DROP)].dropna(
        subset=["open", "high", "low", "close", "volume"]
    )
    df = df[df.volume > 0]
    ts = pd.to_datetime(df["bucket_time"])
    df["bucket_time"] = (
        ts.dt.tz_localize("Asia/Kolkata")
        if ts.dt.tz is None
        else ts.dt.tz_convert("Asia/Kolkata")
    )
    bars: dict[str, pd.DataFrame] = {}
    for symbol, frame in df.groupby("symbol", sort=False):
        frame = (
            frame.sort_values("bucket_time")
            .drop_duplicates("bucket_time")
            .reset_index(drop=True)
        )
        if len(frame) < 300:
            continue
        frame["oi"] = 0
        bars[symbol] = frame[
            ["bucket_time", "open", "high", "low", "close", "volume", "oi"]
        ]
    return bars


def wide(bars: dict[str, pd.DataFrame], column: str) -> pd.DataFrame:
    return pd.concat(
        [g.set_index("bucket_time")[column].rename(s) for s, g in bars.items()],
        axis=1,
    ).sort_index()


def point_in_time_universe(
    bars: dict[str, pd.DataFrame], n: int = 100, warm_days: int = 60
) -> set[str]:
    rows = {
        symbol: float((g.iloc[:warm_days].close * g.iloc[:warm_days].volume).median())
        for symbol, g in bars.items()
    }
    return set(pd.Series(rows).sort_values(ascending=False).head(n).index)


def rebalance_dates(index: pd.DatetimeIndex, freq: str = "W") -> list[pd.Timestamp]:
    series = pd.Series(index, index=index)
    return list(series.groupby([index.isocalendar().year, index.isocalendar().week]).last())


def targets(
    close: pd.DataFrame, lookback: int, top_k: int
) -> dict[pd.Timestamp, set[str]]:
    ret = close.pct_change(lookback, fill_method=None)
    sma = close.rolling(100, min_periods=100).mean()
    out: dict[pd.Timestamp, set[str]] = {}
    for date in rebalance_dates(close.index):
        px = close.loc[date]
        eligible = px.notna() & (px > sma.loc[date])
        score = ret.loc[date].where(eligible)
        out[date] = set(score.dropna().sort_values(ascending=False).index[:top_k])
    return out


def simulate(
    bars: dict[str, pd.DataFrame],
    close: pd.DataFrame,
    target_at: dict[pd.Timestamp, set[str]],
    top_k: int,
    hold: int,
):
    positions = {s: {t: i for i, t in enumerate(g["bucket_time"])} for s, g in bars.items()}
    signals = {s: np.zeros(len(g), dtype=np.int64) for s, g in bars.items()}
    for date, selected in target_at.items():
        for symbol in bars:
            idx = positions[symbol].get(date)
            if idx is not None:
                signals[symbol][idx] = 1 if symbol in selected else -1
    cfg = PortfolioConfig(
        mode="long_term",
        initial_capital=CAP,
        max_positions=top_k,
        allocation="equal",
        holding_period_bars=hold,
        timeframe="1d",
        segment=Segment.EQUITY_DELIVERY,
        slippage_model=fixed_ticks(1),
        signal_lag_bars=1,
    )
    result = run_portfolio(bars, signals, config=cfg)
    equity = pd.Series(
        [e["value"] for e in result.equity],
        index=pd.to_datetime([e["ts"] for e in result.equity]),
    )
    return equity, result


def report(equity: pd.Series, start: str, end: str, label: str) -> None:
    seg = equity[
        (equity.index >= pd.Timestamp(start, tz="Asia/Kolkata"))
        & (equity.index <= pd.Timestamp(end, tz="Asia/Kolkata"))
    ]
    base = float(seg.iloc[0])
    monthly = seg.resample("ME").last().pct_change()
    monthly.iloc[0] = monthly.iloc[0] / base - 1
    monthly = monthly.dropna()
    dd = (seg / seg.cummax() - 1).min()
    daily = seg.pct_change().dropna()
    sharpe = daily.mean() / daily.std() * math.sqrt(252) if daily.std() > 0 else 0
    print(
        f"{label:<6} total={((float(seg.iloc[-1]) / base - 1) * 100):7.1f}% "
        f"mean={monthly.mean() * 100:5.2f}%/mo median={monthly.median() * 100:5.2f}% "
        f"min={monthly.min() * 100:7.2f}% >=5%={(monthly >= 0.05).mean() * 100:5.1f}% "
        f"dd={dd * 100:6.1f}% sharpe={sharpe:5.2f}"
    )


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--data", default="/tmp/ss_research/data/yf_2y_1d.csv")
    parser.add_argument("--lookback", type=int, default=60)
    parser.add_argument("--top-k", type=int, default=3)
    parser.add_argument("--hold", type=int, default=20)
    args = parser.parse_args()

    bars = load_bars(Path(args.data))
    universe = point_in_time_universe(bars)
    bars = {s: g for s, g in bars.items() if s in universe}
    close = wide(bars, "close")
    target_at = targets(close, args.lookback, args.top_k)
    equity, result = simulate(bars, close, target_at, args.top_k, args.hold)
    print(
        f"universe={len(bars)} lookback={args.lookback} top_k={args.top_k} "
        f"hold={args.hold} trades={result.metrics.total_trades}"
    )
    report(equity, "2025-01-01", "2025-12-31", "2025")
    report(equity, "2026-01-01", "2026-12-11", "2026")
    report(equity, "2024-12-11", "2026-12-11", "full")


if __name__ == "__main__":
    main()
