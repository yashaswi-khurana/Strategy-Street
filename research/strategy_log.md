# Strategy research log — 15m NSE strategy

**Date:** 2026-12-12
**Goal:** improve the supplied EMA 9/12 + fixed +2%/-1% strategy and test for
10%+ average monthly return with bar-by-bar execution on 15-minute bars.
**Platform:** Strategy Street (`engine/`, same `ExecutionSimulator` used by the
web app).

---

## 0. Bottom line (read this first)

The base strategy is mathematically expected to lose after costs, and it does:
**-0.93% per symbol-month pooled, -3.67% mean over ~3 months** across 247 liquid
NSE names.

The best robust replacement found here makes **+1.05% per symbol-month pooled
(+4.11% mean over ~3 months)**, with a **9.2% median max drawdown**. In the one
strong month in the sample (Nov 2026) it returns **+5.32% mean / +4.33% median**,
and **27% of symbols return >= 10% that month**. It does **not** average 10% per
month across a full cycle, and no honest 15m, long-only, 1x strategy tested here
does. A 12-month real-data check (1h and daily bars, section 5.1) confirms it:
**+0.12% to +0.40% per month**, not 10%.

That is not a tuning failure; it is an arithmetic result. 10%/month compounded
is 214%/year. On a universe with ~36% annualised volatility that requires a
Sharpe ratio of about **5.9**. The delivered strategy's Sharpe is about **1.2**.
The gap is larger than any parameter change can close. Section 7 works through
the numbers, and section 8 lists what would actually be required (leverage,
concentration, F&O, or a data edge that OHLCV does not contain) and the risks.

Everything below is reproducible with the config in section 10; the exploratory
harness itself was scratch code.

---

## 1. Data inventory

| Source | Coverage | Use |
|---|---|---|
| `candles_1m` / CAGGs in TimescaleDB (localhost:5433) | 2,785 NSE symbols, ~20 sessions (2026-11-02..11-27) | platform-realistic check |
| Same DB, RELIANCE / TCS / NIFTYBEES | 1 full year of **synthetic** bars from `cmd/seed-demo` (`generateDeterministicBars`, regime random walk) | demo-data sanity only |
| Yahoo Finance 15m, 60 days | **247 most liquid NSE names**, 2026-09-15..2026-12-11, 364,947 bars | main out-of-sample test bed |

The demo year for the three symbols is synthetic (`seed-demo/main.go`), so it
cannot validate an edge. The 20-day DB slice is real but too short for a
200/400-bar filter to warm up and for a monthly average. The 60-day Yahoo set is
the honest test bed: real, liquid, 247 names, ~3 months, enough bars.

Caveats: Yahoo bars are unadjusted (splits are rare in 60 days), selected by
November turnover (mild survivorship/liquidity bias), and 247 liquid names.
Illiquid names behave differently — see section 4.

### Market context (equal-weight, per-symbol monthly, %)

| Month | Mean | Median | Std |
|---|---:|---:|---:|
| 2026-09 (half) | -3.18 | -3.71 | 6.40 |
| 2026-10 | -2.48 | -2.81 | 11.45 |
| 2026-11 | +9.57 | +9.11 | 12.00 |
| 2026-12 (half) | +0.40 | -0.11 | 6.01 |

November was an exceptional melt-up. Any long-only strategy will look best
there; that is why the strategy must be judged across all four months.

---

## 2. How the platform executes (what the backtest really does)

`engine/backtest/execution.py` + `vectorized.py` / `event_driven.py`:

1. Strategy emits `signal` on bar `i` using data up to `i` only.
2. `signal_lag_bars = 1` (default): the fill is at **bar i+1 open**, not at the
   signal bar's close.
3. Position size: `FIXED_CAPITAL`, `floor(equity / fill_price)`. No leverage.
4. Costs: Indian statutory schedule (`costs/config.yaml`, intraday segment):
   brokerage 0.03% capped ₹20/side, STT 0.025% on sell, exchange 0.00297%,
   SEBI ₹10/crore, stamp 0.003% on buy, GST 18%.
5. Slippage: the base config is `fixed_ticks(0)`; these tests use
   `fixed_ticks(1)` (₹0.05), still optimistic for mid-caps.
6. Positions can hold overnight in the single-stock engine; portfolio
   `intraday` mode squares off at session end.

Measured round-trip cost on ₹100,000: **₹82.21 = 0.082%** (18% of a 0.45%
move). At 24 round trips/month that is **~2% of capital per month** in costs
before any P&L. This single number kills most 15m ideas.

