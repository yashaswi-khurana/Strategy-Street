# Competitive edge & hybrid-strategy plan — Strategy Street

**Date:** 2026-12-12
**Scope:** Can a hybrid deterministic + probabilistic model deliver ≥10% net
monthly on NSE 15m bars, tested bar-by-bar in this repo? What should the product
build around that?
**Method:** repo teardown, public competitor/OSS verification, trader pain
research, internal debate. Evidence tags: `[FACT]` seen on a source,
`[INFERENCE]` reasoned from facts, `[GUESS]` weak signal.

---

## 1. Executive summary

Strategy Street is an Indian-equities strategy research, backtesting and
paper-trading platform with a Python SDK, four engines, a statutory Indian cost
model, and — unusually — a leakage-safe ML stack already in the tree
(`engine/ml/`: triple-barrier labels, purged walk-forward, calibration,
deflated Sharpe, PBO, model registry). The market's backtesters (LEAN,
vectorbt, freqtrade, backtrader, TradingView) are strong on speed, execution or
community, but none combines **Indian statutory costs + point-in-time execution
+ a promotion gate for ML**. That is the wedge.

Traders' loudest pain is not "I need another indicator"; it is **"my backtest
looked good and live trading did not"** (overfitting, cost/slippage blindness,
data leakage). The repo already owns most of the antidote; it is buried.

**The 10%/month claim fails the debate and the experiment.** The hybrid was
built and run bar-by-bar: out-of-sample AUC was **0.495 on 15m** and **0.509 on
1h/2y**; every probability decile was negative after costs, and the gate
"improved" results mainly by trading less. The honest deterministic edge remains
~1–2%/month. The hybrid is worth keeping only as a **validation/promotion gate**
(a product feature), not as a return engine. Full results:
`research/hybrid/RESULTS.md`.

**Top three moves**
1. Ship a one-click **Hybrid Gate**: deterministic strategy + calibrated
   probability filter, trained with purged walk-forward, promoted only if DSR /
   PBO / ECE pass. (`BUILD AFTER VALIDATION` for the 10% claim; the gate itself
   is `BUILD NOW`.)
2. Surface **net-of-cost reality** (statutory charges, slippage sensitivity,
   capacity) on every backtest.
3. Make **"promotable"** a first-class state: no strategy goes to paper unless it
   passes the gate.

---

## 2. Product understanding brief

**One sentence.** Strategy Street lets an Indian retail/quant user write a
Python strategy over NSE OHLCV, backtest it bar-by-bar with realistic Indian
costs, and paper-trade it — with an ML layer that can gate or size the signal.

**User / buyer / job.** Retail algo traders and small quant teams in India who
want to validate an idea on NSE data before risking money; job-to-be-done:
"tell me honestly whether this strategy works after costs, and let me run it
without rebuilding infrastructure."

**What exists (paths)**

| Area | Status | Evidence |
|---|---|---|
| Strategy SDK (`BaseStrategy`, `Signal`, validator, causal event hook) | Working | `engine/sdk/`, `engine/docs/sdk.md` |
| Engines: vectorized, event-driven, backtrader, zipline | Working, optional extras | `engine/backtest/engines.py` |
| Indian statutory costs + slippage + participation cap | Working | `engine/costs/`, `config.yaml` |
| Next-open execution, signal lag, equity/drawdown/trade metrics | Working | `engine/backtest/execution.py`, `engine/metrics/` |
| Portfolio mode (shared cash, max positions, leverage field) | Working, leverage not exposed via API | `engine/backtest/portfolio.py`, `api/internal/backtest/portfolio.go` |
| ML dataset/features/labels/splits/calibration/gates | Working, under-used | `engine/ml/` |
| Confidence provider + confidence-scaled sizing | Working | `engine/backtest/confidence.py`, `SizingRule.CONFIDENCE_SCALED` |
| RL policy + hybrid strategy/RL blend | Working, experimental | `engine/rl/`, `engine/backtest/hybrid.py` |
| Paper deployments / ledger / orders | Working | `db/migrations/`, `api/internal/store/paper*` |
| Web Strategy Studio, backtests, docs feature | Working, recently changed | `web/src/app/features/` |
| NSE data in TimescaleDB (1m + CAGGs) | Working; most symbols ~20 days, 3 full-year synthetic | `db/migrations/`, `cmd/seed-demo` |

