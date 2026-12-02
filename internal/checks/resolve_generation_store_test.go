package checks_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// resolveWorld is one organization holding one of every input the resolve
// reads (backlog 3.19): a monitored host with a manual and a fact tag, a
// monitoring group, an organization-bound definition, a group-bound one and
// a projection of a shared definition.
type resolveWorld struct {
	d                *db.DB
	st               *checks.SQLStore
	q                *gen.Queries
	org, zone, host  uuid.UUID
	group, def, gdef uuid.UUID
	shared, otherOrg uuid.UUID
	scoped           context.Context
}

func newResolveWorld(t *testing.T, d *db.DB, slug string) *resolveWorld {
	t.Helper()
	w := &resolveWorld{d: d, st: checks.NewSQLStore(d), q: gen.New(d.Pool())}
	w.org = seedOrg(t, d, slug)
	w.otherOrg = seedOrg(t, d, slug+"-other")
	w.scoped = db.WithOrgScope(ctx, w.org)
	zone, err := w.q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Slug: slug, Name: slug})
	if err != nil {
		t.Fatal(err)
	}
	w.zone = zone.ID
	host, err := w.q.CreateHost(ctx, gen.CreateHostParams{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, ZoneID: w.zone, Name: slug, Facts: []byte(`{}`), Monitored: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	w.host = host.ID
	if err := w.q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: w.host, OrgID: w.org, Key: "role", Value: "web", Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := w.q.UpsertFactTag(ctx, gen.UpsertFactTagParams{HostID: w.host, OrgID: w.org, Key: "os", Value: "linux"}); err != nil {
		t.Fatal(err)
	}
	g, err := w.st.Create(w.scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "web", Selector: "role=web", Priority: 1})
	if err != nil {
		t.Fatal(err)
	}
	w.group = g.ID
	def, err := w.st.CreateDefinition(w.scoped, orgDefinition(w.org, "cpu"))
	if err != nil {
		t.Fatal(err)
	}
	w.def = def.ID
	gd := orgDefinition(w.org, "cpu-web")
	gd.BindingKind, gd.GroupID = checks.BindingGroup, &w.group
	gdef, err := w.st.CreateDefinition(w.scoped, gd)
	if err != nil {
		t.Fatal(err)
	}
	w.gdef = gdef.ID
	w.shared = uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO shared_check_definitions (id, key, plugin, interval_seconds) VALUES ($1, $2, 'cpu', 60)`,
		w.shared, "shared-"+slug); err != nil {
		t.Fatal(err)
	}
	if err := w.q.InsertProjectedCheckDefinition(ctx, gen.InsertProjectedCheckDefinitionParams{
		ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Key: "shared-" + slug, Plugin: "cpu", Params: []byte(`{}`),
		IntervalSeconds: 60, SharedDefinitionID: pgtype.UUID{Bytes: w.shared, Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *resolveWorld) generation(t *testing.T, org uuid.UUID) uuid.UUID {
	t.Helper()
	g, err := w.st.ResolveGeneration(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func (w *resolveWorld) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := w.d.Pool().Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func (w *resolveWorld) definition(t *testing.T, id uuid.UUID) checks.Definition {
	t.Helper()
	d, err := w.st.GetDefinition(w.scoped, w.org, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func boolPtr(b bool) *bool { return &b }

// TestResolveGenerationMovesOnEveryInputWrite (backlog 3.19, R9): every
// write to what ResolveHost reads — definitions, shared definitions'
// projections, monitoring groups, host tags of both sources, hosts and
// their monitored flag — replaces the organization's resolve generation,
// in the writing statement's transaction, through the statements the
// product writes with.
func TestResolveGenerationMovesOnEveryInputWrite(t *testing.T) {
	d := testdb.Open(t)
	cases := []struct {
		name  string
		write func(t *testing.T, w *resolveWorld)
	}{
		{"definition created", func(t *testing.T, w *resolveWorld) {
			if _, err := w.st.CreateDefinition(w.scoped, orgDefinition(w.org, "mem")); err != nil {
				t.Fatal(err)
			}
		}},
		{"definition params changed", func(t *testing.T, w *resolveWorld) {
			def := w.definition(t, w.def)
			def.Params = map[string]any{"percpu": true}
			if _, err := w.st.UpdateDefinition(w.scoped, def); err != nil {
				t.Fatal(err)
			}
		}},
		{"definition interval changed", func(t *testing.T, w *resolveWorld) {
			def := w.definition(t, w.def)
			def.Interval = 2 * time.Minute
			if _, err := w.st.UpdateDefinition(w.scoped, def); err != nil {
				t.Fatal(err)
			}
		}},
		{"definition disabled", func(t *testing.T, w *resolveWorld) {
			def := w.definition(t, w.def)
			def.Enabled = false
			if _, err := w.st.UpdateDefinition(w.scoped, def); err != nil {
				t.Fatal(err)
			}
		}},
		{"definition rebound to the host", func(t *testing.T, w *resolveWorld) {
			def := w.definition(t, w.def)
			def.BindingKind, def.HostID = checks.BindingHost, &w.host
			if _, err := w.st.UpdateDefinition(w.scoped, def); err != nil {
				t.Fatal(err)
			}
		}},
		{"definition deleted", func(t *testing.T, w *resolveWorld) {
			if err := w.st.DeleteDefinition(w.scoped, w.org, w.def); err != nil {
				t.Fatal(err)
			}
		}},
		{"shared definition projected", func(t *testing.T, w *resolveWorld) {
			other := uuid.Must(uuid.NewV7())
			w.exec(t, `INSERT INTO shared_check_definitions (id, key, plugin, interval_seconds) VALUES ($1, $2, 'cpu', 60)`, other, "shared-2-"+w.org.String())
			if err := w.q.InsertProjectedCheckDefinition(ctx, gen.InsertProjectedCheckDefinitionParams{
				ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Key: "shared-2", Plugin: "cpu", Params: []byte(`{}`),
				IntervalSeconds: 60, SharedDefinitionID: pgtype.UUID{Bytes: other, Valid: true},
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"shared definition edited", func(t *testing.T, w *resolveWorld) {
			if _, err := w.q.UpdateProjectedCheckDefinition(ctx, gen.UpdateProjectedCheckDefinitionParams{
				Key: "shared-edited", Plugin: "cpu", Params: []byte(`{}`), IntervalSeconds: 120,
				OrgID: w.org, SharedDefinitionID: w.shared,
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"shared definition removed", func(t *testing.T, w *resolveWorld) {
			if _, err := w.q.DeleteProjectedCheckDefinition(ctx, gen.DeleteProjectedCheckDefinitionParams{
				OrgID: w.org, SharedDefinitionID: w.shared,
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"monitoring group created", func(t *testing.T, w *resolveWorld) {
			if _, err := w.st.Create(w.scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "db", Selector: "role=db"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"monitoring group selector changed", func(t *testing.T, w *resolveWorld) {
			if _, err := w.st.Update(w.scoped, checks.Group{ID: w.group, OrgID: w.org, Name: "web", Selector: "role=web and os=linux", Priority: 1}); err != nil {
				t.Fatal(err)
			}
		}},
		{"monitoring group priority changed", func(t *testing.T, w *resolveWorld) {
			if _, err := w.st.Update(w.scoped, checks.Group{ID: w.group, OrgID: w.org, Name: "web", Selector: "role=web", Priority: 5}); err != nil {
				t.Fatal(err)
			}
		}},
		{"monitoring group deleted", func(t *testing.T, w *resolveWorld) {
			// Its bound definition goes first, as the service does.
			if err := w.st.DeleteDefinition(w.scoped, w.org, w.gdef); err != nil {
				t.Fatal(err)
			}
			before := w.generation(t, w.org)
			if err := w.st.Delete(w.scoped, w.org, w.group); err != nil {
				t.Fatal(err)
			}
			if w.generation(t, w.org) == before {
				t.Fatal("deleting the group alone left the generation")
			}
		}},
		{"manual tags replaced", func(t *testing.T, w *resolveWorld) {
			if err := w.q.DeleteManualHostTags(ctx, gen.DeleteManualHostTagsParams{OrgID: w.org, HostID: w.host}); err != nil {
				t.Fatal(err)
			}
			if err := w.q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: w.host, OrgID: w.org, Key: "role", Value: "db", Source: "manual"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"manual tags removed", func(t *testing.T, w *resolveWorld) {
			if err := w.q.DeleteManualHostTags(ctx, gen.DeleteManualHostTagsParams{OrgID: w.org, HostID: w.host}); err != nil {
				t.Fatal(err)
			}
		}},
		{"fact tag changed", func(t *testing.T, w *resolveWorld) {
			if err := w.q.UpsertFactTag(ctx, gen.UpsertFactTagParams{HostID: w.host, OrgID: w.org, Key: "os", Value: "windows"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"fact tag added", func(t *testing.T, w *resolveWorld) {
			if err := w.q.UpsertFactTag(ctx, gen.UpsertFactTagParams{HostID: w.host, OrgID: w.org, Key: "arch", Value: "arm64"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"host created", func(t *testing.T, w *resolveWorld) {
			if _, err := w.q.CreateHost(ctx, gen.CreateHostParams{
				ID: uuid.Must(uuid.NewV7()), OrgID: w.org, ZoneID: w.zone, Name: "second", Facts: []byte(`{}`),
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"host unmonitored", func(t *testing.T, w *resolveWorld) {
			if _, err := w.q.PatchHostCapabilities(ctx, gen.PatchHostCapabilitiesParams{ID: w.host, OrgID: w.org, Monitored: boolPtr(false)}); err != nil {
				t.Fatal(err)
			}
		}},
		{"host monitored flag edited", func(t *testing.T, w *resolveWorld) {
			if _, err := w.q.UpdateHost(ctx, gen.UpdateHostParams{
				ID: w.host, OrgID: w.org, ZoneID: w.zone, Name: "renamed", Monitored: false, Revision: 1,
			}); err != nil {
				t.Fatal(err)
			}
		}},
		// A selector reads host.kind (backlog 3.59, migration 00145).
		{"host kind changed", func(t *testing.T, w *resolveWorld) {
			client := "client"
			if _, err := w.q.UpdateHost(ctx, gen.UpdateHostParams{
				ID: w.host, OrgID: w.org, ZoneID: w.zone, Name: "gen-kind", Monitored: true, Kind: &client, Revision: 1,
			}); err != nil {
				t.Fatal(err)
			}
		}},
		// A group's manual entries (backlog 4.1, migration 00147).
		{"group member added", func(t *testing.T, w *resolveWorld) {
			if _, _, err := w.st.SetGroupMember(w.scoped, checks.GroupMember{OrgID: w.org, GroupID: w.group, HostID: w.host, Mode: checks.MemberAdded}); err != nil {
				t.Fatal(err)
			}
		}},
		{"group member flipped to excluded", func(t *testing.T, w *resolveWorld) {
			if _, _, err := w.st.SetGroupMember(w.scoped, checks.GroupMember{OrgID: w.org, GroupID: w.group, HostID: w.host, Mode: checks.MemberAdded}); err != nil {
				t.Fatal(err)
			}
			before := w.generation(t, w.org)
			if _, _, err := w.st.SetGroupMember(w.scoped, checks.GroupMember{OrgID: w.org, GroupID: w.group, HostID: w.host, Mode: checks.MemberExcluded}); err != nil {
				t.Fatal(err)
			}
			if w.generation(t, w.org) == before {
				t.Fatal("flipping the entry to excluded left the generation")
			}
		}},
		{"group member removed", func(t *testing.T, w *resolveWorld) {
			if _, _, err := w.st.SetGroupMember(w.scoped, checks.GroupMember{OrgID: w.org, GroupID: w.group, HostID: w.host, Mode: checks.MemberExcluded}); err != nil {
				t.Fatal(err)
			}
			before := w.generation(t, w.org)
			if err := w.st.DeleteGroupMember(w.scoped, w.org, w.group, w.host); err != nil {
				t.Fatal(err)
			}
			if w.generation(t, w.org) == before {
				t.Fatal("removing the entry left the generation")
			}
		}},
		{"host deleted with its tags", func(t *testing.T, w *resolveWorld) {
			if _, err := w.q.DeleteHost(ctx, gen.DeleteHostParams{ID: w.host, OrgID: w.org}); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newResolveWorld(t, d, "gen-"+string(rune('a'+i)))
			before, other := w.generation(t, w.org), w.generation(t, w.otherOrg)
			tc.write(t, w)
			if w.generation(t, w.org) == before {
				t.Fatalf("%s left the organization's resolve generation unchanged", tc.name)
			}
			if w.generation(t, w.otherOrg) != other {
				t.Fatalf("%s moved another organization's resolve generation", tc.name)
			}
		})
	}
}

// TestResolveGenerationIgnoresWritesThatAreNotInputs: writes the resolve
// does not read leave the generation alone, so the heartbeat cache
// survives them — above all the fact tags every facts push rewrites with
// the value they already hold.
func TestResolveGenerationIgnoresWritesThatAreNotInputs(t *testing.T) {
	d := testdb.Open(t)
	w := newResolveWorld(t, d, "gen-quiet")
	before := w.generation(t, w.org)
	if err := w.q.UpsertFactTag(ctx, gen.UpsertFactTagParams{HostID: w.host, OrgID: w.org, Key: "os", Value: "linux"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.q.UpsertHostFacts(ctx, gen.UpsertHostFactsParams{HostID: w.host, OrgID: w.org, Facts: []byte(`{"os":"linux"}`), MaxKeys: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.q.BumpHostRevision(ctx, gen.BumpHostRevisionParams{ID: w.host, OrgID: w.org}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.q.UpdateHost(ctx, gen.UpdateHostParams{
		ID: w.host, OrgID: w.org, ZoneID: w.zone, Name: "renamed", Address: "10.0.0.9", Monitored: true, Revision: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.q.PatchHostCapabilities(ctx, gen.PatchHostCapabilitiesParams{ID: w.host, OrgID: w.org, Managed: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	if got := w.generation(t, w.org); got != before {
		t.Fatal("a write the resolve does not read moved the resolve generation")
	}
}

// TestResolveGenerationMovesOncePerTransaction (backlog 3.19 review M4): a
// transaction writing many resolve inputs of one organization replaces its
// token once, with its first such write, not once per row; another
// organization written in the same transaction gets its own fresh token.
func TestResolveGenerationMovesOncePerTransaction(t *testing.T) {
	d := testdb.Open(t)
	w := newResolveWorld(t, d, "gen-once")
	before, otherBefore := w.generation(t, w.org), w.generation(t, w.otherOrg)
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	token := func(org uuid.UUID) uuid.UUID {
		t.Helper()
		var g uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT check_resolve_generation FROM organizations WHERE id = $1`, org).Scan(&g); err != nil {
			t.Fatal(err)
		}
		return g
	}
	versions := func() int {
		t.Helper()
		// Every UPDATE of the row leaves a dead version behind in this
		// transaction; xmin and ctid alone cannot count them, the
		// statistics of this backend can.
		var n int
		if err := tx.QueryRow(ctx, `SELECT n_tup_upd FROM pg_stat_xact_user_tables WHERE relname = 'organizations'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	q := gen.New(tx)
	if err := q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: w.host, OrgID: w.org, Key: "tier", Value: "1", Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	first, updates := token(w.org), versions()
	if first == before {
		t.Fatal("the first write left the token")
	}
	for i := range 20 {
		if err := q.InsertHostTag(ctx, gen.InsertHostTagParams{HostID: w.host, OrgID: w.org, Key: "k" + string(rune('a'+i)), Value: "v", Source: "manual"}); err != nil {
			t.Fatal(err)
		}
	}
	if token(w.org) != first || versions() != updates {
		t.Fatalf("twenty more writes in the transaction updated the organization %d more times", versions()-updates)
	}
	if _, err := q.CreateZone(ctx, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: w.otherOrg, Slug: "z", Name: "z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateHost(ctx, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: w.otherOrg, ZoneID: zoneOf(t, tx, w.otherOrg), Name: "o", Facts: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if token(w.otherOrg) == otherBefore {
		t.Fatal("a write to another organization in the same transaction left its token")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if w.generation(t, w.org) != first {
		t.Fatal("the committed token is not the one the transaction's first write set")
	}
}

func zoneOf(t *testing.T, tx pgx.Tx, org uuid.UUID) uuid.UUID {
	t.Helper()
	var z uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM zones WHERE org_id = $1 LIMIT 1`, org).Scan(&z); err != nil {
		t.Fatal(err)
	}
	return z
}

