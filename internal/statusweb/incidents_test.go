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
