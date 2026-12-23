package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/strategy-street/api/internal/httpapi/ws"
	"github.com/strategy-street/api/internal/marketdata/agg"
	marketprovider "github.com/strategy-street/api/internal/marketdata/provider"
	"github.com/strategy-street/api/internal/marketdata/submgr"
	"github.com/strategy-street/api/internal/paper"
	paperengine "github.com/strategy-street/api/internal/paper/engine"
	"github.com/strategy-street/api/internal/risk"
	"github.com/strategy-street/api/internal/store/candles"
	metadata "github.com/strategy-street/api/internal/store/metadata"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

const paperWarmupBars = 20

// paperRuntime runs active paper deployments on live closed bars and publishes
// their trades/stats to the market stream. It never places real broker orders.
type paperRuntime struct {
	engine *paperengine.PaperEngine
	store  *paperstore.PostgresStore
	ledger *paperledger.PostgresStore
	subMgr *submgr.Manager
	hub    *ws.MarketHub
	stats  *ws.PaperStatsPublisher
	logger *slog.Logger

	mu     sync.Mutex
	active map[string]int32 // deployment ID -> stock ID

	cancel   context.CancelFunc
	unsubBus func()
	unsubAgg func()
	wg       sync.WaitGroup
}

func startPaperRuntime(
	ctx context.Context,
	logger *slog.Logger,
	paperStore *paperstore.PostgresStore,
	paperLedger *paperledger.PostgresStore,
	riskStore *risk.PostgresEventStore,
	paperBus *paper.InMemoryBus,
	redisClient *redis.Client,
	live *liveMarketRuntime,
	candleStore *candles.Store,
	warmupLoader paperengine.WarmupLoader,
	evaluatorURL string,
) (*paperRuntime, error) {
	eng := paperengine.NewPaperEngine(paperengine.Config{
		Ledger:       paperLedger,
		PaperStore:   paperStore,
		Candles:      candleStore,
		WarmupLoader: warmupLoader,
		Calendar:     live.calendar,
		Evaluator:    paperengine.NewHTTPEvaluator(evaluatorURL),
		Dedupe:       &paperengine.RedisDedupeStore{Client: redisClient},
		Bus:          paperBus,
		RiskStore:    riskStore,
		Logger:       logger,
		WarmupBars:   paperWarmupBars,
	})

	runCtx, cancel := context.WithCancel(ctx)
	rt := &paperRuntime{
		engine: eng,
		store:  paperStore,
		ledger: paperLedger,
		subMgr: live.subMgr,
		hub:    live.hub,
		stats:  ws.NewPaperStatsPublisher(live.hub, time.Second),
		logger: logger,
		active: make(map[string]int32),
		cancel: cancel,
	}

	busCh, unsubBus := paperBus.Subscribe(256)
	aggCh, unsubAgg := live.bus.Subscribe(4096)
	rt.unsubBus = unsubBus
	rt.unsubAgg = unsubAgg

	active, err := paperLedger.LoadActiveDeployments(runCtx)
	if err != nil {
		unsubBus()
		unsubAgg()
		cancel()
		return nil, err
	}

	rt.wg.Add(3)
	go func() {
		defer rt.wg.Done()
		rt.restoreActive(runCtx, active, candleStore)
	}()
	go func() {
		defer rt.wg.Done()
		rt.runPaperEvents(runCtx, busCh)
	}()
	go func() {
		defer rt.wg.Done()
		rt.runBars(runCtx, aggCh)
	}()

	logger.Info("paper trading runtime started", slog.Int("active_deployments", len(active)))
	return rt, nil
}

func (r *paperRuntime) Close() {
	r.cancel()
	if r.unsubBus != nil {
		r.unsubBus()
	}
	if r.unsubAgg != nil {
		r.unsubAgg()
	}
	r.engine.StopAll()
	r.wg.Wait()
	r.stats.Close()

	r.mu.Lock()
	for depID, stockID := range r.active {
		r.subMgr.Release(submgr.Source{Kind: submgr.SourcePaper, ID: depID}, stockID)
	}
	r.active = make(map[string]int32)
	r.mu.Unlock()
}