**Parity check:** `generate_signals` (vectorized) and `on_bar` (bar-by-bar)
produced identical final equity, trade count and drawdown on HDFCBANK
(₹118,842.45, 6 trades, 3.81% DD) for the final strategy; the deterministic
self-check in `research/self_check.py` asserts the same result.

**Bug in the supplied code:** it implements TP/SL only in `on_bar`. The default
backtest path calls `generate_signals`, which contains only the EMA cross — so
the backtest, paper and live runs were testing two different strategies. The
final file implements the same rules in both methods.

---

## 3. Audit of the base strategy (why it loses)

Rules: BUY when EMA9 > EMA12; SELL on fixed +2% take-profit, -1% stop, or EMA
cross-down; entry price fixed at signal close.

* Gross reward:risk = 2:1 → breakeven win rate = 1/(1+2) = **33.3%**.
* Costs reduce the effective ratio to about 1.9:1 → breakeven ~**34.5%**.
* Measured win rate: **31.0% median**, 32.7% on HDFCBANK.
* On HDFCBANK: 55 trades, gross +₹12,860, **charges ₹4,522 (35% of gross)**,
  net +₹8,338 — positive on this one name, negative across the universe.
* Across 247 names: mean total **-3.67%**, median **-4.00%**, only **34.4%**
  profitable, 71.8 trades, 12.7% median max drawdown.

The failure is structural: a fast 9/12 cross whipsaws, so the 2:1 bracket sees
too many -1% stops before the +2% target. With a 31% hit rate and costs, the
expectancy is negative. Faster or slower EMA pairs were swept (5/20, 9/21,
9/50, 20/50): none survived costs robustly.

On the synthetic full-year demo files the same base strategy returns -2.47%,
-2.41% and -1.03% per month on TCS, RELIANCE and NIFTYBEES respectively.

---

## 4. What the data actually contains (edge studies)

All returns below are gross, before costs, unless stated.

### 4.1 Short-horizon reversion is a liquidity artifact

| Universe | 15m return autocorr (lag 1) |
|---|---:|
| 2,785-symbol DB slice (includes illiquid) | **-0.186** |
| 247 liquid Yahoo names | **-0.011** |

After a -2σ 15m bar, the **executable** next-open-to-4-bars return was:

| Universe | Return |
|---|---:|
| All DB names | +0.373% |
| Top-quartile liquidity | +0.069% |
| Top-decile liquidity | +0.063% |

The reversion is real only where spreads and stale prints are wide; it is below
the ~0.082% cost floor in tradable names. A mean-reversion strategy is therefore
not viable on liquid NSE stocks at 15m.

### 4.2 Opening-range breakout (ORB)

First 30 minutes high/low, buy the first close above the range, stop at the
range low, exit at 15:15. 5,493 trades: mean **+0.105%**, win 49.4%, std 1.51%.
After 0.08–0.15% round-trip cost the expectancy is zero/negative.

### 4.3 Gaps and intraday timing

* Gap down < -1.5%: rest-of-day +0.166% (win 52.4%), but entry is at the next
  open and costs erase most of it; gap down < -3% continues down (-0.55%).
* First 15m move continues weakly: first bar > +1% → rest of day +0.136%;
  first bar < -1% → rest of day -0.122%. Too small to trade after costs.
* Time of day (mean 15m return): 09:15 +0.066%, 09:45 +0.047%, midday negative,
  15:15 +0.043%. Costs eat the daily sum.

### 4.4 Machine-learning ceiling

A gradient-boosted model on 11 own-price/volume features (r1, r2, r5, r10,
volatility, distance from EMA10/20, distance from 10-day high, volume ratio,
gap, day of week), trained on Sep 29–Oct 31 and tested on Nov 1–Dec 11:

* Out-of-sample Spearman IC: **+0.02**
* Top-decile predicted next-day open-to-open return: **+0.163%** (win 52.4%)
* After ~0.1% round-trip cost: **~+0.04%/day ≈ +0.8%/month**

This is the predictability ceiling of this feature set. It is nowhere near the
0.5%/trade needed for 10%/month at one trade/day.

---

## 5. Strategy iterations and results

Test harness: platform `run_engine("default", ...)`, 15m, ₹100,000,
`FIXED_CAPITAL`, `fixed_ticks(1)`, 247 liquid names, Sep 15–Dec 11 2026.
"Pooled monthly" = mean of all symbol-months.

