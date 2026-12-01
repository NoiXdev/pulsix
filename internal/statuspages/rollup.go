package statuspages

// The history roll-up (spec "History and uptime", plan 5A-2 R12, R13):
// every RollupInterval each manager tries the round's advisory lock; the
// one that gets it evaluates every component of every page, organization
// by organization, with the same Evaluator the public page uses, and adds
// the time since the component was last counted to its bucket for the
// state it has now. A step is measured from the instant stored with the
// history (last_at), not from this manager's memory, so managers taking
// turns neither count a stretch twice nor lose one, and it reaches back
// at most RollupMaxStep, so a stopped manager leaves a gap instead of
// inventing time. Days older than the shown 90 are deleted by the round
// itself, at most once per RollupPruneInterval. A round measures on the
// database's clock, read once, like the rows' created_at.

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
)

const (
	// RollupInterval is the period between rounds.
	RollupInterval = time.Minute
	// RollupMaxStep is the most time one step counts for a component.
	RollupMaxStep = 120 * time.Second
	// RollupPruneInterval is how often, at most, a round deletes old days.
	RollupPruneInterval = time.Hour
	// RollupLockKey is the round's pg_try_advisory_lock key. Arbitrary but
	// must never change; next to personalnotify's 8320.
	RollupLockKey = int64(8321)
	// rollupKeepDays is how many days back from UTC today rows are kept:
	// the 90 shown, plus one of slack for every time zone.
	rollupKeepDays = HistoryDays + 1
	// rollupRoundTimeout bounds one round's statements.
	rollupRoundTimeout = 5 * time.Minute
)

// RollupComponent is a component as the round reads it: its target and
// the time zone of its page.
type RollupComponent struct {
	Component
	Timezone string
}

// DayAdd is seconds added to one component's day.
type DayAdd struct {
	ComponentID uuid.UUID
	// Day is the day's midnight in the page's time zone.
	Day     time.Time
	Seconds DaySeconds
	// PrevAt is the instant the step was measured from: the stored last
	// instant, or the component's creation. The write is skipped when
	// the component was counted past it meanwhile (fix round 1, finding 2).
	PrevAt time.Time
	// LastAt is the instant the component is counted up to.
	LastAt time.Time
}

// RollupStore is the roll-up's database port.
type RollupStore interface {
	// Now is the database's clock: a round measures on it, so managers
	// whose clocks disagree still count on one (fix round 1, finding 7).
	Now(ctx context.Context) (time.Time, error)
	// RollupComponents lists every component of every page, across
	// organizations, ordered by organization.
	RollupComponents(ctx context.Context) ([]RollupComponent, error)
	// LastRolledUp answers where each component was last counted up to;
	// a component never counted is absent.
	LastRolledUp(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]time.Time, error)
	// AddSeconds writes one organization's step in a transaction of its
	// own; each (component, day) appears once.
	AddSeconds(ctx context.Context, orgID uuid.UUID, adds []DayAdd) error
	// PruneDays deletes every day before before's calendar day, across
	// organizations.
	PruneDays(ctx context.Context, before time.Time) (int64, error)
}

// Locker is the advisory-lock port (schedule.AdvisoryLocker satisfies
// it). A round that does not get the lock is skipped; a nil Locker skips
// locking (tests).
type Locker interface {
	TryLock(ctx context.Context) (bool, error)
	Unlock(ctx context.Context)
}

// Rollup is the history roll-up.
type Rollup struct {
	store     RollupStore
	eval      *Evaluator
	locker    Locker
	now       func() time.Time
	log       *slog.Logger
	lastPrune time.Time
}

// NewRollup wires the roll-up. now nil reads the database's clock once
// per round (production); tests inject one. log nil is slog.Default.
func NewRollup(store RollupStore, eval *Evaluator, locker Locker, now func() time.Time, log *slog.Logger) *Rollup {
	if log == nil {
		log = slog.Default()
	}
	return &Rollup{store: store, eval: eval, locker: locker, now: now, log: log}
}

// RoundResult is what one round did.
type RoundResult struct {
	// Locked is false when another manager held the round.
	Locked bool
	// Components is how many components were counted.
	Components int
	// Errors counts the organizations that failed.
	Errors int
	// Pruned is the days deleted.
	Pruned int64
}

