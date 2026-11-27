package agentapi

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/virt"
)

type fakeVirt struct {
	mu       sync.Mutex
	invs     []virt.Inventory
	hosts    []uuid.UUID
	relinked int
	err      error
}

func (f *fakeVirt) RecordInventory(_ context.Context, _, hostID uuid.UUID, inv virt.Inventory) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.invs = append(f.invs, inv)
	f.hosts = append(f.hosts, hostID)
	return f.err
}

func (f *fakeVirt) HostFactsChanged(context.Context, uuid.UUID, uuid.UUID, string, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relinked++
	return nil
}

func (f *fakeVirt) snapshot() ([]virt.Inventory, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]virt.Inventory(nil), f.invs...), f.relinked
}

func withVirt(v VirtPort) func(*Deps) { return func(d *Deps) { d.Virt = v } }

func inventoryMessage() *agentpb.AgentMessage {
	at := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	return &agentpb.AgentMessage{Body: &agentpb.AgentMessage_VirtualizationInventory{VirtualizationInventory: &agentpb.VirtualizationInventory{
		CheckKey: "pve", At: timestamppb.New(at), Kind: "proxmox", Identity: "sha256:aa/cluster:lab", Name: "lab", NodeName: "pve1",
		Members: []*agentpb.VirtMember{{Name: "pve1", Online: true}},
		Guests: []*agentpb.VirtGuest{{Id: "101", Type: "qemu", Name: "web", Status: "running", ShouldRun: true,
			LastBackup: timestamppb.New(at.Add(-time.Hour)), SmbiosUuid: "u", MemoryBytes: 5}},
		Storages: []*agentpb.VirtStorage{{Name: "local", Type: "dir", Active: true, TotalBytes: 9}},
		Proxmox: &agentpb.ProxmoxState{Version: "8.2.4", Quorate: true, UpdatesPending: -1,
			Replication: []*agentpb.ProxmoxReplication{{Id: "101-0", FailCount: 2}}},
	}}}
}

func TestInventoryReachesVirt(t *testing.T) {
	v := &fakeVirt{}
	h := newHarnessFull(t, true, nil, nil, nil, "", withVirt(v))
	resp, client := enrollAnAgent(t, h, "pve1")
	stream, err := (*client).AgentStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(inventoryMessage()); err != nil {
		t.Fatal(err)
	}
	if ack, err := recvWithin(t, stream, recvTimeout); err != nil || !ack.GetAck() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	invs, _ := v.snapshot()
	if len(invs) != 1 {
		t.Fatalf("inventories = %d", len(invs))
	}
	got := invs[0]
	if got.CheckKey != "pve" || got.Guests[0].ID != "101" || got.Guests[0].LastBackup.IsZero() || got.Storages[0].TotalBytes != 9 ||
		got.Proxmox.UpdatesPending != -1 || got.Proxmox.Replication[0].LastSync != nil || got.Proxmox.Replication[0].FailCount != 2 {
		t.Fatalf("inventory = %+v", got)
	}
	if v.hosts[0].String() != resp.GetHostId() {
		t.Fatalf("host = %s, want %s", v.hosts[0], resp.GetHostId())
	}
}

func TestInventoryWithoutPortIsDropped(t *testing.T) {
	h := newHarness(t)
	_, client := enrollAnAgent(t, h, "pve1")
	stream, err := (*client).AgentStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(inventoryMessage()); err != nil {
		t.Fatal(err)
	}
	if ack, err := recvWithin(t, stream, recvTimeout); err != nil || !ack.GetAck() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if !strings.Contains(h.logs.String(), "no virt service is wired") {
		t.Fatalf("log = %s", h.logs.String())
	}
}

// TestInventoryOverBoundsIsDropped (fix round 1, I1): the domain's
// refusal drops the inventory with a log; the stream lives on.
func TestInventoryOverBoundsIsDropped(t *testing.T) {
	v := &fakeVirt{err: fmt.Errorf("%w: inventory identity", virt.ErrInvalidInput)}
	h := newHarnessFull(t, true, nil, nil, nil, "", withVirt(v))
	_, client := enrollAnAgent(t, h, "pve1")
	stream, err := (*client).AgentStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(inventoryMessage()); err != nil {
		t.Fatal(err)
	}
	if ack, err := recvWithin(t, stream, recvTimeout); err != nil || !ack.GetAck() {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if !strings.Contains(h.logs.String(), "virtualization inventory refused and dropped") {
		t.Fatalf("log = %s", h.logs.String())
	}
	// The next message is still processed.
	if err := stream.Send(inventoryMessage()); err != nil {
		t.Fatal(err)
	}
	if ack, err := recvWithin(t, stream, recvTimeout); err != nil || !ack.GetAck() {
		t.Fatalf("second ack = %+v, %v", ack, err)
	}
}

// TestFactsRelink: facts carrying machine_uuid or macs relink the
// organization's guests; other facts do not.
func TestFactsRelink(t *testing.T) {
	v := &fakeVirt{}
	h := newHarnessFull(t, true, nil, nil, nil, "", withVirt(v))
	_, client := enrollAnAgent(t, h, "web")
	stream, err := (*client).AgentStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, values := range []map[string]string{{"os": "linux"}, {"os": "linux", "machine_uuid": "u"}, {"macs": "02:00:00:00:00:01"}} {
		if err := stream.Send(&agentpb.AgentMessage{Body: &agentpb.AgentMessage_Facts{Facts: &agentpb.Facts{Values: values}}}); err != nil {
			t.Fatal(err)
		}
		if ack, err := recvWithin(t, stream, recvTimeout); err != nil || !ack.GetAck() {
			t.Fatalf("ack = %+v, %v", ack, err)
		}
	}
	if _, n := v.snapshot(); n != 2 {
		t.Fatalf("relinked %d times, want 2", n)
	}
}
