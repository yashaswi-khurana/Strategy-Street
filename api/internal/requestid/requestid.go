package requestid

import "context"

type contextKey struct{}

// With stores a request ID in ctx.
func With(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, contextKey{}, requestID)
}

// Get retrieves the request ID from ctx, or "" if absent.
func Get(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if val, ok := ctx.Value(contextKey{}).(string); ok {
		return val
	}
	return ""
}
