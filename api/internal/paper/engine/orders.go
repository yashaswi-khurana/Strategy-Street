package engine

import (
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/paper/costs"
	"github.com/strategy-street/api/internal/store/candles"
	"github.com/strategy-street/api/internal/store/paperledger"
)

func numericToDecimal(n pgtype.Numeric) (decimal.Decimal, error) {
	s := candles.NumericToText(n)
	if s == "" {
		return decimal.Zero, fmt.Errorf("engine: null or invalid numeric bar price")
	}
	return decimal.NewFromString(s)
}

// FillOutcome describes the result of evaluating a market or resting order against a bar.
type FillOutcome struct {
	Filled       bool
	Triggered    bool
	Expired      bool
	Rejected     bool
	RejectReason string
	FilledQty    int
	FillPrice    decimal.Decimal
	Charges      decimal.Decimal
}

// ExecuteMarketOrder evaluates a MARKET order against bar.Close using SS-016 participation cap, slippage, and charges.
func ExecuteMarketOrder(
	side costs.Side,
	requestedQty int,
	bar candles.Candle,
	tickSize decimal.Decimal,
	slippage costs.SlippageModel,
	capPct decimal.Decimal,
	segment costs.Segment,
) (FillOutcome, error) {
	cappedQty, err := costs.ApplyParticipationCap(requestedQty, bar.Volume, capPct)
	if err != nil {
		return FillOutcome{}, err
	}
	if cappedQty <= 0 {
		return FillOutcome{
			Rejected:     true,
			RejectReason: "insufficient_bar_volume",
		}, nil
	}

	refPrice, err := numericToDecimal(bar.Close)
	if err != nil {
		return FillOutcome{}, err
	}
	fillPrice, err := costs.FillPrice(side, refPrice, tickSize, slippage)
	if err != nil {
		return FillOutcome{}, err
	}

	turnover := fillPrice.Mul(decimal.NewFromInt(int64(cappedQty)))
	ch, err := costs.ChargesFor(side, segment, turnover, nil)
	if err != nil {
		return FillOutcome{}, err
	}

	return FillOutcome{
		Filled:    true,
		FilledQty: cappedQty,
		FillPrice: fillPrice,
		Charges:   ch.Total(),
	}, nil
}

