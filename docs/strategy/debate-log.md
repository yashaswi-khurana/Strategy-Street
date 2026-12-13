# Debate log — hybrid deterministic + probabilistic model

**Date:** 2026-12-12
**Question:** build a hybrid model for ≥10% net monthly on NSE 15m, or not?
**Rules:** every claim cites the evidence ledger (`E#` in
`competitive-edge-2026-12-12.md`) or is marked ASSUMPTION; each shortlisted idea
gets ≥2 attack rounds; ≥30% must be killed, parked or merged.

---

## 1. Idea generation (20 raw ideas, with lens)

| # | Idea | Lens |
|---|---|---|
| 1 | Deterministic trend core + calibrated ML gate | user ask / combine |
| 2 | Deterministic-only trend gate | subtract (already shipped) |
| 3 | Confidence-scaled position sizing | business-model twist (risk) |
| 4 | Cost-aware triple-barrier labels + purged walk-forward | remove a constraint (leakage) |
| 5 | Deflated Sharpe / PBO promotion gate | trust as product |
| 6 | Cross-sectional monthly momentum/reversal portfolio | cross-industry analogy |
| 7 | Illiquid 15m dip-reversion at small capital | customer pain inversion |
| 8 | Leverage (5–10× MIS) overlay | remove a constraint (capital) |
| 9 | Options overlay for 10%/month | cross-industry analogy |
| 10 | RL policy blended with deterministic signal (repo hybrid) | OSS-enabled |
| 11 | News/sentiment feature ingestion | new data |
| 12 | Order-flow / delivery-percentage features | new data |
| 13 | Volatility-targeted sizing | risk lens |
| 14 | Regime classifier (HMM) gating entries | probabilistic |
| 15 | Meta-labeling: model decides whether to take the base signal | probabilistic |
| 16 | Multi-strategy ensemble by regime | combine |
| 17 | Walk-forward hyperparameter selection for the base rules | remove a constraint |
| 18 | Execution-cost-aware order splitting | operator lens |
| 19 | Paper-first promotion workflow | trust |
| 20 | "Reality check" report (gross/net/slippage/capacity) | subtract |

Clusters: (1,2,15) hybrid; (3,13) sizing; (4,5,17) validation; (6,7,8,9) return
engineering; (10,14,16) probabilistic ensembles; (11,12) new data; (18,19,20)
operator trust.

**Shortlist for debate (9):** 1, 2, 3, 4+5 (merged), 6, 7, 8+9 (merged), 10,
11+12 (merged). Parked without debate: 13, 14, 16, 17, 18, 19, 20 (operator/
supporting ideas; 19/20 roll into the product plan).

---

## 2. Debates

### D1 — Hybrid deterministic + calibrated ML gate (meta-labeling)

**Claim.** If we train a calibrated model on cost-aware triple-barrier labels
using purged walk-forward, and take a deterministic signal only when the model's
OOS probability ≥ threshold, then OOS net monthly rises versus the deterministic
signal alone, because the model filters low-quality entries.

**Steelman (Proposer).** The repo already has every block: features include the
base signal and its age/flip (`engine/ml/features.py`), labels are cost-aware
(`engine/ml/labels.py`), splits are purged/embargoed (`engine/ml/splits.py`),
and `train_model` calibrates and gates with DSR/PBO/MRL (`engine/ml/model.py`,
E10). Meta-labeling is the standard way to combine a rule with a classifier
(López de Prado). The deterministic core gives a prior; the model only decides
whether to act. `[FACT E10]`

**Customer Advocate.** Traders' #1 complaint is backtests that do not survive
live (E1). A gate that says "this entry is in the bottom probability decile" is
a real answer, not another indicator. It also gives a promotion verdict, which
is the product wedge.

**Skeptic (attack 1).** The model cannot create information. Prior work in this
repo found OOS IC ≈ 0.02 on 11 price/volume features and ~1–2%/month for the
best deterministic rule (E11). A gate on top of a weak signal can improve
precision but shrinks the trade count; at some threshold it is just "trade less".
The 10% target is not supported by any evidence. `[FACT E11]`

**Engineer.** Feasible: `build_dataset(base_signal=...)` → pooled frame →
`train_model` → OOS probabilities. Two real risks: (a) pooling symbols with the
same timestamps can leak cross-sectional information if the splitter is not
careful — the splitter is time-based, so it is purged correctly; (b) 15m real
history is 60 days, giving few folds; the 1h/2y set can validate the pipeline
but not the 15m claim. Runtime: minutes per symbol set.

