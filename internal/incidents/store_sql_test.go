package incidents_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/incidents"
)

var bg = context.Background()

// members is a fake Membership.
type members struct {
	ofHost  map[uuid.UUID][]uuid.UUID
	ofGroup map[uuid.UUID][]uuid.UUID
}

func (m members) GroupsForHost(_ context.Context, _, h uuid.UUID) ([]uuid.UUID, error) {
	return m.ofHost[h], nil
}

func (m members) GroupMembers(_ context.Context, _, g uuid.UUID) ([]uuid.UUID, error) {
	hs, ok := m.ofGroup[g]
	if !ok {
		return nil, incidents.ErrNotFound
	}
	return hs, nil
}

type world struct {
	t     *testing.T
	d     *db.DB
	org   uuid.UUID
	zone  uuid.UUID
	ctx   context.Context
	svc   *incidents.Service
	clock time.Time
	m     members
}

func newWorld(t *testing.T, d *db.DB, slug string) *world {
	t.Helper()
	w := &world{t: t, d: d, org: uuid.Must(uuid.NewV7()), zone: uuid.Must(uuid.NewV7()), clock: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		m: members{ofHost: map[uuid.UUID][]uuid.UUID{}, ofGroup: map[uuid.UUID][]uuid.UUID{}}}
	w.exec(`INSERT INTO organizations (id, slug, name) VALUES ($1, $2, $2)`, w.org, slug)
	w.exec(`INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'default', 'Default')`, w.zone, w.org)
	w.ctx = db.WithOrgScope(bg, w.org)
	w.svc = incidents.NewService(incidents.NewSQLStore(d), w.m, incidents.WithClock(func() time.Time { return w.clock }))
	return w
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.d.Pool().Exec(bg, sql, args...); err != nil {
		w.t.Fatalf("%.60s: %v", sql, err)
	}
}

func (w *world) page(name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO status_pages (id, org_id, slug, name) VALUES ($1, $2, $3, $4)`, id, w.org, "p-"+id.String()[30:], name)
	return id
}

func (w *world) host(name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO hosts (id, org_id, zone_id, name, address, kind) VALUES ($1, $2, $3, $4, '10.0.0.1', 'server')`, id, w.org, w.zone, name)
	return id
}

