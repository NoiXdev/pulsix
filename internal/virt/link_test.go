package virt

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestUUIDMatchesSwapped(t *testing.T) {
	if got := swapUUID("0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"); got != "3c2d1e0f-5a4b-7869-8796-a5b4c3d2e1f0" {
		t.Fatalf("swap = %q", got)
	}
	if swapUUID("nope") != "" {
		t.Fatal("a non-UUID swaps to something")
	}
	h := uuid.New()
	got, _ := decideLinks(
		[]LinkGuest{{ID: "101", Type: "qemu", UUID: "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"}},
		[]LinkHost{{ID: h, UUID: "3c2d1e0f-5a4b-7869-8796-a5b4c3d2e1f0"}}, nil, time.Now())
	if got[0].State != LinkLinked || *got[0].Match != h {
		t.Fatalf("swapped form not linked: %+v", got[0])
	}
}

func TestDecideLinks(t *testing.T) {
	hA, hB := uuid.MustParse("00000000-0000-4000-8000-00000000000a"), uuid.MustParse("00000000-0000-4000-8000-00000000000b")
	c1, c2 := uuid.New(), uuid.New()
	const u1 = "11111111-1111-4111-8111-111111111111"
	vm := func(c uuid.UUID, id, status string, state LinkState, match *uuid.UUID) LinkGuest {
		return LinkGuest{ClusterID: c, ID: id, Type: "qemu", Status: status, UUID: u1, State: state, Match: match}
	}
	tests := []struct {
		name   string
		guests []LinkGuest
		hosts  []LinkHost
		want   []LinkState
		match  []*uuid.UUID
	}{
		{"no host matches", []LinkGuest{vm(c1, "101", "running", LinkNone, nil)}, []LinkHost{{ID: hA, UUID: "other"}},
			[]LinkState{LinkNone}, []*uuid.UUID{nil}},
		{"one host, one guest", []LinkGuest{vm(c1, "101", "running", LinkNone, nil)}, []LinkHost{{ID: hA, UUID: u1}},
			[]LinkState{LinkLinked}, []*uuid.UUID{&hA}},
		{"cloned template: two hosts match", []LinkGuest{vm(c1, "101", "running", LinkNone, nil)},
			[]LinkHost{{ID: hA, UUID: u1}, {ID: hB, UUID: u1}},
			[]LinkState{LinkAmbiguous}, []*uuid.UUID{nil}},
		{"restore beside the original: the running one wins",
			[]LinkGuest{vm(c1, "101", "running", LinkNone, nil), vm(c1, "901", "stopped", LinkNone, nil)},
			[]LinkHost{{ID: hA, UUID: u1}},
			[]LinkState{LinkLinked, LinkNone}, []*uuid.UUID{&hA, &hA}},
		{"two running, none linked: contested",
			[]LinkGuest{vm(c1, "101", "running", LinkNone, nil), vm(c2, "101", "running", LinkNone, nil)},
			[]LinkHost{{ID: hA, UUID: u1}},
			[]LinkState{LinkContested, LinkContested}, []*uuid.UUID{&hA, &hA}},
		{"none running: contested",
			[]LinkGuest{vm(c1, "101", "stopped", LinkNone, nil), vm(c1, "102", "stopped", LinkNone, nil)},
			[]LinkHost{{ID: hA, UUID: u1}},
			[]LinkState{LinkContested, LinkContested}, []*uuid.UUID{&hA, &hA}},
		{"a container by MAC", []LinkGuest{{ClusterID: c1, ID: "203", Type: "lxc", MACs: []string{"BC:24:11:AA:BB:01"}}},
			[]LinkHost{{ID: hA, MACs: []string{"bc:24:11:aa:bb:01", "02:00:00:00:00:01"}}},
			[]LinkState{LinkLinked}, []*uuid.UUID{&hA}},
		{"a container's MACs on two hosts", []LinkGuest{{ClusterID: c1, ID: "203", Type: "lxc", MACs: []string{"bc:24:11:aa:bb:01", "bc:24:11:aa:bb:02"}}},
			[]LinkHost{{ID: hA, MACs: []string{"bc:24:11:aa:bb:01"}}, {ID: hB, MACs: []string{"bc:24:11:aa:bb:02"}}},
			[]LinkState{LinkAmbiguous}, []*uuid.UUID{nil}},
		{"a VM never links by MAC, a container never by UUID",
			[]LinkGuest{{ClusterID: c1, ID: "101", Type: "qemu", MACs: []string{"bc:24:11:aa:bb:01"}}, {ClusterID: c1, ID: "203", Type: "lxc", UUID: u1}},
			[]LinkHost{{ID: hA, UUID: u1, MACs: []string{"bc:24:11:aa:bb:01"}}},
			[]LinkState{LinkNone, LinkNone}, []*uuid.UUID{nil, nil}},
		{"a guest without identifiers", []LinkGuest{{ClusterID: c1, ID: "101", Type: "qemu"}}, []LinkHost{{ID: hA}},
			[]LinkState{LinkNone}, []*uuid.UUID{nil}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := decideLinks(tc.guests, tc.hosts, nil, time.Now())
			for i := range got {
				if got[i].State != tc.want[i] || !sameID(got[i].Match, tc.match[i]) {
					t.Errorf("guest %d: %s %v, want %s %v", i, got[i].State, got[i].Match, tc.want[i], tc.match[i])
				}
			}
		})
	}
}

