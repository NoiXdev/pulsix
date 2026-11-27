package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

func inventoryReport(key, name string) checks.InventoryReport {
	return checks.InventoryReport{CheckKey: key, At: time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC), Inventory: checks.Inventory{
		Kind: "proxmox", Identity: "sha256:0123456789abcdef", Name: name, NodeName: "pve1",
		Members: []checks.InventoryMember{{Name: "pve1", Online: true}},
		Guests:  []checks.InventoryGuest{{ID: "101", Type: "qemu", Name: "web", Status: "running", ShouldRun: true, SMBIOSUUID: "u"}},
		Proxmox: &checks.ProxmoxState{Version: "8.2.4", Quorate: true, UpdatesPending: -1,
			Replication: []checks.ProxmoxReplication{{ID: "101-0", Guest: "101", Target: "pve2", Error: "boom"}}},
	}}
}

func inventoryMessages(s *fakeStream) []*agentpb.VirtualizationInventory {
	var out []*agentpb.VirtualizationInventory
	for _, m := range s.sentMessages() {
		if inv := m.GetVirtualizationInventory(); inv != nil {
			out = append(out, inv)
		}
	}
	return out
}

func TestLoopSendsInventoryLive(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	stream := newFakeStream()
	setLive(l, newStreamSender(stream))
	l.handleInventory(inventoryReport("pve", "lab"))
	got := inventoryMessages(stream)
	if len(got) != 1 {
		t.Fatalf("sent %d inventories", len(got))
	}
	g := got[0]
	if g.GetCheckKey() != "pve" || g.GetName() != "lab" || g.GetGuests()[0].GetId() != "101" ||
		g.GetProxmox().GetUpdatesPending() != -1 || g.GetProxmox().GetReplication()[0].GetLastSync() != nil ||
		g.GetGuests()[0].GetLastBackup() != nil {
		t.Fatalf("inventory = %v", g)
	}
}

// TestLoopKeepsLatestInventoryWhileDisconnected: only the newest per check
// key is kept, and it goes out after the buffered results on the next
// connection.
func TestLoopKeepsLatestInventoryWhileDisconnected(t *testing.T) {
	lt := newLoopTest(t)
	l := lt.newLoop()
	l.handleResults([]checks.Result{{CheckKey: "pve", Item: "node", Metric: "pve.version", At: lt.now(), Label: new(string)}})
	l.handleInventory(inventoryReport("pve", "old"))
	l.handleInventory(inventoryReport("pve", "new"))
	l.handleInventory(inventoryReport("other", "x"))
	stream := newFakeStream()
	if err := l.activateSender(newStreamSender(stream)); err != nil {
		t.Fatal(err)
	}
	msgs := stream.sentMessages()
	if len(msgs) != 3 || msgs[0].GetCheckResults() == nil {
		t.Fatalf("sent = %v", msgs)
	}
	if msgs[1].GetVirtualizationInventory().GetCheckKey() != "other" || msgs[2].GetVirtualizationInventory().GetName() != "new" {
		t.Fatalf("inventories = %v, %v", msgs[1], msgs[2])
	}
	if len(l.pendingInventory) != 0 {
		t.Fatal("replayed inventories must not be kept")
	}
}

// TestLoopRedactsInventoryBeforeSending: every text of the inventory has
// the secret values replaced; the check key is a definition and stays.
func TestLoopRedactsInventoryBeforeSending(t *testing.T) {
	_, l := redactLoop(t)
	stream := newFakeStream()
	setLive(l, newStreamSender(stream))
	rep := inventoryReport("pve", leaky("cluster"))
	inv := &rep.Inventory
	inv.NodeName, inv.Kind = leaky("node"), leaky("kind")
	inv.Members[0].Name = leaky("member")
	g := &inv.Guests[0]
	g.Name, g.Status, g.HAState, g.SMBIOSUUID = leaky("n"), leaky("s"), leaky("h"), leaky("u")
	g.MACs = []string{leaky("mac")}
	inv.Storages = []checks.InventoryStorage{{Name: leaky("st"), Type: leaky("dir")}}
	p := inv.Proxmox
	p.Version, p.Subscription, p.CephHealth = leaky("v"), leaky("sub"), leaky("ceph")
	j := &p.Replication[0]
	j.ID, j.Target, j.Error = leaky("j"), leaky("t"), leaky("e")
	l.handleInventory(rep)
	assertRedactedOnWire(t, stream)
	got := inventoryMessages(stream)[0]
	if got.GetName() != "cluster [secret] tail" || got.GetProxmox().GetReplication()[0].GetError() != "e [secret] tail" {
		t.Fatalf("inventory = %v", got)
	}
	if rep.Inventory.Name != leaky("cluster") {
		t.Fatal("redaction wrote into the plugin's inventory")
	}
}