func (r *paperRuntime) restoreActive(
	ctx context.Context,
	active []paperledger.ActiveDeploymentRuntime,
	candleStore *candles.Store,
) {
	for _, rt := range active {
		if ctx.Err() != nil {
			return
		}
		if err := r.attachDeployment(ctx, rt.ID, int32(rt.StockID)); err != nil {
			r.logger.Warn("paper deployment feed subscribe failed on restore",
				slog.String("deployment_id", rt.ID),
				slog.String("error", err.Error()),
			)
		}
		if err := r.engine.StartWorker(ctx, rt); err != nil {
			r.logger.Error("paper deployment restore failed",
				slog.String("deployment_id", rt.ID),
				slog.String("error", err.Error()),
			)
			r.detachDeployment(rt.ID, int32(rt.StockID))
			continue
		}
		r.mu.Lock()
		r.active[rt.ID] = int32(rt.StockID)
		r.mu.Unlock()

		if rt.LastBarTime == nil {
			continue
		}
		tf, err := candles.ParseTimeframe(rt.Timeframe)
		if err != nil {
			continue
		}
		missed, err := candleStore.Range(ctx, int(rt.StockID), tf, rt.LastBarTime.Add(time.Second), time.Now().UTC())
		if err != nil {
			r.logger.Warn("paper deployment missed-bar lookup failed",
				slog.String("deployment_id", rt.ID),
				slog.String("error", err.Error()),
			)
			continue
		}
		for _, bar := range missed {
			if ctx.Err() != nil {
				return
			}
			_ = r.engine.OnBarClosed(ctx, agg.BarClosed{
				StockID: int32(rt.StockID),
				TF:      tf,
				Candle:  bar,
			})
		}
	}
}

func (r *paperRuntime) attachDeployment(ctx context.Context, depID string, stockID int32) error {
	return r.subMgr.Acquire(ctx, submgr.Source{Kind: submgr.SourcePaper, ID: depID}, stockID)
}

func (r *paperRuntime) detachDeployment(depID string, stockID int32) {
	r.mu.Lock()
	delete(r.active, depID)
	r.mu.Unlock()
	r.subMgr.Release(submgr.Source{Kind: submgr.SourcePaper, ID: depID}, stockID)
}

func (r *paperRuntime) runPaperEvents(ctx context.Context, ch <-chan paper.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ctx.Err() != nil {
				return
			}
			r.handlePaperEvent(ctx, ev)
		}
	}
}

func (r *paperRuntime) handlePaperEvent(ctx context.Context, ev paper.Event) {
	switch e := ev.(type) {
	case paper.DeploymentActivated:
		r.startDeployment(ctx, e.DeploymentID, e.UserID, int32(e.StockID))

	case paper.DeploymentResumed:
		r.startDeployment(ctx, e.DeploymentID, e.UserID, int32(e.StockID))

	case paper.DeploymentPaused:
		r.stopDeployment(ctx, e.DeploymentID, ev)

	case paper.DeploymentKilled:
		r.stopDeployment(ctx, e.DeploymentID, ev)

	case paperengine.TradeExecuted:
		r.publishTrade(ctx, e)
	}
}

func (r *paperRuntime) startDeployment(ctx context.Context, depID, userID string, stockID int32) {
	if err := r.attachDeployment(ctx, depID, stockID); err != nil {
		r.logger.Warn("paper deployment feed subscribe failed",
			slog.String("deployment_id", depID),
			slog.String("error", err.Error()),
		)
	}
	r.mu.Lock()
	r.active[depID] = stockID
	r.mu.Unlock()

	if err := r.engine.OnDeploy(ctx, paper.DeploymentActivated{
		DeploymentID: depID,
		UserID:       userID,
		StockID:      int64(stockID),
	}); err != nil {
		r.logger.Error("paper deployment start failed",
			slog.String("deployment_id", depID),
			slog.String("error", err.Error()),
		)
		r.detachDeployment(depID, stockID)
	}
}