// TestStickyLinkSurvivesMigration (fix round 1, B1): the production VM's
// link survives its row vanishing while it migrates and the old node
// reports first; a restored copy with the same UUID never takes the host,
// running or not.
func TestStickyLinkSurvivesMigration(t *testing.T) {
	h, c := uuid.New(), uuid.New()
	const u = "11111111-1111-4111-8111-111111111111"
	hosts := []LinkHost{{ID: h, UUID: u}}
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	for _, copyStatus := range []string{"stopped", "running"} {
		prod := LinkGuest{ClusterID: c, ID: "100", Type: "qemu", Status: "running", UUID: u}
		restore := LinkGuest{ClusterID: c, ID: "900", Type: "qemu", Status: copyStatus, UUID: u}
		links := []HostLink{{HostID: h, ClusterID: c, GuestID: "100"}}
		r, links := decideLinks([]LinkGuest{prod, restore}, hosts, links, t0)
		if r[0].State != LinkLinked || r[1].State != LinkNone {
			t.Fatalf("%s copy, steady: %v %v", copyStatus, r[0].State, r[1].State)
		}
		// The old node reports first: 100's row is gone for a while.
		r, links = decideLinks([]LinkGuest{restore}, hosts, links, t0.Add(time.Minute))
		if r[0].State != LinkNone || len(links) != 1 || links[0].MissingSince == nil {
			t.Fatalf("%s copy, while 100 is missing: %v %+v", copyStatus, r[0].State, links)
		}
		r, links = decideLinks([]LinkGuest{restore}, hosts, links, t0.Add(5*time.Minute))
		if r[0].State != LinkNone {
			t.Fatalf("%s copy took the host inside the grace period", copyStatus)
		}
		// The new node reports 100: linked again, the memory clear.
		r, links = decideLinks([]LinkGuest{{ClusterID: c, ID: "100", Type: "qemu", Status: "running", UUID: u}, restore}, hosts, links, t0.Add(6*time.Minute))
		if r[0].State != LinkLinked || r[1].State != LinkNone || links[0].MissingSince != nil {
			t.Fatalf("%s copy, after the move: %v %v %+v", copyStatus, r[0].State, r[1].State, links)
		}
	}
}

// TestLinkGraceExpires: a remembered guest gone for longer than linkGrace
// is forgotten and the rule decides afresh.
func TestLinkGraceExpires(t *testing.T) {
	h, c := uuid.New(), uuid.New()
	const u = "11111111-1111-4111-8111-111111111111"
	t0 := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	since := t0
	links := []HostLink{{HostID: h, ClusterID: c, GuestID: "100", MissingSince: &since}}
	restore := LinkGuest{ClusterID: c, ID: "900", Type: "qemu", Status: "stopped", UUID: u}
	r, kept := decideLinks([]LinkGuest{restore}, []LinkHost{{ID: h, UUID: u}}, links, t0.Add(linkGrace))
	if r[0].State != LinkLinked || len(kept) != 1 || kept[0].GuestID != "900" {
		t.Fatalf("after the grace period: %v %+v", r[0].State, kept)
	}
	// A remembered guest gone with nothing else matching: dropped after the grace period.
	_, kept = decideLinks(nil, []LinkHost{{ID: h, UUID: u}}, links, t0.Add(linkGrace+time.Second))
	if len(kept) != 0 {
		t.Fatalf("memory kept: %+v", kept)
	}
	// A remembered guest that matches again ends the hold.
	r, kept = decideLinks([]LinkGuest{{ClusterID: c, ID: "100", Type: "qemu", Status: "stopped", UUID: u}, {ClusterID: c, ID: "900", Type: "qemu", Status: "running", UUID: u}},
		[]LinkHost{{ID: h, UUID: u}}, links, t0.Add(time.Minute))
	if r[0].State != LinkLinked || r[1].State != LinkNone || kept[0].MissingSince != nil {
		t.Fatalf("back: %v %v %+v", r[0].State, r[1].State, kept)
	}
}