| Strategy | Mean total | Median total | % profitable | Trades | Median DD | Pooled monthly | Nov mean | Symbol-months >= 10% |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Base EMA 9/12 + TP/SL | -3.67% | -4.00% | 34.4% | 71.8 | 12.7% | -0.93% | +2.21% | 5.3% |
| N-bar breakout + ATR trail | +1.28% | +0.62% | 53.8% | 13.6 | 6.3% | +0.34% | +2.51% | 3.5% |
| Dip-buy at EMA20 in uptrend | +0.04% | 0.00% | 49.4% | 9.5 | 4.3% | +0.01% | +0.06% | 0.6% |
| EMA50>EMA100 regime long | +1.60% | +1.20% | 55.5% | 24.1 | 8.3% | +0.43% | +4.07% | 6.2% |
| Absolute 20d momentum leader | -0.23% | — | — | — | — | — | -0.27% | — |
| **SMA 400 timing (final)** | **+4.11%** | **+1.97%** | **57.9%** | **11.4** | **9.2%** | **+1.05%** | **+5.32%** | **9.2%** |
| EMA 400 timing (same rule) | +4.43% | +2.28% | 58.7% | 12.9 | 9.7% | +1.12% | +5.43% | 10.2% |
| EMA 300 timing | +3.36% | +1.53% | 55.5% | 16.7 | 10.0% | +0.86% | +5.25% | 9.1% |
| Fast EMA entry gated by EMA400 | +0.69% | — | — | — | — | — | +2.83% | — |
| Long/short EMA400 (simple simulator) | — | — | — | — | — | -0.83% | +0.59% | — |

Monthly cross-section of the final strategy (%):

| Month | Mean | Median | % positive | % >= 10% |
|---|---:|---:|---:|---:|
| 2026-09 (half) | 0.00 | 0.00 | 0.0 | 0.0 |
| 2026-10 | -1.03 | -1.33 | 24.3 | 4.9 |
| 2026-11 | +5.32 | +4.33 | 63.2 | 27.1 |
| 2026-12 (half) | -0.16 | -0.48 | 34.8 | 4.5 |

September is zero because the 400-bar SMA needs ~16 sessions to warm up; the
test window starts Sep 15. On a full year of data this is not an issue.

Why the final strategy wins relative to the others: it trades **6.3x less** than
the base (11.4 vs 71.8 round trips), so the cost drag falls from ~5.9% to ~0.9%
of capital over the period, and its exits are trend-driven rather than a fixed
bracket. It still participates in the up-regime.

### 5.1 Twelve-month check (the honest long-horizon test)

Yahoo does not serve 15m bars older than 60 days, and the platform DB has a real
year only for the three **synthetic** demo symbols. So the 12-month test was run
on the two real datasets that do cover a year, with the rule's lookback scaled to
the same ~16-session horizon:

* **1-hour bars, 2 years available**, `SMA100` (= 400 x 15m hours), 227 names,
  last 12 months Dec-2025..Dec-2026, **delivery costs**.
* **Daily bars, 2 years**, `SMA20`, 225 names, same window, delivery costs.

| Test | Per-symbol avg month | Median | 12m compounded | Months >= +10% | Best month | Worst month |
|---|---:|---:|---:|---:|---:|---:|
| 1h, SMA100, delivery | **+0.12%** | -0.11% | +0.10% | 8.7% | Apr +7.89% | Mar -4.64% |
| Daily, SMA20, delivery | **+0.40%** | +0.33% | +0.37% | 10.1% | Apr +7.86% | Mar -4.01% |
| 15m, SMA400, intraday (3m only) | +1.05% | +0.00% | — | 9.2% | Nov +5.32% | Oct -1.03% |

Monthly means over the year (daily, SMA20):
`-1.48, -0.04, -4.01, +7.86, +0.08, +0.30, +0.66, +1.49, -2.94, -1.25, +4.37, +0.10`.

The year average is essentially **flat to +0.4%/month**, not 10%. The two strong
months (April and November) are what a cherry-picked backtest would show; the
other ten give it back. This is the strongest evidence against the 10% target.
The 15m result (+1.05%/month) is better partly because it uses the cheaper
intraday cost schedule and a shorter, stronger sample; with delivery costs and a
full year it converges toward zero.

### 5.2 Small-account test (₹5,000, ₹500/month withdrawal)

The ₹5,000 / ₹500-per-month ask was tested two ways.

**Illiquid dip-reversion at ₹5,000.** The one edge that looked real in small
caps was 15m dip reversion. On the 1,069 DB symbols priced ₹15–₹1,500 with
₹5 lakh/bar median turnover, ₹5,000 capital and **0.25% slippage each way**:

| Metric | Result |
|---|---:|
| Mean 20-day return | **-4.09%** |
| Monthly equivalent | **-4.75%** |
| Positive symbols | 4.5% |
| Median win rate | 18.2% |
| Symbols reaching +10%/month | 0.0% |

