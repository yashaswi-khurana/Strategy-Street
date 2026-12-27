package risk

import (
	"fmt"
	"math"

	paperstore "github.com/strategy-street/api/internal/store/paper"
)

// Action describes the risk guard's decision.
type Action string

const (
	ActionAllow      Action = "ALLOW"
	ActionResize     Action = "RESIZE"
	ActionReject     Action = "REJECT"
	ActionExit       Action = "EXIT"
	ActionKillSwitch Action = "KILL_SWITCH"
)

// Severity classifies a risk audit event.
type Severity string

const (
	SeverityInfo     Severity = "INFO"
	SeverityWarn     Severity = "WARN"
	SeverityCritical Severity = "CRITICAL"
)

// OpenPositionInput represents an open position for pure stop evaluation.
type OpenPositionInput struct {
	StockID    int64
	Side       string // "LONG" or "SHORT"
	Qty        int
	EntryPrice float64
}

// BarInput represents OHLC prices for pure stop evaluation.
type BarInput struct {
	Open  float64
	High  float64
	Low   float64
	Close float64
}

// StopOutcome is the deterministic result of EvaluateStops.
type StopOutcome struct {
	ShouldExit bool
	Rule       string // "stop_loss", "trailing_stop", "take_profit"
	ExitPrice  float64
	NewHWM     float64
	Reason     string
}

// EvaluateStops checks SL, Trailing Stop, and TP against a bar with conservative intrabar priority:
// SL > Trailing Stop > TP. When both SL and TP are crossed in the same bar, SL wins.
func EvaluateStops(pos OpenPositionInput, bar BarInput, prevHWM float64, cfg RiskConfig) StopOutcome {
	short := pos.Side == "SHORT"
	hwm := prevHWM
	if hwm <= 0 {
		hwm = pos.EntryPrice
	}
	if short {
		if bar.Low < hwm {
			hwm = bar.Low
		}
	} else if bar.High > hwm {
		hwm = bar.High
	}

	// 1. Stop-Loss (highest priority)
	if cfg.StopLoss != nil {
		slPrice := stopLevel(pos.EntryPrice, *cfg.StopLoss, short)
		if (short && bar.High >= slPrice) || (!short && bar.Low <= slPrice) {
			exitP := math.Min(bar.Open, slPrice)
			reason := fmt.Sprintf("stop_loss breached: low %.2f <= stop %.2f", bar.Low, slPrice)
			if short {
				exitP = math.Max(bar.Open, slPrice)
				reason = fmt.Sprintf("stop_loss breached: high %.2f >= stop %.2f", bar.High, slPrice)
			}
			return StopOutcome{
				ShouldExit: true,
				Rule:       "stop_loss",
				ExitPrice:  exitP,
				NewHWM:     hwm,
				Reason:     reason,
			}
		}
	}

	// 2. Trailing Stop
	if cfg.TrailingStop != nil {
		activated := true
		if cfg.TrailingStop.Activation > 0 {
			actPrice := stopLevel(pos.EntryPrice, StopSpec{Mode: cfg.TrailingStop.Mode, Value: cfg.TrailingStop.Activation}, !short)
			if short {
				activated = hwm <= actPrice
			} else {
				activated = hwm >= actPrice
			}
		}
		if activated {
			trailStop := stopLevel(hwm, *cfg.TrailingStop, short)
			if (short && bar.High >= trailStop) || (!short && bar.Low <= trailStop) {
				exitP := math.Min(bar.Open, trailStop)
				reason := fmt.Sprintf("trailing_stop breached: low %.2f <= trail %.2f (hwm %.2f)", bar.Low, trailStop, hwm)
				if short {
					exitP = math.Max(bar.Open, trailStop)
					reason = fmt.Sprintf("trailing_stop breached: high %.2f >= trail %.2f (lwm %.2f)", bar.High, trailStop, hwm)
				}
				return StopOutcome{
					ShouldExit: true,
					Rule:       "trailing_stop",
					ExitPrice:  exitP,
					NewHWM:     hwm,
					Reason:     reason,
				}
			}
		}
	}

	// 3. Take-Profit (lowest priority)
	if cfg.TakeProfit != nil {
		tpPrice := stopLevel(pos.EntryPrice, *cfg.TakeProfit, !short)
		if (short && bar.Low <= tpPrice) || (!short && bar.High >= tpPrice) {
			exitP := math.Max(bar.Open, tpPrice)
			reason := fmt.Sprintf("take_profit reached: high %.2f >= target %.2f", bar.High, tpPrice)
			if short {
				exitP = math.Min(bar.Open, tpPrice)
				reason = fmt.Sprintf("take_profit reached: low %.2f <= target %.2f", bar.Low, tpPrice)
			}
			return StopOutcome{
				ShouldExit: true,
				Rule:       "take_profit",
				ExitPrice:  exitP,
				NewHWM:     hwm,
				Reason:     reason,
			}
		}
	}

	return StopOutcome{NewHWM: hwm}
}

