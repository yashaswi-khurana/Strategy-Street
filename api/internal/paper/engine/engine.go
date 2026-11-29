package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/paper"
	"github.com/strategy-street/api/internal/paper/costs"
	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

const (
	defaultWarmupBars    = 20
	defaultEvalTimeout   = 2 * time.Second
	defaultWorkerBufSize = 256
	defaultMaxBarWindow  = 500
)

// Config configures PaperEngine.
type Config struct {
	Ledger           paperledger.Store
	PaperStore       paperstore.Store
	Candles          candles.CandleStore
	Calendar         *marketcal.Calendar
	Evaluator        Evaluator
	Dedupe           DedupeStore
	Bus              paper.EventBus
	PreTradeHook     PreTradeHook
	Logger           *slog.Logger
	WarmupBars       int
	EvalTimeout      time.Duration
	ParticipationCap decimal.Decimal
	Segment          costs.Segment
	MaxBarWindow     int
}

// PaperEngine orchestrates deterministic bar-close evaluation, order execution, and ledger updates.
type PaperEngine struct {
	cfg    Config
	eval   Evaluator
	sizing *sizing.Calculator

	mu      sync.RWMutex
	workers map[string]*deploymentWorker
	closed  bool
}

type openPositionEntry struct {
	Side         string
	EntryTime    time.Time
	EntryPrice   decimal.Decimal
	EntryCharges decimal.Decimal
	Qty          int
}

type deploymentWorker struct {
	eng        *PaperEngine
	rt         paperledger.ActiveDeploymentRuntime
	wallet     paperstore.Wallet
	resting    []paperledger.Order
	openEntry  *openPositionEntry
	bars       []candles.Candle
	warmedUp   bool
	slippage   costs.SlippageModel
	tickSize   decimal.Decimal
	queue      chan agg.BarClosed
	stopOnce   sync.Once
	stopCh     chan struct{}
	doneCh     chan struct{}
}

// NewPaperEngine constructs a PaperEngine.
func NewPaperEngine(cfg Config) *PaperEngine {
	if cfg.WarmupBars < 0 {
		cfg.WarmupBars = defaultWarmupBars
	}
	if cfg.EvalTimeout <= 0 {
		cfg.EvalTimeout = defaultEvalTimeout
	}
	if cfg.ParticipationCap.IsZero() {
		cfg.ParticipationCap = decimal.RequireFromString("0.10")
	}
	if cfg.Segment == "" {
		cfg.Segment = costs.SegmentIntraday
	}
	if cfg.MaxBarWindow <= 0 {
		cfg.MaxBarWindow = defaultMaxBarWindow
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	var eval Evaluator
	if cfg.Evaluator != nil {
		eval = &TimeoutEvaluator{
			Inner:   cfg.Evaluator,
			Timeout: cfg.EvalTimeout,
		}
	}

	return &PaperEngine{
		cfg:     cfg,
		eval:    eval,
		sizing:  sizing.NewCalculator(),
		workers: make(map[string]*deploymentWorker),
	}
}

// StartWorker registers and starts a serialised worker for an active deployment runtime.
func (e *PaperEngine) StartWorker(ctx context.Context, rt paperledger.ActiveDeploymentRuntime) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return errors.New("engine: closed")
	}
	if _, exists := e.workers[rt.ID]; exists {
		return nil
	}

	tick := decimal.NewFromFloat(rt.TickSize)
	if !tick.IsPositive() {
		tick = decimal.RequireFromString("0.05")
	}

	w := &deploymentWorker{
		eng:      e,
		rt:       rt,
		wallet:   rt.Wallet,
		resting:  append([]paperledger.Order(nil), rt.RestingOrders...),
		slippage: SlippageFromConfig(rt.SlippageConfig),
		tickSize: tick,
		queue:    make(chan agg.BarClosed, defaultWorkerBufSize),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	if w.wallet.DeploymentID == "" {
		w.wallet = paperstore.Wallet{
			DeploymentID:   rt.ID,
			InitialCapital: rt.InitialCapital,
			Cash:           rt.InitialCapital,
			Equity:         rt.InitialCapital,
		}
	}
	if len(rt.OpenPositions) > 0 {
		p := rt.OpenPositions[0]
		w.openEntry = &openPositionEntry{
			Side:       p.Side,
			EntryTime:  p.OpenedAt,
			EntryPrice: decimal.NewFromFloat(p.AvgEntryPrice),
			Qty:        p.Qty,
		}
	}

	if err := w.loadWarmup(ctx); err != nil {
		return err
	}

	e.workers[rt.ID] = w
	go w.run()
	return nil
}