// EvaluateRestingOrder evaluates a PENDING or TRIGGERED LIMIT/SL/SL-M order against a closed bar.
//
// Documented rules:
//   - LIMIT BUY: fills when bar.Low <= limit_price; ref = min(bar.Open, limit_price) + adverse slippage.
//   - LIMIT SELL: fills when bar.High >= limit_price; ref = max(bar.Open, limit_price) + adverse slippage.
//   - SL / SL-M SELL: triggers when bar.Low <= trigger_price. If bar.Open < trigger_price (gap), fills on this bar
//     at min(bar.Open, trigger_price) + adverse slippage; otherwise marks TRIGGERED and fills on the next bar's Open
//     at min(nextBar.Open, trigger_price) + adverse slippage.
//   - SL / SL-M BUY: symmetric (bar.High >= trigger_price; worse-of max(Open, trigger_price) + adverse slippage).
//   - IOC orders that do not fill on the evaluated bar expire immediately.
func EvaluateRestingOrder(
	order paperledger.Order,
	bar candles.Candle,
	tickSize decimal.Decimal,
	slippage costs.SlippageModel,
	capPct decimal.Decimal,
	segment costs.Segment,
) (FillOutcome, error) {
	side := costs.Side(order.Side)
	barOpen, err := numericToDecimal(bar.Open)
	if err != nil {
		return FillOutcome{}, err
	}
	barHigh, err := numericToDecimal(bar.High)
	if err != nil {
		return FillOutcome{}, err
	}
	barLow, err := numericToDecimal(bar.Low)
	if err != nil {
		return FillOutcome{}, err
	}

	switch order.OrderType {
	case paperledger.OrderTypeLimit:
		if order.LimitPrice == nil {
			return FillOutcome{}, fmt.Errorf("engine: LIMIT order %s missing limit_price", order.ID)
		}
		limit := decimal.NewFromFloat(*order.LimitPrice)
		var refPrice decimal.Decimal
		var crossed bool
		if side == costs.SideBuy {
			crossed = barLow.LessThanOrEqual(limit)
			refPrice = limit
			if barOpen.LessThan(limit) {
				refPrice = barOpen
			}
		} else {
			crossed = barHigh.GreaterThanOrEqual(limit)
			refPrice = limit
			if barOpen.GreaterThan(limit) {
				refPrice = barOpen
			}
		}
		if !crossed {
			if order.TIF == paperledger.TIFIOC {
				return FillOutcome{Expired: true}, nil
			}
			return FillOutcome{}, nil
		}
		return fillAtRef(side, order.Qty, bar.Volume, refPrice, tickSize, slippage, capPct, segment)

	case paperledger.OrderTypeSL, paperledger.OrderTypeSLM:
		if order.TriggerPrice == nil {
			return FillOutcome{}, fmt.Errorf("engine: %s order %s missing trigger_price", order.OrderType, order.ID)
		}
		trigger := decimal.NewFromFloat(*order.TriggerPrice)

		if order.Status == paperledger.OrderStatusTriggered {
			// Already triggered on previous bar -> fill at worse of trigger and this bar's open.
			ref := worseOfTriggerAndOpen(side, trigger, barOpen)
			if order.OrderType == paperledger.OrderTypeSL && order.LimitPrice != nil {
				limit := decimal.NewFromFloat(*order.LimitPrice)
				if (side == costs.SideBuy && ref.GreaterThan(limit)) || (side == costs.SideSell && ref.LessThan(limit)) {
					return FillOutcome{}, nil
				}
			}
			return fillAtRef(side, order.Qty, bar.Volume, ref, tickSize, slippage, capPct, segment)
		}

		// Status == PENDING: check if bar crosses trigger.
		var crossed, gappedPast bool
		if side == costs.SideSell {
			crossed = barLow.LessThanOrEqual(trigger)
			gappedPast = barOpen.LessThan(trigger)
		} else {
			crossed = barHigh.GreaterThanOrEqual(trigger)
			gappedPast = barOpen.GreaterThan(trigger)
		}
		if !crossed {
			if order.TIF == paperledger.TIFIOC {
				return FillOutcome{Expired: true}, nil
			}
			return FillOutcome{}, nil
		}

		// If bar gapped past trigger at open, fill immediately at worse of trigger/open + slippage.
		if gappedPast {
			ref := worseOfTriggerAndOpen(side, trigger, barOpen)
			if order.OrderType == paperledger.OrderTypeSL && order.LimitPrice != nil {
				limit := decimal.NewFromFloat(*order.LimitPrice)
				if (side == costs.SideBuy && ref.GreaterThan(limit)) || (side == costs.SideSell && ref.LessThan(limit)) {
					return FillOutcome{Triggered: true}, nil
				}
			}
			return fillAtRef(side, order.Qty, bar.Volume, ref, tickSize, slippage, capPct, segment)
		}

		// Crossed intraday: trigger on this bar, fill at worse of trigger / next-bar open.
		return FillOutcome{Triggered: true}, nil

	default:
		return FillOutcome{}, fmt.Errorf("engine: unsupported resting order type %q", order.OrderType)
	}
}

func worseOfTriggerAndOpen(side costs.Side, trigger, open decimal.Decimal) decimal.Decimal {
	if side == costs.SideSell {
		if open.LessThan(trigger) {
			return open
		}
		return trigger
	}
	if open.GreaterThan(trigger) {
		return open
	}
	return trigger
}

func fillAtRef(
	side costs.Side,
	requestedQty int,
	barVolume int64,
	refPrice decimal.Decimal,
	tickSize decimal.Decimal,
	slippage costs.SlippageModel,
	capPct decimal.Decimal,
	segment costs.Segment,
) (FillOutcome, error) {
	cappedQty, err := costs.ApplyParticipationCap(requestedQty, barVolume, capPct)
	if err != nil {
		return FillOutcome{}, err
	}
	if cappedQty <= 0 {
		return FillOutcome{
			Rejected:     true,
			RejectReason: "insufficient_bar_volume",
		}, nil
	}
	fillPrice, err := costs.FillPrice(side, refPrice, tickSize, slippage)
	if err != nil {
		return FillOutcome{}, err
	}
	turnover := fillPrice.Mul(decimal.NewFromInt(int64(cappedQty)))
	ch, err := costs.ChargesFor(side, segment, turnover, nil)
	if err != nil {
		return FillOutcome{}, err
	}
	return FillOutcome{
		Filled:    true,
		FilledQty: cappedQty,
		FillPrice: fillPrice,
		Charges:   ch.Total(),
	}, nil
}
