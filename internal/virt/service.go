package virt

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Store is the virt tables. Every method runs in the transaction InTx
// binds, if any.
type Store interface {
	// InTx runs fn in one write transaction scoped to orgID.
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error
	// Lock serialises the organization's virt writes until the
	// transaction ends.
	Lock(ctx context.Context, orgID uuid.UUID) error
	// ApplyInventory writes one node's inventory: the cluster (by kind and
	// identity), the node, its guests (moving those another node owned,
	// deleting those it no longer lists), its storages, and drops the
	// organization's clusters without nodes.
	ApplyInventory(ctx context.Context, orgID, hostID uuid.UUID, inv Inventory, cluster ClusterState, node NodeState) error
	HasGuests(ctx context.Context, orgID uuid.UUID) (bool, error)
	LinkInputs(ctx context.Context, orgID uuid.UUID) ([]LinkGuest, []LinkHost, []HostLink, error)
	UpdateLinks(ctx context.Context, orgID uuid.UUID, links []LinkResult) error
	// SetHostLinks replaces the organization's remembered host links.
	SetHostLinks(ctx context.Context, orgID uuid.UUID, links []HostLink) error

	ListClusters(ctx context.Context, orgID uuid.UUID) ([]ClusterSummary, error)
	Cluster(ctx context.Context, orgID, id uuid.UUID) (ClusterView, error)
	HostNode(ctx context.Context, orgID, hostID uuid.UUID) (*HostNode, error)
	HostMatches(ctx context.Context, orgID, hostID uuid.UUID) ([]Placement, []LinkState, error)
	PVEVersion(ctx context.Context, orgID, hostID uuid.UUID) (string, error)

	// SweepNodes lists every node of every organization (sweep.go).
	SweepNodes(ctx context.Context) ([]SweepNode, error)
	// DeleteNode removes a node, its guests and storages, and its
	// cluster when it was the last node and nothing names it (closing its
	// open alerts at now); false when it was gone already.
	DeleteNode(ctx context.Context, orgID, hostID uuid.UUID, now time.Time) (bool, error)
	// DeleteCluster deletes a cluster no node reports into, with its
	// alerts, routes and windows: ErrNotFound when the organization has no
	// such cluster, ErrClusterReporting while a node reports into it.
	DeleteCluster(ctx context.Context, orgID, id uuid.UUID) error
	// OrgsWithLinks lists the organizations with guests or remembered
	// host links.
	OrgsWithLinks(ctx context.Context) ([]uuid.UUID, error)
}

// ItemForgetter is the slice of the checks service the migration rule
// needs: the items a host's check key has values for, and forgetting one
// (values, states, discovery row; open alerts close as forgotten).
// *checks.Service satisfies it.
type ItemForgetter interface {
	ItemsOfCheck(ctx context.Context, orgID, hostID uuid.UUID, checkKey string) ([]string, error)
	ForgetItem(ctx context.Context, orgID, hostID uuid.UUID, checkKey, item string) error
}

// PluginChecker says whether a check of plugin runs on a host (the
// host's resolved configuration).
type PluginChecker interface {
	HostRunsPlugin(ctx context.Context, orgID, hostID uuid.UUID, plugin string) (bool, error)
	// HostRunsCheck is HostRunsPlugin for one check key.
	HostRunsCheck(ctx context.Context, orgID, hostID uuid.UUID, plugin, key string) (bool, error)
}

// Service is the cluster domain.
type Service struct {
	store  Store
	items  ItemForgetter
	plugin PluginChecker
	log    *slog.Logger
	now    func() time.Time

	// prints remembers, per host, the link inputs last relinked for: the
	// guests a node reported ("g:" + node host id) and a host's
	// identifiers ("f:" + host id). A relink runs only when one of them
	// changed, or while a host is held for a missing guest (pending), or
	// on the sweep (fix round 1, M11). The memory is per process: a
	// restarted manager relinks once per host.
	mu      sync.Mutex
	prints  map[string]string
	pending map[uuid.UUID]bool
}

// Option configures a Service.
type Option func(*Service)

// WithClock replaces the wall clock (the link grace period, the sweep).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService wires the service. items may be nil (nothing is forgotten,
// for tests of the store alone); plugins may be nil (no hint).
func NewService(store Store, items ItemForgetter, plugins PluginChecker, log *slog.Logger, opts ...Option) *Service {
	if log == nil {
		log = slog.Default()
	}
	s := &Service{store: store, items: items, plugin: plugins, log: log, now: time.Now,
		prints: map[string]string{}, pending: map[uuid.UUID]bool{}}
	for _, o := range opts {
		o(s)
	}
	return s
}