// OnDeploy handles DeploymentActivated by loading warmup history and starting the deployment worker.
func (e *PaperEngine) OnDeploy(ctx context.Context, ev paper.DeploymentActivated) error {
	if e.cfg.PaperStore == nil {
		return errors.New("engine: PaperStore is required for OnDeploy")
	}
	detail, err := e.cfg.PaperStore.GetDeployment(ctx, ev.DeploymentID, ev.UserID)
	if err != nil {
		return err
	}
	var resting []paperledger.Order
	if e.cfg.Ledger != nil {
		resting, err = e.cfg.Ledger.ListRestingOrders(ctx, ev.DeploymentID)
		if err != nil {
			return err
		}
	}
	rt := paperledger.ActiveDeploymentRuntime{
		Deployment:    detail.Deployment,
		LotSize:       1,
		TickSize:      0.05,
		Wallet:        detail.Wallet,
		OpenPositions: detail.Positions,
		RestingOrders: resting,
	}
	return e.StartWorker(ctx, rt)
}

// OnStop handles DeploymentPaused and DeploymentKilled by stopping the worker.
func (e *PaperEngine) OnStop(ctx context.Context, ev paper.Event) error {
	var depID string
	var isKill bool
	switch v := ev.(type) {
	case paper.DeploymentPaused:
		depID = v.DeploymentID
	case paper.DeploymentKilled:
		depID = v.DeploymentID
		isKill = true
	default:
		return nil
	}

	e.mu.Lock()
	w, ok := e.workers[depID]
	if ok {
		delete(e.workers, depID)
	}
	e.mu.Unlock()

	if ok {
		w.stop()
		if isKill && e.cfg.Ledger != nil {
			for _, ord := range w.resting {
				ord.Status = paperledger.OrderStatusCancelled
				_ = e.cfg.Ledger.UpdateOrder(ctx, ord)
			}
		}
	}
	return nil
}

// OnBarClosed fans out ev to all active deployment workers matching (StockID, Timeframe).
func (e *PaperEngine) OnBarClosed(ctx context.Context, ev agg.BarClosed) error {
	e.mu.RLock()
	targets := make([]*deploymentWorker, 0)
	for _, w := range e.workers {
		if int32(w.rt.StockID) == ev.StockID && w.rt.Timeframe == string(ev.TF) {
			targets = append(targets, w)
		}
	}
	e.mu.RUnlock()

	for _, w := range targets {
		select {
		case w.queue <- ev:
		case <-ctx.Done():
			return ctx.Err()
		case <-w.stopCh:
		}
	}
	return nil
}

// StopAll gracefully shuts down all active deployment workers.
func (e *PaperEngine) StopAll() {
	e.mu.Lock()
	e.closed = true
	ws := make([]*deploymentWorker, 0, len(e.workers))
	for id, w := range e.workers {
		ws = append(ws, w)
		delete(e.workers, id)
	}
	e.mu.Unlock()

	for _, w := range ws {
		w.stop()
	}
}

