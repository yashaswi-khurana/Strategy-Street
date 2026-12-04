// Package derivatives is the F&O data foundation (SS-054): instrument parsing,
// expiry/strike resolution, lot/tick rounding and an indicative intraday margin
// model. It never calls a vendor or places an order; expired-contract history is
// plan-gated.
package derivatives

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Kind is FUT, CE or PE.
type Kind string

const (
	KindFuture Kind = "FUT"
	KindCall   Kind = "CE"
	KindPut    Kind = "PE"
)

// ErrInvalidContract indicates malformed or unresolved derivative data.
var ErrInvalidContract = errors.New("derivatives: invalid contract")

// ErrInsufficientMargin indicates the required margin exceeds available capital.
var ErrInsufficientMargin = errors.New("derivatives: insufficient margin")

// Contract is one futures or options contract.
type Contract struct {
	InstrumentKey string    `json:"instrument_key"`
	Underlying    string    `json:"underlying"`
	Expiry        time.Time `json:"expiry"`
	Kind          Kind      `json:"kind"`
	Strike        *float64  `json:"strike,omitempty"`
	OptionType    string    `json:"option_type,omitempty"`
	LotSize       int       `json:"lot_size"`
	TickSize      float64   `json:"tick_size"`
}

// IsOption reports whether the contract is a CE/PE.
func (c Contract) IsOption() bool { return c.Kind == KindCall || c.Kind == KindPut }

// Segment maps to the engine's F&O cost segment name.
func (c Contract) Segment() string {
	if c.IsOption() {
		return "fno_options_intraday"
	}
	return "fno_futures_intraday"
}

func parseDate(raw any) (time.Time, error) {
	switch value := raw.(type) {
	case string:
		for _, layout := range []string{"2006-01-02", "02-01-2006", "2006/01/02"} {
			if parsed, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
				return parsed, nil
			}
		}
	case float64:
		seconds := value
		if seconds > 10_000_000_000 {
			seconds /= 1000
		}
		return time.Unix(int64(seconds), 0).UTC(), nil
	case int64:
		seconds := float64(value)
		if seconds > 10_000_000_000 {
			seconds /= 1000
		}
		return time.Unix(int64(seconds), 0).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: unsupported expiry %v", ErrInvalidContract, raw)
}

func toFloat(raw any) (float64, error) {
	switch value := raw.(type) {
	case float64:
		return value, nil
	case int:
		return float64(value), nil
	case int64:
		return float64(value), nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return 0, err
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("unsupported number %v", raw)
	}
}

// ParseInstruments converts Upstox-style JSON-like records into contracts,
// ignoring non-derivative rows.
func ParseInstruments(records []map[string]any) ([]Contract, error) {
	contracts := make([]Contract, 0, len(records))
	for _, record := range records {
		kind := Kind(strings.ToUpper(fmt.Sprint(record["instrument_type"])))
		if kind != KindFuture && kind != KindCall && kind != KindPut {
			continue
		}
		underlying := strings.ToUpper(strings.TrimSpace(fmt.Sprint(first(record,
			"underlying_symbol", "asset_symbol", "underlying"))))
		key := strings.TrimSpace(fmt.Sprint(first(record, "instrument_key", "instrument_token")))
		if underlying == "" || key == "" || key == "<nil>" {
			continue
		}
		expiry, err := parseDate(record["expiry"])
		if err != nil {
			return nil, err
		}
		lotSize := 1
		if raw, ok := record["lot_size"]; ok {
			if parsed, err := toFloat(raw); err == nil {
				lotSize = int(parsed)
			}
		}
		tick, err := toFloat(defaultValue(record["tick_size"], 0.05))
		if err != nil {
			return nil, err
		}
		var strike *float64
		if kind == KindCall || kind == KindPut {
			parsed, err := toFloat(record["strike_price"])
			if err != nil {
				return nil, err
			}
			strike = &parsed
		}
		contracts = append(contracts, Contract{
			InstrumentKey: key,
			Underlying:    underlying,
			Expiry:        expiry,
			Kind:          kind,
			Strike:        strike,
			OptionType:    string(kind),
			LotSize:       lotSize,
			TickSize:      tick,
		})
	}
	return contracts, nil
}

