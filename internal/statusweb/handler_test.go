package statusweb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// fakePages knows the published page "acme" and counts its reads.
type fakePages struct {
	mu    sync.Mutex
	reads int
	page  statuspages.PublicPage
	fail  error
	// logo is acme's logo; logoReads counts its reads.
	logo      []byte
	logoReads int
}

func (f *fakePages) PublicLogo(_ context.Context, slug string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logoReads++
	if slug != "acme" || f.logo == nil {
		return nil, statuspages.ErrNotFound
	}
	return f.logo, nil
}

func (f *fakePages) PublicPage(_ context.Context, slug string) (statuspages.PublicPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.fail != nil {
		return statuspages.PublicPage{}, f.fail
	}
	if slug != "acme" {
		return statuspages.PublicPage{}, statuspages.ErrNotFound
	}
	return f.page, nil
}

func days(colour statuspages.DayColour) []statuspages.Day {
	out := make([]statuspages.Day, statuspages.HistoryDays)
	start := time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)
	for i := range out {
		out[i] = statuspages.Day{Date: start.AddDate(0, 0, i), Colour: colour}
	}
	out[len(out)-1] = statuspages.Day{Date: start.AddDate(0, 0, len(out)-1), Colour: statuspages.DayOutage, OutageMinutes: 7, DegradedMinutes: 2}
	return out
}

func acme() *fakePages {
	return &fakePages{page: statuspages.PublicPage{
		Name: "Acme <Services>", Description: "What works", Language: "de", Overall: statuspages.StateOutage,
		Sections: []statuspages.PublicSection{
			{Components: []statuspages.PublicComponent{{Name: "API", State: statuspages.StateOperational, Days: days(statuspages.DayOperational), Uptime: 99.95, UptimeKnown: true}}},
			{Title: "Web", Components: []statuspages.PublicComponent{{Name: "Shop", Description: "The shop", State: statuspages.StateOutage, Days: days(statuspages.DayNoData)}}},
		},
	}}
}

type world struct {
	h     *Handler
	now   time.Time
	pages *fakePages
}

func newWorld(domain string, exclude ...string) *world {
	w := &world{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), pages: acme()}
	w.h = New(Deps{Pages: w.pages, Domain: domain, NotStatusHosts: exclude, Clock: func() time.Time { return w.now }})
	return w
}

func (w *world) get(target string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", target, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec
}

func TestPageRendersSectionsBarsAndUptime(t *testing.T) {
	w := newWorld("")
	rec := w.get("/status/acme", "Accept-Language", "en-GB,en;q=0.9")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<html lang="en">`, "Acme &lt;Services&gt;", "What works", `class="banner s-outage"`, ">Outage</div>",
		"<h2>Web</h2>", ">API<", ">Operational<", "The shop", "99.95 % uptime", "<span>—</span>", `aria-label="Shop: the last 90 days, no uptime yet"`,
		`title="1 Dec 2026 · Outage 7 min · Degraded 2 min"`, `title="3 Sep 2026 · No data"`,
		"90 days ago", "Today", "Powered by Pulsix", `name="viewport"`, "prefers-color-scheme:dark",
		`role="img" aria-label="API: the last 90 days, 99.95 % uptime"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if n := strings.Count(body, `<span class="d-`); n != 2*statuspages.HistoryDays {
		t.Errorf("%d bars, want %d", n, 2*statuspages.HistoryDays)
	}
	if strings.Contains(body, "<script") || strings.Contains(strings.ToLower(body), "version") {
		t.Error("the page carries a script or a version")
	}
	// The API component is unsectioned and comes before the heading.
	if strings.Index(body, ">API<") > strings.Index(body, "<h2>Web</h2>") {
		t.Error("unsectioned components come after the first section")
	}
}