// EvaluateBracket checks absolute stop-loss / take-profit prices (ATR RRR bracket)
// against a bar with the same conservative SL-before-TP priority as EvaluateStops.
func EvaluateBracket(side string, stopPrice, takeProfitPrice float64, bar BarInput) StopOutcome {
	short := side == "SHORT"
	if stopPrice > 0 {
		if (!short && bar.Low <= stopPrice) || (short && bar.High >= stopPrice) {
			exitP := math.Min(bar.Open, stopPrice)
			reason := fmt.Sprintf("stop_loss breached: low %.2f <= stop %.2f", bar.Low, stopPrice)
			if short {
				exitP = math.Max(bar.Open, stopPrice)
				reason = fmt.Sprintf("stop_loss breached: high %.2f >= stop %.2f", bar.High, stopPrice)
			}
			return StopOutcome{ShouldExit: true, Rule: "stop_loss", ExitPrice: exitP, Reason: reason}
		}
	}
	if takeProfitPrice > 0 {
		if (!short && bar.High >= takeProfitPrice) || (short && bar.Low <= takeProfitPrice) {
			exitP := math.Max(bar.Open, takeProfitPrice)
			reason := fmt.Sprintf("take_profit reached: high %.2f >= target %.2f", bar.High, takeProfitPrice)
			if short {
				exitP = math.Min(bar.Open, takeProfitPrice)
				reason = fmt.Sprintf("take_profit reached: low %.2f <= target %.2f", bar.Low, takeProfitPrice)
			}
			return StopOutcome{ShouldExit: true, Rule: "take_profit", ExitPrice: exitP, Reason: reason}
		}
	}
	return StopOutcome{}
}

func stopLevel(base float64, spec StopSpec, above bool) float64 {
	var delta float64
	if spec.Mode == StopModePct {
		delta = base * (spec.Value / 100.0)
	} else {
		delta = spec.Value
	}
	if above {
		return base + delta
	}
	return base - delta
}

// CheckDailyLoss evaluates whether cumulative day PnL has breached max_daily_loss_pct or max_daily_loss_abs.
func CheckDailyLoss(state RiskState, cfg RiskConfig) (bool, string) {
	if cfg.MaxDailyLossPct > 0 && state.DayStartEquity > 0 {
		limit := state.DayStartEquity * (cfg.MaxDailyLossPct / 100.0)
		if state.DayPnl <= -limit {
			return true, fmt.Sprintf("daily_max_loss_pct breached: day_pnl %.2f <= -%.2f (%.2f%%)", state.DayPnl, limit, cfg.MaxDailyLossPct)
		}
	}
	if cfg.MaxDailyLossAbs > 0 {
		if state.DayPnl <= -cfg.MaxDailyLossAbs {
			return true, fmt.Sprintf("daily_max_loss_abs breached: day_pnl %.2f <= -%.2f", state.DayPnl, cfg.MaxDailyLossAbs)
		}
	}
	return false, ""
}

// OrderInput describes a proposed entry order for PreTradeCheck.
type OrderInput struct {
	StockID int64
	Side    string
	Qty     int
	Price   float64
	LotSize int
}

// PreTradeDecision is the pure result of PreTradeCheck.
type PreTradeDecision struct {
	Action      Action
	Rule        string
	Severity    Severity
	AdjustedQty int
	Reason      string
}

// PreTradeCheck evaluates all entry guardrails deterministically.
func PreTradeCheck(state RiskState, status paperstore.Status, inSession bool, order OrderInput, cfg RiskConfig) PreTradeDecision {
	if status != paperstore.StatusActive {
		return PreTradeDecision{Action: ActionReject, Rule: "deployment_status", Severity: SeverityWarn, Reason: fmt.Sprintf("deployment status is %s", status)}
	}
	if !inSession {
		return PreTradeDecision{Action: ActionReject, Rule: "outside_session", Severity: SeverityInfo, Reason: "outside trading session"}
	}
	if state.KilledToday {
		return PreTradeDecision{Action: ActionReject, Rule: "daily_max_loss", Severity: SeverityCritical, Reason: "daily max-loss kill switch active"}
	}
	if state.CooldownRemaining > 0 {
		return PreTradeDecision{Action: ActionReject, Rule: "cooldown_active", Severity: SeverityWarn, Reason: fmt.Sprintf("cooldown active: %d bars remaining", state.CooldownRemaining)}
	}
	if cfg.MaxTradesPerDay > 0 && state.TradesToday >= cfg.MaxTradesPerDay {
		return PreTradeDecision{Action: ActionReject, Rule: "max_trades_per_day", Severity: SeverityWarn, Reason: fmt.Sprintf("trades_today %d >= max_trades_per_day %d", state.TradesToday, cfg.MaxTradesPerDay)}
	}
	if cfg.MaxOpenPositions > 0 && state.OpenPositions >= cfg.MaxOpenPositions {
		return PreTradeDecision{Action: ActionReject, Rule: "max_open_positions", Severity: SeverityWarn, Reason: fmt.Sprintf("open_positions %d >= max_open_positions %d", state.OpenPositions, cfg.MaxOpenPositions)}
	}

	lot := order.LotSize
	if lot < 1 {
		lot = 1
	}

	if cfg.MaxPositionValuePct > 0 && order.Price > 0 && state.Equity > 0 {
		maxVal := state.Equity * (cfg.MaxPositionValuePct / 100.0)
		reqVal := float64(order.Qty) * order.Price
		if reqVal > maxVal {
			rawQty := int(math.Floor((maxVal / order.Price) + 1e-9))
			resized := (rawQty / lot) * lot
			if resized <= 0 {
				return PreTradeDecision{
					Action:   ActionReject,
					Rule:     "max_position_value_pct",
					Severity: SeverityWarn,
					Reason:   fmt.Sprintf("order value %.2f exceeds max %.2f (%.1f%% of equity) and 1 lot exceeds cap", reqVal, maxVal, cfg.MaxPositionValuePct),
				}
			}
			return PreTradeDecision{
				Action:      ActionResize,
				Rule:        "max_position_value_pct",
				Severity:    SeverityInfo,
				AdjustedQty: resized,
				Reason:      fmt.Sprintf("resized qty from %d to %d to respect %.1f%% max_position_value_pct", order.Qty, resized, cfg.MaxPositionValuePct),
			}
		}
	}

	return PreTradeDecision{
		Action:      ActionAllow,
		Rule:        "ok",
		Severity:    SeverityInfo,
		AdjustedQty: order.Qty,
	}
}