// TestResolveGenerationIgnoresAnUnchangedGroupMember (backlog 4.1): setting
// a host's entry to the mode it already has rewrites nothing the resolve
// reads, so the token stays.
func TestResolveGenerationIgnoresAnUnchangedGroupMember(t *testing.T) {
	d := testdb.Open(t)
	w := newResolveWorld(t, d, "gen-member-quiet")
	m := checks.GroupMember{OrgID: w.org, GroupID: w.group, HostID: w.host, Mode: checks.MemberAdded}
	if _, _, err := w.st.SetGroupMember(w.scoped, m); err != nil {
		t.Fatal(err)
	}
	before := w.generation(t, w.org)
	if _, _, err := w.st.SetGroupMember(w.scoped, m); err != nil {
		t.Fatal(err)
	}
	if w.generation(t, w.org) != before {
		t.Fatal("re-setting an unchanged entry moved the resolve generation")
	}
}

// TestResolveGenerationMovesOnTreeWrites (backlog 4.1a, R5): setting a
// group's parent, changing its mode and deleting a group with children
// (whose re-parenting is an UPDATE of its own) each replace the
// organization's resolve generation — 00143's row triggers cover the new
// columns.
func TestResolveGenerationMovesOnTreeWrites(t *testing.T) {
	d := testdb.Open(t)
	child := func(t *testing.T, w *resolveWorld) checks.Group {
		t.Helper()
		g, err := w.st.Create(w.scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "child", Selector: "role=web"})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	cases := []struct {
		name  string
		write func(t *testing.T, w *resolveWorld)
	}{
		{"parent set", func(t *testing.T, w *resolveWorld) {
			g := child(t, w)
			before := w.generation(t, w.org)
			g.ParentID, g.Mode = &w.group, checks.ModeWithinParent
			if _, err := w.st.Update(w.scoped, g); err != nil {
				t.Fatal(err)
			}
			if w.generation(t, w.org) == before {
				t.Fatal("setting the parent left the generation")
			}
		}},
		{"mode changed", func(t *testing.T, w *resolveWorld) {
			g := child(t, w)
			g.ParentID, g.Mode = &w.group, checks.ModeWithinParent
			if _, err := w.st.Update(w.scoped, g); err != nil {
				t.Fatal(err)
			}
			before := w.generation(t, w.org)
			g.Mode = checks.ModeIndependent
			if _, err := w.st.Update(w.scoped, g); err != nil {
				t.Fatal(err)
			}
			if w.generation(t, w.org) == before {
				t.Fatal("changing the mode left the generation")
			}
		}},
		{"group with children deleted", func(t *testing.T, w *resolveWorld) {
			parent := child(t, w)
			g, err := w.st.Create(w.scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: w.org, Name: "grandchild", ParentID: &parent.ID, Mode: checks.ModeIndependent})
			if err != nil {
				t.Fatal(err)
			}
			if err := w.st.Delete(w.scoped, w.org, parent.ID); err != nil {
				t.Fatal(err)
			}
			moved, err := w.st.List(w.scoped, w.org)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range moved {
				if m.ID == g.ID && m.ParentID != nil {
					t.Fatalf("grandchild still has a parent: %+v", m)
				}
			}
		}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newResolveWorld(t, d, "gen-tree-"+string(rune('a'+i)))
			before, other := w.generation(t, w.org), w.generation(t, w.otherOrg)
			tc.write(t, w)
			if w.generation(t, w.org) == before {
				t.Fatalf("%s left the organization's resolve generation unchanged", tc.name)
			}
			if w.generation(t, w.otherOrg) != other {
				t.Fatalf("%s moved another organization's resolve generation", tc.name)
			}
		})
	}
}
