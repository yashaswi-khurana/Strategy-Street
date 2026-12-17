package httpx

import (
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"
)

// decodedURLParam resolves percent-encoding in a chi path parameter.
// chi exposes raw segments when the request carries URL.RawPath, so symbols
// containing characters like '&' arrive as "M%26M".
func decodedURLParam(r *http.Request, key string) string {
	raw := chi.URLParam(r, key)
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return raw
	}
	return decoded
}
