package proxmox

import (
	"strings"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

// nodeObservations reports the node itself — CPU and memory from its
// /cluster/resources row, the load from /proc/loadavg, the version,
// subscription and pending updates from the slow tier — and returns its
// Proxmox state for the inventory.
func (p *plugin) nodeObservations(r *round) *checks.ProxmoxState {
	state := &checks.ProxmoxState{UpdatesPending: int32(r.slow.updates), Subscription: r.slow.subscription, Version: r.slow.version}
	for _, res := range r.resources {
		if res.Type != "node" || res.Node != r.node {
			continue
		}
		r.value("node", "pve.cpu_pct", float64(res.CPU)*100)
		if res.MaxMem > 0 {
			r.value("node", "pve.memory_pct", float64(res.Mem)/float64(res.MaxMem)*100)
		}
	}
	if l, err := p.load1(); err != nil {
		r.fail("node", []string{"pve.load1"}, err)
	} else {
		r.value("node", "pve.load1", l)
	}
	switch {
	case r.slow.versionErr != nil:
		r.fail("node", []string{"pve.version"}, r.slow.versionErr)
	default:
		r.label("node", "pve.version", r.slow.version)
	}
	if r.slow.subErr != nil {
		r.fail("node", []string{"pve.subscription"}, r.slow.subErr)
	} else {
		r.label("node", "pve.subscription", r.slow.subscription)
	}
	if r.slow.updatesErr != nil {
		r.fail("node", []string{"pve.updates_pending"}, r.slow.updatesErr)
	} else if r.slow.updates >= 0 {
		r.value("node", "pve.updates_pending", float64(r.slow.updates))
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