func (w *world) group(name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO monitoring_groups (id, org_id, name, selector) VALUES ($1, $2, $3, '')`, id, w.org, name)
	return id
}

// component adds a component on page; target is a host, a group, or a
// check on a host (checkKey set).
func (w *world) component(page uuid.UUID, name string, host, group *uuid.UUID, checkKey string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	switch {
	case group != nil:
		w.exec(`INSERT INTO status_components (id, org_id, page_id, display_name, position, target_kind, group_id) VALUES ($1, $2, $3, $4, 0, 'group', $5)`, id, w.org, page, name, *group)
	case checkKey != "":
		w.exec(`INSERT INTO status_components (id, org_id, page_id, display_name, position, target_kind, host_id, check_key) VALUES ($1, $2, $3, $4, 0, 'check', $5, $6)`, id, w.org, page, name, *host, checkKey)
	default:
		w.exec(`INSERT INTO status_components (id, org_id, page_id, display_name, position, target_kind, host_id) VALUES ($1, $2, $3, $4, 0, 'host', $5)`, id, w.org, page, name, *host)
	}
	return id
}

func (w *world) create(in incidents.Input) incidents.Incident {
	w.t.Helper()
	inc, err := w.svc.Create(w.ctx, w.org, nil, in)
	if err != nil {
		w.t.Fatal(err)
	}
	return inc
}

func (w *world) post(id uuid.UUID, s incidents.Status, body string) incidents.Incident {
	w.t.Helper()
	w.clock = w.clock.Add(time.Minute)
	inc, _, err := w.svc.PostUpdate(w.ctx, w.org, id, nil, s, body)
	if err != nil {
		w.t.Fatal(err)
	}
	return inc
}

// TestSQLIncidentLifecycle: create with links and the first update, edit
// the settings, list, delete.
func TestSQLIncidentLifecycle(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-life")
	h := w.host("web-1")
	a, b := w.page("Alpha"), w.page("Beta")
	ca := w.component(a, "Website", &h, nil, "")
	cb := w.component(b, "Shop", &h, nil, "")
	user := uuid.Must(uuid.NewV7())
	inc, err := w.svc.Create(w.ctx, w.org, &user, incidents.Input{
		Title: "Website down", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "Looking.",
		PageIDs: []uuid.UUID{b, a}, ComponentIDs: []uuid.UUID{cb, ca},
	})
	if err != nil {
		t.Fatal(err)
	}
	if inc.Status != incidents.StatusInvestigating || inc.ResolvedAt != nil || len(inc.Updates) != 1 || inc.Updates[0].Body != "Looking." ||
		*inc.CreatedBy != user || !inc.CreatedAt.Equal(w.clock) {
		t.Fatalf("created %+v", inc)
	}
	if len(inc.Pages) != 2 || inc.Pages[0].Name != "Alpha" || len(inc.Components) != 2 || inc.Components[0].Name != "Website" {
		t.Fatalf("links in page order: %+v %+v", inc.Pages, inc.Components)
	}

	after, before, err := w.svc.Update(w.ctx, w.org, inc.ID, incidents.Settings{Title: "Shop down", Impact: incidents.ImpactDegraded, PageIDs: []uuid.UUID{b}, ComponentIDs: []uuid.UUID{cb}})
	if err != nil {
		t.Fatal(err)
	}
	if before.Title != "Website down" || after.Title != "Shop down" || after.Impact != incidents.ImpactDegraded || len(after.Pages) != 1 || len(after.Components) != 1 {
		t.Fatalf("update: %+v", after)
	}
	// A component left on a page the incident leaves is refused, not dropped.
	if _, _, err := w.svc.Update(w.ctx, w.org, inc.ID, incidents.Settings{Title: "x", Impact: incidents.ImpactDegraded, PageIDs: []uuid.UUID{a}, ComponentIDs: []uuid.UUID{cb}}); !errors.Is(err, incidents.ErrInvalidInput) {
		t.Fatalf("component off the pages: %v", err)
	}

	list, err := w.svc.List(w.ctx, w.org, incidents.Filter{PageID: &b})
	if err != nil || len(list) != 1 || list[0].ID != inc.ID || len(list[0].Pages) != 1 {
		t.Fatalf("list by page: %v %+v", err, list)
	}
	if list, _ := w.svc.List(w.ctx, w.org, incidents.Filter{PageID: &a}); len(list) != 0 {
		t.Fatalf("list by the page it left: %+v", list)
	}
	if list, _ := w.svc.List(w.ctx, w.org, incidents.Filter{Status: "resolved"}); len(list) != 0 {
		t.Fatalf("list resolved: %+v", list)
	}
	if list, _ := w.svc.List(w.ctx, w.org, incidents.Filter{Status: "open"}); len(list) != 1 {
		t.Fatalf("list open: %+v", list)
	}

	if _, err := w.svc.Delete(w.ctx, w.org, inc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Get(w.ctx, w.org, inc.ID); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

// TestSQLStatusFollowsNewestUpdate (plan R3, R4): resolving sets the
// resolution time, reopening clears it, deleting the resolving update
// reopens; the first update cannot be deleted; an edit keeps time and
// status.
func TestSQLStatusFollowsNewestUpdate(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-status")
	p := w.page("Main")
	inc := w.create(incidents.Input{Title: "Mail slow", Impact: incidents.ImpactDegraded, Status: incidents.StatusInvestigating, Body: "Looking.", PageIDs: []uuid.UUID{p}})

	got := w.post(inc.ID, incidents.StatusResolved, "Fixed.")
	if got.Status != incidents.StatusResolved || got.ResolvedAt == nil || !got.ResolvedAt.Equal(w.clock) {
		t.Fatalf("resolved: %+v", got)
	}
	resolving := got.Updates[1]
	got = w.post(inc.ID, incidents.StatusMonitoring, "Back again.")
	if got.Status != incidents.StatusMonitoring || got.ResolvedAt != nil {
		t.Fatalf("reopened: %+v", got)
	}
	reopening := got.Updates[2]
	if _, err := w.svc.DeleteUpdate(w.ctx, w.org, inc.ID, reopening.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ = w.svc.Get(w.ctx, w.org, inc.ID); got.Status != incidents.StatusResolved || got.ResolvedAt == nil || !got.ResolvedAt.Equal(resolving.CreatedAt) {
		t.Fatalf("after deleting the reopening update: %+v", got)
	}
	if _, err := w.svc.DeleteUpdate(w.ctx, w.org, inc.ID, got.Updates[0].ID); !errors.Is(err, incidents.ErrInvalidInput) {
		t.Fatalf("delete the first update: %v", err)
	}
	if _, err := w.svc.DeleteUpdate(w.ctx, w.org, inc.ID, uuid.Must(uuid.NewV7())); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("delete an unknown update: %v", err)
	}

	editor := uuid.Must(uuid.NewV7())
	w.clock = w.clock.Add(time.Hour)
	after, before, err := w.svc.EditUpdate(w.ctx, w.org, inc.ID, resolving.ID, &editor, "Fixed for good.")
	if err != nil || before.Body != "Fixed." || after.Body != "Fixed for good." {
		t.Fatalf("edit: %v %+v", err, after)
	}
	got, _ = w.svc.Get(w.ctx, w.org, inc.ID)
	e := got.Updates[1]
	if e.Body != "Fixed for good." || e.Status != incidents.StatusResolved || !e.CreatedAt.Equal(resolving.CreatedAt) || e.EditedAt == nil || !e.EditedAt.Equal(w.clock) || *e.EditedBy != editor {
		t.Fatalf("edited update: %+v", e)
	}
}

// TestSQLUpdateLimit (plan R5): at most MaxUpdates updates.
func TestSQLUpdateLimit(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-limit")
	p := w.page("Main")
	inc := w.create(incidents.Input{Title: "x", Impact: incidents.ImpactDegraded, Status: incidents.StatusInvestigating, Body: "1", PageIDs: []uuid.UUID{p}})
	for range incidents.MaxUpdates - 1 {
		w.post(inc.ID, incidents.StatusIdentified, "more")
	}
	if _, _, err := w.svc.PostUpdate(w.ctx, w.org, inc.ID, nil, incidents.StatusIdentified, "one too many"); !errors.Is(err, incidents.ErrInvalidInput) {
		t.Fatalf("over the limit: %v", err)
	}
}

// TestComponentsMustBeOnThePages (plan R5, R7): a component on another
// page, an unknown component, another organization's page or alert are
// refused.
func TestComponentsMustBeOnThePages(t *testing.T) {
	d := testdb.Open(t)
	w := newWorld(t, d, "inc-rules")
	other := newWorld(t, d, "inc-rules-other")
	h := w.host("web")
	a, b := w.page("A"), w.page("B")
	cb := w.component(b, "Shop", &h, nil, "")
	otherPage := other.page("Theirs")
	otherHost := other.host("theirs")
	otherAlert := uuid.Must(uuid.NewV7())
	other.exec(`INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at) VALUES ($1, $2, $3, 'tuple', 'cpu', 'usage', now(), 'crit', 'crit', now())`, otherAlert, other.org, otherHost)
	base := incidents.Input{Title: "x", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{a}}
	for name, edit := range map[string]func(*incidents.Input){
		"component on another page": func(i *incidents.Input) { i.ComponentIDs = []uuid.UUID{cb} },
		"unknown component":         func(i *incidents.Input) { i.ComponentIDs = []uuid.UUID{uuid.Must(uuid.NewV7())} },
		"another org's page":        func(i *incidents.Input) { i.PageIDs = []uuid.UUID{otherPage} },
		"another org's alert":       func(i *incidents.Input) { i.AlertID = &otherAlert },
	} {
		in := base
		edit(&in)
		if _, err := w.svc.Create(w.ctx, w.org, nil, in); !errors.Is(err, incidents.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if list, _ := w.svc.List(w.ctx, w.org, incidents.Filter{}); len(list) != 0 {
		t.Fatalf("a refused create left %d incidents", len(list))
	}
}

// TestSQLDeletesCascade (plan R6, R7): a deleted page or component drops
// its links and keeps the incident; a deleted alert clears the link.
func TestSQLDeletesCascade(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-cascade")
	h := w.host("web")
	p := w.page("Main")
	c := w.component(p, "Website", &h, nil, "")
	alert := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at) VALUES ($1, $2, $3, 'tuple', 'cpu', 'usage', now(), 'crit', 'crit', now())`, alert, w.org, h)
	inc := w.create(incidents.Input{Title: "x", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{p}, ComponentIDs: []uuid.UUID{c}, AlertID: &alert})
	if inc.AlertID == nil || *inc.AlertID != alert {
		t.Fatalf("alert link: %+v", inc.AlertID)
	}
	w.exec(`DELETE FROM alerts WHERE id = $1`, alert)
	w.exec(`DELETE FROM status_components WHERE id = $1`, c)
	got, err := w.svc.Get(w.ctx, w.org, inc.ID)
	if err != nil || got.AlertID != nil || len(got.Components) != 0 || len(got.Pages) != 1 {
		t.Fatalf("after alert and component delete: %v %+v", err, got)
	}
	w.exec(`DELETE FROM status_pages WHERE id = $1`, p)
	if got, err = w.svc.Get(w.ctx, w.org, inc.ID); err != nil || len(got.Pages) != 0 || len(got.Updates) != 1 {
		t.Fatalf("after page delete: %v %+v", err, got)
	}
}

