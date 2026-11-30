package notifyprefs_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

var bg = context.Background()

type fixture struct {
	t *testing.T
	d *db.DB
}

func (f fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.d.Pool().Exec(bg, sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) org(slug string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO organizations (id, slug, name) VALUES ($1, $2, $3)`, id, slug, "Org "+slug)
	return id
}

func (f fixture) user(email string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO users (id, email, display_name) VALUES ($1, $2, $3)`, id, email, email)
	return id
}

func (f fixture) member(org, user uuid.UUID, role string) {
	f.exec(`INSERT INTO org_memberships (org_id, user_id, role) VALUES ($1, $2, $3)`, org, user, role)
}

func (f fixture) group(org uuid.UUID, name string, priority int) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO monitoring_groups (id, org_id, name, selector, priority) VALUES ($1, $2, $3, '', $4)`, id, org, name, priority)
	return id
}

func setup(t *testing.T) (fixture, *notifyprefs.Service) {
	d := testdb.Open(t)
	return fixture{t, d}, notifyprefs.NewService(notifyprefs.NewSQLStore(d), notifyprefs.KindInApp)
}

func cellOf(t *testing.T, v notifyprefs.ScopeView, c notifyprefs.Cell) notifyprefs.CellView {
	t.Helper()
	for _, cv := range v.Cells {
		if cv.Cell == c {
			return cv
		}
	}
	t.Fatalf("no cell %v in %+v", c, v.Scope)
	return notifyprefs.CellView{}
}

// TestSQLPrefsAreThePersonsOwn: a person's cells are read back as theirs,
// another person sees none of them, inherit removes a cell, and the
// effective value names its layer (plan R3, R5).
func TestSQLPrefsAreThePersonsOwn(t *testing.T) {
	f, svc := setup(t)
	org := f.org("own")
	alice, bob := f.user("alice@example.test"), f.user("bob@example.test")
	f.member(org, alice, "operator")
	f.member(org, bob, "operator")
	warn := notifyprefs.Cell{Event: notifyprefs.EventAlertWarning, Kind: notifyprefs.KindInApp}
	if err := svc.SetCell(bg, alice, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, warn, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetCell(bg, alice, notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: org}, warn, notifyprefs.ValueOff); err != nil {
		t.Fatal(err)
	}
	doc, err := svc.Document(bg, alice)
	if err != nil {
		t.Fatal(err)
	}
	if cv := cellOf(t, doc.Person, warn); cv.Value != notifyprefs.ValueOn || !cv.Effective || cv.Source.Layer != notifyprefs.LayerUser {
		t.Fatalf("person cell = %+v", cv)
	}
	if cv := cellOf(t, doc.Orgs[0].Scope, warn); cv.Value != notifyprefs.ValueOff || cv.Effective || cv.Source.Layer != notifyprefs.LayerUserOrg {
		t.Fatalf("org cell = %+v", cv)
	}
	other, err := svc.Document(bg, bob)
	if err != nil {
		t.Fatal(err)
	}
	if cv := cellOf(t, other.Person, warn); cv.Value != notifyprefs.ValueInherit || cv.Effective {
		t.Fatalf("bob sees alice's cell: %+v", cv)
	}
	if err := svc.SetCell(bg, alice, notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: org}, warn, notifyprefs.ValueInherit); err != nil {
		t.Fatal(err)
	}
	doc, _ = svc.Document(bg, alice)
	if cv := cellOf(t, doc.Orgs[0].Scope, warn); cv.Value != notifyprefs.ValueInherit || !cv.Effective || cv.Source.Layer != notifyprefs.LayerUser {
		t.Fatalf("after inherit = %+v", cv)
	}
	// Under an organization scope the person-layer rows are out of reach.
	var n int
	if err := f.d.QueryRow(db.WithOrgScope(bg, org), `SELECT count(*) FROM personal_notify_prefs WHERE layer = 'user'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("an org scope sees %d person-layer rows", n)
	}
}

