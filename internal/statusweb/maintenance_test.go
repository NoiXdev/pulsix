package statusweb

import (
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// TestMaintenanceSpan (plan 5A-3 R10): a span on one day writes the date
// once, one over midnight writes both dates, and the zone is named once,
// or after each time when a DST change lies between.
func TestMaintenanceSpan(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, berlin)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		lang, start, end, want string
	}{
		{"en", "2026-12-05 02:00", "2026-12-05 04:00", "5 Dec 2026, 02:00 – 04:00 CET"},
		{"de", "2026-12-05 02:00", "2026-12-05 04:00", "5. Dez. 2026, 02:00 – 04:00 CET"},
		{"en", "2026-12-05 22:00", "2026-12-06 02:30", "5 Dec 2026, 22:00 – 6 Dec 2026, 02:30 CET"},
		{"en", "2026-10-25 01:00", "2026-10-25 04:00", "25 Oct 2026, 01:00 CEST – 04:00 CET"},
	}
	for _, c := range cases {
		if got := catalogue[c.lang].span(at(c.start), at(c.end)); got != c.want {
			t.Errorf("%s %s–%s = %q, want %q", c.lang, c.start, c.end, got, c.want)
		}
	}
}

// TestPageRendersMaintenance (plan 5A-3 R10): the announced maintenance
// follows the components with its title, state, span and text; the text
// keeps its line breaks and is escaped; no list, no heading.
func TestPageRendersMaintenance(t *testing.T) {
	w := newWorld("")
	berlin, _ := time.LoadLocation("Europe/Berlin")
	start := time.Date(2026, 12, 5, 2, 0, 0, 0, berlin)
	w.pages.page.Maintenance = []statuspages.PublicMaintenance{
		{Title: "Network <work>", Text: "Line one\nLine <b>two</b>", Start: start.Add(-time.Hour), End: start, Active: true},
		{Title: "Database upgrade", Start: start, End: start.Add(2 * time.Hour)},
	}
	body := w.get("/status/acme", "Accept-Language", "en").Body.String()
	for _, want := range []string{
		"Scheduled maintenance", "Network &lt;work&gt;", "In progress", "Scheduled", "Database upgrade",
		"5 Dec 2026, 02:00 – 04:00 CET", "Line one\nLine &lt;b&gt;two&lt;/b&gt;",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("page lacks %q:\n%s", want, body)
		}
	}
	if strings.Index(body, "Shop") > strings.Index(body, "Scheduled maintenance") {
		t.Fatal("maintenance comes before the components")
	}
	if strings.Index(body, "Network") > strings.Index(body, "Database upgrade") {
		t.Fatal("announcements out of order")
	}
	de := w.get("/status/acme", "Accept-Language", "de").Body.String()
	for _, want := range []string{"Geplante Wartungen", "Läuft", "Geplant", "5. Dez. 2026, 02:00 – 04:00 CET"} {
		if !strings.Contains(de, want) {
			t.Fatalf("German page lacks %q", want)
		}
	}
	w2 := newWorld("")
	if body := w2.get("/status/acme").Body.String(); strings.Contains(body, "Scheduled maintenance") || strings.Contains(body, `class="maint`) {
		t.Fatal("a page without announcements shows the maintenance section")
	}
}