func TestInventoryTextsAreCut(t *testing.T) {
	rep := inventoryReport("pve", strings.Repeat("é", 200))
	rep.Inventory.Guests[0].Name = "bad\xffutf8"
	m := inventoryProto(rep, nil)
	if len(m.GetName()) > maxInventoryText || !strings.HasPrefix(m.GetName(), "é") {
		t.Fatalf("name = %d bytes", len(m.GetName()))
	}
	if m.GetGuests()[0].GetName() != "bad�utf8" {
		t.Fatalf("guest name = %q", m.GetGuests()[0].GetName())
	}
}

// TestInventoryListsAreCapped (fix round 1, I1): every list stays within
// the manager's bounds, whatever the plugin produced.
func TestInventoryListsAreCapped(t *testing.T) {
	rep := inventoryReport("pve", "lab")
	inv := &rep.Inventory
	inv.Members = make([]checks.InventoryMember, maxInvMembers+5)
	inv.Storages = make([]checks.InventoryStorage, maxInvStorages+5)
	inv.Guests = make([]checks.InventoryGuest, maxInvGuests+5)
	inv.Guests[0].MACs = make([]string, maxInvMACs+5)
	inv.Proxmox.Replication = make([]checks.ProxmoxReplication, maxInvReplication+5)
	m := inventoryProto(rep, nil)
	if len(m.GetMembers()) != maxInvMembers || len(m.GetStorages()) != maxInvStorages || len(m.GetGuests()) != maxInvGuests ||
		len(m.GetGuests()[0].GetMacs()) != maxInvMACs || len(m.GetProxmox().GetReplication()) != maxInvReplication {
		t.Fatalf("lists = %d %d %d %d %d", len(m.GetMembers()), len(m.GetStorages()), len(m.GetGuests()),
			len(m.GetGuests()[0].GetMacs()), len(m.GetProxmox().GetReplication()))
	}
}

// TestInventoryIdentityIsNotRedacted (fix round 1, M5): the identity is a
// digest the plugin made; a secret value that happens to occur in its hex
// leaves it as it is, so every node keeps one key for its cluster.
func TestInventoryIdentityIsNotRedacted(t *testing.T) {
	_, l := redactLoop(t)
	stream := newFakeStream()
	setLive(l, newStreamSender(stream))
	rep := inventoryReport("pve", "lab")
	rep.Inventory.Identity = "sha256:00" + secretValue + "ff"
	l.handleInventory(rep)
	if got := inventoryMessages(stream)[0].GetIdentity(); got != rep.Inventory.Identity {
		t.Fatalf("identity = %q", got)
	}
}

// TestInventoryKeepsVMIDAndTypeVerbatim (fix round 2, N3): a numeric
// secret that occurs in a VMID, or one equal to a guest type, leaves both
// as they are — the manager refuses an inventory with an invalid one —
// while the guest's name is still redacted.
func TestInventoryKeepsVMIDAndTypeVerbatim(t *testing.T) {
	lt := newLoopTest(t)
	writeSecretsFile(t, lt.cfg.SecretsPath, "secrets:\n  pin:\n    password: \"1010\"\n  kind:\n    password: qemu\n")
	l := lt.newLoop()
	l.lookAndApplyLocal()
	stream := newFakeStream()
	setLive(l, newStreamSender(stream))
	rep := inventoryReport("pve", "lab")
	g := &rep.Inventory.Guests[0]
	g.ID, g.Type, g.Name = "1010", "qemu", "vm 1010"
	rep.Inventory.Proxmox.Replication[0].Guest = "1010"
	l.handleInventory(rep)
	got := inventoryMessages(stream)[0]
	pg := got.GetGuests()[0]
	if pg.GetId() != "1010" || pg.GetType() != "qemu" || got.GetProxmox().GetReplication()[0].GetGuest() != "1010" {
		t.Fatalf("guest = %v", pg)
	}
	if pg.GetName() != "vm [secret]" {
		t.Fatalf("name = %q", pg.GetName())
	}
}