// RecordInventory stores one node's inventory, relinks the organization's
// guests and forgets the reporting host's items the inventory no longer
// lists. A failed forget is logged: the next inventory tries again.
func (s *Service) RecordInventory(ctx context.Context, orgID, hostID uuid.UUID, inv Inventory) error {
	if err := inv.validate(); err != nil {
		return err
	}
	// What the manager stores as "reported at" is its own clock at receipt
	// (fix round 2, N2): a node whose clock is behind would otherwise look
	// silent to the sweep and be removed and recreated every round.
	inv.At = s.now()
	cluster, node := statesOf(inv)
	key, print := "g:"+hostID.String(), guestPrint(inv)
	relink := s.changed(orgID, key, print)
	pending := false
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID); err != nil {
			return err
		}
		if err := s.store.ApplyInventory(ctx, orgID, hostID, inv, cluster, node); err != nil {
			return err
		}
		if !relink {
			return nil
		}
		var err error
		pending, err = s.relinkLocked(ctx, orgID)
		return err
	})
	if err != nil {
		s.forget(key)
		return fmt.Errorf("record inventory: %w", err)
	}
	if relink {
		s.remember(orgID, key, print, pending)
	}
	s.forgetGone(ctx, orgID, hostID, inv)
	return nil
}

// statesOf splits an inventory's kind state into the cluster's and the
// node's.
func statesOf(inv Inventory) (ClusterState, NodeState) {
	c := ClusterState{Members: inv.Members, ReportedBy: inv.NodeName, ReportedAt: inv.At}
	var n NodeState
	if p := inv.Proxmox; p != nil {
		if !inv.Standalone {
			q := p.Quorate
			c.Quorate = &q
		}
		c.HAResources, c.HAErrors, c.CephHealth = p.HAResources, p.HAErrors, p.CephHealth
		n = NodeState{Version: p.Version, Subscription: p.Subscription, UpdatesPending: p.UpdatesPending,
			Quorate: p.Quorate, Replication: p.Replication}
	}
	if c.Members == nil {
		c.Members = []Member{}
	}
	return c, n
}

// ListClusters lists the organization's clusters.
func (s *Service) ListClusters(ctx context.Context, orgID uuid.UUID) ([]ClusterSummary, error) {
	return s.store.ListClusters(ctx, orgID)
}

// Cluster returns one cluster's view: every member (the nodes with a
// Pulsix host and the members only the others report), the guests, the
// storages and the kind's state.
func (s *Service) Cluster(ctx context.Context, orgID, id uuid.UUID) (ClusterView, error) {
	v, err := s.store.Cluster(ctx, orgID, id)
	if err != nil {
		return ClusterView{}, err
	}
	v.Nodes = mergeMembers(v.Nodes, v.State.Members)
	return v, nil
}

// DeleteCluster is an operator's delete of a cluster no node reports into
// any more (fix round 2, R21): the kept cluster of R18 and everything that
// names it — its alert history, its routes and its windows — goes.
func (s *Service) DeleteCluster(ctx context.Context, orgID, id uuid.UUID) error {
	return s.store.DeleteCluster(ctx, orgID, id)
}

// mergeMembers adds the members no node with a host reports and the
// online state the last reporter saw, ordered by name.
func mergeMembers(nodes []NodeView, members []Member) []NodeView {
	byName := map[string]int{}
	for i, n := range nodes {
		byName[n.Name] = i
	}
	for _, m := range members {
		online := m.Online
		if i, ok := byName[m.Name]; ok {
			nodes[i].Online = &online
			continue
		}
		nodes = append(nodes, NodeView{Name: m.Name, Online: &online})
	}
	sort.SliceStable(nodes, func(a, b int) bool { return nodes[a].Name < nodes[b].Name })
	return nodes
}

// Host returns a host page's virtualization section.
func (s *Service) Host(ctx context.Context, orgID, hostID uuid.UUID) (HostView, error) {
	var v HostView
	node, err := s.store.HostNode(ctx, orgID, hostID)
	if err != nil {
		return v, err
	}
	v.Node = node
	matches, states, err := s.store.HostMatches(ctx, orgID, hostID)
	if err != nil {
		return v, err
	}
	for i, m := range matches {
		if states[i] == LinkLinked {
			p := m
			v.Guest = &p
		}
	}
	v.Ambiguous = v.Guest == nil && len(matches) > 0
	if s.plugin != nil {
		ver, err := s.store.PVEVersion(ctx, orgID, hostID)
		if err != nil {
			return v, err
		}
		if ver != "" {
			runs, err := s.plugin.HostRunsPlugin(ctx, orgID, hostID, KindProxmox)
			if err != nil {
				return v, err
			}
			v.ProxmoxDetected = !runs
		}
	}
	return v, nil
}
