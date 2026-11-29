package feed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

// Client manages a single resilient WebSocket connection to Upstox Market Data Feed V3.
type Client struct {
	authorizeURL string
	httpClient   *http.Client
	tokens       TokenProvider
	logger       *slog.Logger
	metrics      *Metrics
	pongTimeout  time.Duration
	minBackoff   time.Duration
	maxBackoff   time.Duration
	now          func() time.Time

	ticks   chan Tick
	writeCh chan controlReq

	subMu sync.RWMutex
	subs  map[string]Mode

	lifecycleMu sync.Mutex
	started     bool
	cancel      context.CancelFunc
	stopCh      chan struct{}
	wg          sync.WaitGroup
}

// NewClient validates cfg and returns a configured Market Data Feed V3 Client.
func NewClient(cfg Config) (*Client, error) {
	if cfg.Tokens == nil {
		return nil, fmt.Errorf("%w: token provider is required", ErrInvalidConfig)
	}

	authURL := cfg.AuthorizeURL
	if authURL == "" {
		authURL = defaultAuthorizeURL
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}
	tickBuf := cfg.TickBuffer
	if tickBuf <= 0 {
		tickBuf = defaultTickBuffer
	}
	pongTimeout := cfg.PongTimeout
	if pongTimeout <= 0 {
		pongTimeout = defaultPongTimeout
	}
	minBackoff := cfg.MinBackoff
	if minBackoff <= 0 {
		minBackoff = defaultMinBackoff
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}
	if maxBackoff < minBackoff {
		maxBackoff = minBackoff
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Client{
		authorizeURL: authURL,
		httpClient:   httpClient,
		tokens:       cfg.Tokens,
		logger:       logger,
		metrics:      metrics,
		pongTimeout:  pongTimeout,
		minBackoff:   minBackoff,
		maxBackoff:   maxBackoff,
		now:          nowFn,
		ticks:        make(chan Tick, tickBuf),
		writeCh:      make(chan controlReq, 256),
		subs:         make(map[string]Mode),
		stopCh:       make(chan struct{}),
	}, nil
}

// Connect authorizes and dials the WebSocket feed, then runs the reconnect supervisor until ctx is canceled or Close is called.
func (c *Client) Connect(ctx context.Context) error {
	c.lifecycleMu.Lock()
	if c.started {
		c.lifecycleMu.Unlock()
		return errors.New("feed: already connected")
	}

	conn, err := c.authorizeAndDial(ctx)
	if err != nil {
		c.lifecycleMu.Unlock()
		return err
	}
	if err := c.replaySubscriptions(ctx, conn); err != nil {
		_ = conn.CloseNow()
		c.lifecycleMu.Unlock()
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	c.started = true
	c.wg.Add(1)
	c.lifecycleMu.Unlock()

	c.metrics.setConnected(true)
	go c.supervise(runCtx, conn)
	return nil
}

// Close shuts down the feed client and waits for all goroutines to exit.
func (c *Client) Close() {
	c.lifecycleMu.Lock()
	cancel := c.cancel
	c.cancel = nil
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
	}
	c.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

// Ticks returns the receive-only channel of decoded market ticks.
func (c *Client) Ticks() <-chan Tick {
	return c.ticks
}

// Metrics returns the client's metrics collector.
func (c *Client) Metrics() *Metrics {
	return c.metrics
}

// Connected reports whether the WebSocket is currently connected.
func (c *Client) Connected() bool {
	return c.metrics.Connected()
}

// Subscriptions returns a snapshot of the current instrument -> Mode subscription map.
func (c *Client) Subscriptions() map[string]Mode {
	c.subMu.RLock()
	defer c.subMu.RUnlock()
	out := make(map[string]Mode, len(c.subs))
	for k, v := range c.subs {
		out[k] = v
	}
	return out
}

// Subscribe subscribes to keys with the given mode and records them for automatic reconnect replay.
func (c *Client) Subscribe(ctx context.Context, keys []string, mode Mode) error {
	if !mode.valid() {
		return fmt.Errorf("%w: %q", ErrInvalidMode, mode)
	}
	if len(keys) == 0 {
		return nil
	}

	c.subMu.Lock()
	for _, k := range keys {
		if k != "" {
			c.subs[k] = mode
		}
	}
	c.subMu.Unlock()

	return c.enqueueControl(ctx, controlMessage{
		GUID:   uuid.NewString(),
		Method: string(methodSubscribe),
		Data: controlData{
			Mode:           string(mode),
			InstrumentKeys: append([]string(nil), keys...),
		},
	})
}

// Unsubscribe removes keys from the active subscription set and sends an unsub control frame.
func (c *Client) Unsubscribe(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}

	c.subMu.Lock()
	for _, k := range keys {
		delete(c.subs, k)
	}
	c.subMu.Unlock()

	return c.enqueueControl(ctx, controlMessage{
		GUID:   uuid.NewString(),
		Method: string(methodUnsubscribe),
		Data: controlData{
			InstrumentKeys: append([]string(nil), keys...),
		},
	})
}

// ChangeMode updates the subscription mode for keys and sends a change_mode control frame.
func (c *Client) ChangeMode(ctx context.Context, keys []string, mode Mode) error {
	if !mode.valid() {
		return fmt.Errorf("%w: %q", ErrInvalidMode, mode)
	}
	if len(keys) == 0 {
		return nil
	}

	c.subMu.Lock()
	for _, k := range keys {
		if k != "" {
			c.subs[k] = mode
		}
	}
	c.subMu.Unlock()

	return c.enqueueControl(ctx, controlMessage{
		GUID:   uuid.NewString(),
		Method: string(methodChangeMode),
		Data: controlData{
			Mode:           string(mode),
			InstrumentKeys: append([]string(nil), keys...),
		},
	})
}

func (c *Client) enqueueControl(ctx context.Context, msg controlMessage) error {
	req := controlReq{
		msg:  msg,
		done: make(chan error, 1),
	}

	select {
	case c.writeCh <- req:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopCh:
		return ErrClosed
	}

	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.stopCh:
		return ErrClosed
	}
}

