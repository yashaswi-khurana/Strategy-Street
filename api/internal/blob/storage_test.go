package blob_test

import (
	"bytes"
	"context"
	"io"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/strategy-street/api/internal/blob"
)

func TestLocalStorage_PutPresignExpiryAndMissing(t *testing.T) {
	dir := t.TempDir()
	st, err := blob.NewLocalStorage(blob.LocalConfig{
		BaseDir:      dir,
		MaxSizeBytes: 1024,
		MaxTTL:       10 * time.Minute,
	})
	require.NoError(t, err)

	ctx := context.Background()

	// Reject unsupported content type
	_, err = st.Put(ctx, "run1/trades.exe", "application/x-msdownload", bytes.NewReader([]byte("x")), 1)
	require.ErrorIs(t, err, blob.ErrInvalidContentType)

	// Reject oversized blob
	big := bytes.Repeat([]byte("a"), 2048)
	_, err = st.Put(ctx, "run1/trades.json", "application/json", bytes.NewReader(big), int64(len(big)))
	require.ErrorIs(t, err, blob.ErrSizeExceeded)

	// Valid put
	payload := []byte(`[{"pnl":120.5}]`)
	uri, err := st.Put(ctx, "run1/RELIANCE_trades.json", "application/json", bytes.NewReader(payload), int64(len(payload)))
	require.NoError(t, err)
	require.Equal(t, "local://run1/RELIANCE_trades.json", uri)

	// Missing artifact returns ErrNotFound
	_, _, err = st.PresignGet(ctx, "local://run1/missing.json", time.Minute)
	require.ErrorIs(t, err, blob.ErrNotFound)

	// Unbounded TTL rejected
	_, _, err = st.PresignGet(ctx, uri, time.Hour)
	require.ErrorIs(t, err, blob.ErrInvalidTTL)

	// Valid presign + verify + expiry
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	st.SetNowFunc(func() time.Time { return now })

	signedURL, exp, err := st.PresignGet(ctx, uri, 2*time.Minute)
	require.NoError(t, err)
	require.Equal(t, now.Add(2*time.Minute), exp)

	parsed, err := url.Parse(signedURL)
	require.NoError(t, err)
	q := parsed.Query()
	expUnix, err := strconv.ParseInt(q.Get("expires"), 10, 64)
	require.NoError(t, err)
	require.NoError(t, st.VerifyPresigned(q.Get("key"), expUnix, q.Get("sig")))

	rc, ct, err := st.Open(ctx, uri)
	require.NoError(t, err)
	gotBytes, err := io.ReadAll(rc)
	_ = rc.Close()
	require.NoError(t, err)
	require.Equal(t, "application/json", ct)
	require.Equal(t, payload, gotBytes)

	// Advance past expiry -> VerifyPresigned rejects
	st.SetNowFunc(func() time.Time { return now.Add(3 * time.Minute) })
	err = st.VerifyPresigned(q.Get("key"), expUnix, q.Get("sig"))
	require.ErrorIs(t, err, blob.ErrInvalidSignature)
}
