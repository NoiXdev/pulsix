package checkplugins

import (
	"slices"
	"strconv"
	"strings"
)

// proxmoxPlugin: Proxmox VE node, guest, storage and cluster state (backlog
// 3.133), read by the node's own agent through the local API. guests
// optionally limits the guests reported (VMIDs or names); expected_running
// names guests that must run besides those that start on boot or that HA
// wants started — the plugin reports pve.should_run, a rule judges it.
// Items: "node", "cluster", "member/<node>", "storage/<id>", "qemu/<vmid>",
// "lxc/<vmid>", "replication/<job>" (internal/agent/checks/plugins/proxmox).
func proxmoxPlugin() Descriptor {
	guestList := func(name string) ParamSpec {
		return ParamSpec{Name: name, Type: TypeList, MaxEntries: 256, MaxBytes: 128, Format: FormatNoControl}
	}
	return Descriptor{
		Name:      "proxmox",
		Runs:      Agent,
		Params:    []ParamSpec{guestList("guests"), guestList("expected_running")},
		ItemParam: "guests",
		ItemAsked: proxmoxItemAsked,
		Metrics: []MetricSpec{
			// item "node"
			{Name: "pve.version", Kind: Discrete},
			{Name: "pve.cpu_pct", Kind: Numeric},
			{Name: "pve.memory_pct", Kind: Numeric, Aggregate: AggMax},
			{Name: "pve.load1", Kind: Numeric},
			{Name: "pve.subscription", Kind: Discrete},
			{Name: "pve.updates_pending", Kind: Numeric},
			// item "cluster"
			{Name: "pve.quorate", Kind: Numeric},
			{Name: "pve.nodes", Kind: Numeric},
			{Name: "pve.nodes_online", Kind: Numeric},
			{Name: "pve.ha_resources", Kind: Numeric},
			{Name: "pve.ha_errors", Kind: Numeric},
			{Name: "pve.ceph_health", Kind: Discrete},
			// item "member/<node>"
			{Name: "pve.online", Kind: Numeric},
			// item "storage/<id>"
			{Name: "pve.active", Kind: Numeric},
			{Name: "pve.used_pct", Kind: Numeric, Aggregate: AggMax},
			{Name: "pve.used_bytes", Kind: Numeric},
			{Name: "pve.total_bytes", Kind: Numeric, Aggregate: AggNone},
			// items "qemu/<vmid>" and "lxc/<vmid>" (pve.cpu_pct and
			// pve.memory_pct too, against the guest's own limits)
			{Name: "pve.status", Kind: Discrete},
			{Name: "pve.should_run", Kind: Numeric},
			{Name: "pve.memory_bytes", Kind: Numeric},
			{Name: "pve.uptime_seconds", Kind: Numeric},
			{Name: "pve.backup_age_seconds", Kind: Numeric},
			{Name: "pve.ha_state", Kind: Discrete},
			// item "replication/<job>"
			{Name: "pve.replication_fail_count", Kind: Numeric},
			{Name: "pve.replication_last_sync_age_seconds", Kind: Numeric},
		},
	}
}

// proxmoxItemAsked: every item that is not a guest is always asked. A
// guest item ("qemu/<vmid>", "lxc/<vmid>") is asked while guests is empty,
// when guests names its VMID, or when guests holds a name — the manager
// cannot tell a guest's name from its item.
func proxmoxItemAsked(_ map[string]any, entries []string, item string) bool {
	kind, vmid, ok := strings.Cut(item, "/")
	if !ok || (kind != "qemu" && kind != "lxc") || len(entries) == 0 {
		return true
	}
	if slices.Contains(entries, vmid) {
		return true
	}
	return slices.ContainsFunc(entries, func(e string) bool {
		_, err := strconv.ParseUint(e, 10, 32)
		return err != nil
	})
}