// TestPageLanguage: Accept-Language picks en or de; neither named, the
// page's default.
func TestPageLanguage(t *testing.T) {
	w := newWorld("")
	for header, want := range map[string]string{"": "de", "fr-FR": "de", "en": "en", "de-AT": "de", "fr,en;q=0.5": "en"} {
		body := w.get("/status/acme", "Accept-Language", header).Body.String()
		if !strings.Contains(body, `<html lang="`+want+`">`) {
			t.Errorf("Accept-Language %q: want %s", header, want)
		}
	}
	body := w.get("/status/acme", "Accept-Language", "de").Body.String()
	for _, want := range []string{"99,95 % Verfügbarkeit", "1. Dez. 2026 · Ausfall 7 Min. · Eingeschränkt 2 Min.", ">In Betrieb<", "vor 90 Tagen", "Heute"} {
		if !strings.Contains(body, want) {
			t.Errorf("German page lacks %q", want)
		}
	}
}

// TestUnknownAndUnpublishedAreIdentical (plan R6): every answer that is
// not a page is the same status, headers and bytes, a fault included.
func TestUnknownAndUnpublishedAreIdentical(t *testing.T) {
	w := newWorld("status.example.com")
	ref := w.get("/status/unpublished-one")
	if ref.Code != http.StatusNotFound {
		t.Fatalf("status = %d", ref.Code)
	}
	same := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != ref.Code || rec.Body.String() != ref.Body.String() {
			t.Errorf("%s: %d %q differs from %d %q", name, rec.Code, rec.Body.String(), ref.Code, ref.Body.String())
		}
		if len(rec.Header()) != len(ref.Header()) {
			t.Errorf("%s headers %v, want %v", name, rec.Header(), ref.Header())
		}
		for k := range ref.Header() {
			if rec.Header().Get(k) != ref.Header().Get(k) {
				t.Errorf("%s: header %s = %q, want %q", name, k, rec.Header().Get(k), ref.Header().Get(k))
			}
		}
	}
	same("unknown", w.get("/status/nobody-here"))
	same("malformed", w.get("/status/NOT%20A%20SLUG"))
	same("nested", w.get("/status/acme/extra"))
	same("root", w.get("/"))
	same("other path", w.get("/api/v1/orgs"))
	same("unknown host", w.get("http://nobody.status.example.com/"))
	same("path on a page host", w.get("http://acme.status.example.com/status/acme"))
	w.pages.fail = errors.New("database down")
	same("a fault", w.get("/status/acme"))
	if strings.Contains(ref.Body.String(), "unpublished-one") {
		t.Fatal("the 404 echoes the slug")
	}
}

func TestHeaders(t *testing.T) {
	w := newWorld("")
	for _, target := range []string{"/status/acme", "/status/nope"} {
		h := w.get(target).Header()
		if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
			t.Errorf("%s CSP = %q", target, csp)
		}
		for k, want := range map[string]string{
			"Cache-Control": "public, max-age=30", "Vary": "Accept-Language", "X-Robots-Tag": "noindex, nofollow",
			"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer",
			"Strict-Transport-Security": "", "Set-Cookie": "",
		} {
			if got := h.Get(k); got != want {
				t.Errorf("%s %s = %q, want %q", target, k, got, want)
			}
		}
	}
	req := httptest.NewRequest("GET", "https://x.example/status/acme", nil)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("no HSTS over TLS")
	}
	head := httptest.NewRequest("HEAD", "/status/acme", nil)
	rec = httptest.NewRecorder()
	w.h.ServeHTTP(rec, head)
	if rec.Code != http.StatusOK {
		t.Errorf("HEAD = %d", rec.Code)
	}
	post := httptest.NewRequest("POST", "/status/acme", nil)
	rec = httptest.NewRecorder()
	w.h.ServeHTTP(rec, post)
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST = %d", rec.Code)
	}
}

