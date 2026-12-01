package statuspages_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/statuspages"
)

var bg = context.Background()

// noMaintenance covers nothing; groups expands from a map.
type noMaintenance struct{}

func (noMaintenance) HostsUnderMaintenance(context.Context, uuid.UUID, []uuid.UUID, time.Time) (map[uuid.UUID]bool, error) {
	return map[uuid.UUID]bool{}, nil
}

type groups map[uuid.UUID][]uuid.UUID

func (g groups) GroupMembers(_ context.Context, _, id uuid.UUID) ([]uuid.UUID, error) {
	m, ok := g[id]
	if !ok {
		return nil, statuspages.ErrNotFound
	}
	return m, nil
}

type world struct {
	d      *db.DB
	q      *gen.Queries
	org    uuid.UUID
	ctx    context.Context
	zone   uuid.UUID
	store  *statuspages.SQLStore
	svc    *statuspages.Service
	groups groups
}

func newWorld(t *testing.T, d *db.DB, slug string) *world {
	t.Helper()
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: "Org " + slug})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{d: d, q: gen.New(d), org: org.ID, ctx: db.WithOrgScope(bg, org.ID), groups: groups{}}
	if _, err := d.Pool().Exec(bg, `INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'default', 'Default')`, uuid.Must(uuid.NewV7()), w.org); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool().QueryRow(bg, `SELECT id FROM zones WHERE org_id = $1`, w.org).Scan(&w.zone); err != nil {
		t.Fatal(err)
	}
	w.store = statuspages.NewSQLStore(d)
	w.svc = statuspages.NewService(w.store, statuspages.NewEvaluator(w.store, w.groups, noMaintenance{}),
		statuspages.Addresses{BaseURL: "https://pulsix.example"})
	return w
}

func (w *world) host(t *testing.T, name, kind string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO hosts (id, org_id, zone_id, name, address, kind) VALUES ($1, $2, $3, $4, '10.0.0.1', $5)`,
		id, w.org, w.zone, name, kind); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) group(t *testing.T, name string) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO monitoring_groups (id, org_id, name, selector) VALUES ($1, $2, $3, '')`, id, w.org, name); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *world) page(t *testing.T, slug string) statuspages.Page {
	t.Helper()
	p, err := w.svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "Status " + slug, Slug: slug})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (w *world) component(t *testing.T, page uuid.UUID, name string, target statuspages.Target, section *uuid.UUID) statuspages.Component {
	t.Helper()
	c, err := w.svc.CreateComponent(w.ctx, w.org, page, statuspages.ComponentInput{DisplayName: name, Target: target, SectionID: section})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSQLPagesLifecycle(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "acme")
	p := w.page(t, "acme-status")
	if p.Published || p.Language != "en" || p.Timezone != "UTC" {
		t.Fatalf("new page = %+v", p)
	}
	after, before, err := w.svc.UpdatePage(w.ctx, w.org, p.ID, statuspages.PageInput{
		Name: "Acme", Slug: "acme-renamed", Description: "Our services", Language: "de", Timezone: "Europe/Berlin", Published: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if before.Published || !after.Published || after.Slug != "acme-renamed" || after.Language != "de" || after.Description != "Our services" {
		t.Fatalf("update: before %+v after %+v", before, after)
	}
	list, err := w.svc.ListPages(w.ctx, w.org)
	if err != nil || len(list) != 1 || list[0].Slug != "acme-renamed" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := w.svc.DeletePage(w.ctx, w.org, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.GetPage(w.ctx, w.org, p.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("deleted page: %v", err)
	}
}

func TestSQLSlugUniqueAcrossOrgs(t *testing.T) {
	d := testdb.Open(t)
	a, b := newWorld(t, d, "org-a"), newWorld(t, d, "org-b")
	a.page(t, "shared-slug")
	if _, err := b.svc.CreatePage(b.ctx, b.org, statuspages.PageInput{Name: "B", Slug: "shared-slug"}); !errors.Is(err, statuspages.ErrSlugTaken) {
		t.Fatalf("second org's page with a taken slug: %v", err)
	}
	other := b.page(t, "other-slug")
	if _, _, err := b.svc.UpdatePage(b.ctx, b.org, other.ID, statuspages.PageInput{Name: "B", Slug: "shared-slug"}); !errors.Is(err, statuspages.ErrSlugTaken) {
		t.Fatalf("rename onto a taken slug: %v", err)
	}
}

func TestSQLPageLimit(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "limit")
	for i := range statuspages.MaxPagesPerOrg {
		w.page(t, "page-"+string(rune('a'+i/26))+string(rune('a'+i%26)))
	}
	if _, err := w.svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "One more", Slug: "one-more"}); !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("page over the limit: %v", err)
	}
}