**Stack.** Python 3.12 engine (pandas/numpy/sklearn/lightgbm/pandas-ta), Go API
(pgx/TimescaleDB/Redis), Angular web, Docker Compose. Strengths: real cost model,
point-in-time engine, ML gates. Constraints: most DB symbols have short history;
leverage is modelled but not surfaced; no options/fundamentals/order-flow data.

**Maturity.** MVP/beta: strong engine internals, but demo data is partly
synthetic and the ML layer is not a user-facing workflow.

**Unique assets.** (a) Indian statutory cost engine, (b) exchange-calendar-aware
event engine, (c) leakage-safe ML + promotion gates, (d) NSE market data.
No competitor below has all four for India.

**Assumptions.** Indian retail NSE is the target; no regulatory advice is being
given; 10%/month is a research target, not a product promise.

---

## 3. Competitive landscape and why these were chosen

| Ring | Player | Why chosen | Depth |
|---|---|---|---|
| Direct | QuantConnect / LEAN | The reference open-source multi-asset backtester + cloud | Deep |
| Direct | vectorbt | The fast research-backtester many quants use | Deep |
| Indirect | freqtrade | Best-in-class open-source live/paper workflow (crypto) | Deep |
| Indirect | backtrader | Common Python event-driven baseline | Deep |
| Indirect | TradingView / Pine | Where most retail traders actually backtest | Light |
| Substitute | Excel + broker terminal | The real default for Indian retail | Light |
| OSS/emerging | Zipline(-reloaded), NautilusTrader | Engine architectures to learn from | Light |

Dropped: MetaTrader (FX-centric), Composer (US-only), proprietary broker
backtesters (not publicly verifiable at the depth needed).

### 3.1 Teardown cards

**QuantConnect / LEAN** — `[FACT]` repo `QuantConnect/Lean`, Apache-2.0, active
(last push 2026-12-11), 373 open issues. Core: C# engine, multi-asset, data
subscriptions, cloud IDE, brokerage connections. *Why:* own the full path from
research to live; open core drives adoption. *How:* cloud UX + OSS engine +
data marketplace. *Weakness:* complexity for a retail user; Indian statutory
costs are not a first-class model (`[INFERENCE]` from generic fee model);
hosted lock-in. *What to copy:* promotion/live parity, data abstraction.
*What not to copy:* C# engine, multi-asset scope.

**vectorbt** — `[FACT]` repo `polakowo/vectorbt`, license **NOASSERTION/Other**
(not a clean OSI license on the repo page), active (2026-11-28), 139 open
issues. Core: vectorized pandas/numpy backtesting, huge parameter sweeps.
*Why:* speed is the product; Pro edition monetizes. *How:* notebooks + docs +
Pro upsell. *Weakness:* license uncertainty for embedding; research-only, no
paper/live; easy to overfit with massive sweeps (`[INFERENCE]`). *Adopt:* ideas
for vectorized sweeps; *reject* embedding.

**freqtrade** — `[FACT]` repo `freqtrade/freqtrade`, GPL-3.0, active
(2026-12-10), 25 open issues. Core: crypto trading bot, backtest/hyperopt/
dry-run/live, Telegram control. *Why:* complete operator workflow. *How:*
community + docs + exchanges. *Weakness:* crypto-only; GPL-3.0 prevents
closed-source embedding. *Copy:* dry-run → live progression, operator UX.
*Do not embed.*

**backtrader** — `[FACT]` repo `mementum/backtrader`, GPL-3.0, last push
2024-08-19 (stale ~2 years), 64 open issues. Core: event-driven Python
backtester, broker simulation. *Why:* simple and flexible. *Weakness:*
maintenance risk, slow, GPL. *Do not embed;* it is already an optional engine in
this repo for parity checks.