// TestSQLLeavingAnOrganizationDropsItsCells: person×org and person×group
// cells go with the membership; a deleted group takes its cells along.
func TestSQLLeavingAnOrganizationDropsItsCells(t *testing.T) {
	f, svc := setup(t)
	org := f.org("leave")
	alice := f.user("leave@example.test")
	f.member(org, alice, "viewer")
	g1, g2 := f.group(org, "web", 1), f.group(org, "db", 2)
	crit := notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindInApp}
	for _, sc := range []notifyprefs.Scope{
		{Layer: notifyprefs.LayerUserOrg, OrgID: org},
		{Layer: notifyprefs.LayerUserGroup, OrgID: org, GroupID: g1},
		{Layer: notifyprefs.LayerUserGroup, OrgID: org, GroupID: g2},
	} {
		if err := svc.SetCell(bg, alice, sc, crit, notifyprefs.ValueOff); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		var n int
		if err := f.d.Pool().QueryRow(bg, `SELECT count(*) FROM personal_notify_prefs WHERE user_id = $1`, alice).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f.exec(`DELETE FROM monitoring_groups WHERE id = $1`, g2)
	if n := count(); n != 2 {
		t.Fatalf("after deleting a group: %d cells, want 2", n)
	}
	f.exec(`DELETE FROM org_memberships WHERE org_id = $1 AND user_id = $2`, org, alice)
	if n := count(); n != 0 {
		t.Fatalf("after leaving: %d cells, want 0", n)
	}
}

// TestSQLSetCellRefusals: a cell outside the person's reach is refused.
func TestSQLSetCellRefusals(t *testing.T) {
	f, svc := setup(t)
	org, foreign := f.org("ref"), f.org("foreign")
	viewer := f.user("viewer@example.test")
	f.member(org, viewer, "viewer")
	g := f.group(org, "web", 0)
	gForeign := f.group(foreign, "web", 0)
	runReq := notifyprefs.Cell{Event: notifyprefs.EventRunRequestWaiting, Kind: notifyprefs.KindInApp}
	crit := notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindInApp}
	runs := notifyprefs.Cell{Event: notifyprefs.EventRunFailed, Kind: notifyprefs.KindInApp}
	tests := []struct {
		name  string
		scope notifyprefs.Scope
		cell  notifyprefs.Cell
		v     notifyprefs.Value
		want  error
	}{
		{"an event the role cannot get", notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: org}, runReq, notifyprefs.ValueOn, notifyprefs.ErrInvalid},
		{"an event no organization offers", notifyprefs.Scope{Layer: notifyprefs.LayerUser}, runReq, notifyprefs.ValueOn, notifyprefs.ErrInvalid},
		{"another organization", notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: foreign}, crit, notifyprefs.ValueOn, notifyprefs.ErrNotFound},
		{"another organization's group", notifyprefs.Scope{Layer: notifyprefs.LayerUserGroup, OrgID: org, GroupID: gForeign}, crit, notifyprefs.ValueOn, notifyprefs.ErrNotFound},
		{"a non-alert row per group", notifyprefs.Scope{Layer: notifyprefs.LayerUserGroup, OrgID: org, GroupID: g}, runs, notifyprefs.ValueOn, notifyprefs.ErrInvalid},
		{"an unavailable kind", notifyprefs.Scope{Layer: notifyprefs.LayerUser}, notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindEmail}, notifyprefs.ValueOn, notifyprefs.ErrUnavailable},
		{"an unknown value", notifyprefs.Scope{Layer: notifyprefs.LayerUser}, crit, "maybe", notifyprefs.ErrInvalid},
		{"an org-default layer", notifyprefs.Scope{Layer: notifyprefs.LayerOrg, OrgID: org}, crit, notifyprefs.ValueOn, notifyprefs.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := svc.SetCell(bg, viewer, tt.scope, tt.cell, tt.v); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// TestSQLSeedKeepsStoredDefaults: the seed writes every missing
// installation cell and never changes one already stored; org and
// installation defaults written for plan 4 resolve below the person.
func TestSQLSeedKeepsStoredDefaults(t *testing.T) {
	f, svc := setup(t)
	runs := notifyprefs.Cell{Event: notifyprefs.EventRunFailed, Kind: notifyprefs.KindInApp}
	if err := svc.SetInstallationDefault(bg, runs, true); err != nil {
		t.Fatal(err)
	}
	if err := svc.SeedInstallation(bg); err != nil {
		t.Fatal(err)
	}
	if err := svc.SeedInstallation(bg); err != nil {
		t.Fatal(err)
	}
	var n int
	var runsOn bool
	if err := f.d.Pool().QueryRow(bg, `SELECT count(*), bool_or(enabled) FILTER (WHERE event = 'run_failed' AND kind = 'in_app')
		FROM personal_notify_prefs WHERE layer = 'installation'`).Scan(&n, &runsOn); err != nil {
		t.Fatal(err)
	}
	if n != 21 || !runsOn {
		t.Fatalf("installation cells = %d, run_failed in app = %v", n, runsOn)
	}

	org := f.org("defaults")
	alice := f.user("defaults@example.test")
	f.member(org, alice, "viewer")
	if err := svc.SetOrgDefault(bg, org, runs, notifyprefs.ValueOff); err != nil {
		t.Fatal(err)
	}
	rules, err := notifyprefs.LoadForOrg(bg, gen.New(f.d), org)
	if err != nil {
		t.Fatal(err)
	}
	if on, src := notifyprefs.NewPrefs(rules).Effective(alice, org, nil, runs); on || src.Layer != notifyprefs.LayerOrg {
		t.Fatalf("org default: %v from %v", on, src)
	}
	if err := svc.SetOrgDefault(bg, org, runs, notifyprefs.ValueInherit); err != nil {
		t.Fatal(err)
	}
	rules, _ = notifyprefs.LoadForOrg(bg, gen.New(f.d), org)
	if on, src := notifyprefs.NewPrefs(rules).Effective(alice, org, nil, runs); !on || src.Layer != notifyprefs.LayerInstallation {
		t.Fatalf("after inherit: %v from %v", on, src)
	}
}

// TestSQLDocumentOffersWhatTheRoleAllows: a viewer is offered alert rows
// and failed runs, an operator run requests and devices as well; a group
// scope appears per monitoring group with the alert rows only.
func TestSQLDocumentOffersWhatTheRoleAllows(t *testing.T) {
	f, svc := setup(t)
	view, op := f.org("view"), f.org("op")
	alice := f.user("offers@example.test")
	f.member(view, alice, "viewer")
	f.member(op, alice, "operator")
	g := f.group(view, "web", 3)
	doc, err := svc.Document(bg, alice)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Kinds) != 3 || !doc.Kinds[0].Available || doc.Kinds[1].Available || doc.Kinds[2].Available {
		t.Fatalf("kinds = %+v", doc.Kinds)
	}
	if len(doc.Person.Events) != 7 {
		t.Fatalf("person events = %v", doc.Person.Events)
	}
	byOrg := map[uuid.UUID]notifyprefs.OrgView{}
	for _, o := range doc.Orgs {
		byOrg[o.Membership.OrgID] = o
	}
	if ev := byOrg[view].Scope.Events; len(ev) != 5 {
		t.Fatalf("viewer events = %v", ev)
	}
	if ev := byOrg[op].Scope.Events; len(ev) != 7 {
		t.Fatalf("operator events = %v", ev)
	}
	if gs := byOrg[view].Groups; len(gs) != 1 || gs[0].Group.ID != g || len(gs[0].Events) != 4 || len(gs[0].Cells) != 4 {
		t.Fatalf("groups = %+v", gs)
	}
}

