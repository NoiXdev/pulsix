package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

func TestCollectClusteredNode(t *testing.T) {
	now := fixtureNow
	p := newTestPlugin(newFixture(t, "clustered"), &now)
	obs, inv, err := settled(t, p, nil)
	if err != nil {
		t.Fatalf("advisory error: %v", err)
	}
	got := byKey(obs)
	wantLabel(t, got, "node pve.version", "8.2.4")
	wantValue(t, got, "node pve.cpu_pct", 7.1)
	wantValue(t, got, "node pve.memory_pct", 31.25)
	wantValue(t, got, "node pve.load1", 0.42)
	wantLabel(t, got, "node pve.subscription", "notfound")
	wantValue(t, got, "node pve.updates_pending", 2)
	wantValue(t, got, "cluster pve.quorate", 1)
	wantValue(t, got, "cluster pve.nodes", 3)
	wantValue(t, got, "cluster pve.nodes_online", 2)
	wantValue(t, got, "cluster pve.ha_resources", 2)
	wantValue(t, got, "cluster pve.ha_errors", 1)
	wantLabel(t, got, "cluster pve.ceph_health", "HEALTH_WARN")
	wantValue(t, got, "member/pve3 pve.online", 0)
	wantValue(t, got, "member/pve1 pve.online", 1)
	wantValue(t, got, "storage/local pve.used_pct", 9663676416.0/100861726720*100)
	wantValue(t, got, "storage/nfs-backup pve.active", 0)
	wantAbsent(t, got, "storage/nfs-backup pve.used_pct")
	wantLabel(t, got, "qemu/101 pve.status", "running")
	wantValue(t, got, "qemu/101 pve.should_run", 1) // onboot
	wantValue(t, got, "qemu/101 pve.cpu_pct", 12.5)
	wantValue(t, got, "qemu/101 pve.memory_pct", 25)
	wantValue(t, got, "qemu/101 pve.backup_age_seconds", float64(1795773600-1795760000)) // the task history is newer than the backup server
	wantAbsent(t, got, "qemu/101 pve.ha_state")
	wantValue(t, got, "qemu/102 pve.should_run", 0)
	wantValue(t, got, "qemu/102 pve.backup_age_seconds", float64(1795773600-1795740000)) // only to NFS: from the multi-guest job's log
	wantAbsent(t, got, "qemu/104 pve.backup_age_seconds")                                // its backup failed
	wantValue(t, got, "qemu/104 pve.should_run", 1)                                      // HA wants it started
	wantLabel(t, got, "qemu/104 pve.status", "stopped")
	wantLabel(t, got, "qemu/104 pve.ha_state", "error")
	wantLabel(t, got, "lxc/203 pve.ha_state", "started")
	wantValue(t, got, "lxc/203 pve.backup_age_seconds", float64(1795773600-1795734000)) // the newer local dump wins
	wantAbsent(t, got, "qemu/9000 pve.status")                                          // a template
	wantAbsent(t, got, "qemu/201 pve.status")                                           // another node's guest
	wantValue(t, got, "replication/203-0 pve.replication_fail_count", 3)
	wantValue(t, got, "replication/101-0 pve.replication_last_sync_age_seconds", 900)
	wantAbsent(t, got, "replication/203-0 pve.replication_last_sync_age_seconds")

	if inv == nil {
		t.Fatal("no inventory")
	}
	if inv.Kind != "proxmox" || inv.Name != "lab" || inv.Standalone || inv.NodeName != "pve1" ||
		!strings.HasPrefix(inv.Identity, "sha256:") || len(inv.Identity) != len("sha256:")+64 || strings.Contains(inv.Identity, "lab") {
		t.Fatalf("inventory head = %+v", inv)
	}
	if len(inv.Members) != 3 || inv.Members[2].Name != "pve3" || inv.Members[2].Online {
		t.Fatalf("members = %+v", inv.Members)
	}
	var ids []string
	for _, g := range inv.Guests {
		ids = append(ids, g.Type+"/"+g.ID)
	}
	if strings.Join(ids, ",") != "qemu/101,qemu/102,qemu/104,lxc/203" {
		t.Fatalf("guests = %v", ids)
	}
	web, db := inv.Guests[0], inv.Guests[3]
	if web.SMBIOSUUID != "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0" || !web.ShouldRun || web.LastBackup.Unix() != 1795760000 {
		t.Fatalf("web = %+v", web)
	}
	if strings.Join(db.MACs, ",") != "bc:24:11:aa:bb:01,bc:24:11:aa:bb:02" || db.SMBIOSUUID != "" || !db.ShouldRun { // HA wants it started
		t.Fatalf("db = %+v", db)
	}
	if len(inv.Storages) != 6 {
		t.Fatalf("storages = %+v", inv.Storages)
	}
	ps := inv.Proxmox
	if ps == nil || ps.Version != "8.2.4" || !ps.Quorate || ps.CephHealth != "HEALTH_WARN" || ps.UpdatesPending != 2 ||
		ps.HAErrors != 1 || len(ps.Replication) != 2 || ps.Replication[1].Error == "" {
		t.Fatalf("proxmox = %+v", ps)
	}
}