func (c *Client) authorizeAndDial(ctx context.Context) (*websocket.Conn, error) {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("feed: get token: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.authorizeURL, nil)
	if err != nil {
		return nil, fmt.Errorf("feed: build authorize request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("feed: authorize request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("feed: read authorize response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("feed: authorize status %d: %s", resp.StatusCode, string(body))
	}

	var authResp authorizeResponse
	if err := json.Unmarshal(body, &authResp); err != nil {
		return nil, fmt.Errorf("feed: decode authorize response: %w", err)
	}
	wsURL := authResp.Data.AuthorizedRedirectURI
	if wsURL == "" {
		return nil, errors.New("feed: authorize response missing authorized_redirect_uri")
	}

	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + token},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("feed: dial %s: %w", wsURL, err)
	}
	conn.SetReadLimit(defaultReadLimit)
	return conn, nil
}

func (c *Client) supervise(ctx context.Context, initialConn *websocket.Conn) {
	defer c.wg.Done()
	defer c.metrics.setConnected(false)
	defer close(c.ticks)

	conn := initialConn
	attempt := 0
	isReconnect := false

	for {
		connectedAt := c.now()
		c.metrics.setConnected(true)
		c.runConnection(ctx, conn, isReconnect)
		c.metrics.setConnected(false)
		c.drainWriteCh()

		if ctx.Err() != nil {
			return
		}

		if c.now().Sub(connectedAt) >= c.minBackoff {
			attempt = 0
		} else {
			attempt++
		}

		for {
			c.metrics.incReconnects()
			wait := c.backoffWithJitter(attempt)
			c.logger.Warn("feed disconnected, scheduling reconnect", "attempt", attempt, "backoff", wait)

			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}

			c.drainWriteCh()
			newConn, err := c.authorizeAndDial(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				c.logger.Error("feed reconnect failed", "attempt", attempt, "error", err)
				attempt++
				continue
			}
			conn = newConn
			isReconnect = true
			break
		}
	}
}

