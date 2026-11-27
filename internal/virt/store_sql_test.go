package virt_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/virt"
)

var ctx = context.Background()

// seed creates an organization with one zone and the named hosts.
func seed(t *testing.T, d *db.DB, slug string, hosts ...string) (uuid.UUID, map[string]uuid.UUID) {
	t.Helper()
	o, err := gen.New(d.Pool()).CreateOrganization(ctx, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: slug, Name: slug})
	if err != nil {
		t.Fatal(err)
	}
	zone := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(ctx, `INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'z', 'z')`, zone, o.ID); err != nil {
		t.Fatal(err)
	}
	ids := map[string]uuid.UUID{}
	for _, h := range hosts {
		id := uuid.Must(uuid.NewV7())
		if _, err := d.Pool().Exec(ctx, `INSERT INTO hosts (id, org_id, zone_id, name, managed) VALUES ($1, $2, $3, $4, true)`, id, o.ID, zone, h); err != nil {
			t.Fatal(err)
		}
		ids[h] = id
	}
	return o.ID, ids
}

func setFacts(t *testing.T, d *db.DB, host uuid.UUID, facts string) {
	t.Helper()
	if _, err := d.Pool().Exec(ctx, `UPDATE hosts SET facts = $2::jsonb WHERE id = $1`, host, facts); err != nil {
		t.Fatal(err)
	}
}

var at0 = time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)

func inv(node string, guests ...virt.Guest) virt.Inventory {
	return virt.Inventory{
		CheckKey: "pve", At: at0, Kind: virt.KindProxmox, Identity: "sha256:aa/cluster:lab", Name: "lab", NodeName: node,
		Members:  []virt.Member{{Name: "pve1", Online: true}, {Name: "pve2", Online: true}, {Name: "pve3"}},
		Guests:   guests,
		Storages: []virt.Storage{{Name: "local", Type: "dir", Active: true, UsedBytes: 10, TotalBytes: 100}},
		Proxmox:  &virt.ProxmoxState{Version: "8.2.4", Quorate: true, UpdatesPending: 3},
	}
}

func vm(id, status string) virt.Guest {
	return virt.Guest{ID: id, Type: "qemu", Name: "vm" + id, Status: status, SMBIOSUUID: "0F1E2D3C-0000-4000-8000-000000000" + id,
		LastBackup: at0.Add(-time.Hour), MemoryBytes: 1 << 30, MemoryMaxBytes: 2 << 30}
}

func guestNodes(t *testing.T, s *virt.Service, org, cluster uuid.UUID) map[string]string {
	t.Helper()
	v, err := s.Cluster(db.WithOrgScope(ctx, org), org, cluster)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, g := range v.Guests {
		if _, dup := out[g.ID]; dup {
			t.Fatalf("guest %s listed twice", g.ID)
		}
		out[g.ID] = g.NodeName
	}
	return out
}

func onlyCluster(t *testing.T, s *virt.Service, org uuid.UUID) virt.ClusterSummary {
	t.Helper()
	cs, err := s.ListClusters(db.WithOrgScope(ctx, org), org)
	if err != nil || len(cs) != 1 {
		t.Fatalf("clusters = %+v, %v", cs, err)
	}
	return cs[0]
}

