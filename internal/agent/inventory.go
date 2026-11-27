package agent

// The inventory sink (backlog 3.133): an InventoryPlugin's snapshot of its
// virtualization cluster goes to the manager as its own message, after the
// round's results. It is a snapshot, not history: while no stream is up
// only the latest per check key is kept, and it is sent after the
// buffered results on the next connection (activateChecks). Its texts are
// redacted like check results (owner decision 4 of backlog 3.132), the
// cluster identity excepted (a digest), and cut to the manager's bounds.

import (
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/agent/secrets"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// The manager's bounds on an inventory (internal/virt). The plugin cuts
// its lists first and says so; these cuts are the last line, so an
// inventory never exceeds what the manager accepts (fix round 1, I1).
const (
	maxInventoryText  = 255
	maxInventoryError = 1024
	maxInvGuests      = 2000
	maxInvStorages    = 256
	maxInvMembers     = 128
	maxInvReplication = 256
	maxInvMACs        = 32
)

// capped returns at most n elements of s.
func capped[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// handleInventory is the scheduler's inventory sink.
func (l *Loop) handleInventory(rep checks.InventoryReport) {
	msg := inventoryProto(rep, l.redactor())
	routeResults(l, &l.checkRoute, "inventory", []*agentpb.VirtualizationInventory{msg},
		func(s *streamSender, items []*agentpb.VirtualizationInventory) (int, error) {
			if err := s.sendInventory(items[0]); err != nil {
				return 0, err
			}
			return 1, nil
		},
		func(rest []*agentpb.VirtualizationInventory) {
			// Called with the check route's lock held.
			if l.pendingInventory == nil {
				l.pendingInventory = map[string]*agentpb.VirtualizationInventory{}
			}
			for _, m := range rest {
				l.pendingInventory[m.GetCheckKey()] = m
			}
		})
}

func (s *streamSender) sendInventory(m *agentpb.VirtualizationInventory) error {
	return s.send(&agentpb.AgentMessage{Body: &agentpb.AgentMessage_VirtualizationInventory{VirtualizationInventory: m}})
}

// replayInventory sends the inventories kept while disconnected, in check
// key order, after the buffered results. Called with the check route's
// lock held; what
// does not go out stays for the next connection.
func (l *Loop) replayInventory(sender *streamSender) error {
	keys := make([]string, 0, len(l.pendingInventory))
	for k := range l.pendingInventory {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		err := sender.sendInventory(l.pendingInventory[k])
		if err != nil && !isEncodeFailure(err) {
			return err
		}
		delete(l.pendingInventory, k)
	}
	return nil
}

// inventoryProto renders rep as the wire message, every text redacted,
// valid UTF-8 and within its bound.
func inventoryProto(rep checks.InventoryReport, r *secrets.Redactor) *agentpb.VirtualizationInventory {
	text := func(s string) string { return invText(r, s, maxInventoryText) }
	inv := rep.Inventory
	m := &agentpb.VirtualizationInventory{
		CheckKey: rep.CheckKey, At: timestamppb.New(rep.At), Kind: text(inv.Kind),
		// The identity is a digest (the plugin hashes it), which carries no
		// secret and must read the same on every node, so it is not
		// redacted (fix round 1, M5).
		Identity: invText(nil, inv.Identity, maxInventoryText), Name: text(inv.Name), Standalone: inv.Standalone, NodeName: text(inv.NodeName),
	}
	for _, x := range capped(inv.Members, maxInvMembers) {
		m.Members = append(m.Members, &agentpb.VirtMember{Name: text(x.Name), Online: x.Online})
	}
	for _, g := range capped(inv.Guests, maxInvGuests) {
		// The VMID and the type are digits and an enum the platform
		// generates; they carry no secret, and a redacted one would make the
		// manager refuse the whole inventory (fix round 2, N3).
		pg := &agentpb.VirtGuest{
			Id: invText(nil, g.ID, maxInventoryText), Type: invText(nil, g.Type, maxInventoryText), Name: text(g.Name), Status: text(g.Status),
			ShouldRun: g.ShouldRun, HaState: text(g.HAState), Cpu: g.CPU, Cpus: g.CPUs,
			MemoryBytes: g.MemoryBytes, MemoryMaxBytes: g.MemoryMaxBytes, UptimeSeconds: g.UptimeSeconds,
			LastBackup: optTime(g.LastBackup), SmbiosUuid: text(g.SMBIOSUUID),
		}
		for _, mac := range capped(g.MACs, maxInvMACs) {
			pg.Macs = append(pg.Macs, text(mac))
		}
		m.Guests = append(m.Guests, pg)
	}
	for _, s := range capped(inv.Storages, maxInvStorages) {
		m.Storages = append(m.Storages, &agentpb.VirtStorage{
			Name: text(s.Name), Type: text(s.Type), Shared: s.Shared, Active: s.Active,
			UsedBytes: s.UsedBytes, TotalBytes: s.TotalBytes,
		})
	}
	if p := inv.Proxmox; p != nil {
		ps := &agentpb.ProxmoxState{
			Version: text(p.Version), Quorate: p.Quorate, Subscription: text(p.Subscription),
			UpdatesPending: p.UpdatesPending, HaResources: p.HAResources, HaErrors: p.HAErrors,
			CephHealth: text(p.CephHealth),
		}
		for _, j := range capped(p.Replication, maxInvReplication) {
			ps.Replication = append(ps.Replication, &agentpb.ProxmoxReplication{
				Id: text(j.ID), Guest: invText(nil, j.Guest, maxInventoryText), Target: text(j.Target), LastSync: optTime(j.LastSync),
				FailCount: j.FailCount, Error: invText(r, j.Error, maxInventoryError),
			})
		}
		m.Proxmox = ps
	}
	return m
}

// invText redacts s and holds it to bound bytes of valid UTF-8.
func invText(r *secrets.Redactor, s string, bound int) string {
	return cutUTF8(strings.ToValidUTF8(r.Redact(s), "�"), bound)
}

func optTime(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}
