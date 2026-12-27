package feed

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	feedproto "github.com/strategy-street/api/internal/upstox/feed/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/protobuf/proto"
)

var updateGolden = flag.Bool("update-golden", false, "regenerate testdata/*.bin fixtures")

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type staticTokenProvider struct {
	token string
	err   error
}

func (s staticTokenProvider) Token(context.Context) (string, error) {
	return s.token, s.err
}

type fakeFeedServer struct {
	srv *httptest.Server

	mu            sync.Mutex
	controlFrames []controlMessage
	rawFrames     [][]byte
	wsHeaders     []http.Header
	authHeaders   []string
	connCount     atomic.Int64

	onConnect func(connNum int64, conn *websocket.Conn, ctx context.Context)
}

func newFakeFeedServer(t *testing.T, onConnect func(connNum int64, conn *websocket.Conn, ctx context.Context)) *fakeFeedServer {
	t.Helper()
	fs := &fakeFeedServer{onConnect: onConnect}

	mux := http.NewServeMux()
	mux.HandleFunc("/v3/feed/market-data-feed/authorize", func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.authHeaders = append(fs.authHeaders, r.Header.Get("Authorization"))
		fs.mu.Unlock()

		wsURL := "ws" + strings.TrimPrefix(fs.srv.URL, "http") + "/ws"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]string{
				"authorized_redirect_uri": wsURL,
			},
		})
	})

	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.wsHeaders = append(fs.wsHeaders, r.Header.Clone())
		fs.mu.Unlock()

		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()

		num := fs.connCount.Add(1)
		ctx := r.Context()

		if fs.onConnect != nil {
			fs.onConnect(num, conn, ctx)
			return
		}

		fs.readControls(ctx, conn)
	})

	fs.srv = httptest.NewServer(mux)
	t.Cleanup(fs.srv.Close)
	return fs
}

func (fs *fakeFeedServer) readControls(ctx context.Context, conn *websocket.Conn) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		fs.mu.Lock()
		fs.rawFrames = append(fs.rawFrames, append([]byte(nil), data...))
		var msg controlMessage
		if err := json.Unmarshal(data, &msg); err == nil {
			fs.controlFrames = append(fs.controlFrames, msg)
		}
		fs.mu.Unlock()
	}
}

func (fs *fakeFeedServer) controls() []controlMessage {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := make([]controlMessage, len(fs.controlFrames))
	copy(out, fs.controlFrames)
	return out
}

func (fs *fakeFeedServer) raws() [][]byte {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	out := make([][]byte, len(fs.rawFrames))
	copy(out, fs.rawFrames)
	return out
}

func writeGoldenFixturesIfRequested(t *testing.T) {
	t.Helper()
	if !*updateGolden {
		return
	}
	dir := filepath.Join("testdata")
	require.NoError(t, os.MkdirAll(dir, 0755))

	frames := map[string]*feedproto.FeedResponse{
		"frame_ltpc.bin": {
			Type:      feedproto.Type_live_feed,
			CurrentTs: 1730000001000,
			Feeds: map[string]*feedproto.Feed{
				"NSE_EQ|INE002A01018": {
					RequestMode: feedproto.RequestMode_ltpc,
					FeedUnion: &feedproto.Feed_Ltpc{
						Ltpc: &feedproto.LTPC{
							Ltp: 2950.50,
							Ltt: 1730000000500,
							Ltq: 120,
							Cp:  2935.00,
						},
					},
				},
			},
		},
		"frame_market_full.bin": {
			Type:      feedproto.Type_live_feed,
			CurrentTs: 1730000002000,
			Feeds: map[string]*feedproto.Feed{
				"NSE_FO|43210": {
					RequestMode: feedproto.RequestMode_full_d5,
					FeedUnion: &feedproto.Feed_FullFeed{
						FullFeed: &feedproto.FullFeed{
							FullFeedUnion: &feedproto.FullFeed_MarketFF{
								MarketFF: &feedproto.MarketFullFeed{
									Ltpc: &feedproto.LTPC{
										Ltp: 185.25,
										Ltt: 1730000001900,
										Ltq: 50,
										Cp:  180.00,
									},
									Vtt: 125000,
									Oi:  450000,
								},
							},
						},
					},
				},
			},
		},
		"frame_index_full.bin": {
			Type:      feedproto.Type_live_feed,
			CurrentTs: 1730000003000,
			Feeds: map[string]*feedproto.Feed{
				"NSE_INDEX|Nifty 50": {
					RequestMode: feedproto.RequestMode_full_d5,
					FeedUnion: &feedproto.Feed_FullFeed{
						FullFeed: &feedproto.FullFeed{
							FullFeedUnion: &feedproto.FullFeed_IndexFF{
								IndexFF: &feedproto.IndexFullFeed{
									Ltpc: &feedproto.LTPC{
										Ltp: 24510.75,
										Ltt: 1730000002800,
										Ltq: 0,
										Cp:  24400.25,
									},
								},
							},
						},
					},
				},
			},
		},
	}

	for name, msg := range frames {
		b, err := proto.Marshal(msg)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), b, 0644))
	}
}

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return b
}

