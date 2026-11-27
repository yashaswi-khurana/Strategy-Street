package historical

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/strategy-street/api/internal/httpx"
	"github.com/strategy-street/api/internal/store/candles"
	"golang.org/x/time/rate"
)

const (
	defaultBaseURL         = "https://api.upstox.com"
	defaultHTTPTimeout     = 15 * time.Second
	defaultWorkers         = 3
	defaultStarvationAfter = 60 * time.Second
	defaultMaxAttempts     = 3
	defaultMaxBackoff      = 30 * time.Second
	defaultBaseBackoff     = 500 * time.Millisecond
	maxResponseBytes       = 16 << 20 // 16 MiB cap to prevent unbounded body reads
)

// RESTClient implements Client against the Upstox v2 Historical Candle REST API.
type RESTClient struct {
	baseURL     string
	httpClient  *http.Client
	limiter     *rate.Limiter
	tokens      TokenProvider
	logger      *slog.Logger
	metrics     *Metrics
	maxAttempts int
	maxBackoff  time.Duration
	baseBackoff time.Duration
	now         func() time.Time
	scheduler   *priorityScheduler
}

var _ Client = (*RESTClient)(nil)

// NewClient validates cfg, initializes the 3-deque priority scheduler, and returns a RESTClient.
func NewClient(cfg Config) (*RESTClient, error) {
	if cfg.Limiter == nil {
		return nil, fmt.Errorf("%w: rate limiter is required", ErrInvalidRequest)
	}
	if cfg.Tokens == nil {
		return nil, fmt.Errorf("%w: token provider is required", ErrInvalidRequest)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid base_url %q", ErrInvalidRequest, cfg.BaseURL)
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	metrics := cfg.Metrics
	if metrics == nil {
		metrics = NewMetrics()
	}
	workers := cfg.Workers
	if workers <= 0 {
		workers = defaultWorkers
	}
	starvationAfter := cfg.StarvationAfter
	if starvationAfter <= 0 {
		starvationAfter = defaultStarvationAfter
	}
	maxAttempts := cfg.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxAttempts
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}
	baseBackoff := cfg.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = defaultBaseBackoff
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	return &RESTClient{
		baseURL:     baseURL,
		httpClient:  httpClient,
		limiter:     cfg.Limiter,
		tokens:      cfg.Tokens,
		logger:      logger,
		metrics:     metrics,
		maxAttempts: maxAttempts,
		maxBackoff:  maxBackoff,
		baseBackoff: baseBackoff,
		now:         now,
		scheduler:   newPriorityScheduler(workers, starvationAfter, now, metrics),
	}, nil
}

// Close shuts down the priority scheduler workers and rejects unstarted queued jobs.
func (c *RESTClient) Close() error {
	return c.scheduler.close()
}

// Metrics returns the client's Metrics instance.
func (c *RESTClient) Metrics() *Metrics {
	return c.metrics
}

// Fetch retrieves, normalizes, and deduplicates historical candles for [from, to].
func (c *RESTClient) Fetch(ctx context.Context, instrumentKey string, tf candles.Timeframe, from, to time.Time, p Priority) ([]candles.Candle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(instrumentKey) == "" {
		c.metrics.incRequest(p, outcomeInvalidReq)
		return nil, fmt.Errorf("%w: instrumentKey is required", ErrInvalidRequest)
	}
	if !p.valid() {
		c.metrics.incRequest(p, outcomeInvalidReq)
		return nil, fmt.Errorf("%w: invalid priority %d", ErrInvalidRequest, p)
	}

	spec, err := mapTimeframe(tf)
	if err != nil {
		c.metrics.incRequest(p, outcomeInvalidReq)
		return nil, err
	}

	windows, err := splitWindows(tf, from, to, c.now())
	if err != nil {
		c.metrics.incRequest(p, outcomeInvalidReq)
		return nil, err
	}

	var all []candles.Candle
	for _, w := range windows {
		bars, err := c.scheduler.enqueueAndWait(ctx, p, func(jobCtx context.Context, queueWait time.Duration) ([]candles.Candle, error) {
			return c.executeWindow(jobCtx, instrumentKey, tf, spec, w, p, queueWait)
		})
		if err != nil {
			return nil, err
		}
		all = append(all, bars...)
	}

	return normalizeCandles(all, c.metrics), nil
}

