// Package virt is the manager's virtualization-cluster domain (backlog
// 3.133, spec docs/superpowers/specs/2026-11-27-proxmox-check-design.md):
// clusters, their nodes, guests and storages, kept from the inventory the
// nodes' agents send (RecordInventory), a migrated guest moved and its
// items on the old node forgotten at once, and each guest linked to its own
// Pulsix host where one matches (link.go). The model is generic; only the
// kind "proxmox" exists.
package virt

import (
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Sentinel errors.
var (
	// ErrInvalidInput: an inventory over the bounds (the agent cuts first,
	// so this means the agent lied).
	ErrInvalidInput = errors.New("invalid input")
	// ErrNotFound: no such cluster in the organization.
	ErrNotFound = errors.New("not found")
	// ErrClusterReporting: an operator asked to delete a cluster a node
	// still reports into (fix round 2, R21).
	ErrClusterReporting = errors.New("a node still reports into this cluster")
)

// KindProxmox is the one cluster kind built.
const KindProxmox = "proxmox"

// The inventory's bounds (the agent's internal/agent/inventory.go cuts
// its texts to the same).
const (
	MaxGuests      = 2000
	MaxStorages    = 256
	MaxMembers     = 128
	MaxReplication = 256
	MaxMACs        = 32
	MaxText        = 255
	MaxErrorText   = 1024
)

// Inventory is one node's report (the wire's VirtualizationInventory).
type Inventory struct {
	CheckKey   string
	At         time.Time
	Kind       string
	Identity   string
	Name       string
	Standalone bool
	NodeName   string
	Members    []Member
	Guests     []Guest
	Storages   []Storage
	Proxmox    *ProxmoxState
}

// Member is one cluster member as a node sees it.
type Member struct {
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

// Guest is one guest a node reports.
type Guest struct {
	ID             string
	Type           string
	Name           string
	Status         string
	ShouldRun      bool
	HAState        string
	CPU            float64
	CPUs           float64
	MemoryBytes    uint64
	MemoryMaxBytes uint64
	UptimeSeconds  int64
	LastBackup     time.Time // zero: none known
	SMBIOSUUID     string
	MACs           []string
}

// Storage is one storage as a node sees it.
type Storage struct {
	Name       string
	Type       string
	Shared     bool
	Active     bool
	UsedBytes  uint64
	TotalBytes uint64
}

// ProxmoxState is a Proxmox VE node's own state.
type ProxmoxState struct {
	Version        string        `json:"version,omitempty"`
	Quorate        bool          `json:"quorate"`
	Subscription   string        `json:"subscription,omitempty"`
	UpdatesPending int32         `json:"updates_pending"`
	HAResources    int32         `json:"ha_resources"`
	HAErrors       int32         `json:"ha_errors"`
	CephHealth     string        `json:"ceph_health,omitempty"`
	Replication    []Replication `json:"replication,omitempty"`
}

// Replication is one replication job of a node.
type Replication struct {
	ID        string     `json:"id"`
	Guest     string     `json:"guest"`
	Target    string     `json:"target"`
	LastSync  *time.Time `json:"last_sync,omitempty"`
	FailCount int32      `json:"fail_count"`
	Error     string     `json:"error,omitempty"`
}

// validate holds an inventory to the bounds.
func (inv Inventory) validate() error {
	bad := func(what string) error { return fmt.Errorf("%w: inventory %s", ErrInvalidInput, what) }
	text := func(s string) bool { return len(s) <= MaxText && utf8.ValidString(s) }
	switch {
	case inv.Kind != KindProxmox:
		return bad("kind must be proxmox")
	case inv.CheckKey == "" || !text(inv.CheckKey):
		return bad("check key")
	case inv.Identity == "" || !text(inv.Identity):
		return bad("identity")
	case inv.NodeName == "" || !text(inv.NodeName) || !text(inv.Name):
		return bad("names")
	case len(inv.Guests) > MaxGuests || len(inv.Storages) > MaxStorages || len(inv.Members) > MaxMembers:
		return bad("over its bounds")
	}
	for _, m := range inv.Members {
		if !text(m.Name) {
			return bad("member name")
		}
	}
	seen := make(map[string]bool, len(inv.Guests))
	for _, g := range inv.Guests {
		if !validGuestID(g.ID) || seen[g.ID] || len(g.MACs) > MaxMACs {
			return bad("guest id or MACs")
		}
		if g.Type != "qemu" && g.Type != "lxc" {
			return bad("guest type")
		}
		seen[g.ID] = true
		for _, s := range append([]string{g.ID, g.Type, g.Name, g.Status, g.HAState, g.SMBIOSUUID}, g.MACs...) {
			if !text(s) {
				return bad("guest text")
			}
		}
	}
	for _, s := range inv.Storages {
		if s.Name == "" || !text(s.Name) || !text(s.Type) {
			return bad("storage")
		}
	}
	if p := inv.Proxmox; p != nil {
		if len(p.Replication) > MaxReplication || !text(p.Version) || !text(p.Subscription) || !text(p.CephHealth) {
			return bad("proxmox state")
		}
		for _, j := range p.Replication {
			if !text(j.ID) || !text(j.Guest) || !text(j.Target) || len(j.Error) > MaxErrorText || !utf8.ValidString(j.Error) {
				return bad("replication job")
			}
		}
	}
	return nil
}

// validGuestID: a Proxmox VMID, 1 to 10 digits (fix round 1, M9).
func validGuestID(id string) bool {
	if id == "" || len(id) > 10 {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// LinkState is a guest's link to its own Pulsix host.
type LinkState string

const (
	// LinkNone: no host matches, or another guest won the one that does.
	LinkNone LinkState = "none"
	// LinkLinked: the guest is linked to MatchHost.
	LinkLinked LinkState = "linked"
	// LinkAmbiguous: several hosts match the guest.
	LinkAmbiguous LinkState = "ambiguous"
	// LinkContested: several guests match MatchHost alone and none wins.
	LinkContested LinkState = "contested"
)

// ClusterSummary is one row of the cluster list.
type ClusterSummary struct {
	ID            uuid.UUID
	Kind          string
	Name          string
	Standalone    bool
	Nodes         int
	Members       int
	MembersOnline int
	Guests        int
	GuestsRunning int
	Quorate       *bool
	UpdatedAt     time.Time
}

// ClusterState is a cluster's kind state as the last reporting node saw
// it, stored in virt_clusters.extra.
type ClusterState struct {
	Members     []Member  `json:"members"`
	Quorate     *bool     `json:"quorate,omitempty"`
	HAResources int32     `json:"ha_resources"`
	HAErrors    int32     `json:"ha_errors"`
	CephHealth  string    `json:"ceph_health,omitempty"`
	ReportedBy  string    `json:"reported_by"`
	ReportedAt  time.Time `json:"reported_at"`
}

// NodeState is a node's kind state, stored in virt_nodes.extra.
type NodeState struct {
	Version        string        `json:"version,omitempty"`
	Subscription   string        `json:"subscription,omitempty"`
	UpdatesPending int32         `json:"updates_pending"`
	Quorate        bool          `json:"quorate"`
	Replication    []Replication `json:"replication,omitempty"`
}

// ClusterView is the cluster page.
type ClusterView struct {
	Summary  ClusterSummary
	State    ClusterState
	Nodes    []NodeView
	Guests   []GuestView
	Storages []StorageView
}

// NodeView is one member of a cluster: a node with a Pulsix host, or a
// member only the other nodes report (HostID nil).
type NodeView struct {
	Name       string
	Online     *bool
	HostID     *uuid.UUID
	HostName   string
	State      NodeState
	ReportedAt *time.Time
}

// GuestView is one guest row.
type GuestView struct {
	ID             string
	Type           string
	Name           string
	Status         string
	ShouldRun      bool
	HAState        string
	CPU            float64
	CPUs           float64
	MemoryBytes    int64
	MemoryMaxBytes int64
	UptimeSeconds  int64
	LastBackup     *time.Time
	NodeHostID     uuid.UUID
	NodeName       string
	Link           LinkState
	// LinkedHostID and LinkedHostName are set while Link is linked.
	LinkedHostID   *uuid.UUID
	LinkedHostName string
	ReportedAt     time.Time
}

// StorageView is one storage on one node.
type StorageView struct {
	NodeHostID uuid.UUID
	NodeName   string
	Name       string
	Type       string
	Shared     bool
	Active     bool
	UsedBytes  int64
	TotalBytes int64
}

// HostView is what a host page shows: the host's node with its guests,
// the guest the host is (its own agent runs inside it), and whether to
// offer turning Proxmox monitoring on.
type HostView struct {
	Node *HostNode
	// Guest is set when the host is linked to a guest.
	Guest *Placement
	// Ambiguous: several guests match this host and none is linked.
	Ambiguous bool
	// ProxmoxDetected: the host reports pve_version and no proxmox check
	// runs on it.
	ProxmoxDetected bool
}

// HostNode is a host's node in its cluster.
type HostNode struct {
	ClusterID   uuid.UUID
	ClusterName string
	Kind        string
	Name        string
	State       NodeState
	ReportedAt  time.Time
	Guests      []GuestView
}

// Placement is where a linked guest runs now.
type Placement struct {
	ClusterID   uuid.UUID
	ClusterName string
	Kind        string
	NodeName    string
	NodeHostID  uuid.UUID
	GuestID     string
	Type        string
	Name        string
}
