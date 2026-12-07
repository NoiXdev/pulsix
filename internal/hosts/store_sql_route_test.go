package hosts_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/hosts/selector"
	"github.com/noixdev/pulsix/internal/paging"
)

// TestSQLStoreRouteAndJump: a host without SSH settings reads as the
// defaults (port 22, the zone's jump host); with settings, the user,
// port, the credential's and the jump host's names.
func TestSQLStoreRouteAndJump(t *testing.T) {
	d := testdb.Open(t)
	store := hosts.NewSQLStore(d)
	org := seedOrg(t, gen.New(d.Pool()), "hosts-route")
	zone := seedZone(t, store, org, "fra")
	plain := hosts.Host{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone.ID, Name: "plain", Address: "10.0.0.1"}
	routed := hosts.Host{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone.ID, Name: "routed", Address: "10.0.0.2", Managed: true}
	for _, h := range []hosts.Host{plain, routed} {
		if err := store.CreateHost(ctx, h); err != nil {
			t.Fatal(err)
		}
	}

	if r, err := store.GetRoute(ctx, org, plain.ID); err != nil || r != (hosts.Route{Port: 22, JumpMode: "inherit"}) {
		t.Fatalf("GetRoute(plain) = %+v, %v; want the defaults", r, err)
	}
	if j, err := store.GetJump(ctx, org, plain.ID); err != nil || j.Mode != "inherit" || j.BastionID != nil {
		t.Fatalf("GetJump(plain) = %+v, %v; want inherit", j, err)
	}

	scoped := db.WithOrgScope(ctx, org)
	cred, bastion := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO credentials (id, org_id, name, kind, secret) VALUES ($1, $2, 'deploy-key', 'ssh_key', '\x01')`, []any{cred, org}},
		{`INSERT INTO bastions (id, org_id, name, address, username) VALUES ($1, $2, 'jump-fra', '192.0.2.1', 'jump')`, []any{bastion, org}},
		{`INSERT INTO host_ssh (host_id, org_id, username, port, credential_id, bastion_mode, bastion_id) VALUES ($1, $2, 'deploy', 2222, $3, 'explicit', $4)`, []any{routed.ID, org, cred, bastion}},
	} {
		if _, err := d.Exec(scoped, stmt.sql, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	want := hosts.Route{User: "deploy", Port: 2222, Credential: "deploy-key", JumpMode: "explicit", JumpHost: "jump-fra"}
	if r, err := store.GetRoute(ctx, org, routed.ID); err != nil || r != want {
		t.Fatalf("GetRoute(routed) = %+v, %v; want %+v", r, err, want)
	}
	if j, err := store.GetJump(ctx, org, routed.ID); err != nil || j.Mode != "explicit" || j.BastionID == nil || *j.BastionID != bastion {
		t.Fatalf("GetJump(routed) = %+v, %v; want the explicit jump host", j, err)
	}

	scope, err := store.ListScopeHosts(ctx, org)
	if err != nil || len(scope) != 2 || scope[0].Name != "plain" || scope[1].Name != "routed" || !scope[1].Managed || scope[0].ZoneID != zone.ID {
		t.Fatalf("ListScopeHosts() = %+v, %v; want both hosts by name with zone and managed flag", scope, err)
	}

	if _, err := store.GetHostForUpdate(ctx, org, uuid.Must(uuid.NewV7())); !errors.Is(err, hosts.ErrNotFound) {
		t.Fatalf("GetHostForUpdate(unknown) = %v, want ErrNotFound", err)
	}
	orphans, err := store.OrgsWithoutDefaultZone(ctx)
	if err != nil || len(orphans) != 1 || orphans[0] != org {
		t.Fatalf("OrgsWithoutDefaultZone() = %v, %v; want the organization with only a fra zone", orphans, err)
	}
}

// TestSQLStoreSurfacesDatabaseFailures: a failed read is an error wrapped
// with what the store did, never an empty list or the default route.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	store := hosts.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name string
		want string // the store's own wrap prefix
		call func() error
	}{
		{"CreateZone", "create zone: ", func() error { return store.CreateZone(dead, hosts.Zone{ID: id, OrgID: org, Slug: "x", Name: "x"}) }},
		{"ListZones", "list zones: ", func() error { _, err := store.ListZones(dead, org); return err }},
		{"DeleteHost", "delete host: ", func() error { return store.DeleteHost(dead, org, id) }},
		{"ListHosts", "list hosts: ", func() error { _, _, err := store.ListHosts(dead, org, hosts.ListFilter{}, "", 10); return err }},
		{"ListHostsPage", "list hosts: ", func() error {
			_, _, err := store.ListHostsPage(dead, org, hosts.ListFilter{}, paging.Page{Sort: hosts.SortName, Size: 25, Number: 1})
			return err
		}},
		{"ListHostsPage sorted", "list hosts: ", func() error {
			_, _, err := store.ListHostsPage(dead, org, hosts.ListFilter{}, paging.Page{Sort: hosts.SortZone, Desc: true, Size: 25, Number: 1})
			return err
		}},
		{"ActiveRuns", "count active runs: ", func() error { _, err := store.ActiveRuns(dead, org, []uuid.UUID{id}); return err }},
		{"GetHostForUpdate", "get host for update: ", func() error { _, err := store.GetHostForUpdate(dead, org, id); return err }},
		{"GetRoute", "get host route: ", func() error { _, err := store.GetRoute(dead, org, id); return err }},
		{"GetJump", "get host jump host: ", func() error { _, err := store.GetJump(dead, org, id); return err }},
		{"ListScopeHosts", "list scope hosts: ", func() error { _, err := store.ListScopeHosts(dead, org); return err }},
		{"ListAllHosts", "list all hosts: ", func() error { _, err := store.ListAllHosts(dead, org); return err }},
		{"ListHostsByIDs", "list hosts by id: ", func() error { _, err := store.ListHostsByIDs(dead, org, []uuid.UUID{id}); return err }},
		{"GetZone", "get zone: ", func() error { _, err := store.GetZone(dead, org, id); return err }},
		{"GetHost", "get host: ", func() error { _, err := store.GetHost(dead, org, id); return err }},
		{"PatchCapabilities", "patch host capabilities: ", func() error {
			_, err := store.PatchCapabilities(dead, org, id, nil, nil)
			return err
		}},
		{"OrgsWithoutDefaultZone", "list organizations without a default zone: ", func() error {
			_, err := store.OrgsWithoutDefaultZone(dead)
			return err
		}},
		{"ListHostTags", "list host tags: ", func() error { _, err := store.ListHostTags(dead, org, id); return err }},
		{"ListTagKeyValueCounts", "count tag values: ", func() error { _, err := store.ListTagKeyValueCounts(dead, org); return err }},
		{"QueryHosts", "query hosts: ", func() error { _, err := store.QueryHosts(dead, org, selector.Selector{}); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}

// TestSQLStoreNamesTheFailingCount: a page whose rows are read but whose
// total cannot be counted fails with the count's context.
func TestSQLStoreNamesTheFailingCount(t *testing.T) {
	failer := &testdb.QueryFailer{}
	store := hosts.NewSQLStore(testdb.OpenTraced(t, failer))
	failer.Fail("CountHosts", 1)
	_, _, err := store.ListHostsPage(ctx, uuid.Must(uuid.NewV7()), hosts.ListFilter{}, paging.Page{Sort: hosts.SortName, Size: 25, Number: 1})
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "count hosts: ") {
		t.Fatalf("err = %v, want context.Canceled behind %q", err, "count hosts: ")
	}
}