**Business.** The gate is a differentiator only if it changes the verdict
(often "do not promote"). That is trust, not revenue; the revenue is the
platform. Fine, but do not sell 10%.

**Incumbent CEO (LEAN).** I can add a Python ML hook in a quarter, but I will
not rebuild Indian costs or a promotion gate for a niche. My users tolerate
complexity. Fast follower risk is medium, not high.

**Legal/Security.** LightGBM MIT, sklearn BSD (E5, E6). No issue. Model
artifacts must be versioned (`ml/registry.py` exists) to avoid silent drift.

**Defense (Proposer).** Conceded: the 10% claim is not supported. The claim is
only that the gate improves precision/risk versus the same deterministic
entries. Success = OOS net monthly ≥ deterministic + 0.5 pp with PBO ≤ 0.5,
not 10%.

**Attack 2 (Skeptic/Contrarian).** If the gate merely trades less, the
comparison must be per-unit-of-risk, not total return. Otherwise lower exposure
"wins" by taking less risk. Also, a model trained on 60 days may learn the
November regime; the kill criterion must include a regime held-out month.

**Pre-mortem.** 12 months later it failed because: (1) OOS precision did not
beat the base rate after costs; (2) the 60-day sample was one regime; (3) the
threshold was tuned on the same OOS folds.

**Proof step (executed 2026-12-12).** 15m/80 symbols OOS one month and 1h/100
symbols OOS 14 months, purged walk-forward, calibrated LightGBM. OOS **AUC
0.495** and **0.509**; the top probability decile was +0.089% (15m) and −0.15%
(1h) mean label return versus −0.13%/−0.33% overall; every 1h decile was
negative. The gated backtest avoided losses only by trading 0.2–1.6 times per
symbol. Full results: `research/hybrid/RESULTS.md`.

**Verdict (revised).** `KILL` the 10% claim; `PARK` the gate as a product
validation feature. Confidence high.
**Decisive reason:** the probability has no usable discrimination; a gate cannot
select winners it cannot identify. The deterministic core remains the control.

---

### D2 — Deterministic trend core only

**Claim.** Ship the SMA trend gate and skip ML; it is the only family with
positive results across 3-month and 12-month tests.

**Steelman.** Simpler, explainable, already implemented and parity-tested
(`research/final_strategy.py`, E11). Zero ML risk.

**Skeptic.** It averages ~1%/month and had a −4% month; it does not meet the
user's 10% ask either. But it is the honest baseline every hybrid must beat.

**Engineer.** Already done; no new work.

**Verdict.** `BUILD NOW` as the baseline. Confidence high. It is the control in
the hybrid experiment.

---

### D3 — Confidence-scaled sizing

**Claim.** Size positions by the calibrated probability instead of all-in.

**Steelman.** `SizingRule.CONFIDENCE_SCALED` exists (`engine/backtest/
execution.py`, E10); it improves risk-adjusted return if probabilities are
calibrated.

**Skeptic.** With one position and 1× capital, scaling down mostly reduces
return; it helps only if the probability has real discrimination.

**Engineer.** No new code; pass a confidence provider.

**Verdict.** `PARK` — sizing is irrelevant without discrimination (the experiment
found none). Confidence high after the result.

---

### D4 — Cost-aware labels + purged walk-forward + DSR/PBO gate (merged)

**Claim.** Use the repo's existing label/split/gate stack as the validation
standard for every strategy.

**Steelman.** This is the trust wedge (E1, E3, E10). It prevents the exact
failure mode customers complain about.

**Skeptic.** It is infrastructure, not a strategy; it does not produce 10%.

**Engineer.** Already implemented; the work is surfacing it and wiring the
hybrid research path.

**Verdict.** `BUILD NOW`. Confidence high. It is also the referee for D1.

---

### D5 — Cross-sectional momentum/reversal portfolio

**Claim.** Rank the universe monthly and hold the top/bottom decile; diversification lifts returns.

**Steelman.** Prior repo test: monthly reversal decile +1.98%/month gross vs
+1.35% market; weekly momentum +0.59%/week gross (E11). Diversification reduces
variance.

**Skeptic.** Gross edge is ~0.6 pp/month; weekly turnover costs 0.1–0.2% per
rebalance, which consumes most of it. It is not expressible in the single-stock
engine without a ranking layer. The user prefers one stock.

**Engineer.** Portfolio mode exists (`engine/backtest/portfolio.py`) but has no
cross-sectional ranking/allocation by momentum; `allocation` is equal/vol/
confidence. New work: a ranking layer + rebalance schedule. Medium effort.

**Verdict.** `PARK`. Confidence medium. Revisit only if the single-stock hybrid
fails and the user accepts a portfolio.

