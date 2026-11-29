package sizing_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/paper/sizing"
)

func TestSizing_AcceptanceExamples(t *testing.T) {
	calc := sizing.NewCalculator()
	var iface sizing.Sizing = calc

	tests := []struct {
		name       string
		ctx        sizing.SizingContext
		wantQty    int
		wantReason string
	}{
		{
			name: "pct_equity 100k at 123.45 lot 1 -> 810",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    100000,
				Price:   123.45,
				LotSize: 1,
				Mode:    sizing.ModePctEquity,
				Value:   100,
			},
			wantQty:    810,
			wantReason: "ok",
		},
		{
			name: "pct_equity 100k at 123.45 lot 100 -> 800",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    100000,
				Price:   123.45,
				LotSize: 100,
				Mode:    sizing.ModePctEquity,
				Value:   100,
			},
			wantQty:    800,
			wantReason: "ok",
		},
		{
			name: "fixed_capital 50k at 250 lot 1 -> 200",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    100000,
				Price:   250,
				LotSize: 1,
				Mode:    sizing.ModeFixedCapital,
				Value:   50000,
			},
			wantQty:    200,
			wantReason: "ok",
		},
		{
			name: "fixed_qty 150 lot 25 -> 150",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    100000,
				Price:   100,
				LotSize: 25,
				Mode:    sizing.ModeFixedQty,
				Value:   150,
			},
			wantQty:    150,
			wantReason: "ok",
		},
		{
			name: "fixed_qty clamped by available cash",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    1000,
				Price:   250,
				LotSize: 1,
				Mode:    sizing.ModeFixedQty,
				Value:   10,
			},
			wantQty:    4,
			wantReason: "clamped_to_cash",
		},
		{
			name: "insufficient cash clamps to 0 with reason",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    100,
				Price:   250,
				LotSize: 1,
				Mode:    sizing.ModeFixedCapital,
				Value:   50000,
			},
			wantQty:    0,
			wantReason: "insufficient_cash",
		},
		{
			name: "insufficient cash for one lot clamps to 0",
			ctx: sizing.SizingContext{
				Equity:  100000,
				Cash:    4999,
				Price:   100,
				LotSize: 50,
				Mode:    sizing.ModePctEquity,
				Value:   50,
			},
			wantQty:    0,
			wantReason: "insufficient_cash",
		},
		{
			name: "float drift guard on exact division",
			ctx: sizing.SizingContext{
				Equity:  10000,
				Cash:    10000,
				Price:   0.1,
				LotSize: 1,
				Mode:    sizing.ModePctEquity,
				Value:   30, // 3000 / 0.1 = 30000
			},
			wantQty:    30000,
			wantReason: "ok",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := calc.Compute(tc.ctx)
			require.NoError(t, err)
			require.Equal(t, tc.wantQty, res.Qty)
			require.Equal(t, tc.wantReason, res.Reason)

			qty, err := iface.Qty(tc.ctx)
			require.NoError(t, err)
			require.Equal(t, tc.wantQty, qty)
		})
	}
}

func TestSizing_ValidationErrors(t *testing.T) {
	calc := sizing.NewCalculator()

	badCases := []sizing.SizingContext{
		{Equity: 10000, Cash: 10000, Price: 100, LotSize: 1, Mode: "unknown", Value: 10},
		{Equity: 10000, Cash: 10000, Price: 100, LotSize: 0, Mode: sizing.ModeFixedQty, Value: 10},
		{Equity: 10000, Cash: 10000, Price: 0, LotSize: 1, Mode: sizing.ModeFixedQty, Value: 10},
		{Equity: -1, Cash: 10000, Price: 100, LotSize: 1, Mode: sizing.ModeFixedQty, Value: 10},
		{Equity: 10000, Cash: -1, Price: 100, LotSize: 1, Mode: sizing.ModeFixedQty, Value: 10},
		{Equity: 10000, Cash: 10000, Price: 100, LotSize: 1, Mode: sizing.ModeFixedQty, Value: 0},
		{Equity: 10000, Cash: 10000, Price: 100, LotSize: 1, Mode: sizing.ModePctEquity, Value: 101},
		{Equity: math.NaN(), Cash: 10000, Price: 100, LotSize: 1, Mode: sizing.ModeFixedQty, Value: 10},
	}

	for i, ctx := range badCases {
		_, err := calc.Qty(ctx)
		require.Error(t, err, "case %d should error", i)
	}
}

func TestSizing_Properties(t *testing.T) {
	calc := sizing.NewCalculator()

	modes := []sizing.Mode{sizing.ModeFixedCapital, sizing.ModePctEquity, sizing.ModeFixedQty}
	equities := []float64{10000, 100000, 500000}
	cashes := []float64{0, 500, 25000, 100000}
	prices := []float64{12.35, 123.45, 250.0, 3499.95}
	lots := []int{1, 5, 25, 100}
	values := []float64{10, 50, 100}

	for _, mode := range modes {
		for _, eq := range equities {
			for _, cash := range cashes {
				for _, price := range prices {
					for _, lot := range lots {
						for _, val := range values {
							ctx := sizing.SizingContext{
								Equity:  eq,
								Cash:    cash,
								Price:   price,
								LotSize: lot,
								Mode:    mode,
								Value:   val,
							}
							q1, err := calc.Qty(ctx)
							require.NoError(t, err)
							q2, err := calc.Qty(ctx)
							require.NoError(t, err)

							// Property 1: determinism
							require.Equal(t, q1, q2)
							// Property 2: non-negative and lot multiple
							require.GreaterOrEqual(t, q1, 0)
							require.Equal(t, 0, q1%lot)
							// Property 3: never exceed available cash
							require.LessOrEqual(t, float64(q1)*price, cash+1e-9)
						}
					}
				}
			}
		}
	}
}