// Recover reloads ACTIVE deployments from the ledger store, catches up missed bars, and starts workers.
func (e *PaperEngine) Recover(ctx context.Context) error {
	if e.cfg.Ledger == nil {
		return nil
	}
	active, err := e.cfg.Ledger.LoadActiveDeployments(ctx)
	if err != nil {
		return err
	}
	for _, rt := range active {
		if err := e.StartWorker(ctx, rt); err != nil {
			return err
		}
		if rt.LastBarTime != nil && e.cfg.Candles != nil {
			tf, tfErr := candles.ParseTimeframe(rt.Timeframe)
			if tfErr == nil {
				missed, rErr := e.cfg.Candles.Range(ctx, int(rt.StockID), tf, rt.LastBarTime.Add(time.Second), time.Now().UTC())
				if rErr == nil {
					for _, bar := range missed {
						_ = e.OnBarClosed(ctx, agg.BarClosed{
							StockID: int32(rt.StockID),
							TF:      tf,
							Candle:  bar,
						})
					}
				}
			}
		}
	}
	return nil
}

// Replay runs a deterministic bar sequence for a deployment and returns its LedgerDiff.
func (e *PaperEngine) Replay(ctx context.Context, deploymentID string, bars []agg.BarClosed) (LedgerDiff, error) {
	if e.cfg.PaperStore == nil {
		return LedgerDiff{}, errors.New("engine: PaperStore is required for Replay")
	}
	detail, err := e.cfg.PaperStore.GetDeployment(ctx, deploymentID, "")
	if err != nil {
		return LedgerDiff{}, err
	}

	rt := paperledger.ActiveDeploymentRuntime{
		Deployment: detail.Deployment,
		LotSize:    1,
		TickSize:   0.05,
		Wallet: paperstore.Wallet{
			DeploymentID:   detail.ID,
			InitialCapital: detail.InitialCapital,
			Cash:           detail.InitialCapital,
			Equity:         detail.InitialCapital,
		},
	}

	w := &deploymentWorker{
		eng:      e,
		rt:       rt,
		wallet:   rt.Wallet,
		slippage: SlippageFromConfig(rt.SlippageConfig),
		tickSize: decimal.RequireFromString("0.05"),
		warmedUp: e.cfg.WarmupBars == 0,
	}
	if err := w.loadWarmup(ctx); err != nil {
		return LedgerDiff{}, err
	}

	for _, bar := range bars {
		if err := w.processBar(ctx, bar, true); err != nil {
			return LedgerDiff{}, err
		}
	}

	var trades []paperledger.Trade
	var events []paperledger.LedgerEvent
	if e.cfg.Ledger != nil {
		trades, err = e.cfg.Ledger.ListTrades(ctx, deploymentID)
		if err != nil {
			return LedgerDiff{}, err
		}
		events, err = e.cfg.Ledger.ListLedgerEvents(ctx, deploymentID)
		if err != nil {
			return LedgerDiff{}, err
		}
	}

	h := sha256.New()
	for _, ev := range events {
		_, _ = h.Write([]byte(ev.EventHash))
	}

	return LedgerDiff{
		DeploymentID: deploymentID,
		TradeCount:   len(trades),
		FinalEquity:  w.wallet.Equity,
		LedgerHash:   hex.EncodeToString(h.Sum(nil)),
		Trades:       trades,
		Events:       events,
	}, nil
}

func (w *deploymentWorker) stop() {
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	<-w.doneCh
}

func (w *deploymentWorker) run() {
	defer close(w.doneCh)
	for {
		select {
		case <-w.stopCh:
			return
		case ev := <-w.queue:
			ctx := context.Background()
			if err := w.processBar(ctx, ev, false); err != nil {
				w.eng.cfg.Logger.Error("paper worker failed processing bar",
					slog.String("deployment_id", w.rt.ID),
					slog.Time("bucket_time", ev.Candle.BucketTime),
					slog.String("error", err.Error()),
				)
			}
		}
	}
}

