package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/marketdata/submgr"
	"github.com/strategy-street/api/internal/store/candles"
)

const (
	defaultMaxConnsPerUser   = 5
	defaultQueueSize         = 256
	defaultMaxOverflows      = 16
	defaultMaxTickOverflows  = 256
	defaultSnapshotLimit     = 300
	defaultPingInterval      = 30 * time.Second
	defaultPongTimeout       = 10 * time.Second
	defaultWriteTimeout      = 5 * time.Second
	defaultWriteStallTimeout = 2 * time.Second
	defaultReadLimit         = 64 << 10 // 64 KiB for client control frames
)

// BearerOrQueryAuth extracts a token from "Authorization: Bearer <token>" or "?token=<token>"
// and validates it using validate.
func BearerOrQueryAuth(validate func(token string) (userID string, err error)) AuthFunc {
	return func(r *http.Request) (string, error) {
		var token string
		if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
			if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
				token = strings.TrimSpace(authz[7:])
			}
		}
		if token == "" {
			token = strings.TrimSpace(r.URL.Query().Get("token"))
		}
		if token == "" {
			return "", errors.New("missing auth token")
		}
		return validate(token)
	}
}

// MarketHub implements Hub for /ws/market-stream on a single node.
// Multi-node fan-out (e.g. Redis pub/sub) is out of scope here and can wrap Hub.Broadcast later.
type MarketHub struct {
	subMgr             SubManager
	stocks             StockResolver
	snapshots          SnapshotProvider
	bus                *agg.EventBus
	auth               AuthFunc
	maxConnsPerUser    int
	queueSize          int
	maxOverflows       int
	maxTickOverflows   int
	snapshotLimit      int
	pingInterval       time.Duration
	pongTimeout        time.Duration
	writeTimeout       time.Duration
	writeStallTimeout  time.Duration
	insecureSkipOrigin bool
	logger             *slog.Logger
	metrics            *Metrics

	mu           sync.RWMutex
	conns        map[string]*clientConn
	userConns    map[string]int
	rooms        map[int32]map[*clientConn]candles.Timeframe
	stockSymbols map[int32]string
	closed       bool

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewMarketHub creates a new MarketHub.
func NewMarketHub(cfg Config) (*MarketHub, error) {
	if cfg.SubMgr == nil {
		return nil, errors.New("ws: submgr is required")
	}
	if cfg.Stocks == nil {
		return nil, errors.New("ws: stock resolver is required")
	}

	maxConns := cfg.MaxConnsPerUser
	if maxConns <= 0 {
		maxConns = defaultMaxConnsPerUser
	}
	queueSize := cfg.QueueSize
	if queueSize <= 0 {
		queueSize = defaultQueueSize
	}
	maxOverflows := cfg.MaxOverflows
	if maxOverflows <= 0 {
		maxOverflows = defaultMaxOverflows
	}
	maxTickOverflows := cfg.MaxTickOverflows
	if maxTickOverflows <= 0 {
		maxTickOverflows = defaultMaxTickOverflows
	}
	snapshotLimit := cfg.SnapshotLimit
	if snapshotLimit <= 0 {
		snapshotLimit = defaultSnapshotLimit
	}
	pingInterval := cfg.PingInterval
	if pingInterval <= 0 {
		pingInterval = defaultPingInterval
	}
	pongTimeout := cfg.PongTimeout
	if pongTimeout <= 0 {
		pongTimeout = defaultPongTimeout
	}
	writeTimeout := cfg.WriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = defaultWriteTimeout
	}
	writeStallTimeout := cfg.WriteStallTimeout
	if writeStallTimeout <= 0 {
		writeStallTimeout = defaultWriteStallTimeout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}

	return &MarketHub{
		subMgr:             cfg.SubMgr,
		stocks:             cfg.Stocks,
		snapshots:          cfg.Snapshots,
		bus:                cfg.Bus,
		auth:               cfg.Auth,
		maxConnsPerUser:    maxConns,
		queueSize:          queueSize,
		maxOverflows:       maxOverflows,
		maxTickOverflows:   maxTickOverflows,
		snapshotLimit:      snapshotLimit,
		pingInterval:       pingInterval,
		pongTimeout:        pongTimeout,
		writeTimeout:       writeTimeout,
		writeStallTimeout:  writeStallTimeout,
		insecureSkipOrigin: cfg.InsecureSkipOrigin,
		logger:             logger,
		metrics:            metrics,
		conns:              make(map[string]*clientConn),
		userConns:          make(map[string]int),
		rooms:              make(map[int32]map[*clientConn]candles.Timeframe),
		stockSymbols:       make(map[int32]string),
	}, nil
}

