# Strategy SDK (`engine/sdk`)

The SDK is a **first-party Python package in this repository**, not a PyPI
dependency. User strategies, reference strategies, the sandbox and the warm
worker all import it as `sdk`.

```python
from sdk import BaseStrategy, Signal, stop_loss_pnl_ratio
```

## Package layout

| Import | Provides |
| --- | --- |
| `sdk.base_strategy` | `BaseStrategy`, `Signal`, `StrategyContractError`, `REQUIRED_INPUT_COLUMNS`, `IST_TIMEZONE` |
| `sdk.validator` | `validate_input_frame`, `validate_output_frame`, `execute_strategy` |
| `sdk.risk` | `stop_loss_pnl_ratio` |
| `sdk.template` | `STRATEGY_TEMPLATE` (the default editor template) |
| `sdk.examples` | `BuyAndHoldStrategy`, `EMACrossStrategy`, `RSIMeanReversionStrategy` |
| `sdk` | Re-exports the public symbols above |

## Quick start

```python
import pandas as pd

from sdk import BaseStrategy, Signal


class UserStrategy(BaseStrategy):
    params = {
        "ema_fast": 9,
        "ema_slow": 21,
        "atr_period": 14,
        "atr_multiple": 2.0,
    }

    def generate_signals(self, df: pd.DataFrame) -> pd.DataFrame:
        close = df["close"]
        df["ema_fast"] = close.ewm(span=self.params["ema_fast"]).mean()
        df["ema_slow"] = close.ewm(span=self.params["ema_slow"]).mean()
        df["atr"] = self._atr(df)

        df["signal"] = int(Signal.HOLD)
        df["stop_level"] = float("nan")

        in_long, stop = False, float("nan")
        for i in range(len(df)):
            price, atr = float(close.iat[i]), df["atr"].iat[i]
            if pd.isna(atr):
                continue

            if in_long:
                # Trail the stop up as price advances.
                stop = max(stop, price - self.params["atr_multiple"] * atr)
                df.at[df.index[i], "stop_level"] = stop
                if price <= stop or df["ema_fast"].iat[i] < df["ema_slow"].iat[i]:
                    df.at[df.index[i], "signal"] = int(Signal.SELL)
                    in_long = False
            elif df["ema_fast"].iat[i] > df["ema_slow"].iat[i]:
                df.at[df.index[i], "signal"] = int(Signal.BUY)
                in_long, stop = True, price - self.params["atr_multiple"] * atr
                df.at[df.index[i], "stop_level"] = stop

        self.plot_overlays = ["ema_fast", "ema_slow", "stop_level"]
        self.plot_subcharts = ["atr"]
        return df

    def _atr(self, df: pd.DataFrame) -> pd.Series:
        prev_close = df["close"].shift(1)
        true_range = pd.concat(
            [
                df["high"] - df["low"],
                (df["high"] - prev_close).abs(),
                (df["low"] - prev_close).abs(),
            ],
            axis=1,
        ).max(axis=1)
        return true_range.rolling(self.params["atr_period"]).mean()
```

The strategy owns the stop: the engine only plots `stop_level`, so the exit
must be emitted as a `SELL` signal (here when price closes at/below the
trailing stop, or when the EMAs cross down). A stop is a signal, not a
guaranteed fill — gaps and slippage are applied by the execution simulator.
After a stop-out the position is flat, so a still-bullish EMA pair can re-enter
on the next bar.

A strategy is discovered by finding the subclass of `BaseStrategy` in the user
module, so exactly one public strategy class per file is the expected shape.

## `BaseStrategy` members

| Member | Type | Semantics |
| --- | --- | --- |
| `params` | `dict[str, Any]` | Tunable parameters. `__init__(**overrides)` merges overrides into a fresh per-instance copy. |
| `plot_overlays` | `list[str]` | Output columns drawn over the price chart. |
| `plot_subcharts` | `list[str]` | Output columns drawn in separate indicator panes. |
| `generate_signals(df)` | `DataFrame -> DataFrame` | Required vectorized entry point (abstract). |
| `on_bar(current_bar, history)` | `Series, DataFrame -> Signal` | Optional event-driven hook for live/paper runs. Raises `NotImplementedError` unless implemented. |
| `on_start()` / `on_stop()` | `() -> None` | Optional lifecycle hooks around a run. |
| `warmup_bars` | `int` (property) | `params["warmup_bars"]` if set, otherwise the largest positive int param whose name contains `period`, `window`, `length`, `lookback`, `slow`, `fast`, `span` or `bars`. |

`Signal` is an `IntEnum`: `BUY = 1`, `HOLD = 0`, `SELL = -1`.

