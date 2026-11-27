package proxmox

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

func storageObservations(r *round, s resource) checks.InventoryStorage {
	item := "storage/" + s.Storage
	active := s.Status == "available"
	is := checks.InventoryStorage{Name: s.Storage, Type: s.PluginType, Shared: bool(s.Shared), Active: active}
	if !checks.ReportableItem(item) {
		return is
	}
	r.value(item, "pve.active", boolValue(active))
	if !active {
		return is // an inactive storage reports no usage
	}
	is.UsedBytes, is.TotalBytes = uint64(s.Disk), uint64(s.MaxDisk)
	r.value(item, "pve.used_bytes", float64(s.Disk))
	r.value(item, "pve.total_bytes", float64(s.MaxDisk))
	if s.MaxDisk > 0 {
		r.value(item, "pve.used_pct", float64(s.Disk)/float64(s.MaxDisk)*100)
	}
	return is
}

func (p *plugin) guestObservations(r *round, g resource, cfg guestConfig, ha map[string]haGuest, expected selection) checks.InventoryGuest {
	vmid := vmidString(g.VMID)
	item := g.Type + "/" + vmid
	h, managed := ha[item]
	if g.HAState != "" && h.state == "" {
		h.state = g.HAState
	}
	should := cfg.onboot || h.requested == "started" || expected.has(vmid, g.Name)
	ig := checks.InventoryGuest{
		ID: vmid, Type: g.Type, Name: g.Name, Status: g.Status, ShouldRun: should, HAState: h.state,
		CPU: float64(g.CPU), CPUs: float64(g.MaxCPU), MemoryBytes: uint64(g.Mem), MemoryMaxBytes: uint64(g.MaxMem),
		UptimeSeconds: int64(g.Uptime), LastBackup: r.slow.backups[vmid], SMBIOSUUID: cfg.uuid, MACs: cfg.macs,
	}
	r.label(item, "pve.status", g.Status)
	r.value(item, "pve.should_run", boolValue(should))
	r.value(item, "pve.cpu_pct", float64(g.CPU)*100)
	r.value(item, "pve.memory_bytes", float64(g.Mem))
	if g.MaxMem > 0 {
		r.value(item, "pve.memory_pct", float64(g.Mem)/float64(g.MaxMem)*100)
	}
	r.value(item, "pve.uptime_seconds", float64(g.Uptime))
	if t := ig.LastBackup; !t.IsZero() {
		r.value(item, "pve.backup_age_seconds", math.Max(0, r.now.Sub(t).Seconds()))
	}
	if managed || g.HAState != "" {
		r.label(item, "pve.ha_state", h.state)
	}
	return ig
}

func (p *plugin) replicationObservations(ctx context.Context, r *round, state *checks.ProxmoxState) {
	b, err := p.src.Get(ctx, "/nodes/"+r.node+"/replication")
	var jobs []replicationJob
	if err == nil {
		jobs, err = decode[[]replicationJob](b, "/nodes/"+r.node+"/replication")
	}
	if err != nil {
		r.errs = append(r.errs, err)
		return
	}
	slices.SortFunc(jobs, func(a, b replicationJob) int { return strings.Compare(a.ID, b.ID) })
	jobs = capList(r, jobs, maxReplication, "replication jobs")
	for _, j := range jobs {
		item := "replication/" + j.ID
		if j.ID == "" || !checks.ReportableItem(item) {
			continue
		}
		pj := checks.ProxmoxReplication{ID: j.ID, Guest: strconv.FormatInt(int64(j.Guest), 10), Target: j.Target,
			FailCount: int32(j.FailCount), Error: j.Error}
		r.value(item, "pve.replication_fail_count", float64(j.FailCount))
		if j.LastSync > 0 {
			pj.LastSync = time.Unix(int64(j.LastSync), 0).UTC()
			r.value(item, "pve.replication_last_sync_age_seconds", math.Max(0, r.now.Sub(pj.LastSync).Seconds()))
		}
		state.Replication = append(state.Replication, pj)
	}
}
