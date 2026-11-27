package api

// Virtualization clusters (backlog 3.133): the cluster list, one
// cluster's view, and a host's node, guest and "turn Proxmox monitoring
// on" hint. Reading needs hosts.read: whoever may see a node's host may
// see its cluster (spec "GUI").

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/tenancy"
	"github.com/noixdev/pulsix/internal/virt"
)

type clusterSummaryDTO struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind" enum:"proxmox"`
	Name          string    `json:"name"`
	Standalone    bool      `json:"standalone"`
	Nodes         int       `json:"nodes" doc:"Nodes with a Pulsix host"`
	Members       int       `json:"members" doc:"Members as the last reporting node saw them"`
	MembersOnline int       `json:"members_online"`
	Guests        int       `json:"guests"`
	GuestsRunning int       `json:"guests_running"`
	Quorate       *bool     `json:"quorate" doc:"null for a standalone node"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type replicationDTO struct {
	ID        string     `json:"id"`
	Guest     string     `json:"guest"`
	Target    string     `json:"target"`
	LastSync  *time.Time `json:"last_sync,omitempty"`
	FailCount int32      `json:"fail_count"`
	Error     string     `json:"error,omitempty"`
}

type nodeStateDTO struct {
	Version        string           `json:"version,omitempty"`
	Subscription   string           `json:"subscription,omitempty"`
	UpdatesPending *int32           `json:"updates_pending" doc:"null when unknown"`
	Quorate        bool             `json:"quorate"`
	Replication    []replicationDTO `json:"replication"`
}

type clusterNodeDTO struct {
	Name       string       `json:"name"`
	Online     *bool        `json:"online" doc:"As the last reporting node saw it; null when no node listed it"`
	HostID     *string      `json:"host_id" doc:"null for a member without a Pulsix host"`
	HostName   string       `json:"host_name,omitempty"`
	State      nodeStateDTO `json:"state"`
	ReportedAt *time.Time   `json:"reported_at,omitempty"`
}

type guestDTO struct {
	ID             string     `json:"id"`
	Type           string     `json:"type"`
	Name           string     `json:"name"`
	Status         string     `json:"status"`
	ShouldRun      bool       `json:"should_run"`
	HAState        string     `json:"ha_state,omitempty"`
	CPU            float64    `json:"cpu" doc:"Share of its cores in use, 0..1"`
	CPUs           float64    `json:"cpus"`
	MemoryBytes    int64      `json:"memory_bytes"`
	MemoryMaxBytes int64      `json:"memory_max_bytes"`
	UptimeSeconds  int64      `json:"uptime_seconds"`
	LastBackup     *time.Time `json:"last_backup" doc:"null: no backup known"`
	NodeHostID     string     `json:"node_host_id"`
	NodeName       string     `json:"node_name"`
	Link           string     `json:"link" enum:"none,linked,ambiguous,contested"`
	LinkedHostID   *string    `json:"linked_host_id"`
	LinkedHostName string     `json:"linked_host_name,omitempty"`
	ReportedAt     time.Time  `json:"reported_at"`
}

type storageDTO struct {
	NodeHostID string `json:"node_host_id"`
	NodeName   string `json:"node_name"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	Shared     bool   `json:"shared"`
	Active     bool   `json:"active"`
	UsedBytes  int64  `json:"used_bytes"`
	TotalBytes int64  `json:"total_bytes"`
}

type proxmoxClusterDTO struct {
	Quorate     *bool     `json:"quorate"`
	HAResources int32     `json:"ha_resources"`
	HAErrors    int32     `json:"ha_errors"`
	CephHealth  string    `json:"ceph_health,omitempty" doc:"Empty without Ceph"`
	ReportedBy  string    `json:"reported_by"`
	ReportedAt  time.Time `json:"reported_at"`
}

type clusterListOutput struct {
	Body struct {
		Clusters []clusterSummaryDTO `json:"clusters"`
	}
}

type clusterOutput struct {
	Body struct {
		Cluster  clusterSummaryDTO `json:"cluster"`
		Nodes    []clusterNodeDTO  `json:"nodes"`
		Guests   []guestDTO        `json:"guests"`
		Storages []storageDTO      `json:"storages"`
		Proxmox  proxmoxClusterDTO `json:"proxmox"`
	}
}

