package agentapi

// Virtualization inventories (backlog 3.133): a node's agent reports the
// cluster it is part of; the virt domain keeps clusters, nodes, guests and
// storages, and links guests to their own hosts by the machine_uuid and
// macs facts.

import (
	"context"
	"errors"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/virt"
)

// recordInventory hands one inventory to the virt domain. An inventory
// over the bounds is dropped with a log and never ends the stream (fix
// round 1, I1): a node with more replication jobs than the bound is an
// honest agent, and ending its stream every round would take its checks,
// probes and heartbeats down with the inventory. A nil port drops it with
// a log.
func (s *Service) recordInventory(ctx context.Context, agent agents.AgentIdentity, m *agentpb.VirtualizationInventory) error {
	if s.deps.Virt == nil {
		s.logger().WarnContext(ctx, "virtualization inventory received but no virt service is wired; dropping",
			"serial", agent.Serial, "host_id", agent.HostID)
		return nil
	}
	err := s.deps.Virt.RecordInventory(ctx, agent.OrgID, agent.HostID, inventoryOf(m))
	if errors.Is(err, virt.ErrInvalidInput) {
		s.logger().WarnContext(ctx, "virtualization inventory refused and dropped",
			"serial", agent.Serial, "host_id", agent.HostID, "check_key", m.GetCheckKey(), "err", err)
		return nil
	}
	return err
}

// relinkAfterFacts relinks the organization's guests when the facts carry
// an identifier a guest can match. A failure is logged: the next facts or
// inventory relinks again.
func (s *Service) relinkAfterFacts(ctx context.Context, agent agents.AgentIdentity, facts map[string]string) {
	if s.deps.Virt == nil || (facts["machine_uuid"] == "" && facts["macs"] == "") {
		return
	}
	if err := s.deps.Virt.HostFactsChanged(ctx, agent.OrgID, agent.HostID, facts["machine_uuid"], facts["macs"]); err != nil {
		s.logger().WarnContext(ctx, "relink guests after facts; the next facts or inventory relinks again",
			"org_id", agent.OrgID, "host_id", agent.HostID, "err", err)
	}
}

// inventoryOf maps the wire message to the domain's input, as sent; the
// virt service validates it.
func inventoryOf(m *agentpb.VirtualizationInventory) virt.Inventory {
	inv := virt.Inventory{
		CheckKey: m.GetCheckKey(), At: m.GetAt().AsTime(), Kind: m.GetKind(), Identity: m.GetIdentity(), Name: m.GetName(),
		Standalone: m.GetStandalone(), NodeName: m.GetNodeName(),
	}
	for _, x := range m.GetMembers() {
		inv.Members = append(inv.Members, virt.Member{Name: x.GetName(), Online: x.GetOnline()})
	}
	for _, g := range m.GetGuests() {
		vg := virt.Guest{
			ID: g.GetId(), Type: g.GetType(), Name: g.GetName(), Status: g.GetStatus(), ShouldRun: g.GetShouldRun(),
			HAState: g.GetHaState(), CPU: g.GetCpu(), CPUs: g.GetCpus(), MemoryBytes: g.GetMemoryBytes(),
			MemoryMaxBytes: g.GetMemoryMaxBytes(), UptimeSeconds: g.GetUptimeSeconds(), SMBIOSUUID: g.GetSmbiosUuid(), MACs: g.GetMacs(),
		}
		if g.GetLastBackup() != nil {
			vg.LastBackup = g.GetLastBackup().AsTime()
		}
		inv.Guests = append(inv.Guests, vg)
	}
	for _, st := range m.GetStorages() {
		inv.Storages = append(inv.Storages, virt.Storage{Name: st.GetName(), Type: st.GetType(), Shared: st.GetShared(),
			Active: st.GetActive(), UsedBytes: st.GetUsedBytes(), TotalBytes: st.GetTotalBytes()})
	}
	if p := m.GetProxmox(); p != nil {
		ps := &virt.ProxmoxState{Version: p.GetVersion(), Quorate: p.GetQuorate(), Subscription: p.GetSubscription(),
			UpdatesPending: p.GetUpdatesPending(), HAResources: p.GetHaResources(), HAErrors: p.GetHaErrors(), CephHealth: p.GetCephHealth()}
		for _, j := range p.GetReplication() {
			r := virt.Replication{ID: j.GetId(), Guest: j.GetGuest(), Target: j.GetTarget(), FailCount: j.GetFailCount(), Error: j.GetError()}
			if j.GetLastSync() != nil {
				t := j.GetLastSync().AsTime()
				r.LastSync = &t
			}
			ps.Replication = append(ps.Replication, r)
		}
		inv.Proxmox = ps
	}
	return inv
}
