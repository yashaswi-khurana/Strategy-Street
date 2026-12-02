package dataset_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/blob"
	"github.com/strategy-street/api/internal/dataset"
	"github.com/strategy-street/api/internal/store/candles"
)

func testBar(t *testing.T, bucket time.Time, open, high, low, closePrice float64, volume, oi int64) candles.Candle {
	t.Helper()
	c, err := candles.NewCandleFromFloats(1, bucket, open, high, low, closePrice, volume, oi)
	require.NoError(t, err)
	return c
}

func testBars(t *testing.T) []candles.Candle {
	t.Helper()
	base := time.Date(2024, 1, 2, 3, 45, 0, 0, time.UTC)
	return []candles.Candle{
		testBar(t, base, 100, 101, 99, 100.5, 1000, 5),
		testBar(t, base.Add(time.Minute), 100.5, 102, 100, 101.25, 1200, 6),
	}
}

func TestHashIsStableAcrossInputOrderAndScale(t *testing.T) {
	bars := testBars(t)

	h1, err := dataset.Hash(bars)
	require.NoError(t, err)

	reversed := []candles.Candle{bars[1], bars[0]}
	h2, err := dataset.Hash(reversed)
	require.NoError(t, err)
	require.Equal(t, h1, h2)

	// Same values parsed with a different decimal scale must hash identically.
	scaled := append([]candles.Candle(nil), bars...)
	scaled[0].Open = candles.MustTextToNumeric("100")
	scaled[0].Close = candles.MustTextToNumeric("100.5000")
	h3, err := dataset.Hash(scaled)
	require.NoError(t, err)
	require.Equal(t, h1, h3)
}

func TestHashChangesWhenABarChanges(t *testing.T) {
	bars := testBars(t)
	h1, err := dataset.Hash(bars)
	require.NoError(t, err)

	changed := append([]candles.Candle(nil), bars...)
	changed[1].Close = candles.MustTextToNumeric("101.2501")
	h2, err := dataset.Hash(changed)
	require.NoError(t, err)
	require.NotEqual(t, h1, h2)
}

func TestMarshalIsByteIdentical(t *testing.T) {
	bars := testBars(t)
	hash, err := dataset.Hash(bars)
	require.NoError(t, err)

	first, err := dataset.Marshal(hash, bars)
	require.NoError(t, err)
	second, err := dataset.Marshal(hash, []candles.Candle{bars[1], bars[0]})
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Contains(t, string(first), `"field_order":["bucket_time","open","high","low","close","volume","oi"]`)
}

type countingStore struct {
	blob.Storage
	puts int
}

func (c *countingStore) Put(ctx context.Context, key, contentType string, r io.Reader, size int64) (string, error) {
	c.puts++
	return c.Storage.Put(ctx, key, contentType, r, size)
}

func TestWriteDedupesContentAddressedArtifact(t *testing.T) {
	dir := t.TempDir()
	store, err := blob.NewLocalStorage(blob.LocalConfig{BaseDir: dir})
	require.NoError(t, err)
	counter := &countingStore{Storage: store}
	bars := testBars(t)

	hash1, uri1, err := dataset.Write(context.Background(), counter, bars)
	require.NoError(t, err)
	hash2, uri2, err := dataset.Write(context.Background(), counter, bars)
	require.NoError(t, err)

	require.Equal(t, hash1, hash2)
	require.Equal(t, uri1, uri2)
	require.Equal(t, 1, counter.puts, "second write must dedupe")
	require.True(t, strings.HasPrefix(uri1, "local://datasets/"))
	require.Contains(t, uri1, hash1)

	key := strings.TrimPrefix(uri1, "local://")
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(key)))
	require.NoError(t, err)
	require.Contains(t, string(raw), hash1)
}
