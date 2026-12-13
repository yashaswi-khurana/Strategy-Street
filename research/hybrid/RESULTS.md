# Hybrid experiment — results

**Date:** 2026-12-12
**Question:** does a calibrated probabilistic gate on top of a deterministic
SMA + ATR-stop strategy add out-of-sample edge, and can it reach 10%/month?
**Answer:** no. The gate has no usable discrimination; it mostly reduces
exposure. The 10% claim is killed.

## Setup

Deterministic layer (`research/hybrid/base_strategy.py`):
`close > SMA(N)` long, exit on `close < SMA(N)` or a hard `k×ATR(14)` stop,
entry/exit at the next open.

Probabilistic layer:
`ml.build_dataset` with **long-term triple-barrier labels** (profit +3%, stop
−1.5%, max 48 bars on 15m / 12 bars on 1h, costs included), features from
`ml.features` (including the base signal), **purged/embargoed walk-forward**
(`n_splits=4`, `is_pct=0.6`, embargo 6), calibrated LightGBM
(`calibration="isotonic"`, 200 trees), trained only on base-signal entry rows.
The gate takes an entry only if OOS probability ≥ threshold (`step` sizing, full
size above the threshold).

## Results

### 15m, 80 liquid NSE names, OOS 2026-11-11 → 2026-12-11

| Arm | Mean OOS return | Median | Positive | Trades/sym | Median DD |
|---|---:|---:|---:|---:|---:|
| Deterministic (2×ATR stop) | **−2.73%** | −3.34% | 25.0% | 12.2 | 7.8% |
| Hybrid, p ≥ 0.50 | −0.29% | −0.58% | 13.8% | 1.6 | 1.4% |
| Hybrid, p ≥ 0.55 | −0.22% | −0.47% | 13.8% | 1.5 | 1.3% |
| Hybrid, p ≥ 0.60 | +0.14% | 0.00% | 2.5% | 0.3 | 0.0% |

Label level: OOS entries 926, base win rate 38.3%, **AUC 0.495**. Top
probability decile win 44.1%, mean label return +0.089% vs −0.130% overall —
a tiny ordering, not enough to overcome costs at scale.

### 1h, 100 liquid NSE names, 2 years, OOS 2025-10-10 → 2026-12-11

| Arm | Mean OOS return | Median | Positive | Trades/sym | Median DD |
|---|---:|---:|---:|---:|---:|
| Deterministic (2×ATR stop) | **−9.52%** | −16.08% | 22.0% | 87.3 | 28.7% |
| Hybrid, p ≥ 0.50 | −0.23% | 0.00% | 3.0% | 0.2 | 0.0% |
| Hybrid, p ≥ 0.55 | −0.27% | 0.00% | 2.0% | 0.2 | 0.0% |
| Hybrid, p ≥ 0.60 | −0.11% | 0.00% | 0.0% | 0.1 | 0.0% |

Label level: OOS entries 9,535, base win rate 38.4%, **AUC 0.509**. Top
decile win 39.9%, mean label return −0.15% vs −0.33% bottom — the ordering
exists but **every decile is negative after costs**. Thresholds above 0.5 select
almost no trades, so the "improvement" is cash, not alpha.

### Stop-loss check (daily core, ₹5,000, 12 months)

| Stop | NIFTYBEES | TCS | SBIN |
|---|---:|---:|---:|
| 10×ATR | +14.1% | +8.9% | +14.1% |
| 3×ATR | +14.1% | +8.9% | +14.1% |
| 2×ATR | +13.3% | +8.9% | +14.1% |
| 1.5×ATR | +13.3% | +9.9% | +14.1% |

The SMA exit fires before the stop in almost every trade, so the stop is a
catastrophe guard, not a return lever. It is kept, but it does not create the
10%.

## Why it failed

1. **No information.** AUC 0.495–0.509 means the probability is essentially
   random with respect to the triple-barrier outcome. A gate cannot select
   winners it cannot identify.
2. **Negative base expectancy.** The fast SMA entries lose after costs
   (−0.20% mean label return on 1h). Meta-labeling filters; it cannot flip a
   negative base.
3. **The gate's apparent gain is exposure reduction.** Trading 0.2 times per
   symbol avoids losses by not being in the market. That is risk management, not
   alpha, and it cannot produce 10%/month.
4. **Small sample / one regime.** The 15m OOS is one month; the 1h OOS spans a
   year but the base rule is fast and whipsaws.

## Verdict

* **10%/month via this hybrid: KILLED.** No evidence supports it.
* **Hybrid gate as a product feature: PARK.** It is well-engineered and honest,
  but without a feature that predicts, it is a sophisticated "trade less".
* **Deterministic core: remains the only positive family** (`research/
  final_strategy.py`, daily SMA20; ~+0.4%/month over the year, with lumpy
  months).
* **Stop-loss: added and retained** in `research/hybrid/base_strategy.py`
  (2×ATR) and available in `research/final_strategy.py` (`stop_atr`), but the
  evidence says the exit rule, not the stop, does the work.

## What would be needed to revisit

A feature with real OOS IC (order flow, delivery data, news/earnings, or a
cross-sectional ranking layer), more than 60 days of real 15m history, and an
OOS AUC materially above 0.55 with positive net returns in the top decile. Without
that, more modelling is curve-fitting.
