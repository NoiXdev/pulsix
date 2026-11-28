package agents

import (
	"math"
	"time"

	"github.com/noixdev/pulsix/internal/checks"
)

// DropsInput is a heartbeat's report on the results the agent dropped
// from its disconnect buffers (backlog 3.27), as sent: the totals since
// the agent process started, and the latest loss of check results. The
// service validates it (resultDropsOf); a zero time is one the agent did
// not send or sent invalid.
type DropsInput struct {
	Since                      time.Time
	CheckResults, ProbeResults uint64
	LastCheckLoss              *LossInput
}

// LossInput is one loss as sent: how many check results, and the oldest
// and newest of their own timestamps.
type LossInput struct {
	Count          uint64
	Oldest, Newest time.Time
}

// DropTotals is what an agent dropped since it started, as stored.
type DropTotals struct {
	Since                      time.Time
	CheckResults, ProbeResults int64
}

// CheckLoss is an agent's latest loss of check results, as stored: the
// gap Count samples leave in the host's graphs between Oldest and Newest
// (the samples' own timestamps, the agent's clock).
type CheckLoss struct {
	Count          int64
	Oldest, Newest time.Time
}

// ResultDrops is a validated report as the store writes it: either part
// may be absent (nil), which writes NULL totals or keeps the stored loss.
type ResultDrops struct {
	Totals *DropTotals
	Loss   *CheckLoss
}

// resultDropsOf validates a heartbeat's report against the manager's
// clock now. The agent's times are untrusted: as for its samples, one more
// than checks.MaxFuture ahead of now says more about its clock than about
// what happened. No report, one without a start or with a start in the
// future is no report (the totals are stored as unknown, never as zero).
// A loss without a count, without both times, with its times reversed or
// ending in the future is no loss (the stored one is kept) — a loss dated
// ahead would otherwise stand above the host's checks for as long as the
// GUI names recent losses, counted from that date. Counts beyond int64 are
// clamped; times are truncated to the microsecond Postgres stores.
func resultDropsOf(in *DropsInput, now time.Time) ResultDrops {
	latest := now.Add(checks.MaxFuture)
	if in == nil || in.Since.IsZero() || in.Since.After(latest) {
		return ResultDrops{}
	}
	out := ResultDrops{Totals: &DropTotals{Since: in.Since.Truncate(time.Microsecond),
		CheckResults: clampCount(in.CheckResults), ProbeResults: clampCount(in.ProbeResults)}}
	if l := in.LastCheckLoss; l != nil && l.Count > 0 && !l.Oldest.IsZero() && !l.Newest.IsZero() && !l.Oldest.After(l.Newest) &&
		!l.Newest.After(latest) {
		out.Loss = &CheckLoss{Count: clampCount(l.Count),
			Oldest: l.Oldest.Truncate(time.Microsecond), Newest: l.Newest.Truncate(time.Microsecond)}
	}
	return out
}

func clampCount(n uint64) int64 {
	if n > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(n)
}