The gross reversion edge (~+0.37% over 4 bars) is smaller than the bid-ask
spread plus statutory costs. It only exists at zero/near-zero slippage, i.e. it
is a quote artefact, not a tradable edge.

**Withdrawal simulation.** Using the best honest single-stock monthly return
series from section 5.1 (daily SMA20, average +0.40%/month), starting at
₹5,000 and withdrawing ₹500 at each month-end:

| Withdrawal mode | Final capital | Total withdrawn | Total value |
|---|---:|---:|---:|
| None | ₹5,235 | ₹0 | ₹5,235 |
| ₹500/month fixed | **₹0** (wiped out by month 11) | ₹5,031 | ₹5,031 |
| 10% of balance/month | ₹1,331 | ₹3,749 | ₹5,080 |
| ₹500 only from that month's profit | ₹4,530 | ₹694 | ₹5,224 |

A strategy that makes +0.4%/month cannot fund a 10%/month withdrawal. The
withdrawal, not the strategy, is what produces the 10% "return" — and it
liquidates the account. Withdrawing only profits yields about ₹58/month on
₹5,000, not ₹500.

### 5.3 Cross-sectional portfolio over the year

Equal-weight decile portfolios rebalanced monthly on the 225-name daily set,
last 12 months (gross, before costs):

| Portfolio | Avg month |
|---|---:|
| Market (all names) | +1.35% |
| Buy last month's losers (reversal) | **+1.98%** |
| Buy last month's winners (momentum) | +1.69% |
| Winners minus losers | -0.29% |

Weekly rebalancing: reversal +0.34%/week (~19%/yr gross), momentum +0.59%/week
(~35%/yr gross) before 0.1–0.2% per rebalance, which consumes most of it.
Diversification lowers variance; it does not raise the average from ~2% to 10%.

---

## 6. The final strategy (why it works, in plain math)

Rule: long while `close > SMA400(15m)`, flat below; a 10×ATR(14) stop guards
against crashes. Entry at the next open, exit at the next open.

Expected value per bar, approximately:

```
E[r] = exposure * market_drift - turnover * cost_per_turn
```

* **Exposure** is high in up-regimes and low in down-regimes. In November the
  strategy was long ~65% of symbol-days; in October ~25%.
* **Market drift**: November median stock +9.11%; the strategy captured +4.33%
  median (about 48% of the move, the rest is warm-up, timing and costs).
* **October defense**: median stock -2.81%; strategy -1.33%, so it lost less
  than half the market move. This defense, not prediction, is the edge.
* **Turnover**: ~4 round trips/month × 0.082% ≈ 0.33%/month cost, versus ~2%
  for the base.

That is a **regime-beta harvest**, not alpha. It cannot create 10%/month in a
flat or falling market because it has no short leg and no cross-sectional
selection.

Trade signature on HDFCBANK: 6 trades, 2 wins (33% hit rate), average win
₹10,406 vs average loss ₹492 (payoff 21:1), expectancy ₹3,140/trade, 3.81% max
DD. Trend systems are supposed to look like this: many small stops, a few large
winners. The base strategy is the opposite (32.7% wins, 2.86:1 payoff) and pays
the cost of constant trading.

---

## 7. Why 10% per month is not achievable here (the arithmetic)

1. **Compounding requirement.** 10%/month = `1.10^12 - 1 = 213.8%/year`.
2. **Risk budget.** Median daily vol in the universe is 2.3% → annualised
   ~`2.3% * sqrt(252) = 36.5%`. Required Sharpe ≈ `2.138 / 0.365 = 5.86`.
   The final strategy's realised Sharpe is ≈ **1.14** (per-symbol monthly mean
   1.05%, std 3.20% → annualised 12.6% / 11.1%). A Sharpe near 6 is outside
   anything a long-only OHLCV strategy sustains; top multi-strategy funds run
   1–2.5.
