package api_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/virt"
)

type clusterOut struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Nodes         int    `json:"nodes"`
	Members       int    `json:"members"`
	MembersOnline int    `json:"members_online"`
	Guests        int    `json:"guests"`
	Quorate       *bool  `json:"quorate"`
}

type guestOut struct {
	ID             string  `json:"id"`
	NodeName       string  `json:"node_name"`
	Link           string  `json:"link"`
	LinkedHostID   *string `json:"linked_host_id"`
	LinkedHostName string  `json:"linked_host_name"`
	LastBackup     *string `json:"last_backup"`
}

func recordTestInventory(t *testing.T, f runFixture) {
	t.Helper()
	at := time.Now().UTC().Truncate(time.Second)
	inv := virt.Inventory{
		CheckKey: "proxmox", At: at, Kind: virt.KindProxmox, Identity: "sha256:aa/cluster:lab", Name: "lab", NodeName: "pve1",
		Members: []virt.Member{{Name: "pve1", Online: true}, {Name: "pve2"}},
		Guests: []virt.Guest{
			{ID: "101", Type: "qemu", Name: "web", Status: "running", SMBIOSUUID: "0f1e2d3c-0000-4000-8000-000000000101", LastBackup: at.Add(-time.Hour)},
			{ID: "102", Type: "qemu", Name: "scratch", Status: "stopped"},
		},
		Storages: []virt.Storage{{Name: "local", Type: "dir", Active: true, UsedBytes: 1, TotalBytes: 4}},
		Proxmox:  &virt.ProxmoxState{Version: "8.2.4", Quorate: true, UpdatesPending: -1},
	}
	if err := f.s.Virt.RecordInventory(context.Background(), f.orgID, f.hostA, inv); err != nil {
		t.Fatal(err)
	}
}

func TestClusterRoutes(t *testing.T) {
	f := newRunFixture(t, "virt-routes")
	if _, err := f.s.DB.Pool().Exec(context.Background(), `UPDATE hosts SET facts = '{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}' WHERE id = $1`, f.hostB); err != nil {
		t.Fatal(err)
	}
	recordTestInventory(t, f)
	base := f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/clusters"
	var list struct {
		Clusters []clusterOut `json:"clusters"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, base, nil), &list)
	if len(list.Clusters) != 1 {
		t.Fatalf("clusters = %+v", list.Clusters)
	}
	c := list.Clusters[0]
	if c.Name != "lab" || c.Nodes != 1 || c.Members != 2 || c.MembersOnline != 1 || c.Guests != 2 || c.Quorate == nil || !*c.Quorate {
		t.Fatalf("cluster = %+v", c)
	}
	var view struct {
		Cluster clusterOut `json:"cluster"`
		Nodes   []struct {
			Name   string  `json:"name"`
			HostID *string `json:"host_id"`
			Online *bool   `json:"online"`
			State  struct {
				Version        string `json:"version"`
				UpdatesPending *int   `json:"updates_pending"`
			} `json:"state"`
		} `json:"nodes"`
		Guests   []guestOut `json:"guests"`
		Storages []struct {
			Name string `json:"name"`
		} `json:"storages"`
		Proxmox struct {
			ReportedBy string `json:"reported_by"`
		} `json:"proxmox"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, base+"/"+c.ID, nil), &view)
	if len(view.Nodes) != 2 || view.Nodes[0].HostID == nil || *view.Nodes[0].HostID != f.hostA.String() || view.Nodes[1].HostID != nil ||
		view.Nodes[0].State.Version != "8.2.4" || view.Nodes[0].State.UpdatesPending != nil {
		t.Fatalf("nodes = %+v", view.Nodes)
	}
	if len(view.Guests) != 2 || view.Guests[0].Link != "linked" || *view.Guests[0].LinkedHostID != f.hostB.String() ||
		view.Guests[0].LinkedHostName != "web-2" || view.Guests[0].LastBackup == nil || view.Guests[1].LastBackup != nil {
		t.Fatalf("guests = %+v", view.Guests)
	}
	if len(view.Storages) != 1 || view.Proxmox.ReportedBy != "pve1" {
		t.Fatalf("view = %+v", view)
	}
	if resp := requestJSON(t, f.viewerC, http.MethodGet, base+"/0197c0a2-0000-7000-8000-000000000001", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown cluster = %d", resp.StatusCode)
	}
	if resp := requestJSON(t, f.viewerC, http.MethodGet, base+"/nope", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad id = %d", resp.StatusCode)
	}
}