// TestSQLPageLimitConcurrent: a create racing another for the last free
// page slot waits for it and is then refused, so the organization never
// passes the limit (fix round 1, finding 7). The first create holds its
// transaction open until the second is seen waiting on the lock.
func TestSQLPageLimitConcurrent(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "limit-race")
	for i := range statuspages.MaxPagesPerOrg - 1 {
		w.page(t, "page-"+string(rune('a'+i/26))+string(rune('a'+i%26)))
	}
	second := make(chan error, 1)
	err := w.d.WithWriteTx(w.ctx, w.org, func(ctx context.Context) error {
		// The first create's steps, in this transaction (a nested InTx
		// would open a transaction of its own and commit at once).
		if err := w.store.LockPages(ctx, w.org); err != nil {
			return err
		}
		if _, err := w.store.CreatePage(ctx, statuspages.Page{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "First", Slug: "racer-first", Language: "en", Timezone: "UTC"}); err != nil {
			return err
		}
		go func() {
			_, err := w.svc.CreatePage(w.ctx, w.org, statuspages.PageInput{Name: "Second", Slug: "racer-second"})
			second <- err
		}()
		testdb.WaitForLockWaiter(t, "pg_advisory_xact_lock", 10*time.Second)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("the racing create = %v, want the limit's ErrInvalidInput", err)
	}
	list, err := w.svc.ListPages(w.ctx, w.org)
	if err != nil || len(list) != statuspages.MaxPagesPerOrg {
		t.Fatalf("pages = %d (%v), want %d", len(list), err, statuspages.MaxPagesPerOrg)
	}
}

