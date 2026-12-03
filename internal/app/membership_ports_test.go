package app

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/incidents"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/statuspages"
)

// membershipWorld is one organization with a server tagged role=db, a
// monitoring group selecting it and a status page.
type membershipWorld struct {
	d                   *db.DB
	org, host, group    uuid.UUID
	page                uuid.UUID
	checks              *checks.Service
	ctx                 context.Context
	incidents           *incidents.Service
	statusGroupMembers  statusGroupMembers
	incidentMembership  incidentMembership
	statusAnnouncements statuspages.Announcements
}

func newMembershipWorld(t *testing.T, slug string) membershipWorld {
	t.Helper()
	bg := context.Background()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: slug})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(bg, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := q.CreateHost(bg, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "db-1", Facts: []byte(`{}`), Monitored: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.InsertHostTag(bg, gen.InsertHostTagParams{HostID: host.ID, OrgID: org.ID, Key: "role", Value: "db", Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	ctx := db.WithOrgScope(bg, org.ID)
	checksSvc := NewAlertsAndChecks(d, hosts.NewService(hosts.NewSQLStore(d), time.Now)).Checks
	group, err := checksSvc.CreateGroup(ctx, org.ID, checks.GroupInput{Name: "databases", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}
	page := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(bg, `INSERT INTO status_pages (id, org_id, slug, name) VALUES ($1, $2, $3, 'P')`, page, org.ID, slug); err != nil {
		t.Fatal(err)
	}
	maint := maintenance.NewService(maintenance.NewSQLStore(d), nil, time.Now, rand.Reader, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return membershipWorld{
		d: d, org: org.ID, host: host.ID, group: group.ID, page: page, checks: checksSvc, ctx: ctx,
		incidents:           NewIncidents(d, checksSvc),
		statusGroupMembers:  statusGroupMembers{checks: checksSvc},
		incidentMembership:  incidentMembership{checks: checksSvc},
		statusAnnouncements: NewStatusAnnouncements(maint),
	}
}

func endedContext(ctx context.Context) context.Context {
	done, cancel := context.WithCancel(ctx)
	cancel()
	return done
}

// TestIncidentMembership: the incident suggestions see a server's
// monitoring groups and a group's servers through the checks service; an
// unknown group is the incidents' not-found, and a failed read is handed
// back rather than read as no groups.
func TestIncidentMembership(t *testing.T) {
	w := newMembershipWorld(t, "app-inc-members")
	groups, err := w.incidentMembership.GroupsForHost(w.ctx, w.org, w.host)
	if err != nil || !slices.Equal(groups, []uuid.UUID{w.group}) {
		t.Fatalf("groups of the server = %v, %v; want the databases group", groups, err)
	}
	members, err := w.incidentMembership.GroupMembers(w.ctx, w.org, w.group)
	if err != nil || !slices.Equal(members, []uuid.UUID{w.host}) {
		t.Fatalf("members of the group = %v, %v; want the server", members, err)
	}
	if _, err := w.incidentMembership.GroupMembers(w.ctx, w.org, uuid.New()); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("members of an unknown group: %v, want incidents.ErrNotFound", err)
	}
	if got, err := w.incidentMembership.GroupsForHost(endedContext(w.ctx), w.org, w.host); err == nil || got != nil {
		t.Fatalf("groups on an ended context = %v, %v; want an error", got, err)
	}
}

// TestStatusPortsFailures: the status page adapters name what failed, and
// an unknown monitoring group is the status pages' not-found.
func TestStatusPortsFailures(t *testing.T) {
	w := newMembershipWorld(t, "app-status-fail")
	if _, err := w.statusGroupMembers.GroupMembers(w.ctx, w.org, uuid.New()); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("members of an unknown group: %v, want statuspages.ErrNotFound", err)
	}
	ended := endedContext(w.ctx)
	if _, err := NewStatusIncidents(w.incidents).PageIncidents(ended, w.org, w.page, time.Now().Add(-time.Hour)); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "page incidents: ") {
		t.Fatalf("page incidents on an ended context: %v", err)
	}
	if _, err := w.statusAnnouncements.Announcements(ended, w.org, w.page); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "announced maintenance: ") {
		t.Fatalf("announcements on an ended context: %v", err)
	}
	boom := errors.New("boom")
	if _, err := NewStatusMaintenance(failingWindows{boom}).HostsUnderMaintenance(w.ctx, w.org, []uuid.UUID{w.host, uuid.New()}, time.Now()); !errors.Is(err, boom) ||
		!strings.HasPrefix(err.Error(), "maintenance windows of 2 hosts: ") {
		t.Fatalf("maintenance cover with a failing window read: %v", err)
	}
}

type failingWindows struct{ err error }

func (f failingWindows) WindowsForHosts(context.Context, uuid.UUID, []uuid.UUID, time.Time) (map[uuid.UUID][]maintenance.Occurrence, error) {
	return nil, f.err
}

// TestStatusAnnouncementsCarryOnlyThePublicWords: a public window linked
// to the page reaches the page with its public title and text and its
// times, and whether it is running; the window's internal name does not.
func TestStatusAnnouncementsCarryOnlyThePublicWords(t *testing.T) {
	w := newMembershipWorld(t, "app-status-announce")
	start := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	end := start.Add(time.Hour)
	win := uuid.Must(uuid.NewV7())
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO maintenance_windows (id, org_id, name, target_kind, starts_at, ends_at, visibility, public_title, public_text)
			VALUES ($1, $2, 'internal: swap disks', 'org', $3, $4, 'public', 'Database upgrade', 'Short breaks.')`, []any{win, w.org, start, end}},
		{`INSERT INTO maintenance_window_pages (org_id, window_id, page_id) VALUES ($1, $2, $3)`, []any{w.org, win, w.page}},
	} {
		if _, err := w.d.Pool().Exec(context.Background(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	got, err := w.statusAnnouncements.Announcements(w.ctx, w.org, w.page)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("announcements = %+v, want the one window", got)
	}
	a := got[0]
	if a.Title != "Database upgrade" || a.Text != "Short breaks." || !a.Active || !a.Start.Equal(start) || !a.End.Equal(end) {
		t.Fatalf("announcement = %+v", a)
	}
}
