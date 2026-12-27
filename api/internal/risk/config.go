package risk

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Profile names the built-in risk presets.
type Profile string

const (
	ProfileConservative Profile = "conservative"
	ProfileBalanced     Profile = "balanced"
	ProfileAggressive   Profile = "aggressive"
)

// StopMode specifies whether a stop/target is percentage-based or absolute INR.
type StopMode string

const (
	StopModePct StopMode = "pct"
	StopModeAbs StopMode = "abs"
)

var ErrInvalidRiskConfig = errors.New("risk: invalid risk_config")

// StopSpec defines a stop-loss, take-profit, or trailing stop rule.
type StopSpec struct {
	Mode       StopMode `json:"mode"`
	Value      float64  `json:"value"`
	Activation float64  `json:"activation,omitempty"`
}

// RiskConfig defines the per-deployment risk limits and exit rules stored in risk_config_json.
type RiskConfig struct {
	Profile                        Profile   `json:"profile,omitempty"`
	MaxPositionValuePct            float64   `json:"max_position_value_pct,omitempty"`
	MaxOpenPositions               int       `json:"max_open_positions,omitempty"`
	MaxDailyLossPct                float64   `json:"max_daily_loss_pct,omitempty"`
	MaxDailyLossAbs                float64   `json:"max_daily_loss_abs,omitempty"`
	MaxTradesPerDay                int       `json:"max_trades_per_day,omitempty"`
	CooldownAfterConsecutiveLosses int       `json:"cooldown_after_consecutive_losses,omitempty"`
	CooldownBars                   int       `json:"cooldown_bars,omitempty"`
	StopLoss                       *StopSpec `json:"stop_loss,omitempty"`
	TakeProfit                     *StopSpec `json:"take_profit,omitempty"`
	TrailingStop                   *StopSpec `json:"trailing_stop,omitempty"`
	// RiskReward is an ATR bracket "risk:reward" (e.g. "0.5:3"); when set it
	// replaces StopLoss/TakeProfit for new entries.
	RiskReward string `json:"risk_reward,omitempty"`
}

// ParseRiskReward parses a "risk:reward" ATR multiple pair. Empty is allowed.
func ParseRiskReward(raw string) (riskMult, rewardMult float64, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, nil
	}
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("%w: risk_reward must look like 'risk:reward'", ErrInvalidRiskConfig)
	}
	riskMult, rErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	rewardMult, wErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if rErr != nil || wErr != nil || riskMult <= 0 || rewardMult <= 0 {
		return 0, 0, fmt.Errorf("%w: risk_reward values must be positive numbers", ErrInvalidRiskConfig)
	}
	return riskMult, rewardMult, nil
}

// DefaultProfile returns the default RiskConfig for the given profile.
func DefaultProfile(p Profile) RiskConfig {
	switch p {
	case ProfileConservative:
		return RiskConfig{
			Profile:                        ProfileConservative,
			MaxPositionValuePct:            15,
			MaxOpenPositions:               3,
			MaxDailyLossPct:                2,
			MaxTradesPerDay:                10,
			CooldownAfterConsecutiveLosses: 2,
			CooldownBars:                   15,
			StopLoss:                       &StopSpec{Mode: StopModePct, Value: 1.5},
			TakeProfit:                     &StopSpec{Mode: StopModePct, Value: 3.0},
		}
	case ProfileAggressive:
		return RiskConfig{
			Profile:                        ProfileAggressive,
			MaxPositionValuePct:            50,
			MaxOpenPositions:               10,
			MaxDailyLossPct:                6,
			MaxTradesPerDay:                50,
			CooldownAfterConsecutiveLosses: 5,
			CooldownBars:                   5,
			StopLoss:                       &StopSpec{Mode: StopModePct, Value: 3.0},
			TrailingStop:                   &StopSpec{Mode: StopModePct, Value: 2.0, Activation: 1.0},
		}
	default:
		return RiskConfig{
			Profile:                        ProfileBalanced,
			MaxPositionValuePct:            25,
			MaxOpenPositions:               5,
			MaxDailyLossPct:                3,
			MaxTradesPerDay:                20,
			CooldownAfterConsecutiveLosses: 3,
			CooldownBars:                   10,
			StopLoss:                       &StopSpec{Mode: StopModePct, Value: 2.0},
			TakeProfit:                     &StopSpec{Mode: StopModePct, Value: 4.0},
		}
	}
}

