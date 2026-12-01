package statuspages_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

func (w *world) publish(t *testing.T, p statuspages.Page, published bool) {
	t.Helper()
	if _, _, err := w.svc.UpdatePage(w.ctx, w.org, p.ID, statuspages.PageInput{
		Name: p.Name, Slug: p.Slug, Description: "All our services", Language: "de", Timezone: "Europe/Berlin", Published: published,
	}); err != nil {
		t.Fatal(err)
	}
}

func (w *world) day(t *testing.T, component uuid.UUID, day time.Time, ok, crit int) {
	t.Helper()
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO status_component_days (org_id, component_id, day, ok_seconds, crit_seconds, last_at)
		VALUES ($1, $2, $3::date, $4, $5, now())`, w.org, component, day.Format(time.DateOnly), ok, crit); err != nil {
		t.Fatal(err)
	}
}

// TestSQLPublicPage: a published page is found by its slug from any
// context, its unsectioned components come first, a section without
// components is left out, and the days and uptime come from the history
// table in the page's time zone. Unknown, malformed and unpublished slugs
// are all not found.
func TestSQLPublicPage(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "public")
	p := w.page(t, "public-status")
	web := w.host(t, "web-1", "server")
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_host_states (org_id, host_id, state, since, evaluated_at) VALUES ($1, $2, 'warn', now(), now())`, w.org, web); err != nil {
		t.Fatal(err)
	}
	sec, err := w.svc.CreateSection(w.ctx, w.org, p.ID, "Web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.CreateSection(w.ctx, w.org, p.ID, "Empty"); err != nil {
		t.Fatal(err)
	}
	site := w.component(t, p.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: web}, &sec.ID)
	api := w.component(t, p.ID, "API", statuspages.Target{Kind: statuspages.TargetHost, HostID: web}, nil)
	for _, slug := range []string{"public-status", "nope-status", "NOT A SLUG", ""} {
		if _, err := w.svc.PublicPage(bg, slug); !errors.Is(err, statuspages.ErrNotFound) {
			t.Fatalf("%q before publishing = %v, want not found", slug, err)
		}
	}
	w.publish(t, p, true)
	berlin, _ := time.LoadLocation("Europe/Berlin")
	yesterday := time.Now().In(berlin).AddDate(0, 0, -1)
	w.day(t, site.ID, yesterday, 86000, 400)
	w.day(t, site.ID, time.Now().In(berlin).AddDate(0, 0, -200), 0, 86400) // outside the 90 days
	pp, err := w.svc.PublicPage(bg, "public-status")
	if err != nil {
		t.Fatal(err)
	}
	if pp.Name != p.Name || pp.Description != "All our services" || pp.Language != "de" || pp.Overall != statuspages.StateDegraded {
		t.Fatalf("page = %+v", pp)
	}
	if len(pp.Sections) != 2 || pp.Sections[0].Title != "" || pp.Sections[1].Title != "Web" {
		t.Fatalf("sections = %+v", pp.Sections)
	}
	a, s := pp.Sections[0].Components[0], pp.Sections[1].Components[0]
	if a.Name != api.DisplayName || s.Name != site.DisplayName || a.State != statuspages.StateDegraded {
		t.Fatalf("components = %+v / %+v", a, s)
	}
	if a.UptimeKnown || len(a.Days) != statuspages.HistoryDays {
		t.Fatalf("a component without history = %+v", a)
	}
	y := s.Days[statuspages.HistoryDays-2]
	if y.Date.Format(time.DateOnly) != yesterday.Format(time.DateOnly) || y.Colour != statuspages.DayOutage || y.OutageMinutes != 7 {
		t.Fatalf("yesterday = %+v", y)
	}
	if !s.UptimeKnown || s.Uptime != 99.53 {
		t.Fatalf("uptime = %v %v (the day outside the 90 must not count)", s.Uptime, s.UptimeKnown)
	}
	w.publish(t, p, false)
	if _, err := w.svc.PublicPage(bg, "public-status"); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("unpublished = %v", err)
	}
}

