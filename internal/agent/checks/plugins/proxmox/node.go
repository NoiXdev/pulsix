package proxmox

import (
	"context"
	"strings"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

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
