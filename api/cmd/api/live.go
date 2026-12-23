package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/marketdata/submgr"
	"github.com/strategy-street/api/internal/marketdata/writer"
	"github.com/strategy-street/api/internal/metrics"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/metadata"
	"github.com/strategy-street/api/internal/upstox/feed"
)

// Live timeframes are aggregated in memory for the chart stream.
// shortcut: macro timeframes (15d+) are not live-aggregated, only TICK-updated;
// add them once ForceCloseAll is session-aware per timeframe.
var liveTimeframes = []candles.Timeframe{
	candles.Timeframe1s,
	candles.Timeframe1m,
	candles.Timeframe3m,
	candles.Timeframe5m,
	candles.Timeframe10m,
	candles.Timeframe15m,
	candles.Timeframe30m,
	candles.Timeframe1h,
	candles.Timeframe3h,
	candles.Timeframe1d,
}

// liveStockResolver maps symbols, stock IDs and Upstox instrument keys.
type liveStockResolver struct {
	store *metadata.Store

	mu      sync.RWMutex
	idToKey map[int32]string
	keyToID map[string]int32
}

func newLiveStockResolver(store *metadata.Store) *liveStockResolver {
	return &liveStockResolver{
		store:   store,
		idToKey: make(map[int32]string),
		keyToID: make(map[string]int32),
	}
}

func (r *liveStockResolver) remember(id int32, key string) {
	r.mu.Lock()
	r.idToKey[id] = key
	r.keyToID[key] = id
	r.mu.Unlock()
}

func (r *liveStockResolver) ResolveSymbol(ctx context.Context, symbol string) (int32, error) {
	stock, err := r.store.GetStockBySymbol(ctx, strings.ToUpper(strings.TrimSpace(symbol)))
	if err != nil {
		return 0, err
	}
	id := int32(stock.ID)
	r.remember(id, stock.InstrumentKey)
	return id, nil
}

func (r *liveStockResolver) InstrumentKey(ctx context.Context, stockID int32) (string, error) {
	r.mu.RLock()
	key, ok := r.idToKey[stockID]
	r.mu.RUnlock()
	if ok {
		return key, nil
	}
	stock, err := r.store.GetStockByID(ctx, int64(stockID))
	if err != nil {
		return "", err
	}
	r.remember(stockID, stock.InstrumentKey)
	return stock.InstrumentKey, nil
}

func (r *liveStockResolver) StockIDByInstrumentKey(ctx context.Context, key string) (int32, bool) {
	r.mu.RLock()
	id, ok := r.keyToID[key]
	r.mu.RUnlock()
	if ok {
		return id, true
	}
	stock, err := r.store.GetStockByInstrumentKey(ctx, key)
	if err != nil {
		return 0, false
	}
	id = int32(stock.ID)
	r.remember(id, stock.InstrumentKey)
	return id, true
}