func TestGoldenDecodeFixtures(t *testing.T) {
	writeGoldenFixturesIfRequested(t)

	recv := time.UnixMilli(1730000005000).UTC()

	ticks1, err := decodeFrame(loadFixture(t, "frame_ltpc.bin"), recv, nil)
	require.NoError(t, err)
	require.Len(t, ticks1, 1)
	assert.Equal(t, Tick{
		InstrumentKey: "NSE_EQ|INE002A01018",
		LTP:           2950.50,
		CP:            2935.00,
		Volume:        120,
		ExchangeTS:    time.UnixMilli(1730000000500).UTC(),
		RecvTS:        recv,
		Mode:          "ltpc",
	}, ticks1[0])

	ticks2, err := decodeFrame(loadFixture(t, "frame_market_full.bin"), recv, nil)
	require.NoError(t, err)
	require.Len(t, ticks2, 1)
	assert.Equal(t, Tick{
		InstrumentKey: "NSE_FO|43210",
		LTP:           185.25,
		CP:            180.00,
		Volume:        50,
		OI:            450000,
		TotalVolume:   125000,
		ExchangeTS:    time.UnixMilli(1730000001900).UTC(),
		RecvTS:        recv,
		Mode:          "full",
	}, ticks2[0])

	ticks3, err := decodeFrame(loadFixture(t, "frame_index_full.bin"), recv, nil)
	require.NoError(t, err)
	require.Len(t, ticks3, 1)
	assert.Equal(t, Tick{
		InstrumentKey: "NSE_INDEX|Nifty 50",
		LTP:           24510.75,
		CP:            24400.25,
		Volume:        0,
		ExchangeTS:    time.UnixMilli(1730000002800).UTC(),
		RecvTS:        recv,
		Mode:          "full",
	}, ticks3[0])

	// MarketInfo frame should be skipped without error.
	miBytes, err := proto.Marshal(&feedproto.FeedResponse{
		Type: feedproto.Type_market_info,
		MarketInfo: &feedproto.MarketInfo{
			SegmentStatus: map[string]feedproto.MarketStatus{
				"NSE_EQ": feedproto.MarketStatus_NORMAL_OPEN,
			},
		},
	})
	require.NoError(t, err)
	miTicks, err := decodeFrame(miBytes, recv, nil)
	require.NoError(t, err)
	assert.Empty(t, miTicks)
}

