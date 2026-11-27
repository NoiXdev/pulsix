package proxmox

import (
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
func (p *plugin) clusterObservations(r *round, state *checks.ProxmoxState) map[string]haGuest {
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

	// HA: what it is asked to keep from its configuration file, its
	// current state per guest from /cluster/resources (hastate).
	ha := map[string]haGuest{}
	if cfg, err := p.haConfig(); err != nil {
		r.fail("cluster", []string{"pve.ha_resources", "pve.ha_errors"}, err)
	} else {
		state.HAResources = int32(len(cfg))
		for key, requested := range cfg {
			ha[key] = haGuest{requested: requested}
		}
		for _, res := range r.resources {
			if (res.Type != "qemu" && res.Type != "lxc") || res.HAState == "" {
				continue
			}
			key := res.Type + "/" + vmidString(res.VMID)
			h := ha[key]
			h.state = res.HAState
			ha[key] = h
			if res.HAState == "error" {
				state.HAErrors++
			}
		}
		r.value("cluster", "pve.ha_resources", float64(state.HAResources))
		r.value("cluster", "pve.ha_errors", float64(state.HAErrors))
	}

	// Ceph health comes from the slow tier (one pvesh call per refresh).
	if r.slow.cephSeen {
		if r.slow.cephErr != nil {
			r.fail("cluster", []string{"pve.ceph_health"}, r.slow.cephErr)
		} else {
			state.CephHealth = r.slow.ceph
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

// cephHere reports whether the cluster has Ceph and this node has it
// installed.
func (p *plugin) cephHere() bool {
	for _, f := range []string{cephConf, localCephConf} {
		if _, err := p.src.ReadFile(f); err != nil {
			return false
		}
	}
	return true
}

// cephNotHere recognises the answers of a node without Ceph installed or
// initialised, which are no Ceph health to report: on Proxmox VE 9.1,
// "binary not installed: /usr/bin/ceph-mon" (recorded by the spike).
func cephNotHere(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not installed") || strings.Contains(msg, "not initialized") || strings.Contains(msg, "not initialised")
}
