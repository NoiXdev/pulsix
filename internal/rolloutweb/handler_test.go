package rolloutweb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/clientip"
	"github.com/noixdev/pulsix/internal/rollout"
)

// fakeService knows one good link token and one good code.
type fakeService struct {
	mu        sync.Mutex
	pairings  int
	exchanged bool
	fail      error
	// serverName is what the pairing answers name as the certificate name.
	serverName string
}

const goodToken = "good-token"

func (f *fakeService) Page(_ context.Context, token string) (rollout.Page, error) {
	if f.fail != nil {
		return rollout.Page{}, f.fail
	}
	if token != goodToken {
		return rollout.Page{}, rollout.ErrRefused
	}
	return rollout.Page{DisplayName: "Example <GmbH>"}, nil
}

func (f *fakeService) StartPairing(_ context.Context, token string) (rollout.Connect, error) {
	if token != goodToken {
		return rollout.Connect{}, rollout.ErrRefused
	}
	f.mu.Lock()
	f.pairings++
	f.mu.Unlock()
	return rollout.Connect{DisplayName: "Example <GmbH>", Code: "pxp1_code",
		AgentURL: rollout.AgentURL("https://r.example", "pxp1_code", "a.example:8444", "abcd")}, nil
}

func (f *fakeService) Preview(_ context.Context, code string) (rollout.PairingInfo, error) {
	if code != "pxp1_code" || f.exchanged {
		return rollout.PairingInfo{}, rollout.ErrRefused
	}
	return rollout.PairingInfo{DisplayName: "Example", ManagerHost: "r.example", AgentAddress: "a.example:8444",
		CAFingerprint: "abcd", ServerName: f.serverName, ProbingAllowed: true, ExpiresAt: time.Date(2026, 11, 30, 12, 10, 0, 0, time.UTC)}, nil
}

func (f *fakeService) Exchange(ctx context.Context, code string) (rollout.Exchanged, uuid.UUID, uuid.UUID, error) {
	p, err := f.Preview(ctx, code)
	if err != nil {
		return rollout.Exchanged{}, uuid.Nil, uuid.Nil, err
	}
	f.exchanged = true
	return rollout.Exchanged{PairingInfo: p, EnrollmentToken: "pxa1.x.y.z", TokenExpiresAt: p.ExpiresAt.Add(5 * time.Minute)},
		uuid.MustParse("00000000-0000-4000-8000-000000000001"), uuid.MustParse("00000000-0000-4000-8000-000000000002"), nil
}

type auditRec struct{ calls int }

func (a *auditRec) RecordPairing(context.Context, uuid.UUID, uuid.UUID, netip.Addr) { a.calls++ }

func newHandler(svc Service, audit Auditor) http.Handler {
	return New(Deps{Service: svc, Audit: audit})
}

// signedInstallers stands in for plan 4's signed package: one macOS
// package for Apple silicon and Intel.
type signedInstallers struct{}

func (signedInstallers) Installer(goos, arch string) (Installer, bool) {
	if goos == "darwin" && arch == "universal" {
		return Installer{Name: "pulsix-agent-darwin-universal.pkg", Open: func() (fs.File, error) { return fstest.MapFS{"p": {Data: []byte("PKG")}}.Open("p") }}, true
	}
	return Installer{}, false
}