func TestStandaloneIdentityUsesNodeName(t *testing.T) {
	now := fixtureNow
	_, inv, err := settled(t, newTestPlugin(newFixture(t, "standalone"), &now), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !inv.Standalone || inv.Name != "pve-node1" || inv.Identity != identity(mustFingerprint(t, "standalone"), "", "pve-node1") {
		t.Fatalf("inventory = %+v", inv)
	}
	if !inv.Proxmox.Quorate || inv.Proxmox.Version != "9.1.11" || len(inv.Members) != 1 || !inv.Members[0].Online {
		t.Fatalf("proxmox = %+v, members = %+v", inv.Proxmox, inv.Members)
	}
}

// TestCollectRecordedStandaloneNode: the standalone set is recorded on a
// real Proxmox VE 9.1 node (spike of 2026-11-27, anonymised): four running
// VMs, a CIFS backup storage that is never listed (its backups come from
// the task history), a local directory that is, no HA, Ceph or
// replication.
func TestCollectRecordedStandaloneNode(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "standalone")
	obs, inv, err := settled(t, newTestPlugin(src, &now), nil)
	if err != nil {
		t.Fatalf("advisory error: %v", err)
	}
	got := byKey(obs)
	wantLabel(t, got, "node pve.version", "9.1.11")
	wantLabel(t, got, "node pve.subscription", "notfound")
	wantValue(t, got, "node pve.updates_pending", 270)
	wantValue(t, got, "node pve.memory_pct", 13530980352.0/16656728064*100)
	wantAbsent(t, got, "cluster pve.quorate")
	wantValue(t, got, "cluster pve.nodes", 1)
	wantValue(t, got, "cluster pve.ha_resources", 0)
	wantAbsent(t, got, "cluster pve.ceph_health")
	for _, id := range []string{"100", "101", "103", "104"} {
		wantLabel(t, got, "qemu/"+id+" pve.status", "running")
		wantValue(t, got, "qemu/"+id+" pve.should_run", 1)
	}
	// 100 and 101 were backed up to the CIFS share by the pool job.
	wantValue(t, got, "qemu/100 pve.backup_age_seconds", float64(1795773600-1795730765))
	wantValue(t, got, "qemu/101 pve.backup_age_seconds", float64(1795773600-1795730765))
	wantAbsent(t, got, "qemu/103 pve.backup_age_seconds")
	wantValue(t, got, "storage/nas-backups pve.used_pct", 1585203924992.0/5863139598336*100)
	wantAbsent(t, got, "storage/san-lun pve.used_pct") // an iSCSI target states no size
	if src.count("/nodes/pve-node1/storage/nas-backups/content --content backup") != 0 || src.count("/nodes/pve-node1/storage/local/content --content backup") != 1 {
		t.Fatalf("listings = %v", src.calls)
	}
	if inv.Guests[0].SMBIOSUUID == "" || len(inv.Storages) != 5 {
		t.Fatalf("inventory = %+v", inv)
	}
}

// TestFastRoundMakesOnePveshCall (fix round 1, spike: about 1.3 CPU-seconds
// per pvesh call): a round between slow refreshes runs pvesh once, for
// /cluster/resources; everything else is a file or the slow tier.
func TestFastRoundMakesOnePveshCall(t *testing.T) {
	for _, set := range []string{"clustered", "standalone"} {
		now := fixtureNow
		src := newFixture(t, set)
		p := newTestPlugin(src, &now)
		_, _, _ = settled(t, p, nil)
		before := src.total()
		now = now.Add(time.Minute)
		if _, _, err := p.CollectInventory(context.Background(), nil); err != nil {
			t.Fatalf("%s: %v", set, err)
		}
		p.slowState.wg.Wait()
		if n := src.total() - before; n != 1 || src.count("/cluster/resources") != 3 {
			t.Fatalf("%s: %d pvesh calls in a round: %v", set, n, src.calls)
		}
	}
}

