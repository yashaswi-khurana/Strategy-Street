// Package dataset builds content-addressed snapshots of the exact bars served
// to a backtest. The hash is canonical over the market data only; the JSON
// artifact is deterministic so identical bars produce byte-identical files.
package dataset

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/store/candles"
)

const (
	// Version is part of the hash preimage; bump when the canonical layout changes.
	Version = 1
	// KeyPrefix is the blob key namespace for pinned datasets.
	KeyPrefix = "datasets/"
	hashTag   = "strategy-street-bars/v1"
)

// FieldOrder documents the canonical hash/artifact column order.
var FieldOrder = []string{"bucket_time", "open", "high", "low", "close", "volume", "oi"}

// Artifact is the deterministic JSON payload stored at datasets/{hash}.json.
type Artifact struct {
	Version    int         `json:"version"`
	Hash       string      `json:"hash"`
	FieldOrder []string    `json:"field_order"`
	Bars       [][7]string `json:"bars"`
}

// Hash returns the SHA-256 of the canonical bar rows. Bars are sorted by
// bucket_time so callers cannot make the hash order-dependent.
func Hash(bars []candles.Candle) (string, error) {
	rows, err := canonicalRows(bars)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = h.Write([]byte(hashTag + "\n"))
	for _, row := range rows {
		_, _ = h.Write([]byte(strings.Join(row[:], "|")))
		_, _ = h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Marshal returns the canonical artifact bytes for the given hash and bars.
func Marshal(hash string, bars []candles.Candle) ([]byte, error) {
	rows, err := canonicalRows(bars)
	if err != nil {
		return nil, err
	}
	out := Artifact{
		Version:    Version,
		Hash:       hash,
		FieldOrder: append([]string(nil), FieldOrder...),
		Bars:       make([][7]string, len(rows)),
	}
	for i, row := range rows {
		var fixed [7]string
		copy(fixed[:], row[:])
		out.Bars[i] = fixed
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal dataset artifact: %w", err)
	}
	return raw, nil
}

// Write pins bars at datasets/{hash}.json, skipping the write when the object
// already exists. The URI is content-addressed and safe to store in results.
func Write(ctx context.Context, store blob.Storage, bars []candles.Candle) (hash, uri string, err error) {
	if store == nil {
		return "", "", fmt.Errorf("dataset: blob storage is not configured")
	}
	hash, err = Hash(bars)
	if err != nil {
		return "", "", err
	}
	payload, err := Marshal(hash, bars)
	if err != nil {
		return "", "", err
	}

	key := KeyPrefix + hash + ".json"
	exists, err := store.Exists(ctx, key)
	if err != nil {
		return "", "", fmt.Errorf("dataset: check existing artifact: %w", err)
	}
	if exists {
		return hash, "local://" + key, nil
	}

	writtenURI, err := store.Put(ctx, key, "application/json", bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return "", "", fmt.Errorf("dataset: persist artifact: %w", err)
	}
	return hash, writtenURI, nil
}

func canonicalRows(bars []candles.Candle) ([][7]string, error) {
	sorted := append([]candles.Candle(nil), bars...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].BucketTime.Before(sorted[j].BucketTime)
	})

	rows := make([][7]string, 0, len(sorted))
	for i, bar := range sorted {
		prices, err := canonicalPrices([]pgtype.Numeric{bar.Open, bar.High, bar.Low, bar.Close})
		if err != nil {
			return nil, fmt.Errorf("dataset: bar %d: %w", i, err)
		}
		rows = append(rows, [7]string{
			bar.BucketTime.UTC().Format(time.RFC3339Nano),
			prices[0],
			prices[1],
			prices[2],
			prices[3],
			strconv.FormatInt(bar.Volume, 10),
			strconv.FormatInt(bar.OI, 10),
		})
	}
	return rows, nil
}

func canonicalPrices(values []pgtype.Numeric) ([4]string, error) {
	names := [4]string{"open", "high", "low", "close"}
	var out [4]string
	for i, n := range values {
		text := candles.NumericToText(n)
		if strings.TrimSpace(text) == "" {
			return out, fmt.Errorf("%s is not a valid numeric", names[i])
		}
		d, err := decimal.NewFromString(text)
		if err != nil {
			return out, fmt.Errorf("%s: %w", names[i], err)
		}
		out[i] = d.StringFixed(4)
	}
	return out, nil
}