func do(t *testing.T, h http.Handler, method, path, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRolloutPageShowsTheDisplayNameAndSteps(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	rec := do(t, h, "GET", "/rollout/l/"+goodToken, "", "User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Connect this device to Example &lt;GmbH&gt;") ||
		!strings.Contains(body, "The installer for Windows is not available yet") || !strings.Contains(body, `action="/rollout/l/`+goodToken+`/connect"`) {
		t.Fatalf("page %d:\n%s", rec.Code, body)
	}
	for _, header := range []string{"Content-Security-Policy", "Referrer-Policy", "Cache-Control"} {
		if rec.Header().Get(header) == "" {
			t.Errorf("missing %s", header)
		}
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("referrer policy %q", rec.Header().Get("Referrer-Policy"))
	}
	de := do(t, h, "GET", "/rollout/l/"+goodToken, "", "Accept-Language", "de-DE,de;q=0.9,en;q=0.8")
	if !strings.Contains(de.Body.String(), "Dieses Gerät mit Example &lt;GmbH&gt; verbinden") || !strings.Contains(de.Body.String(), `lang="de"`) {
		t.Fatalf("german page:\n%s", de.Body.String())
	}
}

func TestRolloutPageGetMintsNothing(t *testing.T) {
	svc := &fakeService{}
	h := newHandler(svc, nil)
	do(t, h, "GET", "/rollout/l/"+goodToken, "")
	if svc.pairings != 0 {
		t.Fatalf("a GET minted %d pairing codes", svc.pairings)
	}
	rec := do(t, h, "POST", "/rollout/l/"+goodToken+"/connect", "")
	body := rec.Body.String()
	if rec.Code != 200 || svc.pairings != 1 || !strings.Contains(body, `href="pulsix-agent://enroll?`) ||
		!strings.Contains(body, "code=pxp1_code") || !strings.Contains(body, `src="/rollout/assets/rollout.js"`) {
		t.Fatalf("connect %d:\n%s", rec.Code, body)
	}
}

func TestRolloutPageInvalidLinksLookTheSame(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	ref := do(t, h, "GET", "/rollout/l/unknown", "")
	if ref.Code != http.StatusNotFound || !strings.Contains(ref.Body.String(), "This link is not valid") {
		t.Fatalf("invalid page %d:\n%s", ref.Code, ref.Body.String())
	}
	for _, rec := range []*httptest.ResponseRecorder{
		do(t, h, "POST", "/rollout/l/unknown/connect", ""),
		do(t, newHandler(&fakeService{fail: errors.New("database down")}, nil), "GET", "/rollout/l/"+goodToken, ""),
	} {
		if rec.Code != ref.Code || rec.Body.String() != ref.Body.String() {
			t.Fatalf("answer differs: %d\n%s", rec.Code, rec.Body.String())
		}
	}
}

func TestPairingCalls(t *testing.T) {
	audit := &auditRec{}
	h := newHandler(&fakeService{}, audit)
	rec := do(t, h, "POST", "/rollout/v1/pairing/preview", `{"code":"pxp1_code"}`)
	var info map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || rec.Code != 200 {
		t.Fatalf("preview %d %s", rec.Code, rec.Body.String())
	}
	if info["display_name"] != "Example" || info["probing_allowed"] != true || info["agent_address"] != "a.example:8444" ||
		info["ca_fingerprint"] != "abcd" || info["manager_host"] != "r.example" || info["enrollment_token"] != nil {
		t.Fatalf("preview = %v", info)
	}
	rec = do(t, h, "POST", "/rollout/v1/pairing/exchange", `{"code":"pxp1_code"}`)
	var ex map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &ex); err != nil || rec.Code != 200 || ex["enrollment_token"] != "pxa1.x.y.z" || ex["token_expires_at"] == nil {
		t.Fatalf("exchange %d %s", rec.Code, rec.Body.String())
	}
	if audit.calls != 1 {
		t.Fatalf("audited %d exchanges", audit.calls)
	}
	if _, ok := info["server_name"]; ok {
		t.Fatalf("preview names a server without one: %v", info)
	}
}

// TestPairingCallsNameTheServer: the certificate name rides along when the
// manager has one apart from the agent address (plan 3.137c R10).
func TestPairingCallsNameTheServer(t *testing.T) {
	h := newHandler(&fakeService{serverName: "grpc.internal.example"}, nil)
	for _, path := range []string{"/rollout/v1/pairing/preview", "/rollout/v1/pairing/exchange"} {
		rec := do(t, h, "POST", path, `{"code":"pxp1_code"}`)
		var info map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || info["server_name"] != "grpc.internal.example" {
			t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestPairingRefusalsLookTheSame(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	for _, path := range []string{"/rollout/v1/pairing/preview", "/rollout/v1/pairing/exchange"} {
		for _, body := range []string{`{"code":"nope"}`, `{"code":""}`, `{}`} {
			rec := do(t, h, "POST", path, body)
			if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != `{"error":"pairing_refused"}` {
				t.Fatalf("%s %s = %d %s", path, body, rec.Code, rec.Body.String())
			}
		}
		if rec := do(t, h, "POST", path, `not json`); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad json = %d", rec.Code)
		}
	}
}

func TestRolloutHandlerServesOnlyRollout(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	for _, path := range []string{"/", "/login", "/api/v1/orgs", "/install.sh", "/agents/bin/linux/amd64", "/healthz",
		"/rollout/download/linux/amd64", "/rollout/download/darwin/riscv", "/rollout/download/windows/amd64", "/rollout/"} {
		if rec := do(t, h, "GET", path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, rec.Code)
		}
	}
	if rec := do(t, h, "GET", "/rollout/v1/pairing/preview", ""); rec.Code != http.StatusNotFound {
		t.Errorf("GET on a pairing call = %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/rollout/download/darwin/universal", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("download without a signed installer = %d", rec.Code)
	}
	if rec := do(t, h, "GET", "/rollout/assets/rollout.js", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "clipboard") {
		t.Fatalf("script = %d", rec.Code)
	}
}

func TestRolloutRateLimits(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	for i := range StrictLimit {
		if rec := do(t, h, "POST", "/rollout/v1/pairing/preview", `{"code":"x"}`); rec.Code == http.StatusTooManyRequests {
			t.Fatalf("refused after %d calls", i)
		}
	}
	rec := do(t, h, "POST", "/rollout/v1/pairing/preview", `{"code":"x"}`)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "rate_limited") {
		t.Fatalf("11th call = %d %s", rec.Code, rec.Body.String())
	}
	for range PageLimit {
		do(t, h, "GET", "/rollout/l/x", "")
	}
	if rec := do(t, h, "GET", "/rollout/l/x", ""); rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "Too many requests") {
		t.Fatalf("page past the limit = %d", rec.Code)
	}
}