func TestSQLSectionsAndComponents(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "parts")
	p := w.page(t, "parts-status")
	web, db1 := w.host(t, "web-1", "server"), w.host(t, "db-1", "server")
	g := w.group(t, "linux")
	s1, err := w.svc.CreateSection(w.ctx, w.org, p.ID, "Web")
	if err != nil {
		t.Fatal(err)
	}
	s2, err := w.svc.CreateSection(w.ctx, w.org, p.ID, "Data")
	if err != nil || s2.Position != s1.Position+1 {
		t.Fatalf("second section = %+v, %v", s2, err)
	}
	c1 := w.component(t, p.ID, "Website", statuspages.Target{Kind: statuspages.TargetHost, HostID: web}, &s1.ID)
	c2 := w.component(t, p.ID, "Database", statuspages.Target{Kind: statuspages.TargetCheck, HostID: db1, CheckKey: "postgres", Item: "main"}, &s2.ID)
	c3 := w.component(t, p.ID, "Fleet", statuspages.Target{Kind: statuspages.TargetGroup, GroupID: g}, nil)
	if c1.HostName != "web-1" || c3.GroupName != "linux" || c2.Target.CheckKey != "postgres" || c2.Target.Item != "main" || c2.Position != c1.Position+1 {
		t.Fatalf("components = %+v %+v %+v", c1, c2, c3)
	}

	list, err := w.svc.ReorderComponents(w.ctx, w.org, p.ID, []uuid.UUID{c3.ID, c1.ID, c2.ID})
	if err != nil || list[0].ID != c3.ID || list[2].ID != c2.ID {
		t.Fatalf("reorder = %+v, %v", list, err)
	}
	if _, err := w.svc.ReorderComponents(w.ctx, w.org, p.ID, []uuid.UUID{c3.ID, c1.ID}); !errors.Is(err, statuspages.ErrConflict) {
		t.Fatalf("partial reorder: %v", err)
	}
	if _, err := w.svc.ReorderComponents(w.ctx, w.org, p.ID, []uuid.UUID{c3.ID, c1.ID, c1.ID}); !errors.Is(err, statuspages.ErrConflict) {
		t.Fatalf("reorder with a duplicate: %v", err)
	}
	secs, err := w.svc.ReorderSections(w.ctx, w.org, p.ID, []uuid.UUID{s2.ID, s1.ID})
	if err != nil || secs[0].ID != s2.ID {
		t.Fatalf("reorder sections = %+v, %v", secs, err)
	}

	// Deleting a section keeps its components, unsectioned (plan R6).
	if _, err := w.svc.DeleteSection(w.ctx, w.org, p.ID, s1.ID); err != nil {
		t.Fatal(err)
	}
	got, err := w.store.GetComponent(w.ctx, w.org, p.ID, c1.ID)
	if err != nil || got.SectionID != nil {
		t.Fatalf("component of a deleted section = %+v, %v", got, err)
	}

	// Update replaces the target.
	up, err := w.svc.UpdateComponent(w.ctx, w.org, p.ID, c1.ID, statuspages.ComponentInput{
		DisplayName: "Website (EU)", Description: "Shop and API", SectionID: &s2.ID,
		Target: statuspages.Target{Kind: statuspages.TargetCheck, HostID: web, CheckKey: "http"},
	})
	if err != nil || up.Target.Kind != statuspages.TargetCheck || up.Target.CheckKey != "http" || up.Description != "Shop and API" || *up.SectionID != s2.ID {
		t.Fatalf("update = %+v, %v", up, err)
	}

	placed, err := w.svc.ComponentsForHost(w.ctx, w.org, web)
	if err != nil || len(placed) != 1 || placed[0].PageName != p.Name || placed[0].SectionTitle != "Data" {
		t.Fatalf("components for host = %+v, %v", placed, err)
	}
	placed, err = w.svc.ComponentsForGroup(w.ctx, w.org, g)
	if err != nil || len(placed) != 1 || placed[0].ID != c3.ID {
		t.Fatalf("components for group = %+v, %v", placed, err)
	}
	if _, err := w.svc.DeleteComponent(w.ctx, w.org, p.ID, c3.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.DeleteComponent(w.ctx, w.org, p.ID, c3.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestCreateComponentRefusesAClient(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "clients")
	p := w.page(t, "clients-status")
	laptop := w.host(t, "laptop", "client")
	for _, target := range []statuspages.Target{
		{Kind: statuspages.TargetHost, HostID: laptop},
		{Kind: statuspages.TargetCheck, HostID: laptop, CheckKey: "disk"},
	} {
		_, err := w.svc.CreateComponent(w.ctx, w.org, p.ID, statuspages.ComponentInput{DisplayName: "Laptop", Target: target})
		if !errors.Is(err, statuspages.ErrInvalidInput) {
			t.Fatalf("%s component on a client: %v", target.Kind, err)
		}
	}
	for _, target := range []statuspages.Target{
		{Kind: statuspages.TargetHost, HostID: uuid.New()},
		{Kind: statuspages.TargetGroup, GroupID: uuid.New()},
	} {
		_, err := w.svc.CreateComponent(w.ctx, w.org, p.ID, statuspages.ComponentInput{DisplayName: "Ghost", Target: target})
		if !errors.Is(err, statuspages.ErrInvalidInput) {
			t.Fatalf("%s component on a missing target: %v", target.Kind, err)
		}
	}
}

func TestSQLSectionOfAnotherPage(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "sections")
	a, b := w.page(t, "page-a"), w.page(t, "page-b")
	sec, err := w.svc.CreateSection(w.ctx, w.org, b.ID, "B only")
	if err != nil {
		t.Fatal(err)
	}
	host := w.host(t, "web-1", "server")
	_, err = w.svc.CreateComponent(w.ctx, w.org, a.ID, statuspages.ComponentInput{
		DisplayName: "Web", SectionID: &sec.ID, Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: host},
	})
	if !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("component under another page's section: %v", err)
	}
}

