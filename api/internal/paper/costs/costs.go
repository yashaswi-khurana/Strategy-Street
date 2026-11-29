package costs

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// Side represents order direction for cost and slippage calculations.
type Side string

const (
	SideBuy  Side = "BUY"
	SideSell Side = "SELL"
)

// Segment represents NSE equity segment for statutory charges.
type Segment string

const (
	SegmentIntraday Segment = "equity_intraday"
	SegmentDelivery Segment = "equity_delivery"
)

var oneCrore = decimal.NewFromInt(10_000_000)

// Money rounds a Decimal monetary value to paise (0.01 INR) using ROUND_HALF_UP.
func Money(v decimal.Decimal) decimal.Decimal {
	return v.Round(2)
}

// SegmentRates mirrors engine/costs/config.yaml for a single market segment.
type SegmentRates struct {
	BrokeragePct   decimal.Decimal
	BrokerageCap   decimal.Decimal
	STTBuyPct      decimal.Decimal
	STTSellPct     decimal.Decimal
	ExchangeTxnPct decimal.Decimal
	SEBIPerCrore   decimal.Decimal
	StampBuyPct    decimal.Decimal
	StampSellPct   decimal.Decimal
	GSTPct         decimal.Decimal
}

// CostConfig holds versioned statutory cost schedules.
type CostConfig struct {
	Version  string
	Currency string
	Segments map[Segment]SegmentRates
}

// DefaultCostConfig returns the v1.0.0 NSE Cash Market schedule matching engine/costs/config.yaml.
func DefaultCostConfig() CostConfig {
	return CostConfig{
		Version:  "1.0.0",
		Currency: "INR",
		Segments: map[Segment]SegmentRates{
			SegmentIntraday: {
				BrokeragePct:   decimal.RequireFromString("0.0003"),
				BrokerageCap:   decimal.RequireFromString("20.00"),
				STTBuyPct:      decimal.Zero,
				STTSellPct:     decimal.RequireFromString("0.00025"),
				ExchangeTxnPct: decimal.RequireFromString("0.0000297"),
				SEBIPerCrore:   decimal.RequireFromString("10.00"),
				StampBuyPct:    decimal.RequireFromString("0.00003"),
				StampSellPct:   decimal.Zero,
				GSTPct:         decimal.RequireFromString("0.18"),
			},
			SegmentDelivery: {
				BrokeragePct:   decimal.RequireFromString("0.0003"),
				BrokerageCap:   decimal.RequireFromString("20.00"),
				STTBuyPct:      decimal.RequireFromString("0.001"),
				STTSellPct:     decimal.RequireFromString("0.001"),
				ExchangeTxnPct: decimal.RequireFromString("0.0000297"),
				SEBIPerCrore:   decimal.RequireFromString("10.00"),
				StampBuyPct:    decimal.RequireFromString("0.00015"),
				StampSellPct:   decimal.Zero,
				GSTPct:         decimal.RequireFromString("0.18"),
			},
		},
	}
}

// Charges holds itemized statutory charges for a single executed order.
type Charges struct {
	Brokerage decimal.Decimal
	STT       decimal.Decimal
	Exchange  decimal.Decimal
	SEBI      decimal.Decimal
	Stamp     decimal.Decimal
	GST       decimal.Decimal
}

// Total returns total charges rounded to paise.
func (c Charges) Total() decimal.Decimal {
	return Money(c.Brokerage.Add(c.STT).Add(c.Exchange).Add(c.SEBI).Add(c.Stamp).Add(c.GST))
}

// ChargesFor computes itemized Indian statutory charges for a given turnover, mirroring engine/costs/india.py.
func ChargesFor(side Side, segment Segment, turnover decimal.Decimal, cfg *CostConfig) (Charges, error) {
	if turnover.IsNegative() {
		return Charges{}, fmt.Errorf("costs: turnover must be non-negative, got %s", turnover.String())
	}
	active := DefaultCostConfig()
	if cfg != nil {
		active = *cfg
	}
	rates, ok := active.Segments[segment]
	if !ok {
		return Charges{}, fmt.Errorf("costs: unknown segment %q", segment)
	}

	rawBrokerage := turnover.Mul(rates.BrokeragePct)
	brokerage := rawBrokerage
	if brokerage.GreaterThan(rates.BrokerageCap) {
		brokerage = rates.BrokerageCap
	}
	brokerage = Money(brokerage)

	sttRate := rates.STTSellPct
	if side == SideBuy {
		sttRate = rates.STTBuyPct
	}
	stt := Money(turnover.Mul(sttRate))
	exchange := Money(turnover.Mul(rates.ExchangeTxnPct))

	sebiRate := rates.SEBIPerCrore.Div(oneCrore)
	sebi := Money(turnover.Mul(sebiRate))

	stampRate := rates.StampSellPct
	if side == SideBuy {
		stampRate = rates.StampBuyPct
	}
	stamp := Money(turnover.Mul(stampRate))

	gstBase := brokerage.Add(exchange).Add(sebi)
	gst := Money(gstBase.Mul(rates.GSTPct))

	return Charges{
		Brokerage: brokerage,
		STT:       stt,
		Exchange:  exchange,
		SEBI:      sebi,
		Stamp:     stamp,
		GST:       gst,
	}, nil
}

