package inventory_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/inventory"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/sshconf"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// a group tree's life in turn (testdb.QueryFailer.Sweep): a parent and a
// child group are created, given a schema, defaults and vars (some by an
// assistant, then accepted), a host is assigned with its own vars,
// everything is read back and rendered, the child moved and renamed, the
// host unassigned and both groups deleted. Each run is a fresh
// organization. Every failed statement fails its call with the cause.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	hostStore, sshStore := hosts.NewSQLStore(d), sshconf.NewSQLStore(d)
	svc := inventory.NewService(inventory.NewSQLStore(d), hostStore, sshStore, testBox())
	renderer := inventory.NewRenderer(inventory.NewSQLStore(d), hostStore, sshStore, credentials.NewSQLStore(d), testBox())
	assistant := assistantchange.Actor{UserID: uuid.Must(uuid.NewV7()), Assistant: true}
	sc := schema.Schema{Fields: []schema.Field{
		{Name: "banner", Type: schema.TypeString},
		{Name: "note", Type: schema.TypeString, Scope: schema.ScopeHost},
	}}
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		slug := "inv-sweep-" + strconv.Itoa(n)
		org, err := q.CreateOrganization(context.Background(), gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: slug})
		if err != nil {
			t.Fatal(err)
		}
		ctx := db.WithOrgScope(context.Background(), org.ID)
		zone := hosts.Zone{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"}
		if err := hostStore.CreateZone(ctx, zone); err != nil {
			t.Fatal(err)
		}
		host := hosts.Host{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "web-1", Address: "10.0.0.1", Managed: true}
		if err := hostStore.CreateHost(ctx, host); err != nil {
			t.Fatal(err)
		}
		o := org.ID
		return func() error {
			parent, err := svc.CreateGroup(ctx, o, inventory.GroupInput{Name: "all_web"})
			if err != nil {
				return err
			}
			child, err := svc.CreateGroup(ctx, o, inventory.GroupInput{Name: "web", ParentID: &parent.ID})
			if err != nil {
				return err
			}
			if child, _, err = svc.SetSchema(ctx, o, child.ID, child.Revision, sc); err != nil {
				return err
			}
			if child, err = svc.SetVarsBy(ctx, o, child.ID, child.Revision, map[string]any{"banner": "hi"}, assistant); err != nil {
				return err
			}
			if child, err = svc.AcceptVars(ctx, o, child.ID, child.Revision, []string{"banner"}); err != nil {
				return err
			}
			member, err := svc.AssignBy(ctx, o, child.ID, host.ID, map[string]any{"note": "n"}, nil, assistant)
			if err != nil {
				return err
			}
			if _, err := svc.AcceptMemberVars(ctx, o, child.ID, host.ID, member.Revision, []string{"note"}); err != nil {
				return err
			}
			if _, err := svc.GetGroup(ctx, o, child.ID); err != nil {
				return err
			}
			if _, err := svc.ListGroups(ctx, o); err != nil {
				return err
			}
			if _, err := svc.Members(ctx, o, child.ID); err != nil {
				return err
			}
			if _, err := svc.HostGroups(ctx, o, host.ID); err != nil {
				return err
			}
			if _, err := svc.ListMemberships(ctx, o); err != nil {
				return err
			}
			if _, err := svc.SecretVarNames(ctx, o, []uuid.UUID{host.ID}); err != nil {
				return err
			}
			if _, err := renderer.Preview(ctx, o, render.Scope{}); err != nil {
				return err
			}
			if child, err = svc.GetGroup(ctx, o, child.ID); err != nil {
				return err
			}
			if child, err = svc.UpdateGroupBy(ctx, o, child.ID, child.Revision, inventory.GroupPatch{Name: "web_two"}, assistant); err != nil {
				return err
			}
			if err := svc.UnassignBy(ctx, o, child.ID, host.ID, assistant); err != nil {
				return err
			}
			if err := svc.DeleteGroupBy(ctx, o, child.ID, assistant); err != nil {
				return err
			}
			return svc.DeleteGroup(ctx, o, parent.ID)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 40 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
