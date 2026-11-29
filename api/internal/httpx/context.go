package httpx

import (
	"context"

	"github.com/strategy-street/api/internal/requestid"
)

const (
	HeaderRequestID = "X-Request-Id"
)

func WithRequestID(ctx context.Context, requestID string) context.Context {
	return requestid.With(ctx, requestID)
}

func GetRequestID(ctx context.Context) string {
	return requestid.Get(ctx)
}