type hostNodeDTO struct {
	ClusterID   string       `json:"cluster_id"`
	ClusterName string       `json:"cluster_name"`
	Kind        string       `json:"kind" enum:"proxmox"`
	Name        string       `json:"name"`
	State       nodeStateDTO `json:"state"`
	ReportedAt  time.Time    `json:"reported_at"`
	Guests      []guestDTO   `json:"guests"`
}

type placementDTO struct {
	ClusterID   string `json:"cluster_id"`
	ClusterName string `json:"cluster_name"`
	Kind        string `json:"kind" enum:"proxmox"`
	NodeName    string `json:"node_name"`
	NodeHostID  string `json:"node_host_id"`
	GuestID     string `json:"guest_id"`
	Type        string `json:"type"`
	Name        string `json:"name"`
}

type hostVirtOutput struct {
	Body struct {
		Node            *hostNodeDTO  `json:"node" doc:"The cluster node this host is; null otherwise"`
		Guest           *placementDTO `json:"guest" doc:"The guest this host runs in, where it runs now; null when not linked"`
		Ambiguous       bool          `json:"ambiguous" doc:"Several guests match this host and none is linked"`
		ProxmoxDetected bool          `json:"proxmox_detected" doc:"The host runs Proxmox VE and no proxmox check"`
	}
}

type clusterIDInput struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

type orgOnlyInput struct {
	Org string `path:"org"`
}

func toClusterSummaryDTO(s virt.ClusterSummary) clusterSummaryDTO {
	return clusterSummaryDTO{
		ID: s.ID.String(), Kind: s.Kind, Name: s.Name, Standalone: s.Standalone, Nodes: s.Nodes, Members: s.Members,
		MembersOnline: s.MembersOnline, Guests: s.Guests, GuestsRunning: s.GuestsRunning, Quorate: s.Quorate, UpdatedAt: s.UpdatedAt,
	}
}

func toNodeStateDTO(s virt.NodeState) nodeStateDTO {
	out := nodeStateDTO{Version: s.Version, Subscription: s.Subscription, Quorate: s.Quorate, Replication: []replicationDTO{}}
	if s.UpdatesPending >= 0 {
		n := s.UpdatesPending
		out.UpdatesPending = &n
	}
	for _, j := range s.Replication {
		out.Replication = append(out.Replication, replicationDTO{ID: j.ID, Guest: j.Guest, Target: j.Target, LastSync: j.LastSync, FailCount: j.FailCount, Error: j.Error})
	}
	return out
}

func toGuestDTOs(gs []virt.GuestView) []guestDTO {
	out := make([]guestDTO, 0, len(gs))
	for _, g := range gs {
		d := guestDTO{
			ID: g.ID, Type: g.Type, Name: g.Name, Status: g.Status, ShouldRun: g.ShouldRun, HAState: g.HAState, CPU: g.CPU, CPUs: g.CPUs,
			MemoryBytes: g.MemoryBytes, MemoryMaxBytes: g.MemoryMaxBytes, UptimeSeconds: g.UptimeSeconds, LastBackup: g.LastBackup,
			NodeHostID: g.NodeHostID.String(), NodeName: g.NodeName, Link: string(g.Link), LinkedHostName: g.LinkedHostName, ReportedAt: g.ReportedAt,
		}
		if g.LinkedHostID != nil {
			id := g.LinkedHostID.String()
			d.LinkedHostID = &id
		}
		out = append(out, d)
	}
	return out
}

func virtInternal(ctx context.Context, what string, err error) error {
	slog.ErrorContext(ctx, what, "err", err)
	return huma.Error500InternalServerError("internal error")
}

