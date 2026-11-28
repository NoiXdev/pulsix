package alertroutes

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/cronexpr"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/rules"
)

// Window is a route's delivery window: when it MAY deliver, not when it
// may not (spec decision 2). It is stored in maintenance.Window's own
// shape — cron for the start instants, a duration to make each an
// interval, and a timezone — so maintenance.ActiveAt applies with no
// translation layer.
//
// A window crossing midnight needs no special case: quiet hours of 22:00
// to 07:00 are the cron "0 7 * * *" with a fifteen-hour duration.
type Window struct {
	Cron     string
	Duration time.Duration
	Timezone string
}

// ToMaintenance lends the window to maintenance.ActiveAt, which is the
// only thing that reads it. id only names the window in that package's
// error messages.
func (w Window) ToMaintenance(id uuid.UUID) maintenance.Window {
	return maintenance.Window{ID: id, Cron: w.Cron, Duration: w.Duration, Timezone: w.Timezone}
}

// windowEpoch is the fixed reference instant minOccurrenceGap walks forward
// from. Any instant would do — Next only uses it to seed the search — a
// fixed one keeps Validate's answer independent of when it happens to run,
// rather than drifting with time.Now() the way a window straddling a
// boundary condition could.
var windowEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// minGapHorizon bounds how far minOccurrenceGap walks to find a cron's own
// smallest gap between consecutive occurrences. None of a 5-field cron's
// fields (minute, hour, day-of-month, month, day-of-week) has a period
// longer than a year, so the complete repeating pattern of gaps —
// including an unevenly spaced one like "Mondays and Fridays", whose two
// distinct gaps (72h, 96h) both have to be seen before the smaller of them
// can be trusted — is guaranteed to recur within one full year of any
// starting point. The extra day past 365 is headroom for a pattern whose
// cycle depends on a leap-year Feb 29, so that cycle is not clipped a day
// short of repeating.
const minGapHorizon = 366 * 24 * time.Hour

// maxGapProbes bounds how many occurrences minOccurrenceGap compares, on
// top of the horizon. "* * * * *" has 527 040 occurrences inside a year,
// and walking every one of them costs about 235 ms — over 3 s under -race —
// on every single route create or update, for a question whose answer was
// settled in the first two of them (whole-branch review, Critical #1).
//
// The cap cannot change an answer. For it to bite at all a cron must fire
// more than 5 000 times a year, i.e. more than thirteen times a day on
// average, and a cron that dense has intra-day gaps of at most a couple of
// hours — necessarily smaller than any gap at a day, month or year
// boundary, which are the only gaps a clipped walk can miss. A cron sparse
// enough for a long gap to BE its minimum (one occurrence a day at most,
// 366 a year) never reaches the cap in the first place. 5 000 probes also
// always span at least three full occurrence-bearing days, so every gap the
// minute and hour fields produce, and every day-to-day boundary, is
// compared before the walk stops.
const maxGapProbes = 5000

// minOccurrenceGap returns the smallest gap between any two of expr's own
// consecutive occurrences within minGapHorizon — and within maxGapProbes
// occurrences, whichever comes first — after the first one at or
// after start. Looking at only the FIRST pair from an arbitrary anchor —
// this function's own predecessor's bug, caught by a reviewer — answers a
// different question: for "0 9 * * 1,5" anchored at 2000-01-01 (a
// Saturday), the first pair is Monday->Friday (96h), but the real minimum
// is Friday->Monday (72h), which that anchor never happens to land on
// first. Walking a full horizon's worth of occurrences instead of one pair
// is what guarantees every distinct gap the cycle produces gets compared,
// not just whichever one the anchor's own position happened to surface
// first. An error return means expr produced no occurrence at all, which
// callers treat as "this cron does not actually recur."
func minOccurrenceGap(expr cronexpr.Expr, loc *time.Location, start time.Time) (time.Duration, error) {
	first := expr.Next(start, loc)
	if first.IsZero() {
		return 0, fmt.Errorf("cron has no occurrence after %s", start)
	}
	deadline := first.Add(minGapHorizon)
	var minGap time.Duration
	prev := first
	for probes := 0; probes < maxGapProbes; probes++ {
		next := expr.Next(prev, loc)
		if next.IsZero() || next.After(deadline) {
			break
		}
		if gap := next.Sub(prev); minGap == 0 || gap < minGap {
			minGap = gap
		}
		prev = next
	}
	if minGap == 0 {
		// Only one occurrence fell inside the horizon (an annual-or-rarer
		// cron, e.g. "0 0 29 2 *"): there is no gap between two of its own
		// occurrences to compare a duration against within a year, so a
		// window this infrequent cannot overlap itself in practice. The
		// horizon's own length stands in as the effective minimum.
		return minGapHorizon, nil
	}
	return minGap, nil
}