func TestSQLDeletedHostRemovesComponents(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "cascade")
	p := w.page(t, "cascade-status")
	host, g := w.host(t, "web-1", "server"), w.group(t, "linux")
	w.component(t, p.ID, "Web", statuspages.Target{Kind: statuspages.TargetHost, HostID: host}, nil)
	w.component(t, p.ID, "Web disk", statuspages.Target{Kind: statuspages.TargetCheck, HostID: host, CheckKey: "disk"}, nil)
	w.component(t, p.ID, "Fleet", statuspages.Target{Kind: statuspages.TargetGroup, GroupID: g}, nil)
	if _, err := w.d.Pool().Exec(bg, `DELETE FROM hosts WHERE id = $1`, host); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `DELETE FROM monitoring_groups WHERE id = $1`, g); err != nil {
		t.Fatal(err)
	}
	list, err := w.svc.ListComponents(w.ctx, w.org, p.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("components after deleting their targets = %+v, %v", list, err)
	}
}

func TestStatusPagesCrossOrg(t *testing.T) {
	d := testdb.Open(t)
	a, b := newWorld(t, d, "cross-a"), newWorld(t, d, "cross-b")
	pa := a.page(t, "cross-a-status")
	hostB := b.host(t, "b-web", "server")
	// Org B's ids are not org A's: its page is not found, its host is no
	// target.
	if _, err := b.svc.GetPage(b.ctx, b.org, pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("other org's page: %v", err)
	}
	if _, err := b.svc.CreateSection(b.ctx, b.org, pa.ID, "x"); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("section on other org's page: %v", err)
	}
	_, err := a.svc.CreateComponent(a.ctx, a.org, pa.ID, statuspages.ComponentInput{
		DisplayName: "B", Target: statuspages.Target{Kind: statuspages.TargetHost, HostID: hostB},
	})
	if !errors.Is(err, statuspages.ErrInvalidInput) {
		t.Fatalf("other org's host as target: %v", err)
	}
	if _, err := b.svc.DeletePage(b.ctx, b.org, pa.ID); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("delete other org's page: %v", err)
	}
}

