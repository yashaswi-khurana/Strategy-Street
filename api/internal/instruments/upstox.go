// Package instruments syncs the Upstox NSE instrument master into local stock metadata.
package instruments

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

// DefaultNSEInstrumentsURL is Upstox's public beginning-of-day NSE instrument master.
const DefaultNSEInstrumentsURL = "https://assets.upstox.com/market-quote/instruments/exchange/NSE.json.gz"

const (
	maxInstrumentBodyBytes = 96 << 20
	defaultHTTPTimeout     = 30 * time.Second
)

// MasterInstrument is one active NSE equity parsed from the Upstox instrument master.
type MasterInstrument struct {
	InstrumentKey string
	Symbol        string
	CompanyName   string
	Exchange      string
	LotSize       int
	TickSize      float64
}

type rawInstrument struct {
	Segment        string  `json:"segment"`
	Name           string  `json:"name"`
	ShortName      string  `json:"short_name"`
	Exchange       string  `json:"exchange"`
	InstrumentType string  `json:"instrument_type"`
	InstrumentKey  string  `json:"instrument_key"`
	LotSize        float64 `json:"lot_size"`
	TickSize       float64 `json:"tick_size"`
	TradingSymbol  string  `json:"trading_symbol"`
}

// FetchUpstoxNSE downloads and parses the Upstox NSE instrument master,
// keeping only NSE_EQ equity instruments.
func FetchUpstoxNSE(ctx context.Context, client *http.Client, sourceURL string) ([]MasterInstrument, error) {
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		sourceURL = DefaultNSEInstrumentsURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build instrument master request: %w", err)
	}
	req.Header.Set("Accept", "application/json, application/gzip")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch instrument master: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch instrument master: HTTP %d", resp.StatusCode)
	}

	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxInstrumentBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read instrument master: %w", err)
	}
	if len(rawBody) > maxInstrumentBodyBytes {
		return nil, errors.New("instrument master response exceeds size limit")
	}

	jsonBody := rawBody
	if len(rawBody) >= 2 && rawBody[0] == 0x1f && rawBody[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(rawBody))
		if err != nil {
			return nil, fmt.Errorf("open instrument master gzip: %w", err)
		}
		jsonBody, err = io.ReadAll(io.LimitReader(zr, maxInstrumentBodyBytes+1))
		_ = zr.Close()
		if err != nil {
			return nil, fmt.Errorf("read instrument master gzip: %w", err)
		}
		if len(jsonBody) > maxInstrumentBodyBytes {
			return nil, errors.New("instrument master payload exceeds size limit")
		}
	}

	var raw []rawInstrument
	if err := json.Unmarshal(jsonBody, &raw); err != nil {
		return nil, fmt.Errorf("decode instrument master: %w", err)
	}

	seenKeys := make(map[string]struct{}, len(raw))
	seenSymbols := make(map[string]struct{}, len(raw))
	out := make([]MasterInstrument, 0, len(raw))
	for _, item := range raw {
		if item.Segment != "NSE_EQ" || item.InstrumentType != "EQ" {
			continue
		}
		key := strings.TrimSpace(item.InstrumentKey)
		symbol := strings.ToUpper(strings.TrimSpace(item.TradingSymbol))
		if key == "" || symbol == "" {
			continue
		}
		if _, ok := seenKeys[key]; ok {
			continue
		}
		if _, ok := seenSymbols[symbol]; ok {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = strings.TrimSpace(item.ShortName)
		}
		if name == "" {
			name = symbol
		}
		lotSize := int(math.Round(item.LotSize))
		if lotSize <= 0 {
			lotSize = 1
		}
		// Upstox quotes tick_size in paise; the stocks table stores rupees.
		tickSize := math.Round(item.TickSize) / 100
		if tickSize <= 0 {
			tickSize = 0.05
		}

		seenKeys[key] = struct{}{}
		seenSymbols[symbol] = struct{}{}
		out = append(out, MasterInstrument{
			InstrumentKey: key,
			Symbol:        symbol,
			CompanyName:   name,
			Exchange:      "NSE",
			LotSize:       lotSize,
			TickSize:      tickSize,
		})
	}
	if len(out) == 0 {
		return nil, errors.New("instrument master contains no NSE equity instruments")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out, nil
}
