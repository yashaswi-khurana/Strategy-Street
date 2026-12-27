package risk_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/risk"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

func TestParseAndValidateConfig(t *testing.T) {
	cfg, err := risk.ParseAndValidateConfig(nil)
	require.NoError(t, err)
	require.Equal(t, risk.ProfileBalanced, cfg.Profile)

	cons, err := risk.ParseAndValidateConfig(json.RawMessage(`{"profile":"conservative"}`))
	require.NoError(t, err)
	require.Equal(t, 15.0, cons.MaxPositionValuePct)

	_, err = risk.ParseAndValidateConfig(json.RawMessage(`{"profile":"yolo"}`))
	require.ErrorIs(t, err, risk.ErrInvalidRiskConfig)

	_, err = risk.ParseAndValidateConfig(json.RawMessage(`{"max_position_value_pct":150}`))
	require.ErrorIs(t, err, risk.ErrInvalidRiskConfig)

	_, err = risk.ParseAndValidateConfig(json.RawMessage(`{"stop_loss":{"mode":"pct","value":0}}`))
	require.ErrorIs(t, err, risk.ErrInvalidRiskConfig)
}

func TestEvaluateStops_TrailingAndSLBeforeTP(t *testing.T) {
	// AC5: Trailing stop on long with 5% trail: HWM 120 -> stop 114; bar with low 113 exits.
	cfgTrail := risk.RiskConfig{
		TrailingStop: &risk.StopSpec{Mode: risk.StopModePct, Value: 5},
	}
	pos := risk.OpenPositionInput{StockID: 1, Side: "LONG", Qty: 10, EntryPrice: 100}

	// Bar 1 pushes HWM to 120 without triggering trail (low 115 > 114)
	out1 := risk.EvaluateStops(pos, risk.BarInput{Open: 105, High: 120, Low: 115, Close: 118}, 100, cfgTrail)
	require.False(t, out1.ShouldExit)
	require.InDelta(t, 120.0, out1.NewHWM, 1e-6)

	// Bar 2 has low 113 <= 114 -> exits at 114
	out2 := risk.EvaluateStops(pos, risk.BarInput{Open: 117, High: 118, Low: 113, Close: 114}, out1.NewHWM, cfgTrail)
	require.True(t, out2.ShouldExit)
	require.Equal(t, "trailing_stop", out2.Rule)
	require.InDelta(t, 114.0, out2.ExitPrice, 1e-6)

	// AC6: Both SL and TP crossed in same bar -> SL wins (conservative)
	cfgBoth := risk.RiskConfig{
		StopLoss:   &risk.StopSpec{Mode: risk.StopModePct, Value: 2}, // 98
		TakeProfit: &risk.StopSpec{Mode: risk.StopModePct, Value: 4}, // 104
	}
	outBoth := risk.EvaluateStops(pos, risk.BarInput{Open: 100, High: 106, Low: 96, Close: 102}, 100, cfgBoth)
	require.True(t, outBoth.ShouldExit)
	require.Equal(t, "stop_loss", outBoth.Rule)
	require.InDelta(t, 98.0, outBoth.ExitPrice, 1e-6)
}

func TestPreTradeCheck_ResizeAndReject(t *testing.T) {
	// AC3: max_open_positions=2 -> 3rd entry rejected
	cfgMaxPos := risk.RiskConfig{MaxOpenPositions: 2, MaxPositionValuePct: 50}
	stateFull := risk.RiskState{Equity: 100000, OpenPositions: 2}
	decReject := risk.PreTradeCheck(stateFull, paperstore.StatusActive, true, risk.OrderInput{
		StockID: 3, Side: "BUY", Qty: 10, Price: 100, LotSize: 1,
	}, cfgMaxPos)
	require.Equal(t, risk.ActionReject, decReject.Action)
	require.Equal(t, "max_open_positions", decReject.Rule)

	// AC4: max_position_value_pct=20 -> 40% order resized to 20%
	cfgResize := risk.RiskConfig{MaxPositionValuePct: 20, MaxOpenPositions: 5}
	stateOK := risk.RiskState{Equity: 100000, OpenPositions: 0}
	decResize := risk.PreTradeCheck(stateOK, paperstore.StatusActive, true, risk.OrderInput{
		StockID: 1, Side: "BUY", Qty: 400, Price: 100, LotSize: 1, // 40,000 = 40% of 100,000
	}, cfgResize)
	require.Equal(t, risk.ActionResize, decResize.Action)
	require.Equal(t, "max_position_value_pct", decResize.Rule)
	require.Equal(t, 200, decResize.AdjustedQty) // 20,000 / 100 = 200

	// Cooldown active blocks entry
	stateCool := risk.RiskState{Equity: 100000, CooldownRemaining: 3}
	decCool := risk.PreTradeCheck(stateCool, paperstore.StatusActive, true, risk.OrderInput{
		StockID: 1, Side: "BUY", Qty: 10, Price: 100, LotSize: 1,
	}, cfgResize)
	require.Equal(t, risk.ActionReject, decCool.Action)
	require.Equal(t, "cooldown_active", decCool.Rule)
}

