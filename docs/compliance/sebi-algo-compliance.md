# SEBI Retail Algo Compliance Checklist (SS-055)

**Status:** Parked / paper-only. **Last reviewed:** 2026-12-04.
**Rule:** no live capital until every item below is signed off by a human.

## Primary sources

- SEBI circular SEBI/HO/MIRSD/MIRSD-PoD/P/CIR/2025/0000013, 4 Feb 2025,
  “Safer participation of retail investors in Algorithmic trading”:
  <https://www.sebi.gov.in/legal/circulars/feb-2025/safer-participation-of-retail-investors-in-algorithmic-trading_91614.html>
- NSE circular 471/2025 / NSE/INVG/67858 (operational details):
  <https://nsearchives.nseindia.com/content/circulars/INVG67858.pdf>
- SEBI 2012 algo guidelines (CIR/MRD/DP/09/2012) remain the baseline.

> Rules and broker policies change. Re-verify every claim before a launch and
> update the date above.

## Checklist

| # | Requirement | Current state | Owner | Evidence / open question |
|---|-------------|---------------|-------|--------------------------|
| 1 | Static IP registered with the broker for API access | **Not implemented** | Platform/infra | Requires deployment on a fixed egress IP; local/dev has no static IP. Confirm primary + secondary IP process per broker. |
| 2 | Exchange Algo ID on every algo order | **Interface only** (`OrderIntent.AlgoID`) | Backend | Broker/exchange assigns the ID after approval; confirm whether it is per-strategy or per-order. |
| 3 | Broker approval / empanelment of the algo or provider | **Not started** | Product/legal | Retail self-developed algos vs empanelled provider route; confirm which applies. |
| 4 | 2FA for API login | **Not implemented** | Auth | Existing Upstox OAuth token flow is paper/data only; broker API 2FA flow needs review. |
| 5 | Kill switch | **Implemented** (`broker.KillSwitch`) | Backend | Process-local today; production must be shared/durable and operator-accessible. |
| 6 | White-box disclosure of strategy logic | **Partial** | Product/legal | We can export strategy source/params; confirm the disclosure format the broker requires. |
| 7 | Audit ledger for every order intent/outcome | **Implemented** (`order_audit` + `AuditLedger`) | Backend | Migration + in-memory test ledger exist; production store wiring is pending. |
| 8 | No black-box / unaudited AI claims | **Policy** | Product | Calibration and gate reports are shown; never market a score as guaranteed accuracy. |
| 9 | Rate limits, order throttles, error handling | **Not implemented for live** | Backend | Reuse Upstox historical rate-limit patterns; define per-broker budgets. |
| 10 | Terms/disclaimer: model risk, no guaranteed returns, paper-first | **Drafted** below | Product/legal | Legal review required. |

## Code boundary

`api/internal/broker` defines the only `Executor` boundary:

- `PaperExecutor` is the only wired implementation. It records a
  `paper_acknowledged` result and never leaves the process.
- `NewLiveExecutor` requires **all** of: `AllowLive=true`, non-empty
  credentials, and a disengaged `KillSwitch`. Even when all gates are open this
  build returns `ErrLiveDisabled` because no vendor adapter ships.
- Every intent/result can be written to `AuditLedger`; the Postgres schema is
  `db/migrations/0022_order_audit.{up,down}.sql`.
- A test asserts live execution is disabled by default and cannot be constructed
  with credentials alone.

## Threat model (model/API abuse)

- **Credential exfiltration:** credentials are never logged or stored in the
  audit ledger; only presence is checked. Use a secret manager in production.
- **Model/artifact tampering:** model loads verify SHA-256 (SS-052) and fail
  closed.
- **Runaway orders:** kill switch + bounded order validation + rate limits
  (pending) + audit ledger.
- **Prompt/strategy injection:** strategy source is sandboxed (SS-015) and the
  broker boundary only accepts typed `OrderIntent`s.
- **Insider/manual override:** every stage/order change is audited.

## Open questions (block live launch)

1. Which broker/API plan supports retail algo orders with static IP + Algo ID?
2. Is empanelment required for a self-developed strategy, or only for a
   third-party algo provider?
3. What is the exact Algo ID lifecycle (request, rotate, revoke)?
4. Durable kill-switch design across processes/regions.
5. Legal sign-off on the disclaimer and model-risk language.

## Terms / disclaimer copy (draft)

> Strategy Street is a research and paper-trading platform. It does not provide
> investment advice and does not guarantee returns. ML confidence scores are
> calibrated estimates, not predictions of future profit; every model can be
> wrong and can lose money. Backtests and shadow results are simulations and may
> not reflect live slippage, liquidity, gaps, or costs. Live trading is disabled
> by default and requires explicit compliance sign-off. You are responsible for
> your own decisions and for complying with SEBI and your broker’s rules.
