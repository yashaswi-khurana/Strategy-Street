// Package instruments syncs Upstox NSE and MCX instrument masters into local stock metadata.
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

const (
	// DefaultNSEInstrumentsURL is Upstox's public beginning-of-day NSE instrument master.
	DefaultNSEInstrumentsURL = "https://assets.upstox.com/market-quote/instruments/exchange/NSE.json.gz"
	// DefaultMCXInstrumentsURL is Upstox's public beginning-of-day MCX instrument master.
	DefaultMCXInstrumentsURL = "https://assets.upstox.com/market-quote/instruments/exchange/MCX.json.gz"
	// CommoditySectorName is assigned to every synced MCX futures contract.
	CommoditySectorName = "Commodities"
)

const (
	maxInstrumentBodyBytes = 96 << 20
	defaultHTTPTimeout     = 30 * time.Second
)

var istZone = time.FixedZone("IST", 5*3600+30*60)

// MasterInstrument is one active instrument parsed from an Upstox instrument master.
type MasterInstrument struct {
	InstrumentKey string
	Symbol        string
	CompanyName   string
	Exchange      string
	LotSize       int
	TickSize      float64
	SectorName    string
}

type rawInstrument struct {
	Segment          string  `json:"segment"`
	Name             string  `json:"name"`
	ShortName        string  `json:"short_name"`
	Exchange         string  `json:"exchange"`
	InstrumentType   string  `json:"instrument_type"`
	InstrumentKey    string  `json:"instrument_key"`
	LotSize          float64 `json:"lot_size"`
	TickSize         float64 `json:"tick_size"`
	TradingSymbol    string  `json:"trading_symbol"`
	Expiry           float64 `json:"expiry"`
	UnderlyingSymbol string  `json:"underlying_symbol"`
	AssetSymbol      string  `json:"asset_symbol"`
}

// FetchUpstoxNSE downloads and parses the Upstox NSE instrument master,
// keeping only NSE_EQ equity instruments.
func FetchUpstoxNSE(ctx context.Context, client *http.Client, sourceURL string) ([]MasterInstrument, error) {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		sourceURL = DefaultNSEInstrumentsURL
	}
	raw, err := fetchRawInstruments(ctx, client, sourceURL)
	if err != nil {
		return nil, err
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

		seenKeys[key] = struct{}{}
		seenSymbols[symbol] = struct{}{}
		out = append(out, MasterInstrument{
			InstrumentKey: key,
			Symbol:        symbol,
			CompanyName:   name,
			Exchange:      "NSE",
			LotSize:       lotSizeOrOne(item.LotSize),
			TickSize:      tickSizeFromPaise(item.TickSize),
		})
	}
	if len(out) == 0 {
		return nil, errors.New("instrument master contains no NSE equity instruments")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out, nil
}

// FetchUpstoxMCXFutures downloads and parses the Upstox MCX instrument master,
// keeping only unexpired MCX_FO futures contracts. Symbols are namespaced as
// MCX_<UNDERLYING>_FUT_<DDMMMYY> so they never collide with NSE tickers.
func FetchUpstoxMCXFutures(ctx context.Context, client *http.Client, sourceURL string, now time.Time) ([]MasterInstrument, error) {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		sourceURL = DefaultMCXInstrumentsURL
	}
	raw, err := fetchRawInstruments(ctx, client, sourceURL)
	if err != nil {
		return nil, err
	}

	nowIST := now.In(istZone)
	today := time.Date(nowIST.Year(), nowIST.Month(), nowIST.Day(), 0, 0, 0, 0, istZone)

	seenKeys := make(map[string]struct{}, len(raw))
	seenSymbols := make(map[string]struct{}, len(raw))
	out := make([]MasterInstrument, 0, len(raw))
	for _, item := range raw {
		if item.Segment != "MCX_FO" || item.InstrumentType != "FUT" {
			continue
		}
		key := strings.TrimSpace(item.InstrumentKey)
		if key == "" {
			continue
		}
		expiry, ok := parseExpiry(item.Expiry)
		if !ok {
			continue
		}
		expiryDay := time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, istZone)
		if expiryDay.Before(today) {
			continue
		}
		underlying := strings.ToUpper(strings.TrimSpace(item.UnderlyingSymbol))
		if underlying == "" {
			underlying = strings.ToUpper(strings.TrimSpace(item.AssetSymbol))
		}
		if underlying == "" {
			if fields := strings.Fields(item.TradingSymbol); len(fields) > 0 {
				underlying = strings.ToUpper(fields[0])
			}
		}
		if underlying == "" {
			continue
		}
		symbol := fmt.Sprintf("MCX_%s_FUT_%s", underlying, strings.ToUpper(expiryDay.Format("02Jan06")))
		if _, ok := seenKeys[key]; ok {
			continue
		}
		if _, ok := seenSymbols[symbol]; ok {
			continue
		}
		name := strings.TrimSpace(item.TradingSymbol)
		if name == "" {
			name = symbol
		}

		seenKeys[key] = struct{}{}
		seenSymbols[symbol] = struct{}{}
		out = append(out, MasterInstrument{
			InstrumentKey: key,
			Symbol:        symbol,
			CompanyName:   name,
			Exchange:      "MCX",
			LotSize:       lotSizeOrOne(item.LotSize),
			TickSize:      tickSizeFromPaise(item.TickSize),
			SectorName:    CommoditySectorName,
		})
	}
	if len(out) == 0 {
		return nil, errors.New("instrument master contains no active MCX futures")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Symbol < out[j].Symbol })
	return out, nil
}

func parseExpiry(raw float64) (time.Time, bool) {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return time.Time{}, false
	}
	if raw > 1e11 {
		return time.UnixMilli(int64(raw)).In(istZone), true
	}
	return time.Unix(int64(raw), 0).In(istZone), true
}

func lotSizeOrOne(raw float64) int {
	lotSize := int(math.Round(raw))
	if lotSize <= 0 {
		return 1
	}
	return lotSize
}

// Upstox quotes tick_size in paise; the stocks table stores rupees.
func tickSizeFromPaise(raw float64) float64 {
	tickSize := math.Round(raw) / 100
	if tickSize <= 0 {
		return 0.05
	}
	return tickSize
}

func fetchRawInstruments(ctx context.Context, client *http.Client, sourceURL string) ([]rawInstrument, error) {
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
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
	return raw, nil
}
