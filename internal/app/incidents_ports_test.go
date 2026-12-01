package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/incidents"
)

// TestStatusIncidentsAreBounded (5B fix round 1, finding 2): a public
// page's incident read is five statements whatever the number of
// incidents, lists at most MaxShownOpen open incidents with their
// updates, and still raises the banner for all of them.
func TestStatusIncidentsAreBounded(t *testing.T) {
	ctx := context.Background()
	counter := newStmtCounter()
	d := testdb.OpenTraced(t, counter)
	org, zone, host, page, comp := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO organizations (id, slug, name) VALUES ($1, 'inc-bound', 'inc-bound')`, []any{org}},
		{`INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'z', 'z')`, []any{zone, org}},
		{`INSERT INTO hosts (id, org_id, zone_id, name, address, kind) VALUES ($1, $2, $3, 'web', '10.0.0.1', 'server')`, []any{host, org, zone}},
		{`INSERT INTO status_pages (id, org_id, slug, name) VALUES ($1, $2, 'inc-bound', 'P')`, []any{page, org}},
		{`INSERT INTO status_components (id, org_id, page_id, display_name, position, target_kind, host_id) VALUES ($1, $2, $3, 'Website', 0, 'host', $4)`, []any{comp, org, page, host}},
	} {
		if _, err := d.Pool().Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	scoped := db.WithOrgScope(ctx, org)
	clock := time.Now().Add(-time.Hour)
	svc := incidents.NewService(incidents.NewSQLStore(d), nil, incidents.WithClock(func() time.Time { return clock }))
	total := incidents.MaxShownOpen + 5
	for i := range total {
		impact := incidents.ImpactDegraded
		if i == 0 {
			impact = incidents.ImpactOutage // the oldest, not listed
		}
		clock = clock.Add(time.Second)
		inc, err := svc.Create(scoped, org, nil, incidents.Input{Title: "t", Impact: impact, Status: incidents.StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{page}, ComponentIDs: []uuid.UUID{comp}})
		if err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Second)
		if _, _, err := svc.PostUpdate(scoped, org, inc.ID, nil, incidents.StatusIdentified, "more"); err != nil {
			t.Fatal(err)
		}
	}
	port := NewStatusIncidents(svc)
	var err error
	read, counts := func() (r readResult, c map[string]int) {
		c, _ = counter.measure(func() {
			p, e := port.PageIncidents(scoped, org, page, clock.Add(-24*time.Hour))
			r, err = readResult{shown: len(p.Shown), impacts: len(p.OpenImpacts), timeline: len(p.Timeline), updates: len(p.Shown[0].Updates)}, e
		})
		return r, c
	}()
	if err != nil {
		t.Fatal(err)
	}
	if read.shown != incidents.MaxShownOpen || read.impacts != 2 || read.timeline != total || read.updates != 2 {
		t.Fatalf("read = %+v", read)
	}
	work := 0
	for name, n := range counts {
		if name != "begin" && name != "commit" && !strings.HasPrefix(name, "SELECT set_config") {
			work += n
		}
	}
	for _, name := range []string{"ListPageOpenImpacts", "ListPageShownIncidents", "ListPageTimeline", "ListIncidentPageComponents", "ListNewestIncidentUpdates"} {
		if counts[name] != 1 {
			t.Fatalf("%s ran %d times: %v", name, counts[name], counts)
		}
	}
	if work != 5 {
		t.Fatalf("statements = %d: %v", work, counts)
	}
}

type readResult struct{ shown, impacts, timeline, updates int }
