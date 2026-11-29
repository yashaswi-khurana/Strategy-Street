# ADR 0016: Indian Cost Model Assumptions & Precision Boundaries

## Status
Accepted

## Context
Backtests on Indian equities (NSE) require accurate statutory transaction cost, slippage, and liquidity modeling. Simplistic percentage-only fees or binary float arithmetic produce drift and misstate high-frequency strategy profitability.

## Decisions

### 1. Exact `Decimal` Arithmetic & Single Rounding Helper (`money()`)
- All monetary inputs (`turnover`, `entry`, `exit`, `ref_price`, `tick_size`) and outputs (`Charges`, `NetPnl`, `fill_price`) use `decimal.Decimal` — never binary `float`.
- Each statutory component (`brokerage`, `stt`, `exchange`, `sebi`, `stamp`, `gst`) is rounded to paise (`0.01 INR`) via a single helper `money()` using `ROUND_HALF_UP`.

### 2. Per-Order Brokerage Cap (`min(0.03%, ₹20)`)
- Discount brokers in India (Zerodha/Upstox/Dhan-style pricing) charge `min(0.03% of turnover, ₹20)` **per executed order** (not per partial fill or uncapped percentage).
- Modeling uncapped percentage brokerage would drastically overstate costs on large orders and distort position-sizing comparisons.

### 3. GST Base
- Under Indian GST rules for securities broking, 18% GST applies strictly to service fees: `(brokerage + exchange_txn + SEBI_turnover_fee)`.
- Statutory taxes (`STT` and `Stamp Duty`) are **excluded** from the GST base.

### 4. Dated YAML Configuration (`engine/costs/config.yaml`)
- Rates are externalized in `engine/costs/config.yaml` with `version` and `effective_from` fields so historical or future budget-day rate changes can be swapped per backtest without modifying Python logic.
- Backtests default to the current `DEFAULT_COST_CONFIG` and accept an explicit `CostConfig` override.

## Consequences

### Positive
- Zero floating-point drift across repeated runs.
- Clear separation of concerns (`costs` has zero dependency on `sdk` or `sandbox`).

### Negative / Trade-offs
- `Decimal` arithmetic is slower than raw `float64` in tight loops; vectorized backtests should convert only after fill/charge boundaries or batch at order events.
