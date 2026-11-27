package virt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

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
	// cluster when it was the last node; false when it was gone already.
	DeleteNode(ctx context.Context, orgID, hostID uuid.UUID) (bool, error)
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

// changed records print under key and reports whether it differs from the
// last one, or the organization has a host held for a missing guest.
func (s *Service) changed(orgID uuid.UUID, key, print string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prints[key] != print || s.pending[orgID]
}

func (s *Service) remember(orgID uuid.UUID, key, print string, pending bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != "" {
		s.prints[key] = print
	}
	s.pending[orgID] = pending
}

func (s *Service) forget(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.prints, key)
}

// guestPrint is what of a node's guests the link rule reads.
func guestPrint(inv Inventory) string {
	rows := make([]string, len(inv.Guests))
	for i, g := range inv.Guests {
		macs := append([]string(nil), g.MACs...)
		sort.Strings(macs)
		rows[i] = strings.Join([]string{g.Type, g.ID, g.Status, strings.ToLower(g.SMBIOSUUID), strings.ToLower(strings.Join(macs, ","))}, "|")
	}
	sort.Strings(rows)
	return inv.Identity + "\n" + strings.Join(rows, "\n")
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
// reported its identifiers (machine_uuid, macs), when they differ from the
// last ones this process relinked for; nothing happens in an organization
// without guests.
func (s *Service) HostFactsChanged(ctx context.Context, orgID, hostID uuid.UUID, machineUUID, macs string) error {
	key, print := "f:"+hostID.String(), strings.ToLower(machineUUID)+"|"+strings.ToLower(macs)
	if !s.changed(orgID, key, print) {
		return nil
	}
	has, err := s.store.HasGuests(ctx, orgID)
	if err != nil {
		return err
	}
	if !has {
		s.remember(orgID, key, print, false)
		return nil
	}
	return s.Relink(ctx, orgID, key, print)
}

// Relink runs one link pass over the organization (the sweep, and a
// changed host); key and print, when key is set, are recorded as relinked.
func (s *Service) Relink(ctx context.Context, orgID uuid.UUID, key, print string) error {
	pending := false
	err := s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := s.store.Lock(ctx, orgID); err != nil {
			return err
		}
		var err error
		pending, err = s.relinkLocked(ctx, orgID)
		return err
	})
	if err != nil {
		return fmt.Errorf("relink: %w", err)
	}
	s.remember(orgID, key, print, pending)
	return nil
}

// relinkLocked runs the link rule and writes what changed. It reports
// whether a host is held for a missing guest, so the next inventories
// relink until the grace period has decided.
func (s *Service) relinkLocked(ctx context.Context, orgID uuid.UUID) (bool, error) {
	guests, hosts, links, err := s.store.LinkInputs(ctx, orgID)
	if err != nil {
		return false, err
	}
	results, kept := decideLinks(guests, hosts, links, s.now())
	var changed []LinkResult
	for i, r := range results {
		g := guests[i]
		if r.State != g.State || !sameID(r.Match, g.Match) {
			changed = append(changed, r)
		}
	}
	if len(changed) > 0 {
		if err := s.store.UpdateLinks(ctx, orgID, changed); err != nil {
			return false, err
		}
	}
	pending := false
	for _, l := range kept {
		pending = pending || l.MissingSince != nil
	}
	if !sameLinks(links, kept) {
		if err := s.store.SetHostLinks(ctx, orgID, kept); err != nil {
			return false, err
		}
	}
	return pending, nil
}

func sameLinks(a, b []HostLink) bool {
	if len(a) != len(b) {
		return false
	}
	byHost := make(map[uuid.UUID]HostLink, len(a))
	for _, l := range a {
		byHost[l.HostID] = l
	}
	for _, l := range b {
		o, ok := byHost[l.HostID]
		if !ok || o.ClusterID != l.ClusterID || o.GuestID != l.GuestID || (o.MissingSince == nil) != (l.MissingSince == nil) ||
			(o.MissingSince != nil && !o.MissingSince.Equal(*l.MissingSince)) {
			return false
		}
	}
	return true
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
