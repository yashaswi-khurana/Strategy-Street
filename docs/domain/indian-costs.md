# Indian Statutory Costs, Slippage & Volume Participation

Reference specification for `engine/costs/` (effective from `2026-01-01`, NSE Cash Market).
Intraday-specific trading rules (same-day square-off, shorting) are in
[`india-intraday-rules.md`](india-intraday-rules.md).

## Order of Operations (Contract)

Every simulated fill applies friction in this exact, deterministic order:
1. **Participation cap** (`participation.max_fillable(bar_volume, cap_pct)`): caps order quantity to `floor(bar_volume * cap_pct)`.
2. **Slippage** (`slippage.fill_price(side, ref_price, tick_size, model)`): adjusts reference price adversely (`BUY` pays up, `SELL` receives less) and rounds to a valid `tick_size`.
3. **Statutory charges** (`india.charges_for(side, segment, turnover, cfg)`): computes itemized `Decimal` charges on `turnover = filled_qty * fill_price`, rounded per component to paise (`0.01 INR`) via `money()` (`ROUND_HALF_UP`).

## Default Rate Schedule (`engine/costs/config.yaml`)

| Component | Equity Intraday | Equity Delivery |
| --- | --- | --- |
| Brokerage | `min(0.03% of turnover, ₹20.00)` per order | `min(0.03% of turnover, ₹20.00)` per order |
| STT | `0.025%` on **SELL** only | `0.1%` on **BUY** and **SELL** |
| Exchange Txn (NSE) | `0.00297%` both legs | `0.00297%` both legs |
| SEBI Turnover Fee | `₹10 / crore` (`0.0001%`) both legs | `₹10 / crore` (`0.0001%`) both legs |
| Stamp Duty | `0.003%` on **BUY** only | `0.015%` on **BUY** only |
| GST | `18%` on `(brokerage + exchange + SEBI)` | `18%` on `(brokerage + exchange + SEBI)` |

## 12-Case Golden Table (Asserted to the Paisa in `test_costs.py`)

| Side | Segment | Turnover (INR) | Brokerage | STT | Exchange | SEBI | Stamp | GST | Total |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| BUY | `equity_intraday` | 10000.00 | 3.00 | 0.00 | 0.30 | 0.01 | 0.30 | 0.60 | 4.21 |
| SELL | `equity_intraday` | 10000.00 | 3.00 | 2.50 | 0.30 | 0.01 | 0.00 | 0.60 | 6.41 |
| BUY | `equity_intraday` | 100000.00 | 20.00 | 0.00 | 2.97 | 0.10 | 3.00 | 4.15 | 30.22 |
| SELL | `equity_intraday` | 100000.00 | 20.00 | 25.00 | 2.97 | 0.10 | 0.00 | 4.15 | 52.22 |
| BUY | `equity_intraday` | 1000000.00 | 20.00 | 0.00 | 29.70 | 1.00 | 30.00 | 9.13 | 89.83 |
| SELL | `equity_intraday` | 1000000.00 | 20.00 | 250.00 | 29.70 | 1.00 | 0.00 | 9.13 | 309.83 |
| BUY | `equity_delivery` | 10000.00 | 3.00 | 10.00 | 0.30 | 0.01 | 1.50 | 0.60 | 15.41 |
| SELL | `equity_delivery` | 10000.00 | 3.00 | 10.00 | 0.30 | 0.01 | 0.00 | 0.60 | 13.91 |
| BUY | `equity_delivery` | 100000.00 | 20.00 | 100.00 | 2.97 | 0.10 | 15.00 | 4.15 | 142.22 |
| SELL | `equity_delivery` | 100000.00 | 20.00 | 100.00 | 2.97 | 0.10 | 0.00 | 4.15 | 127.22 |
| BUY | `equity_delivery` | 1000000.00 | 20.00 | 1000.00 | 29.70 | 1.00 | 150.00 | 9.13 | 1209.83 |
| SELL | `equity_delivery` | 1000000.00 | 20.00 | 1000.00 | 29.70 | 1.00 | 0.00 | 9.13 | 1059.83 |