func first(record map[string]any, keys ...string) any {
	for _, key := range keys {
		if value, ok := record[key]; ok && value != nil {
			return value
		}
	}
	return nil
}

func defaultValue(value any, fallback any) any {
	if value == nil {
		return fallback
	}
	return value
}

// Master resolves contracts by underlying, expiry, strike and type.
type Master struct {
	Contracts []Contract
}

// Expiries returns the sorted expiries for an underlying.
func (m Master) Expiries(underlying string) []time.Time {
	symbol := strings.ToUpper(strings.TrimSpace(underlying))
	seen := make(map[time.Time]struct{})
	for _, contract := range m.Contracts {
		if contract.Underlying == symbol {
			seen[contract.Expiry] = struct{}{}
		}
	}
	out := make([]time.Time, 0, len(seen))
	for expiry := range seen {
		out = append(out, expiry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

// Resolve returns the matching contract or ErrInvalidContract.
func (m Master) Resolve(underlying string, expiry time.Time, strike *float64, optionType string) (Contract, error) {
	symbol := strings.ToUpper(strings.TrimSpace(underlying))
	candidates := make([]Contract, 0)
	for _, contract := range m.Contracts {
		if contract.Underlying != symbol {
			continue
		}
		if !expiry.IsZero() && !contract.Expiry.Equal(expiry) {
			continue
		}
		if strike == nil && optionType == "" && contract.Kind != KindFuture {
			continue
		}
		if strike != nil {
			if contract.Strike == nil || math.Abs(*contract.Strike-*strike) > 1e-9 {
				continue
			}
		}
		if optionType != "" && contract.OptionType != strings.ToUpper(optionType) {
			continue
		}
		candidates = append(candidates, contract)
	}
	if len(candidates) == 0 {
		return Contract{}, fmt.Errorf("%w: no contract for %s", ErrInvalidContract, symbol)
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].InstrumentKey < candidates[j].InstrumentKey
	})
	return candidates[0], nil
}

// MarginModel is an indicative intraday margin model, not exchange SPAN.
type MarginModel struct {
	FuturesPct float64
	OptionsPct float64
	Minimum    float64
}

// DefaultMarginModel returns the documented default rates.
func DefaultMarginModel() MarginModel {
	return MarginModel{FuturesPct: 0.12, OptionsPct: 0.10}
}

// RequiredMargin computes the margin for quantity lots at price.
func (m MarginModel) RequiredMargin(contract Contract, quantity int, price float64, underlyingPrice *float64) (float64, error) {
	if quantity < 1 || price <= 0 {
		return 0, fmt.Errorf("%w: quantity/price must be positive", ErrInvalidContract)
	}
	lots := float64(quantity * contract.LotSize)
	notional := price * lots
	var margin float64
	if !contract.IsOption() {
		margin = notional * m.FuturesPct
	} else {
		premium := notional
		reference := price
		if underlyingPrice != nil && *underlyingPrice > 0 {
			reference = *underlyingPrice
		} else if contract.Strike != nil {
			reference = *contract.Strike
		}
		risk := reference * lots * m.OptionsPct
		margin = math.Max(premium, risk)
	}
	return math.Max(margin, m.Minimum), nil
}

// Enforce returns the margin or ErrInsufficientMargin.
func (m MarginModel) Enforce(contract Contract, quantity int, price, availableCapital float64, underlyingPrice *float64) (float64, error) {
	required, err := m.RequiredMargin(contract, quantity, price, underlyingPrice)
	if err != nil {
		return 0, err
	}
	if required > availableCapital {
		return 0, fmt.Errorf("%w: required %.2f > available %.2f", ErrInsufficientMargin, required, availableCapital)
	}
	return required, nil
}

// RoundToLot floors quantity to whole lots.
func RoundToLot(quantity, lotSize int) int {
	if quantity <= 0 || lotSize < 1 {
		return 0
	}
	return (quantity / lotSize) * lotSize
}

// RoundToTick rounds a price to the nearest tick.
func RoundToTick(price, tickSize float64) (float64, error) {
	if tickSize <= 0 {
		return 0, fmt.Errorf("%w: tick size must be positive", ErrInvalidContract)
	}
	return math.Round(price/tickSize) * tickSize, nil
}
