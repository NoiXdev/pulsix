package virt_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/virt"
)

// TestSQLStoreNamesEveryFailingStatement: each statement of an inventory
// write, of the cluster and node reads, of the link bookkeeping and of a
// node's removal fails in turn (testdb.QueryFailer); the call answers
// behind that statement's wrap text, and the inventory is as it was.
func TestSQLStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	org, hosts := seed(t, d, "virt-steps", "pve1")
	host := hosts["pve1"]
	s := virt.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	apply := func() error {
		return s.InTx(scoped, org, func(ctx context.Context) error {
			return s.ApplyInventory(ctx, org, host, inv("pve1", vm("101", "running")), virt.ClusterState{}, virt.NodeState{})
		})
	}
	if err := apply(); err != nil {
		t.Fatal(err)
	}
	clusters, err := s.ListClusters(scoped, org)
	if err != nil || len(clusters) != 1 {
		t.Fatalf("clusters = %+v, %v", clusters, err)
	}
	cluster := clusters[0].ID

	for _, c := range []struct {
		query, want string
		call        func() error
	}{
		{"UpsertVirtCluster", "upsert cluster: ", apply},
		{"DeleteVirtNodeGuestsElsewhere", "leave the old cluster: ", apply},
		{"UpsertVirtNode", "upsert node: ", apply},
		{"UpsertVirtGuests", "upsert guests: ", apply},
		{"DeleteVirtGuestsGone", "delete gone guests: ", apply},
		{"DeleteVirtNodeStorages", "delete storages: ", apply},
		{"InsertVirtStorages", "insert storages: ", apply},
		{"ListVirtClusterNodes", "list nodes: ", func() error { _, err := s.Cluster(scoped, org, cluster); return err }},
		{"ListVirtClusterGuests", "list guests: ", func() error { _, err := s.Cluster(scoped, org, cluster); return err }},
		{"ListVirtClusterStorages", "list storages: ", func() error { _, err := s.Cluster(scoped, org, cluster); return err }},
		{"ListVirtNodeGuests", "list node guests: ", func() error { _, err := s.HostNode(scoped, org, host); return err }},
		{"ListVirtLinkGuests", "list link guests: ", func() error { _, _, _, err := s.LinkInputs(scoped, org); return err }},
		{"ListVirtLinkHosts", "list link hosts: ", func() error { _, _, _, err := s.LinkInputs(scoped, org); return err }},
		{"ListVirtHostLinks", "list host links: ", func() error { _, _, _, err := s.LinkInputs(scoped, org); return err }},
		{"DeleteVirtHostLinks", "delete host links: ", func() error { return s.SetHostLinks(scoped, org, nil) }},
		{"InsertVirtHostLinks", "insert host links: ", func() error {
			return s.SetHostLinks(scoped, org, []virt.HostLink{{HostID: host, ClusterID: cluster, GuestID: "101"}})
		}},
		{"UpdateVirtGuestLinks", "update links: ", func() error { return s.UpdateLinks(scoped, org, nil) }},
		{"ListVirtNodesForSweep", "list nodes: ", func() error { _, err := s.SweepNodes(ctx); return err }},
		{"ListVirtOrgsWithLinks", "list organizations: ", func() error { _, err := s.OrgsWithLinks(ctx); return err }},
		{"LockVirtOrg", "lock virt: ", func() error { _, err := s.DeleteNode(scoped, org, host, at0); return err }},
		{"DeleteVirtNode", "delete node: ", func() error { _, err := s.DeleteNode(scoped, org, host, at0); return err }},
		{"CloseEmptyVirtClusterAlerts", "close empty clusters' alerts: ", func() error { _, err := s.DeleteNode(scoped, org, host, at0); return err }},
		{"DeleteEmptyVirtClusters", "delete empty clusters: ", func() error { _, err := s.DeleteNode(scoped, org, host, at0); return err }},
		{"LockVirtOrg", "lock virt: ", func() error { return s.DeleteCluster(scoped, org, cluster) }},
		{"VirtClusterNodeCount", "cluster nodes: ", func() error { return s.DeleteCluster(scoped, org, cluster) }},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := c.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	view, err := s.Cluster(scoped, org, cluster)
	if err != nil || len(view.Nodes) != 1 || len(view.Guests) != 1 {
		t.Fatalf("cluster after the failures = %+v, %v; want its node and guest", view, err)
	}
}