// TestApplyInventoryMovesGuest: a guest migrating from pve1 to pve2 is
// listed once, on whichever node owns it, whichever node reports first.
func TestApplyInventoryMovesGuest(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-move", "pve1", "pve2")
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("101", "running"), vm("102", "stopped"))))
	must(s.RecordInventory(ctx, org, h["pve2"], inv("pve2", vm("201", "running"))))
	c := onlyCluster(t, s, org)
	if c.Nodes != 2 || c.Guests != 3 || c.GuestsRunning != 2 || c.Members != 3 || c.MembersOnline != 2 {
		t.Fatalf("summary = %+v", c)
	}
	// The new node reports first, then the old one stops listing it.
	must(s.RecordInventory(ctx, org, h["pve2"], inv("pve2", vm("201", "running"), vm("101", "running"))))
	if got := guestNodes(t, s, org, c.ID); got["101"] != "pve2" || len(got) != 3 {
		t.Fatalf("after the new node: %v", got)
	}
	must(s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("102", "stopped"))))
	if got := guestNodes(t, s, org, c.ID); got["101"] != "pve2" || len(got) != 3 {
		t.Fatalf("after the old node: %v", got)
	}
	// The old node drops it first, then the new node reports it.
	must(s.RecordInventory(ctx, org, h["pve1"], inv("pve1")))
	if got := guestNodes(t, s, org, c.ID); len(got) != 2 {
		t.Fatalf("102 must leave pve1: %v", got)
	}
	must(s.RecordInventory(ctx, org, h["pve2"], inv("pve2", vm("201", "running"), vm("101", "running"), vm("102", "running"))))
	if got := guestNodes(t, s, org, c.ID); got["102"] != "pve2" || len(got) != 3 {
		t.Fatalf("after the move: %v", got)
	}
}

// TestApplyInventoryKeysClusterByIdentity: the same name with another
// identity is another cluster; the same identity reported by another
// organization is that organization's own.
func TestApplyInventoryKeysClusterByIdentity(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-ident", "pve1", "lab")
	other, oh := seed(t, d, "virt-ident-other", "pve1")
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	if err := s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("101", "running"))); err != nil {
		t.Fatal(err)
	}
	standalone := inv("lab", vm("101", "running"))
	standalone.Identity, standalone.Standalone = "sha256:aa/node:lab", true
	if err := s.RecordInventory(ctx, org, h["lab"], standalone); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordInventory(ctx, other, oh["pve1"], inv("pve1")); err != nil {
		t.Fatal(err)
	}
	cs, err := s.ListClusters(db.WithOrgScope(ctx, org), org)
	if err != nil || len(cs) != 2 || cs[0].Name != "lab" || cs[1].Name != "lab" || cs[0].ID == cs[1].ID {
		t.Fatalf("clusters = %+v, %v", cs, err)
	}
	if c := onlyCluster(t, s, other); c.Guests != 0 {
		t.Fatalf("the other organization sees %+v", c)
	}
}