// Start subscribes to the aggregator EventBus (if configured) and fans out BarClosed events.
func (h *MarketHub) Start(ctx context.Context) {
	h.mu.Lock()
	if h.closed || h.cancel != nil {
		h.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	h.cancel = cancel
	h.mu.Unlock()

	if h.bus == nil {
		return
	}

	ch, unsub := h.bus.Subscribe(1024)
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		defer unsub()
		for {
			select {
			case <-loopCtx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				c := ev.Candle
				h.Broadcast(ev.StockID, Frame{
					Type:   FrameCandle,
					TS:     time.Now().UTC(),
					TF:     ev.TF,
					Candle: &c,
				})
			}
		}
	}()
}

// Close shuts down the hub, closes all active connections, and waits for background goroutines.
func (h *MarketHub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	cancel := h.cancel
	active := make([]*clientConn, 0, len(h.conns))
	for _, c := range h.conns {
		active = append(active, c)
	}
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, c := range active {
		c.closeWithReason(ReasonServerShutdown)
	}
	h.wg.Wait()
}

// HandleConn upgrades an HTTP request to /ws/market-stream and serves the connection until closed.
func (h *MarketHub) HandleConn(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	userID := "anonymous"
	if h.auth != nil {
		var err error
		userID, err = h.auth(r)
		if err != nil || userID == "" {
			h.metrics.IncDisconnect(ReasonAuthFailed)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		http.Error(w, "service shutting down", http.StatusServiceUnavailable)
		return
	}
	if h.userConns[userID] >= h.maxConnsPerUser {
		h.mu.Unlock()
		h.metrics.IncDisconnect(ReasonConnLimitExceeded)
		http.Error(w, "connection limit exceeded", http.StatusTooManyRequests)
		return
	}
	h.userConns[userID]++
	h.mu.Unlock()

	wsConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: h.insecureSkipOrigin,
	})
	if err != nil {
		h.mu.Lock()
		h.decrementUserConnLocked(userID)
		h.mu.Unlock()
		return
	}
	wsConn.SetReadLimit(defaultReadLimit)

	connCtx, connCancel := context.WithCancel(ctx)
	c := &clientConn{
		id:               uuid.NewString(),
		userID:           userID,
		hub:              h,
		ws:               wsConn,
		ctx:              connCtx,
		cancel:           connCancel,
		reliableCh:       make(chan Frame, h.queueSize),
		latestTicks:      make(map[int32]Frame),
		tickNotify:       make(chan struct{}, 1),
		rooms:            make(map[int32]candles.Timeframe),
		maxOverflows:     h.maxOverflows,
		maxTickOverflows: h.maxTickOverflows,
	}
	c.lastWriteNano.Store(time.Now().UnixNano())

	h.mu.Lock()
	if h.closed {
		h.decrementUserConnLocked(userID)
		h.mu.Unlock()
		connCancel()
		_ = wsConn.Close(websocket.StatusGoingAway, string(ReasonServerShutdown))
		return
	}
	h.conns[c.id] = c
	h.mu.Unlock()

	defer func() {
		connCancel()
		h.removeConn(c)
		h.subMgr.ReleaseAll(submgr.Source{Kind: submgr.SourceView, ID: c.id})

		reason := c.disconnectReason()
		h.metrics.IncDisconnect(reason)
		code := websocket.StatusNormalClosure
		if reason == ReasonSlowConsumer {
			code = websocket.StatusPolicyViolation
		} else if reason == ReasonServerShutdown {
			code = websocket.StatusGoingAway
		}
		_ = wsConn.Close(code, string(reason))
		h.logger.Info("ws client disconnected",
			slog.String("conn_id", c.id),
			slog.String("user_id", c.userID),
			slog.String("reason", string(reason)),
		)
	}()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.writeLoop()
	}()

	c.readLoop()
	wg.Wait()
}