// liveMarketRuntime owns the live feed, aggregator, persistence writer and WS hub.
type liveMarketRuntime struct {
	hub      *ws.MarketHub
	feed     *feed.Client
	subMgr   *submgr.Manager
	writer   *writer.Writer
	calendar *marketcal.Calendar
	bus      *agg.EventBus

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func startLiveMarket(
	ctx context.Context,
	logger *slog.Logger,
	metricsReg *metrics.Registry,
	dbPool *pgxpool.Pool,
	candleStore *candles.Store,
	metaStore *metadata.Store,
	tokens feed.TokenProvider,
	insecureSkipOrigin bool,
) (*liveMarketRuntime, error) {
	cal, err := marketcal.LoadCalendarFromDB(ctx, dbPool)
	if err != nil {
		logger.Warn("failed to load market calendar from db, using default", slog.String("error", err.Error()))
		cal = marketcal.NewDefaultCalendar()
	}

	resolver := newLiveStockResolver(metaStore)

	feedClient, err := feed.NewClient(feed.Config{
		Tokens: tokens,
		Logger: logger,
	})
	if err != nil {
		return nil, err
	}

	liveWriter, err := writer.NewWriter(writer.Config{
		Store:  candleStore,
		Logger: logger,
	})
	if err != nil {
		return nil, err
	}

	bus := agg.NewEventBus()
	aggregator := agg.NewAggregator(agg.Config{
		Calendar:   cal,
		Bus:        bus,
		Timeframes: liveTimeframes,
	})

	subMgr, err := submgr.New(submgr.Config{
		Feed:     feedClient,
		Resolver: resolver,
		Logger:   logger,
	})
	if err != nil {
		return nil, err
	}

	hub, err := ws.NewMarketHub(ws.Config{
		SubMgr:             subMgr,
		Stocks:             resolver,
		Snapshots:          aggregator,
		Bus:                bus,
		InsecureSkipOrigin: insecureSkipOrigin,
		Logger:             logger,
	})
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(ctx)
	liveWriter.Start(runCtx)
	subMgr.Start(runCtx)
	hub.Start(runCtx)

	metricsReg.RegisterTextProvider(feedClient.Metrics())
	metricsReg.RegisterTextProvider(aggregator.Metrics())
	metricsReg.RegisterTextProvider(liveWriter.Metrics())

	rt := &liveMarketRuntime{
		hub:      hub,
		feed:     feedClient,
		subMgr:   subMgr,
		writer:   liveWriter,
		calendar: cal,
		bus:      bus,
		cancel:   cancel,
	}

	rt.wg.Add(3)
	go func() {
		defer rt.wg.Done()
		connectFeed(runCtx, feedClient, logger)
	}()
	go func() {
		defer rt.wg.Done()
		runFeedTicks(runCtx, feedClient, resolver, aggregator, liveWriter, hub, logger)
	}()
	go func() {
		defer rt.wg.Done()
		runSessionCloseLoop(runCtx, cal, aggregator, liveWriter, logger)
	}()

	return rt, nil
}

func (l *liveMarketRuntime) Close() {
	l.cancel()
	l.writer.Close()
	l.feed.Close()
	l.subMgr.Close()
	l.hub.Close()
	l.wg.Wait()
}

func connectFeed(ctx context.Context, client *feed.Client, logger *slog.Logger) {
	backoff := time.Second
	for {
		err := client.Connect(ctx)
		if err == nil {
			logger.Info("upstox market feed connected")
			return
		}
		if ctx.Err() != nil {
			return
		}
		logger.Warn("upstox market feed connect failed; retrying",
			slog.String("error", err.Error()),
			slog.Duration("backoff", backoff),
		)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func runFeedTicks(
	ctx context.Context,
	client *feed.Client,
	resolver *liveStockResolver,
	aggregator *agg.BarAggregator,
	w *writer.Writer,
	hub *ws.MarketHub,
	logger *slog.Logger,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case tick, ok := <-client.Ticks():
			if !ok {
				return
			}
			stockID, found := resolver.StockIDByInstrumentKey(ctx, tick.InstrumentKey)
			if !found {
				continue
			}
			aggTick := agg.FromFeedTick(stockID, tick)
			enqueueBars(w, aggregator.OnTick(aggTick), logger)
			hub.PublishTick(aggTick)
		}
	}
}

func enqueueBars(w *writer.Writer, bars []agg.BarClosed, logger *slog.Logger) {
	for _, bc := range bars {
		if err := w.Enqueue(bc); err != nil && !errors.Is(err, writer.ErrClosed) {
			logger.Warn("live candle enqueue failed", slog.String("error", err.Error()))
		}
	}
}

func runSessionCloseLoop(
	ctx context.Context,
	cal *marketcal.Calendar,
	aggregator *agg.BarAggregator,
	w *writer.Writer,
	logger *slog.Logger,
) {
	for {
		closeAt := nextSessionClose(cal, time.Now())
		if closeAt.IsZero() {
			timer := time.NewTimer(time.Hour)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		timer := time.NewTimer(time.Until(closeAt))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		enqueueBars(w, aggregator.ForceCloseAll(closeAt), logger)
	}
}

func nextSessionClose(cal *marketcal.Calendar, now time.Time) time.Time {
	for day := 0; day < 400; day++ {
		_, closeAt, ok := cal.Session(now.AddDate(0, 0, day))
		if ok && closeAt.After(now) {
			return closeAt
		}
	}
	return time.Time{}
}