// TestHostDeleteRemovesNode: deleting a node's host removes the node and
// its guests; a cluster without nodes is no longer listed and goes with
// the next inventory.
func TestHostDeleteRemovesNode(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-delete", "pve1", "pve2", "solo")
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	for _, n := range []string{"pve1", "pve2"} {
		if err := s.RecordInventory(ctx, org, h[n], inv(n, vm(map[string]string{"pve1": "101", "pve2": "201"}[n], "running"))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Pool().Exec(ctx, `DELETE FROM hosts WHERE id = $1`, h["pve1"]); err != nil {
		t.Fatal(err)
	}
	c := onlyCluster(t, s, org)
	if c.Nodes != 1 || c.Guests != 1 {
		t.Fatalf("summary = %+v", c)
	}
	if _, err := d.Pool().Exec(ctx, `DELETE FROM hosts WHERE id = $1`, h["pve2"]); err != nil {
		t.Fatal(err)
	}
	if cs, _ := s.ListClusters(db.WithOrgScope(ctx, org), org); len(cs) != 0 {
		t.Fatalf("an empty cluster is listed: %+v", cs)
	}
	if _, err := s.Cluster(db.WithOrgScope(ctx, org), org, c.ID); err != virt.ErrNotFound {
		t.Fatalf("err = %v", err)
	}
	solo := inv("solo")
	solo.Identity = "sha256:bb/node:solo"
	if err := s.RecordInventory(ctx, org, h["solo"], solo); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM virt_clusters WHERE org_id = $1`, org).Scan(&n); err != nil || n != 1 {
		t.Fatalf("clusters left = %d, %v", n, err)
	}
}

// TestLinksBothWays: a VM's own host links by its SMBIOS UUID, a
// container's by a MAC; the host page names the node and cluster; a
// second host with the same UUID makes the guest ambiguous.
func TestLinksBothWays(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-link", "pve1", "web", "db", "clone")
	setFacts(t, d, h["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	setFacts(t, d, h["db"], `{"macs": "02:00:00:00:00:09,bc:24:11:aa:bb:01"}`)
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	ct := virt.Guest{ID: "203", Type: "lxc", Name: "db", Status: "running", MACs: []string{"BC:24:11:AA:BB:01"}}
	if err := s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("101", "running"), ct)); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org)
	hv, err := s.Host(scoped, org, h["web"])
	if err != nil || hv.Guest == nil || hv.Guest.NodeName != "pve1" || hv.Guest.ClusterName != "lab" || hv.Guest.GuestID != "101" {
		t.Fatalf("web = %+v, %v", hv, err)
	}
	node, err := s.Host(scoped, org, h["pve1"])
	if err != nil || node.Node == nil || node.Node.Name != "pve1" || len(node.Node.Guests) != 2 || node.Node.State.UpdatesPending != 3 {
		t.Fatalf("node = %+v, %v", node.Node, err)
	}
	for _, g := range node.Node.Guests {
		want := map[string]uuid.UUID{"101": h["web"], "203": h["db"]}[g.ID]
		if g.Link != virt.LinkLinked || g.LinkedHostID == nil || *g.LinkedHostID != want {
			t.Fatalf("guest %s = %+v", g.ID, g)
		}
	}
	setFacts(t, d, h["clone"], `{"machine_uuid": "0F1E2D3C-0000-4000-8000-000000000101"}`)
	if err := s.HostFactsChanged(ctx, org, h["clone"], "0F1E2D3C-0000-4000-8000-000000000101", ""); err != nil {
		t.Fatal(err)
	}
	if hv, _ := s.Host(scoped, org, h["web"]); hv.Guest != nil || hv.Ambiguous {
		t.Fatalf("web after the clone = %+v", hv)
	}
	node, _ = s.Host(scoped, org, h["pve1"])
	if node.Node.Guests[0].Link != virt.LinkAmbiguous {
		t.Fatalf("101 = %+v", node.Node.Guests[0])
	}
	// The clone is deleted: the link returns on the next pass.
	if _, err := d.Pool().Exec(ctx, `DELETE FROM hosts WHERE id = $1`, h["clone"]); err != nil {
		t.Fatal(err)
	}
	if err := s.Relink(ctx, org, "", ""); err != nil {
		t.Fatal(err)
	}
	if hv, _ := s.Host(scoped, org, h["web"]); hv.Guest == nil {
		t.Fatal("the link did not come back")
	}
}

// TestContestedHostIsAmbiguous: two stopped copies of one VM leave its
// host ambiguous.
func TestContestedHostIsAmbiguous(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-contest", "pve1", "web")
	setFacts(t, d, h["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	copyVM := vm("101", "stopped")
	copyVM.ID = "901"
	if err := s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("101", "stopped"), copyVM)); err != nil {
		t.Fatal(err)
	}
	hv, err := s.Host(db.WithOrgScope(ctx, org), org, h["web"])
	if err != nil || hv.Guest != nil || !hv.Ambiguous {
		t.Fatalf("web = %+v, %v", hv, err)
	}
}

// TestMigrationKeepsTheLinkFromARestoredCopy (fix round 1, B1): VM 100 is
// linked to its host; a restored copy 900 carries the same UUID. 100
// migrates from pve1 to pve2 and pve1 reports first: the host stays with
// 100 throughout and after the move.
func TestMigrationKeepsTheLinkFromARestoredCopy(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-sticky", "pve1", "pve2", "web")
	setFacts(t, d, h["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000100"}`)
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	scoped := db.WithOrgScope(ctx, org)
	prod := vm("100", "running")
	restore := vm("100", "stopped")
	restore.ID = "900"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.RecordInventory(ctx, org, h["pve1"], inv("pve1", prod)))
	must(s.RecordInventory(ctx, org, h["pve2"], inv("pve2", restore)))
	linkedTo := func(step string) {
		t.Helper()
		hv, err := s.Host(scoped, org, h["web"])
		if err != nil || hv.Guest == nil || hv.Guest.GuestID != "100" {
			t.Fatalf("%s: web = %+v, %v", step, hv.Guest, err)
		}
	}
	linkedTo("steady")
	// The old node reports first: 100 is nowhere for a round.
	must(s.RecordInventory(ctx, org, h["pve1"], inv("pve1")))
	if hv, _ := s.Host(scoped, org, h["web"]); hv.Guest != nil || hv.Ambiguous {
		t.Fatalf("while 100 moves the restore took the host: %+v", hv.Guest)
	}
	must(s.RecordInventory(ctx, org, h["pve2"], inv("pve2", restore, prod)))
	linkedTo("after the move")
	// Further rounds keep it.
	must(s.RecordInventory(ctx, org, h["pve2"], inv("pve2", prod, restore)))
	linkedTo("later")
}

