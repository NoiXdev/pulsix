package virt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SQLStore is the virt tables on *db.DB.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// InTx runs fn in one write transaction scoped to orgID.
func (st *SQLStore) InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error {
	return st.d.WithWriteTx(ctx, orgID, fn)
}

func (st *SQLStore) Lock(ctx context.Context, orgID uuid.UUID) error {
	if err := st.q.LockVirtOrg(ctx, orgID); err != nil {
		return fmt.Errorf("lock virt: %w", err)
	}
	return nil
}

// guestRow and storageRow are the JSON records the bulk statements read
// (jsonb_to_recordset).
type guestRow struct {
	GuestID        string  `json:"guest_id"`
	Type           string  `json:"type"`
	Name           string  `json:"name"`
	Status         string  `json:"status"`
	ShouldRun      bool    `json:"should_run"`
	HAState        string  `json:"ha_state"`
	CPU            float64 `json:"cpu"`
	CPUs           float64 `json:"cpus"`
	MemoryBytes    int64   `json:"memory_bytes"`
	MemoryMaxBytes int64   `json:"memory_max_bytes"`
	UptimeSeconds  int64   `json:"uptime_seconds"`
	LastBackupUnix int64   `json:"last_backup_unix"`
	SMBIOSUUID     string  `json:"smbios_uuid"`
	MACs           string  `json:"macs"`
}

type storageRow struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Shared bool   `json:"shared"`
	Active bool   `json:"active"`
	Used   int64  `json:"used"`
	Total  int64  `json:"total"`
}

type linkRow struct {
	ClusterID uuid.UUID  `json:"cluster_id"`
	GuestID   string     `json:"guest_id"`
	LinkState string     `json:"link_state"`
	Match     *uuid.UUID `json:"match_host_id"`
}

// clampInt64 holds an unsigned counter to bigint.
func clampInt64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