func TestDecodeOrderBookTotals(t *testing.T) {
	recv := time.UnixMilli(1730000005000).UTC()
	mk := func(ff *feedproto.MarketFullFeed) []byte {
		b, err := proto.Marshal(&feedproto.FeedResponse{
			Type:      feedproto.Type_live_feed,
			CurrentTs: 1730000002000,
			Feeds: map[string]*feedproto.Feed{
				"NSE_EQ|INE002A01018": {
					RequestMode: feedproto.RequestMode_full_d5,
					FeedUnion: &feedproto.Feed_FullFeed{
						FullFeed: &feedproto.FullFeed{
							FullFeedUnion: &feedproto.FullFeed_MarketFF{MarketFF: ff},
						},
					},
				},
			},
		})
		require.NoError(t, err)
		return b
	}

	// tbq/tsq are authoritative when present.
	ticks, err := decodeFrame(mk(&feedproto.MarketFullFeed{
		Ltpc: &feedproto.LTPC{Ltp: 100, Ltt: 1730000001900},
		Tbq:  3200,
		Tsq:  1800,
		MarketLevel: &feedproto.MarketLevel{BidAskQuote: []*feedproto.Quote{
			{BidQ: 1, AskQ: 2},
		}},
	}), recv, nil)
	require.NoError(t, err)
	require.Len(t, ticks, 1)
	assert.Equal(t, int64(3200), ticks[0].BuyQty)
	assert.Equal(t, int64(1800), ticks[0].SellQty)

	// Fall back to summing the bid/ask depth levels when tbq/tsq are absent.
	ticks, err = decodeFrame(mk(&feedproto.MarketFullFeed{
		Ltpc: &feedproto.LTPC{Ltp: 100, Ltt: 1730000001900},
		MarketLevel: &feedproto.MarketLevel{BidAskQuote: []*feedproto.Quote{
			{BidQ: 400, AskQ: 100},
			{BidQ: 600, AskQ: 900},
		}},
	}), recv, nil)
	require.NoError(t, err)
	require.Len(t, ticks, 1)
	assert.Equal(t, int64(1000), ticks[0].BuyQty)
	assert.Equal(t, int64(1000), ticks[0].SellQty)
}

