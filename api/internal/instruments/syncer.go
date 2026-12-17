package instruments

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/strategy-street/api/internal/store/metadata"
)

// StockMasterStore persists fetched master instruments into local stock metadata.
type StockMasterStore interface {
	SyncStockMaster(ctx context.Context, records []metadata.StockMasterRecord) (metadata.StockSyncSummary, error)
}

// Config configures a Syncer. Zero values use production defaults.
type Config struct {
	NSEURL string
	MCXURL string
	Client *http.Client
	Logger *slog.Logger
	Now    func() time.Time
}

// SyncResult summarizes one instrument master sync.
type SyncResult struct {
	Fetched  int `json:"fetched"`
	Inserted int `json:"inserted"`
	Updated  int `json:"updated"`
}

// Syncer fetches the Upstox NSE and MCX instrument masters and upserts them
// into the stocks table.
type Syncer struct {
	store  StockMasterStore
	nseURL string
	mcxURL string
	client *http.Client
	logger *slog.Logger
	now    func() time.Time
}

// NewSyncer constructs a Syncer with production defaults.
func NewSyncer(store StockMasterStore, cfg Config) *Syncer {
	nseURL := cfg.NSEURL
	if nseURL == "" {
		nseURL = DefaultNSEInstrumentsURL
	}
	mcxURL := cfg.MCXURL
	if mcxURL == "" {
		mcxURL = DefaultMCXInstrumentsURL
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Syncer{
		store:  store,
		nseURL: nseURL,
		mcxURL: mcxURL,
		client: client,
		logger: logger,
		now:    now,
	}
}

// Sync downloads the NSE and MCX instrument masters and upserts every active
// equity and futures contract.
func (s *Syncer) Sync(ctx context.Context) (SyncResult, error) {
	if s == nil || s.store == nil {
		return SyncResult{}, fmt.Errorf("instrument syncer: store is required")
	}
	nseItems, err := FetchUpstoxNSE(ctx, s.client, s.nseURL)
	if err != nil {
		return SyncResult{}, err
	}
	mcxItems, err := FetchUpstoxMCXFutures(ctx, s.client, s.mcxURL, s.now())
	if err != nil {
		return SyncResult{}, err
	}
	items := make([]MasterInstrument, 0, len(nseItems)+len(mcxItems))
	items = append(items, nseItems...)
	items = append(items, mcxItems...)

	records := make([]metadata.StockMasterRecord, 0, len(items))
	for _, item := range items {
		records = append(records, metadata.StockMasterRecord{
			InstrumentKey: item.InstrumentKey,
			Symbol:        item.Symbol,
			CompanyName:   item.CompanyName,
			Exchange:      item.Exchange,
			LotSize:       item.LotSize,
			TickSize:      item.TickSize,
			SectorName:    item.SectorName,
		})
	}
	summary, err := s.store.SyncStockMaster(ctx, records)
	if err != nil {
		return SyncResult{}, fmt.Errorf("instrument syncer: %w", err)
	}
	s.logger.Info("synced Upstox instrument masters",
		slog.Int("nse_fetched", len(nseItems)),
		slog.Int("mcx_fetched", len(mcxItems)),
		slog.Int("inserted", summary.Inserted),
		slog.Int("updated", summary.Updated),
	)
	return SyncResult{Fetched: len(items), Inserted: summary.Inserted, Updated: summary.Updated}, nil
}
