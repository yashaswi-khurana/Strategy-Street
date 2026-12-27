package ws

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/marketdata/submgr"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/upstox/feed"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type mockFeed struct {
	mu         sync.Mutex
	subCalls   [][]string
	unsubCalls [][]string
	active     map[string]feed.Mode
}

func newMockFeed() *mockFeed {
	return &mockFeed{active: make(map[string]feed.Mode)}
}

func (f *mockFeed) Subscribe(_ context.Context, keys []string, mode feed.Mode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subCalls = append(f.subCalls, append([]string(nil), keys...))
	for _, k := range keys {
		f.active[k] = mode
	}
	return nil
}

func (f *mockFeed) Unsubscribe(_ context.Context, keys []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unsubCalls = append(f.unsubCalls, append([]string(nil), keys...))
	for _, k := range keys {
		delete(f.active, k)
	}
	return nil
}

func (f *mockFeed) subCountFor(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.subCalls {
		for _, k := range call {
			if k == key {
				n++
			}
		}
	}
	return n
}

func (f *mockFeed) isActive(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.active[key]
	return ok
}

type mapResolver map[string]struct {
	id  int32
	key string
}

func defaultTestStocks() mapResolver {
	return mapResolver{
		"TCS":      {id: 1, key: "NSE_EQ|INE467B01029"},
		"RELIANCE": {id: 2, key: "NSE_EQ|INE002A01018"},
		"INFY":     {id: 3, key: "NSE_EQ|INE009A01021"},
	}
}

func (m mapResolver) ResolveSymbol(_ context.Context, symbol string) (int32, error) {
	entry, ok := m[strings.ToUpper(symbol)]
	if !ok {
		return 0, errors.New("not found")
	}
	return entry.id, nil
}

func (m mapResolver) InstrumentKey(_ context.Context, stockID int32) (string, error) {
	for _, entry := range m {
		if entry.id == stockID {
			return entry.key, nil
		}
	}
	return "", errors.New("not found")
}

func dialWS(t *testing.T, srv *httptest.Server, token string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/market-stream"
	if token != "" {
		wsURL += "?token=" + token
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	require.NoError(t, err)
	return conn
}

func sendClientMsg(t *testing.T, conn *websocket.Conn, msg ClientMessage) {
	t.Helper()
	b, err := json.Marshal(msg)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, conn.Write(ctx, websocket.MessageText, b))
}

func readFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) Frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := conn.Read(ctx)
	require.NoError(t, err)
	var f Frame
	require.NoError(t, json.Unmarshal(b, &f))
	return f
}

type smallBufListener struct {
	net.Listener
	writeBuf int
}

func (l *smallBufListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.SetWriteBuffer(l.writeBuf)
		}
	}
	return c, err
}

func newTestServer(t *testing.T, cfgMod func(*Config)) (*MarketHub, *submgr.Manager, *mockFeed, *agg.RingBuffer, *agg.EventBus, *httptest.Server) {
	t.Helper()
	ff := newMockFeed()
	stocks := defaultTestStocks()
	mgr, err := submgr.New(submgr.Config{
		Feed:          ff,
		Resolver:      stocks,
		HasLingerZero: true,
	})
	require.NoError(t, err)

	ring := agg.NewRingBuffer(100)
	bus := agg.NewEventBus()

	cfg := Config{
		SubMgr:             mgr,
		Stocks:             stocks,
		Snapshots:          ring,
		Bus:                bus,
		InsecureSkipOrigin: true,
		PingInterval:       10 * time.Second,
		PongTimeout:        2 * time.Second,
		WriteTimeout:       2 * time.Second,
	}
	if cfgMod != nil {
		cfgMod(&cfg)
	}

	hub, err := NewMarketHub(cfg)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	hub.Start(ctx)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws/market-stream", func(w http.ResponseWriter, r *http.Request) {
		hub.HandleConn(r.Context(), w, r)
	})
	srv := httptest.NewUnstartedServer(mux)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv.Listener = &smallBufListener{Listener: ln, writeBuf: 4096}
	srv.Start()

	t.Cleanup(func() {
		cancel()
		hub.Close()
		srv.Close()
		mgr.Close()
	})

	return hub, mgr, ff, ring, bus, srv
}

