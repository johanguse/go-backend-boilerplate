package middleware

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/johanguse/go-backend-boilerplate/internal/httpx"
)

var safeHTTPMethods = map[string]struct{}{
	http.MethodGet:     {},
	http.MethodHead:    {},
	http.MethodOptions: {},
	http.MethodTrace:   {},
}

var csrfExemptPrefixes = []string{
	"/api/v1/webhooks/",
	"/api/v1/payments/webhook",
	"/api/v1/fiscal/webhook",
	"/mcp",
}

// CSRFOrigin validates Origin/Referer headers on unsafe cookie-authenticated requests.
// Bearer-authenticated API calls and signed webhook endpoints are exempt.
func CSRFOrigin(allowedOrigins []string, cookieName string) func(http.Handler) http.Handler {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		norm := normalizeOrigin(o)
		if norm != "" {
			allowed[norm] = struct{}{}
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := safeHTTPMethods[r.Method]; ok {
				next.ServeHTTP(w, r)
				return
			}
			for _, prefix := range csrfExemptPrefixes {
				if strings.HasPrefix(r.URL.Path, prefix) {
					next.ServeHTTP(w, r)
					return
				}
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ") {
				next.ServeHTTP(w, r)
				return
			}

			// Only enforce when session cookie is present (or any cookie on mutating requests).
			if _, err := r.Cookie(cookieName); err != nil && r.Header.Get("Cookie") == "" {
				next.ServeHTTP(w, r)
				return
			}

			origin := normalizeOrigin(r.Header.Get("Origin"))
			if origin == "" {
				origin = normalizeOrigin(r.Header.Get("Referer"))
			}
			if origin == "" {
				httpx.WriteCodedError(w, http.StatusForbidden, "CSRF_ORIGIN_MISSING", "Missing Origin or Referer header")
				return
			}
			if _, ok := allowed[origin]; !ok {
				httpx.WriteCodedError(w, http.StatusForbidden, "CSRF_ORIGIN_MISMATCH", "Untrusted request origin")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func normalizeOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}