func TestFakeServer_ThreeCapturedFrames(t *testing.T) {
	f1 := loadFixture(t, "frame_ltpc.bin")
	f2 := loadFixture(t, "frame_market_full.bin")
	f3 := loadFixture(t, "frame_index_full.bin")

	fs := newFakeFeedServer(t, func(_ int64, conn *websocket.Conn, ctx context.Context) {
		require.NoError(t, conn.Write(ctx, websocket.MessageBinary, f1))
		require.NoError(t, conn.Write(ctx, websocket.MessageBinary, f2))
		require.NoError(t, conn.Write(ctx, websocket.MessageBinary, f3))
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	})

	client, err := NewClient(Config{
		AuthorizeURL: fs.srv.URL + "/v3/feed/market-data-feed/authorize",
		Tokens:       staticTokenProvider{token: "test-token"},
		PongTimeout:  5 * time.Second,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	defer client.Close()
	defer cancel()

	require.NoError(t, client.Connect(ctx))
	assert.True(t, client.Connected())

	got := make(map[string]Tick, 3)
	for range 3 {
		select {
		case tk := <-client.Ticks():
			got[tk.InstrumentKey] = tk
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for tick")
		}
	}

	assert.Equal(t, 2950.50, got["NSE_EQ|INE002A01018"].LTP)
	assert.Equal(t, int64(120), got["NSE_EQ|INE002A01018"].Volume)

	assert.Equal(t, 185.25, got["NSE_FO|43210"].LTP)
	assert.Equal(t, float64(450000), got["NSE_FO|43210"].OI)
	assert.Equal(t, int64(125000), got["NSE_FO|43210"].TotalVolume)

	assert.Equal(t, 24510.75, got["NSE_INDEX|Nifty 50"].LTP)
	assert.Equal(t, 24400.25, got["NSE_INDEX|Nifty 50"].CP)

	fs.mu.Lock()
	assert.Equal(t, []string{"Bearer test-token"}, fs.authHeaders)
	require.Len(t, fs.wsHeaders, 1)
	assert.Equal(t, "Bearer test-token", fs.wsHeaders[0].Get("Authorization"))
	fs.mu.Unlock()

	prom := client.Metrics().PrometheusText()
	assert.Contains(t, prom, "feed_connected 1")
	assert.Contains(t, prom, `feed_ticks_total{mode="ltpc"} 1`)
	assert.Contains(t, prom, `feed_ticks_total{mode="full"} 2`)
	assert.Contains(t, prom, "tick_receive_lag_ms_count 3")
}

func TestFakeServer_ReconnectAndResubscribe(t *testing.T) {
	subSeenOnConn1 := make(chan struct{}, 1)
	resubSeenOnConn2 := make(chan struct{}, 1)

	var fs *fakeFeedServer
	fs = newFakeFeedServer(t, func(connNum int64, conn *websocket.Conn, ctx context.Context) {
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var msg controlMessage
			if err := json.Unmarshal(data, &msg); err != nil {
				continue
			}
			fs.mu.Lock()
			fs.controlFrames = append(fs.controlFrames, msg)
			fs.mu.Unlock()

			if connNum == 1 && msg.Method == "sub" {
				select {
				case subSeenOnConn1 <- struct{}{}:
				default:
				}
				// Kill the socket immediately after initial subscribe.
				_ = conn.Close(websocket.StatusNormalClosure, "simulated drop")
				return
			}
			if connNum >= 2 && msg.Method == "sub" {
				select {
				case resubSeenOnConn2 <- struct{}{}:
				default:
				}
			}
		}
	})

	client, err := NewClient(Config{
		AuthorizeURL: fs.srv.URL + "/v3/feed/market-data-feed/authorize",
		Tokens:       staticTokenProvider{token: "tok"},
		MinBackoff:   20 * time.Millisecond,
		MaxBackoff:   100 * time.Millisecond,
		PongTimeout:  5 * time.Second,
	})
	require.NoError(t, err)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, client.Connect(ctx))

	require.NoError(t, client.Subscribe(ctx, []string{"NSE_EQ|INE002A01018", "NSE_EQ|INE467B01029"}, ModeLTPC))

	select {
	case <-subSeenOnConn1:
	case <-time.After(2 * time.Second):
		t.Fatal("initial subscribe not seen")
	}

	select {
	case <-resubSeenOnConn2:
	case <-time.After(2 * time.Second):
		t.Fatal("automatic resubscribe after reconnect not seen")
	}

	assert.GreaterOrEqual(t, client.Metrics().Reconnects(), int64(1))
	controls := fs.controls()
	require.GreaterOrEqual(t, len(controls), 2)
	last := controls[len(controls)-1]
	assert.Equal(t, "sub", last.Method)
	assert.Equal(t, "ltpc", last.Data.Mode)
	assert.ElementsMatch(t, []string{"NSE_EQ|INE002A01018", "NSE_EQ|INE467B01029"}, last.Data.InstrumentKeys)
}

func TestFakeServer_ReconnectStorm(t *testing.T) {
	var fs *fakeFeedServer
	fs = newFakeFeedServer(t, func(connNum int64, conn *websocket.Conn, ctx context.Context) {
		if connNum <= 11 {
			_ = conn.Close(websocket.StatusGoingAway, "storm")
			return
		}
		fs.readControls(ctx, conn)
	})

	client, err := NewClient(Config{
		AuthorizeURL: fs.srv.URL + "/v3/feed/market-data-feed/authorize",
		Tokens:       staticTokenProvider{token: "tok"},
		MinBackoff:   10 * time.Millisecond,
		MaxBackoff:   80 * time.Millisecond,
		PongTimeout:  5 * time.Second,
	})
	require.NoError(t, err)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Pre-populate subscription before connect to verify no duplicates across 10+ reconnects.
	client.subMu.Lock()
	client.subs["NSE_EQ|INE002A01018"] = ModeFull
	client.subMu.Unlock()

	start := time.Now()
	require.NoError(t, client.Connect(ctx))

	require.Eventually(t, func() bool {
		return client.Metrics().Reconnects() >= 10
	}, 5*time.Second, 10*time.Millisecond)

	elapsed := time.Since(start)
	// With exponential backoff (10ms -> 20 -> 40 -> 80...) across 10 reconnects, total wait must exceed 10*10ms.
	assert.Greater(t, elapsed, 150*time.Millisecond)
	assert.Equal(t, map[string]Mode{"NSE_EQ|INE002A01018": ModeFull}, client.Subscriptions())
}

