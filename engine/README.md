# Strategy Street Engine

Python strategy execution and data manipulation engine.

## Confidence-scaled sizing (SS-047)

Strategies still emit `{-1, 0, 1}`. Confidence is an execution-layer input:

```python
from decimal import Decimal

from backtest import BacktestConfig, SizingRule, run
from backtest.confidence import ModelConfidenceProvider

config = BacktestConfig(
    sizing_rule=SizingRule.CONFIDENCE_SCALED,
    min_confidence=0.55,
    max_position_pct=Decimal("0.25"),
    risk_per_trade_pct=Decimal("0.01"),
    stop_distance_pct=Decimal("0.005"),
    confidence_curve="linear",  # or "step"
)
result = run(df, strategy, config, confidence_provider=provider)
```

`size = min(confidence * base_budget, max_position_pct * equity, equity,
risk_per_trade_pct * equity / (price * stop_distance_pct))`, floored to whole
shares. Confidence below `min_confidence` skips the entry. With confidence 1.0
and a non-binding risk cap the size matches `FIXED_CAPITAL`. A missing provider
logs a warning and falls back to unscaled sizing (`confidence_provider_missing`
in `meta.limitations`); invalid provider output falls back the same way.

Providers: `StaticConfidenceProvider`, `CallableConfidenceProvider`,
`SeriesConfidenceProvider`, and `ModelConfidenceProvider` for an SS-046
`predict_confidence` model.

## Capital-aware portfolio backtest (SS-048)

`backtest.portfolio.run_portfolio` shares one Decimal cash account across a
symbol basket. Signals are still `{-1, 0, 1}` and execute at the next bar open.

```python
from backtest.portfolio import PortfolioConfig, run_portfolio

result = run_portfolio(
    bars={symbol: ohlcv_df, ...},
    signals={symbol: signal_series, ...},
    confidence={symbol: confidence_series, ...},  # optional
    config=PortfolioConfig(
        mode="intraday",          # or "long_term"
        initial_capital=Decimal("10000.00"),
        max_positions=5,
        allocation="equal",       # equal | volatility | confidence
        max_exposure_pct=Decimal("1.0"),
        mis_leverage=Decimal("1.0"),
    ),
)
```

Intraday squares off every position at the last bar of each IST session;
long-term holds across sessions and supports `holding_period_bars`. The result
contains equity, drawdown, cash, exposure, portfolio metrics, per-symbol
attribution, and a JSON schema (`validate_portfolio_result_schema`). Cash can
never go negative; unaffordable orders and skipped slots are recorded in
`meta.limitations`.

## Probabilistic stop policy (SS-056)

`ml.stop_model.StopRiskModel` trains calibrated LightGBM MAE-quantile models on
SS-045 labels and selects a stop distance from a candidate grid. Every
recommendation reports the stop price, distance, P(stop hit), expected
shortfall, max loss and top features. The distance is hard-capped by
`max_loss_pct`; a model can only tighten the user's risk budget.

`backtest.stop_policy` provides `FixedPctStop`, `ATRStop` and
`ProbabilisticStop`. Set `BacktestConfig(stop_policy=...)`; the execution
simulator checks the stop intrabar, fills gaps at the open (a stop is not a
guaranteed fill), and records `stop_hits` / `stop_out_rate`.
`backtest.stop_eval.compare_stop_policies` runs the OOS comparison and rejects
the probabilistic stop unless it beats fixed/ATR on risk-adjusted performance.

## Shadow RL stop management (SS-050)

`rl.env.StopManagementEnv` is a Gymnasium-style `reset`/`step` environment over
one purged fold. The base strategy still owns direction; actions are `hold`,
`tighten`, `trail`, `partial_exit`, `full_exit`. The safety shield masks invalid
actions, never widens the SS-056 stop, and keeps cash/exposure bounded. Rewards
include fees, slippage, drawdown and turnover. `rl.train.train_shadow_policy`
trains a deterministic tabular policy (Stable-Baselines3 is optional), evaluates
it on purged OOS episodes against fixed/ATR/probabilistic stops, and writes no
artifact unless it beats the best baseline. Shadow mode sends no orders.

## Shadow mode and feedback loop (SS-051)

`rl.shadow.run_shadow` runs the base signals + confidence layer on closed bars,
records `ShadowDecision` rows (timestamp, symbol, signal, confidence, chosen
size, model version, counterfactual PnL) and always reports `orders_sent: 0`.
`diff_runs` compares backtest/paper/shadow trades and reports the first
divergence. `evaluate_promotion` blocks a model on days/trades/ECE/drawdown/DSR;
`check_calibration_drift` raises a retrain alert; `export_feedback_dataset`
returns deterministic JSONL plus a content hash.

## Model registry (SS-052)

`ml.registry.ModelRegistry` stores a versioned, checksummed artifact index plus
an append-only audit log. Every version pins `dataset_hash`, `feature_version`,
`code_commit`, hyperparameters, metrics and artifact URI. `promote`/`rollback`
are atomic (temp-file replace) and audited; `load` verifies the checksum and
fails closed on a missing/corrupt artifact. `ml.registry.ABRouter` provides
deterministic two-version A/B routing. CLI:

```bash
python -m ml.registry_cli --root /tmp/registry list --model-id confidence
python -m ml.registry_cli --root /tmp/registry promote --model-id confidence --version 2
python -m ml.registry_cli --root /tmp/registry rollback --model-id confidence
```

The matching Postgres schema is `db/migrations/0021_model_registry.{up,down}.sql`.

## F&O data foundation (SS-054)

`backtest.fno` parses Upstox-style instrument records into futures/options
contracts, resolves by underlying/expiry/strike/type, exposes an expiry
calendar, rounds to lot/tick size, and enforces an indicative intraday margin
model (`MarginModel`). F&O cost segments (`fno_futures_intraday`,
`fno_options_intraday`) are configured in `costs/config.yaml`. The SQL schema
is `db/migrations/0023_derivatives.{up,down}.sql`. Expired-contract history and
live vendor ingestion remain plan-gated and are not implemented.

## Full decision RL: buy/sell + size + stop (SS-050 extension)

`rl.decision_env.DecisionEnv` learns direction, size and stop management
together. Actions are `hold/buy/sell × 25/50/100% × none/tighten/trail`
(27 actions). The deterministic shield masks invalid orders, caps exposure and
cash, and never widens the stop; the SS-056 stop distance is the initial risk
floor. Rewards include fees, slippage, drawdown and turnover.

```bash
cd engine
python -m rl.decision_cli --dataset /tmp/dataset.parquet \
  --n-splits 4 --seed 7 \
  --registry /tmp/strategy-street-artifacts/registry
```

Training is offline on purged folds. The policy is written/registered/promoted
only if its OOS score beats the deterministic + probabilistic baseline;
otherwise the CLI exits `2`. This is still gated behind shadow/paper validation
before any live use; it is not online learning.

### Multi-source training + Train button

The Strategy Studio ML panel has a **Train** button with Backtest / Paper /
Actual source checkboxes. It calls `POST /api/v1/ml/train`; the Go API starts
`rl.train_sources` offline and returns a job id. Status is available at
`GET /api/v1/ml/train/{job_id}`.

Source exports are SS-045-compatible parquet datasets configured with:

```bash
ML_TRAIN_BACKTEST_DATASET=/path/backtest.parquet
ML_TRAIN_PAPER_DATASET=/path/paper.parquet
ML_TRAIN_ACTUAL_DATASET=/path/actual.parquet   # empty/unavailable until live
```

The Python trainer concatenates sources, rebuilds purged folds and re-runs the
same gate. A source without a configured export returns a clear 422; actual
trade data is unavailable while the platform is paper-only. Training never runs
during a backtest request.

## Hybrid backtest: strategy + RL weights

Set **Model version** in the Run Backtest panel (e.g. `rl_decision@1`) and an
**Initial capital**. The strategy still emits `{-1, 0, 1}`; at each bar the RL
policy supplies a weight for every action variant (buy/sell/hold × size × stop).
`backtest.hybrid.HybridPolicy` combines:

`score = strategy_weight * strategy_onehot + rl_weight * softmax(Q_valid)`

and the highest-weight variant wins. Its direction and size are passed to the
execution simulator (stop mode is currently advisory). `rl_weight` is exposed in
the UI; `strategy_weight` defaults to 1.0. A missing/invalid model ref fails the
job rather than silently falling back.

## Guarded add-on ladder (SS-049)

`backtest.addon.AddOnPolicy` is a **disabled-by-default** fallback for
averaging down. It requires a stop-validity callback (SS-056) before every add:

```python
policy = AddOnPolicy(
    enabled=True,
    trigger="drop_pct",
    trigger_pct=Decimal("0.02"),
    max_steps=2,                 # 1..5
    size_multiplier=Decimal("1.0"),  # must be < 2; doubling is rejected
    max_total_exposure_pct=Decimal("0.25"),
    time_stop_bars=20,
    hard_stop_pct=Decimal("0.05"),
    validity_check=lambda symbol, ctx: stop_model.allows(symbol, ctx),
)
```

`max_steps`, `max_total_exposure_pct`, the time stop and the hard stop all close
the whole ladder. `policy.worst_case_loss(...)` reports the bounded loss before
a run. `simulate_risk_of_ruin(...)` returns deterministic P(ruin) for
₹1k/₹10k/₹1L with a fixed fractional risk model. Without a validity callback the
ladder refuses to add; averaging down is never marketed as loss avoidance.


## Adaptive per-strategy RL runtime

`engine/rl/runtime.py` gives every strategy the same small MLP architecture
with its own weights. Set `rl_weight` (0 = pure strategy, 1 = pure RL) on a
backtest; the runtime blends direction probabilities, interpolates size, applies
a per-trade stop and risk-reward target under hard caps, and updates causally
after each closed trade. State persists per `strategy_id` in
`RL_STATE_DIR` (default `/tmp/strategy-street-artifacts/rl_state`), so the next
run starts from the updated weights. `rl_learning=false` freezes updates for
reproducible replays.