func (w *deploymentWorker) loadWarmup(ctx context.Context) error {
	if w.eng.cfg.WarmupBars == 0 {
		w.warmedUp = true
		return nil
	}
	if w.eng.cfg.Candles == nil {
		w.warmedUp = false
		return nil
	}
	tf, err := candles.ParseTimeframe(w.rt.Timeframe)
	if err != nil {
		return err
	}
	latest, err := w.eng.cfg.Candles.Latest(ctx, int(w.rt.StockID), tf)
	if err != nil {
		if errors.Is(err, candles.ErrNotFound) {
			w.warmedUp = false
			return nil
		}
		return err
	}
	endAt := latest.BucketTime
	if w.rt.LastBarTime != nil && w.rt.LastBarTime.Before(endAt) {
		endAt = *w.rt.LastBarTime
	}
	from := endAt.Add(-time.Duration(w.eng.cfg.WarmupBars*24) * time.Hour)
	hist, err := w.eng.cfg.Candles.Range(ctx, int(w.rt.StockID), tf, from, endAt)
	if err != nil {
		return err
	}
	if len(hist) > w.eng.cfg.MaxBarWindow {
		hist = hist[len(hist)-w.eng.cfg.MaxBarWindow:]
	}
	w.bars = hist
	w.warmedUp = len(w.bars) >= w.eng.cfg.WarmupBars
	return nil
}

func (w *deploymentWorker) processBar(ctx context.Context, ev agg.BarClosed, isReplay bool) error {
	bt := ev.Candle.BucketTime.UTC()

	// 1. Market-hours guard (when Calendar is configured).
	if w.eng.cfg.Calendar != nil && !w.eng.cfg.Calendar.IsOpen(bt) {
		w.publish(ctx, BarSkipped{DeploymentID: w.rt.ID, Reason: "market_closed", BucketTime: bt})
		return nil
	}

	// 2. Deduplication: Redis SETNX + DB unique constraint.
	if !isReplay && w.eng.cfg.Dedupe != nil {
		claimed, err := w.eng.cfg.Dedupe.TryClaim(ctx, w.rt.ID, bt)
		if err != nil {
			return fmt.Errorf("dedupe claim: %w", err)
		}
		if !claimed {
			return nil
		}
	}
	if w.eng.cfg.Ledger != nil {
		claimed, err := w.eng.cfg.Ledger.TryClaimBarEvaluation(ctx, w.rt.ID, bt)
		if err != nil {
			return fmt.Errorf("db claim bar evaluation: %w", err)
		}
		if !claimed {
			return nil
		}
	}

	// Append bar to bounded history window.
	w.bars = append(w.bars, ev.Candle)
	if len(w.bars) > w.eng.cfg.MaxBarWindow {
		w.bars = w.bars[len(w.bars)-w.eng.cfg.MaxBarWindow:]
	}

	// 3. Warmup gate.
	if !w.warmedUp {
		if len(w.bars) >= w.eng.cfg.WarmupBars {
			w.warmedUp = true
		} else {
			if w.eng.cfg.Ledger != nil {
				_ = w.eng.cfg.Ledger.UpdateBarEvaluation(ctx, w.rt.ID, bt, 0, paperledger.EvalStatusSkipped, "warmup_incomplete")
				_, _ = w.eng.cfg.Ledger.AppendLedgerEvent(ctx, w.rt.ID, bt, string(EventBarSkipped), map[string]any{"reason": "warmup_incomplete"})
			}
			w.publish(ctx, BarSkipped{DeploymentID: w.rt.ID, Reason: "warmup_incomplete", BucketTime: bt})
			return nil
		}
	}

	// 4. Evaluate resting orders against this bar before new signals.
	if err := w.evaluateRestingOrders(ctx, ev.Candle); err != nil {
		return err
	}

	// 5. Call Python evaluator with tight timeout; degraded mode on timeout.
	if w.eng.eval == nil {
		return nil
	}
	dec, err := w.eng.eval.EvaluateBar(ctx, EvaluateRequest{
		DeploymentID: w.rt.ID,
		SourceRef:    w.rt.SourceRef,
		Symbol:       w.rt.Symbol,
		Timeframe:    w.rt.Timeframe,
		Bars:         w.bars,
	})
	if err != nil {
		if errors.Is(err, ErrEvaluationTimeout) {
			if w.eng.cfg.Ledger != nil {
				_ = w.eng.cfg.Ledger.UpdateBarEvaluation(ctx, w.rt.ID, bt, 0, paperledger.EvalStatusTimeout, err.Error())
				_, _ = w.eng.cfg.Ledger.AppendLedgerEvent(ctx, w.rt.ID, bt, string(EventEvaluationTimeout), map[string]any{"error": err.Error()})
			}
			w.publish(ctx, EvaluationTimeout{DeploymentID: w.rt.ID, BucketTime: bt, Err: err.Error()})
			return nil
		}
		return fmt.Errorf("evaluate bar: %w", err)
	}

	if w.eng.cfg.Ledger != nil {
		_ = w.eng.cfg.Ledger.UpdateBarEvaluation(ctx, w.rt.ID, bt, dec.Signal, paperledger.EvalStatusEvaluated, "")
	}

	// 6. Act on signal deterministically.
	return w.handleSignal(ctx, ev.Candle, dec)
}