// TestSQLDefaultsReadOnlyTheLayers: the defaults matrix of an
// organization reads the installation and that organization's defaults,
// never another organization's or a person's cells.
func TestSQLDefaultsReadOnlyTheLayers(t *testing.T) {
	f, svc := setup(t)
	org, other := f.org("dflt"), f.org("dflt-other")
	alice := f.user("dflt@example.test")
	f.member(org, alice, "admin")
	warn := notifyprefs.Cell{Event: notifyprefs.EventAlertWarning, Kind: notifyprefs.KindInApp}
	if _, err := svc.PutDefault(bg, other, warn, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetCell(bg, alice, notifyprefs.Scope{Layer: notifyprefs.LayerUserOrg, OrgID: org}, warn, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Defaults(bg, org)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cells {
		if c.Cell == warn && (c.Value != notifyprefs.ValueInherit || c.Effective || c.Source.Layer != notifyprefs.LayerInstallation) {
			t.Fatalf("warning cell = %+v", c)
		}
	}
	if _, err := svc.PutDefault(bg, org, warn, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	if v, err = svc.Defaults(bg, org); err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cells {
		if c.Cell == warn && (c.Value != notifyprefs.ValueOn || !c.Effective || c.Source.Layer != notifyprefs.LayerOrg) {
			t.Fatalf("warning cell after the write = %+v", c)
		}
	}
	inst, err := svc.Defaults(bg, uuid.Nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range inst.Cells {
		if c.Value == notifyprefs.ValueInherit || c.Source.Layer != notifyprefs.LayerInstallation {
			t.Fatalf("installation cell = %+v", c)
		}
	}
}

// TestDefaultsDoNotOverrideThePerson: a default is not a lock — a
// person's own cell still wins over the organization's and the
// installation's defaults (spec non-goal "forced organization settings").
func TestDefaultsDoNotOverrideThePerson(t *testing.T) {
	f, svc := setup(t)
	org := f.org("nolock")
	alice := f.user("nolock@example.test")
	f.member(org, alice, "operator")
	crit := notifyprefs.Cell{Event: notifyprefs.EventAlertCritical, Kind: notifyprefs.KindInApp}
	if err := svc.SetCell(bg, alice, notifyprefs.Scope{Layer: notifyprefs.LayerUser}, crit, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutDefault(bg, org, crit, notifyprefs.ValueOff); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutDefault(bg, uuid.Nil, crit, notifyprefs.ValueOff); err != nil {
		t.Fatal(err)
	}
	rules, err := notifyprefs.LoadForOrg(bg, gen.New(f.d), org)
	if err != nil {
		t.Fatal(err)
	}
	if on, src := notifyprefs.NewPrefs(rules).Effective(alice, org, nil, crit); !on || src.Layer != notifyprefs.LayerUser {
		t.Fatalf("person's cell under defaults: %v from %v", on, src)
	}
}

// TestSQLDefaultsUnderAnOrgScope: the organization's page is read in a
// request bound to the organization, where row-level security hides the
// installation rows (no organization); the defaults still resolve over
// them.
func TestSQLDefaultsUnderAnOrgScope(t *testing.T) {
	f, svc := setup(t)
	org := f.org("dflt-scoped")
	runs := notifyprefs.Cell{Event: notifyprefs.EventRunFailed, Kind: notifyprefs.KindInApp}
	if _, err := svc.PutDefault(bg, uuid.Nil, runs, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(bg, org)
	if _, err := svc.PutDefault(scoped, org, notifyprefs.Cell{Event: notifyprefs.EventAlertWarning, Kind: notifyprefs.KindInApp}, notifyprefs.ValueOn); err != nil {
		t.Fatal(err)
	}
	v, err := svc.Defaults(scoped, org)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cells {
		switch c.Cell.Event {
		case notifyprefs.EventRunFailed:
			if c.Value != notifyprefs.ValueInherit || !c.Effective || c.Source.Layer != notifyprefs.LayerInstallation {
				t.Fatalf("run_failed under the org scope = %+v", c)
			}
		case notifyprefs.EventAlertWarning:
			if c.Value != notifyprefs.ValueOn || c.Source.Layer != notifyprefs.LayerOrg {
				t.Fatalf("alert_warning under the org scope = %+v", c)
			}
		}
	}
}

// TestSQLStoreDefaultsReadsOnlyTheTwoLayers pins the store boundary the
// resolved view cannot see (review 4.44d, finding 1): the defaults read
// returns the installation rows and the asked organization's default
// rows, never another organization's defaults nor any person's cells —
// under the organization's request scope and unscoped alike (the
// installation page runs unscoped, where row-level security admits
// everything and only the query's own filter holds).
func TestSQLStoreDefaultsReadsOnlyTheTwoLayers(t *testing.T) {
	f, _ := setup(t)
	org, other := f.org("narrow"), f.org("narrow-other")
	alice := f.user("narrow@example.test")
	f.member(org, alice, "admin")
	g := f.group(org, "web", 1)
	ins := `INSERT INTO personal_notify_prefs (layer, org_id, user_id, group_id, event, kind, enabled) VALUES ($1, $2, $3, $4, $5, 'in_app', true)`
	f.exec(ins, "installation", nil, nil, nil, "run_failed")
	f.exec(ins, "installation", nil, nil, nil, "alert_warning")
	f.exec(ins, "org", org, nil, nil, "alert_critical")
	f.exec(ins, "org", other, nil, nil, "alert_critical")
	f.exec(ins, "org", other, nil, nil, "run_failed")
	f.exec(ins, "user", nil, alice, nil, "alert_critical")
	f.exec(ins, "user_org", org, alice, nil, "alert_critical")
	f.exec(ins, "user_group", org, alice, g, "alert_critical")
	store := notifyprefs.NewSQLStore(f.d)

	for name, tc := range map[string]struct {
		ctx       context.Context
		org       uuid.UUID
		wantOrg   int
		wantTotal int
	}{
		"the organization's page, scoped": {db.WithOrgScope(bg, org), org, 1, 3},
		"an organization, unscoped":       {bg, org, 1, 3},
		"the installation page":           {bg, uuid.Nil, 0, 2},
	} {
		t.Run(name, func(t *testing.T) {
			rules, err := store.Defaults(tc.ctx, tc.org)
			if err != nil {
				t.Fatal(err)
			}
			orgRows := 0
			for _, r := range rules {
				switch {
				case r.Layer == notifyprefs.LayerInstallation && r.OrgID == uuid.Nil && r.UserID == uuid.Nil:
				case r.Layer == notifyprefs.LayerOrg && r.OrgID == tc.org && r.UserID == uuid.Nil:
					orgRows++
				default:
					t.Fatalf("a row outside the two layers came back: %+v", r)
				}
			}
			if orgRows != tc.wantOrg || len(rules) != tc.wantTotal {
				t.Fatalf("rules = %+v, want %d in total, %d of the organization", rules, tc.wantTotal, tc.wantOrg)
			}
		})
	}
}
