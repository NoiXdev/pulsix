package statuspages

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

// fakeStates is the state function's world: hosts with a kind and a
// roll-up state, check tuples, group members and the hosts under
// maintenance.
type fakeStates struct {
	hosts    map[uuid.UUID]HostState
	tuples   []CheckTuple
	groups   map[uuid.UUID][]uuid.UUID
	covered  map[uuid.UUID]bool
	asked    [][]uuid.UUID // hosts each maintenance call named
	groupErr error
}

func (f *fakeStates) HostStates(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]HostState, error) {
	out := map[uuid.UUID]HostState{}
	for _, id := range ids {
		if h, ok := f.hosts[id]; ok {
			out[id] = h
		}
	}
	return out, nil
}

func (f *fakeStates) CheckStates(_ context.Context, _ uuid.UUID, ids []uuid.UUID, keys []string) ([]CheckTuple, error) {
	var out []CheckTuple
	for _, t := range f.tuples {
		if slices.Contains(ids, t.HostID) && slices.Contains(keys, t.CheckKey) {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *fakeStates) GroupMembers(_ context.Context, _, groupID uuid.UUID) ([]uuid.UUID, error) {
	if f.groupErr != nil {
		return nil, f.groupErr
	}
	m, ok := f.groups[groupID]
	if !ok {
		return nil, ErrNotFound
	}
	return m, nil
}

func (f *fakeStates) HostsUnderMaintenance(_ context.Context, _ uuid.UUID, ids []uuid.UUID, _ time.Time) (map[uuid.UUID]bool, error) {
	f.asked = append(f.asked, slices.Clone(ids))
	out := map[uuid.UUID]bool{}
	for _, id := range ids {
		if f.covered[id] {
			out[id] = true
		}
	}
	return out, nil
}

func newFake() *fakeStates {
	return &fakeStates{hosts: map[uuid.UUID]HostState{}, groups: map[uuid.UUID][]uuid.UUID{}, covered: map[uuid.UUID]bool{}}
}

func (f *fakeStates) server(state string) uuid.UUID {
	id := uuid.New()
	f.hosts[id] = HostState{Server: true, State: state}
	return id
}

func (f *fakeStates) eval(t *testing.T, cs ...Component) map[uuid.UUID]State {
	t.Helper()
	got, err := NewEvaluator(f, f, f).States(context.Background(), uuid.New(), cs, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func comp(t Target) Component { return Component{ID: uuid.New(), Target: t} }

func TestStatesHost(t *testing.T) {
	f := newFake()
	for raw, want := range map[string]State{"ok": StateOperational, "warn": StateDegraded, "crit": StateOutage, "unknown": StateNoData, "": StateNoData} {
		c := comp(Target{Kind: TargetHost, HostID: f.server(raw)})
		if got := f.eval(t, c)[c.ID]; got != want {
			t.Errorf("host state %q shows %q, want %q", raw, got, want)
		}
	}
	missing := comp(Target{Kind: TargetHost, HostID: uuid.New()})
	if got := f.eval(t, missing)[missing.ID]; got != StateNoData {
		t.Errorf("unknown host shows %q", got)
	}
	// A host that became a client after it was added is no longer counted
	// (plan R8).
	client := uuid.New()
	f.hosts[client] = HostState{Server: false, State: "crit"}
	c := comp(Target{Kind: TargetHost, HostID: client})
	if got := f.eval(t, c)[c.ID]; got != StateNoData {
		t.Errorf("client host shows %q, want no_data", got)
	}
}

func TestStatesCheck(t *testing.T) {
	f := newFake()
	h := f.server("crit")
	f.tuples = []CheckTuple{
		{HostID: h, CheckKey: "disk", Item: "/", State: "ok"},
		{HostID: h, CheckKey: "disk", Item: "/var", State: "warn"},
		{HostID: h, CheckKey: "cpu", State: "crit"},
		{HostID: h, CheckKey: "http", Item: "a", State: "unknown"},
		{HostID: h, CheckKey: "http", Item: "b", State: "ok"},
	}
	cases := map[string]struct {
		target Target
		want   State
	}{
		"worst over items":     {Target{Kind: TargetCheck, HostID: h, CheckKey: "disk"}, StateDegraded},
		"one item":             {Target{Kind: TargetCheck, HostID: h, CheckKey: "disk", Item: "/"}, StateOperational},
		"other key":            {Target{Kind: TargetCheck, HostID: h, CheckKey: "cpu"}, StateOutage},
		"unknown beats ok":     {Target{Kind: TargetCheck, HostID: h, CheckKey: "http"}, StateNoData},
		"no tuple":             {Target{Kind: TargetCheck, HostID: h, CheckKey: "ping"}, StateNoData},
		"no tuple for an item": {Target{Kind: TargetCheck, HostID: h, CheckKey: "disk", Item: "/srv"}, StateNoData},
	}
	for name, c := range cases {
		cp := comp(c.target)
		if got := f.eval(t, cp)[cp.ID]; got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestStatesGroupCountsOnlyServers(t *testing.T) {
	f := newFake()
	ok := f.server("ok")
	client := uuid.New()
	f.hosts[client] = HostState{Server: false, State: "crit"}
	g := uuid.New()
	f.groups[g] = []uuid.UUID{ok, client}
	c := comp(Target{Kind: TargetGroup, GroupID: g})
	if got := f.eval(t, c)[c.ID]; got != StateOperational {
		t.Fatalf("group with a crit client shows %q, want operational", got)
	}
	onlyClients := uuid.New()
	f.groups[onlyClients] = []uuid.UUID{client}
	c = comp(Target{Kind: TargetGroup, GroupID: onlyClients})
	if got := f.eval(t, c)[c.ID]; got != StateNoData {
		t.Fatalf("group of clients shows %q, want no_data", got)
	}
}

func TestStatesGroupSkipsNoData(t *testing.T) {
	f := newFake()
	g := uuid.New()
	f.groups[g] = []uuid.UUID{f.server("ok"), f.server("unknown"), f.server("")}
	c := comp(Target{Kind: TargetGroup, GroupID: g})
	if got := f.eval(t, c)[c.ID]; got != StateOperational {
		t.Fatalf("group shows %q, want operational", got)
	}
	f.groups[g] = append(f.groups[g], f.server("warn"))
	if got := f.eval(t, c)[c.ID]; got != StateDegraded {
		t.Fatalf("group shows %q, want degraded", got)
	}
	f.groups[g] = append(f.groups[g], f.server("crit"))
	if got := f.eval(t, c)[c.ID]; got != StateOutage {
		t.Fatalf("group shows %q, want outage", got)
	}
	nothing := uuid.New()
	f.groups[nothing] = []uuid.UUID{f.server("unknown")}
	c = comp(Target{Kind: TargetGroup, GroupID: nothing})
	if got := f.eval(t, c)[c.ID]; got != StateNoData {
		t.Fatalf("group without data shows %q", got)
	}
	empty := uuid.New()
	f.groups[empty] = nil
	c = comp(Target{Kind: TargetGroup, GroupID: empty})
	if got := f.eval(t, c)[c.ID]; got != StateNoData {
		t.Fatalf("empty group shows %q", got)
	}
	// A group deleted between the read and the expansion has no data.
	gone := comp(Target{Kind: TargetGroup, GroupID: uuid.New()})
	if got := f.eval(t, gone)[gone.ID]; got != StateNoData {
		t.Fatalf("vanished group shows %q", got)
	}
}

func TestStatesMaintenance(t *testing.T) {
	f := newFake()
	h := f.server("crit")
	f.covered[h] = true
	f.tuples = []CheckTuple{{HostID: h, CheckKey: "disk", State: "crit"}}
	host := comp(Target{Kind: TargetHost, HostID: h})
	check := comp(Target{Kind: TargetCheck, HostID: h, CheckKey: "disk"})
	nodata := comp(Target{Kind: TargetCheck, HostID: h, CheckKey: "none"})
	got := f.eval(t, host, check, nodata)
	for _, c := range []Component{host, check, nodata} {
		if got[c.ID] != StateMaintenance {
			t.Errorf("%s component under maintenance shows %q", c.Target.Kind, got[c.ID])
		}
	}
	// Clients are never asked about: they are not counted at all.
	client := uuid.New()
	f.hosts[client] = HostState{State: "ok"}
	f.asked = nil
	f.eval(t, comp(Target{Kind: TargetHost, HostID: client}))
	for _, call := range f.asked {
		if slices.Contains(call, client) {
			t.Fatalf("maintenance asked about a client: %v", call)
		}
	}
}

func TestStatesGroupPartlyUnderMaintenance(t *testing.T) {
	f := newFake()
	crit, ok := f.server("crit"), f.server("ok")
	g := uuid.New()
	f.groups[g] = []uuid.UUID{crit, ok}
	c := comp(Target{Kind: TargetGroup, GroupID: g})
	f.covered[crit] = true
	if got := f.eval(t, c)[c.ID]; got != StateOperational {
		t.Fatalf("group with its crit member under maintenance shows %q, want operational", got)
	}
	f.covered[ok] = true
	if got := f.eval(t, c)[c.ID]; got != StateMaintenance {
		t.Fatalf("group fully under maintenance shows %q", got)
	}
}

func TestStatesGroupError(t *testing.T) {
	f := newFake()
	f.groupErr = errors.New("resolver down")
	c := comp(Target{Kind: TargetGroup, GroupID: uuid.New()})
	if _, err := NewEvaluator(f, f, f).States(context.Background(), uuid.New(), []Component{c}, time.Now()); err == nil {
		t.Fatal("a resolver failure must fail the call, not read as an empty group")
	}
}

func TestOverall(t *testing.T) {
	for name, c := range map[string]struct {
		in   []State
		want State
	}{
		"nothing":                  {nil, StateNoData},
		"only no data":             {[]State{StateNoData, StateNoData}, StateNoData},
		"no data does not darken":  {[]State{StateOperational, StateNoData}, StateOperational},
		"maintenance over ok":      {[]State{StateOperational, StateMaintenance}, StateMaintenance},
		"degraded over maint":      {[]State{StateDegraded, StateMaintenance}, StateDegraded},
		"outage wins":              {[]State{StateDegraded, StateOutage, StateMaintenance, StateNoData}, StateOutage},
		"only maintenance":         {[]State{StateMaintenance}, StateMaintenance},
		"all operational":          {[]State{StateOperational, StateOperational}, StateOperational},
		"degraded with no data ok": {[]State{StateNoData, StateDegraded}, StateDegraded},
	} {
		if got := Overall(c.in); got != c.want {
			t.Errorf("%s: Overall(%v) = %q, want %q", name, c.in, got, c.want)
		}
	}
}
