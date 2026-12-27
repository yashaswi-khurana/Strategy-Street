package engine

import (
	"errors"
	"math"

	"github.com/strategy-street/api/internal/paper/costs"
	"github.com/strategy-street/api/internal/store/candles"
)

const atrBracketPeriod = 14

var errStopDistanceUnavailable = errors.New("stop_distance_unavailable")

func (w *deploymentWorker) isOpeningFill(side costs.Side) bool {
	return w.openEntry == nil || w.openEntry.Side == string(side)
}

// entryBracket returns the absolute ATR risk:reward stop/target for a new entry.
func (w *deploymentWorker) entryBracket(side costs.Side, entryPrice float64) (stopPrice, takeProfitPrice float64, err error) {
	if !w.hasRRR {
		return 0, 0, nil
	}
	if entryPrice <= 0 || w.rrrRisk <= 0 || w.rrrReward <= 0 {
		return 0, 0, errStopDistanceUnavailable
	}
	atr, ok := atrFromBars(w.bars, atrBracketPeriod)
	if !ok {
		return 0, 0, errStopDistanceUnavailable
	}
	distance := w.rrrRisk * atr / entryPrice
	if distance <= 0 || distance >= 1 {
		return 0, 0, errStopDistanceUnavailable
	}
	target := distance * (w.rrrReward / w.rrrRisk)
	if side == costs.SideSell && target >= 1 {
		target = 0.9999
	}
	if side == costs.SideBuy {
		return entryPrice * (1 - distance), entryPrice * (1 + target), nil
	}
	return entryPrice * (1 + distance), entryPrice * (1 - target), nil
}

func atrFromBars(bars []candles.Candle, period int) (float64, bool) {
	if period < 1 || len(bars) < period {
		return 0, false
	}
	first := len(bars) - period
	sum := 0.0
	for i := first; i < len(bars); i++ {
		high, hErr := candles.NumericToFloat64(bars[i].High)
		low, lErr := candles.NumericToFloat64(bars[i].Low)
		if hErr != nil || lErr != nil {
			return 0, false
		}
		tr := high - low
		if i > 0 {
			prevClose, pErr := candles.NumericToFloat64(bars[i-1].Close)
			if pErr != nil {
				return 0, false
			}
			tr = math.Max(tr, math.Max(math.Abs(high-prevClose), math.Abs(low-prevClose)))
		}
		sum += tr
	}
	atr := sum / float64(period)
	if math.IsNaN(atr) || math.IsInf(atr, 0) || atr <= 0 {
		return 0, false
	}
	return atr, true
}
