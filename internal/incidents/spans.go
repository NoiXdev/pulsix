package incidents

import "time"

// Span is a stretch an incident was open; End is zero while it still is.
type Span struct {
	Start, End time.Time
}

// OpenSpans is when the incident was open, from its updates oldest first
// (plan R11): open from the first update until one says resolved, and
// again from the next that does not.
func OpenSpans(updates []Update) []Span {
	var out []Span
	open := false
	for _, u := range updates {
		switch {
		case u.Status != StatusResolved && !open:
			out = append(out, Span{Start: u.CreatedAt})
			open = true
		case u.Status == StatusResolved && open:
			out[len(out)-1].End = u.CreatedAt
			open = false
		}
	}
	return out
}

// statusOf is the incident's status and resolution time from its updates,
// oldest first (plan R3): the newest update's status, and its time when
// that is resolved.
func statusOf(updates []Update) (Status, *time.Time) {
	if len(updates) == 0 {
		return StatusInvestigating, nil
	}
	last := updates[len(updates)-1]
	if last.Status == StatusResolved {
		at := last.CreatedAt
		return StatusResolved, &at
	}
	return last.Status, nil
}