func (c *Client) runConnection(ctx context.Context, conn *websocket.Conn, replay bool) {
	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	var connWG sync.WaitGroup

	// Ensure blocked Read/Write unblocks immediately on cancellation.
	connWG.Add(1)
	go func() {
		defer connWG.Done()
		<-connCtx.Done()
		_ = conn.CloseNow()
	}()

	// Single writer goroutine owns all writes to conn (including reconnect replay).
	connWG.Add(1)
	go func() {
		defer connWG.Done()
		defer connCancel()
		c.writeLoop(connCtx, conn, replay)
	}()

	// Watchdog pings periodically to detect half-open connections.
	if c.pongTimeout > 0 {
		connWG.Add(1)
		go func() {
			defer connWG.Done()
			c.watchdogLoop(connCtx, conn, connCancel)
		}()
	}

	// Reader runs on this goroutine until error or cancellation.
	c.readLoop(connCtx, conn)
	connCancel()
	connWG.Wait()
}

func (c *Client) writeLoop(ctx context.Context, conn *websocket.Conn, replay bool) {
	if replay {
		if err := c.replaySubscriptions(ctx, conn); err != nil {
			if ctx.Err() == nil {
				c.logger.Error("feed subscription replay failed", "error", err)
			}
			return
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case req := <-c.writeCh:
			err := writeControlJSON(ctx, conn, req.msg)
			req.done <- err
			if err != nil {
				if ctx.Err() == nil {
					c.logger.Error("feed control write failed", "method", req.msg.Method, "error", err)
				}
				return
			}
		}
	}
}

func (c *Client) replaySubscriptions(ctx context.Context, conn *websocket.Conn) error {
	snapshot := c.Subscriptions()
	if len(snapshot) == 0 {
		return nil
	}

	byMode := make(map[Mode][]string)
	for key, mode := range snapshot {
		byMode[mode] = append(byMode[mode], key)
	}

	for mode, keys := range byMode {
		msg := controlMessage{
			GUID:   uuid.NewString(),
			Method: string(methodSubscribe),
			Data: controlData{
				Mode:           string(mode),
				InstrumentKeys: keys,
			},
		}
		if err := writeControlJSON(ctx, conn, msg); err != nil {
			return err
		}
	}
	return nil
}

func writeControlJSON(ctx context.Context, conn *websocket.Conn, msg controlMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal control frame: %w", err)
	}
	return conn.Write(ctx, websocket.MessageBinary, payload)
}

func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn) {
	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				c.logger.Warn("feed read error", "error", err)
			}
			return
		}

		// Vendor sends {"type":"heartbeat"} as text frames; ignore without error.
		if msgType == websocket.MessageText {
			continue
		}

		recvTS := c.now().UTC()
		ticks, err := decodeFrame(data, recvTS, c.shouldAcceptKey)
		if err != nil {
			c.metrics.incMalformed()
			c.logger.Warn("feed malformed binary frame", "error", err)
			continue
		}

		for _, tick := range ticks {
			c.metrics.incTicks(tick.Mode)
			if !tick.ExchangeTS.IsZero() {
				c.metrics.observeLag(recvTS.Sub(tick.ExchangeTS))
			}

			select {
			case c.ticks <- tick:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (c *Client) watchdogLoop(ctx context.Context, conn *websocket.Conn, connCancel context.CancelFunc) {
	interval := c.pongTimeout / 2
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, interval)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					c.logger.Warn("feed ping timeout", "error", err)
				}
				connCancel()
				return
			}
		}
	}
}

func (c *Client) shouldAcceptKey(key string) bool {
	c.subMu.RLock()
	defer c.subMu.RUnlock()
	if len(c.subs) == 0 {
		return true
	}
	_, ok := c.subs[key]
	return ok
}

func (c *Client) drainWriteCh() {
	for {
		select {
		case req := <-c.writeCh:
			req.done <- nil
		default:
			return
		}
	}
}

func (c *Client) backoffWithJitter(attempt int) time.Duration {
	shift := attempt
	if shift < 0 {
		shift = 0
	}
	if shift > 10 {
		shift = 10
	}
	base := c.minBackoff << shift
	if base > c.maxBackoff || base <= 0 {
		base = c.maxBackoff
	}
	half := base / 2
	if half <= 0 {
		return base
	}
	jittered := half + time.Duration(rand.Int64N(int64(half)+1))
	if jittered > c.maxBackoff {
		return c.maxBackoff
	}
	return jittered
}
