package checks

// Inventories (backlog 3.133): a check whose subject is a virtualization
// cluster reports, next to its observations, a snapshot of the cluster as
// this host sees it — its members, the guests this node owns and the
// storages it sees. That does not fit the observation model (one item,
// one metric, one value), so it travels as its own message: the
// scheduler hands it to the inventory sink right after the round's
// results, and the session sends it (internal/agent, inventory.go).

import (
	"context"
	"time"
)

// InventoryPlugin is a Plugin that also reports an inventory. The
// scheduler calls CollectInventory instead of Collect; a nil inventory
// means none this round (the host is not a node, or reading failed), and
// the manager keeps the previous one. Its error is advisory, as Collect's.
type InventoryPlugin interface {
	Plugin
	CollectInventory(ctx context.Context, params map[string]any) ([]Observation, *Inventory, error)
}

// InventoryReport is one round's inventory stamped with its check key and
// time, as the inventory sink receives it.
type InventoryReport struct {
	CheckKey  string
	At        time.Time
	Inventory Inventory
}

// Inventory is the generic cluster model (spec "Generic cluster model"):
// only Proxmox VE fills it today.
type Inventory struct {
	Kind       string
	Identity   string
	Name       string
	Standalone bool
	NodeName   string
	Members    []InventoryMember
	Guests     []InventoryGuest
	Storages   []InventoryStorage
	// Proxmox is the kind's own state, for Kind "proxmox".
	Proxmox *ProxmoxState
}

// InventoryMember is one cluster member as this node sees it.
type InventoryMember struct {
	Name   string
	Online bool
}

// InventoryGuest is one guest this node owns.
type InventoryGuest struct {
	ID        string
	Type      string
	Name      string
	Status    string
	ShouldRun bool
	HAState   string
	// CPU is the share of its cores in use (0..1), CPUs how many it may use.
	CPU            float64
	CPUs           float64
	MemoryBytes    uint64
	MemoryMaxBytes uint64
	UptimeSeconds  int64
	// LastBackup is zero when no backup is known.
	LastBackup time.Time
	SMBIOSUUID string
	MACs       []string
}

// InventoryStorage is one storage as this node sees it.
type InventoryStorage struct {
	Name       string
	Type       string
	Shared     bool
	Active     bool
	UsedBytes  uint64
	TotalBytes uint64
}

// ProxmoxState is what a Proxmox VE node adds to its inventory.
type ProxmoxState struct {
	Version      string
	Quorate      bool
	Subscription string
	// UpdatesPending is -1 when unknown.
	UpdatesPending int32
	HAResources    int32
	HAErrors       int32
	CephHealth     string
	Replication    []ProxmoxReplication
}

// ProxmoxReplication is one replication job of this node.
type ProxmoxReplication struct {
	ID     string
	Guest  string
	Target string
	// LastSync is zero when the job never synced.
	LastSync  time.Time
	FailCount int32
	Error     string
}

// WithInventorySink sets where InventoryPlugins' inventories go; without
// one they are dropped.
func WithInventorySink(sink func(InventoryReport)) SchedulerOption {
	return func(s *Scheduler) { s.inventorySink = sink }
}

// collectRound runs one collection: an InventoryPlugin's CollectInventory,
// every other plugin through collect.
func (s *Scheduler) collectRound(ctx context.Context, plugin Plugin, params map[string]any) ([]Observation, *Inventory, error) {
	if ip, ok := plugin.(InventoryPlugin); ok {
		return ip.CollectInventory(ctx, params)
	}
	obs, err := s.collect(ctx, plugin, params)
	return obs, nil, err
}
