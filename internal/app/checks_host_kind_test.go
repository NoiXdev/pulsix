package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestMonitoringGroupSelectsByHostKind (backlog 3.59) drives a monitoring
// group's selector through the production matcher with real hosts: a
// written host.kind selector resolves to exactly the hosts of that kind,
// an unknown kind or another host. field is refused when the group is
// saved, and a group stored before host fields existed, whose selector
// names a tag under host., still resolves instead of failing the
// organization's resolve.
func TestMonitoringGroupSelectsByHostKind(t *testing.T) {
	ctx := context.Background()
	d := testdb.Open(t)
	org := seedOrg(t, d, "app-host-kind")
	hostsSvc := hosts.NewService(hosts.NewSQLStore(d), time.Now)
	checksStore := checks.NewSQLStore(d)
	checksSvc := checks.NewService(checksStore,
		checks.WithMatcher(NewChecksHostMatcher(hostsSvc)), checks.WithHostRoster(NewChecksHostRoster(hostsSvc)))

	zone, err := hostsSvc.CreateZone(ctx, org, "z", "Z")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string, kind hosts.Kind) uuid.UUID {
		t.Helper()
		h, err := hostsSvc.CreateHost(ctx, org, hosts.HostInput{Name: name, ZoneID: zone.ID, Monitored: true, Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		return h.ID
	}
	server := mk("srv", hosts.KindServer)
	client := mk("laptop", hosts.KindClient)
	// A legacy tag under host., written before the prefix was reserved.
	if err := gen.New(d.Pool()).InsertHostTag(ctx, gen.InsertHostTagParams{
		HostID: server, OrgID: org, Key: "host.name", Value: "legacy", Source: "manual",
	}); err != nil {
		t.Fatal(err)
	}

	clients, err := checksSvc.CreateGroup(ctx, org, checks.GroupInput{Name: "clients", Selector: "host.kind = client"})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := checksSvc.Preview(ctx, org, "host.kind in (server)")
	if err != nil || len(preview) != 1 || preview[0] != server {
		t.Fatalf("Preview(host.kind in (server)) = %v, %v; want only the server", preview, err)
	}

	for _, bad := range []string{"host.kind = desktop", "host.name = legacy", "host.kind exists"} {
		if _, err := checksSvc.CreateGroup(ctx, org, checks.GroupInput{Name: "bad", Selector: bad}); !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("CreateGroup(%q) = %v, want ErrInvalidInput", bad, err)
		}
		if _, err := checksSvc.Preview(ctx, org, bad); !errors.Is(err, checks.ErrInvalidInput) {
			t.Errorf("Preview(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}

	legacy, err := checksStore.Create(db.WithOrgScope(ctx, org), checks.Group{
		ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "legacy", Selector: "host.name = legacy",
	})
	if err != nil {
		t.Fatal(err)
	}

	groupsOf := func(host uuid.UUID) map[uuid.UUID]bool {
		t.Helper()
		gs, err := checksSvc.GroupsForHost(ctx, org, host)
		if err != nil {
			t.Fatalf("GroupsForHost: %v", err)
		}
		out := map[uuid.UUID]bool{}
		for _, g := range gs {
			out[g.ID] = true
		}
		return out
	}
	if got := groupsOf(client); !got[clients.ID] || got[legacy.ID] {
		t.Fatalf("client's groups = %v, want clients only", got)
	}
	if got := groupsOf(server); got[clients.ID] || !got[legacy.ID] {
		t.Fatalf("server's groups = %v, want the legacy tag group only", got)
	}
}