**TradingView / Pine** — `[INFERENCE]` from public product knowledge, not
verified here: huge community, easiest authoring, but limited execution realism
and no Indian statutory cost model. The threat is distribution, not engine
quality. *Copy:* time-to-first-chart.

**Excel + broker terminal** — `[INFERENCE]` the default substitute; zero cost,
high error rate, no reproducibility. The product's job is to beat this on trust,
not features.

### 3.2 Comparison matrix

| Capability | Strategy Street | LEAN | vectorbt | freqtrade | backtrader | TradingView |
|---|---|---|---|---|---|---|
| NSE/Indian statutory costs | **Yes** `[FACT]` | Generic `[INFERENCE]` | Manual | No | Manual | No `[INFERENCE]` |
| Point-in-time bar-by-bar | Yes | Yes | No (vectorized) | Yes | Yes | Limited |
| Paper/live workflow | Yes | Yes | No | Yes | Broker add-ons | Alerts/broker |
| Leakage-safe ML gates | **Yes** `[FACT]` | No `[INFERENCE]` | No | No | No | No |
| Strategy/RL hybrid blend | Yes (experimental) | No | No | No | No | No |
| License to embed | Proprietary repo | Apache-2.0 | NOASSERTION | GPL-3.0 | GPL-3.0 | SaaS |
| Indian data included | Yes (TimescaleDB) | Marketplace | BYO | Crypto | BYO | Yes (charting) |

---

## 4. Voice of customer (public sources)

Patterns below are supported by the cited sources; prevalence is `[INFERENCE]`
because public complaint volume is not a census.

**P1 — "Backtest looked great, live lost money" (overfitting).**
`[FACT]` A Quantopian staff comment on Hacker News: backtest overfitting is a
problem, it is easy to make a backtest look good by tweaking, and the backtest
should be a sanity check that survives market impact (HN item 14362993,
2017-05-17). `[FACT]` Quantopian's public lecture "The Dangers of Overfitting"
is referenced in the same thread. `[INFERENCE]` This is the dominant trust
barrier for retail algo platforms.

**P2 — Costs, slippage and borrow are under-modelled.**
`[FACT]` Zipline/Quantopian's public comment: commissions and price impact are
pluggable, but borrowing costs/availability were not modelled and live-vs-
backtest comparisons did not yet exist (HN item 5437711, 2016). `[INFERENCE]`
The same gap persists in most retail tools; Indian statutory charges (STT,
stamp, GST, exchange, SEBI) make it worse if ignored.

**P3 — Data quality and survivorship.**
`[INFERENCE]` The repo itself carries `data_quality_issues`,
`corporate_actions`, `adjustment_factors`, and gap views — evidence the team
knows raw vendor data is dirty. Public vendor pages were not deep-read here, so
this is inferred, not a cited pattern.

**P4 — ML is hard to do without leakage.**
`[INFERENCE]` Purged/embargoed walk-forward and deflated Sharpe exist in
`engine/ml/` precisely because naive time-series CV leaks. Retail users will not
build this themselves; a platform that does it for them removes a large pain.

**What to keep (praise).** `[INFERENCE]` Users value: fast feedback, realistic
fills, a clear "is this real?" verdict, and a path to paper trading. These are
table stakes.

---

## 5. Problem scoring and small solutions

Leverage = `(Severity + Frequency + Willingness + Neglect) × Fit / EffortCost`,
each 1–5, EffortCost 1 (tiny) … 5 (huge). Higher is better.

