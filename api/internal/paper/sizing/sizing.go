package sizing

import (
	"errors"
	"fmt"
	"math"
)

// Mode identifies how order quantity is derived for a paper deployment.
type Mode string

const (
	ModeFixedCapital Mode = "fixed_capital"
	ModePctEquity    Mode = "pct_equity"
	ModeFixedQty     Mode = "fixed_qty"
)

// Valid reports whether m is one of the supported sizing modes.
func (m Mode) Valid() bool {
	switch m {
	case ModeFixedCapital, ModePctEquity, ModeFixedQty:
		return true
	default:
		return false
	}
}

var (
	ErrInvalidMode    = errors.New("sizing: invalid sizing mode")
	ErrInvalidInput   = errors.New("sizing: invalid input")
	ErrInvalidLotSize = errors.New("sizing: lot_size must be >= 1")
)

// SizingContext holds the inputs required for deterministic position sizing.
type SizingContext struct {
	Equity  float64
	Cash    float64
	Price   float64
	LotSize int
	Mode    Mode
	Value   float64
}

// Result contains the computed share quantity and an explicit reason when clamped.
type Result struct {
	Qty    int
	Reason string
}

// Sizing computes deterministic integer share quantities.
type Sizing interface {
	Qty(ctx SizingContext) (int, error)
}

// Calculator is the default deterministic implementation of Sizing.
type Calculator struct{}

// NewCalculator constructs a Calculator.
func NewCalculator() *Calculator {
	return &Calculator{}
}

// Qty returns the deterministic integer share quantity for ctx.
func (c *Calculator) Qty(ctx SizingContext) (int, error) {
	res, err := c.Compute(ctx)
	if err != nil {
		return 0, err
	}
	return res.Qty, nil
}

// Compute returns the deterministic share quantity along with a reason string.
func (c *Calculator) Compute(ctx SizingContext) (Result, error) {
	if err := validateContext(ctx); err != nil {
		return Result{}, err
	}

	var targetQty int
	switch ctx.Mode {
	case ModeFixedCapital:
		targetQty = floorWithGuard(ctx.Value / ctx.Price)
	case ModePctEquity:
		if ctx.Value > 100 {
			return Result{}, fmt.Errorf("%w: pct_equity value %.4f must be <= 100", ErrInvalidInput, ctx.Value)
		}
		targetCapital := ctx.Equity * (ctx.Value / 100.0)
		targetQty = floorWithGuard(targetCapital / ctx.Price)
	case ModeFixedQty:
		targetQty = floorWithGuard(ctx.Value)
	default:
		return Result{}, fmt.Errorf("%w: %q", ErrInvalidMode, ctx.Mode)
	}

	maxAffordable := floorWithGuard(ctx.Cash / ctx.Price)
	cappedQty := targetQty
	clampedToCash := false
	if cappedQty > maxAffordable {
		cappedQty = maxAffordable
		clampedToCash = true
	}

	qty := (cappedQty / ctx.LotSize) * ctx.LotSize
	// Guard against float rounding pushing qty*price slightly above cash.
	for qty > 0 && float64(qty)*ctx.Price > ctx.Cash {
		qty -= ctx.LotSize
		clampedToCash = true
	}

	reason := "ok"
	switch {
	case qty == 0 && (clampedToCash || maxAffordable < ctx.LotSize):
		reason = "insufficient_cash"
	case qty == 0:
		reason = "below_one_lot"
	case clampedToCash:
		reason = "clamped_to_cash"
	}

	return Result{Qty: qty, Reason: reason}, nil
}

func floorWithGuard(x float64) int {
	if x <= 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	return int(math.Floor(x + 1e-9))
}

func validateContext(ctx SizingContext) error {
	if !ctx.Mode.Valid() {
		return fmt.Errorf("%w: %q", ErrInvalidMode, ctx.Mode)
	}
	if ctx.LotSize < 1 {
		return ErrInvalidLotSize
	}
	if !isFiniteNonNeg(ctx.Equity) || !isFiniteNonNeg(ctx.Cash) {
		return fmt.Errorf("%w: equity and cash must be finite and >= 0", ErrInvalidInput)
	}
	if !isFinitePos(ctx.Price) {
		return fmt.Errorf("%w: price must be finite and > 0", ErrInvalidInput)
	}
	if !isFinitePos(ctx.Value) {
		return fmt.Errorf("%w: sizing value must be finite and > 0", ErrInvalidInput)
	}
	return nil
}

func isFiniteNonNeg(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func isFinitePos(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}