// TestIdentitySeparatesSameName: a standalone node and a cluster with the
// same name and different CAs, or the same CA and a cluster and a node
// name, never share an identity.
func TestIdentitySeparatesSameName(t *testing.T) {
	now := fixtureNow
	_, a, _ := newTestPlugin(newFixture(t, "clustered"), &now).CollectInventory(context.Background(), nil)
	_, b, _ := newTestPlugin(newFixture(t, "standalone"), &now).CollectInventory(context.Background(), nil)
	if a.Identity == b.Identity {
		t.Fatalf("identities %q and %q", a.Identity, b.Identity)
	}
	if identity("ff", "lab", "pve1") == identity("ff", "", "lab") {
		t.Fatal("a separated node with the old CA must not join its former cluster")
	}
}

func TestShouldRun(t *testing.T) {
	now := fixtureNow
	obs, _, _ := newTestPlugin(newFixture(t, "clustered"), &now).CollectInventory(context.Background(),
		map[string]any{"expected_running": []any{"102", "db"}})
	got := byKey(obs)
	wantValue(t, got, "qemu/102 pve.should_run", 1) // by VMID
	wantValue(t, got, "lxc/203 pve.should_run", 1)  // by name
}

func TestGuestsFilter(t *testing.T) {
	now := fixtureNow
	obs, inv, _ := newTestPlugin(newFixture(t, "clustered"), &now).CollectInventory(context.Background(),
		map[string]any{"guests": []string{"101", "db"}})
	got := byKey(obs)
	wantLabel(t, got, "qemu/101 pve.status", "running")
	wantLabel(t, got, "lxc/203 pve.status", "running")
	wantAbsent(t, got, "qemu/102 pve.status")
	if len(inv.Guests) != 2 {
		t.Fatalf("guests = %+v", inv.Guests)
	}
}

// TestBackupsOnlyFromNoMountStorages: the backup listings run only for the
// Proxmox Backup Server and the local, unshared directory — never for the
// NFS storage, the directory marked as a mount point, or another node's.
func TestBackupsOnlyFromNoMountStorages(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	if _, _, err := settled(t, newTestPlugin(src, &now), nil); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"pbs", "local"} {
		if src.count("/nodes/pve1/storage/"+st+"/content --content backup") != 1 {
			t.Errorf("%s not listed", st)
		}
	}
	for k := range src.calls {
		for _, st := range []string{"nfs-backup", "usb", "ceph-vm", "local-zfs"} {
			if strings.Contains(k, "/storage/"+st+"/") {
				t.Errorf("listed %s: %s", st, k)
			}
		}
		if strings.Contains(k, "/nodes/pve1/storage/") && !strings.HasSuffix(k, "/content --content backup") {
			t.Errorf("a storage status call activates storages: %s", k)
		}
	}
}

// TestBackupsWithoutStorageConfigOnlyFromPBS: without /storage the plugin
// cannot tell a mount point, so only the backup server is listed.
func TestBackupsWithoutStorageConfigOnlyFromPBS(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.fail["/storage"] = errors.New("denied")
	_, _, err := settled(t, newTestPlugin(src, &now), nil)
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err = %v", err)
	}
	if src.count("/nodes/pve1/storage/local/content --content backup") != 0 || src.count("/nodes/pve1/storage/pbs/content --content backup") != 1 {
		t.Fatalf("calls = %v", src.calls)
	}
}

