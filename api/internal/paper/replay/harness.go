package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/marketdata/agg"
	"github.com/strategy-street/api/internal/paper/engine"
	"github.com/strategy-street/api/internal/paper/sizing"
	"github.com/strategy-street/api/internal/risk"
	"github.com/strategy-street/api/internal/store/candles"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

// Record executes bars against a fresh in-memory PaperEngine and captures a versioned Fixture.
func Record(
	ctx context.Context,
	scenario, deploymentID, day, symbol string,
	stockID int64,
	tf string,
	initialCapital float64,
	mode sizing.Mode,
	val float64,
	levers Levers,
	bars []FixtureBar,
	decisions []engine.Decision,
) (Fixture, error) {
	levers.BarListHash = ComputeBarListHash(bars)
	snap, err := runWithEngine(ctx, deploymentID, symbol, stockID, tf, initialCapital, mode, val, levers, bars, decisions)
	if err != nil {
		return Fixture{}, err
	}
	return Fixture{
		Version:        FixtureVersion,
		Scenario:       scenario,
		DeploymentID:   deploymentID,
		Day:            day,
		Symbol:         symbol,
		StockID:        stockID,
		Timeframe:      tf,
		InitialCapital: initialCapital,
		SizingMode:     mode,
		SizingValue:    val,
		Levers:         levers,
		Bars:           bars,
		Decisions:      decisions,
		Expected:       snap,
	}, nil
}

// Replay validates determinism levers, runs fixture.Bars through PaperEngine.Replay, and returns DiffResult.
func Replay(ctx context.Context, fixture Fixture, currentLevers Levers) (DiffResult, error) {
	currentLevers.BarListHash = ComputeBarListHash(fixture.Bars)
	if err := ValidateLevers(fixture.Levers, currentLevers); err != nil {
		return DiffResult{}, err
	}

	snap, err := runWithEngine(
		ctx,
		fixture.DeploymentID,
		fixture.Symbol,
		fixture.StockID,
		fixture.Timeframe,
		fixture.InitialCapital,
		fixture.SizingMode,
		fixture.SizingValue,
		currentLevers,
		fixture.Bars,
		fixture.Decisions,
	)
	if err != nil {
		return DiffResult{}, err
	}
	return DiffLedgers(fixture.Expected, snap, fixture.Bars), nil
}

// SaveFixture writes a Fixture as formatted JSON.
func SaveFixture(path string, f Fixture) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// LoadFixture reads a Fixture JSON file from disk.
func LoadFixture(path string) (Fixture, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Fixture{}, err
	}
	var f Fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		return Fixture{}, err
	}
	return f, nil
}

func runWithEngine(
	ctx context.Context,
	deploymentID, symbol string,
	stockID int64,
	tf string,
	initialCapital float64,
	mode sizing.Mode,
	val float64,
	levers Levers,
	bars []FixtureBar,
	decisions []engine.Decision,
) (Snapshot, error) {
	memStore := newMemPaperLedger(deploymentID, symbol, stockID, tf, initialCapital, mode, val, levers)

	parsedTF, err := candles.ParseTimeframe(tf)
	if err != nil {
		return Snapshot{}, err
	}
	aggBars := make([]agg.BarClosed, len(bars))
	for i, b := range bars {
		o, _ := candles.Float64ToNumeric(b.Open)
		h, _ := candles.Float64ToNumeric(b.High)
		l, _ := candles.Float64ToNumeric(b.Low)
		c, _ := candles.Float64ToNumeric(b.Close)
		aggBars[i] = agg.BarClosed{
			StockID: int32(b.StockID),
			TF:      parsedTF,
			Candle: candles.Candle{
				StockID:    int(b.StockID),
				BucketTime: b.BucketTime.UTC(),
				Open:       o,
				High:       h,
				Low:        l,
				Close:      c,
				Volume:     b.Volume,
			},
		}
	}

	eval := &indexedEvaluator{decisions: decisions}
	eng := engine.NewPaperEngine(engine.Config{
		Ledger:     memStore,
		PaperStore: memStore,
		RiskStore:  memStore,
		Evaluator:  eval,
		WarmupBars: 0,
	})
	diff, err := eng.Replay(ctx, deploymentID, aggBars)
	if err != nil {
		return Snapshot{}, err
	}

	fTrades := make([]FixtureTrade, len(diff.Trades))
	totalCharges := decimal.Zero
	for i, tr := range diff.Trades {
		totalCharges = totalCharges.Add(decimal.NewFromFloat(tr.ChargesAndTaxes))
		fTrades[i] = FixtureTrade{
			Side:            tr.Side,
			EntryTime:       tr.EntryTime.UTC(),
			EntryPrice:      formatPrice(tr.EntryPrice),
			ExitTime:        tr.ExitTime.UTC(),
			ExitPrice:       formatPrice(tr.ExitPrice),
			Qty:             tr.Qty,
			GrossPnl:        formatMoney(tr.GrossPnl),
			ChargesAndTaxes: formatMoney(tr.ChargesAndTaxes),
			NetPnl:          formatMoney(tr.NetPnl),
			IsWin:           tr.IsWin,
		}
	}

	return Snapshot{
		Trades:       fTrades,
		Events:       diff.Events,
		FinalEquity:  formatMoney(diff.FinalEquity),
		TotalCharges: totalCharges.StringFixed(2),
		LedgerHash:   diff.LedgerHash,
	}, nil
}

