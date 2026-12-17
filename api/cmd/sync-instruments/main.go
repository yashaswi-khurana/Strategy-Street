package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/strategy-street/api/internal/instruments"
	"github.com/strategy-street/api/internal/store/metadata"
)

func main() {
	dbURLFlag := flag.String("db", "", "Database URL (defaults to DATABASE_URL or localhost:5432)")
	urlFlag := flag.String("url", "", "Upstox NSE instrument master URL (defaults to Upstox BOD asset)")
	flag.Parse()

	dbURL := *dbURLFlag
	if dbURL == "" {
		dbURL = os.Getenv("DATABASE_URL")
	}
	if dbURL == "" {
		dbURL = "postgres://postgres:postgres@localhost:5432/strategystreet?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		log.Fatalf("Failed connecting to database: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("Database ping failed: %v", err)
	}

	syncer := instruments.NewSyncer(metadata.NewStore(pool), instruments.Config{URL: *urlFlag})
	res, err := syncer.Sync(ctx)
	if err != nil {
		log.Fatalf("Instrument sync failed: %v", err)
	}
	fmt.Printf("Synced Upstox NSE instrument master: fetched=%d inserted=%d updated=%d\n",
		res.Fetched, res.Inserted, res.Updated)
}
