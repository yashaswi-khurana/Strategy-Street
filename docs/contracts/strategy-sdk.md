# Python Strategy SDK Contract (`engine/sdk`)

Single contract implemented by every user-authored and reference strategy in Strategy Street.

## Core Types (`sdk.base_strategy`)

| Symbol | Kind | Semantics |
| --- | --- | --- |
| `BaseStrategy` | ABC | Base class for all strategies. Subclasses implement `generate_signals(df)`. |
| `Signal` | `IntEnum` | Typed signal enum: `BUY = 1`, `HOLD = 0`, `SELL = -1`. |
| `StrategyContractError` | `ValueError` | Raised by `validate_input_frame`, `validate_output_frame`, and `execute_strategy` with actionable column/dtype messages. |
| `REQUIRED_INPUT_COLUMNS` | `tuple[str, ...]` | `("bucket_time", "open", "high", "low", "close", "volume", "oi")`. |

### `BaseStrategy` Attributes & Methods

| Member | Type | Semantics |
| --- | --- | --- |
| `params` | `dict[str, Any]` | Tunable strategy parameters. `__init__(**overrides)` merges overrides into a fresh per-instance dict. |
| `plot_overlays` | `list[str]` | Column names from the returned `DataFrame` to overlay on the price chart. |
| `plot_subcharts` | `list[str]` | Column names from the returned `DataFrame` to render in separate indicator subcharts. |
| `generate_signals(df)` | `(DataFrame) -> DataFrame` | Vectorized mode (abstract). Must return a `DataFrame` with `signal` and declared plot columns. |
| `on_bar(current_bar, history)` | `(Series, DataFrame) -> Signal` | Event-driven mode for live/paper execution (SS-019). Raises `NotImplementedError` unless explicitly implemented. |
| `on_start()` / `on_stop()` | `() -> None` | Optional lifecycle hooks invoked before/after a run. |
| `warmup_bars` | `int` (property) | Derived from `params["warmup_bars"]` if present, otherwise `max` over positive `int` lookback params (`period`, `window`, `length`, `lookback`, `slow`, `fast`, `span`, `bars`). |

---

## Input DataFrame Contract

| Column | Dtype | Constraints |
| --- | --- | --- |
| `bucket_time` | `datetime64[ns, Asia/Kolkata]` (IST, `UTC+05:30`) | Strictly increasing (`is_monotonic_increasing` and `is_unique`), no `NaT`. |
| `open` | numeric (`float64`) | No `NaN`, no `+/-inf`. |
| `high` | numeric (`float64`) | No `NaN`, no `+/-inf`. |
| `low` | numeric (`float64`) | No `NaN`, no `+/-inf`. |
| `close` | numeric (`float64`) | No `NaN`, no `+/-inf`. |
| `volume` | numeric (`int64` / `float64`) | No `NaN`, no `+/-inf`. |
| `oi` | numeric (`float64`) | No `NaN`, no `+/-inf`. |

---

## Output DataFrame Contract

| Column | Dtype | Constraints |
| --- | --- | --- |
| All `REQUIRED_INPUT_COLUMNS` | preserved | Must remain present, same row count, and identical `bucket_time` order. Input `DataFrame` is never mutated by `execute_strategy`. |
| `signal` | integer (`int64`, `int32`, etc.; not `bool` or `float`) | Must contain only values in `{-1, 0, 1}`, no `NaN`. |
| Indicator columns in `plot_overlays` / `plot_subcharts` | numeric | Every declared column name must exist in the output `DataFrame` and contain no `+/-inf` (leading `NaN`s during warmup are allowed). |

---

## Causality & `warmup_bars`

- **Causality rule:** Vectorized `generate_signals(df)` implementations must be strictly causal (bar `t` may only depend on `0..t`, never `t+1..N` or `len(df)`). Static AST/lookahead enforcement is handled by SS-014.
- **`warmup_bars` slicing:** Backtest and paper-trading loaders prepend `strategy.warmup_bars` historical bars before the evaluation start timestamp so indicators (e.g., `ema_slow=21`, `rsi_period=14` → `warmup_bars = 21`) have converged by the first tradeable bar, then slice off the warmup prefix before scoring.

## Composite strategy parameters

Visual-builder composites save a JSON string in `parameters.composite_spec`:
`{version: 1, components: [{version_id, name, version_number?, params?}], rules: [...], layout?}`.
Each component's optional `params` object holds scalar parameter overrides
(number, string, or boolean; at most 32 keys with non-empty names) that are
merged over that component version's saved `parameters` before the component
is instantiated. Run-level engine keys (`engine`, `risk_reward`,
`risk_reward_mode`) are stripped and never reach strategy `params`.

---

## Default Template & Reference Strategies

- `sdk.template.STRATEGY_TEMPLATE`: Canonical spec §6 `UserStrategy` string constant shared by the engine, API, and Angular Monaco editor.
- `sdk.examples.EMACrossStrategy`: `ema_fast=9`, `ema_slow=21`, `rsi_period=14` (`warmup_bars = 21`).
- `sdk.examples.RSIMeanReversionStrategy`: `rsi_period=14`, `oversold=30.0`, `overbought=70.0` (`warmup_bars = 14`).
- `sdk.examples.BuyAndHoldStrategy`: Emits `Signal.BUY` (`1`) on bar `0` and `Signal.HOLD` (`0`) thereafter (`warmup_bars = 0`).