// TestLinksStayInTheirOrganization (fix round 1, I3): a host of another
// organization with the guest's UUID or MAC is never a candidate — the
// guest links to its own organization's host, or to none.
func TestLinksStayInTheirOrganization(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-link-org", "pve1", "web")
	_, oh := seed(t, d, "virt-link-other", "web", "db")
	setFacts(t, d, oh["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	setFacts(t, d, oh["db"], `{"macs": "bc:24:11:aa:bb:01"}`)
	s := virt.NewService(virt.NewSQLStore(d), nil, nil, nil)
	ct := virt.Guest{ID: "203", Type: "lxc", Name: "db", Status: "running", MACs: []string{"bc:24:11:aa:bb:01"}}
	if err := s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("101", "running"), ct)); err != nil {
		t.Fatal(err)
	}
	node, err := s.Host(db.WithOrgScope(ctx, org), org, h["pve1"])
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range node.Node.Guests {
		if g.Link != virt.LinkNone || g.LinkedHostID != nil {
			t.Fatalf("guest %s linked across organizations: %+v", g.ID, g)
		}
	}
	// Its own organization's host with the same UUID links, unambiguously.
	setFacts(t, d, h["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	if err := s.HostFactsChanged(ctx, org, h["web"], "0f1e2d3c-0000-4000-8000-000000000101", ""); err != nil {
		t.Fatal(err)
	}
	if hv, _ := s.Host(db.WithOrgScope(ctx, org), org, h["web"]); hv.Guest == nil || hv.Guest.GuestID != "101" {
		t.Fatalf("own host = %+v", hv)
	}
}

// runsOn answers HostRunsCheck from a set of hosts (the sweep's port).
type runsOn map[uuid.UUID]bool

func (r runsOn) HostRunsPlugin(_ context.Context, _, host uuid.UUID, _ string) (bool, error) {
	return r[host], nil
}

func (r runsOn) HostRunsCheck(_ context.Context, _, host uuid.UUID, plugin, key string) (bool, error) {
	return r[host] && plugin == virt.KindProxmox && key == "pve", nil
}

// TestSweepRemovesNodesThatNoLongerBelong (fix round 1, M7): a node whose
// proxmox check was removed, and a node silent for longer than the stale
// period, leave their cluster with their guests; a cluster left without
// nodes goes; a host's link to a removed guest is let go after the grace
// period.
func TestSweepRemovesNodesThatNoLongerBelong(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-sweep", "pve1", "pve2", "pve3", "web")
	setFacts(t, d, h["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	clock := at0.Add(time.Hour)
	runs := runsOn{h["pve1"]: true, h["pve2"]: true, h["pve3"]: true}
	s := virt.NewService(virt.NewSQLStore(d), nil, runs, nil, virt.WithClock(func() time.Time { return clock }))
	// pve3 last reported 30 days ago, by the manager's clock.
	clock = at0.Add(-30 * 24 * time.Hour)
	if err := s.RecordInventory(ctx, org, h["pve3"], inv("pve3", vm("301", "running"))); err != nil {
		t.Fatal(err)
	}
	clock = at0.Add(time.Hour)
	for _, step := range []struct {
		host uuid.UUID
		inv  virt.Inventory
	}{{h["pve1"], inv("pve1", vm("101", "running"))}, {h["pve2"], inv("pve2", vm("201", "running"))}} {
		if err := s.RecordInventory(ctx, org, step.host, step.inv); err != nil {
			t.Fatal(err)
		}
	}
	scoped := db.WithOrgScope(ctx, org)
	if hv, _ := s.Host(scoped, org, h["web"]); hv.Guest == nil {
		t.Fatal("web not linked to start with")
	}
	// pve1's check is removed; pve3 has been silent for 30 days.
	delete(runs, h["pve1"])
	removed, err := s.Sweep(ctx, 7*24*time.Hour)
	if err != nil || removed != 2 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	c := onlyCluster(t, s, org)
	if c.Nodes != 1 || c.Guests != 1 {
		t.Fatalf("cluster = %+v", c)
	}
	if hv, _ := s.Host(scoped, org, h["pve1"]); hv.Node != nil {
		t.Fatalf("pve1 still a node: %+v", hv.Node)
	}
	// The host is held for its vanished guest, then let go.
	clock = clock.Add(11 * time.Minute)
	if _, err := s.Sweep(ctx, 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	var links int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM virt_host_links WHERE org_id = $1`, org).Scan(&links); err != nil || links != 0 {
		t.Fatalf("host links left = %d, %v", links, err)
	}
	// The last node goes: so does the cluster.
	delete(runs, h["pve2"])
	if _, err := s.Sweep(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if cs, _ := s.ListClusters(scoped, org); len(cs) != 0 {
		t.Fatalf("clusters = %+v", cs)
	}
}

// TestSweepUsesTheManagersClock (fix round 2, N2): a node whose own clock
// is a month behind reports now; the sweep keeps it.
func TestSweepUsesTheManagersClock(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-clock", "pve1")
	clock := at0
	s := virt.NewService(virt.NewSQLStore(d), nil, runsOn{h["pve1"]: true}, nil, virt.WithClock(func() time.Time { return clock }))
	late := inv("pve1", vm("101", "running"))
	late.At = at0.Add(-30 * 24 * time.Hour)
	if err := s.RecordInventory(ctx, org, h["pve1"], late); err != nil {
		t.Fatal(err)
	}
	clock = at0.Add(10 * time.Minute)
	if removed, err := s.Sweep(ctx, 7*24*time.Hour); err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if c := onlyCluster(t, s, org); c.Nodes != 1 {
		t.Fatalf("cluster = %+v", c)
	}
}

// TestSweepHealsALinkAfterAHostDelete (re-review N4): deleting a host
// relinks nothing by itself; the guest it made ambiguous is linked to the
// remaining host by the next sweep.
func TestSweepHealsALinkAfterAHostDelete(t *testing.T) {
	d := testdb.Open(t)
	org, h := seed(t, d, "virt-heal", "pve1", "web", "clone")
	setFacts(t, d, h["web"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	setFacts(t, d, h["clone"], `{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}`)
	s := virt.NewService(virt.NewSQLStore(d), nil, runsOn{h["pve1"]: true}, nil)
	if err := s.RecordInventory(ctx, org, h["pve1"], inv("pve1", vm("101", "running"))); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(ctx, org)
	if hv, _ := s.Host(scoped, org, h["web"]); hv.Guest != nil {
		t.Fatal("linked although two hosts match")
	}
	if _, err := d.Pool().Exec(ctx, `DELETE FROM hosts WHERE id = $1`, h["clone"]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sweep(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if hv, _ := s.Host(scoped, org, h["web"]); hv.Guest == nil || hv.Guest.GuestID != "101" {
		t.Fatalf("web after the sweep = %+v", hv.Guest)
	}
}