func TestCrossOriginFormPostRefused(t *testing.T) {
	svc := &fakeService{}
	h := newHandler(svc, nil)
	rec := do(t, h, "POST", "/rollout/l/"+goodToken+"/connect", "", "Sec-Fetch-Site", "cross-site")
	if rec.Code != http.StatusForbidden || svc.pairings != 0 {
		t.Fatalf("cross-site post = %d, pairings %d", rec.Code, svc.pairings)
	}
}

func TestPickLang(t *testing.T) {
	for header, want := range map[string]lang{
		"":                          langEN,
		"de":                        langDE,
		"de-AT,de;q=0.9":            langDE,
		"en-US,en;q=0.9,de;q=0.8":   langEN,
		"fr-FR,de;q=0.5,en;q=0.4":   langDE,
		"fr":                        langEN,
		"de;q=0,en":                 langEN,
		"de;q=bogus,en;q=0.1":       langEN,
		"EN-gb;q=0.3, De-ch;q=0.31": langDE,
	} {
		if got := pickLang(header); got != want {
			t.Errorf("pickLang(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestSystemOf(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5)": "macos",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)":    "windows",
		"Mozilla/5.0 (X11; Linux x86_64)":              "other",
	} {
		if got := systemOf(ua); got != want {
			t.Errorf("systemOf(%q) = %q, want %q", ua, got, want)
		}
	}
}

// TestRolloutPageOffersNoUnsignedDownload: without a signed installer the
// page offers no download at all, Mac reads "not available yet" like
// Windows, and the download route is 404 (fix round 1, finding 2: the
// spec's anti-goal).
func TestRolloutPageOffersNoUnsignedDownload(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	body := do(t, h, "GET", "/rollout/l/"+goodToken, "", "User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5)").Body.String()
	if strings.Contains(body, "/rollout/download/") || strings.Contains(body, "Download") || !strings.Contains(body, "The installer for Mac is not available yet") {
		t.Fatalf("page:\n%s", body)
	}
	for _, path := range []string{"/rollout/download/darwin/universal", "/rollout/download/darwin/arm64", "/rollout/download/windows/amd64"} {
		if rec := do(t, h, "GET", path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
}

// TestRolloutPageOffersASignedInstaller: once plan 4 wires a signed package
// the page offers it and the route serves it, and nothing else.
func TestRolloutPageOffersASignedInstaller(t *testing.T) {
	h := New(Deps{Service: &fakeService{}, Installers: signedInstallers{}})
	body := do(t, h, "GET", "/rollout/l/"+goodToken, "", "User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5)").Body.String()
	if !strings.Contains(body, `href="/rollout/download/darwin/universal"`) || !strings.Contains(body, "Download for Mac") ||
		strings.Contains(body, "The installer for Mac is not available yet") || !strings.Contains(body, "The installer for Windows is not available yet") {
		t.Fatalf("page:\n%s", body)
	}
	rec := do(t, h, "GET", "/rollout/download/darwin/universal", "")
	if rec.Code != 200 || rec.Body.String() != "PKG" || !strings.Contains(rec.Header().Get("Content-Disposition"), "pulsix-agent-darwin-universal.pkg") {
		t.Fatalf("download = %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Disposition"))
	}
	for _, path := range []string{"/rollout/download/darwin/arm64", "/rollout/download/darwin/amd64", "/rollout/download/windows/amd64"} {
		if rec := do(t, h, "GET", path, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d", path, rec.Code)
		}
	}
}

// TestHSTSOnlyOverTLS: the listener that terminates TLS pins it; plain
// HTTP (a proxy in front, or loopback development) gets no HSTS header
// (fix round 1, finding 8).
func TestHSTSOnlyOverTLS(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	if got := do(t, h, "GET", "/rollout/l/x", "").Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("plain HTTP HSTS = %q", got)
	}
	req := httptest.NewRequest("GET", "https://r.example/rollout/l/x", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Strict-Transport-Security"); !strings.HasPrefix(got, "max-age=31536000") {
		t.Fatalf("TLS HSTS = %q", got)
	}
}

// TestRolloutLimiterHonoursOnlyTrustedProxies: a spoofed X-Forwarded-For
// from an untrusted peer buys no fresh budget; a trusted proxy's names
// each client (fix round 1, finding 9).
func TestRolloutLimiterHonoursOnlyTrustedProxies(t *testing.T) {
	h := New(Deps{Service: &fakeService{}, ClientIP: clientip.New([]netip.Prefix{netip.MustParsePrefix("10.0.0.1/32")})})
	post := func(peer, xff string) int {
		req := httptest.NewRequest("POST", "/rollout/v1/pairing/preview", strings.NewReader(`{"code":"x"}`))
		req.RemoteAddr = peer + ":4711"
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := range StrictLimit {
		post("192.0.2.9", "198.51.100."+strconv.Itoa(i))
	}
	if code := post("192.0.2.9", "198.51.100.200"); code != http.StatusTooManyRequests {
		t.Fatalf("an untrusted peer's spoofed address bought a fresh budget: %d", code)
	}
	for range StrictLimit {
		post("10.0.0.1", "198.51.100.1")
	}
	if code := post("10.0.0.1", "198.51.100.1"); code != http.StatusTooManyRequests {
		t.Fatalf("the client behind the proxy is not limited: %d", code)
	}
	if code := post("10.0.0.1", "198.51.100.2"); code == http.StatusTooManyRequests {
		t.Fatalf("another client behind the trusted proxy shares the budget: %d", code)
	}
}

// panicService panics on every page read.
type panicService struct{ *fakeService }

func (*panicService) Page(context.Context, string) (rollout.Page, error) { panic("boom") }

// TestPanicLogCarriesNoLinkToken: a panicking route logs its path
// redacted, never the link token (fix round 2, finding A).
func TestPanicLogCarriesNoLinkToken(t *testing.T) {
	var buf bytes.Buffer
	h := New(Deps{Service: &panicService{&fakeService{}}, Log: slog.New(slog.NewTextHandler(&buf, nil))})
	rec := do(t, h, "GET", "/rollout/l/SECRET", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if out := buf.String(); strings.Contains(out, "SECRET") || !strings.Contains(out, "/rollout/l/[redacted]") {
		t.Fatalf("log = %q", out)
	}
}

// TestConnectPageDescribesTheFlow: the confirmation happens on a page the
// agent opens in the browser, and the fallback goes through the Pulsix
// Agent app, which opens that page for the person at the device (review
// findings 1 and 8). The rollout page cannot know the agent's port, so it
// links none.
func TestConnectPageDescribesTheFlow(t *testing.T) {
	h := newHandler(&fakeService{}, nil)
	for lang, want := range map[string][]string{
		"en": {"confirm on the page that opens", "Pulsix Agent app"},
		"de": {"bestätige dann auf der Seite, die sich öffnet", "App „Pulsix Agent“"},
	} {
		body := do(t, h, "POST", "/rollout/l/"+goodToken+"/connect", "", "Accept-Language", lang).Body.String()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Fatalf("%s connect page lacks %q:\n%s", lang, w, body)
			}
		}
		if strings.Contains(body, "127.0.0.1") || strings.Contains(body, "window") || strings.Contains(body, "Fenster") {
			t.Fatalf("%s connect page:\n%s", lang, body)
		}
	}
}
