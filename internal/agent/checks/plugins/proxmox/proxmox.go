// Package proxmox is the agent's Proxmox VE check plugin (backlog 3.133,
// spec docs/superpowers/specs/2026-11-27-proxmox-check-design.md). On a
// Proxmox VE node it reads the node's local API through pvesh as the
// agent's root user — no token, nothing set up in Proxmox — and reports
// the node itself, the guests it owns, the storages it sees and the
// cluster-wide state as observations, and the cluster's inventory
// (checks.Inventory) for the manager's cluster model.
//
// The agent's systemd unit is hardened (ProtectSystem=strict, its own
// mount namespace), so the plugin uses only sources that never activate a
// storage: /cluster/resources for guest and storage state, and backup
// listings only from storages that need no mount (slow.go). Every tick:
// /cluster/status, /cluster/resources, /nodes/{node}/status,
// /cluster/ha/status/current, /nodes/{node}/replication and, with Ceph,
// /cluster/ceph/status. Every refreshEvery: /storage, the subscription,
// the pending updates and the backup listings. Guest configurations and
// the root CA are read from /etc/pve.
//
// Items: "node", "cluster", "member/<node>", "storage/<id>",
// "qemu/<vmid>", "lxc/<vmid>", "replication/<job>"; metrics are prefixed
// "pve." (internal/checkplugins/proxmox.go lists them). The plugin reports
// facts, never a verdict: whether a guest should run is pve.should_run
// (onboot, HA wants it started, or listed in expected_running) next to
// its pve.status, and a rule decides.
package proxmox

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

// The manager's bounds on one node's inventory (internal/virt): the plugin
// cuts each list to them, in its sort order, and says so in the advisory
// error (fix round 1, I1).
const (
	maxGuests      = 2000
	maxStorages    = 256
	maxMembers     = 128
	maxReplication = 256
	maxMACs        = 32
)

// capList cuts s to n and records why.
func capList[T any](r *round, s []T, n int, what string) []T {
	if len(s) <= n {
		return s
	}
	r.errs = append(r.errs, fmt.Errorf("%d %s, only the first %d are reported", len(s), what, n))
	return s[:n]
}

// cephConf exists on a node of a cluster with Ceph set up.
const cephConf = "/etc/pve/ceph.conf"

var errNotANode = errors.New("not a Proxmox VE node")

type plugin struct {
	src Source
	now func() time.Time
	// configs and slow are this check key's caches (a StatefulPlugin's
	// instance is collected by one goroutine only).
	configs map[string]cachedConfig
	slow    slowTier
}

// New returns the plugin, reading the real node through pvesh.
func New() checks.Plugin { return &plugin{src: execSource{pvesh: pveshPath}, now: time.Now} }

func (p *plugin) Name() string { return "proxmox" }

// NewInstance returns a plugin with empty caches for one check key.
func (p *plugin) NewInstance() checks.Plugin { return &plugin{src: p.src, now: p.now} }

// Collect is CollectInventory without the inventory.
func (p *plugin) Collect(ctx context.Context, params map[string]any) ([]checks.Observation, error) {
	obs, _, err := p.CollectInventory(ctx, params)
	return obs, err
}

// round is one collection's readings.
type round struct {
	node      string
	cluster   *statusEntry
	members   []statusEntry
	resources []resource
	now       time.Time
	obs       []checks.Observation
	errs      []error
}

func (r *round) value(item, metric string, v float64) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return
	}
	r.obs = append(r.obs, checks.ValueObservation(item, metric, v))
}

func (r *round) label(item, metric, l string) {
	if l != "" && checks.ReportableLabel(l) {
		r.obs = append(r.obs, checks.LabelObservation(item, metric, l))
	}
}

func (r *round) fail(item string, metrics []string, err error) {
	r.errs = append(r.errs, err)
	for _, m := range metrics {
		r.obs = append(r.obs, checks.ErrObservation(item, m, err))
	}
}

