package risk

import (
	"github.com/strategy-street/api/internal/store/metadata"
	paperstore "github.com/strategy-street/api/internal/store/paper"
	"github.com/strategy-street/api/internal/store/paperledger"
)

// RiskState is a pure, deterministic snapshot derived from the ledger and open positions.
type RiskState struct {
	DayKey            string            `json:"day_key"`
	DayStartEquity    float64           `json:"day_start_equity"`
	Equity            float64           `json:"equity"`
	RealizedDayPnl    float64           `json:"realized_day_pnl"`
	UnrealizedPnl     float64           `json:"unrealized_pnl"`
	DayPnl            float64           `json:"day_pnl"`
	OpenPositions     int               `json:"open_positions"`
	TradesToday       int               `json:"trades_today"`
	ConsecutiveLosses int               `json:"consecutive_losses"`
	CooldownRemaining int               `json:"cooldown_remaining"`
	HighWaterMarks    map[int64]float64 `json:"high_water_marks"`
	KilledToday       bool              `json:"killed_today"`
	KillReason        string            `json:"kill_reason,omitempty"`
}

// DeriveRiskState computes RiskState deterministically from closed trades and open positions for dayKey (IST YYYY-MM-DD).
func DeriveRiskState(
	trades []paperledger.Trade,
	positions []paperstore.Position,
	initialCapital float64,
	currentEquity float64,
	dayKey string,
) RiskState {
	state := RiskState{
		DayKey:         dayKey,
		DayStartEquity: initialCapital,
		Equity:         currentEquity,
		OpenPositions:  len(positions),
		HighWaterMarks: make(map[int64]float64, len(positions)),
	}

	var priorRealized float64
	var dayRealized float64
	consecLosses := 0

	for _, tr := range trades {
		exitDay := metadata.ISTDateString(tr.ExitTime)
		if exitDay < dayKey {
			priorRealized += tr.NetPnl
		} else if exitDay == dayKey {
			dayRealized += tr.NetPnl
			state.TradesToday++
		}
		if tr.IsWin {
			consecLosses = 0
		} else {
			consecLosses++
		}
	}

	var unrealized float64
	for _, p := range positions {
		unrealized += p.UnrealizedPnl
		state.HighWaterMarks[p.StockID] = p.AvgEntryPrice
	}

	if initialCapital > 0 {
		state.DayStartEquity = initialCapital + priorRealized
	}
	state.RealizedDayPnl = dayRealized
	state.UnrealizedPnl = unrealized
	state.DayPnl = dayRealized + unrealized
	state.ConsecutiveLosses = consecLosses
	return state
}

// ResetForNewDay resets daily counters at a new IST trading session while preserving open-position HighWaterMarks.
func (s *RiskState) ResetForNewDay(newDayKey string) {
	s.DayKey = newDayKey
	s.DayStartEquity = s.Equity
	s.RealizedDayPnl = 0
	s.DayPnl = s.UnrealizedPnl
	s.TradesToday = 0
	s.KilledToday = false
	s.KillReason = ""
	s.CooldownRemaining = 0
}