func TestThreeClientsMultiStockAndSingleVendorSub(t *testing.T) {
	hub, mgr, ff, _, _, srv := newTestServer(t, nil)
	_ = hub

	c1 := dialWS(t, srv, "")
	defer c1.CloseNow()
	c2 := dialWS(t, srv, "")
	defer c2.CloseNow()
	c3 := dialWS(t, srv, "")
	defer c3.CloseNow()

	sendClientMsg(t, c1, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
	sendClientMsg(t, c2, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "5m"})
	sendClientMsg(t, c3, ClientMessage{Type: ClientSubscribeView, Stock: "RELIANCE", TF: "1m"})

	f1 := readFrame(t, c1, 2*time.Second)
	f2 := readFrame(t, c2, 2*time.Second)
	f3 := readFrame(t, c3, 2*time.Second)

	assert.Equal(t, FrameSnapshot, f1.Type)
	assert.Equal(t, "TCS", f1.Stock)
	assert.Equal(t, candles.Timeframe1m, f1.TF)

	assert.Equal(t, FrameSnapshot, f2.Type)
	assert.Equal(t, "TCS", f2.Stock)
	assert.Equal(t, candles.Timeframe5m, f2.TF)

	assert.Equal(t, FrameSnapshot, f3.Type)
	assert.Equal(t, "RELIANCE", f3.Stock)

	assert.Equal(t, 1, ff.subCountFor("NSE_EQ|INE467B01029"), "two clients on TCS must trigger 1 vendor subscribe")
	assert.Equal(t, 1, ff.subCountFor("NSE_EQ|INE002A01018"))

	// Close c1: TCS remains subscribed because c2 is still connected.
	require.NoError(t, c1.Close(websocket.StatusNormalClosure, "done"))
	time.Sleep(30 * time.Millisecond)
	require.NoError(t, mgr.Sweep(context.Background()))
	assert.True(t, ff.isActive("NSE_EQ|INE467B01029"))

	// Close c2: TCS has 0 refs and is unsubscribed on sweep.
	require.NoError(t, c2.Close(websocket.StatusNormalClosure, "done"))
	require.Eventually(t, func() bool {
		_ = mgr.Sweep(context.Background())
		return !ff.isActive("NSE_EQ|INE467B01029")
	}, 2*time.Second, 20*time.Millisecond)
	assert.True(t, ff.isActive("NSE_EQ|INE002A01018"))
}

func testCandle(t *testing.T, stockID int32, bucket time.Time, price float64) candles.Candle {
	t.Helper()
	o, err := candles.Float64ToNumeric(price)
	require.NoError(t, err)
	h, err := candles.Float64ToNumeric(price + 1)
	require.NoError(t, err)
	l, err := candles.Float64ToNumeric(price - 1)
	require.NoError(t, err)
	c, err := candles.Float64ToNumeric(price + 0.5)
	require.NoError(t, err)
	return candles.Candle{
		StockID:    int(stockID),
		BucketTime: bucket,
		Open:       o,
		High:       h,
		Low:        l,
		Close:      c,
		Volume:     1000,
	}
}

func TestSnapshotPrecedesLiveCandleWithMonotonicSeq(t *testing.T) {
	_, _, _, ring, bus, srv := newTestServer(t, nil)

	base := time.Date(2026, 1, 1, 3, 45, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		ring.Push(1, candles.Timeframe1m, testCandle(t, 1, base.Add(time.Duration(i)*time.Minute), 100+float64(i)))
	}

	c := dialWS(t, srv, "")
	defer c.CloseNow()

	sendClientMsg(t, c, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
	snap := readFrame(t, c, 2*time.Second)
	require.Equal(t, FrameSnapshot, snap.Type)
	require.Len(t, snap.Candles, 5)
	for i := 1; i < len(snap.Candles); i++ {
		assert.True(t, snap.Candles[i].BucketTime.After(snap.Candles[i-1].BucketTime), "snapshot must be ascending bucket_time")
	}

	// Publish live candles after subscribe.
	for i := 5; i < 8; i++ {
		bus.Publish(agg.BarClosed{
			StockID: 1,
			TF:      candles.Timeframe1m,
			Candle:  testCandle(t, 1, base.Add(time.Duration(i)*time.Minute), 100+float64(i)),
		})
	}

	prevSeq := snap.Seq
	for i := 0; i < 3; i++ {
		cf := readFrame(t, c, 2*time.Second)
		assert.Equal(t, FrameCandle, cf.Type)
		assert.Greater(t, cf.Seq, prevSeq, "seq must be strictly monotonic after SNAPSHOT")
		prevSeq = cf.Seq
	}
}

func dialSlowWS(t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/market-stream"
	dialer := &net.Dialer{}
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				c, err := dialer.DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				if tc, ok := c.(*net.TCPConn); ok {
					_ = tc.SetReadBuffer(1024)
				}
				return c, nil
			},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: httpClient,
	})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	require.NoError(t, err)
	return conn
}