| # | Problem | Sev | Freq | Will | Neglect | Fit | EffortCost | Leverage |
|---|---|---:|---:|---:|---:|---:|---:|---:|
| P1 | Backtest-to-live gap / overfitting | 5 | 4 | 4 | 3 | 5 | 2 | **40.0** |
| P2 | Cost/fill realism | 5 | 4 | 4 | 2 | 5 | 1 | **75.0** |
| P3 | ML without leakage | 4 | 3 | 4 | 4 | 5 | 3 | **28.3** |
| P4 | Authoring complexity | 3 | 4 | 3 | 3 | 3 | 3 | 13.0 |
| P5 | Data quality/survivorship | 4 | 3 | 3 | 2 | 4 | 3 | 16.0 |

### Small solutions

**S1 — Hybrid Gate (P1+P3).** After a deterministic backtest, train a
calibrated LightGBM on cost-aware triple-barrier labels using purged
walk-forward; show OOS probability, DSR, PBO, ECE, and a "promotable" badge.
Trade only signals above a probability threshold. *Smallest shippable:*
research CLI + confidence provider in the engine + one UI panel. *Kill
criterion:* OOS net monthly < 1% or PBO > 0.5 or DSR < 0.95 → do not promote;
keep the deterministic strategy.

**S2 — Reality Check (P2).** Every backtest shows gross vs net, charges as % of
gross, slippage sensitivity (0/1/2 ticks), and a capacity estimate from the
participation cap. *Smallest:* one summary endpoint + UI card. *Kill:* none —
this is table stakes.

**S3 — Leakage lint (P3).** The AST validator already forbids lookahead and
unsafe calls; add a report line "causal check passed / N features purged". *No
new model.*

**S4 — Paper-first promotion (P1).** A strategy must run 2 weeks paper with
live-vs-backtest drift < threshold before "live" is enabled.

Deliberately left out: social copy-trading, options/fundamentals data,
auto-execution to brokers, mobile app.

---

## 6. Open-source leverage

Verified on the real repo pages on 2026-12-12 (GitHub API via browser):

