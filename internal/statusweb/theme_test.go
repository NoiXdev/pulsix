package statusweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

const testHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestThemedHeader (plan 5C-1 R4, R7): an accent makes the header a band
// with readable text, and the logo sits in it under the page's own
// address in either form, marked decorative beside the name's heading
// (fix round 1, concern 4).
func TestThemedHeader(t *testing.T) {
	w := newWorld("status.example.com")
	w.pages.page.AccentColor, w.pages.page.LogoHash = "#ffd400", testHash
	body := w.get("/status/acme").Body.String()
	for _, want := range []string{
		`<header class="top band">`, `.band{background:#ffd400;color:#000000}`,
		`<img class="logo" src="/status/acme/logo?v=0123456789abcdef" alt=""><h1>Acme &lt;Services&gt;</h1>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	host := w.get("http://acme.status.example.com/").Body.String()
	if !strings.Contains(host, `src="/logo?v=0123456789abcdef"`) {
		t.Error("the host form's logo is not at /logo")
	}
	if csp := w.get("/status/acme").Header().Get("Content-Security-Policy"); !strings.Contains(csp, "img-src 'self'") || strings.Contains(csp, "script") {
		t.Errorf("CSP = %q", csp)
	}
	plain := newWorld("").get("/status/acme").Body.String()
	if strings.Contains(plain, `class="top band"`) || strings.Contains(plain, "<img") {
		t.Error("a page without accent or logo has a band or an image")
	}
}

// TestLinkColourNeedsContrast (plan R7): links take the accent only in
// the colour scheme where it reads at 4.5:1 on the card.
func TestLinkColourNeedsContrast(t *testing.T) {
	for accent, want := range map[string]string{
		"#ffd400": ".band{background:#ffd400;color:#000000}.md a{color:var(--blue)}@media (prefers-color-scheme:dark){.md a{color:#ffd400}}",
		"#1a3d8f": ".band{background:#1a3d8f;color:#ffffff}.md a{color:#1a3d8f}@media (prefers-color-scheme:dark){.md a{color:var(--blue)}}",
	} {
		css, band := themeCSS(accent)
		if !band || string(css) != want {
			t.Errorf("%s: %q", accent, css)
		}
	}
	for _, bad := range []string{"", "#FFD400", "red;}body{display:none", "#12345"} {
		if css, band := themeCSS(bad); band || css != "" {
			t.Errorf("%q gave %q", bad, css)
		}
	}
}

// TestCardColoursMatchTheStylesheet: the cards the link rule judges are
// the stylesheet's.
func TestCardColoursMatchTheStylesheet(t *testing.T) {
	light, dark := palettes(t)
	if light["--card"] != lightCard || dark["--card"] != darkCard {
		t.Fatalf("cards %s/%s, stylesheet %s/%s", lightCard, darkCard, light["--card"], dark["--card"])
	}
}

// TestLabelsOverrideBadgesAndBanner (plan R8).
func TestLabelsOverrideBadgesAndBanner(t *testing.T) {
	w := newWorld("")
	w.pages.page.Labels = statuspages.Labels{
		EN: statuspages.LabelSet{Outage: "Major outage", Operational: "Up"},
		DE: statuspages.LabelSet{Operational: "Läuft"},
	}
	en := w.get("/status/acme", "Accept-Language", "en").Body.String()
	for _, want := range []string{`class="banner s-outage" role="status">Major outage</div>`, `s-outage">Major outage</span>`, `s-operational">Up</span>`} {
		if !strings.Contains(en, want) {
			t.Errorf("English page lacks %q", want)
		}
	}
	de := w.get("/status/acme", "Accept-Language", "de").Body.String()
	for _, want := range []string{`role="status">Ausfall</div>`, `s-operational">Läuft</span>`} {
		if !strings.Contains(de, want) {
			t.Errorf("German page lacks %q", want)
		}
	}
	w = newWorld("")
	w.pages.page.Overall = statuspages.StateOperational
	w.pages.page.Labels = statuspages.Labels{EN: statuspages.LabelSet{Banner: "We are fine"}}
	if body := w.get("/status/acme", "Accept-Language", "en").Body.String(); !strings.Contains(body, `role="status">We are fine</div>`) {
		t.Error("the banner override is not shown")
	}
	if body := w.get("/status/acme", "Accept-Language", "de").Body.String(); !strings.Contains(body, `role="status">Alle Systeme in Betrieb</div>`) {
		t.Error("the German banner lost its default")
	}
}