func TestFakeServer_MalformedAndHeartbeat(t *testing.T) {
	validFrame := loadFixture(t, "frame_ltpc.bin")

	fs := newFakeFeedServer(t, func(_ int64, conn *websocket.Conn, ctx context.Context) {
		require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"heartbeat"}`)))
		require.NoError(t, conn.Write(ctx, websocket.MessageBinary, []byte{0xff, 0xfe, 0xfd, 0x00}))
		require.NoError(t, conn.Write(ctx, websocket.MessageBinary, validFrame))
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	})

	client, err := NewClient(Config{
		AuthorizeURL: fs.srv.URL + "/v3/feed/market-data-feed/authorize",
		Tokens:       staticTokenProvider{token: "tok"},
		PongTimeout:  5 * time.Second,
	})
	require.NoError(t, err)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, client.Connect(ctx))

	select {
	case tk := <-client.Ticks():
		assert.Equal(t, "NSE_EQ|INE002A01018", tk.InstrumentKey)
		assert.Equal(t, 2950.50, tk.LTP)
	case <-time.After(2 * time.Second):
		t.Fatal("expected valid tick after malformed frame and heartbeat")
	}

	assert.Equal(t, int64(1), client.Metrics().MalformedFrames())
	assert.Equal(t, int64(1), client.Metrics().Ticks("ltpc"))
}

func TestFakeServer_ConcurrentSubscribe50(t *testing.T) {
	var fs *fakeFeedServer
	fs = newFakeFeedServer(t, func(_ int64, conn *websocket.Conn, ctx context.Context) {
		fs.readControls(ctx, conn)
	})

	client, err := NewClient(Config{
		AuthorizeURL: fs.srv.URL + "/v3/feed/market-data-feed/authorize",
		Tokens:       staticTokenProvider{token: "tok"},
		PongTimeout:  5 * time.Second,
	})
	require.NoError(t, err)
	defer client.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, client.Connect(ctx))

	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for i := range n {
		go func(idx int) {
			defer wg.Done()
			key := "NSE_EQ|INE" + string(rune('A'+(idx%26)))
			assert.NoError(t, client.Subscribe(ctx, []string{key}, ModeLTPC))
		}(i)
	}
	wg.Wait()

	require.Eventually(t, func() bool {
		return len(fs.raws()) == n
	}, 2*time.Second, 10*time.Millisecond)

	for i, raw := range fs.raws() {
		var msg controlMessage
		require.NoErrorf(t, json.Unmarshal(raw, &msg), "frame %d was not valid JSON: %s", i, string(raw))
		assert.NotEmpty(t, msg.GUID)
		assert.Equal(t, "sub", msg.Method)
		assert.Equal(t, "ltpc", msg.Data.Mode)
		assert.Len(t, msg.Data.InstrumentKeys, 1)
	}
}

func TestContextCancelShutdown(t *testing.T) {
	fs := newFakeFeedServer(t, func(_ int64, conn *websocket.Conn, ctx context.Context) {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	})

	client, err := NewClient(Config{
		AuthorizeURL: fs.srv.URL + "/v3/feed/market-data-feed/authorize",
		Tokens:       staticTokenProvider{token: "tok"},
		PongTimeout:  5 * time.Second,
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, client.Connect(ctx))
	assert.True(t, client.Connected())

	start := time.Now()
	cancel()

	select {
	case _, ok := <-client.Ticks():
		assert.False(t, ok, "ticks channel should close on ctx cancel")
	case <-time.After(1 * time.Second):
		t.Fatal("client did not shut down within 1s of ctx cancellation")
	}
	assert.Less(t, time.Since(start), 1*time.Second)
	assert.False(t, client.Connected())
}
