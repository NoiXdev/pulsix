package statuspages

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRollupStepCapsAndCounts(t *testing.T) {
	id := uuid.New()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		from time.Time
		st   State
		want DaySeconds
	}{
		"a minute":                 {now.Add(-time.Minute), StateOperational, DaySeconds{OK: 60}},
		"capped at 120 s":          {now.Add(-time.Hour), StateOutage, DaySeconds{Crit: 120}},
		"fraction of the start":    {now.Add(-59*time.Second - 300*time.Millisecond), StateDegraded, DaySeconds{Warn: 60}},
		"maintenance":              {now.Add(-30 * time.Second), StateMaintenance, DaySeconds{Maintenance: 30}},
		"no data":                  {now.Add(-30 * time.Second), StateNoData, DaySeconds{NoData: 30}},
		"unknown state is no data": {now.Add(-30 * time.Second), State("bogus"), DaySeconds{NoData: 30}},
	} {
		got := step(id, c.st, c.from, now, time.UTC)
		if len(got) != 1 || got[0].Seconds != c.want || !got[0].LastAt.Equal(now) || dayKey(got[0].Day) != "2026-12-01" {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	// The step remembers where it was measured from, before the cap.
	if got := step(id, StateOutage, now.Add(-time.Hour), now, time.UTC); !got[0].PrevAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("prev = %v", got[0].PrevAt)
	}
	if got := step(id, StateOperational, now, now, time.UTC); got != nil {
		t.Fatalf("nothing elapsed = %+v", got)
	}
	if got := step(id, StateOperational, now.Add(time.Minute), now, time.UTC); got != nil {
		t.Fatalf("a last instant ahead of the clock = %+v", got)
	}
}

// TestRollupStepSplitsAtLocalMidnight: a step across midnight in the
// page's time zone goes to both days.
func TestRollupStepSplitsAtLocalMidnight(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 2, 0, 0, 40, 0, berlin)
	got := step(uuid.New(), StateOperational, now.Add(-100*time.Second), now, berlin)
	if len(got) != 2 {
		t.Fatalf("steps = %+v", got)
	}
	if dayKey(got[0].Day) != "2026-12-01" || got[0].Seconds.OK != 60 || dayKey(got[1].Day) != "2026-12-02" || got[1].Seconds.OK != 40 {
		t.Fatalf("split = %+v", got)
	}
	if got[0].Day.Location() != berlin || got[0].Day.Hour() != 0 {
		t.Fatalf("day not at local midnight: %v", got[0].Day)
	}
}

// fakeRollupStore keeps the history in memory, keyed like the table.
type fakeRollupStore struct {
	comps  []RollupComponent
	days   map[uuid.UUID]map[string]DaySeconds
	last   map[uuid.UUID]time.Time
	failOn uuid.UUID
	pruned []time.Time
}

func (f *fakeRollupStore) Now(context.Context) (time.Time, error) { return time.Now(), nil }

func (f *fakeRollupStore) RollupComponents(context.Context) ([]RollupComponent, error) {
	return f.comps, nil
}

func (f *fakeRollupStore) LastRolledUp(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	out := map[uuid.UUID]time.Time{}
	for _, id := range ids {
		if l, ok := f.last[id]; ok {
			out[id] = l
		}
	}
	return out, nil
}

func (f *fakeRollupStore) AddSeconds(_ context.Context, orgID uuid.UUID, adds []DayAdd) error {
	if orgID == f.failOn {
		return errors.New("boom")
	}
	seen := map[string]bool{}
	for _, a := range adds {
		k := a.ComponentID.String() + dayKey(a.Day)
		if seen[k] {
			return errors.New("a (component, day) twice in one statement")
		}
		seen[k] = true
		if f.days[a.ComponentID] == nil {
			f.days[a.ComponentID] = map[string]DaySeconds{}
		}
		d := f.days[a.ComponentID][dayKey(a.Day)]
		d.OK += a.Seconds.OK
		d.Warn += a.Seconds.Warn
		d.Crit += a.Seconds.Crit
		d.NoData += a.Seconds.NoData
		d.Maintenance += a.Seconds.Maintenance
		f.days[a.ComponentID][dayKey(a.Day)] = d
		if a.LastAt.After(f.last[a.ComponentID]) {
			f.last[a.ComponentID] = a.LastAt
		}
	}
	return nil
}

func (f *fakeRollupStore) PruneDays(_ context.Context, before time.Time) (int64, error) {
	f.pruned = append(f.pruned, before)
	return 0, nil
}

type fakeLocker struct{ held bool }

func (l *fakeLocker) TryLock(context.Context) (bool, error) { return !l.held, nil }
func (l *fakeLocker) Unlock(context.Context)                {}