// TestSQLRollupTwoManagers: two managers taking turns count every second
// once, from the component's creation on, and a gap is capped.
func TestSQLRollupTwoManagers(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "rollup")
	p := w.page(t, "rollup-status")
	web := w.host(t, "web-1", "server")
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_host_states (org_id, host_id, state, since, evaluated_at) VALUES ($1, $2, 'ok', now(), now())`, w.org, web); err != nil {
		t.Fatal(err)
	}
	c := w.component(t, p.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: web}, nil)
	t0 := c.CreatedAt.Truncate(time.Second).Add(time.Minute)
	clockA, clockB := t0, t0
	a := statuspages.NewRollup(w.store, w.svc.Evaluator(), nil, func() time.Time { return clockA }, nil)
	b := statuspages.NewRollup(w.store, w.svc.Evaluator(), nil, func() time.Time { return clockB }, nil)
	round := func(r *statuspages.Rollup) {
		t.Helper()
		if res, err := r.Round(bg); err != nil || res.Errors != 0 {
			t.Fatalf("round = %+v, %v", res, err)
		}
	}
	round(a)
	clockB = t0.Add(20 * time.Second)
	round(b)
	clockA = t0.Add(time.Minute)
	round(a)
	round(a) // nothing elapsed
	total := func() int {
		t.Helper()
		days, err := w.store.ComponentDays(w.ctx, w.org, []uuid.UUID{c.ID}, t0.AddDate(0, 0, -1))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, d := range days[c.ID] {
			n += d.OK + d.Warn + d.Crit + d.NoData + d.Maintenance
		}
		return n
	}
	if got := total(); got != 120 {
		t.Fatalf("counted %d s over the first 120 s", got)
	}
	clockB = t0.Add(time.Hour)
	round(b)
	if got := total(); got != 240 {
		t.Fatalf("after an hour's gap counted %d s, want 120 + 120", got)
	}
	// Production reads the database's clock (fix round 1, finding 7).
	if dbNow, err := w.store.Now(bg); err != nil || time.Since(dbNow).Abs() > time.Minute {
		t.Fatalf("database clock = %v, %v", dbNow, err)
	}
	if res, err := statuspages.NewRollup(w.store, w.svc.Evaluator(), nil, nil, nil).Round(bg); err != nil || res.Errors != 0 {
		t.Fatalf("a round on the database clock = %+v, %v", res, err)
	}
	// A component deleted while a round wrote is skipped, not an error.
	if err := w.store.AddSeconds(w.ctx, w.org, []statuspages.DayAdd{{ComponentID: uuid.New(), Day: t0, Seconds: statuspages.DaySeconds{OK: 1}, LastAt: t0}}); err != nil {
		t.Fatalf("a vanished component: %v", err)
	}
}

// TestSQLRollupPrunes: a round deletes days past the 90 shown (plus one
// of slack), across organizations, and keeps the rest.
func TestSQLRollupPrunes(t *testing.T) {
	d := testdb.Open(t)
	w := newWorld(t, d, "prune")
	other := newWorld(t, d, "prune-other")
	p, op := w.page(t, "prune-status"), other.page(t, "prune-other")
	c := w.component(t, p.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: w.host(t, "web", "server")}, nil)
	oc := other.component(t, op.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: other.host(t, "web", "server")}, nil)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	w.day(t, c.ID, now.AddDate(0, 0, -92), 1, 0)
	w.day(t, c.ID, now.AddDate(0, 0, -91), 1, 0)
	other.day(t, oc.ID, now.AddDate(0, 0, -100), 1, 0)
	w.day(t, c.ID, now.AddDate(0, 0, -10), 1, 0)
	r := statuspages.NewRollup(w.store, w.svc.Evaluator(), nil, func() time.Time { return now }, nil)
	res, err := r.Round(bg)
	if err != nil || res.Pruned != 2 {
		t.Fatalf("round = %+v, %v; want 2 pruned", res, err)
	}
	var left int
	if err := d.Pool().QueryRow(bg, `SELECT count(*) FROM status_component_days WHERE day < $1::date`, now.AddDate(0, 0, -11).Format(time.DateOnly)).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Fatalf("%d old days left, want the one 91 days back", left)
	}
}

// TestSQLRollupSkipsAStepAnotherManagerWrote (fix round 1, finding 2):
// two managers that measured a step from the same stored instant (one
// lost its lock mid-round) write it once; the later write finds the
// component counted past its start and adds nothing, in either order.
func TestSQLRollupSkipsAStepAnotherManagerWrote(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "guard")
	p := w.page(t, "guard-status")
	c := w.component(t, p.ID, "Site", statuspages.Target{Kind: statuspages.TargetHost, HostID: w.host(t, "web", "server")}, nil)
	t0 := c.CreatedAt.Truncate(time.Second).Add(time.Minute)
	add := func(prev, last time.Time, secs int) {
		t.Helper()
		if err := w.store.AddSeconds(w.ctx, w.org, []statuspages.DayAdd{{
			ComponentID: c.ID, Day: t0, PrevAt: prev, LastAt: last, Seconds: statuspages.DaySeconds{OK: secs},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	total := func() int {
		t.Helper()
		days, err := w.store.ComponentDays(w.ctx, w.org, []uuid.UUID{c.ID}, t0.AddDate(0, 0, -1))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, d := range days[c.ID] {
			n += d.OK
		}
		return n
	}
	add(t0, t0.Add(60*time.Second), 60)                     // manager A
	add(t0, t0.Add(70*time.Second), 70)                     // manager B, measured from the same instant
	add(t0.Add(60*time.Second), t0.Add(90*time.Second), 30) // the next step, from where A left off
	if got := total(); got != 90 {
		t.Fatalf("counted %d s, want 60 + 30", got)
	}
}

// announcer is a fixed Announcements port that records what it was asked.
type announcer struct {
	list       []statuspages.PublicMaintenance
	err        error
	org, page  uuid.UUID
	calledWith int
}

func (a *announcer) Announcements(_ context.Context, org, page uuid.UUID) ([]statuspages.PublicMaintenance, error) {
	a.org, a.page = org, page
	a.calledWith++
	return a.list, a.err
}

// TestPublicPageMaintenance (plan 5A-3 R9): the page carries the
// announcements of its own page and organization, in order, with start
// and end in the page's time zone; a failing port fails the page rather
// than hiding announced work; without a port there are none.
func TestPublicPageMaintenance(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "public-maint")
	p := w.page(t, "maint-status")
	w.publish(t, p, true) // Europe/Berlin
	start := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	a := &announcer{list: []statuspages.PublicMaintenance{
		{Title: "Running", Text: "a\nb", Start: start.Add(-time.Hour), End: start, Active: true},
		{Title: "Weekly", Start: start, End: start.Add(2 * time.Hour)},
	}}
	svc := statuspages.NewService(w.store, statuspages.NewEvaluator(w.store, w.groups, noMaintenance{}), statuspages.Addresses{}, statuspages.WithAnnouncements(a))
	pp, err := svc.PublicPage(bg, "maint-status")
	if err != nil {
		t.Fatal(err)
	}
	if a.org != w.org || a.page != p.ID {
		t.Fatalf("asked for org %s page %s", a.org, a.page)
	}
	if len(pp.Maintenance) != 2 || pp.Maintenance[0].Title != "Running" || !pp.Maintenance[0].Active || pp.Maintenance[0].Text != "a\nb" || pp.Maintenance[1].Title != "Weekly" {
		t.Fatalf("maintenance = %+v", pp.Maintenance)
	}
	if got := pp.Maintenance[1].Start; got.Location().String() != "Europe/Berlin" || got.Hour() != 2 || !got.Equal(start) {
		t.Fatalf("start = %v, want 02:00 in Berlin", got)
	}
	a.err = errors.New("db down")
	if _, err := svc.PublicPage(bg, "maint-status"); err == nil || errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("a failing port = %v, want a fault", err)
	}
	if pp, err := w.svc.PublicPage(bg, "maint-status"); err != nil || len(pp.Maintenance) != 0 {
		t.Fatalf("without a port = %+v, %v", pp.Maintenance, err)
	}
}

// TestPublicPageOffersSubscriptions (plan 5C-3 R8): the public page offers
// the form, with its privacy link, only while the page's switch is on and
// the installation can send mail.
func TestPublicPageOffersSubscriptions(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "public-subs")
	p := w.page(t, "public-subs")
	w.publish(t, p, true)
	canMail := true
	svc := statuspages.NewService(w.store, statuspages.NewEvaluator(w.store, w.groups, noMaintenance{}),
		statuspages.Addresses{BaseURL: "https://pulsix.example"}, statuspages.WithSubscriptions(func(context.Context) bool { return canMail }))
	got, err := svc.PublicPage(bg, "public-subs")
	if err != nil || got.Subscribe || got.PrivacyURL != "" {
		t.Fatalf("switched off: %+v %v", got, err)
	}
	if _, err := w.d.Pool().Exec(bg, `UPDATE status_pages SET subscriptions_enabled = true, privacy_url = 'https://example.com/privacy' WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = svc.PublicPage(bg, "public-subs"); err != nil || !got.Subscribe || got.PrivacyURL != "https://example.com/privacy" {
		t.Fatalf("switched on: %+v %v", got, err)
	}
	canMail = false
	if got, err = svc.PublicPage(bg, "public-subs"); err != nil || got.Subscribe || got.PrivacyURL != "" {
		t.Fatalf("without mail: %+v %v", got, err)
	}
	if got, err = w.svc.PublicPage(bg, "public-subs"); err != nil || got.Subscribe {
		t.Fatalf("without the option: %+v %v", got, err)
	}
	if page, err := w.svc.GetPage(w.ctx, w.org, p.ID); err != nil || !page.SubscriptionsEnabled || page.PrivacyURL != "https://example.com/privacy" {
		t.Fatalf("GetPage = %+v %v", page, err)
	}
}