func TestSlowTierCachedFor15Minutes(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	p := newTestPlugin(src, &now)
	for i := 0; i < 3; i++ {
		if _, _, err := p.CollectInventory(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		p.slowState.wg.Wait()
		now = now.Add(time.Minute)
	}
	if src.count("/cluster/resources") != 3 || src.count("/nodes/pve1/subscription") != 1 ||
		src.count("/nodes/pve1/storage/pbs/content --content backup") != 1 || src.reads["/etc/pve/nodes/pve1/qemu-server/101.conf"] != 1 {
		t.Fatalf("calls = %v reads = %v", src.calls, src.reads)
	}
	now = fixtureNow.Add(16 * time.Minute)
	_, _, _ = p.CollectInventory(context.Background(), nil)
	p.slowState.wg.Wait()
	if src.count("/nodes/pve1/subscription") != 2 || src.reads["/etc/pve/nodes/pve1/qemu-server/101.conf"] != 2 {
		t.Fatalf("not refreshed after 15 min: %v %v", src.calls, src.reads)
	}
}

// TestSlowTierDoesNotDelayTheRound (fix round 1, M4): a backup server that
// hangs keeps its listing waiting in the background; the round reports the
// node at once, and the next round still does while the refresh runs.
func TestSlowTierDoesNotDelayTheRound(t *testing.T) {
	now := fixtureNow
	release := make(chan struct{})
	src := &blockingSource{fixtureSource: newFixture(t, "clustered"), block: "/nodes/pve1/storage/pbs/content", release: release}
	p := newTestPlugin(src, &now)
	for i := 0; i < 2; i++ {
		done := make(chan struct{})
		go func() {
			defer close(done)
			obs, _, _ := p.CollectInventory(context.Background(), nil)
			wantValue(t, byKey(obs), "qemu/101 pve.cpu_pct", 12.5)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the round waited for the slow tier")
		}
	}
	close(release)
	p.slowState.wg.Wait()
	if src.count("/nodes/pve1/subscription") != 1 {
		t.Fatalf("refreshes started while one ran: %v", src.calls)
	}
}

// TestUnknownBeforeTheFirstRefresh (fix round 1, M1): before the slow tier
// has read anything, pending updates and the subscription are unknown,
// never 0.
func TestUnknownBeforeTheFirstRefresh(t *testing.T) {
	now := fixtureNow
	release := make(chan struct{})
	defer close(release)
	src := &blockingSource{fixtureSource: newFixture(t, "clustered"), block: "/nodes/pve1/subscription", release: release}
	obs, inv, _ := newTestPlugin(src, &now).CollectInventory(context.Background(), nil)
	got := byKey(obs)
	wantAbsent(t, got, "node pve.updates_pending")
	wantAbsent(t, got, "node pve.subscription")
	if inv.Proxmox.UpdatesPending != -1 {
		t.Fatalf("updates = %d", inv.Proxmox.UpdatesPending)
	}
}

// blockingSource holds the calls to one path until release is closed.
type blockingSource struct {
	*fixtureSource
	block   string
	release chan struct{}
}

func (b *blockingSource) Get(ctx context.Context, path string, args ...string) ([]byte, error) {
	if path == b.block {
		<-b.release
	}
	return b.fixtureSource.Get(ctx, path, args...)
}

// TestFailedBackupListingKeepsLastResult: a backup server that does not
// answer keeps the last listing rather than making every guest look
// unbacked.
func TestFailedBackupListingKeepsLastResult(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	p := newTestPlugin(src, &now)
	_, _, _ = settled(t, p, nil)
	src.fail["/nodes/pve1/storage/pbs/content"] = errors.New("pbs timeout")
	now = now.Add(20 * time.Minute)
	obs, _, err := settled(t, p, nil)
	if err == nil || !strings.Contains(err.Error(), "pbs timeout") {
		t.Fatalf("err = %v", err)
	}
	// The backup server's last listing is kept; 101's task-history backup
	// is newer and wins anyway, so 203's local listing tells.
	wantValue(t, byKey(obs), "lxc/203 pve.backup_age_seconds", float64(1795773600+1200-1795734000))
	wantValue(t, byKey(obs), "qemu/101 pve.backup_age_seconds", float64(1795773600+1200-1795760000))
}

func TestNotAProxmoxNode(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.node = false
	obs, inv, err := newTestPlugin(src, &now).CollectInventory(context.Background(), nil)
	if err != nil || inv != nil || len(obs) != 1 || obs[0].Item != "node" || obs[0].Metric != "pve.version" || obs[0].Err != "not a Proxmox VE node" {
		t.Fatalf("obs = %+v inv = %+v err = %v", obs, inv, err)
	}
	if len(src.calls) != 0 {
		t.Fatalf("pvesh called on a non-node: %v", src.calls)
	}
}

// TestNoInventoryWithoutResources: without the guest list an inventory
// would make the manager forget every guest, so none is sent.
func TestNoInventoryWithoutResources(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.fail["/cluster/resources"] = errors.New("pvesh get /cluster/resources: context deadline exceeded")
	obs, inv, err := newTestPlugin(src, &now).CollectInventory(context.Background(), nil)
	if inv != nil || err == nil {
		t.Fatalf("inv = %+v err = %v", inv, err)
	}
	got := byKey(obs)
	if got["cluster pve.nodes"].Err == "" {
		t.Fatalf("obs = %+v", obs)
	}
	wantValue(t, got, "node pve.load1", 0.42)
}

func TestNoInventoryWithoutCA(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.fail[rootCAPath] = errors.New("permission denied")
	obs, inv, _ := newTestPlugin(src, &now).CollectInventory(context.Background(), nil)
	if inv != nil {
		t.Fatal("an inventory without an identity")
	}
	wantLabel(t, byKey(obs), "qemu/101 pve.status", "running")
}

func TestStatusFailureIsOneError(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.fail[membersPath] = errors.New("ipcc_send_rec failed")
	obs, inv, err := newTestPlugin(src, &now).CollectInventory(context.Background(), nil)
	if inv != nil || err == nil || len(obs) != 1 || !strings.Contains(obs[0].Err, "ipcc") {
		t.Fatalf("obs = %+v", obs)
	}
}

func TestParseGuestConfig(t *testing.T) {
	c := parseGuestConfig([]byte("onboot: 1\nsmbios1: uuid=ABC,base64=0\nnet0: virtio=BC:24:11:00:00:01,bridge=vmbr0\n[snap]\nonboot: 0\n"), "qemu")
	if !c.onboot || c.uuid != "abc" || len(c.macs) != 0 {
		t.Fatalf("qemu = %+v", c)
	}
	c = parseGuestConfig([]byte("net0: name=eth0,hwaddr=BC:24:11:00:00:01,type=veth\nnet3: name=eth3,bridge=vmbr0\n"), "lxc")
	if c.onboot || len(c.macs) != 1 || c.macs[0] != "bc:24:11:00:00:01" {
		t.Fatalf("lxc = %+v", c)
	}
}

func TestManagerVersion(t *testing.T) {
	for in, want := range map[string]string{"pve-manager/8.2.4/faa83925c9641325": "8.2.4", "pve-manager/7.4-3/9002ab8a": "7.4-3", "odd": "odd"} {
		if got := managerVersion(in); got != want {
			t.Errorf("%q = %q", in, got)
		}
	}
}

func TestCollectDropsInventory(t *testing.T) {
	now := fixtureNow
	obs, err := newTestPlugin(newFixture(t, "clustered"), &now).Collect(context.Background(), nil)
	if err != nil || len(obs) == 0 {
		t.Fatalf("obs = %d, err = %v", len(obs), err)
	}
	var _ checks.InventoryPlugin = &plugin{}
	var _ checks.StatefulPlugin = &plugin{}
}

// TestListsCappedToTheManagersBounds (fix round 1, I1): a node with more
// replication jobs, storages or members than the manager accepts reports
// the first ones in order and says so.
func TestListsCappedToTheManagersBounds(t *testing.T) {
	now := fixtureNow
	src := &bigSource{fixtureSource: newFixture(t, "clustered")}
	_, inv, err := newTestPlugin(src, &now).CollectInventory(context.Background(), nil)
	if inv == nil || len(inv.Proxmox.Replication) != maxReplication || len(inv.Members) != maxMembers {
		t.Fatalf("replication = %d, members = %d", len(inv.Proxmox.Replication), len(inv.Members))
	}
	if err == nil || !strings.Contains(err.Error(), "replication jobs, only the first 256") || !strings.Contains(err.Error(), "cluster members") {
		t.Fatalf("err = %v", err)
	}
}

// bigSource lists 300 guests of pve1 with a replication job each, and
// 140 members.
type bigSource struct{ *fixtureSource }

func (b *bigSource) Get(ctx context.Context, path string, args ...string) ([]byte, error) {
	if path == "/cluster/resources" {
		var rows []string
		for i := 0; i < 300; i++ {
			rows = append(rows, fmt.Sprintf(`{"type":"qemu","vmid":%d,"name":"g%d","node":"pve1","status":"running","template":0}`, 1000+i, i))
		}
		return []byte("[" + strings.Join(rows, ",") + "]"), nil
	}
	return b.fixtureSource.Get(ctx, path, args...)
}

func (b *bigSource) ReadFile(path string) ([]byte, error) {
	switch path {
	case replicationPath:
		var jobs strings.Builder
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&jobs, "local: %d-0\n\ttarget pve2\n\n", 1000+i)
		}
		return []byte(jobs.String()), nil
	case membersPath:
		var rows []string
		for i := 1; i <= 140; i++ {
			rows = append(rows, fmt.Sprintf(`"pve%d": {"id": %d, "online": 1}`, i, i))
		}
		return []byte(`{"nodename": "pve1", "cluster": {"name": "lab", "nodes": 140, "quorate": 1}, "nodelist": {` + strings.Join(rows, ",") + `}}`), nil
	}
	return b.fixtureSource.ReadFile(path)
}

