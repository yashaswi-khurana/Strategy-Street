"""Hybrid deterministic + probabilistic research pipeline.

Deterministic layer : SMA trend gate + ATR stop (base_strategy.py)
Probabilistic layer : calibrated LightGBM on cost-aware triple-barrier labels,
                      trained with purged walk-forward, applied as an OOS gate.

Outputs:
  * label-level OOS diagnostics (AUC, base rate, return by probability decile)
  * bar-by-bar backtest: deterministic vs gated at several thresholds
"""
from __future__ import annotations

import argparse
import json
import sys
from decimal import Decimal
from pathlib import Path

import numpy as np
import pandas as pd

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "engine"))
sys.path.insert(0, str(ROOT / "research"))
sys.path.insert(0, str(ROOT / "research" / "hybrid"))

from sklearn.metrics import roc_auc_score  # noqa: E402

from ml.labels import LabelConfig  # noqa: E402
from ml.model import ModelConfig, _fit_with_calibration  # noqa: E402
from ml.dataset import build_dataset  # noqa: E402
from ml.features import FEATURE_COLUMNS  # noqa: E402
from ml.splits import purged_walkforward_splits  # noqa: E402

from base_strategy import UserStrategy  # noqa: E402
from backtest.engines import run_engine  # noqa: E402
from backtest.event_driven import run as run_event  # noqa: E402
from backtest.vectorized import run as run_vec  # noqa: E402
from backtest.types import BacktestConfig, SizingRule  # noqa: E402
from backtest.confidence import SeriesConfidenceProvider  # noqa: E402
from costs import fixed_ticks, Segment  # noqa: E402


def load_data(path: str) -> pd.DataFrame:
    df = pd.read_csv(path)
    df["bucket_time"] = pd.to_datetime(df["bucket_time"])
    if df["bucket_time"].dt.tz is None:
        df["bucket_time"] = df["bucket_time"].dt.tz_localize("Asia/Kolkata")
    df = df.dropna(subset=["open", "high", "low", "close", "volume"])
    df = df.drop_duplicates(["symbol", "bucket_time"]).sort_values(["symbol", "bucket_time"])
    df["oi"] = 0
    return df.reset_index(drop=True)


def build_pool(df: pd.DataFrame, tf: str, params: dict, label_cfg: LabelConfig, max_symbols: int):
    rows = []
    syms = sorted(df.symbol.unique())[:max_symbols]
    for k, sym in enumerate(syms):
        d = df[df.symbol == sym].reset_index(drop=True)
        if len(d) < int(params["warmup_bars"]) + 120:
            continue
        sig = UserStrategy(**params).generate_signals(d.copy())["signal"].to_numpy()
        if (sig == 1).sum() < 5:
            continue
        try:
            ds = build_dataset(
                d, symbol=sym, tf=tf, mode="long_term", label_config=label_cfg,
                base_signal=sig, artifact_dir="/tmp/ss_research/ml_artifacts",
            ).frame
        except Exception as exc:
            print("skip", sym, type(exc).__name__, exc)
            continue
        ds = ds[ds["base_signal"] == 1].copy()
        if ds.empty:
            continue
        ds["symbol"] = sym
        rows.append(ds)
    if not rows:
        raise SystemExit("no dataset rows")
    out = pd.concat(rows, ignore_index=True)
    out = out.sort_values("bucket_time", kind="mergesort").reset_index(drop=True)
    return out


def walk_forward(pool: pd.DataFrame, cfg: ModelConfig):
    feats = pool[list(FEATURE_COLUMNS)].to_numpy(dtype=float)
    target = (pool["label"].to_numpy(dtype=np.int64) > 0).astype(np.int64)
    returns = pool["label_return"].to_numpy(dtype=float)
    splits = purged_walkforward_splits(
        pool["bucket_time"], pool["label_end_time"],
        n_splits=cfg.n_splits, is_pct=cfg.is_pct, embargo_bars=cfg.embargo_bars,
        by_session=True,
    )
    oos = []
    for fold in splits:
        model, cal = _fit_with_calibration(cfg, feats[fold.train_idx], target[fold.train_idx])
        p = cal.transform(model.predict_proba(feats[fold.test_idx]))
        idx = fold.test_idx
        oos.append(pd.DataFrame({
            "symbol": pool["symbol"].to_numpy()[idx],
            "bucket_time": pool["bucket_time"].to_numpy()[idx],
            "p": p,
            "y": target[idx],
            "r": returns[idx],
            "fold": fold.fold,
            "test_start": fold.test_start,
        }))
    return pd.concat(oos, ignore_index=True)


def label_report(oos: pd.DataFrame):
    y, p, r = oos.y.to_numpy(), oos.p.to_numpy(), oos.r.to_numpy()
    print(f"OOS entries={len(oos)} base_win_rate={y.mean():.3f} AUC={roc_auc_score(y, p):.4f}")
    oos = oos.copy()
    oos["decile"] = pd.qcut(oos.p.rank(method="first"), 10, labels=False)
    tab = oos.groupby("decile").agg(n=("r", "size"), p=("p", "mean"), win=("y", "mean"), ret=("r", "mean"))
    print((tab.assign(p=tab.p.round(3), win=tab.win.round(3), ret=(tab.ret * 100).round(3))).to_string())
    for thr in (0.5, 0.55, 0.6, 0.65):
        m = oos.p >= thr
        if m.sum() == 0:
            continue
        print(f"  thr={thr:.2f} n={int(m.sum())} win={oos.loc[m,'y'].mean():.3f} "
              f"mean_label_ret={oos.loc[m,'r'].mean()*100:.3f}% all={oos.r.mean()*100:.3f}%")