func (w *deploymentWorker) evaluateRestingOrders(ctx context.Context, bar candles.Candle) error {
	if len(w.resting) == 0 {
		return nil
	}
	remaining := make([]paperledger.Order, 0, len(w.resting))
	for _, ord := range w.resting {
		outcome, err := EvaluateRestingOrder(ord, bar, w.tickSize, w.slippage, w.eng.cfg.ParticipationCap, w.eng.cfg.Segment)
		if err != nil {
			return err
		}
		switch {
		case outcome.Filled:
			ord.Status = paperledger.OrderStatusFilled
			ord.FilledQty = outcome.FilledQty
			fp, _ := outcome.FillPrice.Float64()
			chF, _ := outcome.Charges.Float64()
			ord.FilledPrice = &fp
			ord.Charges = chF
			if w.eng.cfg.Ledger != nil {
				if err := w.eng.cfg.Ledger.UpdateOrder(ctx, ord); err != nil {
					return err
				}
			}
			if err := w.recordFill(ctx, ord.ID, ord.Side, outcome.FilledQty, outcome.FillPrice, outcome.Charges, bar.BucketTime); err != nil {
				return err
			}
		case outcome.Triggered:
			ord.Status = paperledger.OrderStatusTriggered
			if w.eng.cfg.Ledger != nil {
				if err := w.eng.cfg.Ledger.UpdateOrder(ctx, ord); err != nil {
					return err
				}
			}
			remaining = append(remaining, ord)
		case outcome.Expired:
			ord.Status = paperledger.OrderStatusExpired
			if w.eng.cfg.Ledger != nil {
				_ = w.eng.cfg.Ledger.UpdateOrder(ctx, ord)
			}
		case outcome.Rejected:
			ord.Status = paperledger.OrderStatusRejected
			ord.RejectReason = outcome.RejectReason
			if w.eng.cfg.Ledger != nil {
				_ = w.eng.cfg.Ledger.UpdateOrder(ctx, ord)
			}
			w.publish(ctx, OrderRejected{DeploymentID: w.rt.ID, Reason: outcome.RejectReason, BucketTime: bar.BucketTime})
		default:
			remaining = append(remaining, ord)
		}
	}
	w.resting = remaining
	return nil
}

