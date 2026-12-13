"""Fast bar-by-bar-equivalent backtest of the saved OOS probabilities."""
from __future__ import annotations
import sys
from decimal import Decimal
from pathlib import Path
import pandas as pd

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "engine")); sys.path.insert(0, str(ROOT / "research")); sys.path.insert(0, str(ROOT / "research" / "hybrid"))
from base_strategy import UserStrategy
from backtest.vectorized import run as run_vec
from backtest.event_driven import run as run_event
from backtest.types import BacktestConfig, SizingRule
from backtest.confidence import SeriesConfidenceProvider
from costs import fixed_ticks, Segment

oos = pd.read_parquet("/tmp/ss_research/hybrid_oos.parquet")
start = oos["test_start"].min()
df = pd.read_csv("/tmp/ss_research/data/yf_60d_15m.csv")
df["bucket_time"] = pd.to_datetime(df["bucket_time"]); df["oi"] = 0
df = df.dropna(subset=["open","high","low","close","volume"]).sort_values(["symbol","bucket_time"])
params = {"entry_sma":100,"exit_sma":100,"stop_atr":2.0,"warmup_bars":110}
base = dict(timeframe="15m", initial_capital=Decimal("100000"), sizing_value=Decimal("100000"),
            segment=Segment.EQUITY_DELIVERY, slippage_model=fixed_ticks(1))
p_by = {s: g.set_index("bucket_time")["p"] for s,g in oos.groupby("symbol")}
rows=[]
for sym,g in df.groupby("symbol", sort=False):
    d=g[g.bucket_time>=start].reset_index(drop=True)
    if len(d)<150 or sym not in p_by: continue
    conf=pd.Series(0.0,index=d["bucket_time"]); common=conf.index.intersection(p_by[sym].index); conf.loc[common]=p_by[sym].loc[common].to_numpy()
    r0=run_vec(d, UserStrategy(**params), BacktestConfig(**base, sizing_rule=SizingRule.FIXED_CAPITAL))
    rows.append((sym,"det",0.0,r0.equity[-1]["value"],r0.metrics.total_trades,r0.metrics.win_rate_pct or 0,r0.metrics.max_drawdown_pct or 0))
    for thr in (0.50,0.55,0.60):
        cfg=BacktestConfig(**{**base,"sizing_rule":SizingRule.CONFIDENCE_SCALED,"confidence_curve":"step",
            "min_confidence":thr,"max_position_pct":Decimal("1.0"),"risk_per_trade_pct":Decimal("1.0"),"stop_distance_pct":Decimal("0.02")})
        r=run_vec(d, UserStrategy(**params), cfg, confidence_provider=SeriesConfidenceProvider(conf))
        rows.append((sym,"hybrid",thr,r.equity[-1]["value"],r.metrics.total_trades,r.metrics.win_rate_pct or 0,r.metrics.max_drawdown_pct or 0))
res=pd.DataFrame(rows,columns=["symbol","arm","thr","eq","trades","win","dd"]); res["ret"]=res["eq"]/100000-1
print(f"OOS start {start}  symbols {res.symbol.nunique()}")
print(res.groupby(["arm","thr"]).agg(n=("ret","size"),mean=("ret",lambda s:round(s.mean()*100,2)),median=("ret",lambda s:round(s.median()*100,2)),
    pos=("ret",lambda s:round((s>0).mean()*100,1)),trades=("trades","mean"),win=("win","median"),dd=("dd","median")).to_string())
res.to_csv("/tmp/ss_research/hybrid_backtest.csv",index=False)
# parity spot-check on 3 symbols
print("bar-by-bar parity spot check:")
for sym in res.symbol.unique()[:3]:
    d=df[(df.symbol==sym)&(df.bucket_time>=start)].reset_index(drop=True)
    a=run_vec(d, UserStrategy(**params), BacktestConfig(**base, sizing_rule=SizingRule.FIXED_CAPITAL))
    b=run_event(d, UserStrategy(**params), BacktestConfig(**base, sizing_rule=SizingRule.FIXED_CAPITAL))
    print(f"  {sym} vec={a.equity[-1]['value']:.2f} bar={b.equity[-1]['value']:.2f} trades={a.metrics.total_trades}/{b.metrics.total_trades}")