func TestSlowConsumerCoalescedAndDisconnectedWhileHealthyReceivesAllCandles(t *testing.T) {
	hub, _, _, _, bus, srv := newTestServer(t, func(c *Config) {
		c.MaxTickOverflows = 32
		c.WriteStallTimeout = 30 * time.Millisecond
		c.WriteTimeout = 50 * time.Millisecond
	})

	healthy := dialWS(t, srv, "")
	defer healthy.CloseNow()
	slow := dialSlowWS(t, srv)
	defer slow.CloseNow()

	sendClientMsg(t, healthy, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
	sendClientMsg(t, slow, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})

	// Drain initial SNAPSHOT on healthy; slow stops reading completely.
	snap := readFrame(t, healthy, 2*time.Second)
	require.Equal(t, FrameSnapshot, snap.Type)

	// Start a reader on healthy client.
	var (
		mu             sync.Mutex
		healthyCandles int
		healthyTicks   int
		lastSeq        uint64 = snap.Seq
	)
	readDone := make(chan struct{})
	readCtx, cancelRead := context.WithCancel(context.Background())
	go func() {
		defer close(readDone)
		for {
			_, b, err := healthy.Read(readCtx)
			if err != nil {
				return
			}
			var f Frame
			if json.Unmarshal(b, &f) == nil {
				mu.Lock()
				assert.Greater(t, f.Seq, lastSeq)
				lastSeq = f.Seq
				switch f.Type {
				case FrameCandle:
					healthyCandles++
				case FrameTick:
					healthyTicks++
				}
				mu.Unlock()
			}
		}
	}()

	// Broadcast 10,000 TICK frames and 5 CANDLE frames.
	base := time.Date(2026, 1, 1, 3, 45, 0, 0, time.UTC)
	for i := 0; i < 10000; i++ {
		hub.PublishTick(agg.Tick{
			StockID: 1,
			TS:      base.Add(time.Duration(i) * time.Millisecond),
			LTP:     3500 + float64(i%100)*0.05,
			Volume:  int64(i + 1),
		})
		if i%2000 == 0 {
			bus.Publish(agg.BarClosed{
				StockID: 1,
				TF:      candles.Timeframe1m,
				Candle:  testCandle(t, 1, base.Add(time.Duration(i/2000)*time.Minute), 3500),
			})
		}
		if i%25 == 0 {
			time.Sleep(200 * time.Microsecond)
		}
	}

	require.Eventually(t, func() bool {
		st := hub.Stats()
		mu.Lock()
		hc := healthyCandles
		mu.Unlock()
		return st.DisconnectTotal[ReasonSlowConsumer] >= 1 &&
			st.DroppedTotal[FrameTick] > 0 &&
			hc == 5
	}, 5*time.Second, 20*time.Millisecond)

	cancelRead()
	<-readDone

	st := hub.Stats()
	assert.Equal(t, uint64(0), st.DroppedTotal[FrameCandle], "CANDLE frames must never be dropped for healthy clients")
	assert.Greater(t, st.DroppedTotal[FrameTick], uint64(0))
	assert.GreaterOrEqual(t, st.DisconnectTotal[ReasonSlowConsumer], uint64(1))
}

