package virt

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
)

// fakeStore records ApplyInventory and serves link inputs.
type fakeStore struct {
	applied  []Inventory
	guests   []LinkGuest
	hosts    []LinkHost
	updated  []LinkResult
	links    []HostLink
	relinks  int
	hasGuest bool
	err      error
	pve      string
	matches  []Placement
	states   []LinkState
}

func (f *fakeStore) InTx(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
	return fn(ctx)
}
func (f *fakeStore) Lock(context.Context, uuid.UUID) error { return nil }
func (f *fakeStore) ApplyInventory(_ context.Context, _, _ uuid.UUID, inv Inventory, _ ClusterState, _ NodeState) error {
	f.applied = append(f.applied, inv)
	return f.err
}
func (f *fakeStore) HasGuests(context.Context, uuid.UUID) (bool, error) { return f.hasGuest, nil }
func (f *fakeStore) LinkInputs(context.Context, uuid.UUID) ([]LinkGuest, []LinkHost, []HostLink, error) {
	f.relinks++
	return f.guests, f.hosts, f.links, nil
}
func (f *fakeStore) SetHostLinks(_ context.Context, _ uuid.UUID, l []HostLink) error {
	f.links = l
	return nil
}
func (f *fakeStore) UpdateLinks(_ context.Context, _ uuid.UUID, l []LinkResult) error {
	f.updated = append(f.updated, l...)
	return nil
}
func (f *fakeStore) ListClusters(context.Context, uuid.UUID) ([]ClusterSummary, error) {
	return nil, nil
}
func (f *fakeStore) Cluster(context.Context, uuid.UUID, uuid.UUID) (ClusterView, error) {
	return ClusterView{}, nil
}
func (f *fakeStore) HostNode(context.Context, uuid.UUID, uuid.UUID) (*HostNode, error) {
	return nil, nil
}
func (f *fakeStore) HostMatches(context.Context, uuid.UUID, uuid.UUID) ([]Placement, []LinkState, error) {
	return f.matches, f.states, nil
}
func (f *fakeStore) PVEVersion(context.Context, uuid.UUID, uuid.UUID) (string, error) {
	return f.pve, nil
}

type fakeItems struct {
	items     []string
	forgotten []string
	failOn    string
}

func (f *fakeItems) ItemsOfCheck(context.Context, uuid.UUID, uuid.UUID, string) ([]string, error) {
	return f.items, nil
}
func (f *fakeItems) ForgetItem(_ context.Context, _, _ uuid.UUID, key, item string) error {
	if item == f.failOn {
		return checks.ErrNotFound
	}
	f.forgotten = append(f.forgotten, key+":"+item)
	return nil
}

type fakePlugins bool

func (f fakePlugins) HostRunsPlugin(context.Context, uuid.UUID, uuid.UUID, string) (bool, error) {
	return bool(f), nil
}

func (f fakePlugins) HostRunsCheck(context.Context, uuid.UUID, uuid.UUID, string, string) (bool, error) {
	return bool(f), nil
}

func sampleInventory() Inventory {
	return Inventory{
		CheckKey: "pve", At: time.Unix(1795773600, 0), Kind: KindProxmox, Identity: "sha256:aa/cluster:lab", Name: "lab", NodeName: "pve1",
		Members:  []Member{{Name: "pve1", Online: true}, {Name: "pve2", Online: true}},
		Guests:   []Guest{{ID: "101", Type: "qemu", Name: "web", Status: "running"}, {ID: "203", Type: "lxc", Name: "db", Status: "running"}},
		Storages: []Storage{{Name: "local", Type: "dir", Active: true}},
		Proxmox:  &ProxmoxState{Quorate: true, Replication: []Replication{{ID: "101-0"}}},
	}
}

// TestRecordInventoryForgetsOldItems: after a migration away the old
// node's guest items go at once, as do storages, members and replication
// jobs the inventory no longer lists; node, cluster and the listed items
// stay, and an item already gone is no error.
func TestRecordInventoryForgetsOldItems(t *testing.T) {
	st := &fakeStore{}
	items := &fakeItems{items: []string{
		"", "node", "cluster", "qemu/101", "qemu/102", "lxc/203", "lxc/204", "storage/local", "storage/nfs",
		"member/pve1", "member/pve3", "replication/101-0", "replication/102-0", "other/x",
	}, failOn: "lxc/204"}
	s := NewService(st, items, nil, nil)
	if err := s.RecordInventory(context.Background(), uuid.New(), uuid.New(), sampleInventory()); err != nil {
		t.Fatal(err)
	}
	want := []string{"pve:qemu/102", "pve:storage/nfs", "pve:member/pve3", "pve:replication/102-0"}
	if !slices.Equal(items.forgotten, want) {
		t.Fatalf("forgotten = %v, want %v", items.forgotten, want)
	}
	if len(st.applied) != 1 {
		t.Fatal("inventory not applied")
	}
}