func (r *paperRuntime) stopDeployment(ctx context.Context, depID string, ev paper.Event) {
	r.mu.Lock()
	stockID, ok := r.active[depID]
	delete(r.active, depID)
	r.mu.Unlock()

	if err := r.engine.OnStop(ctx, ev); err != nil {
		r.logger.Warn("paper deployment stop failed",
			slog.String("deployment_id", depID),
			slog.String("error", err.Error()),
		)
	}
	if ok {
		r.subMgr.Release(submgr.Source{Kind: submgr.SourcePaper, ID: depID}, stockID)
	}
}

func (r *paperRuntime) runBars(ctx context.Context, ch <-chan agg.BarClosed) {
	for {
		select {
		case <-ctx.Done():
			return
		case bar, ok := <-ch:
			if !ok {
				return
			}
			if err := r.engine.OnBarClosed(ctx, bar); err != nil && ctx.Err() == nil {
				r.logger.Warn("paper bar dispatch failed",
					slog.Int("stock_id", int(bar.StockID)),
					slog.String("timeframe", string(bar.TF)),
					slog.String("error", err.Error()),
				)
			}
		}
	}
}

func (r *paperRuntime) publishTrade(ctx context.Context, ev paperengine.TradeExecuted) {
	raw, err := json.Marshal(map[string]any{
		"order_id": fmt.Sprintf("%s-%d-%s", ev.DeploymentID, ev.BucketTime.UnixNano(), ev.Side),
		"side":     ev.Side,
		"qty":      ev.Qty,
		"price":    ev.Price,
	})
	if err == nil {
		r.hub.Broadcast(int32(ev.StockID), ws.Frame{
			Type:  ws.FrameTrade,
			TS:    time.Now().UTC(),
			Stock: ev.Symbol,
			Trade: raw,
		})
	}

	detail, err := r.store.GetDeployment(ctx, ev.DeploymentID, "")
	if err != nil {
		r.logger.Warn("paper stats lookup failed",
			slog.String("deployment_id", ev.DeploymentID),
			slog.String("error", err.Error()),
		)
		return
	}
	dayPnl := 0.0
	if trades, err := r.ledger.ListTrades(ctx, ev.DeploymentID); err == nil {
		today := metadata.ISTDateString(time.Now())
		for _, tr := range trades {
			if metadata.ISTDateString(tr.ExitTime) == today {
				dayPnl += tr.NetPnl
			}
		}
	}
	r.stats.Publish(ws.PaperStatsPayload{
		DeploymentID: ev.DeploymentID,
		Equity:       detail.CurrentEquity,
		WinRatePct:   detail.WinRatePct,
		Trades:       detail.TotalTrades,
		DayPnl:       dayPnl,
	})
}

func paperWarmupLoader(provider *marketprovider.CachedRouter, stocks *metadata.Store) paperengine.WarmupLoader {
	return func(
		ctx context.Context,
		stockID int,
		_ string,
		tf candles.Timeframe,
		from, to time.Time,
	) ([]candles.Candle, error) {
		stock, err := stocks.GetStockByID(ctx, int64(stockID))
		if err != nil {
			return nil, err
		}
		result, err := provider.Route(ctx, marketprovider.SourceAuto, marketprovider.Request{
			StockID:       stockID,
			Symbol:        stock.Symbol,
			InstrumentKey: stock.InstrumentKey,
			Exchange:      stock.Exchange,
			Timeframe:     tf,
			From:          from,
			To:            to,
			Persist:       true,
		})
		if err != nil {
			return nil, err
		}
		return result.Candles, nil
	}
}
