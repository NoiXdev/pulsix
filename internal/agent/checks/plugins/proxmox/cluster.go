package proxmox

import (
	"context"
	"strings"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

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
