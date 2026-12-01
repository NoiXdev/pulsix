package publicweb

import (
	"log/slog"
	"net/http"
)

// Policy is the header set one public listener answers with.
type Policy struct {
	// CSP is the Content-Security-Policy.
	CSP string
	// CacheControl is the default Cache-Control; a handler may replace it
	// on an answer (a refusal that must not be cached).
	CacheControl string
	// Robots is the X-Robots-Tag.
	Robots string
}

// Headers sets the strict response headers every answer of a public
// listener carries: the policy's CSP, caching and robots rule, no
// referrer, no sniffing, no framing, and HSTS when the listener itself
// terminates TLS (rollout fix round 1, finding 8; behind a proxy the
// proxy speaks for the scheme).
func Headers(p Policy) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("Content-Security-Policy", p.CSP)
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Cache-Control", p.CacheControl)
			h.Set("X-Robots-Tag", p.Robots)
			if r.TLS != nil {
				h.Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Recoverer turns a panic into a logged 500. The path is logged through
// redact, so a path carrying a secret (a rollout link's token) is never
// written out.
func Recoverer(log *slog.Logger, what string, redact func(string) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if v := recover(); v != nil {
					log.ErrorContext(r.Context(), what+" route panicked", "panic", v, "path", redact(r.URL.Path))
					w.Header().Set("Cache-Control", "no-store")
					http.Error(w, "internal error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
