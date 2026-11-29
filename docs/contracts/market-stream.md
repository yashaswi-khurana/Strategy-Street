# WebSocket Contract: `/ws/market-stream`

Multiplexed real-time market data, candle, indicator, backfill progress, and paper-trade stream between the Go API (`internal/httpapi/ws`) and the Angular frontend.

## Connection & Authentication

- **Endpoint:** `GET /ws/market-stream` (WebSocket upgrade)
- **Authentication:** Optional `AuthFunc` hook. When enabled (`BearerOrQueryAuth`), clients must provide either:
  - Header: `Authorization: Bearer <token>`
  - Query parameter: `?token=<token>`
  - Unauthorized requests are rejected with `401 Unauthorized` before upgrade.
- **Per-User Connection Limit:** Configurable (`MaxConnsPerUser`, default `5`). Exceeding the limit returns `429 Too Many Requests`.
- **Keepalive:** Server sends WebSocket `PING` control frames every `PingInterval` (default `30s`) and expects a `PONG` within `PongTimeout` (default `10s`). Clients may also send JSON `PING` messages.

---

## Ordering, Rooms & Backpressure

- **Rooms:** Keyed by `stockID`. Multiple timeframes for the same symbol share one vendor feed subscription via `internal/marketdata/submgr` (with a `30s` idle linger before vendor `Unsubscribe`).
- **Sequence Numbers:** Every server → client frame carries a per-connection monotonic `seq` (`uint64`, starting at `1`) and UTC timestamp `ts` (`RFC3339Nano`) for gap detection.
- **Snapshot-then-Stream Guarantee:** On `SUBSCRIBE_VIEW`, the hub atomically registers the connection in the stock room and enqueues `SNAPSHOT` from the ring buffer before releasing the lock. Live `CANDLE` frames for that symbol are guaranteed to have `seq > snapshot.seq`.
- **Backpressure & Slow Consumers:**
  - Per-connection reliable queue: `256` frames (`SNAPSHOT`, `CANDLE`, `TRADE`, `INDICATOR`, `BACKFILL_PROGRESS`, `ERROR`, `PONG`) — never dropped for healthy clients.
  - `TICK` frames are **coalesced** per `stockID` (latest tick overwrites unread tick; increments `ws_dropped_total{type="TICK"}`).
  - Clients that stall on writes or overflow queues are disconnected with `reason=slow_consumer` (WebSocket close code `1008`).

---

## Client → Server Messages

### `SUBSCRIBE_VIEW`

Subscribes the connection to a symbol's live stream and requests an initial ring-buffer `SNAPSHOT`.

```json
{
  "type": "SUBSCRIBE_VIEW",
  "stock": "TCS",
  "tf": "5m",
  "strategy_id": "strat-ema-cross"
}
```

> Note: `"event"` is accepted as a legacy alias when `"type"` is omitted.

### `UNSUBSCRIBE_VIEW`

Leaves the symbol's room and releases the connection's `view` reference in `submgr`.

```json
{
  "type": "UNSUBSCRIBE_VIEW",
  "stock": "TCS"
}
```

### `PING`

Application-level keepalive probe; server replies with `PONG`.

```json
{
  "type": "PING"
}
```

---

## Server → Client Frames

Every frame shares the base envelope:

```json
{
  "type": "<FRAME_TYPE>",
  "seq": 42,
  "ts": "2026-11-29T03:45:01.123456Z"
}
```

### `SNAPSHOT`

Sent immediately upon `SUBSCRIBE_VIEW`. Contains buffered closed candles in ascending `bucket_time` order (capped by `SnapshotLimit`, default `300`).

```json
{
  "type": "SNAPSHOT",
  "seq": 1,
  "ts": "2026-11-29T03:45:00.012Z",
  "stock": "TCS",
  "tf": "5m",
  "candles": [
    {
      "stock_id": 1,
      "bucket_time": "2026-11-29T03:40:00Z",
      "open": "3500.0000",
      "high": "3512.5000",
      "low": "3498.0000",
      "close": "3510.2500",
      "volume": 12450
    }
  ]
}
```

### `CANDLE`

Emitted when a bar closes on the aggregator `EventBus`.

```json
{
  "type": "CANDLE",
  "seq": 2,
  "ts": "2026-11-29T03:45:00.050Z",
  "stock": "TCS",
  "tf": "1m",
  "candle": {
    "stock_id": 1,
    "bucket_time": "2026-11-29T03:44:00Z",
    "open": "3510.2500",
    "high": "3515.0000",
    "low": "3509.0000",
    "close": "3514.0000",
    "volume": 3200
  }
}
```

### `TICK`

Real-time market tick (coalesced per symbol under backpressure).

```json
{
  "type": "TICK",
  "seq": 3,
  "ts": "2026-11-29T03:45:01.200Z",
  "stock": "TCS",
  "ltp": 3514.5,
  "volume": 150,
  "oi": 0
}
```

### `INDICATOR`

Strategy indicator overlay value produced for a symbol.

```json
{
  "type": "INDICATOR",
  "seq": 4,
  "ts": "2026-11-29T03:45:01.250Z",
  "stock": "TCS",
  "name": "ema_20",
  "strategy_id": "strat-ema-cross",
  "value": { "ema": 3508.42 }
}
```

### `TRADE`

Paper-trading execution event broadcast via `Hub.Broadcast(stockID, frame)`.

```json
{
  "type": "TRADE",
  "seq": 5,
  "ts": "2026-11-29T03:45:02.000Z",
  "stock": "TCS",
  "trade": {
    "order_id": "ord-1",
    "side": "BUY",
    "qty": 10,
    "price": 3514.5
  }
}
```

### `BACKFILL_PROGRESS`

Progress update for an active on-demand candle backfill.

```json
{
  "type": "BACKFILL_PROGRESS",
  "seq": 6,
  "ts": "2026-11-29T03:45:02.500Z",
  "stock": "TCS",
  "tf": "5m",
  "backfill": {
    "bars_fetched": 120,
    "bars_expected": 300,
    "status": "running"
  }
}
```

### `ERROR`

Non-fatal protocol or subscription error.

```json
{
  "type": "ERROR",
  "seq": 7,
  "ts": "2026-11-29T03:45:03.000Z",
  "error": {
    "code": "symbol_not_found",
    "message": "unknown stock symbol \"UNKNOWN\""
  }
}
```

### `PONG`

Reply to client `PING`.

```json
{
  "type": "PONG",
  "seq": 8,
  "ts": "2026-11-29T03:45:04.000Z"
}
```

---

## Future Work: Multi-Node Fan-Out

The current `MarketHub` operates as a single-node in-memory hub. For horizontal scaling across multiple API instances, `Hub.Broadcast(stockID, msg)` is defined behind the `Hub` interface so a Redis pub/sub fan-out layer can wrap or implement `Broadcast` without changing callers.
