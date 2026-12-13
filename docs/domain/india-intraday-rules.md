# Indian Intraday (MIS) Rules — Backtest Model

Reference for the `product` backtest option (`intraday` vs `investment`).
Statutory rates live in `engine/costs/config.yaml`; see `indian-costs.md`.

## Trading rules modelled

| Rule | Intraday (`intraday`) | Investment (`investment`) |
| --- | --- | --- |
| Holding period | Same trading day only | Overnight / multi-day |
| Session | NSE 09:15–15:30 IST | Same |
| Auto square-off | Every open position closed on the last bar of its IST day | None |
| Entries on the day's last bar | Discarded (cannot enter and settle) | Allowed |
| Short selling | Allowed on `SELL` signals (sell first, buy back same day) | Not allowed |
| Delivery | None (net position returns to zero daily) | Delivery, T+1 |
| Statutory segment | `equity_intraday` | `equity_delivery` |

Naked short selling (selling without owning and failing to deliver) is not
permitted in India; intraday short positions must be bought back before the
session ends. This model therefore never carries a short overnight.

## Costs (NSE cash, 2026-01-01 schedule)

| Component | Intraday | Delivery |
| --- | --- | --- |
| Brokerage | `min(0.03% turnover, ₹20)` per order | Same |
| STT | `0.025%` on **SELL** only | `0.1%` on buy and sell |
| Exchange txn | `0.00297%` both legs | Same |
| SEBI | `₹10 / crore` | Same |
| Stamp duty | `0.003%` on **BUY** only | `0.015%` on buy only |
| GST | `18%` of (brokerage + exchange + SEBI) | Same |

## Not modelled (explicit limitations)

- MIS leverage / peak margin: `mis_leverage` stays at `1x`.
- Borrow fees and margin interest for short positions
  (`short_margin_and_borrow_not_modeled`).
- Broker square-off cut-off (~15:20 IST): the backtest closes at the last
  bar's close instead (`intraday_session_close`). Upgrade when a broker
  cut-off clock or finer bars are used.
- Intraday square-off penalties.

## Sources

- Groww, "What is Intraday Trading?" — same-day square-off, no delivery, short
  selling used intraday: <https://groww.in/p/intraday-trading>
- Zerodha, "Charges" — equity intraday vs delivery STT, stamp duty, GST:
  <https://zerodha.com/charges/>