// Broadcast fans out a Frame to every connection subscribed to stockID.
func (h *MarketHub) Broadcast(stockID int32, msg Frame) {
	if msg.TS.IsZero() {
		msg.TS = time.Now().UTC()
	}

	h.mu.RLock()
	room := h.rooms[stockID]
	if len(room) == 0 {
		h.mu.RUnlock()
		return
	}
	if msg.Stock == "" {
		msg.Stock = h.stockSymbols[stockID]
	}
	targets := make([]*clientConn, 0, len(room))
	for c := range room {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		if msg.Type == FrameTick {
			c.enqueueTick(stockID, msg)
		} else {
			c.enqueueReliable(msg)
		}
	}
}

// BroadcastAll fans out a reliable Frame to every active connection on the hub.
func (h *MarketHub) BroadcastAll(msg Frame) {
	if msg.TS.IsZero() {
		msg.TS = time.Now().UTC()
	}

	h.mu.RLock()
	if len(h.conns) == 0 {
		h.mu.RUnlock()
		return
	}
	targets := make([]*clientConn, 0, len(h.conns))
	for _, c := range h.conns {
		targets = append(targets, c)
	}
	h.mu.RUnlock()

	for _, c := range targets {
		c.enqueueReliable(msg)
	}
}

// PublishTick converts an agg.Tick into a FrameTick and broadcasts it to subscribers.
func (h *MarketHub) PublishTick(t agg.Tick) {
	ltp := t.LTP
	vol := t.Volume
	oi := t.OI
	ts := t.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	frame := Frame{
		Type:   FrameTick,
		TS:     ts,
		LTP:    &ltp,
		Volume: &vol,
		OI:     &oi,
	}
	if t.BuyQty > 0 || t.SellQty > 0 {
		buy, sell := t.BuyQty, t.SellQty
		frame.BuyQty = &buy
		frame.SellQty = &sell
	}
	h.Broadcast(t.StockID, frame)
}

// Stats returns point-in-time diagnostics for the hub.
func (h *MarketHub) Stats() HubStats {
	h.mu.RLock()
	activeConns := len(h.conns)
	activeRooms := len(h.rooms)
	h.mu.RUnlock()

	dropped, disconnects := h.metrics.Snapshot()
	return HubStats{
		ActiveConns:     activeConns,
		ActiveRooms:     activeRooms,
		DroppedTotal:    dropped,
		DisconnectTotal: disconnects,
	}
}

func (h *MarketHub) decrementUserConnLocked(userID string) {
	if n := h.userConns[userID]; n <= 1 {
		delete(h.userConns, userID)
	} else {
		h.userConns[userID] = n - 1
	}
}

func (h *MarketHub) removeConn(c *clientConn) {
	h.mu.Lock()
	defer h.mu.Unlock()

	delete(h.conns, c.id)
	h.decrementUserConnLocked(c.userID)
	for stockID := range c.rooms {
		if room, ok := h.rooms[stockID]; ok {
			delete(room, c)
			if len(room) == 0 {
				delete(h.rooms, stockID)
			}
		}
	}
	c.rooms = nil
}