// TestSQLCrossOrg: another organization's incident is not found.
func TestSQLCrossOrg(t *testing.T) {
	d := testdb.Open(t)
	w := newWorld(t, d, "inc-x1")
	other := newWorld(t, d, "inc-x2")
	inc := w.create(incidents.Input{Title: "x", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{w.page("P")}})
	if _, err := other.svc.Get(other.ctx, other.org, inc.ID); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, _, err := other.svc.PostUpdate(other.ctx, other.org, inc.ID, nil, incidents.StatusResolved, "x"); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("post: %v", err)
	}
	if _, err := other.svc.Delete(other.ctx, other.org, inc.ID); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("delete: %v", err)
	}
}

// TestSQLSuggest (plan R8): a host suggests its own, its checks' and its
// groups' components; a group its own and its members'; an alert its
// host's; a cluster alert nothing.
func TestSQLSuggest(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-suggest")
	h, other := w.host("web"), w.host("db")
	g, g2 := w.group("web servers"), w.group("databases")
	w.m.ofHost[h] = []uuid.UUID{g}
	w.m.ofGroup[g] = []uuid.UUID{h}
	a, b, c := w.page("A"), w.page("B"), w.page("C")
	hostComp := w.component(a, "Website", &h, nil, "")
	checkComp := w.component(b, "Disk", &h, nil, "disk")
	groupComp := w.component(b, "Web fleet", nil, &g, "")
	w.component(c, "Database", &other, nil, "")
	w.component(c, "DB fleet", nil, &g2, "")

	got, err := w.svc.Suggest(w.ctx, w.org, &h, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !same(got.PageIDs, a, b) || !same(got.ComponentIDs, hostComp, checkComp, groupComp) {
		t.Fatalf("host: %+v", got)
	}
	if got, _ = w.svc.Suggest(w.ctx, w.org, nil, &g, nil); !same(got.ComponentIDs, hostComp, checkComp, groupComp) {
		t.Fatalf("group: %+v", got)
	}
	alert, cluster := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO alerts (id, org_id, host_id, scope, check_key, metric, opened_at, severity, peak_severity, severity_changed_at) VALUES ($1, $2, $3, 'tuple', 'cpu', 'usage', now(), 'crit', 'crit', now())`, alert, w.org, h)
	if got, _ = w.svc.Suggest(w.ctx, w.org, nil, nil, &alert); !same(got.ComponentIDs, hostComp, checkComp, groupComp) {
		t.Fatalf("alert: %+v", got)
	}
	clusterID := uuid.Must(uuid.NewV7())
	w.exec(`INSERT INTO virt_clusters (id, org_id, kind, identity, name) VALUES ($1, $2, 'proxmox', 'sha256:lab', 'lab')`, clusterID, w.org)
	w.exec(`INSERT INTO alerts (id, org_id, cluster_id, scope, check_key, item, metric, opened_at, severity, peak_severity, severity_changed_at) VALUES ($1, $2, $3, 'tuple', 'proxmox', 'cluster', 'q', now(), 'crit', 'crit', now())`, cluster, w.org, clusterID)
	if got, err = w.svc.Suggest(w.ctx, w.org, nil, nil, &cluster); err != nil || len(got.ComponentIDs) != 0 {
		t.Fatalf("cluster alert: %v %+v", err, got)
	}
	if _, err := w.svc.Suggest(w.ctx, w.org, nil, nil, ptr(uuid.Must(uuid.NewV7()))); !errors.Is(err, incidents.ErrNotFound) {
		t.Fatalf("unknown alert: %v", err)
	}
	if _, err := w.svc.Suggest(w.ctx, w.org, &h, &g, nil); !errors.Is(err, incidents.ErrInvalidInput) {
		t.Fatalf("two subjects: %v", err)
	}
}

// TestSQLPageIncidents (plan R9-R12, fix round 1 finding 2): a page
// reads its newest open and last resolved incidents within the limits,
// with only its own components and, for those, every update; the
// impacts and markers of every open incident; and the newest incidents
// of its components for the tooltips, updates without bodies.
func TestSQLPageIncidents(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-page")
	h := w.host("web")
	a, b := w.page("A"), w.page("B")
	ca, cb := w.component(a, "Website", &h, nil, ""), w.component(b, "Shop", &h, nil, "")
	open := func(title string, impact incidents.Impact, comps ...uuid.UUID) incidents.Incident {
		w.clock = w.clock.Add(time.Minute)
		return w.create(incidents.Input{Title: title, Impact: impact, Status: incidents.StatusInvestigating, Body: "body of " + title, PageIDs: []uuid.UUID{a, b}, ComponentIDs: comps})
	}
	old := open("Old", incidents.ImpactOutage, ca)
	w.post(old.ID, incidents.StatusResolved, "done")
	pastSince := w.clock.Add(time.Second)
	recent := open("Recent", incidents.ImpactDegraded, ca, cb)
	w.post(recent.ID, incidents.StatusResolved, "done")
	open("Quiet", incidents.ImpactDegraded)
	outage := open("Outage", incidents.ImpactOutage, ca, cb)
	w.post(outage.ID, incidents.StatusIdentified, "found")
	open("Newest", incidents.ImpactDegraded, cb)
	other := w.create(incidents.Input{Title: "Other page", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{b}})
	// A link the service would refuse (a component of a page the
	// incident is not on), written directly: the tooltips still leave the
	// incident out (fix round 2, N2).
	w.exec(`INSERT INTO incident_components (org_id, incident_id, component_id) VALUES ($1, $2, $3)`, w.org, other.ID, ca)

	store := incidents.NewSQLStore(w.d)
	read := func(maxOpen, maxPast, maxTimeline int) incidents.PageRead {
		t.Helper()
		r, err := store.PageIncidents(w.ctx, w.org, a, incidents.PageQuery{
			PastSince: pastSince, TimelineSince: w.clock.Add(-24 * time.Hour), MaxOpen: maxOpen, MaxPast: maxPast, MaxTimeline: maxTimeline, MaxUpdates: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got := read(2, 1, 10)
	titles := func(list []incidents.Incident) (out []string) {
		for _, i := range list {
			out = append(out, i.Title)
		}
		return out
	}
	if g := titles(got.Shown); len(g) != 3 || g[0] != "Newest" || g[1] != "Outage" || g[2] != "Recent" {
		t.Fatalf("shown = %v, want the two newest open and the one resolved since", g)
	}
	if o := got.Shown[1]; len(o.Updates) != 2 || o.Updates[1].Body != "found" || len(o.Components) != 1 || o.Components[0].ID != ca {
		t.Fatalf("shown incident = %+v", o)
	}
	if len(got.Shown[0].Components) != 0 {
		t.Fatalf("another page's component on this page: %+v", got.Shown[0].Components)
	}
	// Banner and markers count every open incident, also beyond MaxOpen.
	if len(got.OpenImpacts) != 2 || !same(got.Affected, ca) {
		t.Fatalf("impacts %v, affected %v", got.OpenImpacts, got.Affected)
	}
	// Newest first, so a busy day names its newest incidents (fix round
	// 2, N3).
	if g := titles(got.Timeline); len(g) != 3 || g[0] != "Outage" || g[1] != "Recent" || g[2] != "Old" {
		t.Fatalf("timeline = %v, want the incidents on this page and its components, newest first", g)
	}
	for _, i := range got.Timeline {
		for _, u := range i.Updates {
			if u.Body != "" {
				t.Fatalf("a tooltip read a body: %+v", u)
			}
		}
	}
	if g := titles(read(0, 0, 1).Timeline); len(g) != 1 || g[0] != "Outage" {
		t.Fatalf("timeline capped at one = %v, want the newest", g)
	}
	if got := read(0, 0, 0); len(got.Shown) != 0 || len(got.OpenImpacts) != 2 {
		t.Fatalf("nothing shown = %+v", got)
	}
}

func same(got []uuid.UUID, want ...uuid.UUID) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func ptr(id uuid.UUID) *uuid.UUID { return &id }

// TestSQLUpdatesStayInOrder (fix round 1, finding 4): an update posted
// by a manager whose clock lags still comes after the newest update, so
// the opening update stays the first and the timeline keeps its order.
func TestSQLUpdatesStayInOrder(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-order")
	inc := w.create(incidents.Input{Title: "x", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "opened", PageIDs: []uuid.UUID{w.page("P")}})
	w.clock = w.clock.Add(-time.Hour) // a lagging clock
	got, u, err := w.svc.PostUpdate(w.ctx, w.org, inc.ID, nil, incidents.StatusResolved, "later")
	if err != nil {
		t.Fatal(err)
	}
	if !u.CreatedAt.After(inc.CreatedAt) || got.Updates[0].Body != "opened" || got.Updates[1].Body != "later" || got.Status != incidents.StatusResolved {
		t.Fatalf("update at %v after opening at %v: %+v", u.CreatedAt, inc.CreatedAt, got.Updates)
	}
	if _, err := w.svc.DeleteUpdate(w.ctx, w.org, inc.ID, got.Updates[0].ID); err == nil {
		t.Fatal("the opening update became deletable")
	}
}

// TestSQLPageShowsNewestUpdates (controller ruling R29, fix round 2): a
// listed incident carries its newest MaxUpdates updates, oldest of them
// first, and how many earlier ones it has.
func TestSQLPageShowsNewestUpdates(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-newest")
	p := w.page("P")
	inc := w.create(incidents.Input{Title: "x", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "u0", PageIDs: []uuid.UUID{p}})
	for i := 1; i <= 12; i++ {
		w.post(inc.ID, incidents.StatusIdentified, "u"+strconv.Itoa(i))
	}
	got, err := incidents.NewSQLStore(w.d).PageIncidents(w.ctx, w.org, p, incidents.PageQuery{
		PastSince: w.clock.Add(-time.Hour), TimelineSince: w.clock.Add(-time.Hour), MaxOpen: 5, MaxPast: 5, MaxTimeline: 5, MaxUpdates: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	u := got.Shown[0].Updates
	if len(u) != 10 || u[0].Body != "u3" || u[9].Body != "u12" || got.Shown[0].EarlierUpdates != 3 {
		t.Fatalf("updates %d (%s … %s), earlier %d", len(u), u[0].Body, u[len(u)-1].Body, got.Shown[0].EarlierUpdates)
	}
}

// TestSQLLinksKeepTheirTime (status page subscriptions, fix rounds 1 and
// 2, M2): links and updates are timed on the database's clock; an update
// that keeps a page keeps its link time, a page added is linked later,
// and the opening update is recorded no earlier than its first link.
func TestSQLLinksKeepTheirTime(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "inc-linktime")
	a, b := w.page("Alpha"), w.page("Beta")
	inc := w.create(incidents.Input{Title: "Down", Impact: incidents.ImpactOutage, Status: incidents.StatusInvestigating, Body: "x", PageIDs: []uuid.UUID{a}})
	linked := func(page uuid.UUID) time.Time {
		var at time.Time
		if err := w.d.Pool().QueryRow(bg, `SELECT created_at FROM incident_pages WHERE incident_id = $1 AND page_id = $2`, inc.ID, page).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	var recorded time.Time
	if err := w.d.Pool().QueryRow(bg, `SELECT recorded_at FROM incident_updates WHERE incident_id = $1`, inc.ID).Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	first := linked(a)
	if recorded.Before(first) {
		t.Fatalf("opening update recorded at %v, before its link at %v", recorded, first)
	}
	if _, _, err := w.svc.Update(w.ctx, w.org, inc.ID, incidents.Settings{Title: "Down", Impact: incidents.ImpactOutage, PageIDs: []uuid.UUID{a, b}}); err != nil {
		t.Fatal(err)
	}
	if !linked(a).Equal(first) || !linked(b).After(first) {
		t.Fatalf("after adding Beta: %v %v (first %v)", linked(a), linked(b), first)
	}
}