// TestIndexableDropsNoindex (plan R9): only an indexable page's own HTML
// goes without noindex.
func TestIndexableDropsNoindex(t *testing.T) {
	w := newWorld("")
	w.pages.logo = []byte("\x89PNG")
	w.pages.page.LogoHash = testHash
	if rec := w.get("/status/acme"); rec.Header().Get("X-Robots-Tag") == "" || !strings.Contains(rec.Body.String(), `name="robots"`) {
		t.Fatal("a page that is not indexable lost noindex")
	}
	w = newWorld("")
	w.pages.logo = []byte("\x89PNG")
	w.pages.page.LogoHash, w.pages.page.Indexable = testHash, true
	rec := w.get("/status/acme")
	if _, ok := rec.Header()["X-Robots-Tag"]; ok || strings.Contains(rec.Body.String(), `name="robots"`) {
		t.Fatalf("an indexable page keeps noindex: %v", rec.Header())
	}
	for _, path := range []string{"/status/nope", "/status/acme/summary.json", "/status/acme/logo"} {
		if got := w.get(path).Header().Get("X-Robots-Tag"); got != "noindex, nofollow" {
			t.Errorf("%s X-Robots-Tag = %q", path, got)
		}
	}
}

// TestSummary (plan R10): the feed's shape, words and headers.
func TestSummary(t *testing.T) {
	w := newWorld("status.example.com")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("CET", 3600))
	w.pages.page.Labels = statuspages.Labels{EN: statuspages.LabelSet{Outage: "Major outage"}}
	w.pages.page.Incidents = []statuspages.PublicIncident{{Title: "Shop down", Status: "identified", Impact: statuspages.ImpactOutage,
		Updates: []statuspages.PublicUpdate{{Status: "identified", Body: "secret body", At: at}, {Status: "investigating", Body: "x", At: at.Add(-time.Hour)}}}}
	w.pages.page.PastIncidents = []statuspages.PublicIncident{{Title: "Old one"}}
	w.pages.page.Maintenance = []statuspages.PublicMaintenance{{Title: "DB upgrade", Text: "long text", Start: at, End: at.Add(time.Hour)}}
	for _, target := range []string{"/status/acme/summary.json", "http://acme.status.example.com/summary.json"} {
		rec := w.get(target)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", target, rec.Code)
		}
		for k, want := range map[string]string{
			"Content-Type": "application/json; charset=utf-8", "Access-Control-Allow-Origin": "*",
			"Cache-Control": "public, max-age=30", "X-Content-Type-Options": "nosniff", "Set-Cookie": "",
		} {
			if got := rec.Header().Get(k); got != want {
				t.Errorf("%s %s = %q, want %q", target, k, got, want)
			}
		}
		want := `{"name":"Acme \u003cServices\u003e","state":"outage","components":[{"name":"API","state":"operational"},{"name":"Shop","state":"outage"}],` +
			`"incidents":[{"title":"Shop down","status":"identified","impact":"outage","updated_at":"2026-12-01T10:00:00+01:00"}],` +
			`"maintenance":[{"title":"DB upgrade","start":"2026-12-01T10:00:00+01:00","end":"2026-12-01T11:00:00+01:00"}]}`
		if got := rec.Body.String(); got != want {
			t.Errorf("%s\n got %s\nwant %s", target, got, want)
		}
	}
	empty := newWorld("")
	empty.pages.page = statuspages.PublicPage{Name: "Empty", Overall: statuspages.StateNoData}
	var s map[string]any
	if err := json.Unmarshal(empty.get("/status/acme/summary.json").Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"components", "incidents", "maintenance"} {
		if list, ok := s[k].([]any); !ok || len(list) != 0 {
			t.Errorf("%s = %v, want []", k, s[k])
		}
	}
}

// TestSummaryAndLogo404Identical (plan R6, R10): an unknown page, an
// unpublished one and a published one without a logo answer the one 404;
// the summary's 404 differs only by the CORS header it carries whatever
// the page.
func TestSummaryAndLogo404Identical(t *testing.T) {
	w := newWorld("")
	ref := w.get("/status/nope")
	same := func(name string, rec *httptest.ResponseRecorder, extra ...string) {
		t.Helper()
		if rec.Code != http.StatusNotFound || rec.Body.String() != ref.Body.String() {
			t.Errorf("%s: %d differs from the one 404", name, rec.Code)
		}
		if len(rec.Header()) != len(ref.Header())+len(extra) {
			t.Errorf("%s headers %v, want %v plus %v", name, rec.Header(), ref.Header(), extra)
		}
		for k := range ref.Header() {
			if rec.Header().Get(k) != ref.Header().Get(k) {
				t.Errorf("%s: header %s = %q, want %q", name, k, rec.Header().Get(k), ref.Header().Get(k))
			}
		}
	}
	same("unknown logo", w.get("/status/nope/logo"))
	same("logo of a page without one", w.get("/status/acme/logo"))
	same("unknown summary", w.get("/status/nope/summary.json"), "Access-Control-Allow-Origin")
	same("deeper", w.get("/status/acme/logo/x"))
	same("trailing slash", w.get("/status/acme/"))
	same("other file", w.get("/status/acme/favicon.ico"))
	// Served from the cache, too: a cached page's 404s keep the one 404's
	// max-age.
	w.now = w.now.Add(10 * time.Second)
	same("cached page without logo", w.get("/status/acme/logo"))
	// The logo removed after the page was read.
	w.pages.page.LogoHash = testHash
	w.now = w.now.Add(CacheTTL)
	same("logo removed meanwhile", w.get("/status/acme/logo"))
}