func (h *MarketHub) handleSubscribeView(ctx context.Context, c *clientConn, msg ClientMessage) {
	symbol := strings.ToUpper(strings.TrimSpace(msg.Stock))
	if symbol == "" {
		c.sendError("invalid_symbol", "stock is required")
		return
	}
	tf, err := candles.ParseTimeframe(msg.TF)
	if err != nil {
		c.sendError("invalid_timeframe", fmt.Sprintf("unsupported timeframe %q", msg.TF))
		return
	}

	stockID, err := h.stocks.ResolveSymbol(ctx, symbol)
	if err != nil {
		c.sendError("symbol_not_found", fmt.Sprintf("unknown stock symbol %q", symbol))
		return
	}

	src := submgr.Source{Kind: submgr.SourceView, ID: c.id}
	if err := h.subMgr.Acquire(ctx, src, stockID); err != nil {
		c.sendError("subscribe_failed", "failed to acquire market data subscription")
		return
	}

	// Lock ordering: h.mu -> c.sendMu.
	// Holding both while registering the room and enqueuing SNAPSHOT guarantees
	// SNAPSHOT strictly precedes any live CANDLE broadcast for stockID.
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.stockSymbols[stockID] = symbol
	room, ok := h.rooms[stockID]
	if !ok {
		room = make(map[*clientConn]candles.Timeframe)
		h.rooms[stockID] = room
	}
	room[c] = tf
	if c.rooms != nil {
		c.rooms[stockID] = tf
	}

	var snap []candles.Candle
	if h.snapshots != nil {
		snap = h.snapshots.Snapshot(stockID, tf)
		if h.snapshotLimit > 0 && len(snap) > h.snapshotLimit {
			snap = snap[len(snap)-h.snapshotLimit:]
		}
	}

	c.enqueueReliable(Frame{
		Type:    FrameSnapshot,
		TS:      time.Now().UTC(),
		Stock:   symbol,
		TF:      tf,
		Candles: snap,
	})
	h.mu.Unlock()
}

func (h *MarketHub) handleUnsubscribeView(ctx context.Context, c *clientConn, msg ClientMessage) {
	symbol := strings.ToUpper(strings.TrimSpace(msg.Stock))
	if symbol == "" {
		c.sendError("invalid_symbol", "stock is required")
		return
	}
	stockID, err := h.stocks.ResolveSymbol(ctx, symbol)
	if err != nil {
		c.sendError("symbol_not_found", fmt.Sprintf("unknown stock symbol %q", symbol))
		return
	}

	h.mu.Lock()
	if room, ok := h.rooms[stockID]; ok {
		delete(room, c)
		if len(room) == 0 {
			delete(h.rooms, stockID)
		}
	}
	if c.rooms != nil {
		delete(c.rooms, stockID)
	}
	h.mu.Unlock()

	h.subMgr.Release(submgr.Source{Kind: submgr.SourceView, ID: c.id}, stockID)
}

type clientConn struct {
	id     string
	userID string
	hub    *MarketHub
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	sendMu       sync.Mutex
	reliableCh   chan Frame
	seq          uint64
	overflows    int
	maxOverflows int

	tickMu           sync.Mutex
	latestTicks      map[int32]Frame
	tickNotify       chan struct{}
	tickOverflows    int
	maxTickOverflows int

	lastWriteNano atomic.Int64

	rooms map[int32]candles.Timeframe

	reasonOnce sync.Once
	reason     DisconnectReason
}

func (c *clientConn) closeWithReason(r DisconnectReason) {
	c.reasonOnce.Do(func() {
		c.reason = r
	})
	c.cancel()
}

func (c *clientConn) disconnectReason() DisconnectReason {
	c.reasonOnce.Do(func() {
		c.reason = ReasonClientClosed
	})
	return c.reason
}

func (c *clientConn) sendError(code, message string) {
	c.enqueueReliable(Frame{
		Type:  FrameError,
		TS:    time.Now().UTC(),
		Error: &ErrorPayload{Code: code, Message: message},
	})
}

func (c *clientConn) enqueueReliable(f Frame) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	if c.ctx.Err() != nil {
		return
	}
	select {
	case c.reliableCh <- f:
		c.overflows = 0
	default:
		c.hub.metrics.IncDropped(f.Type)
		c.overflows++
		if c.overflows >= c.maxOverflows {
			c.closeWithReason(ReasonSlowConsumer)
		}
	}
}