3. **Cost hurdle.** At 24 round trips/month (the base's rate), costs alone are
   ~2%/month. To net 10%, gross must exceed 12%. With the measured ~0.1–0.2%
   gross edge per signal, that needs 60–100 signals/month *and* a 2x larger
   edge — neither exists in the data.
4. **Predictability ceiling.** Out-of-sample IC 0.02 and a top-decile next-day
   return of 0.163% (section 4.4). At one trade/day, 21 trading days, that is
   ~3.4% gross/month and ~1–2% net — which is roughly what the final strategy
   achieves.
5. **Market dependence.** The four-month equal-weight market was -3.7%, -2.8%,
   +9.1%, -0.1% median. A long-only 1x strategy cannot turn three flat/down
   months into +10% each. The only month where 10% was broadly available was
   November, and even there the *average* was 5.3%; 27% of individual symbols
   crossed 10%.

The 10% figure is reachable **on the right symbol in the right month** (27% of
symbols did it in November) but not as a robust monthly average. Reporting a
tuned backtest that shows 10% average would be curve-fitting this one melt-up
month.

---

## 8. What would be required, and the risks

| Route | What it buys | Cost/risk |
|---|---|---|
| 5–10x MIS leverage | 5–10x the +1.0%/month edge → 5–10%/month | 5–10x drawdown (≈50–100%), margin calls, gap risk; leverage is **not exposed** in the current UI/API (`mis_leverage` defaults to 1.0 and is not in `NormalizePortfolioParams`) |
| Concentrate in the top-volatility movers | November p90 was +13.4% (DB top-500, EMA50) | Selection risk: the same bucket lost -5% to -10% in October; needs skill or luck |
| Trade F&O / options | Convex payoff, defined risk, leverage | Different SDK path (equity bars only); options costs and liquidity; the engine's F&O segment exists but the strategy contract is spot OHLCV |
| Short the down-regime | Would help Sep/Oct | Tested: long/short EMA400 was **worse** (-0.83%/month); borrow/margin not modelled; `allow_short` is off by default |
| A real information edge | Order flow, news, earnings, delivery data | Not in OHLCV; needs new data and infrastructure |
| Longer holding period | Cuts costs | Already tested; the edge is regime beta, not frequency |

Practical recommendation: target **1–2%/month net with < 10–15% drawdown** from
this style, or explicitly choose a levered/concentrated variant and size it for
a 30–50% drawdown. Do not present a 10%/month backtest of this data as robust.

Leverage arithmetic, for scale: 5x on a +1.05%/month, 3.2% monthly-vol strategy
is roughly +5%/month with ~16% monthly vol and ~45% drawdown; 10x is roughly
+10%/month but ~32% monthly vol and ~90% drawdown, i.e. ruin territory. There is
no free lunch hiding in the sizing layer, and the platform caps exposure at 1x
today anyway.

---

## 9. Limitations of this study

* The main 15m window is 3 months (Sep–Dec 2026) with one exceptional up-month;
  section 5.1 adds a 12-month 1h/daily check. Neither is a full cycle, and the
  15m rule could not be tested for a year because real 15m history is not
  available beyond 60 days.
* Yahoo 15m data is unadjusted and may differ slightly from the platform DB
  (which is corporate-action adjusted). The DB's 20-day November slice is too
  short for the 400-bar filter; a 200-bar variant tested there showed the same
  regime dependence (it lost in the second half of November after the early
  rally had passed).
* Universe selected by November turnover → mild survivorship/liquidity bias.
* Slippage of one tick is optimistic for mid-caps; illiquid names would be
  worse, and the participation cap (10% of bar volume) would bind at larger
  capital.
* No market impact, no borrow costs, no margin calls.
* The 400-bar SMA needs a long history. On the platform's 20-day datasets most
  symbols will not trade; use `entry_sma=exit_sma=200, warmup_bars=210` there
  (weaker: +0.67% pooled monthly in this sample; it traded in September but
  gave back more in October).

---

## 10. Reproduction

The exploratory harness (data fetch, 247-name fan-out, parameter sweeps) was
scratch code; it is not shipped with the product. The two things worth keeping
are in `research/`:

```bash
# Contract + engine-parity self-check (deterministic synthetic frame)
cd engine && .venv/bin/python ../research/self_check.py
# -> OK bars=1500 warmup=410 trades=8 ... trades_parity=8
```

Then paste `research/final_strategy.py` into Strategy Studio and backtest it on
a symbol/timeframe with the settings below. To reproduce the headline 247-name
test manually, use any 15m OHLCV CSV with at least 500 bars and the same config:

* dataset: 15m, at least 500 bars of history (the demo RELIANCE/TCS/NIFTYBEES
  files have a full year),
* engine: default/vectorized or bar-by-bar (they agree),
* costs: intraday equity, default config, 1 tick slippage,
* capital: ₹100,000, fixed-capital sizing.

Engine config used throughout: `timeframe="15m"`,
`initial_capital=100000`, `sizing_rule=FIXED_CAPITAL`,
`slippage_model=fixed_ticks(1)`, default intraday cost config.

---

## 11. Files

* `research/final_strategy.py` — the delivered strategy (drop into Strategy
  Studio). Identical `generate_signals` and `on_bar`; parity verified; passes
  the sandbox AST validator (`sandbox.ast_validator.validate_file`).
* `research/self_check.py` — contract, warmup and engine-parity assertions.
* This log.
