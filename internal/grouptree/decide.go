package grouptree

import (
	"bytes"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Candidate is one group's entry for one contested key or tuple. A caller
// with several entries of one group reduces them to one first. Off marks a
// switched-off entry (a disabled rule): it blocks its ancestors' entries
// and never wins. Value is compared to tell a real conflict from a tie
// between equal entries.
type Candidate struct {
	Group     uuid.UUID
	Priority  int
	CreatedAt time.Time
	Off       bool
	Value     string
}

// Decision indexes into the candidates Decide was given.
type Decision struct {
	// Winner is the deciding entry, or -1 when none: no candidate, or every
	// survivor is switched off.
	Winner int
	// Overridden are the entries dropped because a descendant group among
	// the candidates has an entry too, in rank order.
	Overridden []int
	// SwitchedOff are the switched-off survivors that blocked at least one
	// overridden ancestor, in rank order.
	SwitchedOff []int
	// Conflict is set when two or more enabled survivors share the top
	// priority and their values differ: all of them, the winner first.
	Conflict []int
}

// Beats is the ranking between groups that are not ancestor and
// descendant of each other, unchanged from the flat resolvers: the higher
// priority, then the older group, then the smaller id byte for byte. A
// strict total order, so a maximum never depends on visiting order.
func Beats(a, b Candidate) bool {
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return bytes.Compare(a.Group[:], b.Group[:]) < 0
}

// Decide is the one precedence procedure (spec steps 1 to 3; step 0, the
// vantage specificity, is the caller's: it decides each specificity class
// on its own). It is total and free of cycles, unlike a pairwise beats
// that mixed descent and priority:
//
//  1. drop every candidate whose group has a descendant among the
//     candidates (descendants override ancestors);
//  2. drop switched-off survivors — between groups that are not ancestor
//     and descendant they have no effect;
//  3. the remaining entry that Beats every other wins; a tie on priority
//     between different values is a conflict.
func (t Tree) Decide(cands []Candidate) Decision {
	d := Decision{Winner: -1}
	order := make([]int, len(cands))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return Beats(cands[order[i]], cands[order[j]]) })

	overridden := make([]bool, len(cands))
	for _, i := range order {
		for _, j := range order {
			if i != j && t.IsAncestor(cands[i].Group, cands[j].Group) {
				overridden[i] = true
				break
			}
		}
	}
	var enabled []int
	for _, i := range order {
		switch {
		case overridden[i]:
			d.Overridden = append(d.Overridden, i)
		case cands[i].Off:
			if t.blocksAny(cands, i, overridden) {
				d.SwitchedOff = append(d.SwitchedOff, i)
			}
		default:
			enabled = append(enabled, i)
		}
	}
	if len(enabled) == 0 {
		return d
	}
	d.Winner = enabled[0]
	top := cands[d.Winner]
	tied, differ := []int{d.Winner}, false
	for _, i := range enabled[1:] {
		if cands[i].Priority != top.Priority {
			break
		}
		tied = append(tied, i)
		differ = differ || cands[i].Value != top.Value
	}
	if differ {
		d.Conflict = tied
	}
	return d
}

// blocksAny reports whether the entry at i overrode some candidate.
func (t Tree) blocksAny(cands []Candidate, i int, overridden []bool) bool {
	for j := range cands {
		if overridden[j] && t.IsAncestor(cands[j].Group, cands[i].Group) {
			return true
		}
	}
	return false
}

// DropAncestors is step 1 alone over plain group ids: keep holds the ids
// that have no descendant among ids, dropped the rest, each in ids' order.
// Personal notification preferences rank the survivors their own way.
func (t Tree) DropAncestors(ids []uuid.UUID) (keep, dropped []uuid.UUID) {
	for _, a := range ids {
		over := false
		for _, d := range ids {
			if a != d && t.IsAncestor(a, d) {
				over = true
				break
			}
		}
		if over {
			dropped = append(dropped, a)
		} else {
			keep = append(keep, a)
		}
	}
	return keep, dropped
}