func TestAbruptDisconnectReleasesAllRefs(t *testing.T) {
	hub, mgr, ff, _, _, srv := newTestServer(t, nil)

	c := dialWS(t, srv, "")
	sendClientMsg(t, c, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
	sendClientMsg(t, c, ClientMessage{Type: ClientSubscribeView, Stock: "RELIANCE", TF: "1m"})
	_ = readFrame(t, c, 2*time.Second)
	_ = readFrame(t, c, 2*time.Second)

	// Abruptly tear down socket without close handshake.
	require.NoError(t, c.CloseNow())

	require.Eventually(t, func() bool {
		_ = mgr.Sweep(context.Background())
		return hub.Stats().ActiveConns == 0 && len(mgr.Snapshot()) == 0
	}, 2*time.Second, 20*time.Millisecond)

	assert.False(t, ff.isActive("NSE_EQ|INE467B01029"))
	assert.False(t, ff.isActive("NSE_EQ|INE002A01018"))
}

func TestAuthConnLimitPingAndTradeBroadcast(t *testing.T) {
	hub, _, _, _, _, srv := newTestServer(t, func(c *Config) {
		c.Auth = BearerOrQueryAuth(func(token string) (string, error) {
			if token == "valid-token" {
				return "user-1", nil
			}
			return "", errors.New("bad token")
		})
		c.MaxConnsPerUser = 1
	})

	// Missing / invalid token -> 401.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/market-stream?token=wrong"
	_, resp, err := websocket.Dial(ctx, wsURL, nil)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	// Valid token -> 101 Switching Protocols.
	c1 := dialWS(t, srv, "valid-token")
	defer c1.CloseNow()

	// Second connection for same user -> 429 Too Many Requests.
	_, resp2, err2 := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/market-stream?token=valid-token", nil)
	if resp2 != nil && resp2.Body != nil {
		resp2.Body.Close()
	}
	require.Error(t, err2)
	require.NotNil(t, resp2)
	assert.Equal(t, http.StatusTooManyRequests, resp2.StatusCode)

	// PING -> PONG.
	sendClientMsg(t, c1, ClientMessage{Type: ClientPing})
	pong := readFrame(t, c1, 2*time.Second)
	assert.Equal(t, FramePong, pong.Type)
	assert.Equal(t, uint64(1), pong.Seq)

	// Subscribe and receive TRADE via hub.Broadcast.
	sendClientMsg(t, c1, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
	snap := readFrame(t, c1, 2*time.Second)
	assert.Equal(t, FrameSnapshot, snap.Type)

	hub.Broadcast(1, Frame{
		Type:  FrameTrade,
		Trade: json.RawMessage(`{"order_id":"ord-1","side":"BUY","qty":10,"price":3510.5}`),
	})
	trade := readFrame(t, c1, 2*time.Second)
	assert.Equal(t, FrameTrade, trade.Type)
	assert.Equal(t, "TCS", trade.Stock)
	assert.Greater(t, trade.Seq, snap.Seq)
}

func TestPublishTickIncludesBuySellDepth(t *testing.T) {
	hub, _, _, _, _, srv := newTestServer(t, nil)

	conn := dialWS(t, srv, "")
	defer conn.CloseNow()

	sendClientMsg(t, conn, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
	snap := readFrame(t, conn, 2*time.Second)
	require.Equal(t, FrameSnapshot, snap.Type)

	hub.PublishTick(agg.Tick{
		StockID: 1,
		TS:      time.Date(2026, 1, 1, 3, 45, 0, 0, time.UTC),
		LTP:     3510,
		Volume:  5,
		BuyQty:  4200,
		SellQty: 1800,
	})
	tick := readFrame(t, conn, 2*time.Second)
	require.Equal(t, FrameTick, tick.Type)
	require.NotNil(t, tick.BuyQty)
	require.NotNil(t, tick.SellQty)
	assert.Equal(t, int64(4200), *tick.BuyQty)
	assert.Equal(t, int64(1800), *tick.SellQty)
}

func TestLoadSmoke50Conns1000FramesP99Latency(t *testing.T) {
	hub, _, _, _, _, srv := newTestServer(t, func(c *Config) {
		c.MaxConnsPerUser = 100
		c.QueueSize = 2048
	})

	const numConns = 50
	const numFrames = 1000

	conns := make([]*websocket.Conn, 0, numConns)
	var wg sync.WaitGroup
	drainCtx, cancelDrain := context.WithCancel(context.Background())
	defer cancelDrain()

	for i := 0; i < numConns; i++ {
		c := dialWS(t, srv, "")
		conns = append(conns, c)
		sendClientMsg(t, c, ClientMessage{Type: ClientSubscribeView, Stock: "TCS", TF: "1m"})
		_ = readFrame(t, c, 2*time.Second) // SNAPSHOT

		wg.Add(1)
		go func(conn *websocket.Conn) {
			defer wg.Done()
			for {
				if _, _, err := conn.Read(drainCtx); err != nil {
					return
				}
			}
		}(c)
	}

	latencies := make([]time.Duration, numFrames)
	base := time.Date(2026, 1, 1, 3, 45, 0, 0, time.UTC)
	for i := 0; i < numFrames; i++ {
		cd := testCandle(t, 1, base.Add(time.Duration(i)*time.Minute), 3500+float64(i))
		start := time.Now()
		hub.Broadcast(1, Frame{
			Type:   FrameCandle,
			TF:     candles.Timeframe1m,
			Candle: &cd,
		})
		latencies[i] = time.Since(start)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p99 := latencies[int(float64(numFrames)*0.99)]
	t.Logf("50 conns x 1000 frames fan-out p99 latency: %v", p99)
	assert.Less(t, p99, 5*time.Millisecond, "p99 fan-out latency must be < 5ms")

	cancelDrain()
	for _, c := range conns {
		_ = c.CloseNow()
	}
	wg.Wait()
}