def backtest(pool_oos: pd.DataFrame, df: pd.DataFrame, tf: str, params: dict,
             thresholds: list[float], stop_atr: float):
    start = pool_oos["test_start"].min()
    print(f"OOS start {start}")
    p_by_sym = {s: g.set_index("bucket_time")["p"] for s, g in pool_oos.groupby("symbol")}
    out = []
    for sym, g in df.groupby("symbol", sort=False):
        d = g[g.bucket_time >= start].reset_index(drop=True)
        if len(d) < 150 or sym not in p_by_sym:
            continue
        # confidence series: 0 everywhere, OOS probability at base BUY bars
        ps = p_by_sym[sym]
        conf = pd.Series(0.0, index=d["bucket_time"])
        common = conf.index.intersection(ps.index)
        conf.loc[common] = ps.loc[common].to_numpy()
        base_cfg = dict(
            timeframe=tf, initial_capital=Decimal("100000"),
            sizing_rule=SizingRule.FIXED_CAPITAL, sizing_value=Decimal("100000"),
            segment=Segment.EQUITY_DELIVERY, slippage_model=fixed_ticks(1),
        )
        strat_params = {**params, "stop_atr": stop_atr}
        # deterministic
        r0 = run_vec(d, UserStrategy(**strat_params), BacktestConfig(**base_cfg))
        out.append({"symbol": sym, "arm": "det", "thr": 0.0, "eq": r0.equity[-1]["value"],
                    "trades": r0.metrics.total_trades, "dd": r0.metrics.max_drawdown_pct or 0,
                    "win": r0.metrics.win_rate_pct or 0})
        for thr in thresholds:
            cfg = BacktestConfig(
                **{**base_cfg, "sizing_rule": SizingRule.CONFIDENCE_SCALED,
                   "confidence_curve": "step", "min_confidence": thr,
                   "max_position_pct": Decimal("1.0"), "risk_per_trade_pct": Decimal("1.0"),
                   "stop_distance_pct": Decimal("0.02")}
            )
            r = run_vec(d, UserStrategy(**strat_params), cfg,
                        confidence_provider=SeriesConfidenceProvider(conf))
            out.append({"symbol": sym, "arm": "hybrid", "thr": thr, "eq": r.equity[-1]["value"],
                        "trades": r.metrics.total_trades, "dd": r.metrics.max_drawdown_pct or 0,
                        "win": r.metrics.win_rate_pct or 0})
    res = pd.DataFrame(out)
    res["ret"] = res["eq"] / 100000 - 1
    print(res.groupby(["arm", "thr"]).agg(
        n=("ret", "size"), mean_ret=("ret", lambda s: round(s.mean() * 100, 2)),
        median_ret=("ret", lambda s: round(s.median() * 100, 2)),
        pos=("ret", lambda s: round((s > 0).mean() * 100, 1)),
        trades=("trades", "mean"), win=("win", "median"), dd=("dd", "median")).to_string())
    res.to_csv("/tmp/ss_research/hybrid_backtest.csv", index=False)
    return res


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", default="/tmp/ss_research/data/yf_60d_15m.csv")
    ap.add_argument("--tf", default="15m")
    ap.add_argument("--symbols", type=int, default=80)
    ap.add_argument("--entry-sma", type=int, default=100)
    ap.add_argument("--stop-atr", type=float, default=2.0)
    ap.add_argument("--profit", type=float, default=0.03)
    ap.add_argument("--stop", type=float, default=0.015)
    ap.add_argument("--max-bars", type=int, default=48)
    ap.add_argument("--thresholds", default="0.5,0.55,0.6")
    args = ap.parse_args()

    params = {"entry_sma": args.entry_sma, "exit_sma": args.entry_sma,
              "stop_atr": args.stop_atr, "warmup_bars": args.entry_sma + 10}
    label_cfg = LabelConfig(horizon="long_term",
                            profit_target_pct=Decimal(str(args.profit)),
                            stop_loss_pct=Decimal(str(args.stop)),
                            max_bars=args.max_bars, include_costs=True)
    df = load_data(args.data)
    pool = build_pool(df, args.tf, params, label_cfg, args.symbols)
    print(f"pooled entries={len(pool)} symbols={pool.symbol.nunique()} "
          f"win_rate={ (pool.label > 0).mean():.3f}")
    cfg = ModelConfig(kind="lightgbm", n_splits=4, is_pct=0.6, embargo_bars=6,
                      calibration="isotonic", calibration_fraction=0.2,
                      n_estimators=200, learning_rate=0.05, seed=7)
    oos = walk_forward(pool, cfg)
    oos.to_parquet("/tmp/ss_research/hybrid_oos.parquet")
    label_report(oos)
    thresholds = [float(x) for x in args.thresholds.split(",")]
    backtest(oos, df, args.tf, params, thresholds, args.stop_atr)
    oos.to_parquet("/tmp/ss_research/hybrid_oos.parquet")


if __name__ == "__main__":
    main()