func TestSQLPreview(t *testing.T) {
	w := newWorld(t, testdb.Open(t), "preview")
	p := w.page(t, "preview-status")
	web, db1, laptop := w.host(t, "web-1", "server"), w.host(t, "db-1", "server"), w.host(t, "laptop", "client")
	now := time.Now()
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_host_states (org_id, host_id, state, since, evaluated_at) VALUES ($1, $2, 'warn', $3, $3), ($1, $4, 'ok', $3, $3), ($1, $5, 'crit', $3, $3)`,
		w.org, web, now, db1, laptop); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, evaluated_at) VALUES ($1, $2, 'disk', '/', 'used', 'crit', $3, $3), ($1, $2, 'disk', '/srv', 'used', 'ok', $3, $3)`,
		w.org, db1, now); err != nil {
		t.Fatal(err)
	}
	// Neither of these may darken the check (fix round 1, findings 1
	// and 2): a tuple that went unmeasured after its last judgement (the
	// check was taken off the host; the rule engine keeps the row), and a
	// per-vantage row (the host roll-up reads the combined rows only).
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, evaluated_at, unmeasured_at) VALUES ($1, $2, 'disk', '/srv', 'inodes', 'crit', $3, $3, $4)`,
		w.org, db1, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_states (org_id, host_id, check_key, item, metric, vantage, state, since, evaluated_at) VALUES ($1, $2, 'disk', '/srv', 'used', 'manager', 'crit', $3, $3)`,
		w.org, db1, now); err != nil {
		t.Fatal(err)
	}
	// A row judged again after a gap counts again.
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, evaluated_at, unmeasured_at) VALUES ($1, $2, 'disk', '/', 'inodes', 'warn', $3, $3, $4)`,
		w.org, db1, now, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	gone := w.component(t, p.ID, "Gone", statuspages.Target{Kind: statuspages.TargetCheck, HostID: web, CheckKey: "ping"}, nil)
	if _, err := w.d.Pool().Exec(bg, `INSERT INTO check_states (org_id, host_id, check_key, item, metric, state, since, evaluated_at, unmeasured_at) VALUES ($1, $2, 'ping', '', 'rtt', 'crit', $3, $3, $4)`,
		w.org, web, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	g := w.group(t, "all")
	w.groups[g] = []uuid.UUID{web, db1, laptop}
	host := w.component(t, p.ID, "Web", statuspages.Target{Kind: statuspages.TargetHost, HostID: web}, nil)
	disk := w.component(t, p.ID, "Disk", statuspages.Target{Kind: statuspages.TargetCheck, HostID: db1, CheckKey: "disk", Item: "/srv"}, nil)
	allDisks := w.component(t, p.ID, "Disks", statuspages.Target{Kind: statuspages.TargetCheck, HostID: db1, CheckKey: "disk"}, nil)
	group := w.component(t, p.ID, "All", statuspages.Target{Kind: statuspages.TargetGroup, GroupID: g}, nil)
	pv, err := w.svc.Preview(w.ctx, w.org, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]statuspages.State{
		host.ID: statuspages.StateDegraded, disk.ID: statuspages.StateOperational,
		allDisks.ID: statuspages.StateOutage, group.ID: statuspages.StateDegraded,
		gone.ID: statuspages.StateNoData,
	}
	// One state per component, in page order (fix round 1, finding 5).
	list, err := w.svc.ListComponents(w.ctx, w.org, p.ID)
	if err != nil || len(pv.Components) != len(list) {
		t.Fatalf("preview has %d components, page %d (%v)", len(pv.Components), len(list), err)
	}
	for i, c := range pv.Components {
		if c.ID != list[i].ID {
			t.Fatalf("preview order: %d is %s, page has %s", i, c.ID, list[i].ID)
		}
		if s, ok := want[c.ID]; ok && c.State != s {
			t.Errorf("component %s = %q, want %q", c.ID, c.State, s)
		}
	}
	// 5A-2's renderer and ticker reach the same state function.
	if w.svc.Evaluator() == nil {
		t.Fatal("the service exposes no evaluator")
	}
	if pv.Overall != statuspages.StateOutage {
		t.Fatalf("overall = %q", pv.Overall)
	}
}

// TestSQLComponentWriteErrors: the store tells a write's constraint
// failures apart by the constraints' own names (00161, fix round 1,
// finding 8): another page's section and a vanished target are 422, a
// vanished page 404.
func TestSQLComponentWriteErrors(t *testing.T) {
	d := testdb.Open(t)
	w := newWorld(t, d, "fk-names")
	var names []string
	rows, err := d.Pool().Query(bg, `SELECT conname FROM pg_constraint WHERE conrelid = 'status_components'::regclass AND contype = 'f' ORDER BY conname`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	rows.Close()
	want := []string{"status_components_group_fkey", "status_components_host_fkey", "status_components_org_id_fkey", "status_components_page_fkey", "status_components_section_fkey"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("foreign keys = %v, want %v", names, want)
	}

	p := w.page(t, "fk-names")
	other := w.page(t, "fk-other")
	sec, err := w.svc.CreateSection(w.ctx, w.org, other.ID, "Other")
	if err != nil {
		t.Fatal(err)
	}
	host := w.host(t, "web-1", "server")
	c := func(page uuid.UUID, section *uuid.UUID, target statuspages.Target) error {
		_, err := w.store.CreateComponent(w.ctx, statuspages.Component{
			ID: uuid.Must(uuid.NewV7()), OrgID: w.org, PageID: page, SectionID: section, DisplayName: "X", Target: target,
		})
		return err
	}
	if err := c(p.ID, &sec.ID, statuspages.Target{Kind: statuspages.TargetHost, HostID: host}); !errors.Is(err, statuspages.ErrInvalidInput) || !strings.Contains(err.Error(), "section") {
		t.Fatalf("another page's section: %v", err)
	}
	if err := c(p.ID, nil, statuspages.Target{Kind: statuspages.TargetHost, HostID: uuid.New()}); !errors.Is(err, statuspages.ErrInvalidInput) || !strings.Contains(err.Error(), "target") {
		t.Fatalf("vanished host: %v", err)
	}
	if err := c(p.ID, nil, statuspages.Target{Kind: statuspages.TargetGroup, GroupID: uuid.New()}); !errors.Is(err, statuspages.ErrInvalidInput) || !strings.Contains(err.Error(), "target") {
		t.Fatalf("vanished group: %v", err)
	}
	if err := c(uuid.New(), nil, statuspages.Target{Kind: statuspages.TargetHost, HostID: host}); !errors.Is(err, statuspages.ErrNotFound) {
		t.Fatalf("vanished page: %v", err)
	}
}
