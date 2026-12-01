package statusweb

import (
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestPageRendersIncidents (plan 5B R10-R14): open incidents sit between
// the banner and the components with status, impact, affected components
// and their updates rendered from Markdown; affected components carry the
// marker; past incidents follow the maintenance in a details element; a
// day's tooltip names its incidents; nothing runs script.
func TestPageRendersIncidents(t *testing.T) {
	w := newWorld("")
	berlin, _ := time.LoadLocation("Europe/Berlin")
	at := time.Date(2026, 12, 1, 14, 5, 0, 0, berlin)
	p := &w.pages.page
	p.Sections[0].Components[0].Incident = true
	p.Sections[0].Components[0].Days[statuspages.HistoryDays-1].Incidents = []string{"Mail <down>", "Slow"}
	p.Sections[0].Components[0].Days[statuspages.HistoryDays-1].MoreIncidents = 2
	p.Incidents = []statuspages.PublicIncident{{
		Title: "Mail <down>", Status: "identified", Impact: statuspages.ImpactOutage, Components: []string{"API", "Shop"}, EarlierUpdates: 3,
		Updates: []statuspages.PublicUpdate{
			{Status: "identified", Body: "Found it: **disk** full.\n- [details](https://example.com/x)\n- <script>alert(1)</script>", At: at},
			{Status: "investigating", Body: "Looking.", At: at.Add(-time.Hour)},
		},
	}}
	p.PastIncidents = []statuspages.PublicIncident{{
		Title: "Old one", Status: "resolved", Impact: statuspages.ImpactDegraded, ResolvedAt: at.AddDate(0, 0, -2),
		Updates: []statuspages.PublicUpdate{{Status: "resolved", Body: "Fixed.", At: at.AddDate(0, 0, -2)}},
	}}
	body := w.get("/status/acme", "Accept-Language", "en").Body.String()
	for _, want := range []string{
		"Incidents", "Mail &lt;down&gt;", "Outage", "Identified", "Affected: API, Shop",
		"<strong>disk</strong>", `<a href="https://example.com/x" rel="nofollow noopener noreferrer">details</a>`,
		"&lt;script&gt;alert(1)&lt;/script&gt;", "1 Dec 2026, 14:05 CET", `class="marker">Incident<`,
		"Incident: Mail &lt;down&gt;, Slow &#43;2 more", "3 earlier updates", "Past incidents", "<details", "Old one", "Resolved 29 Nov 2026, 14:05 CET", "Fixed.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks %q:\n%s", want, body)
		}
	}
	if strings.Count(body, "earlier update") != 1 {
		t.Fatal("an incident without earlier updates names some")
	}
	if strings.Contains(body, "<script") {
		t.Fatal("a script tag reached the page")
	}
	banner, open, comps, past := strings.Index(body, `class="banner`), strings.Index(body, "Mail &lt;down&gt;"), strings.Index(body, `class="comp"`), strings.Index(body, "Past incidents")
	if banner >= open || open >= comps || comps >= past {
		t.Fatalf("order banner %d, incidents %d, components %d, past %d", banner, open, comps, past)
	}
	if strings.Index(body, "Found it") > strings.Index(body, "Looking.") {
		t.Fatal("updates are not newest first")
	}
	de := w.get("/status/acme", "Accept-Language", "de").Body.String()
	for _, want := range []string{"Vorfälle", "Ursache gefunden", "Betroffen: API, Shop", "Vergangene Vorfälle", "Behoben 29. Nov. 2026, 14:05 CET", "Vorfall: Mail", "3 frühere Meldungen"} {
		if !strings.Contains(de, want) {
			t.Fatalf("German page lacks %q", want)
		}
	}
	if body := newWorld("").get("/status/acme").Body.String(); strings.Contains(body, "Past incidents") || strings.Contains(body, `class="marker"`) || strings.Contains(body, `class="card incident`) {
		t.Fatal("a page without incidents shows incident parts")
	}
}

// TestPageRenderedOncePerLanguage (5B fix round 2, N1b): a page, its
// Markdown included, is rendered once per language per cache fill;
// further visitors get the same bytes.
func TestPageRenderedOncePerLanguage(t *testing.T) {
	w := newWorld("")
	w.pages.page.Incidents = []statuspages.PublicIncident{{Title: "Down", Status: "identified", Impact: statuspages.ImpactOutage,
		Updates: []statuspages.PublicUpdate{{Status: "identified", Body: "**bold**", At: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}}}}
	first := w.get("/status/acme", "Accept-Language", "en").Body.String()
	for range 3 {
		if again := w.get("/status/acme", "Accept-Language", "en").Body.String(); again != first {
			t.Fatal("a cached page answered other bytes")
		}
	}
	w.get("/status/acme", "Accept-Language", "de")
	if n := w.h.renders.Load(); n != 2 {
		t.Fatalf("%d renders for two languages", n)
	}
	w.now = w.now.Add(CacheTTL + time.Second)
	w.get("/status/acme", "Accept-Language", "en")
	if n := w.h.renders.Load(); n != 3 {
		t.Fatalf("%d renders after the cache expired, want 3", n)
	}
}

// TestCacheKeepsAByteBudget (5B fix round 3, R2-2): the kept models and
// renders stay under the cache's byte budget, the oldest pages going
// first, and a render above the per-entry cap is served but not kept.
func TestCacheKeepsAByteBudget(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c := newPageCache(func() time.Time { return now })
	c.budget, c.renderMax = 1000, 400
	render := func(n int) func() (string, error) {
		return func() (string, error) { return strings.Repeat("x", n), nil }
	}
	for _, slug := range []string{"one", "two", "three"} {
		now = now.Add(time.Second)
		e := c.put(slug, statuspages.PublicPage{Name: slug})
		if _, err := c.rendered(e, "en", render(300)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.rendered(e, "de", render(100)); err != nil {
			t.Fatal(err)
		}
	}
	if c.bytes > c.budget {
		t.Fatalf("%d bytes kept, budget %d", c.bytes, c.budget)
	}
	if _, _, ok := c.get("one"); ok {
		t.Fatal("the oldest page outlived the budget")
	}
	if _, _, ok := c.get("three"); !ok {
		t.Fatal("the newest page was evicted")
	}

	e := c.put("big", statuspages.PublicPage{Name: "big"})
	before := c.bytes
	calls := 0
	big := func() (string, error) { calls++; return strings.Repeat("y", 500), nil }
	for range 2 {
		out, err := c.rendered(e, "en", big)
		if err != nil || len(out) != 500 {
			t.Fatalf("big render = %d bytes, %v", len(out), err)
		}
	}
	if calls != 2 || c.bytes != before {
		t.Fatalf("a render over the cap was kept: %d calls, %d bytes (was %d)", calls, c.bytes, before)
	}
}
