# Load Scenarios & Budgets

Run against a local API (`make up` or `make api` + engine):

```bash
API_URL=http://localhost:8080 k6 run tests/load/chart_scroll.js
API_URL=http://localhost:8080 k6 run tests/load/scroll_cache_hit.js
API_URL=http://localhost:8080 k6 run tests/load/cold_backtest_burst.js
```

Environment knobs: `SYMBOL`, `TIMEFRAME`, `VUS`, `DURATION`, `STRATEGY_VERSION_ID`
(cold burst auto-selects the first strategy when unset).

## Budgets

| Scenario | Budget |
|---|---|
| `chart_scroll.js` | `candle_fetch_ms` p95 < **400 ms**; **0** 5xx; checks > 99% |
| `scroll_cache_hit.js` | `cache_scroll_ms` p95 < **150 ms**; vendor request delta **0** after warm-up (cache hit); checks > 99% |
| `cold_backtest_burst.js` | `cold_backtest_start_ms` p95 < **3000 ms**; accepted (200/201/202); 0 5xx |

Vendor call counts are read from `upstox_historical_requests_total` before and
after each scenario and exported as the `vendor_requests` / `vendor_delta` k6
gauges. A cache-hit run must not increase vendor calls; a scroll run should
issue at most one vendor fetch per unique window.

The server cache is configured with `CANDLE_CACHE_TTL` (default `30s`) and
`CANDLE_CACHE_MAX_ENTRIES` (default `512`). Keep the cache-hit scenario inside
the TTL window.
