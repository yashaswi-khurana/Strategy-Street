# Plan — Adaptive Per-Strategy RL Runtime (No Model Versions)

**Status:** Phase 1 implemented (backtest). Phase 2/3 (paper/live hooks) pending.
**Date:** 2026-12-04
**Scope:** Strategy layer + engine processing + online learning. Frontend is explicitly deferred.

## 1. Goal

Give every deterministic strategy an always-on RL companion that learns **per
strategy** while backtesting, paper trading and (later) real trading. The user
controls only one knob: **how much RL to mix in** (`rl_weight` 0.0–1.0).

- `0.0` = pure deterministic strategy.
- `1.0` = pure RL.
- `0.5` = blended decision.

There is **no model-version tab, no manual Train button, and no separate model
registry UI** in this design. Each strategy owns its RL state internally; the
network architecture is identical for every strategy, only the weights differ.

## 2. Mental model (three layers)

```
Layer 1: Strategy (deterministic)
  generate_signals()/on_bar() -> {BUY, HOLD, SELL}
  plus its own indicators, ATR stop, exits

Layer 2: Per-strategy RL policy (same architecture for all strategies)
  state  = market features + strategy indicators + position + confidence
           + drawdown + time + recent outcome
  output = buy/hold/sell weights
           size fraction (0..1)
           stop distance / trailing distance
           risk-reward target (profit-to-loss ratio)

Layer 3: Blend + execution (engine)
  combined_direction = argmax(
      rl_weight * rl_probs + (1 - rl_weight) * strategy_one_hot
  )
  size and stop = interpolated between strategy default and RL proposal,
                  then hard-capped by risk, cash, exposure and max loss
```

The deterministic strategy is never removed. It remains the prior and the
fallback when RL weight is 0 or when RL state is unavailable/corrupt.

## 3. What exists today vs what changes

| Area | Today | Proposed |
|---|---|---|
| Strategy | `generate_signals` deterministic | unchanged |
| RL blend | one global `rl_decision@version`, explicit Train button | per-strategy, always-on, no version UI |
| Model storage | registry + versions + promote/rollback | one state row per `strategy_id`, same architecture |
| Learning | offline batch CLI | online causal updates during backtest/paper/real |
| User control | model version + RL weight | only `rl_weight` (0–1) |
| Backtest | hybrid direction/size, stop advisory | direction + size + stop + risk-reward applied |
| Paper | no RL hook | update after each closed trade |
| Versioning | model versions | internal `state_hash` only, not a product concept |

The existing registry/offline trainer can remain as internal fallback tooling,
but it is no longer the user-facing path.

## 4. Per-strategy policy architecture

### 4.1 State vector

Fixed-length, normalized, causal (only bars `<= t`):

- SS-045 features already used by the ML layer.
- Strategy-specific indicators (e.g. EMA distances, RSI, ADX, ATR, trailing stop
  distance) — selected from the strategy output/indicator columns.
- Position: has-position, qty fraction, unrealized PnL, bars held.
- Risk: drawdown, distance to current stop, exposure fraction.
- Time: session progress, bar index in trade.
- Confidence: calibrated confidence if available, else 1.0.
- Recent outcome: last trade PnL bucket, consecutive losses/wins.

### 4.2 Outputs

Same head shapes for every strategy:

- Direction: 3 logits → softmax `[buy, hold, sell]`.
- Size: sigmoid → fraction of available risk/exposure budget.
- Stop: sigmoid → distance fraction, clipped to the user's max-loss budget.
- Risk-reward target: sigmoid → target multiple (e.g. 1R–3R), bounded.
- Optional trailing flag: sigmoid → 0/1.

Layer sizes are fixed (e.g. 64 → 64 → heads). Weights are separate per
strategy. Any strategy can be added without a new architecture.

### 4.3 Blend rule

```
strategy_one_hot = one_hot(signal)
combined = w * rl_probs + (1 - w) * strategy_one_hot
direction = argmax(combined)
```

- At `w=0`, RL is ignored entirely.
- At `w=1`, RL decides direction; strategy still supplies features/indicators.
- Size = `(1-w)*strategy_size + w*rl_size`.
- Stop = tighter of strategy stop and RL stop, never beyond the risk budget.
- Risk-reward target = interpolated, bounded.
- All caps (cash, exposure, max positions, max loss) are enforced after blending.

## 5. Online learning loop (no explicit training)

After every **closed trade** (not every bar), the runtime updates the strategy's
RL state using only observable history:

1. Record the decision context at entry (state vector, action, size, stop).
2. On exit, compute cost-aware reward:
   `net_pnl - drawdown_penalty - turnover_penalty - risk_penalty`.
3. Compute a bounded policy-gradient / Q-learning update for that state/action.
4. Clip update norm; apply learning rate and entropy/trust-region limits.
5. Persist weights + optimizer stats + update count + `state_hash`.
6. Next decision uses the updated weights.

Properties:

- **Causal:** no future bar, no label leakage.
- **Per strategy:** `strategy_id` key; same architecture, separate tensors.
- **Bounded:** max update norm, learning-rate decay, min-trade warmup.
- **Observable:** each trade log records `state_hash_before/after`, reward,
  action, blended direction, RL weight.
- **Optional freeze:** `rl_learning=false` for reproducibility/replay; default
  true because the product requirement is automatic learning.

Backtest, paper and real share the same runtime interface; only the trade feed
differs. Real trading remains behind the SS-055 compliance gate.

## 6. Persistence and API

### DB

New table `strategy_rl_state`:

```sql
strategy_id UUID PRIMARY KEY REFERENCES strategies(id),
architecture_version TEXT NOT NULL,
weights JSONB NOT NULL,
optimizer_state JSONB NOT NULL DEFAULT '{}'::jsonb,
updates BIGINT NOT NULL DEFAULT 0,
last_reward NUMERIC(18,6),
state_hash TEXT NOT NULL,
updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
```

No model-version table is exposed. `state_hash` is an internal audit value.
Every backtest run records the pre/post state hash.

### Backtest request

```json
{
  "strategy_version_id": "...",
  "capital": 25000,
  "rl_weight": 0.5,
  "rl_learning": true
}
```

`model_version` and the separate Train button are removed from the backtest UI.

### Paper trading

The Go paper engine already emits `TradeExecuted`. After a round trip closes, it
calls the Python RL runtime (or a shared internal endpoint) with the trade
context and reward, then persists the updated per-strategy state. Paper and
backtest use the same state row.

## 7. Engine integration points

| Component | Change |
|---|---|
| `engine/rl/runtime.py` (new) | `StrategyRLPolicy`, `StrategyRLState`, `blend_decision`, online update |
| `engine/backtest/execution.py` | continuous per-bar decision hook; apply size/stop/risk-reward |
| `engine/backtest/vectorized.py` | replace fixed `HybridPolicy` with per-strategy runtime |
| `engine/worker/executor.py` | load/save `strategy_rl_state`; pass `rl_weight`, `rl_learning` |
| `api/internal/paper/engine` | after closed trade, call RL runtime update; no live orders |
| `api/internal/httpx` | backtest params `rl_weight`, `rl_learning` |
| `api/internal/store/strategies` | state store methods |
| `db/migrations` | `strategy_rl_state` |
| Frontend | later: one RL weight slider; no model/version/train tab |

## 8. Safety and anti-overfitting rules

1. **No future data:** online update happens only after the trade closes.
2. **Bounded updates:** clip gradient norm, cap learning rate, min-trade warmup.
3. **Risk shield:** max loss, cash, exposure, max positions, no widening stop
   beyond the risk budget; kill switch.
4. **Per-strategy isolation:** no cross-strategy weight sharing.
5. **Audit:** every trade records pre/post state hash and reward.
6. **Reproducibility mode:** `rl_learning=false` + state hash allows exact replay.
7. **Paper-first:** real trading stays disabled until compliance sign-off.
8. **No black box:** the UI later shows direction, size, stop, RL weight and the
   blend contribution for each trade.

## 9. Delivery phases

### Phase 1 — Backtest runtime (first approval target)

- Add `StrategyRLPolicy` + `StrategyRLState` with online updates.
- Add per-strategy state persistence (DB + in-memory test store).
- Replace global `HybridPolicy` path with per-strategy runtime.
- Apply direction, size, stop and risk-reward in the execution simulator.
- `rl_weight=0` must exactly reproduce legacy backtest output.
- Tests: blend math, 0/1 weight behavior, causal update, state persistence,
  size/stop caps, reproducibility with learning disabled.

### Phase 2 — Paper integration

- Go paper engine calls the same runtime after closed trades.
- Shared state row; no model version.
- Tests: paper/backtest state continuity, no-order guarantee, kill switch.

### Phase 3 — Actual trades

- Same interface behind the SS-055 live gate; shadow first.
- Audit + reconciliation.

### Phase 4 — Frontend (later)

- One `rl_weight` slider in backtest/paper.
- Remove model-version field and Train button.
- Show per-trade RL contribution.

## 10. Acceptance criteria (Phase 1)

1. `rl_weight=0` produces byte-identical trades/equity to the deterministic
   strategy backtest (within existing tolerances).
2. `rl_weight=1` uses only RL direction/size/stop, with hard caps.
3. Every closed trade updates only that strategy's RL state.
4. No update uses a future bar; a future-sentinel mutation cannot change an
   earlier decision or update.
5. State persists across two backtest runs; the second run starts from the
   updated state.
6. A corrupt/missing state falls back to pure strategy with a warning.
7. Stop/size/risk values never exceed configured limits.
8. Trade logs contain state hash before/after, reward, action and blend weight.

## 11. Open decisions to confirm before coding

1. Online algorithm: bounded policy gradient vs tabular Q vs small MLP.
   Recommendation: small MLP with policy-gradient head, because "same neuron
   architecture, per-strategy weights" is the requirement.
2. Should backtest default `rl_learning=true`? Requirement says yes; we will
   keep a freeze flag for reproducibility.
3. Stop semantics: strategy ATR stop as floor and RL can only tighten, or RL can
   widen within the user's max-loss budget? Recommendation: tighten within the
   budget, never beyond it.
4. Risk-reward target head: fixed 1R–3R range or learnable? Recommendation:
   bounded 1R–3R.
5. State scope: per `strategy_id` (proposed) vs per strategy version. Requirement
   says no model versions, so per `strategy_id`.

## 12. Explicitly out of scope for this plan

- Frontend implementation (later).
- Live broker adapter.
- Options/F&O RL.
- Model registry UI/versioning.
- Replacing the deterministic strategy with RL.

## 13. Current code notes (for the implementation pass)

- `engine/backtest/hybrid.py` already blends strategy one-hot with RL Q-values
  and applies size; this becomes the seed for `runtime.py`.
- `engine/backtest/execution.py` already accepts `size_fraction`; it needs
  per-trade stop/risk-reward application.
- `engine/worker/executor.py` already reads `capital` and `model_version`; the
  latter will be replaced by `rl_weight`/`rl_learning`.
- `api/internal/paper/engine` emits `TradeExecuted`; this is the update hook.
- `strategies` table has stable `id`; use it as the RL state key.

---

**Approval requested:** confirm the five open decisions in §11 (or say
"use your recommendations"), then implementation starts with Phase 1.