// TestLogoServedFromOneRead (plan R4, R5): the logo is a PNG with the
// page's cache headers, read once per cache fill however many ask, and
// the summary comes from the same page read.
func TestLogoServedFromOneRead(t *testing.T) {
	w := newWorld("status.example.com")
	w.pages.logo = []byte("\x89PNG\r\n\x1a\nfake")
	w.pages.page.LogoHash = testHash
	for range 3 {
		for _, target := range []string{"/status/acme/logo?v=0123456789abcdef", "http://acme.status.example.com/logo", "/status/acme/summary.json", "/status/acme"} {
			if rec := w.get(target); rec.Code != http.StatusOK {
				t.Fatalf("%s = %d", target, rec.Code)
			}
		}
	}
	rec := w.get("/status/acme/logo?v=stale")
	if rec.Body.String() != string(w.pages.logo) || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("Cache-Control") != "public, max-age=30" {
		t.Fatalf("logo answer %q %v", rec.Body.String(), rec.Header())
	}
	if rec.Header().Get("Vary") != "" {
		t.Errorf("logo Vary = %q", rec.Header().Get("Vary"))
	}
	if w.pages.reads != 1 || w.pages.logoReads != 1 {
		t.Fatalf("%d page reads, %d logo reads", w.pages.reads, w.pages.logoReads)
	}
	w.now = w.now.Add(CacheTTL)
	w.get("/status/acme/logo")
	if w.pages.reads != 2 || w.pages.logoReads != 2 {
		t.Fatalf("after the TTL: %d page reads, %d logo reads", w.pages.reads, w.pages.logoReads)
	}

	// The logo removed (or the page unpublished) after the page was read:
	// the miss is kept too, so it costs one read per fill, not one per
	// request (fix round 1, finding 4).
	w.now = w.now.Add(CacheTTL)
	w.pages.logo = nil
	ref := w.get("/status/nope")
	for range 5 {
		if rec := w.get("/status/acme/logo"); rec.Code != http.StatusNotFound || rec.Body.String() != ref.Body.String() {
			t.Fatalf("a missing logo = %d", rec.Code)
		}
	}
	if w.pages.logoReads != 3 {
		t.Fatalf("%d logo reads for a missing logo, want one more", w.pages.logoReads)
	}
}

// TestLabelsNameIncidentImpacts (fix round 1, finding 6, replaces part of
// plan R8): an incident's impact reads with the page's own word for that
// state, so badge, banner and incident agree.
func TestLabelsNameIncidentImpacts(t *testing.T) {
	w := newWorld("")
	w.pages.page.Labels = statuspages.Labels{EN: statuspages.LabelSet{Outage: "Major outage"}}
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	w.pages.page.Incidents = []statuspages.PublicIncident{{Title: "Shop down", Status: "identified", Impact: statuspages.ImpactOutage,
		Updates: []statuspages.PublicUpdate{{Status: "identified", Body: "x", At: at}}}}
	w.pages.page.PastIncidents = []statuspages.PublicIncident{{Title: "Slow", Status: "resolved", Impact: statuspages.ImpactDegraded, ResolvedAt: at,
		Updates: []statuspages.PublicUpdate{{Status: "resolved", Body: "y", At: at}}}}
	en := w.get("/status/acme", "Accept-Language", "en").Body.String()
	if !strings.Contains(en, `<span class="badge i-outage">Major outage</span>`) || !strings.Contains(en, `<span class="badge i-degraded">Degraded performance</span>`) {
		t.Fatal("the impacts do not follow the labels")
	}
	de := w.get("/status/acme", "Accept-Language", "de").Body.String()
	if !strings.Contains(de, `<span class="badge i-outage">Ausfall</span>`) {
		t.Fatal("the German impact lost its default")
	}
}