type indexedEvaluator struct {
	decisions []engine.Decision
}

func (e *indexedEvaluator) EvaluateBar(_ context.Context, req engine.EvaluateRequest) (engine.Decision, error) {
	idx := len(req.Bars) - 1
	if idx >= 0 && idx < len(e.decisions) {
		return e.decisions[idx], nil
	}
	return engine.Decision{Signal: 0}, nil
}

// memPaperLedger provides an in-memory implementation of paperstore.Store, paperledger.Store, and risk.EventStore
// for deterministic fixture recording & CI replay without requiring external database state.
type memPaperLedger struct {
	mu      sync.Mutex
	dep     paperstore.Deployment
	wallet  paperstore.Wallet
	fills   map[string]bool
	evals   map[int64]bool
	orders  []paperledger.Order
	trades  []paperledger.Trade
	events  []paperledger.LedgerEvent
	riskEvs []risk.RiskEvent
}

func newMemPaperLedger(
	depID, symbol string,
	stockID int64,
	tf string,
	initialCapital float64,
	mode sizing.Mode,
	val float64,
	levers Levers,
) *memPaperLedger {
	return &memPaperLedger{
		dep: paperstore.Deployment{
			ID:                depID,
			UserID:            "replay",
			StockID:           stockID,
			Symbol:            symbol,
			Timeframe:         tf,
			InitialCapital:    initialCapital,
			CurrentEquity:     initialCapital,
			SizingMode:        mode,
			SizingValue:       val,
			CostConfigVersion: levers.CostConfigVersion,
			SlippageConfig:    levers.SlippageConfig,
			RiskConfig:        levers.RiskConfig,
			Status:            paperstore.StatusActive,
		},
		wallet: paperstore.Wallet{
			DeploymentID:   depID,
			InitialCapital: initialCapital,
			Cash:           initialCapital,
			Equity:         initialCapital,
		},
		fills: make(map[string]bool),
		evals: make(map[int64]bool),
	}
}

func (m *memPaperLedger) CreateDeployment(_ context.Context, _ paperstore.CreateDeploymentInput) (*paperstore.DeploymentDetail, error) {
	return nil, nil
}

func (m *memPaperLedger) GetDeployment(_ context.Context, _, _ string) (*paperstore.DeploymentDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return &paperstore.DeploymentDetail{Deployment: m.dep, Wallet: m.wallet}, nil
}

func (m *memPaperLedger) ListDeployments(_ context.Context, _ paperstore.ListFilter) ([]paperstore.Deployment, error) {
	return nil, nil
}
func (m *memPaperLedger) Activate(_ context.Context, _, _ string) (*paperstore.Deployment, error) {
	return &m.dep, nil
}
func (m *memPaperLedger) Pause(_ context.Context, _, _ string) (*paperstore.Deployment, error) {
	m.dep.Status = paperstore.StatusPaused
	return &m.dep, nil
}
func (m *memPaperLedger) PauseWithReason(_ context.Context, _, _, reason string) (*paperstore.Deployment, error) {
	m.dep.Status = paperstore.StatusPaused
	m.dep.KillReason = reason
	return &m.dep, nil
}
func (m *memPaperLedger) Resume(_ context.Context, _, _ string) (*paperstore.Deployment, error) {
	m.dep.Status = paperstore.StatusActive
	return &m.dep, nil
}
func (m *memPaperLedger) Kill(_ context.Context, _, _, reason string) (*paperstore.Deployment, error) {
	m.dep.Status = paperstore.StatusKilled
	m.dep.KillReason = reason
	return &m.dep, nil
}

