package instruments

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/strategy-street/api/internal/store/metadata"
)

// StockMasterStore persists fetched master instruments into local stock metadata.
type StockMasterStore interface {
	SyncStockMaster(ctx context.Context, records []metadata.StockMasterRecord) (metadata.StockSyncSummary, error)
}

// Config configures a Syncer. Zero values use production defaults.
type Config struct {
	URL    string
	Client *http.Client
	Logger *slog.Logger
}

// SyncResult summarizes one instrument master sync.
type SyncResult struct {
	Fetched  int `json:"fetched"`
	Inserted int `json:"inserted"`
	Updated  int `json:"updated"`
}

// Syncer fetches the Upstox NSE instrument master and upserts it into the stocks table.
type Syncer struct {
	store  StockMasterStore
	url    string
	client *http.Client
	logger *slog.Logger
}

// NewSyncer constructs a Syncer with production defaults.
func NewSyncer(store StockMasterStore, cfg Config) *Syncer {
	url := cfg.URL
	if url == "" {
		url = DefaultNSEInstrumentsURL
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Syncer{store: store, url: url, client: client, logger: logger}
}

// Sync downloads the NSE instrument master and upserts every active equity.
func (s *Syncer) Sync(ctx context.Context) (SyncResult, error) {
	if s == nil || s.store == nil {
		return SyncResult{}, fmt.Errorf("instrument syncer: store is required")
	}
	items, err := FetchUpstoxNSE(ctx, s.client, s.url)
	if err != nil {
		return SyncResult{}, err
	}
	records := make([]metadata.StockMasterRecord, 0, len(items))
	for _, item := range items {
		records = append(records, metadata.StockMasterRecord{
			InstrumentKey: item.InstrumentKey,
			Symbol:        item.Symbol,
			CompanyName:   item.CompanyName,
			Exchange:      item.Exchange,
			LotSize:       item.LotSize,
			TickSize:      item.TickSize,
		})
	}
	summary, err := s.store.SyncStockMaster(ctx, records)
	if err != nil {
		return SyncResult{}, fmt.Errorf("instrument syncer: %w", err)
	}
	s.logger.Info("synced Upstox NSE instrument master",
		slog.Int("fetched", len(items)),
		slog.Int("inserted", summary.Inserted),
		slog.Int("updated", summary.Updated),
	)
	return SyncResult{Fetched: len(items), Inserted: summary.Inserted, Updated: summary.Updated}, nil
}
