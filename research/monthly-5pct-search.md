# Search for a ≥5%/month strategy — evidence and result

**Date:** 2026-12-12
**Question:** find a strategy that returns at least 5% per month, and confirm it
with the repo's bar-by-bar backtest (not a vectorized research-only simulation).
**Answer:** **No honest, robust strategy met the target.** The only variants that
showed ≥5%/month average depended on a forward-selected universe and a few
small-cap outliers, or on 5× intraday leverage that lost 49–67% in 2025. The
best robust, point-in-time result was **~1.9%/month** over 2025–2026.

This note is reproducible; the scratch scripts are under `/tmp/ss5_research/`.

---

## 1. What was tested (and how)

**Engine.** `engine/backtest/portfolio.py::run_portfolio()` — the shared-cash,
bar-by-bar portfolio simulator: signal at bar *t*, fill at bar *t+1* open,
statutory Indian charges (`engine/costs/`), 1-tick slippage, participation cap,
integer quantities, no lookahead. The same signals were also replayed through
`engine/backtest/engines.py::run_engine("bar-by-bar", ...)` on a single symbol
and matched the vectorized engine exactly (NATIONALUM: 3 trades, +59.44%,
20.75% max DD under both), so the confirmation is on the product's bar-by-bar
path.

**Data.**
- Daily NSE bars, 225 symbols, 2024-12-11 → 2026-12-11 (Yahoo, unadjusted).
- 1-hour NSE bars, 227 symbols, 2023-12-28 → 2026-12-11.
- Five symbols with split/demerger-like jumps (VEDL, HEGAM, TRENT, POLICYBZR,
  INDUSINDBK) were excluded rather than allowed to create fake losses.
- The liquid-250 list is current-selected; this is a survivorship bias and it
  flatters every result. A point-in-time top-100 by median turnover in the first
  60 sessions was used for the final test to reduce the lookahead.

**Protocol.** Signals computed from closes up to the rebalance bar; execution at
the next open. 2025 is the parameter-selection year; 2026 is held out. Costs are
delivery (cash equity) unless stated otherwise.

**Families tested.** Cross-sectional momentum (20/60/120/250-day lookback, top
3/5/10, weekly and monthly), trend-filtered momentum (SMA 50/100/200), short-term
reversal, volatility-scaled allocation, market-regime filters (equal-weight
index above/below SMA100/SMA200), holding-period caps (20/60 bars), 1-hour
momentum, and 5× intraday momentum (MIS, session square-off).

---

## 2. Headline results (bar-by-bar, net of costs)

### 2.1 Best robust configuration — point-in-time top 100

Rules: weekly rebalance; rank by 60-day return among symbols with close > SMA100;
hold the top 3 equally; force exit after 20 bars; next-open fills; 1-tick
slippage; delivery costs.

| Period | Total | Mean / month | Median / month | Worst month | Months ≥5% | Max DD | Sharpe |
|---|---:|---:|---:|---:|---:|---:|---:|
| 2025 | +2.4% | **0.23%** | 0.00% | −4.03% | 8% | −13.3% | 0.23 |
| 2026 | +50.3% | **3.73%** | 2.58% | −8.31% | 42% | −14.8% | 1.64 |
| Full | +52.9% | **1.88%** | 0.00% | −8.31% | 24% | −14.8% | 1.04 |

Excluding the top three contributors (NATIONALUM, PAYTM, GREAVESCOT):

| Period | Mean / month | Total |
|---|---:|---:|
| 2025 | −0.03% | −0.8% |
| 2026 | 0.81% | +5.3% |

The strategy is not 5%/month, and its 2026 return is concentrated.

### 2.2 The only ≥5% averages — and why they are not trustworthy

| Variant | 2025 | 2026 | Why it fails |
|---|---:|---:|---|
| All 220 symbols, L60, top 10, weekly | 6.25% | 4.16% | Includes small-cap outliers; 2025 is driven by one +60.9% month from CUPID and GRSE |
| All 220 symbols, L60, top 3, hold 20 | 6.51% | 5.15% | Same outliers; removing CUPID/GRSE drops 2025 to ~0% |
| Forward-selected top 100, L60, top 3, hold 20 | 5.73% | 5.02% | Universe chosen by full-period turnover = lookahead; point-in-time universe gives 0.23%/3.73% |
| 5× intraday momentum (MIS, 10:15–15:15) | −1.8% to −6.1% | +5.5% to +6.8% | 2025 drawdown −49% to −67%; ruinous, regime-dependent |