// TestHostNameForm (plan R4): <slug>.<domain> serves the page at "/",
// port and case aside; deeper names and the excluded hosts are not pages.
func TestHostNameForm(t *testing.T) {
	w := newWorld("status.example.com", "https://pulsix.status.example.com", "rollout.status.example.com:8445")
	for _, host := range []string{"acme.status.example.com", "ACME.Status.Example.com:8446", "acme.status.example.com."} {
		if rec := w.get("http://" + host + "/"); rec.Code != http.StatusOK {
			t.Errorf("%s = %d", host, rec.Code)
		}
	}
	for host, want := range map[string]bool{
		"acme.status.example.com": true, "a.b.status.example.com": false, "status.example.com": false,
		"pulsix.status.example.com": false, "rollout.status.example.com": false, "acme.example.com": false,
		// Names that can never be a page's (fix round 1, finding 5): the
		// reserved words and labels no slug can be stay the manager's.
		"www.status.example.com": false, "api.status.example.com": false, "admin.status.example.com": false,
		"x.status.example.com": false, "under_score.status.example.com": false, "xn--abc.status.example.com": false,
	} {
		if got := w.h.StatusHost(context.Background(), host); got != want {
			t.Errorf("StatusHost(%q) = %v", host, got)
		}
	}
	// An excluded host is the web interface's: the path form works there.
	if rec := w.get("http://pulsix.status.example.com/status/acme"); rec.Code != http.StatusOK {
		t.Errorf("path form on the web interface's host = %d", rec.Code)
	}
	// On the main listener such a name reaches the web interface.
	if rec := w.get("http://api.status.example.com/status/acme"); rec.Code != http.StatusOK {
		t.Errorf("path form on a reserved name = %d", rec.Code)
	}
	if newWorld("").h.StatusHost(context.Background(), "acme.status.example.com") {
		t.Error("a host-name page without a status domain")
	}
}

func TestRateLimit(t *testing.T) {
	w := newWorld("")
	for range RateLimit {
		w.get("/status/acme")
	}
	rec := w.get("/status/acme")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("over the limit: %d, headers %v", rec.Code, rec.Header())
	}
	w.now = w.now.Add(LimitWindow)
	if rec := w.get("/status/acme"); rec.Code != http.StatusOK {
		t.Fatalf("after the window: %d", rec.Code)
	}
}

// TestCacheServesWithinTTL (plan R9): one read per page and 30 s; unknown
// slugs are read every time and never kept.
func TestCacheServesWithinTTL(t *testing.T) {
	w := newWorld("")
	w.get("/status/acme")
	w.get("/status/acme")
	if w.pages.reads != 1 {
		t.Fatalf("%d reads within the TTL", w.pages.reads)
	}
	w.now = w.now.Add(CacheTTL)
	w.get("/status/acme")
	if w.pages.reads != 2 {
		t.Fatalf("%d reads after the TTL", w.pages.reads)
	}
	w.get("/status/nope")
	w.get("/status/nope")
	if w.pages.reads != 4 || len(w.h.cache.pages) != 1 {
		t.Fatalf("unknown slugs: %d reads, %d kept", w.pages.reads, len(w.h.cache.pages))
	}
	for i := range cacheMax + 1 {
		w.h.cache.put(strings.Repeat("x", i+1), statuspages.PublicPage{})
	}
	if len(w.h.cache.pages) > cacheMax {
		t.Fatalf("the cache holds %d pages", len(w.h.cache.pages))
	}
}

// TestCachedPageMaxAgeIsWhatIsLeft (fix round 1, finding 4): a page
// served from the in-process cache tells browsers and proxies to keep
// it only for the rest of its 30 s, so nobody sees a page more than 30 s
// after the manager read it.
func TestCachedPageMaxAgeIsWhatIsLeft(t *testing.T) {
	w := newWorld("")
	if got := w.get("/status/acme").Header().Get("Cache-Control"); got != "public, max-age=30" {
		t.Fatalf("fresh read = %q", got)
	}
	w.now = w.now.Add(20*time.Second + 400*time.Millisecond)
	if got := w.get("/status/acme").Header().Get("Cache-Control"); got != "public, max-age=9" {
		t.Fatalf("20.4 s into the cache = %q", got)
	}
}