// registerVirtRoutes wires the cluster routes and a host's
// virtualization section.
func registerVirtRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/clusters", func(ctx context.Context, in *orgOnlyInput) (*clusterListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead)
		if err != nil {
			return nil, err
		}
		cs, err := deps.Virt.ListClusters(ctx, scope.OrgID)
		if err != nil {
			return nil, virtInternal(ctx, "list clusters", err)
		}
		out := &clusterListOutput{}
		out.Body.Clusters = make([]clusterSummaryDTO, 0, len(cs))
		for _, c := range cs {
			out.Body.Clusters = append(out.Body.Clusters, toClusterSummaryDTO(c))
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/clusters/{id}", func(ctx context.Context, in *clusterIDInput) (*clusterOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "cluster id")
		if err != nil {
			return nil, err
		}
		v, err := deps.Virt.Cluster(ctx, scope.OrgID, id)
		if errors.Is(err, virt.ErrNotFound) {
			return nil, huma.Error404NotFound("not found")
		}
		if err != nil {
			return nil, virtInternal(ctx, "get cluster", err)
		}
		out := &clusterOutput{}
		out.Body.Cluster = toClusterSummaryDTO(v.Summary)
		out.Body.Nodes = make([]clusterNodeDTO, 0, len(v.Nodes))
		for _, n := range v.Nodes {
			d := clusterNodeDTO{Name: n.Name, Online: n.Online, HostName: n.HostName, State: toNodeStateDTO(n.State), ReportedAt: n.ReportedAt}
			if n.HostID != nil {
				hid := n.HostID.String()
				d.HostID = &hid
			} else {
				d.State.UpdatesPending = nil
			}
			out.Body.Nodes = append(out.Body.Nodes, d)
		}
		out.Body.Guests = toGuestDTOs(v.Guests)
		out.Body.Storages = make([]storageDTO, 0, len(v.Storages))
		for _, s := range v.Storages {
			out.Body.Storages = append(out.Body.Storages, storageDTO{NodeHostID: s.NodeHostID.String(), NodeName: s.NodeName, Name: s.Name,
				Type: s.Type, Shared: s.Shared, Active: s.Active, UsedBytes: s.UsedBytes, TotalBytes: s.TotalBytes})
		}
		st := v.State
		out.Body.Proxmox = proxmoxClusterDTO{Quorate: st.Quorate, HAResources: st.HAResources, HAErrors: st.HAErrors,
			CephHealth: st.CephHealth, ReportedBy: st.ReportedBy, ReportedAt: st.ReportedAt}
		return out, nil
	})

	// An operator deletes a cluster no node reports into any more (fix
	// round 2, R21): a cluster kept for its alerts, routes or windows (R18),
	// which go with it. hosts.write, as for deleting a host; 409 while a
	// node still reports into it.
	huma.Delete(hapi, "/api/v1/orgs/{org}/clusters/{id}", func(ctx context.Context, in *clusterIDInput) (*okOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "cluster id")
		if err != nil {
			return nil, err
		}
		switch err := deps.Virt.DeleteCluster(ctx, scope.OrgID, id); {
		case errors.Is(err, virt.ErrNotFound):
			return nil, huma.Error404NotFound("not found")
		case errors.Is(err, virt.ErrClusterReporting):
			return nil, huma.Error409Conflict("a node still reports into this cluster")
		case err != nil:
			return nil, virtInternal(ctx, "delete cluster", err)
		}
		setAuditObject(ctx, id.String(), "deleted cluster")
		return &okOutput{}, nil
	}, withAudit("deleteCluster", "cluster"))

	huma.Get(hapi, "/api/v1/orgs/{org}/hosts/{id}/virtualization", func(ctx context.Context, in *hostGetInput) (*hostVirtOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "host id")
		if err != nil {
			return nil, err
		}
		if _, err := deps.Hosts.GetHost(ctx, scope.OrgID, id); err != nil {
			return nil, mapHostsErr(ctx, err)
		}
		v, err := deps.Virt.Host(ctx, scope.OrgID, id)
		if err != nil {
			return nil, virtInternal(ctx, "host virtualization", err)
		}
		out := &hostVirtOutput{}
		out.Body.Ambiguous, out.Body.ProxmoxDetected = v.Ambiguous, v.ProxmoxDetected
		if n := v.Node; n != nil {
			out.Body.Node = &hostNodeDTO{ClusterID: n.ClusterID.String(), ClusterName: n.ClusterName, Kind: n.Kind, Name: n.Name,
				State: toNodeStateDTO(n.State), ReportedAt: n.ReportedAt, Guests: toGuestDTOs(n.Guests)}
		}
		if g := v.Guest; g != nil {
			out.Body.Guest = &placementDTO{ClusterID: g.ClusterID.String(), ClusterName: g.ClusterName, Kind: g.Kind, NodeName: g.NodeName,
				NodeHostID: g.NodeHostID.String(), GuestID: g.GuestID, Type: g.Type, Name: g.Name}
		}
		return out, nil
	})
}