// TestBackupsFromTheTaskHistory (owner decision 9): a guest backed up only
// to a storage that needs a mount gets its backup age from the node's
// vzdump tasks; a failed or unfinished task counts for nothing; each task
// log is read once, and the next refresh asks only for newer tasks.
func TestBackupsFromTheTaskHistory(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	p := newTestPlugin(src, &now)
	_, inv, err := settled(t, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	ages := map[string]int64{}
	for _, g := range inv.Guests {
		ages[g.ID] = g.LastBackup.Unix()
	}
	if ages["102"] != 1795740000 || ages["101"] != 1795760000 || ages["203"] != 1795734000 || !inv.Guests[2].LastBackup.IsZero() {
		t.Fatalf("last backups = %v", ages)
	}
	logKey := "/nodes/pve1/tasks/UPID:pve1:0001E240:0ABCDEF0:6747A3B0:vzdump::root@pam:/log --start 0 --limit 5000"
	now = now.Add(16 * time.Minute)
	_, _, _ = settled(t, p, nil)
	// The first read starts 31 days back; the next three days back.
	first := fmt.Sprintf("/nodes/pve1/tasks --typefilter vzdump --source archive --since %d --limit 1000", fixtureNow.Add(-31*24*time.Hour).Unix())
	next := fmt.Sprintf("/nodes/pve1/tasks --typefilter vzdump --source archive --since %d --limit 1000", now.Add(-3*24*time.Hour).Unix())
	if src.count(first) != 1 || src.count(next) != 1 {
		t.Fatalf("calls = %v", src.calls)
	}
	if src.count(logKey) != 1 {
		t.Fatalf("the job log was read %d times", src.count(logKey))
	}
}

// TestTaskHistoryFailureKeepsTheListings: an unreadable task history is an
// advisory error; the storage listings still count.
func TestTaskHistoryFailureKeepsTheListings(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.fail["/nodes/pve1/tasks"] = errors.New("tasks unreadable")
	obs, _, err := settled(t, newTestPlugin(src, &now), nil)
	if err == nil || !strings.Contains(err.Error(), "tasks unreadable") {
		t.Fatalf("err = %v", err)
	}
	wantValue(t, byKey(obs), "qemu/101 pve.backup_age_seconds", float64(1795773600-1795730402))
	wantAbsent(t, byKey(obs), "qemu/102 pve.backup_age_seconds")
}

// TestTaskLogReadFailureIsRetried: a job whose log could not be read is
// asked for again on the next refresh, not skipped by the newer tasks.
func TestTaskLogReadFailureIsRetried(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	upidLog := "/nodes/pve1/tasks/UPID:pve1:0001E240:0ABCDEF0:6747A3B0:vzdump::root@pam:/log"
	src.fail[upidLog] = errors.New("log busy")
	p := newTestPlugin(src, &now)
	_, inv, _ := settled(t, p, nil)
	if !inv.Guests[1].LastBackup.IsZero() {
		t.Fatalf("102 = %v", inv.Guests[1].LastBackup)
	}
	delete(src.fail, upidLog)
	now = now.Add(16 * time.Minute)
	_, inv, _ = settled(t, p, nil)
	if inv.Guests[1].LastBackup.Unix() != 1795740000 {
		t.Fatalf("102 after the retry = %v", inv.Guests[1].LastBackup)
	}
}

// TestCephOnlyWhereInstalled (fix round 1, M2): a node of a Ceph cluster
// without Ceph installed reports no Ceph health and no error, whether it
// has no local configuration or the status call says Ceph is not there.
func TestCephOnlyWhereInstalled(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	src.fail[localCephConf] = fs.ErrNotExist
	obs, inv, _ := settled(t, newTestPlugin(src, &now), nil)
	wantAbsent(t, byKey(obs), "cluster pve.ceph_health")
	if inv.Proxmox.CephHealth != "" || src.count("/cluster/ceph/status") != 0 {
		t.Fatalf("ceph = %q, calls %v", inv.Proxmox.CephHealth, src.calls)
	}
	src = newFixture(t, "clustered")
	// The answer recorded on a Proxmox VE 9.1 node without Ceph.
	src.fail["/cluster/ceph/status"] = errors.New("pvesh get /cluster/ceph/status: binary not installed: /usr/bin/ceph-mon")
	obs, _, _ = settled(t, newTestPlugin(src, &now), nil)
	wantAbsent(t, byKey(obs), "cluster pve.ceph_health")
	// Another failure is reported.
	src = newFixture(t, "clustered")
	src.fail["/cluster/ceph/status"] = errors.New("pvesh get /cluster/ceph/status: got timeout")
	obs, _, _ = settled(t, newTestPlugin(src, &now), nil)
	if byKey(obs)["cluster pve.ceph_health"].Err == "" {
		t.Fatal("a Ceph failure was swallowed")
	}
}

func mustFingerprint(t *testing.T, dir string) string {
	t.Helper()
	fp, err := caFingerprint(newFixture(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// TestIdentityIsADigest (fix round 1, M5): the key is a digest of the CA
// and the name; every part changes it, none shows in it.
func TestIdentityIsADigest(t *testing.T) {
	base := identity("ab", "lab", "pve1")
	for _, other := range []string{identity("ac", "lab", "pve1"), identity("ab", "lab2", "pve1"), identity("ab", "", "lab")} {
		if other == base {
			t.Fatal("a part does not change the identity")
		}
	}
	if identity("ab", "lab", "pve1") != identity("ab", "lab", "pve2") {
		t.Fatal("the node name changes a cluster's identity")
	}
	if strings.Contains(base, "lab") || strings.Contains(base, "ab:") {
		t.Fatalf("identity shows its parts: %s", base)
	}
}

// TestConfigReadFailureKeepsTheLastConfiguration (fix round 1, B1): a
// guest configuration that cannot be read for a round keeps its UUID and
// onboot from the last read.
func TestConfigReadFailureKeepsTheLastConfiguration(t *testing.T) {
	now := fixtureNow
	src := newFixture(t, "clustered")
	p := newTestPlugin(src, &now)
	_, _, _ = p.CollectInventory(context.Background(), nil)
	p.slowState.wg.Wait()
	src.fail["/etc/pve/nodes/pve1/qemu-server/101.conf"] = errors.New("transport endpoint is not connected")
	now = now.Add(20 * time.Minute)
	obs, inv, _ := p.CollectInventory(context.Background(), nil)
	if inv.Guests[0].SMBIOSUUID == "" {
		t.Fatal("the UUID went with a failed read")
	}
	wantValue(t, byKey(obs), "qemu/101 pve.should_run", 1)
}

// TestLongJobFinishingAfterALaterTaskCounts (fix round 2, N1): the nightly
// job to NFS starts at 21:00 and ends at 00:30; a manual backup starts at
// 23:00 and ends at 23:20. The refresh at 23:30 sees only the manual one;
// the refresh after midnight must still see the long job.
func TestLongJobFinishingAfterALaterTaskCounts(t *testing.T) {
	day := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	at := func(h, m int) int64 { return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute).Unix() }
	manual := fmt.Sprintf(`{"upid":"UPID:pve1:1:1:1:vzdump:101:root@pam:","type":"vzdump","id":"101","status":"OK","starttime":%d,"endtime":%d}`, at(23, 0), at(23, 20))
	nightly := fmt.Sprintf(`{"upid":"UPID:pve1:2:2:2:vzdump::root@pam:","type":"vzdump","id":"","status":"OK","starttime":%d,"endtime":%d}`, at(21, 0), at(24, 30))
	src := &taskListSource{fixtureSource: newFixture(t, "clustered"), lists: []string{"[" + manual + "]", "[" + nightly + "," + manual + "]"},
		log: `[{"n":1,"t":"INFO: Finished Backup of VM 102 (03:30:00)"}]`}
	now := day.Add(23*time.Hour + 30*time.Minute)
	p := newTestPlugin(src, &now)
	_, _, _ = settled(t, p, nil)
	now = day.Add(24*time.Hour + 45*time.Minute)
	_, inv, _ := settled(t, p, nil)
	for _, g := range inv.Guests {
		if g.ID == "102" && g.LastBackup.Unix() != at(24, 30) {
			t.Fatalf("102's backup by the long job = %v", g.LastBackup)
		}
	}
}

// TestHugeTaskLogIsPaged (fix round 2, N6): a job log of more lines than
// one answer may hold is read a page at a time, to its end.
func TestHugeTaskLogIsPaged(t *testing.T) {
	now := fixtureNow
	src := &taskListSource{fixtureSource: newFixture(t, "clustered"), logLines: 12001}
	_, inv, err := settled(t, newTestPlugin(src, &now), nil)
	if err != nil && strings.Contains(err.Error(), "log") {
		t.Fatalf("err = %v", err)
	}
	if inv.Guests[1].LastBackup.Unix() != 1795740000 { // 102, named on the last line
		t.Fatalf("102 = %v", inv.Guests[1].LastBackup)
	}
	if got := src.pages; got != 3 {
		t.Fatalf("pages read = %d, want 3", got)
	}
}

// taskListSource answers the task list from lists (one per call, the last
// repeating) and every job log with log, or with logLines generated lines
// (the last one finishing VM 102), honouring --start and --limit.
type taskListSource struct {
	*fixtureSource
	lists    []string
	log      string
	logLines int
	calls    int
	pages    int
}

func (s *taskListSource) Get(ctx context.Context, path string, args ...string) ([]byte, error) {
	switch {
	case path == "/nodes/pve1/tasks" && len(s.lists) > 0:
		// Like Proxmox, --since filters on the task's start.
		i := min(s.calls, len(s.lists)-1)
		s.calls++
		since, _ := strconv.ParseInt(args[5], 10, 64)
		var all, kept []map[string]any
		if err := json.Unmarshal([]byte(s.lists[i]), &all); err != nil {
			return nil, err
		}
		for _, t := range all {
			if int64(t["starttime"].(float64)) >= since {
				kept = append(kept, t)
			}
		}
		return json.Marshal(kept)
	case strings.HasSuffix(path, "/log") && s.log != "":
		return []byte(s.log), nil
	case strings.HasSuffix(path, "/log") && s.logLines > 0:
		s.pages++
		start, _ := strconv.Atoi(args[1])
		limit, _ := strconv.Atoi(args[3])
		var rows []string
		for n := start + 1; n <= min(start+limit, s.logLines); n++ {
			line := "INFO:  50% (16.0 GiB of 32.0 GiB) in 1m, read: 270.7 MiB/s, write: 104.3 MiB/s"
			if n == s.logLines {
				line = "INFO: Finished Backup of VM 102 (00:30:00)"
			}
			rows = append(rows, fmt.Sprintf(`{"n":%d,"t":%q}`, n, line))
		}
		return []byte("[" + strings.Join(rows, ",") + "]"), nil
	}
	return s.fixtureSource.Get(ctx, path, args...)
}

// TestCloseEndsTheBackgroundRefresh (fix round 2, N5): closing the
// instance cancels a refresh that waits on a hung call.
func TestCloseEndsTheBackgroundRefresh(t *testing.T) {
	now := fixtureNow
	proto := newTestPlugin(&hangingSource{fixtureSource: newFixture(t, "clustered"), hang: "/nodes/pve1/subscription"}, &now)
	p := proto.NewInstance().(*plugin)
	_, _, _ = p.CollectInventory(context.Background(), nil)
	p.Close()
	done := make(chan struct{})
	go func() { p.slowState.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh outlived its check")
	}
	var _ checks.ClosablePlugin = p
}

// hangingSource blocks one path until the call's context ends.
type hangingSource struct {
	*fixtureSource
	hang string
}

func (h *hangingSource) Get(ctx context.Context, path string, args ...string) ([]byte, error) {
	if path == h.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return h.fixtureSource.Get(ctx, path, args...)
}