The +60.9% month is real in the unadjusted data (CUPID ~2×, GRSE ~2.3× over the
period), but it is a handful of names, not a repeatable edge. The 2025 return for
the all-symbol variants is negative before those two names.

### 2.3 1-hour momentum

Point-in-time top 100, the same family on 1h bars, was much weaker: 1.2–1.7% per
month in 2025 and approximately 0% in 2026, with 3–8% maximum drawdown. Higher
frequency did not create the missing edge; costs and noise consumed it.

### 2.4 Market filters and volatility sizing

Equal-weight index > SMA100/SMA200 and volatility-based allocation did not lift
the robust strategy above 3.7%/month in 2026 and left 2025 at ~0.2%/month. The
filters mostly reduced exposure and return.

---

## 3. Why the target is hard

- 5%/month compounded is **79.6%/year**. At ~36% annualised equity volatility
  that is a Sharpe ratio of about **2.2**; the robust strategies here have
  Sharpe ~1.0–1.6.
- The repo's leakage-safe ML experiment already failed to find a predictive
  edge: OOS AUC **0.495** (15m) and **0.509** (1h), every probability decile
  negative after costs (`research/hybrid/RESULTS.md`).
- The product has **no overnight leverage and no options/futures execution**.
  Intraday MIS leverage exists in the engine, but the 5× test lost more than half
  the account in 2025.
- The sample is short and survivor-biased: 2 years of current liquid names, no
  delisted stocks, unadjusted Yahoo prices, and no market impact beyond the
  participation cap. A truly point-in-time, survivorship-free test would likely
  be **worse**, not better.

---

## 4. What would be required to reach 5%/month

1. **A real predictive edge** — OOS AUC materially above 0.55 with a positive
   top decile after costs, or a cross-sectional ranking layer with a robust
   long-short spread. The existing feature set does not have it.
2. **Leverage** — roughly 2–3× on a 2–3%/month strategy. This requires F&O
   futures/margin, doubles or triples drawdowns, and the repo does not expose it
   for overnight positions. The 5× intraday test shows the failure mode.
3. **Options or a different instrument** — premium selling or convexity can
   target 5%/month, but there is no options history in the repo and the ruin risk
   is high; this is outside the current product constraints.
4. **New data** — order flow, delivery percentage, earnings dates, or a
   licensed alternative dataset. `research/strategy_log.md` and the debate log
   already flag this as the missing ingredient.

---

## 5. Recommendation

Do not ship a 5%/month claim. The honest product statement remains the measured
range from the evidence: roughly **0.1–1%/month** for the deterministic core, and
the new portfolio momentum result is **~2%/month full-period** with a **−15%**
drawdown, not 5%.

If the target is non-negotiable, the next step is a deliberate leveraged or
options research track with a hard risk budget — not a relabelled version of the
results above. That needs an explicit decision because it changes the product's
risk posture and the “refuses to lie” positioning.

---

## 6. Reproduction

```bash
# daily, point-in-time universe, bar-by-bar portfolio confirmation
engine/.venv/bin/python research/portfolio_momentum.py \
  --data /tmp/ss_research/data/yf_2y_1d.csv

# 1h momentum
cd /tmp/ss5_research && \
  /home/yashaswi-khurana/GitHub/Strategy-Street/engine/.venv/bin/python hourly_test2.py

# 5x intraday momentum (shows the 2025 failure)
cd /tmp/ss5_research && \
  /home/yashaswi-khurana/GitHub/Strategy-Street/engine/.venv/bin/python intraday_lev2.py

# single-symbol bar-by-bar vs vectorized parity
cd /tmp/ss5_research && \
  /home/yashaswi-khurana/GitHub/Strategy-Street/engine/.venv/bin/python bar_parity.py
```

The UI-testable per-symbol version is `engine/examples/momentum_trend.py`
(created as the saved strategy "Momentum Trend 60/100 (20-bar hold)"). The exact
top-3 portfolio is `research/portfolio_momentum.py`; the current UI backtests one
symbol per job, so the portfolio allocation is not exposed there. Neither is a
5% promise.
