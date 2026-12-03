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

// TestSQLStoreSurfacesDatabaseFailures: a failed read is an error, never
// an empty list or the default route.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	store := hosts.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"CreateZone", "", func() error { return store.CreateZone(dead, hosts.Zone{ID: id, OrgID: org, Slug: "x", Name: "x"}) }},
		{"ListZones", "", func() error { _, err := store.ListZones(dead, org); return err }},
		{"DeleteHost", "", func() error { return store.DeleteHost(dead, org, id) }},
		{"ListHosts", "", func() error { _, _, err := store.ListHosts(dead, org, hosts.ListFilter{}, "", 10); return err }},
		{"ListHostsPage", "", func() error {
			_, _, err := store.ListHostsPage(dead, org, hosts.ListFilter{}, paging.Page{Sort: hosts.SortName, Size: 25, Number: 1})
			return err
		}},
		{"ListHostsPage sorted", "", func() error {
			_, _, err := store.ListHostsPage(dead, org, hosts.ListFilter{}, paging.Page{Sort: hosts.SortZone, Desc: true, Size: 25, Number: 1})
			return err
		}},
		{"ActiveRuns", "", func() error { _, err := store.ActiveRuns(dead, org, []uuid.UUID{id}); return err }},
		{"GetHostForUpdate", "get host for update: ", func() error { _, err := store.GetHostForUpdate(dead, org, id); return err }},
		{"GetRoute", "get host route: ", func() error { _, err := store.GetRoute(dead, org, id); return err }},
		{"GetJump", "get host jump host: ", func() error { _, err := store.GetJump(dead, org, id); return err }},
		{"ListScopeHosts", "", func() error { _, err := store.ListScopeHosts(dead, org); return err }},
		{"ListAllHosts", "", func() error { _, err := store.ListAllHosts(dead, org); return err }},
		{"ListHostsByIDs", "", func() error { _, err := store.ListHostsByIDs(dead, org, []uuid.UUID{id}); return err }},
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
