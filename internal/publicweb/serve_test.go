package publicweb

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestServeServesAndDrains: a public listener serves its handler and
// closes its channel once ctx ends; a certificate that cannot be read
// fails the start (moved from cmd/manager's rollout listener test).
func TestServeServesAndDrains(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "public") })
	done, addr, err := Serve(ctx, Listener{Name: "test", Addr: "127.0.0.1:0", ShutdownTimeout: time.Second}, h)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + addr.String() + "/status/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "public" {
		t.Fatalf("body = %q", body)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the listener did not stop")
	}
	if _, _, err := Serve(context.Background(), Listener{Addr: "127.0.0.1:0", CertFile: "/nonexistent/c", KeyFile: "/nonexistent/k"}, h); err == nil {
		t.Fatal("started without its certificate")
	}
}

// TestServeTerminatesTLS: with a pair the listener speaks TLS with it.
func TestServeTerminatesTLS(t *testing.T) {
	certFile, keyFile := writePair(t, t.TempDir(), "status.example", time.Now())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			_, _ = io.WriteString(w, "tls")
		}
	})
	_, addr, err := Serve(ctx, Listener{Name: "tls", Addr: "127.0.0.1:0", CertFile: certFile, KeyFile: keyFile, ShutdownTimeout: time.Second}, h)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} //nolint:gosec // self-signed test pair
	resp, err := client.Get("https://" + addr.String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, _ := io.ReadAll(resp.Body); string(body) != "tls" || resp.TLS == nil || resp.TLS.PeerCertificates[0].Subject.CommonName != "status.example" {
		t.Fatalf("body %q, tls %v", body, resp.TLS)
	}
}

func TestHeadersHSTSOnlyOverTLS(t *testing.T) {
	h := Headers(Policy{CSP: "default-src 'none'", CacheControl: "no-store", Robots: "noindex"})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "http://x.example/", nil))
	if rec.Header().Get("Strict-Transport-Security") != "" || rec.Header().Get("Content-Security-Policy") != "default-src 'none'" ||
		rec.Header().Get("X-Robots-Tag") != "noindex" || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("plain headers = %v", rec.Header())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "https://x.example/", nil))
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("no HSTS over TLS")
	}
}

func TestPickLang(t *testing.T) {
	for _, c := range []struct{ header, fallback, want string }{
		{"", "en", "en"},
		{"", "de", "de"},
		{"fr", "de", "de"},
		{"de-AT,de;q=0.9", "en", "de"},
		{"en-US,en;q=0.9,de;q=0.8", "de", "en"},
		{"fr-FR,de;q=0.5,en;q=0.4", "en", "de"},
		{"de;q=0,en", "de", "en"},
		{"de;q=0", "en", "en"},
		{"de;q=bogus,en;q=0.1", "de", "en"},
		{"EN-gb;q=0.3, De-ch;q=0.31", "en", "de"},
	} {
		if got := PickLang(c.header, c.fallback, "en", "de"); got != c.want {
			t.Errorf("PickLang(%q, %q) = %q, want %q", c.header, c.fallback, got, c.want)
		}
	}
}
