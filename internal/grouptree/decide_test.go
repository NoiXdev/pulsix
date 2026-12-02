package grouptree_test

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/grouptree"
	"github.com/noixdev/pulsix/internal/grouptree/grouptreetest"
)

// buildCase turns a shared case into a tree and its candidates, the way a
// check definition resolver would (Off as a plain value).
func buildCase(c grouptreetest.Case, offIsValue bool) (grouptree.Tree, []grouptree.Candidate, map[uuid.UUID]string) {
	ids, created := c.IDs()
	names := map[uuid.UUID]string{}
	nodes := make([]grouptree.Node, 0, len(c.Groups))
	prio := map[string]int{}
	for _, g := range c.Groups {
		n := grouptree.Node{ID: ids[g.Name]}
		if g.Parent != "" {
			n.ParentID = ids[g.Parent]
		}
		nodes = append(nodes, n)
		names[ids[g.Name]] = g.Name
		prio[g.Name] = g.Priority
	}
	cands := make([]grouptree.Candidate, 0, len(c.Entries))
	for _, e := range c.Entries {
		cand := grouptree.Candidate{Group: ids[e.Group], Priority: prio[e.Group], CreatedAt: created[e.Group], Value: e.Value, Off: e.Off}
		if offIsValue {
			cand.Off = false
			if e.Off {
				cand.Value = "off:" + e.Value
			}
		}
		cands = append(cands, cand)
	}
	return grouptree.New(nodes), cands, names
}

func outcomeOf(d grouptree.Decision, cands []grouptree.Candidate, names map[uuid.UUID]string) grouptreetest.Outcome {
	name := func(idx []int) []string {
		var out []string
		for _, i := range idx {
			out = append(out, names[cands[i].Group])
		}
		return out
	}
	o := grouptreetest.Outcome{Conflict: name(d.Conflict), Overridden: name(d.Overridden), SwitchedOff: name(d.SwitchedOff)}
	if d.Winner >= 0 {
		o.Winner = names[cands[d.Winner].Group]
	}
	return o
}

func sameOutcome(a, b grouptreetest.Outcome) bool {
	return a.Winner == b.Winner && slices.Equal(a.Conflict, b.Conflict) &&
		slices.Equal(a.Overridden, b.Overridden) && slices.Equal(a.SwitchedOff, b.SwitchedOff)
}

// TestDecideSharedCases runs the shared table (plan R1) with Off as a
// switch (rules) and as a value (check definitions). Vantage cases are the
// rule resolver's alone.
func TestDecideSharedCases(t *testing.T) {
	for _, c := range grouptreetest.Cases {
		if c.HasVantage() {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			tree, cands, names := buildCase(c, false)
			if got := outcomeOf(tree.Decide(cands), cands, names); !sameOutcome(got, c.Want.GroupLayer()) {
				t.Errorf("rules: got %+v, want %+v", got, c.Want.GroupLayer())
			}
			tree, cands, names = buildCase(c, true)
			if got := outcomeOf(tree.Decide(cands), cands, names); !sameOutcome(got, c.ForChecks().GroupLayer()) {
				t.Errorf("checks: got %+v, want %+v", got, c.ForChecks().GroupLayer())
			}
		})
	}
}

// TestDecideOrderIndependent: the outcome never depends on the order the
// candidates come in.
func TestDecideOrderIndependent(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, c := range grouptreetest.Cases {
		if c.HasVantage() {
			continue
		}
		tree, cands, names := buildCase(c, false)
		want := outcomeOf(tree.Decide(cands), cands, names)
		for range 100 {
			shuffled := slices.Clone(cands)
			r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			if got := outcomeOf(tree.Decide(shuffled), shuffled, names); !sameOutcome(got, want) {
				t.Fatalf("%s: shuffled got %+v, want %+v", c.Name, got, want)
			}
		}
	}
}

// TestDecideEmpty: no candidate, no winner.
func TestDecideEmpty(t *testing.T) {
	if d := grouptree.New(nil).Decide(nil); d.Winner != -1 {
		t.Fatalf("winner = %d, want -1", d.Winner)
	}
}

// TestDropAncestors keeps only the deepest of each line.
func TestDropAncestors(t *testing.T) {
	a, b, c, x := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	tree := grouptree.New([]grouptree.Node{{ID: a}, {ID: b, ParentID: a}, {ID: c, ParentID: b}, {ID: x}})
	keep, dropped := tree.DropAncestors([]uuid.UUID{a, c, x})
	if !slices.Equal(keep, []uuid.UUID{c, x}) || !slices.Equal(dropped, []uuid.UUID{a}) {
		t.Fatalf("keep %v dropped %v", keep, dropped)
	}
}