func (c *clientConn) enqueueTick(stockID int32, f Frame) {
	c.tickMu.Lock()
	if c.ctx.Err() != nil {
		c.tickMu.Unlock()
		return
	}
	if _, exists := c.latestTicks[stockID]; exists {
		c.hub.metrics.IncDropped(FrameTick)
		c.tickOverflows++
		lastWrite := time.Unix(0, c.lastWriteNano.Load())
		if c.tickOverflows >= c.maxTickOverflows && time.Since(lastWrite) >= c.hub.writeStallTimeout {
			c.latestTicks[stockID] = f
			c.tickMu.Unlock()
			c.closeWithReason(ReasonSlowConsumer)
			return
		}
	}
	c.latestTicks[stockID] = f
	select {
	case c.tickNotify <- struct{}{}:
	default:
	}
	c.tickMu.Unlock()
}

func (c *clientConn) drainTicks() []Frame {
	c.tickMu.Lock()
	if len(c.latestTicks) == 0 {
		c.tickMu.Unlock()
		return nil
	}
	out := make([]Frame, 0, len(c.latestTicks))
	for k, f := range c.latestTicks {
		out = append(out, f)
		delete(c.latestTicks, k)
	}
	c.tickOverflows = 0
	c.tickMu.Unlock()
	return out
}

func (c *clientConn) readLoop() {
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			status := websocket.CloseStatus(err)
			if status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway || errors.Is(err, context.Canceled) {
				c.closeWithReason(ReasonClientClosed)
			} else {
				c.closeWithReason(ReasonReadError)
			}
			return
		}

		var msg ClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			c.sendError("invalid_json", "malformed client message")
			continue
		}

		switch msg.effectiveType() {
		case ClientSubscribeView:
			c.hub.handleSubscribeView(c.ctx, c, msg)
		case ClientUnsubscribeView:
			c.hub.handleUnsubscribeView(c.ctx, c, msg)
		case ClientPing:
			c.enqueueReliable(Frame{
				Type: FramePong,
				TS:   time.Now().UTC(),
			})
		default:
			c.sendError("unknown_message_type", fmt.Sprintf("unsupported message type %q", msg.effectiveType()))
		}
	}
}

func (c *clientConn) writeLoop() {
	pingTicker := time.NewTicker(c.hub.pingInterval)
	defer pingTicker.Stop()

	for {
		// Prioritize reliable frames (SNAPSHOT, CANDLE, TRADE, etc.) before coalesced ticks.
		select {
		case <-c.ctx.Done():
			return
		case f := <-c.reliableCh:
			if !c.writeFrame(f) {
				return
			}
			continue
		default:
		}

		select {
		case <-c.ctx.Done():
			return
		case f := <-c.reliableCh:
			if !c.writeFrame(f) {
				return
			}
		case <-c.tickNotify:
			for _, f := range c.drainTicks() {
				if !c.writeFrame(f) {
					return
				}
			}
		case <-pingTicker.C:
			pingCtx, cancel := context.WithTimeout(c.ctx, c.hub.pongTimeout)
			err := c.ws.Ping(pingCtx)
			cancel()
			if err != nil {
				c.closeWithReason(ReasonPingTimeout)
				return
			}
		}
	}
}

func (c *clientConn) writeFrame(f Frame) bool {
	c.seq++
	f.Seq = c.seq
	if f.TS.IsZero() {
		f.TS = time.Now().UTC()
	}

	payload, err := json.Marshal(f)
	if err != nil {
		return true
	}

	writeCtx, cancel := context.WithTimeout(c.ctx, c.hub.writeTimeout)
	err = c.ws.Write(writeCtx, websocket.MessageText, payload)
	cancel()
	if err != nil {
		if c.ctx.Err() == nil {
			if errors.Is(err, context.DeadlineExceeded) {
				c.closeWithReason(ReasonSlowConsumer)
			} else {
				c.closeWithReason(ReasonWriteError)
			}
		}
		return false
	}
	c.lastWriteNano.Store(time.Now().UnixNano())
	return true
}