func (w *deploymentWorker) handleSignal(ctx context.Context, bar candles.Candle, dec Decision) error {
	if dec.Signal == 0 {
		return nil
	}
	bt := bar.BucketTime.UTC()

	var side costs.Side
	var qty int
	if dec.Signal > 0 {
		if w.openEntry != nil {
			return nil // already long
		}
		side = costs.SideBuy
		lot := w.rt.LotSize
		if lot < 1 {
			lot = 1
		}
		closePrice, err := candles.NumericToFloat64(bar.Close)
		if err != nil {
			return err
		}
		res, err := w.eng.sizing.Compute(sizing.SizingContext{
			Equity:  w.wallet.Equity,
			Cash:    w.wallet.Cash,
			Price:   closePrice,
			LotSize: lot,
			Mode:    w.rt.SizingMode,
			Value:   w.rt.SizingValue,
		})
		if err != nil {
			return err
		}
		qty = res.Qty
		if qty <= 0 {
			w.publish(ctx, OrderRejected{DeploymentID: w.rt.ID, Reason: res.Reason, BucketTime: bt})
			return nil
		}
	} else {
		if w.openEntry == nil {
			return nil // no open long to exit (shorting out of scope unless allow_short)
		}
		side = costs.SideSell
		qty = w.openEntry.Qty
	}

	// Pre-trade risk hook (SS-027).
	if w.eng.cfg.PreTradeHook != nil {
		hookPrice, _ := candles.NumericToFloat64(bar.Close)
		if err := w.eng.cfg.PreTradeHook(ctx, PreTradeRequest{
			DeploymentID: w.rt.ID,
			Side:         string(side),
			Qty:          qty,
			Price:        hookPrice,
			BucketTime:   bt,
		}); err != nil {
			if w.eng.cfg.Ledger != nil {
				_, _ = w.eng.cfg.Ledger.AppendLedgerEvent(ctx, w.rt.ID, bt, string(EventOrderRejected), map[string]any{"reason": err.Error()})
			}
			w.publish(ctx, OrderRejected{DeploymentID: w.rt.ID, Reason: err.Error(), BucketTime: bt})
			return nil
		}
	}

	ot := paperledger.OrderType(dec.OrderType)
	if ot == "" {
		ot = paperledger.OrderTypeMarket
	}
	tif := paperledger.TimeInForce(dec.TIF)
	if tif == "" {
		tif = paperledger.TIFDay
	}

	// Resting order types (LIMIT, SL, SL-M)
	if ot != paperledger.OrderTypeMarket {
		ord := paperledger.Order{
			DeploymentID: w.rt.ID,
			BucketTime:   bt,
			Side:         string(side),
			OrderType:    ot,
			TIF:          tif,
			Qty:          qty,
			LimitPrice:   dec.LimitPrice,
			TriggerPrice: dec.Trigger,
			Status:       paperledger.OrderStatusPending,
		}
		if w.eng.cfg.Ledger != nil {
			var err error
			ord, err = w.eng.cfg.Ledger.CreateOrder(ctx, ord)
			if err != nil {
				return err
			}
			_, _ = w.eng.cfg.Ledger.AppendLedgerEvent(ctx, w.rt.ID, bt, "OrderPlaced", ord)
		}
		w.resting = append(w.resting, ord)
		return nil
	}

	// MARKET order: immediate fill on current bar.
	outcome, err := ExecuteMarketOrder(side, qty, bar, w.tickSize, w.slippage, w.eng.cfg.ParticipationCap, w.eng.cfg.Segment)
	if err != nil {
		return err
	}
	if outcome.Rejected {
		ord := paperledger.Order{
			DeploymentID: w.rt.ID,
			BucketTime:   bt,
			Side:         string(side),
			OrderType:    paperledger.OrderTypeMarket,
			TIF:          tif,
			Qty:          qty,
			Status:       paperledger.OrderStatusRejected,
			RejectReason: outcome.RejectReason,
		}
		if w.eng.cfg.Ledger != nil {
			_, _ = w.eng.cfg.Ledger.CreateOrder(ctx, ord)
			_, _ = w.eng.cfg.Ledger.AppendLedgerEvent(ctx, w.rt.ID, bt, string(EventOrderRejected), map[string]any{"reason": outcome.RejectReason})
		}
		w.publish(ctx, OrderRejected{DeploymentID: w.rt.ID, Reason: outcome.RejectReason, BucketTime: bt})
		return nil
	}

	fp, _ := outcome.FillPrice.Float64()
	chF, _ := outcome.Charges.Float64()
	ord := paperledger.Order{
		DeploymentID: w.rt.ID,
		BucketTime:   bt,
		Side:         string(side),
		OrderType:    paperledger.OrderTypeMarket,
		TIF:          tif,
		Qty:          qty,
		Status:       paperledger.OrderStatusFilled,
		FilledQty:    outcome.FilledQty,
		FilledPrice:  &fp,
		Charges:      chF,
	}
	if w.eng.cfg.Ledger != nil {
		ord, err = w.eng.cfg.Ledger.CreateOrder(ctx, ord)
		if err != nil {
			return err
		}
	}
	if ord.ID == "" {
		ord.ID = fmt.Sprintf("%s-%d-%s", w.rt.ID, bt.UnixNano(), side)
	}
	return w.recordFill(ctx, ord.ID, string(side), outcome.FilledQty, outcome.FillPrice, outcome.Charges, bt)
}

