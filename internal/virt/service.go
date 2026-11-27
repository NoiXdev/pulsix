package virt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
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
	LinkInputs(ctx context.Context, orgID uuid.UUID) ([]LinkGuest, []LinkHost, error)
	UpdateLinks(ctx context.Context, orgID uuid.UUID, links []LinkResult) error

	ListClusters(ctx context.Context, orgID uuid.UUID) ([]ClusterSummary, error)
	Cluster(ctx context.Context, orgID, id uuid.UUID) (ClusterView, error)
	HostNode(ctx context.Context, orgID, hostID uuid.UUID) (*HostNode, error)
	HostMatches(ctx context.Context, orgID, hostID uuid.UUID) ([]Placement, []LinkState, error)
	PVEVersion(ctx context.Context, orgID, hostID uuid.UUID) (string, error)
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
}

// Service is the cluster domain.
type Service struct {
	store  Store
	items  ItemForgetter
	plugin PluginChecker
	log    *slog.Logger
}

// NewService wires the service. items may be nil (nothing is forgotten,
// for tests of the store alone); plugins may be nil (no hint).
func NewService(store Store, items ItemForgetter, plugins PluginChecker, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, items: items, plugin: plugins, log: log}
}

// forgetPrefixes are the items the inventory is authoritative for: a
// guest, a storage, a member or a replication job it no longer lists is
// forgotten on the reporting host at once (spec "Migration"). "node" and
// "cluster" are never forgotten here.
var forgetPrefixes = []string{"qemu/", "lxc/", "storage/", "member/", "replication/"}

// RecordInventory stores one node's inventory, relinks the organization's
// guests and forgets the reporting host's items the inventory no longer
// lists. A failed forget is logged: the next inventory tries again.
func (s *Service) RecordInventory(ctx context.Context, orgID, hostID uuid.UUID, inv Inventory) error {
	if err := inv.validate(); err != nil {
		return err
	}
	cluster, node := statesOf(inv)
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID); err != nil {
			return err
		}
		if err := s.store.ApplyInventory(ctx, orgID, hostID, inv, cluster, node); err != nil {
			return err
		}
		return s.relinkLocked(ctx, orgID)
	})
	if err != nil {
		return fmt.Errorf("record inventory: %w", err)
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

// keptItems are the items of the forget prefixes the inventory lists.
func keptItems(inv Inventory) map[string]bool {
	keep := map[string]bool{}
	for _, g := range inv.Guests {
		keep[g.Type+"/"+g.ID] = true
	}
	for _, st := range inv.Storages {
		keep["storage/"+st.Name] = true
	}
	for _, m := range inv.Members {
		keep["member/"+m.Name] = true
	}
	if inv.Proxmox != nil {
		for _, j := range inv.Proxmox.Replication {
			keep["replication/"+j.ID] = true
		}
	}
	return keep
}

// itemsToForget are the host's items under a forget prefix the inventory
// does not list.
func itemsToForget(items []string, keep map[string]bool) []string {
	var out []string
	for _, it := range items {
		if keep[it] {
			continue
		}
		for _, p := range forgetPrefixes {
			if strings.HasPrefix(it, p) {
				out = append(out, it)
				break
			}
		}
	}
	return out
}

func (s *Service) forgetGone(ctx context.Context, orgID, hostID uuid.UUID, inv Inventory) {
	if s.items == nil {
		return
	}
	items, err := s.items.ItemsOfCheck(ctx, orgID, hostID, inv.CheckKey)
	if err != nil {
		s.log.WarnContext(ctx, "list items for the inventory; the next inventory tries again",
			"org_id", orgID, "host_id", hostID, "check_key", inv.CheckKey, "err", err)
		return
	}
	for _, it := range itemsToForget(items, keptItems(inv)) {
		if err := s.items.ForgetItem(ctx, orgID, hostID, inv.CheckKey, it); err != nil && !errors.Is(err, checks.ErrNotFound) {
			s.log.WarnContext(ctx, "forget an item the inventory no longer lists; the next inventory tries again",
				"org_id", orgID, "host_id", hostID, "check_key", inv.CheckKey, "item", it, "err", err)
		}
	}
}

// HostFactsChanged relinks the organization's guests after a host
// reported facts carrying a machine_uuid or macs; nothing happens in an
// organization without guests.
func (s *Service) HostFactsChanged(ctx context.Context, orgID uuid.UUID) error {
	has, err := s.store.HasGuests(ctx, orgID)
	if err != nil || !has {
		return err
	}
	return s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID); err != nil {
			return err
		}
		return s.relinkLocked(ctx, orgID)
	})
}

func (s *Service) relinkLocked(ctx context.Context, orgID uuid.UUID) error {
	guests, hosts, err := s.store.LinkInputs(ctx, orgID)
	if err != nil {
		return err
	}
	results := decideLinks(guests, hosts)
	var changed []LinkResult
	for i, r := range results {
		g := guests[i]
		if r.State != g.State || !sameID(r.Match, g.Match) {
			changed = append(changed, r)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return s.store.UpdateLinks(ctx, orgID, changed)
}

func sameID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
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