func (m *memPaperLedger) ApplyFill(_ context.Context, _ string, fill paperstore.ApplyFillInput) (*paperstore.Wallet, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fills[fill.FillID] {
		w := m.wallet
		return &w, nil
	}
	m.fills[fill.FillID] = true
	if fill.Side == paperstore.FillSideBuy {
		m.wallet.Cash -= float64(fill.Qty)*fill.Price + fill.Charges
		m.wallet.RealizedPnl -= fill.Charges
		m.wallet.Equity = m.wallet.Cash + float64(fill.Qty)*fill.Price
	} else {
		m.wallet.Cash += float64(fill.Qty)*fill.Price - fill.Charges
		m.wallet.Equity = m.wallet.Cash
	}
	w := m.wallet
	return &w, nil
}

func (m *memPaperLedger) TryClaimBarEvaluation(_ context.Context, _ string, bt time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := bt.UTC().UnixNano()
	if m.evals[k] {
		return false, nil
	}
	m.evals[k] = true
	return true, nil
}

func (m *memPaperLedger) UpdateBarEvaluation(_ context.Context, _ string, _ time.Time, _ int, _ paperledger.EvalStatus, _ string) error {
	return nil
}

func (m *memPaperLedger) CreateOrder(_ context.Context, o paperledger.Order) (paperledger.Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o.ID = fmt.Sprintf("ord-%d", len(m.orders)+1)
	m.orders = append(m.orders, o)
	return o, nil
}

func (m *memPaperLedger) UpdateOrder(_ context.Context, o paperledger.Order) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.orders {
		if m.orders[i].ID == o.ID {
			m.orders[i] = o
			break
		}
	}
	return nil
}

func (m *memPaperLedger) ListRestingOrders(_ context.Context, _ string) ([]paperledger.Order, error) {
	return nil, nil
}

func (m *memPaperLedger) InsertTrade(_ context.Context, tr paperledger.Trade) (paperledger.Trade, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tr.ID = fmt.Sprintf("tr-%d", len(m.trades)+1)
	m.trades = append(m.trades, tr)
	return tr, nil
}

func (m *memPaperLedger) ListTrades(_ context.Context, _ string) ([]paperledger.Trade, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]paperledger.Trade(nil), m.trades...), nil
}

func (m *memPaperLedger) AppendLedgerEvent(_ context.Context, depID string, bt time.Time, eventType string, payload any) (paperledger.LedgerEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(payload)
	seq := int64(len(m.events) + 1)
	ev := paperledger.LedgerEvent{
		DeploymentID: depID,
		Seq:          seq,
		BucketTime:   bt.UTC(),
		EventType:    eventType,
		Payload:      raw,
		EventHash:    paperledger.ComputeEventHash(seq, bt, eventType, raw),
	}
	m.events = append(m.events, ev)
	return ev, nil
}

func (m *memPaperLedger) ListLedgerEvents(_ context.Context, _ string) ([]paperledger.LedgerEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]paperledger.LedgerEvent(nil), m.events...), nil
}

func (m *memPaperLedger) LoadActiveDeployments(_ context.Context) ([]paperledger.ActiveDeploymentRuntime, error) {
	return nil, nil
}

func (m *memPaperLedger) RecordRiskEvent(_ context.Context, depID, rule string, sev risk.Severity, act risk.Action, ctxPayload any, bt time.Time) (risk.RiskEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(ctxPayload)
	ev := risk.RiskEvent{
		ID:           fmt.Sprintf("risk-%d", len(m.riskEvs)+1),
		DeploymentID: depID,
		Rule:         rule,
		Severity:     sev,
		Action:       act,
		Context:      raw,
		BarTS:        bt.UTC(),
	}
	m.riskEvs = append(m.riskEvs, ev)
	return ev, nil
}

func (m *memPaperLedger) ListRiskEventsForDay(_ context.Context, _ string, _ time.Time) ([]risk.RiskEvent, error) {
	return nil, nil
}