func TestDeriveRiskState_AndDailyReset(t *testing.T) {
	day1 := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	trades := []paperledger.Trade{
		{ExitTime: day1, NetPnl: -1500, IsWin: false},
		{ExitTime: day1.Add(10 * time.Minute), NetPnl: -1600, IsWin: false},
	}
	positions := []paperstore.Position{
		{StockID: 42, AvgEntryPrice: 120, UnrealizedPnl: 0},
	}

	st := risk.DeriveRiskState(trades, positions, 100000, 96900, "2026-11-02")
	require.InDelta(t, -3100.0, st.DayPnl, 1e-6)
	require.Equal(t, 2, st.TradesToday)
	require.Equal(t, 2, st.ConsecutiveLosses)
	require.Equal(t, 1, st.OpenPositions)
	require.InDelta(t, 120.0, st.HighWaterMarks[42], 1e-6)

	breached, reason := risk.CheckDailyLoss(st, risk.RiskConfig{MaxDailyLossPct: 3})
	require.True(t, breached)
	require.Contains(t, reason, "daily_max_loss_pct")

	// Session reset clears daily counters while preserving HighWaterMarks
	st.ResetForNewDay("2026-11-03")
	require.Equal(t, 0, st.TradesToday)
	require.InDelta(t, 0.0, st.DayPnl, 1e-6)
	require.False(t, st.KilledToday)
	require.InDelta(t, 120.0, st.HighWaterMarks[42], 1e-6)
}

func TestEvaluateStops_ShortAndBracket(t *testing.T) {
	pos := risk.OpenPositionInput{StockID: 1, Side: "SHORT", Qty: 10, EntryPrice: 100}
	cfg := risk.RiskConfig{
		StopLoss:   &risk.StopSpec{Mode: risk.StopModePct, Value: 2}, // 102
		TakeProfit: &risk.StopSpec{Mode: risk.StopModePct, Value: 4}, // 96
	}
	// High 103 crosses short stop 102 -> cover at 102 (gap open 101 -> 102).
	out := risk.EvaluateStops(pos, risk.BarInput{Open: 101, High: 103, Low: 100, Close: 102}, 100, cfg)
	require.True(t, out.ShouldExit)
	require.Equal(t, "stop_loss", out.Rule)
	require.InDelta(t, 102.0, out.ExitPrice, 1e-6)

	// Low 95 crosses short target 96 -> cover at 95 (better than 96 since open 97? open 97 > 96 so 96; test gap down open 95).
	out = risk.EvaluateStops(pos, risk.BarInput{Open: 95, High: 97, Low: 95, Close: 96}, 100, cfg)
	require.True(t, out.ShouldExit)
	require.Equal(t, "take_profit", out.Rule)
	require.InDelta(t, 95.0, out.ExitPrice, 1e-6)

	// Absolute bracket: SL wins when both sides are crossed.
	out = risk.EvaluateBracket("SHORT", 104, 88, risk.BarInput{Open: 100, High: 105, Low: 87, Close: 100})
	require.True(t, out.ShouldExit)
	require.Equal(t, "stop_loss", out.Rule)
	require.InDelta(t, 104.0, out.ExitPrice, 1e-6)

	out = risk.EvaluateBracket("SHORT", 104, 88, risk.BarInput{Open: 100, High: 101, Low: 87, Close: 90})
	require.True(t, out.ShouldExit)
	require.Equal(t, "take_profit", out.Rule)
	require.InDelta(t, 88.0, out.ExitPrice, 1e-6)
}

func TestParseRiskRewardValidation(t *testing.T) {
	r, w, err := risk.ParseRiskReward("")
	require.NoError(t, err)
	require.Zero(t, r)
	require.Zero(t, w)
	r, w, err = risk.ParseRiskReward("0.5:3")
	require.NoError(t, err)
	require.InDelta(t, 0.5, r, 1e-9)
	require.InDelta(t, 3.0, w, 1e-9)
	for _, bad := range []string{"3", "0:3", "a:3", "-1:2"} {
		_, _, err = risk.ParseRiskReward(bad)
		require.ErrorIs(t, err, risk.ErrInvalidRiskConfig)
	}
	_, err = risk.ParseAndValidateConfig(json.RawMessage(`{"risk_reward":"0.5:3"}`))
	require.NoError(t, err)
	_, err = risk.ParseAndValidateConfig(json.RawMessage(`{"risk_reward":"0:3"}`))
	require.ErrorIs(t, err, risk.ErrInvalidRiskConfig)
}
