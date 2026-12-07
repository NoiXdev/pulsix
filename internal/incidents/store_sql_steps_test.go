package incidents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/incidents"
)

// TestSQLStoreNamesEveryFailingStatement: each statement behind reading an
// incident with its links, replacing its links and reading a public page
// fails in turn (testdb.QueryFailer); the call answers behind that
// statement's wrap text and the incident keeps its links.
func TestSQLStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	w := newWorld(t, testdb.OpenTraced(t, failer), "inc-steps")
	h := w.host("web-1")
	p := w.page("Main")
	c := w.component(p, "Website", &h, nil, "")
	inc := w.create(incidents.Input{Title: "Down", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "b",
		PageIDs: []uuid.UUID{p}, ComponentIDs: []uuid.UUID{c}})

	get := func() error { _, err := w.svc.Get(w.ctx, w.org, inc.ID); return err }
	list := func() error { _, err := w.svc.List(w.ctx, w.org, incidents.Filter{}); return err }
	relink := func() error {
		_, _, err := w.svc.Update(w.ctx, w.org, inc.ID, incidents.Settings{Title: "Down", Impact: incidents.ImpactOutage, PageIDs: []uuid.UUID{p}, ComponentIDs: []uuid.UUID{c}})
		return err
	}
	page := func() error {
		_, err := w.svc.PageIncidents(db.WithOrgScope(context.Background(), w.org), w.org, p, w.clock.Add(-90*24*time.Hour))
		return err
	}
	for _, s := range []struct {
		name, query, want string
		call              func() error
	}{
		{"get", "ListIncidentPages", "list incident pages: ", get},
		{"get", "ListIncidentComponents", "list incident components: ", get},
		{"list", "ListIncidentPages", "list incident pages: ", list},
		{"relink", "DeleteIncidentComponents", "delete incident components: ", relink},
		{"relink", "InsertIncidentComponents", "link incident components: ", relink},
		{"page", "ListPageShownIncidents", "list shown incidents: ", page},
		{"page", "ListPageTimeline", "list incident timeline: ", page},
		{"page", "ListIncidentPageComponents", "list incident page components: ", page},
		{"page", "ListNewestIncidentUpdates", "list newest incident updates: ", page},
	} {
		t.Run(s.name+"/"+s.query, func(t *testing.T) {
			failer.Fail(s.query, 1)
			defer failer.Reset()
			if err := s.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), s.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, s.want)
			}
		})
	}
	got, err := w.svc.Get(w.ctx, w.org, inc.ID)
	if err != nil || len(got.Pages) != 1 || len(got.Components) != 1 {
		t.Fatalf("incident after the failures = %+v, %v; want its page and component", got, err)
	}
}

// TestSQLStoreRefusesWhatIsNotThere: links, updates and edits naming an
// incident, component or update that does not exist are refused as not
// found or invalid input, and empty id lists read nothing.
func TestSQLStoreRefusesWhatIsNotThere(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-not-there")
	p := w.page("Main")
	inc := w.create(incidents.Input{Title: "Down", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{p}})
	s := incidents.NewSQLStore(w.d)
	missing := uuid.Must(uuid.NewV7())
	err := s.InTx(w.ctx, w.org, func(ctx context.Context) error {
		return s.SetLinks(ctx, w.org, inc.ID, []uuid.UUID{p}, []uuid.UUID{missing})
	})
	if !errors.Is(err, incidents.ErrInvalidInput) {
		t.Errorf("link an unknown component = %v, want ErrInvalidInput", err)
	}
	if err := s.SetLinks(w.ctx, w.org, missing, []uuid.UUID{p}, nil); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("link an unknown incident = %v, want ErrNotFound", err)
	}
	if err := s.InsertUpdate(w.ctx, w.org, incidents.Update{ID: uuid.Must(uuid.NewV7()), IncidentID: missing, Status: incidents.StatusIdentified, Body: "x", CreatedAt: w.clock}); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("update of an unknown incident = %v, want ErrNotFound", err)
	}
	if err := s.DeleteUpdate(w.ctx, w.org, inc.ID, missing); !errors.Is(err, incidents.ErrNotFound) {
		t.Errorf("delete an unknown update = %v, want ErrNotFound", err)
	}
	if got, err := s.Updates(w.ctx, w.org, nil); err != nil || len(got) != 0 {
		t.Errorf("updates of no incidents = %v, %v", got, err)
	}
	if got, err := s.ComponentsForTargets(w.ctx, w.org, nil, nil); err != nil || len(got) != 0 {
		t.Errorf("components of no targets = %v, %v", got, err)
	}
}