func (c *RESTClient) executeWindow(
	ctx context.Context,
	instrumentKey string,
	tf candles.Timeframe,
	spec timeframeSpec,
	w fetchWindow,
	p Priority,
	queueWait time.Duration,
) ([]candles.Candle, error) {
	endpoint := c.buildURL(instrumentKey, spec, w)
	reqID := httpx.GetRequestID(ctx)

	var totalLimiterWait time.Duration
	var lastErr error

	for attempt := 1; attempt <= c.maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, err)
			return nil, err
		}

		waitStart := c.now()
		if err := c.limiter.Wait(ctx); err != nil {
			totalLimiterWait += c.now().Sub(waitStart)
			if ctxErr := ctx.Err(); ctxErr != nil {
				c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, ctxErr)
				return nil, ctxErr
			}
			wrapped := fmt.Errorf("%w: limiter wait: %v", ErrRateLimited, err)
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, wrapped)
			return nil, wrapped
		}
		totalLimiterWait += c.now().Sub(waitStart)

		tok, err := c.tokens.Token(ctx)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, ctxErr)
				return nil, ctxErr
			}
			wrapped := fmt.Errorf("%w: token provider: %v", ErrUnauthorized, err)
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, wrapped)
			return nil, wrapped
		}

		bars, retryable, err := c.doHTTP(ctx, endpoint, tok)
		if err == nil {
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, nil)
			return bars, nil
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, ctxErr)
			return nil, ctxErr
		}

		lastErr = err
		if !retryable || attempt == c.maxAttempts {
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, lastErr)
			return nil, lastErr
		}

		delay := c.backoffDelay(attempt)
		c.logger.WarnContext(ctx, "upstox historical request retrying",
			slog.String("request_id", reqID),
			slog.String("instrument", instrumentKey),
			slog.String("timeframe", string(tf)),
			slog.String("priority", p.String()),
			slog.Int("attempt", attempt),
			slog.Int64("backoff_ms", delay.Milliseconds()),
			slog.String("error", err.Error()),
		)

		if err := sleepWithContext(ctx, delay); err != nil {
			c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, err)
			return nil, err
		}
	}

	c.recordOutcome(ctx, reqID, instrumentKey, tf, p, queueWait+totalLimiterWait, lastErr)
	return nil, lastErr
}

func (c *RESTClient) doHTTP(ctx context.Context, endpoint, token string) ([]candles.Candle, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, fmt.Errorf("%w: build request: %v", ErrInvalidRequest, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, true, fmt.Errorf("%w: execute request: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, true, fmt.Errorf("%w: read response: %v", ErrUpstream, err)
	}

	switch {
	case resp.StatusCode == http.StatusOK:
		bars, err := decodeCandles(body)
		if err != nil {
			return nil, false, err
		}
		return bars, false, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, false, ErrUnauthorized
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, true, ErrRateLimited
	case resp.StatusCode >= 500:
		return nil, true, fmt.Errorf("%w: HTTP %d", ErrUpstream, resp.StatusCode)
	default:
		return nil, false, fmt.Errorf("%w: HTTP %d", ErrInvalidRequest, resp.StatusCode)
	}
}

func (c *RESTClient) buildURL(instrumentKey string, spec timeframeSpec, w fetchWindow) string {
	escapedKey := url.PathEscape(instrumentKey)
	if w.intraday {
		return fmt.Sprintf("%s/v2/historical-candle/intraday/%s/%s/%s",
			c.baseURL, escapedKey, spec.unit, spec.interval)
	}
	return fmt.Sprintf("%s/v2/historical-candle/%s/%s/%s/%s/%s",
		c.baseURL, escapedKey, spec.unit, spec.interval, w.toDate, w.fromDate)
}

func (c *RESTClient) backoffDelay(attempt int) time.Duration {
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	exp := c.baseBackoff << shift
	if exp <= 0 || exp > c.maxBackoff {
		exp = c.maxBackoff
	}
	half := exp / 2
	if half <= 0 {
		return exp
	}
	jitter := time.Duration(rand.Int64N(int64(half) + 1))
	return half + jitter
}

func (c *RESTClient) recordOutcome(ctx context.Context, reqID, instrumentKey string, tf candles.Timeframe, p Priority, wait time.Duration, err error) {
	c.metrics.observeWait(wait)
	outcome := classifyOutcome(err)
	c.metrics.incRequest(p, outcome)

	attrs := []any{
		slog.String("request_id", reqID),
		slog.String("instrument", instrumentKey),
		slog.String("timeframe", string(tf)),
		slog.String("priority", p.String()),
		slog.Int64("wait_ms", wait.Milliseconds()),
		slog.String("outcome", outcome),
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", err.Error()))
		c.logger.WarnContext(ctx, "upstox historical request failed", attrs...)
		return
	}
	c.logger.InfoContext(ctx, "upstox historical request completed", attrs...)
}

func classifyOutcome(err error) string {
	switch {
	case err == nil:
		return outcomeSuccess
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return outcomeCanceled
	case errors.Is(err, ErrRateLimited):
		return outcomeRateLimited
	case errors.Is(err, ErrUnauthorized):
		return outcomeUnauthorized
	case errors.Is(err, ErrInvalidRequest):
		return outcomeInvalidReq
	default:
		return outcomeUpstreamErr
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
