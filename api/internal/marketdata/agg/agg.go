package agg

import (
	"sort"
	"sync"
	"time"

	"github.com/strategy-street/api/internal/marketcal"
	"github.com/strategy-street/api/internal/store/candles"
)

type openBar struct {
	bucketTime time.Time
	open       float64
	high       float64
	low        float64
	close      float64
	volume     int64
	oi         int64
}

type seriesState struct {
	open             *openBar
	lastClosedBucket time.Time
}

// BarAggregator aggregates ticks into 1s and 1m (and optionally live 5m) bars deterministically.
type BarAggregator struct {
	cal     *marketcal.Calendar
	clock   Clock
	ring    *RingBuffer
	bus     *EventBus
	metrics *Metrics
	tfs     []candles.Timeframe

	mu     sync.Mutex
	states map[seriesKey]*seriesState
}

var _ Aggregator = (*BarAggregator)(nil)

// NewAggregator constructs a BarAggregator with the provided configuration.
func NewAggregator(cfg Config) *BarAggregator {
	cal := cfg.Calendar
	if cal == nil {
		cal = marketcal.NewDefaultCalendar()
	}
	clk := cfg.Clock
	if clk == nil {
		clk = RealClock{}
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}
	tfs := cfg.Timeframes
	if len(tfs) == 0 {
		tfs = []candles.Timeframe{candles.Timeframe1s, candles.Timeframe1m}
		if cfg.EnableLive5m {
			tfs = append(tfs, candles.Timeframe5m)
		}
	}

	return &BarAggregator{
		cal:     cal,
		clock:   clk,
		ring:    NewRingBuffer(cfg.RingCapacity),
		bus:     cfg.Bus,
		metrics: metrics,
		tfs:     tfs,
		states:  make(map[seriesKey]*seriesState),
	}
}

// Metrics returns the aggregator metrics collector.
func (a *BarAggregator) Metrics() *Metrics {
	return a.metrics
}

// Clock returns the configured Clock.
func (a *BarAggregator) Clock() Clock {
	return a.clock
}

// OnTick processes a single tick deterministically, returning any closed bars in total sorted order.
func (a *BarAggregator) OnTick(t Tick) []BarClosed {
	a.metrics.incTicksIn()

	if t.StockID <= 0 || t.TS.IsZero() || t.LTP < 0 || t.Volume < 0 {
		a.metrics.incDroppedTicks()
		return nil
	}
	if !a.cal.IsOpen(t.TS) {
		a.metrics.incDroppedTicks()
		return nil
	}

	var closed []BarClosed

	a.mu.Lock()
	for _, tf := range a.tfs {
		bucketTime := tf.Align(t.TS)
		key := seriesKey{stockID: t.StockID, tf: tf}
		st, ok := a.states[key]
		if !ok {
			st = &seriesState{}
			a.states[key] = st
		}

		if !st.lastClosedBucket.IsZero() && !bucketTime.After(st.lastClosedBucket) {
			a.metrics.incLateDropped()
			continue
		}

		if st.open != nil && bucketTime.After(st.open.bucketTime) {
			bc := a.closeBarLocked(t.StockID, tf, st)
			closed = append(closed, bc)
		}

		if st.open == nil {
			st.open = &openBar{
				bucketTime: bucketTime,
				open:       t.LTP,
				high:       t.LTP,
				low:        t.LTP,
				close:      t.LTP,
				volume:     t.Volume,
				oi:         int64(t.OI),
			}
		} else {
			if t.LTP > st.open.high {
				st.open.high = t.LTP
			}
			if t.LTP < st.open.low {
				st.open.low = t.LTP
			}
			st.open.close = t.LTP
			st.open.volume += t.Volume
			st.open.oi = int64(t.OI)
		}
	}
	a.mu.Unlock()

	if len(closed) > 0 {
		sortBarClosed(closed)
		a.bus.Publish(closed...)
	}
	return closed
}

// Snapshot returns a copy of the buffered closed bars for (stockID, tf).
func (a *BarAggregator) Snapshot(stockID int32, tf candles.Timeframe) []candles.Candle {
	return a.ring.Snapshot(stockID, tf)
}

// ForceClose closes the open bar for (stockID, tf) if its bucket_time <= at.
// Returns (BarClosed, true) if an open bar was closed, or (zero, false) otherwise.
func (a *BarAggregator) ForceClose(stockID int32, tf candles.Timeframe, at time.Time) (BarClosed, bool) {
	atUTC := at.UTC()
	a.mu.Lock()
	key := seriesKey{stockID: stockID, tf: tf}
	st, ok := a.states[key]
	if !ok || st.open == nil || st.open.bucketTime.After(atUTC) {
		a.mu.Unlock()
		return BarClosed{}, false
	}
	bc := a.closeBarLocked(stockID, tf, st)
	a.mu.Unlock()

	a.bus.Publish(bc)
	return bc, true
}

// ForceCloseAll force-closes all open bars whose bucket_time <= at, returning them in deterministic order.
func (a *BarAggregator) ForceCloseAll(at time.Time) []BarClosed {
	atUTC := at.UTC()
	var closed []BarClosed

	a.mu.Lock()
	for key, st := range a.states {
		if st.open == nil || st.open.bucketTime.After(atUTC) {
			continue
		}
		bc := a.closeBarLocked(key.stockID, key.tf, st)
		closed = append(closed, bc)
	}
	a.mu.Unlock()

	if len(closed) > 0 {
		sortBarClosed(closed)
		a.bus.Publish(closed...)
	}
	return closed
}

func (a *BarAggregator) closeBarLocked(stockID int32, tf candles.Timeframe, st *seriesState) BarClosed {
	ob := st.open
	openNum, _ := candles.Float64ToNumeric(ob.open)
	highNum, _ := candles.Float64ToNumeric(ob.high)
	lowNum, _ := candles.Float64ToNumeric(ob.low)
	closeNum, _ := candles.Float64ToNumeric(ob.close)

	c := candles.Candle{
		StockID:    int(stockID),
		BucketTime: ob.bucketTime,
		Open:       openNum,
		High:       highNum,
		Low:        lowNum,
		Close:      closeNum,
		Volume:     ob.volume,
		OI:         ob.oi,
	}

	st.lastClosedBucket = ob.bucketTime
	st.open = nil

	a.ring.Push(stockID, tf, c)
	a.metrics.incBarsClosed(tf)

	return BarClosed{
		StockID: stockID,
		TF:      tf,
		Candle:  c,
	}
}

func sortBarClosed(events []BarClosed) {
	sort.Slice(events, func(i, j int) bool {
		if !events[i].Candle.BucketTime.Equal(events[j].Candle.BucketTime) {
			return events[i].Candle.BucketTime.Before(events[j].Candle.BucketTime)
		}
		if events[i].StockID != events[j].StockID {
			return events[i].StockID < events[j].StockID
		}
		return tfOrder(events[i].TF) < tfOrder(events[j].TF)
	})
}

func tfOrder(tf candles.Timeframe) int {
	switch tf {
	case candles.Timeframe1s:
		return 0
	case candles.Timeframe1m:
		return 1
	case candles.Timeframe5m:
		return 2
	default:
		return 3
	}
}