---

### D6 — Illiquid 15m dip-reversion at ₹5,000

**Claim.** Small capital can harvest the illiquidity reversion that liquid names
do not have.

**Steelman.** Raw data: 15m autocorr −0.186 in the full DB, −0.011 in liquid
names; executable next-open 4-bar return +0.37% after a −2σ bar (E11).

**Skeptic.** With 0.25% slippage each way, the same test returns **−4.75%/month**
and only 4.5% of symbols are positive. The edge is smaller than the spread; it
is a quote artefact. `[FACT E11]`

**Customer Advocate.** A ₹5,000 user cannot absorb 1–2% spreads repeatedly; the
pain is worse than the promise.

**Verdict.** `KILL`. Confidence high. No further work.

---

### D7 — Leverage / options overlay to reach 10%

**Claim.** 5–10× leverage or options turns a 1–2%/month edge into 10%/month.

**Steelman.** Arithmetic: 5× on 2%/month = 10%/month; options add convexity.

**Skeptic.** 5× also multiplies drawdowns; with monthly withdrawals a −10%
month becomes −50% and the account is gone. Leverage is not exposed in the API
(`mis_leverage` defaults 1.0 and is absent from `NormalizePortfolioParams`), and
options are not in the strategy SDK (equity OHLCV only). The claim cannot be
validated here.

**Legal/Business.** Marketing a 10% target through leverage invites regulatory
and reputational risk; the product's wedge is honesty.

**Verdict.** `KILL as a product promise`. Confidence high. Any levered variant
must be labelled speculative and cannot enter the plan.

---

### D8 — RL policy blend as the primary edge

**Claim.** The repo's tabular RL policy (`engine/rl/`) blended with the
deterministic signal beats the rule.

**Steelman.** `HybridPolicy` already blends action distributions
(`engine/backtest/hybrid.py`, E10).

**Skeptic.** Tabular RL on 60 days × 247 symbols is sample-starved; the
state-key discretization collapses information; the repo's own docs call it
experimental. Prior ML IC is 0.02; RL will not beat supervised meta-labeling on
this sample.

**Engineer.** Runtime/registry exist, but training and evaluation add weeks for
an unproven edge.

**Verdict.** `PARK`. Confidence low. Revisit only after D1 proves a real
probabilistic edge.

---

### D9 — News/sentiment or order-flow features

**Claim.** New data creates the missing edge.

**Steelman.** If OHLCV is efficient, alternative data is the only way to a
larger edge.

**Skeptic.** No such data in the repo; no verifiable, licensed Indian source
identified in this pass. Building ingestion + licensing is large; without data
this is an assumption, not an idea.

**Legal.** News licensing and redistribution are nontrivial.

**Verdict.** `PARK`. Confidence low. Not in scope without a data partner.

---

## 3. Decision summary

| Idea | Verdict | Confidence | Decisive reason | Next validation |
|---|---|---|---|---|
| D1 Hybrid gate | **KILL (10% claim), PARK (gate feature)** | high | OOS AUC 0.495/0.509; gate only cuts exposure | Experiment done: `research/hybrid/RESULTS.md` |
| D2 Deterministic core | **BUILD NOW** | high | Only positive OOS family; baseline | Control arm |
| D3 Confidence sizing | **PARK** | high | No probability discrimination to size on | None until a predictive feature exists |
| D4 Labels/purge/DSR/PBO | **BUILD NOW** | high | Trust wedge; already coded | Surface in UI |
| D5 Cross-sectional portfolio | **PARK** | medium | ~2%/mo gross, costs; new ranking layer | Only if D1 fails |
| D6 Illiquid reversion | **KILL** | high | −4.75%/mo after 0.25% slippage | None |
| D7 Leverage/options | **KILL as promise** | high | Ruin risk, not backtestable | None |
| D8 RL blend | **PARK** | low | Sample-starved; weaker than supervised | After D1 |
| D9 Alt data | **PARK** | low | No data/licence identified | Data partner |

**Killed/parked/merged: 6 of 9 (67%)** — above the 30% rule.
**Ideas that changed:** D1 was narrowed from "10%/month" to "improves precision
and risk versus the deterministic baseline"; D7 was demoted from strategy to
forbidden promise.

---

## 4. What the debate settles

The crux for D1 is one measurable fact: **does the OOS probability decile
separate net returns after costs, out of sample, in a held-out regime?** If yes,
the hybrid is useful. If no, the deterministic core stands alone and the 10%
claim is dead. The experiment in the plan answers this directly; no further
argument is needed before running it.
