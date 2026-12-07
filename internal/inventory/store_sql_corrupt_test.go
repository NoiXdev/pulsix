package inventory_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/inventory"
)

// TestSQLStoreRefusesRowsItCannotRead: a group whose stored schema or
// values, or a membership whose stored values, no longer decode fails the
// reads naming what it could not decode, instead of a group or member
// with holes; a group stored with no schema fields or values reads back
// with empty ones.
func TestSQLStoreRefusesRowsItCannotRead(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	store := inventory.NewSQLStore(d)
	o, err := q.CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "inv-corrupt", Name: "inv-corrupt"})
	if err != nil {
		t.Fatal(err)
	}
	org := o.ID
	hostStore := hosts.NewSQLStore(d)
	zone := uuid.Must(uuid.NewV7())
	if err := hostStore.CreateZone(ctx, hosts.Zone{ID: zone, OrgID: org, Slug: "fra", Name: "fra"}); err != nil {
		t.Fatal(err)
	}
	host := uuid.Must(uuid.NewV7())
	if err := hostStore.CreateHost(ctx, hosts.Host{ID: host, OrgID: org, ZoneID: zone, Name: "web", Managed: true, Facts: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	g, err := store.CreateGroup(ctx, inventory.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if g.Vars == nil || g.Schema.Fields == nil {
		t.Fatalf("a group without schema or values = %+v, want empty ones, never nil", g)
	}
	if _, _, err := store.PutMembership(ctx, inventory.Membership{GroupID: g.ID, HostID: host, OrgID: org}); err != nil {
		t.Fatal(err)
	}

	restore := func() {
		if _, err := d.Pool().Exec(ctx, `UPDATE inventory_groups SET schema = '{"fields":[]}'::jsonb, vars = '{}'::jsonb WHERE id = $1`, g.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Pool().Exec(ctx, `UPDATE inventory_memberships SET vars = '{}'::jsonb WHERE group_id = $1`, g.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, sql, want string
		reads           map[string]func() error
	}{
		{"group schema", `UPDATE inventory_groups SET schema = '"x"'::jsonb WHERE id = $1`, "decode schema of group ", map[string]func() error{
			"GetGroup":   func() error { _, err := store.GetGroup(ctx, org, g.ID); return err },
			"ListGroups": func() error { _, err := store.ListGroups(ctx, org); return err },
		}},
		{"group values", `UPDATE inventory_groups SET vars = '"x"'::jsonb WHERE id = $1`, "decode vars of group ", map[string]func() error{
			"GetGroup": func() error { _, err := store.GetGroup(ctx, org, g.ID); return err },
		}},
		{"membership values", `UPDATE inventory_memberships SET vars = '"x"'::jsonb WHERE group_id = $1`, "decode membership vars: ", map[string]func() error{
			"ListMemberships":     func() error { _, err := store.ListMemberships(ctx, org); return err },
			"ListGroupMembers":    func() error { _, err := store.ListGroupMembers(ctx, org, g.ID); return err },
			"ListHostMemberships": func() error { _, err := store.ListHostMemberships(ctx, org, host); return err },
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := d.Pool().Exec(ctx, c.sql, g.ID); err != nil {
				t.Fatal(err)
			}
			defer restore()
			for name, read := range c.reads {
				if err := read(); err == nil || !strings.HasPrefix(err.Error(), c.want) {
					t.Errorf("%s = %v, want %q", name, err, c.want)
				}
			}
		})
	}
}
