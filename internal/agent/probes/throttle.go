package probes

import "time"

// throttleLogEvery is the least time between two warnings about skipped
// probe rounds (backlog 3.138): under steady debt dispatch skips rounds on
// almost every tick, and one line each would fill the host's journal.
const throttleLogEvery = time.Minute

// throttle sums, between two warnings, the rounds dispatch skipped
// because their slot fell an interval or more behind, the slots they
// belong to, and the longest a round's results waited in the sink —
// which tells delivery debt (a long wait) from probes too slow for their
// places (none). Guarded by the runner's mu.
type throttle struct {
	skipped     int
	slots       map[slotKey]struct{}
	longestWait time.Duration
	last        time.Time
}

// throttleLine is what one warning reports.
type throttleLine struct {
	skipped, slots int
	longestWait    time.Duration
}

// late notes slot k dispatched behind its due time by behind: every whole
// interval of it is a round that never runs.
func (t *throttle) late(k slotKey, behind, interval time.Duration) {
	if behind < interval {
		return
	}
	t.skipped += int(behind / interval)
	if t.slots == nil {
		t.slots = map[slotKey]struct{}{}
	}
	t.slots[k] = struct{}{}
}

// waited notes how long one round's results waited in the sink.
func (t *throttle) waited(d time.Duration) { t.longestWait = max(t.longestWait, d) }

// due reports the line to log now, if any: the first skip at once, then
// at most one line per throttleLogEvery covering everything since the
// last one.
func (t *throttle) due(now time.Time) (throttleLine, bool) {
	if t.skipped == 0 || (!t.last.IsZero() && now.Sub(t.last) < throttleLogEvery) {
		return throttleLine{}, false
	}
	line := throttleLine{skipped: t.skipped, slots: len(t.slots), longestWait: t.longestWait}
	t.skipped, t.slots, t.longestWait, t.last = 0, nil, 0, now
	return line, true
}

// logThrottle warns that probe rounds were skipped: their interval is a
// ceiling, not a promise, while their results wait for delivery or their
// probes take every place.
func (r *Runner) logThrottle(l throttleLine) {
	r.log.Warn("probe rounds skipped: slots fell an interval or more behind because every probe place was taken, "+
		"by running probes or by results waiting for delivery to the manager; "+
		"probe intervals are a ceiling until the agent catches up",
		"skipped_rounds", l.skipped, "slots", l.slots, "longest_delivery_wait", l.longestWait, "every", throttleLogEvery)
}