func boolValue(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// CollectInventory reads the node and reports its observations and the
// cluster's inventory. Without /cluster/status, /cluster/resources or the
// root CA there is no inventory: an inventory missing its guests would
// make the manager forget them.
func (p *plugin) CollectInventory(ctx context.Context, params map[string]any) ([]checks.Observation, *checks.Inventory, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if !p.src.Node() {
		return []checks.Observation{checks.ErrObservation("node", "pve.version", errNotANode)}, nil, nil
	}
	filter, filtered, err := readSelection(params, "guests")
	if err != nil {
		return []checks.Observation{checks.ErrObservation("node", "pve.version", err)}, nil, err
	}
	expected, _, err := readSelection(params, "expected_running")
	if err != nil {
		return []checks.Observation{checks.ErrObservation("node", "pve.version", err)}, nil, err
	}
	r := &round{now: p.now()}
	if err := p.readStatus(ctx, r); err != nil {
		r.fail("node", []string{"pve.version"}, err)
		return r.obs, nil, errors.Join(r.errs...)
	}
	b, err := p.src.Get(ctx, "/cluster/resources")
	if err == nil {
		r.resources, err = decode[[]resource](b, "/cluster/resources")
	}
	if err != nil {
		r.fail("cluster", []string{"pve.nodes"}, err)
		p.nodeObservations(ctx, r)
		return r.obs, nil, errors.Join(r.errs...)
	}
	inv := &checks.Inventory{Kind: "proxmox", NodeName: r.node, Standalone: r.cluster == nil}
	if r.cluster != nil {
		inv.Name = r.cluster.Name
	} else {
		inv.Name = r.node
	}
	if fp, err := caFingerprint(p.src); err != nil {
		r.fail("cluster", []string{"pve.nodes"}, err)
		inv = nil
	} else {
		inv.Identity = identity(fp, clusterName(r.cluster), r.node)
	}

	var guests, storages []resource
	for _, res := range r.resources {
		if res.Node != r.node {
			continue
		}
		switch res.Type {
		case "qemu", "lxc":
			if !bool(res.Template) && (!filtered || filter.has(vmidString(res.VMID), res.Name)) {
				guests = append(guests, res)
			}
		case "storage":
			storages = append(storages, res)
		}
	}
	slices.SortFunc(guests, func(a, b resource) int { return int(a.VMID - b.VMID) })
	guests = capList(r, guests, maxGuests, "guests on this node")
	slices.SortFunc(storages, func(a, b resource) int { return strings.Compare(a.Storage, b.Storage) })
	storages = capList(r, storages, maxStorages, "storages on this node")
	r.members = capList(r, r.members, maxMembers, "cluster members")
	p.refreshSlow(ctx, r.node, storages, r.now)

	state := p.nodeObservations(ctx, r)
	ha := p.clusterObservations(ctx, r, state)
	for _, m := range r.members {
		r.value("member/"+m.Name, "pve.online", boolValue(bool(m.Online)))
		if inv != nil {
			inv.Members = append(inv.Members, checks.InventoryMember{Name: m.Name, Online: bool(m.Online)})
		}
	}
	for _, s := range storages {
		is := storageObservations(r, s)
		if inv != nil {
			inv.Storages = append(inv.Storages, is)
		}
	}
	configs := p.guestConfigs(r.node, guests, r.now)
	for _, g := range guests {
		ig := p.guestObservations(r, g, configs[g.Type+"/"+vmidString(g.VMID)], ha, expected)
		if inv != nil {
			inv.Guests = append(inv.Guests, ig)
		}
	}
	p.replicationObservations(ctx, r, state)
	if err := p.slow.backupErr(); err != nil {
		r.errs = append(r.errs, err)
	}
	if inv != nil {
		inv.Proxmox = state
	}
	return r.obs, inv, errors.Join(r.errs...)
}

func clusterName(c *statusEntry) string {
	if c == nil {
		return ""
	}
	return c.Name
}

// readStatus reads /cluster/status: this node's name, the cluster row (a
// standalone node has none) and the members.
func (p *plugin) readStatus(ctx context.Context, r *round) error {
	b, err := p.src.Get(ctx, "/cluster/status")
	if err != nil {
		return err
	}
	rows, err := decode[[]statusEntry](b, "/cluster/status")
	if err != nil {
		return err
	}
	for i := range rows {
		switch rows[i].Type {
		case "cluster":
			r.cluster = &rows[i]
		case "node":
			r.members = append(r.members, rows[i])
			if rows[i].Local {
				r.node = rows[i].Name
			}
		}
	}
	if r.node == "" {
		return errors.New("/cluster/status names no local node")
	}
	slices.SortFunc(r.members, func(a, b statusEntry) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

var nodeMetrics = []string{"pve.version", "pve.cpu_pct", "pve.memory_pct", "pve.load1"}

// nodeObservations reports the node itself and returns its Proxmox state
// for the inventory.
func (p *plugin) nodeObservations(ctx context.Context, r *round) *checks.ProxmoxState {
	state := &checks.ProxmoxState{UpdatesPending: int32(p.slow.updates), Subscription: p.slow.subscription}
	b, err := p.src.Get(ctx, "/nodes/"+r.node+"/status")
	var st nodeStatus
	if err == nil {
		st, err = decode[nodeStatus](b, "/nodes/"+r.node+"/status")
	}
	if err != nil {
		r.fail("node", nodeMetrics, err)
	} else {
		state.Version = managerVersion(st.PVEVersion)
		r.label("node", "pve.version", state.Version)
		r.value("node", "pve.cpu_pct", float64(st.CPU)*100)
		if st.Memory.Total > 0 {
			r.value("node", "pve.memory_pct", float64(st.Memory.Used)/float64(st.Memory.Total)*100)
		}
		if len(st.LoadAvg) > 0 {
			r.value("node", "pve.load1", float64(st.LoadAvg[0]))
		}
	}
	if p.slow.subErr != nil {
		r.fail("node", []string{"pve.subscription"}, p.slow.subErr)
	} else {
		r.label("node", "pve.subscription", p.slow.subscription)
	}
	if p.slow.updatesErr != nil {
		r.fail("node", []string{"pve.updates_pending"}, p.slow.updatesErr)
	} else if p.slow.updates >= 0 {
		r.value("node", "pve.updates_pending", float64(p.slow.updates))
	}
	return state
}

// managerVersion extracts "8.2.4" from "pve-manager/8.2.4/faa83925c9641325".
func managerVersion(s string) string {
	parts := strings.Split(s, "/")
	if len(parts) >= 2 && parts[0] == "pve-manager" {
		return parts[1]
	}
	return s
}

// haGuest is HA's view of one guest.
type haGuest struct {
	requested string
	state     string
}

// clusterObservations reports the cluster-wide state every node sees, and
// returns HA's view of the guests by "<type>/<vmid>".
func (p *plugin) clusterObservations(ctx context.Context, r *round, state *checks.ProxmoxState) map[string]haGuest {
	online := 0
	for _, m := range r.members {
		if m.Online {
			online++
		}
	}
	total := len(r.members)
	state.Quorate = true
	if r.cluster != nil {
		state.Quorate = bool(r.cluster.Quorate)
		r.value("cluster", "pve.quorate", boolValue(state.Quorate))
		if r.cluster.Nodes > 0 {
			total = int(r.cluster.Nodes)
		}
	}
	r.value("cluster", "pve.nodes", float64(total))
	r.value("cluster", "pve.nodes_online", float64(online))

	ha := map[string]haGuest{}
	b, err := p.src.Get(ctx, "/cluster/ha/status/current")
	var rows []haEntry
	if err == nil {
		rows, err = decode[[]haEntry](b, "/cluster/ha/status/current")
	}
	if err != nil {
		r.fail("cluster", []string{"pve.ha_resources", "pve.ha_errors"}, err)
	} else {
		for _, e := range rows {
			if e.Type != "service" {
				continue
			}
			st := e.CRMState
			if st == "" {
				st = e.State
			}
			state.HAResources++
			if st == "error" {
				state.HAErrors++
			}
			if key, ok := haKey(e.SID); ok {
				ha[key] = haGuest{requested: e.RequestState, state: st}
			}
		}
		r.value("cluster", "pve.ha_resources", float64(state.HAResources))
		r.value("cluster", "pve.ha_errors", float64(state.HAErrors))
	}

	if _, err := p.src.ReadFile(cephConf); err == nil {
		b, err := p.src.Get(ctx, "/cluster/ceph/status")
		var cs cephStatus
		if err == nil {
			cs, err = decode[cephStatus](b, "/cluster/ceph/status")
		}
		if err != nil {
			r.fail("cluster", []string{"pve.ceph_health"}, err)
		} else {
			state.CephHealth = cs.Health.Status
			r.label("cluster", "pve.ceph_health", state.CephHealth)
		}
	}
	return ha
}

// haKey maps an HA service ID ("vm:100", "ct:200") to "<type>/<vmid>".
func haKey(sid string) (string, bool) {
	kind, id, ok := strings.Cut(sid, ":")
	if !ok {
		return "", false
	}
	switch kind {
	case "vm":
		return "qemu/" + id, true
	case "ct":
		return "lxc/" + id, true
	}
	return "", false
}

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
		UptimeSeconds: int64(g.Uptime), LastBackup: p.slow.backups[vmid], SMBIOSUUID: cfg.uuid, MACs: cfg.macs,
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