## Input contract

`generate_signals` receives a timezone-aware, sorted OHLCV frame:

| Column | Dtype | Constraints |
| --- | --- | --- |
| `bucket_time` | `datetime64[ns, Asia/Kolkata]` | Strictly increasing, unique, no `NaT`. |
| `open`, `high`, `low`, `close`, `volume`, `oi` | numeric | No `NaN`, no `+/-inf`. |

The frame is a deep copy: mutating it does not touch the caller's data.

## Output contract

Return the same rows and columns, plus:

| Column | Requirement |
| --- | --- |
| `signal` | Integer dtype (not `bool`/`float`), values only in `{-1, 0, 1}`, no `NaN`. |
| `plot_overlays` / `plot_subcharts` | Every declared name must exist in the output and be numeric. Leading `NaN`s during warmup are allowed; `+/-inf` is not. |
| `bucket_time` | Must be unchanged and in the original order. |
| Row count | Must equal the input row count. |

Violations raise `StrategyContractError` (a `ValueError`) with an actionable
message naming the column and dtype.

## Validation API

```python
validate_input_frame(df)                      # check the OHLCV contract
validate_output_frame(df_in, df_out, overlays, subcharts)
result = execute_strategy(strategy, df)       # all of the above, safely
```

`execute_strategy` is the recommended entry point: it validates the input,
runs `generate_signals` on a copy, validates the output, and returns it.

## Risk helper

```python
stop_loss_pnl_ratio(entry_price, stop_loss_price, pnl, qty=1.0) -> float
```

Returns the trade's P&L in units of its stop-loss risk (an **R-multiple**):

```
risk_per_unit = abs(entry_price - stop_loss_price)
ratio         = pnl / (risk_per_unit * qty)
```

- `2.0` means the trade made twice what it risked before the stop.
- Works for long and short positions, since the stop distance is absolute.
- `qty` defaults to `1` (P&L per unit); pass the real position size to compare
  trades of different sizes.
- Losing trades produce a negative ratio.
- Raises `ValueError` for non-finite inputs, `qty <= 0`, or a zero stop
  distance.

```python
from sdk import stop_loss_pnl_ratio

r = stop_loss_pnl_ratio(entry_price=100.0, stop_loss_price=95.0, pnl=250.0)
# r == 50.0 -> the trade earned 50x its stop risk
```

## Reference strategies

| Class | Params | Notes |
| --- | --- | --- |
| `BuyAndHoldStrategy` | none | Buys bar 0, holds. `warmup_bars = 0`. |
| `EMACrossStrategy` | `ema_fast=9`, `ema_slow=21`, `rsi_period=14` | `warmup_bars = 21`. |
| `RSIMeanReversionStrategy` | `rsi_period=14`, `oversold=30.0`, `overbought=70.0` | `warmup_bars = 14`. |

## Runtime and sandbox rules

- User code runs in `engine.sandbox.child`, launched either as a local
  subprocess or in the `strategy-street-sandbox` Docker image, and is also
  compiled directly by the warm worker.
- The AST validator only permits imports from: `numpy`, `pandas`,
  `pandas_ta`, `math`, `statistics`, `scipy`, `sklearn`, `sdk`,
  `engine.sdk`, `__future__`.
- Forbidden calls include `open`, `eval`, `exec`, `compile`, `globals`,
  `locals`, `vars`, `input`, `breakpoint`, `setattr`, `delattr`,
  `memoryview`; reflective dunders such as `__class__`, `__globals__`,
  `__subclasses__`, `__dict__` are rejected.
- Indicators must be causal: bar `t` may only use bars `0..t`.

## Dependencies

`numpy` and `pandas` are declared dependencies. `pandas_ta` is allowlisted in
the sandbox and used by `STRATEGY_TEMPLATE`, but it is **not** declared in
`engine/pyproject.toml`, so an image built with `pip install .` (including the
sandbox image) does not install it. Add `pandas-ta` to the project
dependencies if strategies rely on it. It also imports `numba` at import time;
runtimes without a `numba` wheel use the shim in `engine/worker/executor.py`.

## Testing a strategy

```python
import pandas as pd
from sdk import BaseStrategy, execute_strategy, validate_input_frame

df = pd.read_csv("tests/fixtures/ohlcv.csv")
df["bucket_time"] = pd.to_datetime(df["bucket_time"])
out = execute_strategy(UserStrategy(), df)
assert out["signal"].isin((-1, 0, 1)).all()
```

See `engine/tests/test_sdk.py` for the full input/output contract cases and
`engine/tests/test_risk.py` for the risk-helper cases.