// finite turns NaN and infinities into 0 (jsonb has no such numbers).
func finite(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

func (st *SQLStore) ApplyInventory(ctx context.Context, orgID, hostID uuid.UUID, inv Inventory, cluster ClusterState, node NodeState) error {
	cextra, err := json.Marshal(cluster)
	if err != nil {
		return err
	}
	nextra, err := json.Marshal(node)
	if err != nil {
		return err
	}
	clusterID, err := st.q.UpsertVirtCluster(ctx, gen.UpsertVirtClusterParams{
		ID: uuid.New(), OrgID: orgID, Kind: inv.Kind, Identity: inv.Identity, Name: inv.Name,
		Standalone: inv.Standalone, Extra: cextra,
	})
	if err != nil {
		return fmt.Errorf("upsert cluster: %w", err)
	}
	if err := st.q.DeleteVirtNodeGuestsElsewhere(ctx, gen.DeleteVirtNodeGuestsElsewhereParams{OrgID: orgID, HostID: hostID, ClusterID: clusterID}); err != nil {
		return fmt.Errorf("leave the old cluster: %w", err)
	}
	if err := st.q.UpsertVirtNode(ctx, gen.UpsertVirtNodeParams{
		HostID: hostID, OrgID: orgID, ClusterID: clusterID, Name: inv.NodeName, CheckKey: inv.CheckKey,
		Extra: nextra, ReportedAt: inv.At,
	}); err != nil {
		return fmt.Errorf("upsert node: %w", err)
	}
	rows := make([]guestRow, 0, len(inv.Guests))
	keep := make([]string, 0, len(inv.Guests))
	for _, g := range inv.Guests {
		r := guestRow{
			GuestID: g.ID, Type: g.Type, Name: g.Name, Status: g.Status, ShouldRun: g.ShouldRun, HAState: g.HAState,
			CPU: finite(g.CPU), CPUs: finite(g.CPUs), MemoryBytes: clampInt64(g.MemoryBytes), MemoryMaxBytes: clampInt64(g.MemoryMaxBytes),
			UptimeSeconds: g.UptimeSeconds, SMBIOSUUID: strings.ToLower(g.SMBIOSUUID),
		}
		if !g.LastBackup.IsZero() {
			r.LastBackupUnix = g.LastBackup.Unix()
		}
		var macs []string
		for _, m := range g.MACs {
			if m != "" && !strings.Contains(m, ",") {
				macs = append(macs, strings.ToLower(m))
			}
		}
		r.MACs = strings.Join(macs, ",")
		rows = append(rows, r)
		keep = append(keep, g.ID)
	}
	if len(rows) > 0 {
		b, err := json.Marshal(rows)
		if err != nil {
			return err
		}
		if err := st.q.UpsertVirtGuests(ctx, gen.UpsertVirtGuestsParams{
			ClusterID: clusterID, OrgID: orgID, HostID: hostID, ReportedAt: inv.At, Guests: b,
		}); err != nil {
			return fmt.Errorf("upsert guests: %w", err)
		}
	}
	if err := st.q.DeleteVirtGuestsGone(ctx, gen.DeleteVirtGuestsGoneParams{OrgID: orgID, ClusterID: clusterID, HostID: hostID, Keep: keep}); err != nil {
		return fmt.Errorf("delete gone guests: %w", err)
	}
	if err := st.q.DeleteVirtNodeStorages(ctx, gen.DeleteVirtNodeStoragesParams{OrgID: orgID, HostID: hostID}); err != nil {
		return fmt.Errorf("delete storages: %w", err)
	}
	if len(inv.Storages) > 0 {
		srows := make([]storageRow, 0, len(inv.Storages))
		for _, s := range inv.Storages {
			srows = append(srows, storageRow{Name: s.Name, Type: s.Type, Shared: s.Shared, Active: s.Active,
				Used: clampInt64(s.UsedBytes), Total: clampInt64(s.TotalBytes)})
		}
		b, err := json.Marshal(srows)
		if err != nil {
			return err
		}
		if err := st.q.InsertVirtStorages(ctx, gen.InsertVirtStoragesParams{HostID: hostID, OrgID: orgID, Storages: b}); err != nil {
			return fmt.Errorf("insert storages: %w", err)
		}
	}
	if err := st.q.DeleteEmptyVirtClusters(ctx, orgID); err != nil {
		return fmt.Errorf("delete empty clusters: %w", err)
	}
	return nil
}

func (st *SQLStore) HasGuests(ctx context.Context, orgID uuid.UUID) (bool, error) {
	has, err := st.q.VirtOrgHasGuests(ctx, orgID)
	if err != nil {
		return false, fmt.Errorf("virt guests: %w", err)
	}
	return has, nil
}

func (st *SQLStore) LinkInputs(ctx context.Context, orgID uuid.UUID) ([]LinkGuest, []LinkHost, []HostLink, error) {
	grows, err := st.q.ListVirtLinkGuests(ctx, orgID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list link guests: %w", err)
	}
	guests := make([]LinkGuest, len(grows))
	for i, r := range grows {
		guests[i] = LinkGuest{ClusterID: r.ClusterID, ID: r.GuestID, Type: r.Type, Status: r.Status, UUID: r.SmbiosUuid,
			MACs: r.Macs, State: LinkState(r.LinkState), Match: db.UUIDPtr(r.MatchHostID)}
	}
	hrows, err := st.q.ListVirtLinkHosts(ctx, orgID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list link hosts: %w", err)
	}
	hosts := make([]LinkHost, len(hrows))
	for i, r := range hrows {
		hosts[i] = LinkHost{ID: r.ID, UUID: strings.ToLower(strings.TrimSpace(r.MachineUuid)), MACs: splitList(r.Macs)}
	}
	lrows, err := st.q.ListVirtHostLinks(ctx, orgID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list host links: %w", err)
	}
	links := make([]HostLink, len(lrows))
	for i, r := range lrows {
		links[i] = HostLink{HostID: r.HostID, ClusterID: r.ClusterID, GuestID: r.GuestID, MissingSince: db.TimePtr(r.MissingSince)}
	}
	return guests, hosts, links, nil
}

type hostLinkRow struct {
	HostID       uuid.UUID  `json:"host_id"`
	ClusterID    uuid.UUID  `json:"cluster_id"`
	GuestID      string     `json:"guest_id"`
	MissingSince *time.Time `json:"missing_since"`
}

// SetHostLinks replaces the organization's remembered host links.
func (st *SQLStore) SetHostLinks(ctx context.Context, orgID uuid.UUID, links []HostLink) error {
	if err := st.q.DeleteVirtHostLinks(ctx, orgID); err != nil {
		return fmt.Errorf("delete host links: %w", err)
	}
	if len(links) == 0 {
		return nil
	}
	rows := make([]hostLinkRow, len(links))
	for i, l := range links {
		rows[i] = hostLinkRow(l)
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if err := st.q.InsertVirtHostLinks(ctx, gen.InsertVirtHostLinksParams{OrgID: orgID, Links: b}); err != nil {
		return fmt.Errorf("insert host links: %w", err)
	}
	return nil
}

func (st *SQLStore) UpdateLinks(ctx context.Context, orgID uuid.UUID, links []LinkResult) error {
	rows := make([]linkRow, len(links))
	for i, l := range links {
		rows[i] = linkRow{ClusterID: l.ClusterID, GuestID: l.ID, LinkState: string(l.State), Match: l.Match}
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if err := st.q.UpdateVirtGuestLinks(ctx, gen.UpdateVirtGuestLinksParams{OrgID: orgID, Links: b}); err != nil {
		return fmt.Errorf("update links: %w", err)
	}
	return nil
}

func (st *SQLStore) ListClusters(ctx context.Context, orgID uuid.UUID) ([]ClusterSummary, error) {
	rows, err := st.q.ListVirtClusters(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list clusters: %w", err)
	}
	out := make([]ClusterSummary, len(rows))
	for i, r := range rows {
		state := clusterState(r.Extra)
		out[i] = summary(r.ID, r.Kind, r.Name, r.Standalone, r.UpdatedAt, state)
		out[i].Nodes, out[i].Guests, out[i].GuestsRunning = int(r.Nodes), int(r.Guests), int(r.GuestsRunning)
	}
	return out, nil
}

func clusterState(extra []byte) ClusterState {
	var s ClusterState
	_ = json.Unmarshal(extra, &s) // written by ApplyInventory; a bad row reads empty
	return s
}

func nodeState(extra []byte) NodeState {
	var s NodeState
	_ = json.Unmarshal(extra, &s)
	return s
}

func summary(id uuid.UUID, kind, name string, standalone bool, updated time.Time, state ClusterState) ClusterSummary {
	s := ClusterSummary{ID: id, Kind: kind, Name: name, Standalone: standalone, Quorate: state.Quorate, Members: len(state.Members), UpdatedAt: updated}
	for _, m := range state.Members {
		if m.Online {
			s.MembersOnline++
		}
	}
	return s
}

func (st *SQLStore) Cluster(ctx context.Context, orgID, id uuid.UUID) (ClusterView, error) {
	row, err := st.q.GetVirtCluster(ctx, gen.GetVirtClusterParams{OrgID: orgID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return ClusterView{}, ErrNotFound
	}
	if err != nil {
		return ClusterView{}, fmt.Errorf("get cluster: %w", err)
	}
	v := ClusterView{State: clusterState(row.Extra)}
	v.Summary = summary(row.ID, row.Kind, row.Name, row.Standalone, row.UpdatedAt, v.State)
	nodes, err := st.q.ListVirtClusterNodes(ctx, gen.ListVirtClusterNodesParams{OrgID: orgID, ClusterID: id})
	if err != nil {
		return ClusterView{}, fmt.Errorf("list nodes: %w", err)
	}
	for _, n := range nodes {
		hid, at := n.HostID, n.ReportedAt
		v.Nodes = append(v.Nodes, NodeView{Name: n.Name, HostID: &hid, HostName: n.HostName, State: nodeState(n.Extra), ReportedAt: &at})
	}
	v.Summary.Nodes = len(nodes)
	guests, err := st.q.ListVirtClusterGuests(ctx, gen.ListVirtClusterGuestsParams{OrgID: orgID, ClusterID: id})
	if err != nil {
		return ClusterView{}, fmt.Errorf("list guests: %w", err)
	}
	for _, g := range guests {
		v.Guests = append(v.Guests, guestView(gen.ListVirtNodeGuestsRow(g)))
		v.Summary.Guests++
		if g.Status == "running" {
			v.Summary.GuestsRunning++
		}
	}
	storages, err := st.q.ListVirtClusterStorages(ctx, gen.ListVirtClusterStoragesParams{OrgID: orgID, ClusterID: id})
	if err != nil {
		return ClusterView{}, fmt.Errorf("list storages: %w", err)
	}
	for _, s := range storages {
		v.Storages = append(v.Storages, StorageView{NodeHostID: s.NodeHostID, NodeName: s.NodeName, Name: s.Name, Type: s.Type,
			Shared: s.Shared, Active: s.Active, UsedBytes: s.UsedBytes, TotalBytes: s.TotalBytes})
	}
	return v, nil
}

func guestView(g gen.ListVirtNodeGuestsRow) GuestView {
	v := GuestView{
		ID: g.GuestID, Type: g.Type, Name: g.Name, Status: g.Status, ShouldRun: g.ShouldRun, HAState: g.HaState,
		CPU: g.Cpu, CPUs: g.Cpus, MemoryBytes: g.MemoryBytes, MemoryMaxBytes: g.MemoryMaxBytes, UptimeSeconds: g.UptimeSeconds,
		LastBackup: db.TimePtr(g.LastBackupAt), NodeHostID: g.NodeHostID, NodeName: g.NodeName,
		Link: LinkState(g.LinkState), ReportedAt: g.ReportedAt,
	}
	if v.Link == LinkLinked {
		if id := db.UUIDPtr(g.MatchHostID); id != nil {
			v.LinkedHostID = id
			if g.MatchHostName != nil {
				v.LinkedHostName = *g.MatchHostName
			}
		} else {
			v.Link = LinkNone // the host was deleted; the next pass agrees
		}
	}
	return v
}

func (st *SQLStore) HostNode(ctx context.Context, orgID, hostID uuid.UUID) (*HostNode, error) {
	n, err := st.q.GetVirtNodeByHost(ctx, gen.GetVirtNodeByHostParams{OrgID: orgID, HostID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get node: %w", err)
	}
	out := &HostNode{ClusterID: n.ClusterID, ClusterName: n.ClusterName, Kind: n.Kind, Name: n.Name, State: nodeState(n.Extra), ReportedAt: n.ReportedAt}
	guests, err := st.q.ListVirtNodeGuests(ctx, gen.ListVirtNodeGuestsParams{OrgID: orgID, HostID: hostID})
	if err != nil {
		return nil, fmt.Errorf("list node guests: %w", err)
	}
	for _, g := range guests {
		out.Guests = append(out.Guests, guestView(g))
	}
	return out, nil
}

func (st *SQLStore) HostMatches(ctx context.Context, orgID, hostID uuid.UUID) ([]Placement, []LinkState, error) {
	rows, err := st.q.ListVirtGuestsMatchingHost(ctx, gen.ListVirtGuestsMatchingHostParams{OrgID: orgID, HostID: db.NullUUID(&hostID)})
	if err != nil {
		return nil, nil, fmt.Errorf("list host matches: %w", err)
	}
	ps, states := make([]Placement, len(rows)), make([]LinkState, len(rows))
	for i, r := range rows {
		ps[i] = Placement{ClusterID: r.ClusterID, ClusterName: r.ClusterName, Kind: r.Kind, NodeName: r.NodeName,
			NodeHostID: r.NodeHostID, GuestID: r.GuestID, Type: r.Type, Name: r.Name}
		states[i] = LinkState(r.LinkState)
	}
	return ps, states, nil
}

func (st *SQLStore) PVEVersion(ctx context.Context, orgID, hostID uuid.UUID) (string, error) {
	v, err := st.q.HostPVEVersion(ctx, gen.HostPVEVersionParams{OrgID: orgID, ID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("pve version: %w", err)
	}
	return v, nil
}

func (st *SQLStore) SweepNodes(ctx context.Context) ([]SweepNode, error) {
	rows, err := st.q.ListVirtNodesForSweep(ctx)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	out := make([]SweepNode, len(rows))
	for i, r := range rows {
		out[i] = SweepNode{OrgID: r.OrgID, HostID: r.HostID, CheckKey: r.CheckKey, ReportedAt: r.ReportedAt}
	}
	return out, nil
}

func (st *SQLStore) DeleteNode(ctx context.Context, orgID, hostID uuid.UUID) (bool, error) {
	var deleted bool
	err := st.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := st.Lock(ctx, orgID); err != nil {
			return err
		}
		n, err := st.q.DeleteVirtNode(ctx, gen.DeleteVirtNodeParams{OrgID: orgID, HostID: hostID})
		if err != nil {
			return fmt.Errorf("delete node: %w", err)
		}
		deleted = n > 0
		if err := st.q.DeleteEmptyVirtClusters(ctx, orgID); err != nil {
			return fmt.Errorf("delete empty clusters: %w", err)
		}
		return nil
	})
	return deleted, err
}

func (st *SQLStore) OrgsWithLinks(ctx context.Context) ([]uuid.UUID, error) {
	orgs, err := st.q.ListVirtOrgsWithLinks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list organizations: %w", err)
	}
	return orgs, nil
}