func TestForgetOnlyListedPrefixes(t *testing.T) {
	got := itemsToForget([]string{"", "node", "cluster", "qemux/1", "storage/a", "lxc/1"}, map[string]bool{"lxc/1": true})
	if !slices.Equal(got, []string{"storage/a"}) {
		t.Fatalf("got %v", got)
	}
}

func TestRecordInventoryRefusesOverBounds(t *testing.T) {
	st := &fakeStore{}
	s := NewService(st, nil, nil, nil)
	for name, mutate := range map[string]func(*Inventory){
		"kind":         func(i *Inventory) { i.Kind = "vmware" },
		"identity":     func(i *Inventory) { i.Identity = "" },
		"long name":    func(i *Inventory) { i.Name = strings.Repeat("x", MaxText+1) },
		"guests":       func(i *Inventory) { i.Guests = make([]Guest, MaxGuests+1) },
		"duplicate":    func(i *Inventory) { i.Guests = append(i.Guests, i.Guests[0]) },
		"bad utf8":     func(i *Inventory) { i.Guests[0].Name = "\xff" },
		"macs":         func(i *Inventory) { i.Guests[0].MACs = make([]string, MaxMACs+1) },
		"replication":  func(i *Inventory) { i.Proxmox.Replication[0].Error = strings.Repeat("e", MaxErrorText+1) },
		"storage name": func(i *Inventory) { i.Storages[0].Name = "" },
		"guest type":   func(i *Inventory) { i.Guests[0].Type = "constructor" },
		"guest id":     func(i *Inventory) { i.Guests[0].ID = "10a" },
		"long id":      func(i *Inventory) { i.Guests[0].ID = "12345678901" },
	} {
		inv := sampleInventory()
		mutate(&inv)
		if err := s.RecordInventory(context.Background(), uuid.New(), uuid.New(), inv); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(st.applied) != 0 {
		t.Fatal("a refused inventory was applied")
	}
}

// TestRelinkWritesOnlyChanges: the pass writes the guests whose link
// changed.
func TestRelinkWritesOnlyChanges(t *testing.T) {
	h := uuid.New()
	c := uuid.New()
	st := &fakeStore{hasGuest: true,
		guests: []LinkGuest{
			{ClusterID: c, ID: "101", Type: "qemu", UUID: "u1", State: LinkLinked, Match: &h},
			{ClusterID: c, ID: "102", Type: "qemu", UUID: "u2"},
		},
		links: []HostLink{{HostID: h, ClusterID: c, GuestID: "101"}},
		hosts: []LinkHost{{ID: h, UUID: "u1"}, {ID: uuid.New(), UUID: "u2"}}}
	s := NewService(st, nil, nil, nil)
	org, host := uuid.New(), uuid.New()
	if err := s.HostFactsChanged(context.Background(), org, host, "u2", ""); err != nil {
		t.Fatal(err)
	}
	if len(st.updated) != 1 || st.updated[0].ID != "102" || st.updated[0].State != LinkLinked {
		t.Fatalf("updated = %+v", st.updated)
	}
	// The same identifiers again: no pass (fix round 1, M11).
	if err := s.HostFactsChanged(context.Background(), org, host, "U2", ""); err != nil || st.relinks != 1 {
		t.Fatalf("relinks = %d, %v", st.relinks, err)
	}
	if err := s.HostFactsChanged(context.Background(), org, host, "u3", ""); err != nil || st.relinks != 2 {
		t.Fatalf("a changed identifier did not relink: %d", st.relinks)
	}
	st = &fakeStore{}
	if err := NewService(st, nil, nil, nil).HostFactsChanged(context.Background(), uuid.New(), uuid.New(), "u", ""); err != nil || st.relinks != 0 {
		t.Fatal("an organization without guests is relinked")
	}
}

// TestInventoryRelinksOnlyOnChange (fix round 1, M11): an inventory whose
// guests read the same as the last one does not relink, unless a host of
// the organization is held for a missing guest.
func TestInventoryRelinksOnlyOnChange(t *testing.T) {
	st := &fakeStore{}
	s := NewService(st, nil, nil, nil)
	org, host := uuid.New(), uuid.New()
	inv := sampleInventory()
	for i := 0; i < 3; i++ {
		inv.At = inv.At.Add(time.Minute)
		inv.Guests[0].CPU = float64(i) // not a link input
		if err := s.RecordInventory(context.Background(), org, host, inv); err != nil {
			t.Fatal(err)
		}
	}
	if st.relinks != 1 {
		t.Fatalf("relinks = %d, want 1", st.relinks)
	}
	inv.Guests[0].Status = "stopped"
	_ = s.RecordInventory(context.Background(), org, host, inv)
	if st.relinks != 2 {
		t.Fatalf("a status change did not relink: %d", st.relinks)
	}
	// A held host keeps every inventory relinking until it is decided.
	h, c := uuid.New(), uuid.New()
	since := time.Now()
	st.links = []HostLink{{HostID: h, ClusterID: c, GuestID: "100", MissingSince: &since}}
	inv.Guests[0].Status = "running"
	_ = s.RecordInventory(context.Background(), org, host, inv)
	_ = s.RecordInventory(context.Background(), org, host, inv)
	if st.relinks != 4 {
		t.Fatalf("relinks while held = %d, want 4", st.relinks)
	}
}

func TestHostView(t *testing.T) {
	p := Placement{NodeName: "pve1", ClusterName: "lab", GuestID: "101"}
	st := &fakeStore{pve: "8.2.4", matches: []Placement{p}, states: []LinkState{LinkLinked}}
	v, err := NewService(st, nil, fakePlugins(false), nil).Host(context.Background(), uuid.New(), uuid.New())
	if err != nil || v.Guest == nil || v.Guest.NodeName != "pve1" || v.Ambiguous || !v.ProxmoxDetected {
		t.Fatalf("view = %+v, err = %v", v, err)
	}
	st = &fakeStore{pve: "8.2.4", matches: []Placement{p, p}, states: []LinkState{LinkContested, LinkContested}}
	v, _ = NewService(st, nil, fakePlugins(true), nil).Host(context.Background(), uuid.New(), uuid.New())
	if v.Guest != nil || !v.Ambiguous || v.ProxmoxDetected {
		t.Fatalf("view = %+v", v)
	}
	v, _ = NewService(&fakeStore{}, nil, fakePlugins(false), nil).Host(context.Background(), uuid.New(), uuid.New())
	if v.ProxmoxDetected {
		t.Fatal("a host without pve_version is offered the check")
	}
}

func TestMergeMembers(t *testing.T) {
	h := uuid.New()
	got := mergeMembers([]NodeView{{Name: "pve1", HostID: &h}}, []Member{{Name: "pve3", Online: false}, {Name: "pve1", Online: true}})
	if len(got) != 2 || got[0].Name != "pve1" || !*got[0].Online || got[1].HostID != nil || *got[1].Online {
		t.Fatalf("got %+v", got)
	}
}

func (f *fakeStore) SweepNodes(context.Context) ([]SweepNode, error)           { return nil, nil }
func (f *fakeStore) DeleteCluster(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (f *fakeStore) DeleteNode(context.Context, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return false, nil
}
func (f *fakeStore) OrgsWithLinks(context.Context) ([]uuid.UUID, error) { return nil, nil }

// TestFactsWithoutGuestsKeepAHold (re-review N4): identifiers reported in
// an organization without guests do not clear a hold another host set.
func TestFactsWithoutGuestsKeepAHold(t *testing.T) {
	st := &fakeStore{}
	s := NewService(st, nil, nil, nil)
	org := uuid.New()
	s.remember(org, "", "", true)
	if err := s.HostFactsChanged(context.Background(), org, uuid.New(), "u", ""); err != nil {
		t.Fatal(err)
	}
	if !s.changed(org, "g:x", "") {
		t.Fatal("the hold was cleared")
	}
}

// TestRedactedItemsAreNotForgotten (re-review R2-1): with a secret "1010"
// the agent sends VM 1010's items as qemu/[secret] while the inventory
// lists 1010 verbatim; the forget leaves the redacted item alone instead
// of forgetting it every round.
func TestRedactedItemsAreNotForgotten(t *testing.T) {
	st := &fakeStore{}
	items := &fakeItems{items: []string{"qemu/[secret]", "storage/nfs-[secret]", "qemu/102"}}
	inv := sampleInventory()
	inv.Guests[0].ID = "1010"
	if err := NewService(st, items, nil, nil).RecordInventory(context.Background(), uuid.New(), uuid.New(), inv); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(items.forgotten, []string{"pve:qemu/102"}) {
		t.Fatalf("forgotten = %v", items.forgotten)
	}
}
