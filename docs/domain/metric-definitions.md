# Quantitative Metric Definitions (`engine/metrics`)

Single source of truth for backtest metric formulas shared between the Python engine and Angular UI tooltips.

## Annualisation Factors

Derived strictly from bar timeframe (never guessed from row count), covering every timeframe the candle API serves. Intraday factors use 375 trading minutes × 252 sessions; macro factors are calendar periods.
- `1s`: `22500 * 252` = `5,670,000`
- `1m`: `375 * 252` = `94,500`
- `3m`: `375 * 252 // 3` = `31,500`
- `5m`: `75 * 252` = `18,900`
- `10m`: `38 * 252` = `9,576`
- `15m`: `25 * 252` = `6,300`
- `30m`: `13 * 252` = `3,276`
- `1h`: `7 * 252` = `1,764`
- `3h`: `3 * 252` = `756`
- `1d`: `252`
- `15d`: `365 // 15` = `24`
- `1mo`: `12`
- `6mo`: `2`
- `1y`: `1`

## Formulas

| Field | Formula / Definition | Degenerate / `null` Policy |
| --- | --- | --- |
| `total_trades` | `len(trades)` | `0` when no trades |
| `wins` | Count of trades with `net_pnl > 0` | `0` |
| `losses` | Count of trades with `net_pnl < 0` | `0` |
| `win_rate_pct` | `(wins / total_trades) * 100` | `null` if `total_trades == 0` |
| `gross_profit` | `Σ gross_pnl` for `gross_pnl > 0` | `null` if `total_trades == 0` |
| `gross_loss` | `Σ gross_pnl` for `gross_pnl < 0` | `null` if `total_trades == 0` |
| `net_pnl` | `Σ net_pnl` across all trades | `null` if `total_trades == 0` |
| `return_pct` | `((final_equity - initial_equity) / initial_equity) * 100` | `null` if `total_trades == 0` |
| `profit_factor` | `Σ net_pnl>0 / |Σ net_pnl<0|` | `null` + `["no_losses"]` if `losses == 0` |
| `expectancy` | `net_pnl / total_trades` | `null` if `total_trades == 0` |
| `avg_win` | `Σ net_pnl` for `net_pnl > 0` / `wins` | `null` if `wins == 0` |
| `avg_loss` | `Σ net_pnl` for `net_pnl < 0` / `losses` | `null` if `losses == 0` |
| `payoff_ratio` | `avg_win / |avg_loss|` | `null` if `losses == 0` or `wins == 0` |
| `max_drawdown_pct` | `max((peak - equity) / peak) * 100` | `null` if `total_trades == 0` |
| `max_drawdown_duration_days` | Max calendar days between peak and recovery bar (or end if unrecovered) | `0` if no drawdown; `null` if `total_trades == 0` |
| `sharpe` | `(mean(returns) − rf/ann) / std(returns, ddof=1) * sqrt(ann)` | `null` if `< 2` returns; `0.0` + `["constant_equity"]` if `std == 0` |
| `daily_sharpe` | Same Sharpe formula on daily-resampled (`1D`) equity with `ann=252` | `null` if `< 3` daily points |
| `sortino` | `(mean(returns) − rf/ann) / sqrt(mean(min(returns − rf/ann, 0)^2)) * sqrt(ann)` | `null` if `< 2` returns or zero downside deviation |
| `cagr` | `(final / initial) ^ (365 / days) − 1` | `null` if `< 2` points or `days <= 0` or non-positive equity |
| `calmar` | `(cagr * 100) / max_drawdown_pct` | `null` if `cagr` is `null` or `max_drawdown_pct <= 0` |
| `avg_holding_period` | `mean(holding_bars)` across trades | `null` if `total_trades == 0` |
| `exposure_pct` | `min(100, sum(holding_bars) / total_bars * 100)` | `null` if `total_trades == 0` |
| `turnover` | `Σ (entry_price + exit_price) * qty` | `null` if `total_trades == 0` |