// Run rolls up every RollupInterval until ctx ends, starting with a round
// at once. A panicking round is logged and the loop goes on.
func (r *Rollup) Run(ctx context.Context) {
	t := time.NewTicker(RollupInterval)
	defer t.Stop()
	for {
		r.safeRound(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (r *Rollup) safeRound(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			r.log.ErrorContext(ctx, "status history roll-up panicked", "panic", v, "stack", string(debug.Stack()))
		}
	}()
	rctx, cancel := context.WithTimeout(ctx, rollupRoundTimeout)
	defer cancel()
	if _, err := r.Round(rctx); err != nil && ctx.Err() == nil {
		r.log.ErrorContext(ctx, "status history roll-up", "err", err)
	}
}

// Round is one roll-up round. An organization that fails is logged and
// counted; the others go on.
func (r *Rollup) Round(ctx context.Context) (RoundResult, error) {
	var res RoundResult
	if r.locker != nil {
		ok, err := r.locker.TryLock(ctx)
		if err != nil {
			return res, fmt.Errorf("lock the roll-up: %w", err)
		}
		if !ok {
			return res, nil
		}
		defer r.locker.Unlock(context.WithoutCancel(ctx))
	}
	res.Locked = true
	var now time.Time
	if r.now != nil {
		now = r.now()
	} else {
		var err error
		if now, err = r.store.Now(ctx); err != nil {
			return res, fmt.Errorf("read the database clock: %w", err)
		}
	}
	now = now.Truncate(time.Second)
	all, err := r.store.RollupComponents(ctx)
	if err != nil {
		return res, fmt.Errorf("list components: %w", err)
	}
	for start := 0; start < len(all); {
		end := start
		for end < len(all) && all[end].OrgID == all[start].OrgID {
			end++
		}
		n, err := r.rollOrg(ctx, all[start].OrgID, all[start:end], now)
		if err != nil {
			res.Errors++
			r.log.ErrorContext(ctx, "status history roll-up of an organization", "org", all[start].OrgID, "err", err)
		}
		res.Components += n
		start = end
	}
	if now.Sub(r.lastPrune) >= RollupPruneInterval {
		before := now.UTC().AddDate(0, 0, -rollupKeepDays)
		n, err := r.store.PruneDays(ctx, before)
		if err != nil {
			return res, fmt.Errorf("prune status component days: %w", err)
		}
		res.Pruned, r.lastPrune = n, now
	}
	return res, nil
}

// rollOrg counts one organization's components up to now.
func (r *Rollup) rollOrg(ctx context.Context, orgID uuid.UUID, rcs []RollupComponent, now time.Time) (int, error) {
	ctx = db.WithOrgScope(ctx, orgID)
	cs := make([]Component, len(rcs))
	ids := make([]uuid.UUID, len(rcs))
	for i, c := range rcs {
		cs[i], ids[i] = c.Component, c.ID
	}
	states, err := r.eval.States(ctx, orgID, cs, now)
	if err != nil {
		return 0, err
	}
	last, err := r.store.LastRolledUp(ctx, orgID, ids)
	if err != nil {
		return 0, err
	}
	locs := map[string]*time.Location{}
	var adds []DayAdd
	for _, c := range rcs {
		loc, ok := locs[c.Timezone]
		if !ok {
			loc = location(c.Timezone)
			locs[c.Timezone] = loc
		}
		from, counted := last[c.ID]
		if !counted {
			from = c.CreatedAt
		}
		adds = append(adds, step(c.ID, states[c.ID], from, now, loc)...)
	}
	if len(adds) == 0 {
		return 0, nil
	}
	if err := r.store.AddSeconds(ctx, orgID, adds); err != nil {
		return 0, err
	}
	return len(rcs), nil
}

// step is one component's share of a round: the whole seconds from from
// (at most RollupMaxStep back) to now in the bucket of st, split at the
// local midnights of loc. Nothing when from is not before now.
func step(id uuid.UUID, st State, from, now time.Time, loc *time.Location) []DayAdd {
	prev := from
	from = from.Truncate(time.Second)
	if !from.Before(now) {
		return nil
	}
	if now.Sub(from) > RollupMaxStep {
		from = now.Add(-RollupMaxStep)
	}
	var out []DayAdd
	for from.Before(now) {
		day := midnight(from, loc)
		end := day.AddDate(0, 0, 1)
		if end.After(now) {
			end = now
		}
		out = append(out, DayAdd{ComponentID: id, Day: day, Seconds: bucket(st, int(end.Sub(from)/time.Second)), PrevAt: prev, LastAt: now})
		from = end
	}
	return out
}

// bucket puts secs in the field of st.
func bucket(st State, secs int) DaySeconds {
	switch st {
	case StateOperational:
		return DaySeconds{OK: secs}
	case StateDegraded:
		return DaySeconds{Warn: secs}
	case StateOutage:
		return DaySeconds{Crit: secs}
	case StateMaintenance:
		return DaySeconds{Maintenance: secs}
	}
	return DaySeconds{NoData: secs}
}
