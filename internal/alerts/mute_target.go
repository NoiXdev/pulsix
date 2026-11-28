package alerts

import (
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

// MuteTarget is what a maintenance window has to cover to mute an alert
// (backlog 3.133a, plan R11): a host, a cluster, or both. A guest's cluster
// alert names its guest too, so the node the guest is on at that moment
// counts as its host (the window lookup reads it from the inventory).
type MuteTarget struct {
	HostID, ClusterID uuid.UUID
	// GuestID is the VMID of a cluster alert's guest item ("" otherwise).
	GuestID string
	// VantageHostID is the probing agent's host of a per-vantage alert
	// (backlog 3.77 R14): a window covering that host mutes the alert as
	// well as one covering its target, since the fault is most likely at
	// the probing point. uuid.Nil on every other alert and for the
	// manager's vantage.
	VantageHostID uuid.UUID
}

// MuteTarget is the subject's target: its host, its cluster, and for a
// cluster alert on a qemu/<id> or lxc/<id> item, that guest.
func (s Subject) MuteTarget() MuteTarget {
	t := MuteTarget{HostID: s.HostID, ClusterID: s.ClusterID}
	if s.Vantage != "" && s.Vantage != rules.VantageManager {
		if id, err := uuid.Parse(s.Vantage); err == nil {
			t.VantageHostID = id
		}
	}
	if s.HostID == uuid.Nil && s.ClusterID != uuid.Nil {
		for _, p := range []string{"qemu/", "lxc/"} {
			if id, ok := strings.CutPrefix(s.Item, p); ok {
				t.GuestID = id
			}
		}
	}
	return t
}

// HostTarget is the target of a host's own alerts.
func HostTarget(hostID uuid.UUID) MuteTarget { return MuteTarget{HostID: hostID} }