func (w *deploymentWorker) recordFill(
	ctx context.Context,
	fillID, side string,
	qty int,
	fillPrice, charges decimal.Decimal,
	bt time.Time,
) error {
	fp, _ := fillPrice.Float64()
	chF, _ := charges.Float64()

	if w.eng.cfg.PaperStore != nil {
		updated, err := w.eng.cfg.PaperStore.ApplyFill(ctx, w.rt.ID, paperstore.ApplyFillInput{
			FillID:  fillID,
			Side:    paperstore.FillSide(side),
			Qty:     qty,
			Price:   fp,
			Charges: chF,
		})
		if err != nil {
			return err
		}
		w.wallet = *updated
	}

	if side == string(costs.SideBuy) {
		w.openEntry = &openPositionEntry{
			Side:         side,
			EntryTime:    bt,
			EntryPrice:   fillPrice,
			EntryCharges: charges,
			Qty:          qty,
		}
	} else if w.openEntry != nil {
		qtyDec := decimal.NewFromInt(int64(qty))
		gross := costs.Money(fillPrice.Sub(w.openEntry.EntryPrice).Mul(qtyDec))
		totalCharges := costs.Money(w.openEntry.EntryCharges.Add(charges))
		net := costs.Money(gross.Sub(totalCharges))
		grossF, _ := gross.Float64()
		totChF, _ := totalCharges.Float64()
		netF, _ := net.Float64()
		entryPF, _ := w.openEntry.EntryPrice.Float64()

		if w.eng.cfg.Ledger != nil {
			if _, err := w.eng.cfg.Ledger.InsertTrade(ctx, paperledger.Trade{
				DeploymentID:    w.rt.ID,
				Side:            w.openEntry.Side,
				EntryTime:       w.openEntry.EntryTime,
				EntryPrice:      entryPF,
				ExitTime:        bt,
				ExitPrice:       fp,
				Qty:             qty,
				GrossPnl:        grossF,
				ChargesAndTaxes: totChF,
				NetPnl:          netF,
				IsWin:           net.IsPositive(),
			}); err != nil {
				return err
			}
		}
		w.openEntry = nil
	}

	evPayload := TradeExecuted{
		DeploymentID: w.rt.ID,
		StockID:      w.rt.StockID,
		Symbol:       w.rt.Symbol,
		Side:         side,
		Qty:          qty,
		Price:        fp,
		Charges:      chF,
		BucketTime:   bt,
	}
	if w.eng.cfg.Ledger != nil {
		// Hash deployment-agnostic fields so identical bar sequences yield identical EventHash/LedgerHash.
		ledgerPayload := map[string]any{
			"stock_id":    w.rt.StockID,
			"symbol":      w.rt.Symbol,
			"side":        side,
			"qty":         qty,
			"price":       fp,
			"charges":     chF,
			"bucket_time": bt,
		}
		if _, err := w.eng.cfg.Ledger.AppendLedgerEvent(ctx, w.rt.ID, bt, string(EventTradeExecuted), ledgerPayload); err != nil {
			return err
		}
	}
	w.publish(ctx, evPayload)
	return nil
}

func (w *deploymentWorker) publish(ctx context.Context, ev paper.Event) {
	if w.eng.cfg.Bus != nil {
		_ = w.eng.cfg.Bus.Publish(ctx, ev)
	}
}