// TestRollupUsesTheEvaluator: the bucket a round fills is the state the
// public page's Evaluator gives at that instant, so badge and history
// agree; the first step of a new component counts from its creation.
func TestRollupUsesTheEvaluator(t *testing.T) {
	f := newFake()
	host := uuid.New()
	f.hosts[host] = HostState{Server: true, State: "ok"}
	org := uuid.New()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c := Component{ID: uuid.New(), OrgID: org, CreatedAt: start.Add(-30 * time.Second), Target: Target{Kind: TargetHost, HostID: host}}
	store := &fakeRollupStore{comps: []RollupComponent{{Component: c, Timezone: "UTC"}}, days: map[uuid.UUID]map[string]DaySeconds{}, last: map[uuid.UUID]time.Time{}}
	now := start
	r := NewRollup(store, NewEvaluator(f, f, f), nil, func() time.Time { return now }, nil)
	round := func() {
		t.Helper()
		res, err := r.Round(context.Background())
		if err != nil || !res.Locked || res.Errors != 0 {
			t.Fatalf("round = %+v, %v", res, err)
		}
	}
	round() // 30 s since creation, ok
	now = now.Add(time.Minute)
	f.hosts[host] = HostState{Server: true, State: "crit"}
	round() // 60 s outage
	now = now.Add(time.Minute)
	f.covered[host] = true
	round() // 60 s maintenance, though crit
	now = now.Add(10 * time.Minute)
	f.covered[host] = false
	f.hosts[host] = HostState{Server: true, State: "warn"}
	round() // a stopped manager: 120 s, not 600
	got := store.days[c.ID]["2026-12-01"]
	if want := (DaySeconds{OK: 30, Crit: 60, Maintenance: 60, Warn: 120}); got != want {
		t.Fatalf("day = %+v, want %+v", got, want)
	}
	if len(store.pruned) != 1 {
		t.Fatalf("pruned %d times in 13 minutes, want once", len(store.pruned))
	}
	if want := "2026-09-01"; dayKey(store.pruned[0]) != want {
		t.Fatalf("pruned before %s, want %s", dayKey(store.pruned[0]), want)
	}
}

// TestRollupSkipsWithoutTheLock: another manager holds the round.
func TestRollupSkipsWithoutTheLock(t *testing.T) {
	store := &fakeRollupStore{days: map[uuid.UUID]map[string]DaySeconds{}, last: map[uuid.UUID]time.Time{}}
	r := NewRollup(store, NewEvaluator(newFake(), newFake(), newFake()), &fakeLocker{held: true}, nil, nil)
	res, err := r.Round(context.Background())
	if err != nil || res.Locked || len(store.pruned) != 0 {
		t.Fatalf("round = %+v, %v, pruned %v", res, err, store.pruned)
	}
}

// TestRollupGoesOnPastAFailedOrganization: one organization's failure is
// counted; the next is still rolled up.
func TestRollupGoesOnPastAFailedOrganization(t *testing.T) {
	f := newFake()
	host := uuid.New()
	f.hosts[host] = HostState{Server: true, State: "ok"}
	bad, good := uuid.New(), uuid.New()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	mk := func(org uuid.UUID) RollupComponent {
		return RollupComponent{Component: Component{ID: uuid.New(), OrgID: org, CreatedAt: now.Add(-time.Minute), Target: Target{Kind: TargetHost, HostID: host}}, Timezone: "Mars/Olympus"}
	}
	store := &fakeRollupStore{comps: []RollupComponent{mk(bad), mk(good)}, days: map[uuid.UUID]map[string]DaySeconds{}, last: map[uuid.UUID]time.Time{}, failOn: bad}
	r := NewRollup(store, NewEvaluator(f, f, f), nil, func() time.Time { return now }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	res, err := r.Round(context.Background())
	if err != nil || res.Errors != 1 || res.Components != 1 {
		t.Fatalf("round = %+v, %v", res, err)
	}
	// A time zone that does not load counts in UTC.
	if got := store.days[store.comps[1].ID]["2026-12-01"]; got.OK != 60 {
		t.Fatalf("good organization's day = %+v", got)
	}
}

// clockStore is fakeRollupStore with a database clock.
type clockStore struct {
	*fakeRollupStore
	db time.Time
}

func (c *clockStore) Now(context.Context) (time.Time, error) { return c.db, nil }

// TestRollupUsesTheDatabaseClock (fix round 1, finding 7): without an
// injected clock a round reads the time from the database once, so
// managers whose clocks disagree measure steps on one clock.
func TestRollupUsesTheDatabaseClock(t *testing.T) {
	f := newFake()
	host := uuid.New()
	f.hosts[host] = HostState{Server: true, State: "ok"}
	dbNow := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	c := Component{ID: uuid.New(), OrgID: uuid.New(), CreatedAt: dbNow.Add(-90 * time.Second), Target: Target{Kind: TargetHost, HostID: host}}
	store := &clockStore{fakeRollupStore: &fakeRollupStore{comps: []RollupComponent{{Component: c, Timezone: "UTC"}},
		days: map[uuid.UUID]map[string]DaySeconds{}, last: map[uuid.UUID]time.Time{}}, db: dbNow}
	r := NewRollup(store, NewEvaluator(f, f, f), nil, nil, nil)
	if _, err := r.Round(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := store.days[c.ID]["2026-12-01"]; got.OK != 90 || !store.last[c.ID].Equal(dbNow) {
		t.Fatalf("day %+v, last %v; want 90 s up to the database's noon", got, store.last[c.ID])
	}
}
