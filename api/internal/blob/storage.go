package blob

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultMaxSizeBytes = 16 << 20 // 16 MiB
	defaultMaxTTL       = 15 * time.Minute
	defaultPresignTTL   = 5 * time.Minute
)

var (
	ErrNotFound           = errors.New("blob: object not found")
	ErrSizeExceeded       = errors.New("blob: object exceeds maximum allowed size")
	ErrInvalidContentType = errors.New("blob: unsupported content type")
	ErrInvalidTTL         = errors.New("blob: presign ttl must be positive and bounded")
	ErrInvalidSignature   = errors.New("blob: invalid or expired presigned url")
)

var allowedContentTypes = map[string]bool{
	"application/json":         true,
	"application/octet-stream": true,
	"application/x-parquet":    true,
	"text/csv":                 true,
}

// Storage abstracts artifact persistence (local FS in dev, S3-compatible in prod).
type Storage interface {
	Put(ctx context.Context, key string, contentType string, r io.Reader, size int64) (string, error)
	PresignGet(ctx context.Context, uri string, ttl time.Duration) (string, time.Time, error)
	Open(ctx context.Context, uri string) (io.ReadCloser, string, error)
	Exists(ctx context.Context, uri string) (bool, error)
	VerifyPresigned(key string, expiresUnix int64, sig string) error
}

// LocalStorage stores artifacts on the local filesystem and mints HMAC-SHA256 presigned URLs.
type LocalStorage struct {
	baseDir      string
	baseURL      string
	secret       []byte
	maxSizeBytes int64
	maxTTL       time.Duration
	nowFn        func() time.Time
}

// LocalConfig configures LocalStorage.
type LocalConfig struct {
	BaseDir      string
	BaseURL      string
	Secret       []byte
	MaxSizeBytes int64
	MaxTTL       time.Duration
}

// NewLocalStorage constructs a LocalStorage backed by cfg.BaseDir.
func NewLocalStorage(cfg LocalConfig) (*LocalStorage, error) {
	if strings.TrimSpace(cfg.BaseDir) == "" {
		return nil, errors.New("blob: base dir is required")
	}
	absDir, err := filepath.Abs(cfg.BaseDir)
	if err != nil {
		return nil, fmt.Errorf("blob: resolve base dir: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o750); err != nil {
		return nil, fmt.Errorf("blob: create base dir: %w", err)
	}

	secret := cfg.Secret
	if len(secret) == 0 {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("blob: generate signing secret: %w", err)
		}
	}

	maxSize := cfg.MaxSizeBytes
	if maxSize <= 0 {
		maxSize = defaultMaxSizeBytes
	}
	maxTTL := cfg.MaxTTL
	if maxTTL <= 0 {
		maxTTL = defaultMaxTTL
	}
	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if baseURL == "" {
		baseURL = "/api/v1/artifacts"
	}

	return &LocalStorage{
		baseDir:      absDir,
		baseURL:      baseURL,
		secret:       secret,
		maxSizeBytes: maxSize,
		maxTTL:       maxTTL,
		nowFn:        func() time.Time { return time.Now().UTC() },
	}, nil
}

// SetNowFunc overrides the clock for deterministic expiry tests.
func (s *LocalStorage) SetNowFunc(fn func() time.Time) {
	if fn != nil {
		s.nowFn = fn
	}
}

func (s *LocalStorage) resolvePath(keyOrURI string) (string, string, error) {
	key := strings.TrimPrefix(strings.TrimSpace(keyOrURI), "local://")
	key = strings.TrimLeft(filepath.ToSlash(key), "/")
	if key == "" || strings.Contains(key, "..") {
		return "", "", ErrNotFound
	}
	full := filepath.Join(s.baseDir, filepath.FromSlash(key))
	if !strings.HasPrefix(full, s.baseDir+string(filepath.Separator)) {
		return "", "", ErrNotFound
	}
	return key, full, nil
}

// Put writes an artifact to disk enforcing content-type and size caps.
func (s *LocalStorage) Put(_ context.Context, key string, contentType string, r io.Reader, size int64) (string, error) {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if !allowedContentTypes[ct] {
		return "", fmt.Errorf("%w: %q", ErrInvalidContentType, contentType)
	}
	if size > s.maxSizeBytes {
		return "", fmt.Errorf("%w: %d > %d", ErrSizeExceeded, size, s.maxSizeBytes)
	}

	cleanKey, fullPath, err := s.resolvePath(key)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o750); err != nil {
		return "", fmt.Errorf("blob: mkdir: %w", err)
	}

	f, err := os.CreateTemp(filepath.Dir(fullPath), ".tmp-*")
	if err != nil {
		return "", fmt.Errorf("blob: create temp file: %w", err)
	}
	tmpName := f.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpName)
		}
	}()

	limited := io.LimitReader(r, s.maxSizeBytes+1)
	n, copyErr := io.Copy(f, limited)
	closeErr := f.Close()
	if copyErr != nil {
		return "", fmt.Errorf("blob: write failed: %w", copyErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("blob: close failed: %w", closeErr)
	}
	if n > s.maxSizeBytes {
		return "", fmt.Errorf("%w: %d > %d", ErrSizeExceeded, n, s.maxSizeBytes)
	}

	if err := os.Rename(tmpName, fullPath); err != nil {
		return "", fmt.Errorf("blob: rename failed: %w", err)
	}
	cleanupTmp = false
	return "local://" + cleanKey, nil
}

// PresignGet mints a short-TTL HMAC-signed URL for an existing artifact.
func (s *LocalStorage) PresignGet(_ context.Context, uri string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = defaultPresignTTL
	}
	if ttl > s.maxTTL {
		return "", time.Time{}, fmt.Errorf("%w: max %s", ErrInvalidTTL, s.maxTTL)
	}

	key, fullPath, err := s.resolvePath(uri)
	if err != nil {
		return "", time.Time{}, err
	}
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		return "", time.Time{}, ErrNotFound
	}

	expiresAt := s.nowFn().Add(ttl)
	expUnix := expiresAt.Unix()
	sig := s.sign(key, expUnix)

	q := url.Values{}
	q.Set("key", key)
	q.Set("expires", strconv.FormatInt(expUnix, 10))
	q.Set("sig", sig)

	return s.baseURL + "?" + q.Encode(), expiresAt, nil
}

// Open opens an existing artifact for reading.
func (s *LocalStorage) Open(_ context.Context, uri string) (io.ReadCloser, string, error) {
	key, fullPath, err := s.resolvePath(uri)
	if err != nil {
		return nil, "", err
	}
	f, err := os.Open(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	ct := "application/octet-stream"
	if strings.HasSuffix(strings.ToLower(key), ".json") {
		ct = "application/json"
	} else if strings.HasSuffix(strings.ToLower(key), ".csv") {
		ct = "text/csv"
	}
	return f, ct, nil
}

// Exists reports whether an artifact already exists.
func (s *LocalStorage) Exists(_ context.Context, uri string) (bool, error) {
	_, fullPath, err := s.resolvePath(uri)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	info, err := os.Stat(fullPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return !info.IsDir(), nil
}

// VerifyPresigned validates the HMAC signature and expiration timestamp.
func (s *LocalStorage) VerifyPresigned(key string, expiresUnix int64, sig string) error {
	if s.nowFn().Unix() > expiresUnix {
		return ErrInvalidSignature
	}
	expected := s.sign(key, expiresUnix)
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return ErrInvalidSignature
	}
	return nil
}

func (s *LocalStorage) sign(key string, expUnix int64) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(key))
	mac.Write([]byte("|"))
	mac.Write([]byte(strconv.FormatInt(expUnix, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}
