package virt

import (
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// LinkGuest is what the link pass knows of a guest.
type LinkGuest struct {
	ClusterID uuid.UUID
	ID        string
	Type      string
	Status    string
	UUID      string
	MACs      []string
	State     LinkState
	Match     *uuid.UUID
}

// LinkHost is a host's identifiers (its machine_uuid and macs facts).
type LinkHost struct {
	ID   uuid.UUID
	UUID string
	MACs []string
}

// LinkResult is a guest's link after a pass.
type LinkResult struct {
	ClusterID uuid.UUID
	ID        string
	State     LinkState
	Match     *uuid.UUID
}

// swapUUID returns u with the byte order of its first three fields
// reversed: the form a VM's SMBIOS UUID takes when one side decodes it
// per SMBIOS before 2.6 and the other after. "" for anything that is not
// the canonical form.
func swapUUID(u string) string {
	p := strings.Split(u, "-")
	if len(p) != 5 || len(p[0]) != 8 || len(p[1]) != 4 || len(p[2]) != 4 {
		return ""
	}
	rev := func(s string) string {
		var b strings.Builder
		for i := len(s) - 2; i >= 0; i -= 2 {
			b.WriteString(s[i : i+2])
		}
		return b.String()
	}
	return rev(p[0]) + "-" + rev(p[1]) + "-" + rev(p[2]) + "-" + p[3] + "-" + p[4]
}

// linkGrace is how long a host keeps its link to a guest that has
// vanished from the inventories or stopped matching (fix round 1, B1): a
// migration whose old node reports first deletes the guest's row until the
// new node reports it, a guest configuration read can fail for a round,
// and in that time no other guest — a restored copy with the same UUID —
// may take the host. Ten minutes covers a migration and several 60 s
// rounds.
const linkGrace = 10 * time.Minute

// HostLink is a host's remembered link (virt_host_links): the guest it is
// linked to, by cluster and guest id, and since when that guest has been
// missing (absent or no longer matching the host alone); nil while it is
// there.
type HostLink struct {
	HostID       uuid.UUID
	ClusterID    uuid.UUID
	GuestID      string
	MissingSince *time.Time
}

// decideLinks is the link rule (spec "Linking", both directions):
//
//   - A VM's candidates are the hosts whose machine_uuid is its SMBIOS UUID
//     (or that UUID with the first three fields byte-swapped); a
//     container's are the hosts sharing one of its MAC addresses.
//   - Two or more candidates: ambiguous, no link (a cloned template).
//   - One host matched by one guest: linked.
//   - One host matched by several guests (a restore beside the original):
//     the guest the host remembers stays linked while it matches;
//     otherwise the one running guest; otherwise none, and the guests are
//     contested (the host shows "ambiguous"). The losers keep the host as
//     their match with state none.
//
// The link is remembered on the host's side (links), keyed by cluster and
// guest id, so it survives the guest's row being deleted for a moment: while
// the remembered guest is missing for less than linkGrace the host is held —
// no other guest takes it, whatever matches — and once it is back it is
// linked again. After linkGrace the memory is dropped and the rule above
// decides afresh.
//
// It returns the guests' links in the guests' order and the hosts' links
// as they should be stored from now on.
func decideLinks(guests []LinkGuest, hosts []LinkHost, links []HostLink, now time.Time) ([]LinkResult, []HostLink) {
	byUUID := map[string][]uuid.UUID{}
	byMAC := map[string][]uuid.UUID{}
	for _, h := range hosts {
		if u := strings.ToLower(strings.TrimSpace(h.UUID)); u != "" {
			byUUID[u] = append(byUUID[u], h.ID)
		}
		for _, m := range h.MACs {
			if m = strings.ToLower(strings.TrimSpace(m)); m != "" {
				byMAC[m] = append(byMAC[m], h.ID)
			}
		}
	}
	out := make([]LinkResult, len(guests))
	single := map[uuid.UUID][]int{} // host -> guests whose only candidate it is
	for i, g := range guests {
		out[i] = LinkResult{ClusterID: g.ClusterID, ID: g.ID, State: LinkNone}
		cand := map[uuid.UUID]bool{}
		switch g.Type {
		case "qemu":
			if u := strings.ToLower(g.UUID); u != "" {
				for _, id := range byUUID[u] {
					cand[id] = true
				}
				if s := swapUUID(u); s != "" && s != u {
					for _, id := range byUUID[s] {
						cand[id] = true
					}
				}
			}
		case "lxc":
			for _, m := range g.MACs {
				for _, id := range byMAC[strings.ToLower(m)] {
					cand[id] = true
				}
			}
		}
		switch len(cand) {
		case 0:
		case 1:
			for id := range cand {
				single[id] = append(single[id], i)
			}
		default:
			out[i].State = LinkAmbiguous
		}
	}
	memory := make(map[uuid.UUID]HostLink, len(links))
	hostSet := map[uuid.UUID]bool{}
	for _, l := range links {
		memory[l.HostID] = l
		hostSet[l.HostID] = true
	}
	for id := range single {
		hostSet[id] = true
	}
	hostIDs := make([]uuid.UUID, 0, len(hostSet))
	for id := range hostSet {
		hostIDs = append(hostIDs, id)
	}
	sort.Slice(hostIDs, func(a, b int) bool { return hostIDs[a].String() < hostIDs[b].String() })
	var kept []HostLink
	for _, hid := range hostIDs {
		idx := single[hid]
		h := hid
		for _, i := range idx {
			out[i].Match = &h
		}
		winner, hold := -1, false
		if mem, ok := memory[hid]; ok {
			for _, i := range idx {
				if guests[i].ClusterID == mem.ClusterID && guests[i].ID == mem.GuestID {
					winner = i
				}
			}
			switch {
			case winner >= 0:
			case mem.MissingSince == nil:
				since := now
				mem.MissingSince = &since
				kept, hold = append(kept, mem), true
			case now.Sub(*mem.MissingSince) < linkGrace:
				kept, hold = append(kept, mem), true
			}
		}
		if !hold && winner < 0 {
			switch {
			case len(idx) == 1:
				winner = idx[0]
			case len(idx) > 1:
				running := []int{}
				for _, i := range idx {
					if guests[i].Status == "running" {
						running = append(running, i)
					}
				}
				if len(running) == 1 {
					winner = running[0]
				}
			}
		}
		if winner >= 0 {
			kept = append(kept, HostLink{HostID: hid, ClusterID: guests[winner].ClusterID, GuestID: guests[winner].ID})
		}
		for _, i := range idx {
			switch {
			case i == winner:
				out[i].State = LinkLinked
			case winner < 0 && !hold:
				out[i].State = LinkContested
			default:
				out[i].State = LinkNone
			}
		}
	}
	return out, kept
}

// splitList splits a comma-separated fact value.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, strings.ToLower(p))
		}
	}
	return out
}
