package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/strategy-street/api/internal/store/candles"
)

// YFinanceConfig configures the yfinance-service-backed provider.
type YFinanceConfig struct {
	BaseURL string
	Client  *http.Client
}

// YFinanceProvider fetches candles from the dedicated Python yfinance service.
// It does not fall back; the smart router owns fallback policy.
type YFinanceProvider struct {
	baseURL string
	client  *http.Client
}

var _ Provider = (*YFinanceProvider)(nil)

// NewYFinanceProvider constructs a yfinance-backed provider.
func NewYFinanceProvider(cfg YFinanceConfig) *YFinanceProvider {
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &YFinanceProvider{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		client:  client,
	}
}

type yfinanceResponse struct {
	Bars []struct {
		BucketTime string  `json:"bucket_time"`
		Open       float64 `json:"open"`
		High       float64 `json:"high"`
		Low        float64 `json:"low"`
		Close      float64 `json:"close"`
		Volume     int64   `json:"volume"`
		OI         int64   `json:"oi"`
		IsAdjusted bool    `json:"is_adjusted"`
	} `json:"bars"`
	Partial  bool       `json:"partial"`
	DataAsOf *time.Time `json:"data_as_of"`
}

// Fetch requests one window from the service and maps bars to candles.Candle.
func (p *YFinanceProvider) Fetch(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.client == nil || p.baseURL == "" {
		return Result{}, ErrSourceNotConfigured
	}

	query := url.Values{}
	query.Set("symbol", req.Symbol)
	query.Set("exchange", strings.ToUpper(req.Exchange))
	query.Set("tf", string(req.Timeframe))
	query.Set("from", req.From.UTC().Format(time.RFC3339))
	query.Set("to", req.To.UTC().Format(time.RFC3339))
	if req.Adjust {
		query.Set("adjust", "true")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/candles?"+query.Encode(), nil)
	if err != nil {
		return Result{}, fmt.Errorf("build yfinance request: %w", err)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		return Result{}, fmt.Errorf("yfinance service: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnprocessableEntity:
		return Result{}, fmt.Errorf("%w: timeframe or range outside yfinance coverage", ErrUnsupportedBySource)
	default:
		return Result{}, fmt.Errorf("yfinance service: HTTP %d", resp.StatusCode)
	}

	var payload yfinanceResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return Result{}, fmt.Errorf("decode yfinance response: %w", err)
	}

	bars := make([]candles.Candle, 0, len(payload.Bars))
	for _, bar := range payload.Bars {
		bucketTime, err := time.Parse(time.RFC3339, bar.BucketTime)
		if err != nil {
			continue
		}
		bucketTime = bucketTime.UTC()
		if err := req.Timeframe.ValidateBucketTime(bucketTime); err != nil {
			continue // drop misaligned bars rather than corrupt a series
		}
		open, err := candles.Float64ToNumeric(bar.Open)
		if err != nil {
			continue
		}
		high, err := candles.Float64ToNumeric(bar.High)
		if err != nil {
			continue
		}
		low, err := candles.Float64ToNumeric(bar.Low)
		if err != nil {
			continue
		}
		closePrice, err := candles.Float64ToNumeric(bar.Close)
		if err != nil {
			continue
		}
		bars = append(bars, candles.Candle{
			StockID:    req.StockID,
			BucketTime: bucketTime,
			Open:       open,
			High:       high,
			Low:        low,
			Close:      closePrice,
			Volume:     bar.Volume,
			OI:         bar.OI,
			IsAdjusted: bar.IsAdjusted,
		})
	}
	bars = normalizeBars(bars)

	result := Result{
		Candles:  bars,
		Source:   SourceYFinance,
		DataAsOf: latestBarTime(bars),
		Partial:  payload.Partial,
	}
	if len(bars) == 0 && payload.DataAsOf != nil {
		result.DataAsOf = payload.DataAsOf
	}
	return result, nil
}

// yfinanceLookback returns the usable history window for a timeframe.
// Zero means Yahoo has effectively unlimited history (daily and coarser).
func yfinanceLookback(tf candles.Timeframe) time.Duration {
	switch tf {
	case candles.Timeframe1m, candles.Timeframe3m:
		return 7 * 24 * time.Hour
	case candles.Timeframe5m, candles.Timeframe10m, candles.Timeframe15m, candles.Timeframe30m:
		return 60 * 24 * time.Hour
	case candles.Timeframe1h, candles.Timeframe3h:
		return 730 * 24 * time.Hour
	default:
		return 0
	}
}
