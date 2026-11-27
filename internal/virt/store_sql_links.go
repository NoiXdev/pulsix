package virt

// The store's link and sweep side: the link pass's inputs and writes,
// the remembered host links, and the nodes the sweep reads and removes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

type linkRow struct {
	ClusterID uuid.UUID  `json:"cluster_id"`
	GuestID   string     `json:"guest_id"`
	LinkState string     `json:"link_state"`
	Match     *uuid.UUID `json:"match_host_id"`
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

func (st *SQLStore) DeleteNode(ctx context.Context, orgID, hostID uuid.UUID, now time.Time) (bool, error) {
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
		return st.dropEmptyClusters(ctx, orgID, now)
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

// DeleteCluster implements Store (fix round 2, R21).
func (st *SQLStore) DeleteCluster(ctx context.Context, orgID, id uuid.UUID) error {
	return st.InTx(ctx, orgID, func(ctx context.Context) error {
		if err := st.Lock(ctx, orgID); err != nil {
			return err
		}
		nodes, err := st.q.VirtClusterNodeCount(ctx, gen.VirtClusterNodeCountParams{OrgID: orgID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("cluster nodes: %w", err)
		}
		if nodes > 0 {
			return ErrClusterReporting
		}
		if _, err := st.q.DeleteVirtCluster(ctx, gen.DeleteVirtClusterParams{OrgID: orgID, ID: id}); err != nil {
			return fmt.Errorf("delete cluster: %w", err)
		}
		return nil
	})
}
