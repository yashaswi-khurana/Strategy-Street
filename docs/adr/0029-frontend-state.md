# ADR 0029: Frontend State Management & Intent-Based WebSocket Architecture

- **Status:** Accepted
- **Date:** 2026-11-29
- **Milestone:** 5 — Frontend (SS-029)

## Context

The Angular 18 application shell must coordinate shared UI state (selected stock, active timeframe, loading indicators, error toasts, and dev auth token) across lazy-loaded feature routes (`/chart`, `/strategies`, `/backtests`, `/paper`, `/analytics`, `/settings`) while maintaining a resilient, multiplexed WebSocket connection to `/ws/market-stream` (SS-012).

Using a heavy global store such as NgRx for this scope adds action/reducer/effect boilerplate for state that is mostly local or URL-driven. At the same time, letting individual components call raw `WebSocket.send` for `SUBSCRIBE_VIEW` / `UNSUBSCRIBE_VIEW` creates race conditions when users switch symbols, timeframes, or routes rapidly.

## Decision

### 1. Angular Signals + URL-Synced Stores (`core/state`)

- **`StockStore` and `TimeframeStore`** use Angular `signal` and `computed` primitives with `ActivatedRoute.queryParams` and `Router.navigate(..., { queryParamsHandling: 'merge' })`. Selecting a symbol or timeframe updates the URL (`?symbol=INFY&tf=15m`), making chart links directly shareable and bookmarkable.
- **`UiStore`** manages transient notifications (`toasts`), HTTP in-flight request count (`isLoading`), sidebar state, and the development Bearer token (`devToken`) without external state libraries.
- All components use `ChangeDetectionStrategy.OnPush` and strict TypeScript (`strict: true`, `noUncheckedIndexedAccess: true`, zero `any`).

### 2. Declarative Intent-Based WebSocket (`core/ws/MarketStreamService`)

- Components never touch the raw `WebSocket`. Instead, they declare what they want via `stream.watch(stock, tf, strategyId?)` (or `watchSlot(slotId, ...)` for independent panes).
- `MarketStreamService` diffs the desired intent set against currently subscribed symbols and emits the minimal `UNSUBSCRIBE_VIEW` / `SUBSCRIBE_VIEW` frames, deduplicating repeated calls for the same symbol and timeframe.
- **Resilience & Self-Healing:**
  - Exponential backoff with jitter on unexpected disconnects, automatically replaying the full active intent set on reconnect.
  - `visibilitychange` listener pauses the socket when the tab is hidden and resumes within 1s when visible again.
  - Application-level `PING` heartbeat watchdog closes stalled sockets to force recovery.
  - Monotonic `seq` gap detection transitions `connectionState` to `degraded`, surfaces a header banner, and re-requests a `SNAPSHOT` for active intents; receiving `SNAPSHOT` clears the `degraded` state back to `live`.

### 3. OpenAPI-Generated API Client & Interceptors (`core/api`)

- `ng-openapi-gen` generates typed models and operation functions from `contracts/openapi.yaml` via `make web-api`.
- Functional `HttpInterceptorFn`s handle base URL resolution, `X-Request-Id` propagation + dev Bearer token injection, `ErrorEnvelope` → `UiStore` toast mapping (logging `request_id`), and `401` → auth redirect hook.

## Consequences

- **Positive:** Zero NgRx boilerplate, shareable URLs out of the box, no duplicate or orphaned WebSocket subscriptions, and strict type alignment with `contracts/openapi.yaml` and `docs/contracts/market-stream.md`.
- **Negative / Future Work:** When real user authentication is introduced, the dev token injector in `SettingsPageComponent` and `AUTH_REDIRECT_HANDLER` will be replaced by the production OAuth/OIDC flow.
