// Package grouptreetest is the one table of precedence cases for nested
// monitoring groups (backlog 4.1b, plan R1): grouptree's own Decide, the
// check definition resolver (internal/checks) and the rule resolver
// (internal/rules) all run it, so the three cannot drift apart. It holds
// data only.
package grouptreetest

import (
	"time"

	"github.com/google/uuid"
)

// Group is one group of a case. Parent names another group of the case;
// Age orders creation (a smaller age is older).
type Group struct {
	Name, Parent string
	Priority     int
	Age          int
}

// Entry is one group's value for the contested key or tuple. Off is a
// switched-off entry: a disabled rule, or a disabled check definition.
// Vantage marks a rule that names a vantage point (rules only).
type Entry struct {
	Group   string
	Value   string
	Off     bool
	Vantage bool
}

// Outcome names groups: the winner ("" for none), the conflict (winner
// first), the overridden ancestors and the switched-off entries that
// blocked them, each in rank order (priority, then age).
type Outcome struct {
	Winner      string
	Conflict    []string
	Overridden  []string
	SwitchedOff []string
}

// Case is one precedence case. WantChecks is set where check definitions
// differ from rules (plan R10: a disabled definition competes as a value,
// so it wins where a disabled rule would only block). Org is the value of
// an organization-level entry for the same key or tuple ("" for none); an
// outcome whose Winner is OrgWinner says that entry decides.
type Case struct {
	Name       string
	Groups     []Group
	Org        string
	Entries    []Entry
	Want       Outcome
	WantChecks *Outcome
}

// OrgWinner is the Winner of an outcome the organization-level entry
// decides.
const OrgWinner = "(org)"

// GroupLayer is the outcome of the group layer alone, what
// grouptree.Decide answers: an organization winner is no group winner.
func (o Outcome) GroupLayer() Outcome {
	if o.Winner == OrgWinner {
		o.Winner = ""
	}
	return o
}

// HasVantage reports whether the case names a vantage point, which only
// rules know about.
func (c Case) HasVantage() bool {
	for _, e := range c.Entries {
		if e.Vantage {
			return true
		}
	}
	return false
}

// For checks is the outcome check definitions expect.
func (c Case) ForChecks() Outcome {
	if c.WantChecks != nil {
		return *c.WantChecks
	}
	return c.Want
}

// IDs gives every group of the case a stable id and creation time.
func (c Case) IDs() (map[string]uuid.UUID, map[string]time.Time) {
	ids := make(map[string]uuid.UUID, len(c.Groups))
	created := make(map[string]time.Time, len(c.Groups))
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, g := range c.Groups {
		ids[g.Name] = uuid.NewSHA1(uuid.NameSpaceOID, []byte(c.Name+"/"+g.Name+string(rune('0'+i))))
		created[g.Name] = base.Add(time.Duration(g.Age) * time.Minute)
	}
	return ids, created
}