// MaxFillable returns the deterministic integer maximum fillable quantity for a bar,
// mirroring engine/costs/participation.py (e.g. bar_volume=200, cap_pct=0.10 -> 20).
func MaxFillable(barVolume int64, capPct decimal.Decimal) (int, error) {
	if barVolume < 0 {
		return 0, fmt.Errorf("costs: bar_volume must be >= 0, got %d", barVolume)
	}
	if capPct.IsNegative() || capPct.GreaterThan(decimal.NewFromInt(1)) {
		return 0, fmt.Errorf("costs: cap_pct must be in [0, 1], got %s", capPct.String())
	}
	raw := decimal.NewFromInt(barVolume).Mul(capPct).Floor()
	return int(raw.IntPart()), nil
}

// ApplyParticipationCap caps requestedQty by the bar's participation limit.
func ApplyParticipationCap(requestedQty int, barVolume int64, capPct decimal.Decimal) (int, error) {
	if requestedQty < 0 {
		return 0, fmt.Errorf("costs: requested_qty must be >= 0, got %d", requestedQty)
	}
	maxQty, err := MaxFillable(barVolume, capPct)
	if err != nil {
		return 0, err
	}
	if requestedQty < maxQty {
		return requestedQty, nil
	}
	return maxQty, nil
}

// SlippageModel computes non-negative adverse price adjustment before tick rounding.
type SlippageModel interface {
	Delta(refPrice, tickSize decimal.Decimal) decimal.Decimal
}

// FixedTicksSlippage adds a fixed number of ticks of adverse slippage.
type FixedTicksSlippage struct {
	Ticks int
}

func (m FixedTicksSlippage) Delta(_, tickSize decimal.Decimal) decimal.Decimal {
	if m.Ticks <= 0 {
		return decimal.Zero
	}
	return decimal.NewFromInt(int64(m.Ticks)).Mul(tickSize)
}

// PercentSlippage adds percentage-of-price adverse slippage (e.g. 0.0005 for 5 bps).
type PercentSlippage struct {
	Rate decimal.Decimal
}

func (m PercentSlippage) Delta(refPrice, _ decimal.Decimal) decimal.Decimal {
	if m.Rate.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero
	}
	return refPrice.Mul(m.Rate)
}

// RoundToTick rounds a Decimal price to the nearest valid tick increment using ROUND_HALF_UP.
func RoundToTick(price, tickSize decimal.Decimal) (decimal.Decimal, error) {
	if !tickSize.IsPositive() {
		return decimal.Zero, fmt.Errorf("costs: tick_size must be positive, got %s", tickSize.String())
	}
	ticks := price.Div(tickSize).Round(0)
	return ticks.Mul(tickSize).Round(4), nil
}

// FillPrice computes tick-aligned adverse fill price (BUY pays up, SELL receives less).
func FillPrice(side Side, refPrice, tickSize decimal.Decimal, model SlippageModel) (decimal.Decimal, error) {
	if !refPrice.IsPositive() {
		return decimal.Zero, fmt.Errorf("costs: ref_price must be positive, got %s", refPrice.String())
	}
	if !tickSize.IsPositive() {
		return decimal.Zero, fmt.Errorf("costs: tick_size must be positive, got %s", tickSize.String())
	}
	adj := decimal.Zero
	if model != nil {
		adj = model.Delta(refPrice, tickSize)
	}
	if adj.IsNegative() {
		return decimal.Zero, fmt.Errorf("costs: slippage delta must be non-negative, got %s", adj.String())
	}

	raw := refPrice.Add(adj)
	if side == SideSell {
		raw = refPrice.Sub(adj)
	}
	if !raw.IsPositive() {
		return decimal.Zero, fmt.Errorf("costs: adverse fill price became non-positive: %s", raw.String())
	}
	return RoundToTick(raw, tickSize)
}