// ParseAndValidateConfig parses risk_config_json, applies profile defaults when specified, and validates bounds.
func ParseAndValidateConfig(raw json.RawMessage) (RiskConfig, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return DefaultProfile(ProfileBalanced), nil
	}

	var probe struct {
		Profile Profile `json:"profile"`
	}
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return RiskConfig{}, fmt.Errorf("%w: %v", ErrInvalidRiskConfig, err)
	}

	var cfg RiskConfig
	if probe.Profile != "" {
		switch probe.Profile {
		case ProfileConservative, ProfileBalanced, ProfileAggressive:
			cfg = DefaultProfile(probe.Profile)
		default:
			return RiskConfig{}, fmt.Errorf("%w: unknown profile %q", ErrInvalidRiskConfig, probe.Profile)
		}
	}

	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return RiskConfig{}, fmt.Errorf("%w: %v", ErrInvalidRiskConfig, err)
	}
	if err := cfg.Validate(); err != nil {
		return RiskConfig{}, err
	}
	return cfg, nil
}

// Validate checks all numeric bounds and stop specs on RiskConfig.
func (c RiskConfig) Validate() error {
	if c.Profile != "" && c.Profile != ProfileConservative && c.Profile != ProfileBalanced && c.Profile != ProfileAggressive {
		return fmt.Errorf("%w: unknown profile %q", ErrInvalidRiskConfig, c.Profile)
	}
	if c.MaxPositionValuePct < 0 || c.MaxPositionValuePct > 100 {
		return fmt.Errorf("%w: max_position_value_pct must be in [0, 100]", ErrInvalidRiskConfig)
	}
	if c.MaxOpenPositions < 0 {
		return fmt.Errorf("%w: max_open_positions must be >= 0", ErrInvalidRiskConfig)
	}
	if c.MaxDailyLossPct < 0 || c.MaxDailyLossPct > 100 {
		return fmt.Errorf("%w: max_daily_loss_pct must be in [0, 100]", ErrInvalidRiskConfig)
	}
	if c.MaxDailyLossAbs < 0 {
		return fmt.Errorf("%w: max_daily_loss_abs must be >= 0", ErrInvalidRiskConfig)
	}
	if c.MaxTradesPerDay < 0 {
		return fmt.Errorf("%w: max_trades_per_day must be >= 0", ErrInvalidRiskConfig)
	}
	if c.CooldownAfterConsecutiveLosses < 0 || c.CooldownBars < 0 {
		return fmt.Errorf("%w: cooldown values must be >= 0", ErrInvalidRiskConfig)
	}
	for name, spec := range map[string]*StopSpec{
		"stop_loss":     c.StopLoss,
		"take_profit":   c.TakeProfit,
		"trailing_stop": c.TrailingStop,
	} {
		if spec == nil {
			continue
		}
		if spec.Mode != StopModePct && spec.Mode != StopModeAbs {
			return fmt.Errorf("%w: %s mode must be pct or abs", ErrInvalidRiskConfig, name)
		}
		if spec.Value <= 0 {
			return fmt.Errorf("%w: %s value must be > 0", ErrInvalidRiskConfig, name)
		}
		if spec.Mode == StopModePct && spec.Value >= 100 {
			return fmt.Errorf("%w: %s pct value must be < 100", ErrInvalidRiskConfig, name)
		}
		if spec.Activation < 0 {
			return fmt.Errorf("%w: %s activation must be >= 0", ErrInvalidRiskConfig, name)
		}
	}
	if _, _, err := ParseRiskReward(c.RiskReward); err != nil {
		return err
	}
	return nil
}