// Cases is the shared table.
var Cases = []Case{
	{
		Name:    "single group",
		Groups:  []Group{{Name: "A"}},
		Entries: []Entry{{Group: "A", Value: "80"}},
		Want:    Outcome{Winner: "A"},
	},
	{
		Name:    "flat: higher priority wins",
		Groups:  []Group{{Name: "A", Priority: 5}, {Name: "B", Priority: 1}},
		Entries: []Entry{{Group: "A", Value: "80"}, {Group: "B", Value: "90"}},
		Want:    Outcome{Winner: "A"},
	},
	{
		Name:    "descendant beats a higher-priority ancestor",
		Groups:  []Group{{Name: "Linux", Priority: 10}, {Name: "Build", Parent: "Linux", Age: 1}},
		Entries: []Entry{{Group: "Linux", Value: "80"}, {Group: "Build", Value: "95"}},
		Want:    Outcome{Winner: "Build", Overridden: []string{"Linux"}},
	},
	{
		// The spec's non-transitive example: a pairwise beats would say
		// B > A (descendant), A > C (priority), C > B (priority).
		Name:    "non-transitive example resolves to C",
		Groups:  []Group{{Name: "A", Priority: 10}, {Name: "B", Parent: "A", Age: 1}, {Name: "C", Priority: 5, Age: 2}},
		Entries: []Entry{{Group: "A", Value: "1"}, {Group: "B", Value: "2"}, {Group: "C", Value: "3"}},
		Want:    Outcome{Winner: "C", Overridden: []string{"A"}},
	},
	{
		Name:    "grandchild beats child and parent",
		Groups:  []Group{{Name: "A"}, {Name: "B", Parent: "A", Age: 1}, {Name: "C", Parent: "B", Age: 2}},
		Entries: []Entry{{Group: "A", Value: "1"}, {Group: "B", Value: "2"}, {Group: "C", Value: "3"}},
		Want:    Outcome{Winner: "C", Overridden: []string{"A", "B"}},
	},
	{
		Name:    "equal priority with different values is a conflict",
		Groups:  []Group{{Name: "A"}, {Name: "B", Age: 1}},
		Entries: []Entry{{Group: "B", Value: "90"}, {Group: "A", Value: "80"}},
		Want:    Outcome{Winner: "A", Conflict: []string{"A", "B"}},
	},
	{
		Name:    "equal priority with equal values is no conflict",
		Groups:  []Group{{Name: "A"}, {Name: "B", Age: 1}},
		Entries: []Entry{{Group: "B", Value: "80"}, {Group: "A", Value: "80"}},
		Want:    Outcome{Winner: "A"},
	},
	{
		Name:    "siblings tie under a shared parent",
		Groups:  []Group{{Name: "P"}, {Name: "X", Parent: "P", Priority: 5, Age: 1}, {Name: "Y", Parent: "P", Priority: 5, Age: 2}},
		Entries: []Entry{{Group: "P", Value: "1"}, {Group: "Y", Value: "3"}, {Group: "X", Value: "2"}},
		Want:    Outcome{Winner: "X", Conflict: []string{"X", "Y"}, Overridden: []string{"P"}},
	},
	{
		Name:       "disabled descendant blocks its ancestor",
		Groups:     []Group{{Name: "Linux"}, {Name: "Build", Parent: "Linux", Age: 1}},
		Entries:    []Entry{{Group: "Linux", Value: "80"}, {Group: "Build", Value: "80", Off: true}},
		Want:       Outcome{Overridden: []string{"Linux"}, SwitchedOff: []string{"Build"}},
		WantChecks: &Outcome{Winner: "Build", Overridden: []string{"Linux"}},
	},
	{
		// The owner's example (pre-review ruling 1): "Linux servers / Build"
		// has no CPU warning at all, the organization's rule included.
		Name:       "disabled child blocks its parent and the organization",
		Groups:     []Group{{Name: "Linux"}, {Name: "Build", Parent: "Linux", Age: 1}},
		Org:        "90",
		Entries:    []Entry{{Group: "Linux", Value: "80"}, {Group: "Build", Value: "80", Off: true}},
		Want:       Outcome{Overridden: []string{"Linux"}, SwitchedOff: []string{"Build"}},
		WantChecks: &Outcome{Winner: "Build", Overridden: []string{"Linux"}},
	},
	{
		Name:       "disabled child blocks the organization even when its parent has no entry",
		Groups:     []Group{{Name: "Linux"}, {Name: "Build", Parent: "Linux", Age: 1}},
		Org:        "90",
		Entries:    []Entry{{Group: "Build", Value: "80", Off: true}},
		Want:       Outcome{SwitchedOff: []string{"Build"}},
		WantChecks: &Outcome{Winner: "Build"},
	},
	{
		// Flat installations are unchanged: a disabled top-level group
		// entry lets the organization's rule decide.
		Name:       "disabled top-level group leaves the organization deciding",
		Groups:     []Group{{Name: "A"}},
		Org:        "90",
		Entries:    []Entry{{Group: "A", Value: "80", Off: true}},
		Want:       Outcome{Winner: OrgWinner},
		WantChecks: &Outcome{Winner: "A"},
	},
	{
		Name:       "disabled entry in an unrelated group has no effect",
		Groups:     []Group{{Name: "A", Priority: 10}, {Name: "C"}},
		Entries:    []Entry{{Group: "A", Value: "80", Off: true}, {Group: "C", Value: "90"}},
		Want:       Outcome{Winner: "C"},
		WantChecks: &Outcome{Winner: "A"},
	},
	{
		Name:       "disabled descendant blocks, an unrelated branch still wins",
		Groups:     []Group{{Name: "A"}, {Name: "B", Parent: "A", Age: 1}, {Name: "C", Priority: -1, Age: 2}},
		Entries:    []Entry{{Group: "A", Value: "80"}, {Group: "B", Value: "80", Off: true}, {Group: "C", Value: "90"}},
		Want:       Outcome{Winner: "C", Overridden: []string{"A"}, SwitchedOff: []string{"B"}},
		WantChecks: &Outcome{Winner: "B", Overridden: []string{"A"}},
	},
	{
		Name:    "a rule naming a vantage beats one for every vantage, whatever the priority",
		Groups:  []Group{{Name: "A", Priority: 10}, {Name: "B"}},
		Entries: []Entry{{Group: "A", Value: "1"}, {Group: "B", Value: "2", Vantage: true}},
		Want:    Outcome{Winner: "B"},
	},
	{
		// Fix round 1, I-1: a disabled child rule for one vantage means "no
		// rule for that vantage here" — it blocks the ancestor's rule for
		// every vantage and the organization's, not only rules of its own
		// specificity.
		Name:    "a disabled child rule for one vantage blocks the ancestor's rule for every vantage",
		Groups:  []Group{{Name: "A"}, {Name: "B", Parent: "A", Age: 1}},
		Org:     "90",
		Entries: []Entry{{Group: "A", Value: "80"}, {Group: "B", Value: "80", Off: true, Vantage: true}},
		Want:    Outcome{Overridden: []string{"A"}, SwitchedOff: []string{"B"}},
	},
	{
		Name:    "vantage specificity comes before descent",
		Groups:  []Group{{Name: "A"}, {Name: "B", Parent: "A", Age: 1}},
		Entries: []Entry{{Group: "A", Value: "1", Vantage: true}, {Group: "B", Value: "2"}},
		Want:    Outcome{Winner: "A"},
	},
}
