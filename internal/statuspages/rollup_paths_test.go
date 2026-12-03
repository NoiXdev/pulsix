package statuspages

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// scriptedRollupStore is the in-memory roll-up store with a database clock
// of its own and one method failing (errDown) or panicking.
type scriptedRollupStore struct {
	*fakeRollupStore
	dbNow   time.Time
	fail    string
	panicOn string
	rounds  int
}

func newScriptedRollupStore(comps ...RollupComponent) *scriptedRollupStore {
	return &scriptedRollupStore{fakeRollupStore: &fakeRollupStore{comps: comps, days: map[uuid.UUID]map[string]DaySeconds{}, last: map[uuid.UUID]time.Time{}}}
}

func (s *scriptedRollupStore) check(name string) error {
	if name == s.panicOn {
		panic("store exploded")
	}
	if name == s.fail {
		return errDown
	}
	return nil
}

func (s *scriptedRollupStore) Now(context.Context) (time.Time, error) {
	if err := s.check("Now"); err != nil {
		return time.Time{}, err
	}
	return s.dbNow, nil
}

func (s *scriptedRollupStore) RollupComponents(ctx context.Context) ([]RollupComponent, error) {
	s.rounds++
	if err := s.check("RollupComponents"); err != nil {
		return nil, err
	}
	return s.fakeRollupStore.RollupComponents(ctx)
}

func (s *scriptedRollupStore) LastRolledUp(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	if err := s.check("LastRolledUp"); err != nil {
		return nil, err
	}
	return s.fakeRollupStore.LastRolledUp(ctx, orgID, ids)
}

func (s *scriptedRollupStore) PruneDays(ctx context.Context, before time.Time) (int64, error) {
	if err := s.check("PruneDays"); err != nil {
		return 0, err
	}
	return s.fakeRollupStore.PruneDays(ctx, before)
}

var rollNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func hostComponent(org, host uuid.UUID) RollupComponent {
	return RollupComponent{Component: Component{ID: uuid.New(), OrgID: org, CreatedAt: rollNow.Add(-time.Minute), Target: Target{Kind: TargetHost, HostID: host}}, Timezone: "UTC"}
}

// TestRollupMeasuresOnTheDatabaseClock: without an injected clock a round
// counts up to the database's now, truncated to the second, and prunes
// from it.
func TestRollupMeasuresOnTheDatabaseClock(t *testing.T) {
	f := newFake()
	host := f.server("ok")
	store := newScriptedRollupStore(hostComponent(uuid.New(), host))
	store.dbNow = rollNow.Add(700 * time.Millisecond)
	r := NewRollup(store, NewEvaluator(f, f, f), nil, nil, nil)
	res, err := r.Round(context.Background())
	if err != nil || res.Components != 1 {
		t.Fatalf("round = %+v, %v", res, err)
	}
	c := store.comps[0]
	if got := store.days[c.ID]["2026-12-01"]; got.OK != 60 {
		t.Fatalf("day = %+v, want 60 s ok", got)
	}
	if !store.last[c.ID].Equal(rollNow) {
		t.Fatalf("counted up to %v, want %v", store.last[c.ID], rollNow)
	}
	if len(store.pruned) != 1 || dayKey(store.pruned[0]) != "2026-09-01" {
		t.Fatalf("pruned %v, want once before 2026-09-01", store.pruned)
	}
}

// TestRollupRoundRefusals: what ends a round is named; what fails for one
// organization is counted and the round goes on.
func TestRollupRoundRefusals(t *testing.T) {
	ctx := context.Background()
	at := func() time.Time { return rollNow }
	for _, c := range []struct {
		name, fail, want string
		locker           Locker
		now              func() time.Time
	}{
		{name: "lock", locker: errLocker{}, now: at, want: "lock the roll-up: "},
		{name: "database clock", fail: "Now", want: "read the database clock: "},
		{name: "components", fail: "RollupComponents", now: at, want: "list components: "},
		{name: "prune", fail: "PruneDays", now: at, want: "prune status component days: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake()
			store := newScriptedRollupStore(hostComponent(uuid.New(), f.server("ok")))
			store.fail = c.fail
			r := NewRollup(store, NewEvaluator(f, f, f), c.locker, c.now, nil)
			_, err := r.Round(ctx)
			if !errors.Is(err, errDown) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want errDown under %q", err, c.want)
			}
		})
	}

	for _, c := range []struct{ name, fail string }{
		{"last rolled up", "LastRolledUp"},
		{"states", ""},
	} {
		t.Run("organization: "+c.name, func(t *testing.T) {
			f := newFake()
			group := uuid.New()
			comp := RollupComponent{Component: Component{ID: uuid.New(), OrgID: uuid.New(), CreatedAt: rollNow.Add(-time.Minute), Target: Target{Kind: TargetGroup, GroupID: group}}, Timezone: "UTC"}
			if c.fail == "" {
				f.groupErr = errDown // the evaluator cannot expand the group
			}
			var log bytes.Buffer
			store := newScriptedRollupStore(comp)
			store.fail = c.fail
			r := NewRollup(store, NewEvaluator(f, f, f), nil, func() time.Time { return rollNow }, slog.New(slog.NewTextHandler(&log, nil)))
			res, err := r.Round(ctx)
			if err != nil || res.Errors != 1 || res.Components != 0 {
				t.Fatalf("round = %+v, %v", res, err)
			}
			if !strings.Contains(log.String(), "status history roll-up of an organization") {
				t.Fatalf("log %q", log.String())
			}
		})
	}
}

// TestRollupRunAndSafeRound: Run makes a round at once and returns when its
// context has ended; a failing round is logged unless shutdown ended it,
// and a panicking one is logged instead of ending the loop.
func TestRollupRunAndSafeRound(t *testing.T) {
	newRollup := func(fail, panicOn string) (*Rollup, *scriptedRollupStore, *bytes.Buffer) {
		f := newFake()
		store := newScriptedRollupStore(hostComponent(uuid.New(), f.server("ok")))
		store.fail, store.panicOn = fail, panicOn
		var log bytes.Buffer
		return NewRollup(store, NewEvaluator(f, f, f), nil, func() time.Time { return rollNow }, slog.New(slog.NewTextHandler(&log, nil))), store, &log
	}
	t.Run("run", func(t *testing.T) {
		r, store, _ := newRollup("", "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.Run(ctx)
		if store.rounds != 1 {
			t.Fatalf("Run made %d rounds, want the one at once", store.rounds)
		}
	})
	t.Run("failing round", func(t *testing.T) {
		r, _, log := newRollup("RollupComponents", "")
		r.safeRound(context.Background())
		if !strings.Contains(log.String(), `msg="status history roll-up"`) || !strings.Contains(log.String(), "list components") {
			t.Fatalf("log %q", log.String())
		}
	})
	t.Run("failing round after the context ended", func(t *testing.T) {
		r, _, log := newRollup("RollupComponents", "")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.safeRound(ctx)
		if log.Len() != 0 {
			t.Fatalf("a round ended by shutdown logged %q", log.String())
		}
	})
	t.Run("panicking round", func(t *testing.T) {
		r, _, log := newRollup("", "RollupComponents")
		r.safeRound(context.Background())
		if !strings.Contains(log.String(), "status history roll-up panicked") || !strings.Contains(log.String(), "store exploded") {
			t.Fatalf("log %q", log.String())
		}
	})
}
