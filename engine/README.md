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
