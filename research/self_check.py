"""Self-check for research/final_strategy.py.

Run from the engine directory:
    cd engine && .venv/bin/python ../research/self_check.py
"""
from __future__ import annotations

import sys
from decimal import Decimal
from pathlib import Path

import numpy as np
import pandas as pd

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "engine"))
sys.path.insert(0, str(ROOT / "research"))

from final_strategy import UserStrategy  # noqa: E402
from backtest.engines import run_engine  # noqa: E402
from backtest.types import BacktestConfig, SizingRule  # noqa: E402
from sdk import execute_strategy  # noqa: E402


def make_frame(n: int = 1500, seed: int = 7) -> pd.DataFrame:
    rng = np.random.default_rng(seed)
    # Trending walk with a down-leg so the regime filter has both states.
    drift = np.where(np.arange(n) < n // 2, 0.0004, -0.0002)
    ret = drift + rng.normal(0, 0.002, n)
    close = 100 * np.cumprod(1 + ret)
    open_ = np.r_[close[0], close[:-1]]
    high = np.maximum(open_, close) * (1 + rng.uniform(0, 0.002, n))
    low = np.minimum(open_, close) * (1 - rng.uniform(0, 0.002, n))
    ts = pd.date_range("2026-01-01 09:15", periods=n, freq="15min", tz="Asia/Kolkata")
    return pd.DataFrame(
        {
            "bucket_time": ts,
            "open": open_,
            "high": high,
            "low": low,
            "close": close,
            "volume": rng.integers(10_000, 100_000, n),
            "oi": np.zeros(n, dtype=int),
        }
    )


def main() -> None:
    df = make_frame()
    strat = UserStrategy()

    out = execute_strategy(strat, df)
    sig = out["signal"].to_numpy()
    warmup = strat.warmup_bars
    assert set(np.unique(sig)) <= {-1, 0, 1}, "signal outside {-1,0,1}"
    assert (sig[:warmup] == 0).all(), "signal emitted during warmup"
    assert (sig != 0).any(), "strategy never traded on the synthetic trend"

    cfg = BacktestConfig(
        timeframe="15m",
        initial_capital=Decimal("100000"),
        sizing_rule=SizingRule.FIXED_CAPITAL,
        sizing_value=Decimal("100000"),
    )
    vec = run_engine("default", df, UserStrategy(), cfg)
    bar = run_engine("bar-by-bar", df, UserStrategy(), cfg)
    assert vec.equity[-1]["value"] == bar.equity[-1]["value"], "engine parity mismatch"
    assert vec.metrics.total_trades == bar.metrics.total_trades
    print(
        f"OK bars={len(df)} warmup={warmup} trades={vec.metrics.total_trades} "
        f"final_equity={vec.equity[-1]['value']:.2f} "
        f"trades_parity={bar.metrics.total_trades}"
    )


if __name__ == "__main__":
    main()
