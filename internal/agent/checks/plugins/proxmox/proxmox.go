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
// storage and never take a cluster file system lock. Each pvesh call costs
// about 1.3 CPU-seconds (the spike of 2026-11-27), so a round makes one,
// /cluster/resources (guest, storage and node state), and reads the rest
// from files: /etc/pve/.members, /etc/pve/ha/resources.cfg,
// /etc/pve/replication.cfg, /var/lib/pve-manager/pve-replication-state.json,
// /proc/loadavg, the root CA and the guests' configurations (files.go,
// config.go). Every refreshEvery, in the background (slow.go): the node's
// version, Ceph health, the subscription, the pending updates, /storage,
// the backup listings of storages that need no mount and the backup task
// history (tasks.go).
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
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
	"github.com/noixdev/pulsix/internal/agent/rootpath"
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

// cephConf exists on every node of a cluster with Ceph set up;
// localCephConf only on the nodes Ceph is installed on (pveceph install
// links it to cephConf). A node without Ceph packages cannot read the
// status, so both must be there (fix round 1, M2).
const (
	cephConf      = "/etc/pve/ceph.conf"
	localCephConf = "/etc/ceph/ceph.conf"
)

var errNotANode = errors.New("not a Proxmox VE node")

type plugin struct {
	src Source
	now func() time.Time
	// life ends when the scheduler closes this check's instance; stop
	// ends it.
	life context.Context
	stop context.CancelFunc
	// configs and slow are this check key's caches (a StatefulPlugin's
	// instance is collected by one goroutine only).
	configs map[string]cachedConfig
	// slowState is the slow tier, refreshed in the background (slow.go).
	slowState slowState
}

// New returns the plugin, reading the real node through pvesh.
// As root, pvesh must pass the root-only path check before every call.
func New() checks.Plugin {
	return &plugin{src: execSource{pvesh: pveshPath, safe: rootpath.ForProcess()}, now: time.Now}
}

func (p *plugin) Name() string { return "proxmox" }

// NewInstance returns a plugin with empty caches for one check key.
func (p *plugin) NewInstance() checks.Plugin {
	life, stop := context.WithCancel(context.Background())
	return &plugin{src: p.src, now: p.now, life: life, stop: stop}
}

// Close ends the instance's background refresh (fix round 2, N5): the
// scheduler calls it when the check is removed or restarted, or stops
// with the agent. Its pvesh calls end with it, their process group killed
// (source_unix.go).
func (p *plugin) Close() {
	if p.stop != nil {
		p.stop()
	}
}

// lifetime is the instance's context; a plugin not made by NewInstance
// (tests) lives for ever.
func (p *plugin) lifetime() context.Context {
	if p.life == nil {
		return context.Background()
	}
	return p.life
}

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
	// slow is the slow tier's last finished refresh (slow.go).
	slow slowTier
	obs  []checks.Observation
	errs []error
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
// cluster's inventory. The round costs one pvesh call, /cluster/resources;
// everything else is a file (files.go) or the slow tier's last refresh
// (slow.go). Without .members, /cluster/resources or the root CA there is
// no inventory: an inventory missing its guests would make the manager
// forget them.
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
	r := &round{now: p.now(), slow: p.slowSnapshot()}
	if err := p.readMembers(r); err != nil {
		r.fail("node", []string{"pve.version"}, err)
		return r.obs, nil, errors.Join(r.errs...)
	}
	b, err := p.src.Get(ctx, "/cluster/resources")
	if err == nil {
		r.resources, err = decode[[]resource](b, "/cluster/resources")
	}
	if err != nil {
		r.fail("cluster", []string{"pve.nodes"}, err)
		p.nodeObservations(r)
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
	p.maybeRefreshSlow(r.node, storages, r.now)

	state := p.nodeObservations(r)
	ha := p.clusterObservations(r, state)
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
	p.replicationObservations(r, guests, state)
	if err := r.slow.backupErr(); err != nil {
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