func TestHostVirtualizationRoute(t *testing.T) {
	f := newRunFixture(t, "virt-host")
	ctx := context.Background()
	if _, err := f.s.DB.Pool().Exec(ctx, `UPDATE hosts SET facts = '{"machine_uuid": "0f1e2d3c-0000-4000-8000-000000000101"}' WHERE id = $1`, f.hostB); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Pool().Exec(ctx, `UPDATE hosts SET facts = '{"pve_version": "8.2.4"}', monitored = true WHERE id = $1`, f.hostA); err != nil {
		t.Fatal(err)
	}
	recordTestInventory(t, f)
	hostURL := func(id string) string {
		return f.s.HTTP.URL + "/api/v1/orgs/" + f.orgSlug + "/hosts/" + id + "/virtualization"
	}
	type out struct {
		Node *struct {
			ClusterName string     `json:"cluster_name"`
			Name        string     `json:"name"`
			Guests      []guestOut `json:"guests"`
		} `json:"node"`
		Guest *struct {
			NodeName    string `json:"node_name"`
			ClusterName string `json:"cluster_name"`
			NodeHostID  string `json:"node_host_id"`
		} `json:"guest"`
		Ambiguous       bool `json:"ambiguous"`
		ProxmoxDetected bool `json:"proxmox_detected"`
	}
	var node out
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, hostURL(f.hostA.String()), nil), &node)
	if node.Node == nil || node.Node.ClusterName != "lab" || len(node.Node.Guests) != 2 || node.Guest != nil || !node.ProxmoxDetected {
		t.Fatalf("node host = %+v", node)
	}
	var guest out
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, hostURL(f.hostB.String()), nil), &guest)
	if guest.Node != nil || guest.Guest == nil || guest.Guest.NodeName != "pve1" || guest.Guest.NodeHostID != f.hostA.String() || guest.ProxmoxDetected {
		t.Fatalf("guest host = %+v", guest)
	}
	// Turning the check on (the hint's action) ends the hint.
	resp := postJSON(t, f.operatorC, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+"/checks", map[string]any{
		"key": "proxmox", "plugin": "proxmox", "interval_seconds": 60, "binding_kind": "host", "host_id": f.hostA.String(),
		"params": map[string]any{"expected_running": []string{"101"}},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create check = %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, hostURL(f.hostA.String()), nil), &node)
	if node.ProxmoxDetected {
		t.Fatal("the hint stays after the check was added")
	}
	if resp := requestJSON(t, f.viewerC, http.MethodGet, hostURL("0197c0a2-0000-7000-8000-000000000001"), nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown host = %d", resp.StatusCode)
	}
}

// TestClusterRoutesStayInTheirOrganization (fix round 1, I3): a member of
// another organization reads none of this one's clusters or a host's
// virtualization, through its own organization or this one's.
func TestClusterRoutesStayInTheirOrganization(t *testing.T) {
	f := newRunFixture(t, "virt-tenancy")
	recordTestInventory(t, f)
	outsider := f.s.SeedUser("virt-outsider@example.test", "correct horse battery")
	f.s.SeedOrg("virt-other", outsider)
	c := f.s.LoginAs(outsider)
	var list struct {
		Clusters []clusterOut `json:"clusters"`
	}
	decodeInto(t, requestJSON(t, f.viewerC, http.MethodGet, f.s.HTTP.URL+"/api/v1/orgs/"+f.orgSlug+"/clusters", nil), &list)
	id := list.Clusters[0].ID
	for _, url := range []string{
		"/api/v1/orgs/" + f.orgSlug + "/clusters",
		"/api/v1/orgs/" + f.orgSlug + "/clusters/" + id,
		"/api/v1/orgs/" + f.orgSlug + "/hosts/" + f.hostA.String() + "/virtualization",
	} {
		if resp := requestJSON(t, c, http.MethodGet, f.s.HTTP.URL+url, nil); resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s = %d", url, resp.StatusCode)
		}
	}
	// Through its own organization: the other organization's ids are not found.
	if resp := requestJSON(t, c, http.MethodGet, f.s.HTTP.URL+"/api/v1/orgs/virt-other/clusters/"+id, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("cluster via own org = %d", resp.StatusCode)
	}
	if resp := requestJSON(t, c, http.MethodGet, f.s.HTTP.URL+"/api/v1/orgs/virt-other/hosts/"+f.hostA.String()+"/virtualization", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("host via own org = %d", resp.StatusCode)
	}
	var own struct {
		Clusters []clusterOut `json:"clusters"`
	}
	decodeInto(t, requestJSON(t, c, http.MethodGet, f.s.HTTP.URL+"/api/v1/orgs/virt-other/clusters", nil), &own)
	if len(own.Clusters) != 0 {
		t.Errorf("own org lists %+v", own.Clusters)
	}
}