// Validate checks the window by the rules a route's window follows
// (validateWindow), for another owner of a delivery window (backlog 2.117:
// run request notifications). Its errors wrap ErrInvalidInput.
func (w Window) Validate() error { return validateWindow(&w) }

// validateWindow rejects a window whose cron does not parse, whose
// timezone is not a known IANA zone, whose duration is not positive, or
// whose duration exceeds the smallest gap between any two of its own
// consecutive occurrences — a longer duration would make the window's own
// occurrences overlap, which describes something nobody meant (spec
// decision 2's own boundary).
func validateWindow(w *Window) error {
	if w == nil {
		return nil
	}
	expr, err := cronexpr.Parse(w.Cron)
	if err != nil {
		return fmt.Errorf("%w: invalid window cron %q: %v", ErrInvalidInput, w.Cron, err)
	}
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		return fmt.Errorf("%w: unknown window timezone %q", ErrInvalidInput, w.Timezone)
	}
	if w.Duration <= 0 {
		return fmt.Errorf("%w: window duration must be positive", ErrInvalidInput)
	}
	gap, err := minOccurrenceGap(expr, loc, windowEpoch)
	if err != nil {
		return fmt.Errorf("%w: window cron %q has no recurring occurrences", ErrInvalidInput, w.Cron)
	}
	if w.Duration > gap {
		return fmt.Errorf("%w: window duration %s exceeds the smallest gap between its own occurrences (%s)", ErrInvalidInput, w.Duration, gap)
	}
	return nil
}

// validateBreakthrough rejects a breakthrough set with no window to cross
// (the same emptiness as a window with nothing crossing it, from the
// other side) and any severity that is not among sevs — a severity the
// route does not otherwise fire on would cross a closed window into
// nothing, reading as configured while being silent.
func validateBreakthrough(breakthrough []rules.State, win *Window, sevs []rules.State) error {
	if len(breakthrough) == 0 {
		return nil
	}
	if win == nil {
		return fmt.Errorf("%w: breakthrough severities need a window to cross", ErrInvalidInput)
	}
	seen := make(map[rules.State]struct{}, len(breakthrough))
	for _, b := range breakthrough {
		if !slices.Contains(routableSeverities, b) {
			return fmt.Errorf("%w: unknown breakthrough severity %v", ErrInvalidInput, b)
		}
		if _, dup := seen[b]; dup {
			return fmt.Errorf("%w: breakthrough severity %v listed twice", ErrInvalidInput, b)
		}
		seen[b] = struct{}{}
		if !slices.Contains(sevs, b) {
			return fmt.Errorf("%w: breakthrough severity %v is not among the route's own severities", ErrInvalidInput, b)
		}
	}
	return nil
}

// windowColumns maps an optional Window onto the three nullable columns
// migration 00054 added to alert_routes. All three are set together or
// left nil together — alert_routes_window_complete enforces that in the
// database, and Validate's own nil check is what keeps a caller from ever
// supplying only some of them.
func windowColumns(w *Window) (cron *string, durationSeconds *int32, timezone *string) {
	if w == nil {
		return nil, nil, nil
	}
	secs := int32(w.Duration / time.Second) //nolint:gosec // validateWindow bounds this to a cron's own recurrence gap
	return &w.Cron, &secs, &w.Timezone
}

// windowFromColumns reverses windowColumns when reading a row back. cron
// is the one column that says whether a window is set at all — the CHECK
// constraint guarantees the other two agree.
func windowFromColumns(cron *string, durationSeconds *int32, timezone *string) *Window {
	if cron == nil {
		return nil
	}
	w := &Window{Cron: *cron}
	if durationSeconds != nil {
		w.Duration = time.Duration(*durationSeconds) * time.Second
	}
	if timezone != nil {
		w.Timezone = *timezone
	}
	return w
}

// breakthroughByRoute groups every one of org's breakthrough severities by
// route id in a single round trip, selectionsByRoute's own N+1-avoiding
// reasoning (selections_sql.go) for the fourth selection table
// (ListRouteBreakthroughSeverities' own doc comment on why it stays a
// dedicated query rather than a fourth UNION arm in ListRouteSelections).
func (s *Store) breakthroughByRoute(ctx context.Context, q *gen.Queries, orgID uuid.UUID) (map[uuid.UUID][]rules.State, error) {
	rows, err := q.ListRouteBreakthroughSeverities(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list route breakthrough severities: %w", err)
	}
	out := make(map[uuid.UUID][]rules.State, len(rows))
	for _, r := range rows {
		out[r.RouteID] = append(out[r.RouteID], rules.State(r.Severity))
	}
	return out, nil
}
