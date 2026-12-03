package publicweb

import (
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestHeadersSetThePolicy: every answer carries the policy's headers and
// the fixed strict ones; HSTS only when the listener terminates TLS.
func TestHeadersSetThePolicy(t *testing.T) {
	p := Policy{CSP: "default-src 'none'", CacheControl: "public, max-age=60", Robots: "noindex"}
	h := Headers(p)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	for _, viaTLS := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodGet, "/status", nil)
		if viaTLS {
			r.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusTeapot {
			t.Fatalf("status = %d; the handler did not answer", w.Code)
		}
		want := map[string]string{
			"Content-Security-Policy": p.CSP, "Cache-Control": p.CacheControl, "X-Robots-Tag": p.Robots,
			"Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY",
		}
		if viaTLS {
			want["Strict-Transport-Security"] = "max-age=31536000"
		}
		for k, v := range want {
			if got := w.Header().Get(k); got != v {
				t.Fatalf("TLS %v: %s = %q; want %q", viaTLS, k, got, v)
			}
		}
		if !viaTLS && w.Header().Get("Strict-Transport-Security") != "" {
			t.Fatal("HSTS on a plain listener")
		}
	}
}

// TestRecovererLogsARedactedPath: a panicking handler is a 500 that must
// not be cached, logged with the path as redact gives it.
func TestRecovererLogsARedactedPath(t *testing.T) {
	var logs strings.Builder
	log := slog.New(slog.NewTextHandler(&logs, nil))
	redact := func(p string) string { return strings.Replace(p, "secret-token", "[redacted]", 1) }
	h := Recoverer(log, "rollout", redact)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/r/secret-token", nil))
	if w.Code != http.StatusInternalServerError || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("answer = %d, Cache-Control %q", w.Code, w.Header().Get("Cache-Control"))
	}
	out := logs.String()
	if !strings.Contains(out, "rollout route panicked") || !strings.Contains(out, "path=/r/[redacted]") || strings.Contains(out, "secret-token") {
		t.Fatalf("log = %q", out)
	}

	// A handler that does not panic answers as it does.
	ok := Recoverer(log, "rollout", redact)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	w = httptest.NewRecorder()
	ok.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d", w.Code)
	}
}