| Candidate | What it gives us | License | Health | Integration point | Verdict |
|---|---|---|---|---|---|
| **LightGBM** | calibrated probability model for the gate | **MIT** | active, pushed 2026-12-12 | already in `engine/ml/model.py` | **Adopt** (installed) |
| **scikit-learn** | logistic baseline, calibration utilities | **BSD-3-Clause** | active, pushed 2026-12-11 | `engine/ml/model.py` | **Adopt** (installed) |
| **QuantConnect LEAN** | execution/portfolio architecture patterns, live-parity ideas | Apache-2.0 | active, 2026-12-11 | reference only (C#) | **Watch / borrow patterns** |
| **vectorbt** | vectorized sweep ideas | NOASSERTION / Other | active, 2026-11-28 | none | **Reject embedding** (license unclear) |
| **freqtrade** | dry-run→live operator workflow | GPL-3.0 | active, 2026-12-10 | reference only | **Reject embedding** (copyleft) |
| **backtrader** | event-engine parity checks | GPL-3.0 | stale, 2024-08-19 | already an optional engine | **Keep as optional**; no new use |
| **pandas-ta** | indicators | MIT | installed | sandbox allowlist | **Adopt with care** (not in `pyproject` per `engine/docs/sdk.md`) |

**Do not adopt:** vectorbt (license), freqtrade/backtrader code (GPL), any
new heavy ML framework — LightGBM + sklearn are already present and sufficient.
**Give back (optional):** publish the purged-walk-forward + DSR/PBO gate as a
small MIT utility; it builds trust with the quant community and costs little.

---

## 7. Differentiation: Match / Beat / Skip / Own

**Match (table stakes):** Python strategy API, fast backtests, equity curve and
trade log, paper trading, basic indicators.

**Beat:** Indian net-of-cost realism; a one-click ML gate with leakage controls;
honest promotion verdicts (promotable / not); bar-by-bar parity between
backtest and paper.

**Skip:** multi-asset coverage, options chains, social copy-trading, broker
marketplace, mobile app, Pine-compatible scripting.

**Own:** "The Indian backtest that refuses to lie to you" — statutory costs +
point-in-time execution + a statistical gate that blocks overfit strategies.

**Positioning.** For Indian retail algo traders who cannot tell whether a
backtest is real, Strategy Street is a research-to-paper platform that shows the
net-of-cost, out-of-sample truth and blocks overfit strategies — unlike generic
backtesters, it models Indian charges and promotes only strategies that survive
purged walk-forward, PBO and deflated-Sharpe gates.

**Why switch.** Import a strategy, see net-of-cost OOS results and a promotion
verdict in minutes; switching cost is low (Python file in, CSV/API data in).

**What a big competitor cannot copy quickly.** The Indian cost/calendar model
plus the existing gate stack plus local data — a global platform would have to
build India-specific plumbing and a trust posture that conflicts with
"more features" positioning.

---

## 8. Debate outcome (full record in `debate-log.md`)

| Idea | Verdict | Confidence | Decisive reason |
|---|---|---|---|
| Hybrid deterministic + calibrated ML gate | **KILL the 10% claim; PARK the gate as a product feature** | high | Experiment: OOS AUC 0.495/0.509; all deciles negative after costs; gate only cuts exposure |
| Deterministic trend core (current `final_strategy.py`) | **BUILD NOW** | high | Only family with positive OOS results across 3m/12m tests |
| Confidence-scaled sizing | **BUILD NOW** (part of gate) | medium | Uses existing `CONFIDENCE_SCALED`; no new infra |
| Cost-aware labels + purge/DSR/PBO | **BUILD NOW** | high | Already implemented; surface it |
| Cross-sectional momentum portfolio | **PARK** | medium | ~+1.7%/mo gross; not expressible in the single-stock engine yet |
| Illiquid 15m reversion at ₹5k | **KILL** | high | Loses after 0.25% slippage (−4.75%/mo) |
| Leverage/options overlay for 10% | **KILL (as a product promise)** | high | Ruin risk; not backtestable; not exposed |
| RL policy blend as the primary edge | **PARK** | low | Sample-hungry; existing tabular policy is exploratory |
| News/sentiment or order-flow features | **PARK** | low | No data in repo; unverifiable here |
| Auto-execution to brokers | **SKIP** | high | Regulatory/ops burden, not the wedge |

The 10%/month claim is **not promoted**. The hybrid is promoted only as a
validation experiment with a hard kill: if OOS net monthly < 1% over the test
window, the claim dies and only the deterministic core ships.

---

## 9. Repo-mapped initiatives (Now / Next / Later)

**Now (0–2 weeks)**
1. `research/hybrid/` — offline pipeline: deterministic base signals →
   `ml.build_dataset` (cost-aware triple barriers) → `ml.train_model` (purged
   walk-forward, calibration) → OOS probabilities. Files touched:
   `engine/ml/dataset.py`, `engine/ml/model.py`, `engine/ml/splits.py`.
2. `engine/backtest/confidence.py` — `SeriesConfidenceProvider` already exists;
   add a loader for OOS probability parquet per symbol.
3. **Experiment run (2026-12-12):** 15m/80 symbols and 1h/100 symbols/2y,
   purged walk-forward, calibrated LightGBM. OOS AUC 0.495 (15m) and 0.509
   (1h); deterministic OOS mean −2.73% (1 month) and −9.52% (14 months); the
   gated arm was ~0% only because it stopped trading. **10% claim killed.**
   Details: `research/hybrid/RESULTS.md`; code: `research/hybrid/`.

**Next (2–8 weeks)**
4. API endpoint `POST /backtests/{id}/hybrid` to train and score in the worker
   (reuse `engine/ml`, `worker/executor.py`); store the OOS probability series
   as an artifact.
5. Web: a "Reality Check" card (gross/net/charges/slippage sensitivity) and a
   "Promotion gate" panel (DSR/PBO/ECE, pass/fail).
6. Paper-first promotion gate: block live until 2 weeks paper drift is within
   tolerance.

**Later**
7. Cross-sectional portfolio mode with ranking (parked idea) if the single-stock
   hybrid proves stable.
8. Publish the gate as an MIT utility (community trust).

---

## 10. Risks, unknowns, validation

**Risks.** Regime dependence (November 2026 carried results); short real 15m
history (60 days); selection bias in the 247-name liquid set; ML overfit even
with purging if the hypothesis space is too large; data differences between
Yahoo and the platform DB; no live execution data.

**Cheap experiments.**
1. **OOS gate experiment (done 2026-12-12):** 4-fold purged walk-forward on
   15m and 1h data. Result: AUC 0.495/0.509, all deciles negative after costs;
   the gate fails. The 10% claim is killed; the gate stays only as a product
   validation feature. See `research/hybrid/RESULTS.md`.
2. **Paper drift:** run 2 weeks on paper and compare realized vs backtest fills.
3. **Cost sensitivity:** re-run at 0/1/2 ticks and delivery costs; pass if net
   stays positive.

**Interview questions (for real users).** What made you stop trusting a
backtest? How do you currently account for brokerage/STT/slippage? What would
make you paper-trade before going live? Which number do you look at first? What
would you pay to avoid one blown account?

---

## 11. Success metrics

| Initiative | Metric | Target |
|---|---|---|
| Hybrid gate | OOS net monthly (after costs) | ≥ 1%/month (10% is the stretch, not the promise) |
| Hybrid gate | PBO / DSR / ECE | PBO ≤ 0.5, DSR ≥ 0.95, ECE ≤ 0.10 |
| Reality check | Backtests with cost breakdown | 100% |
| Promotion gate | Strategies blocked before live | ≥ 1 per user per quarter with a clear reason |
| Paper parity | Live-vs-backtest fill drift | < 1 tick median |
| Product | Time to first net-of-cost backtest | < 10 minutes |

---

## 12. Evidence ledger

| ID | Evidence | Source | Type | Tag | Strength |
|---|---|---|---|---|---|
| E1 | Quantopian staff: backtest overfitting is easy; backtest is a sanity check vs live | `https://news.ycombinator.com/item?id=14362993` | forum comment | FACT | 2 |
| E2 | Quantopian "Dangers of Overfitting" lecture referenced | same thread | course | FACT | 1 |
| E3 | Zipline/Quantopian: costs/slippage pluggable; borrow costs and live-vs-backtest comparisons missing (2016) | `https://news.ycombinator.com/item?id=5437711` | forum comment | FACT | 2 |
| E4 | LEAN is Apache-2.0, active 2026-12-11 | `https://api.github.com/repos/QuantConnect/Lean` | repo metadata | FACT | 3 |
| E5 | LightGBM is MIT, active 2026-12-12 | `https://api.github.com/repos/microsoft/LightGBM` | repo metadata | FACT | 3 |
| E6 | scikit-learn is BSD-3-Clause, active 2026-12-11 | `https://api.github.com/repos/scikit-learn/scikit-learn` | repo metadata | FACT | 3 |
| E7 | freqtrade is GPL-3.0, active 2026-12-10 | `https://api.github.com/repos/freqtrade/freqtrade` | repo metadata | FACT | 3 |
| E8 | vectorbt license is NOASSERTION/Other, active 2026-11-28 | `https://api.github.com/repos/polakowo/vectorbt` | repo metadata | FACT | 3 |
| E9 | backtrader is GPL-3.0, last push 2024-08-19 | `https://api.github.com/repos/mementum/backtrader` | repo metadata | FACT | 3 |
| E10 | Repo has leakage-safe ML, gates, confidence provider | `engine/ml/`, `engine/backtest/confidence.py` | code | FACT | 3 |
| E11 | Prior repo tests: deterministic edge ~1–2%/month; 10% fails | `research/strategy_log.md` | backtest | FACT | 3 |

**Confidence note.** Competitor/OOS facts are strong (E4–E11). Customer-pain
prevalence is inferred from a small number of public sources, not measured.
Whether the hybrid clears 1%/month OOS is unknown until the experiment in
section 9 runs; that is the point of the kill criterion.
