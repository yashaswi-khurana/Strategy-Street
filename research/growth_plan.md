# ₹5,000 growth plan (chosen path: grow capital first)

You chose: keep ₹5,000, run the honest ~1–2%/month strategy, withdraw only
profits, and let savings + returns build the account until ₹500/month is
sustainable. This file is the concrete plan; the evidence is in
`research/strategy_log.md`.

## 1. Why not ₹500/month now

| Capital | At 1%/month | At 2%/month |
|---|---:|---:|
| ₹5,000 | ₹50/month | ₹100/month |
| ₹25,000 | ₹250/month | **₹500/month** |
| ₹50,000 | **₹500/month** | ₹1,000/month |

₹500/month on ₹5,000 is 10%/month, every month, with withdrawals. The tested
edge is 0.1–1%/month depending on period and instrument. Withdrawing ₹500 on
₹5,000 liquidates the account by month 11 even when the strategy is profitable
over the year (section 5.2 of the log).

## 2. Single-stock reality at ₹5,000 (last 12 months, daily 20-SMA timing)

Real data, ₹5,000 start, delivery costs, 1-tick slippage:

| Symbol | End value | 12m return | Max DD | Trades |
|---|---:|---:|---:|---:|
| NIFTYBEES | ₹5,703 | **+14.1%** | 4.5% | 10 |
| SBIN | ₹5,705 | +14.1% | 17.2% | 14 |
| TCS | ₹5,446 | +8.9% | 9.2% | 8 |
| INFY | ₹4,931 | −1.4% | 14.6% | 12 |
| HDFCBANK | ₹4,524 | −9.5% | 22.4% | 10 |
| RELIANCE | ₹3,850 | **−23.0%** | 26.6% | 20 |

The average is positive but the **single-stock dispersion is brutal**: the same
rule lost 23% on RELIANCE and made 14% on NIFTYBEES. Also, NIFTYBEES' +14% was
almost all November (+12.3%); the other 11 months netted +1.8%.

**Recommendation for one instrument: NIFTYBEES (Nippon Nifty 50 ETF).** It has
the lowest drawdown, no single-company blow-up risk, and a price (~₹275) that
lets a ₹5,000 account deploy 18 shares with almost no cash drag. If you want
more return and accept more risk, TCS or SBIN; not RELIANCE/HDFCBANK on this
year's evidence.

## 3. Strategy settings

Use `research/final_strategy.py` (same file, different params):

| Setting | Daily (recommended for growth) | 15m (if you prefer intraday bars) |
|---|---|---|
| Timeframe | `1d` | `15m` |
| `entry_sma` / `exit_sma` | `20` / `20` | `400` / `400` |
| `warmup_bars` | `30` | `410` |
| `stop_atr` | `10` | `10` |
| Mode | long-only, overnight | long-only, overnight |
| Cost segment | equity delivery | equity intraday |

The daily version is the one tested over 12–24 months. The 15m version is the
one tested over the 3 months of real 15m data available. Do not use intraday
square-off.

## 4. Growth path (₹500/month added, no withdrawals)

End-of-month contributions, compounded:

| Months | At 0.5%/mo | At 1%/mo | At 2%/mo |
|---:|---:|---:|---:|
| 12 | ₹11,476 | ₹11,975 | ₹13,047 |
| 24 | ₹18,352 | ₹19,835 | ₹23,253 |
| 36 | ₹25,651 | ₹28,692 | ₹36,197 |
| 48 | ₹33,401 | ₹38,672 | ₹52,612 |
| 60 | ₹41,629 | ₹49,918 | ₹73,431 |
| 72 | ₹50,365 | ₹62,590 | ₹99,834 |

At the conservative 0.5%/month, **₹25k arrives in ~3 years and ₹50k in ~6
years**, with ₹500/month of new savings doing most of the early work. At
1%/month, ₹50k arrives in ~5 years. This is the honest timeline. Returns
accelerate once the base is larger; savings get you there.

## 5. Withdrawal rules (do not skip)

1. **No withdrawal until capital ≥ ₹25,000** (at 2%/month) or **≥ ₹50,000**
   (at 1%/month). Before that, every rupee stays invested.
2. **Withdraw at most the month's realised profit, never principal.** In a
   losing month, withdraw nothing.
3. **Keep a 6-month withdrawal buffer** (₹3,000) outside the trading account.
4. **After any month worse than −5%, pause withdrawals for 3 months.**
5. Re-run the strategy's backtest each quarter; if the 12-month return falls
   below 0%, stop and re-evaluate.

## 6. Risks you are accepting

* A single stock can lose 20–30% in a year (RELIANCE did). The ETF reduces this,
  not eliminates it.
* The year's return was concentrated in one month (November). A year without
  such a month looks like 0–5%.
* The strategy's max drawdown is ~5% (ETF) to ~27% (single stock). Withdrawals
  during a drawdown are what turn a temporary loss into permanent loss.
* Costs and slippage are modelled at 1 tick and delivery STT; illiquid names
  are worse.
* Past performance on one 12-month window is not a guarantee.

## 7. First 90 days

1. Paper-trade the daily strategy on NIFTYBEES for 3 months; compare the
   signals with the backtest.
2. Keep adding ₹500/month; do not withdraw.
3. After 3 months, review the trade log and the drawdown. Only then go live with
   real money, still without withdrawals.
4. Revisit the ₹500/month target when the account crosses ₹25k.

The math is unglamorous: savings first, compounding second, withdrawals last.
That is the only version of this plan that does not end with a zero balance.
